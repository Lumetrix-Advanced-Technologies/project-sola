package connect

import (
	"context"
	"crypto/hmac"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// WooCommerce self-serve connect (P2k; NEW-22, D-1078, CF-17; 2026-12-07).
//
// WooCommerce posts its API keys server-to-server, so the consent binding of consent.go cannot tell the starter's
// browser from the shop owner's: someone who starts a connection, persuades a shop owner to approve it and returns
// to the callback first would get that shop in their workspace. A one-time SHOP CODE closes it: as soon as the keys
// arrive, owletly uses them to put an 8-digit code where only the shop's administrators can read it (a DISABLED
// webhook named "Owletly verification code NNNNNNNN" under WooCommerce → Settings → Advanced → Webhooks;
// commerce.ShopVerifier) and keeps the keys sealed. The connection is created only when the person who started it,
// signed in to the same workspace, types the code (POST /v1/connect/consent/confirm {confirm, code}); five wrong
// codes drop the request. The code is then removed from the shop. Reconnects of an existing connection need no code
// (they keep the same shop, consent.go). Module setting woocommerce_shop_code (default on) switches it off for a
// workspace an operator assists by hand.
//
// "Assist me" (human in the loop): a merchant who cannot finish asks Owletly's team (POST /v1/connect/assist-requests
// {platform, shop, message}); ops lists the requests across workspaces (connect.list_assist_requests: ids, platform,
// status) and works one (connect.handle_assist_request {request_id, status, note}: the merchant sees the note and is
// told). Every step is audited.

// assistStatus is one of the constants below.
type assistStatus = string

const (
	verifyMaxAttempts                    = 5
	ActionListAssist                     = "connect.list_assist_requests"
	ActionHandleAssist                   = "connect.handle_assist_request"
	assistOpen              assistStatus = "open"
	assistInProgress        assistStatus = "in_progress"
	assistDone              assistStatus = "done"
	assistCancelled         assistStatus = "cancelled"
	verifyUnavailableReason              = "the code could not be placed in the shop"
)

func verifyDigest(stateID uuid.UUID, code string) string {
	return digestHex([]byte("owletly:connect:verify:" + stateID.String() + ":" + strings.TrimSpace(code)))
}

// needsShopCode reports whether a round trip must be verified with a shop code.
func needsShopCode(prof commerce.Profile, st stateRow, cfg Settings) bool {
	return prof.Auth == commerce.AuthKeyGrant && st.ReconnectID == nil && (cfg.WooCommerceShopCode == nil || *cfg.WooCommerceShopCode)
}

// verificationRequired: the pending grant waits for its shop code (or the code could not be placed).
func (st stateRow) verificationRequired() bool { return st.VerifyHash != "" || st.VerifyError != "" }

// placeShopCode generates the code, places it in the shop with the received keys and records it on the state.
// A failure to place it is recorded (the request then cannot be confirmed; the merchant asks for help).
func (s *service) placeShopCode(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant, cfg Settings) error {
	code, err := commerce.NewVerificationCode()
	if err != nil {
		return apperr.Internal(err)
	}
	var place commerce.VerificationPlace
	perr := errors.New("this platform cannot show a verification code")
	if p, err := s.d.Integr.Commerce(prof.Platform, s.commerceConfig(ctx, Connection{Platform: prof.Platform,
		ShopDomain: orDefault(g.ShopDomain, st.ShopDomain)}, g)); err == nil {
		if v, ok := p.(commerce.ShopVerifier); ok {
			place, perr = v.PlaceVerificationCode(ctx, code, strings.TrimRight(cfg.CallbackBaseURL, "/")+"/hooks/connect/"+prof.Platform)
		}
	} else {
		perr = err
	}
	hash, where, ref, why := verifyDigest(st.ID, code), place.Where, place.Ref, ""
	if perr != nil {
		s.d.Log.Warn("connect: shop verification code not placed", "platform", prof.Platform, "code", apperr.From(perr).Code)
		hash, why = "", cleanText(verifyUnavailableReason+" ("+apperr.From(perr).Code+")", 200)
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET verify_hash=$2, verify_attempts=0, verify_where=left($3,300),
			verify_ref=left($4,200), verify_error=$5 WHERE id=$1`, st.ID, hash, where, ref, why)
		return err
	})
}

// checkShopCode verifies the code typed for a pending grant (before it is consumed). Wrong codes count; the fifth
// drops the request.
func (s *service) checkShopCode(ctx context.Context, tid uuid.UUID, st stateRow, code string) error {
	if !st.verificationRequired() {
		return nil
	}
	if st.VerifyHash == "" {
		return apperr.Conflict("shop_code_unavailable", "Owletly could not place the verification code in your shop; ask Owletly's team for help (Assist me)")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return apperr.Unprocessable("shop_code_required", "type the 8-digit code shown in your shop: "+st.VerifyWhere)
	}
	if hmac.Equal([]byte(verifyDigest(st.ID, code)), []byte(st.VerifyHash)) {
		return nil
	}
	dropped := false
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `UPDATE connect.oauth_states SET verify_attempts = verify_attempts + 1 WHERE id=$1 RETURNING verify_attempts`,
			st.ID).Scan(&n); err != nil {
			return err
		}
		if n >= verifyMaxAttempts {
			dropped = true
			if err := dropPending(ctx, tx, st.ID); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "connect.connection.shop_code_refused", "connect.oauth_state", st.ID.String(), nil,
			map[string]any{"platform": st.Platform, "attempts": n, "dropped": dropped})
	}); err != nil {
		return err
	}
	if dropped {
		return apperr.Conflict("shop_code_failed", "too many wrong codes: this connection request was cancelled; start again")
	}
	return apperr.Unprocessable("shop_code_invalid", "this is not the code shown in your shop")
}

// removeShopCode deletes the code from the shop once the connection exists (best effort).
func (s *service) removeShopCode(ctx context.Context, tid uuid.UUID, c Connection, st stateRow) {
	if st.VerifyRef == "" {
		return
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return
	}
	if v, ok := p.(commerce.ShopVerifier); ok {
		if err := v.RemoveVerificationCode(ctx, commerce.VerificationPlace{Ref: st.VerifyRef}); err != nil {
			s.d.Log.Warn("connect: shop verification code not removed", "connection", c.ID, "code", apperr.From(err).Code)
		}
	}
}

// PendingVerification is what the confirmation screen shows about the shop code (never the code).
type PendingVerification struct {
	Required     bool   `json:"required"`
	Placed       bool   `json:"placed"`
	Where        string `json:"where,omitempty"`
	Error        string `json:"error,omitempty"`
	AttemptsLeft int    `json:"attempts_left"`
}

func verificationView(st stateRow) *PendingVerification {
	if !st.verificationRequired() {
		return nil
	}
	return &PendingVerification{Required: true, Placed: st.VerifyHash != "", Where: st.VerifyWhere, Error: st.VerifyError,
		AttemptsLeft: max(verifyMaxAttempts-st.VerifyAttempts, 0)}
}

// --- "Assist me" -----------------------------------------------------------------------------------------------------

// AssistRequest is a merchant's request for help connecting a shop.
type AssistRequest struct {
	ID           uuid.UUID         `json:"id"`
	Platform     commerce.Platform `json:"platform"`
	Shop         string            `json:"shop,omitempty"`
	Message      string            `json:"message,omitempty"`
	RequestedBy  string            `json:"requested_by"`
	Status       assistStatus      `json:"status"`
	OpsNote      string            `json:"ops_note,omitempty"`
	HandledBy    string            `json:"handled_by,omitempty"`
	ConnectionID *uuid.UUID        `json:"connection_id,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// AssistInput asks for help.
type AssistInput struct {
	Platform string `json:"platform"`
	Shop     string `json:"shop"`
	Message  string `json:"message"`
}

const assistCols = `id, platform, shop, message, requested_by, status, ops_note, handled_by, connection_id, created_at, updated_at`

func scanAssist(row pgx.Row) (AssistRequest, error) {
	var a AssistRequest
	err := row.Scan(&a.ID, &a.Platform, &a.Shop, &a.Message, &a.RequestedBy, &a.Status, &a.OpsNote, &a.HandledBy, &a.ConnectionID,
		&a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("assist request", nil)
	}
	return a, err
}

// RequestAssist records a merchant's request for help (one open request per platform).
func (s *service) RequestAssist(ctx context.Context, tid uuid.UUID, in AssistInput) (AssistRequest, error) {
	if _, ok := commerce.ProfileOf(in.Platform); !ok {
		return AssistRequest{}, apperr.Invalid("unknown platform", apperr.Field("platform", "invalid", "a platform id"))
	}
	shop, msg := cleanText(in.Shop, 300), cleanText(in.Message, 1000)
	now := s.now()
	var out AssistRequest
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		existing, err := scanAssist(tx.QueryRow(ctx, `SELECT `+assistCols+` FROM connect.assist_requests WHERE platform=$1
			AND status IN ('open','in_progress') ORDER BY created_at DESC LIMIT 1`, in.Platform))
		if err == nil {
			out = existing
			return nil
		}
		if !apperr.IsNotFound(err) {
			return err
		}
		id := ids.New()
		if _, err := tx.Exec(ctx, `INSERT INTO connect.assist_requests (id, tenant_id, platform, shop, message, requested_by, status,
			created_at, updated_at) VALUES ($1,$2,$3,$4,$5,left($6,200),'open',$7,$7)`, id, tid, in.Platform, shop, msg,
			audit.ActorFrom(ctx).String(), now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.assist.requested", "connect.assist_request", id.String(), nil,
			map[string]any{"platform": in.Platform}); err != nil {
			return err
		}
		out, err = scanAssist(tx.QueryRow(ctx, `SELECT `+assistCols+` FROM connect.assist_requests WHERE id=$1`, id))
		return err
	})
	return out, err
}

// ListAssist lists the workspace's requests (newest first).
func (s *service) ListAssist(ctx context.Context, tid uuid.UUID) ([]AssistRequest, error) {
	out := []AssistRequest{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+assistCols+` FROM connect.assist_requests ORDER BY created_at DESC, id DESC LIMIT 100`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAssist(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateAssist changes a request's status: the merchant cancels its own; an operator works it (note shown to the
// merchant, who is told).
func (s *service) UpdateAssist(ctx context.Context, tid, id uuid.UUID, status, note string, byOps bool) (AssistRequest, error) {
	switch status {
	case assistInProgress, assistDone, assistCancelled:
	default:
		return AssistRequest{}, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "in_progress, done or cancelled"))
	}
	if !byOps && status != assistCancelled {
		return AssistRequest{}, apperr.Forbidden("ops_only", "only Owletly's team moves a request")
	}
	note = cleanText(note, 1000)
	if byOps && note == "" {
		return AssistRequest{}, apperr.Invalid("note required", apperr.Field("note", "required", "what was done or what the merchant should do next"))
	}
	var out AssistRequest
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := scanAssist(tx.QueryRow(ctx, `SELECT `+assistCols+` FROM connect.assist_requests WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if cur.Status == assistDone || cur.Status == assistCancelled {
			return apperr.Conflict("assist_closed", "this request is "+cur.Status)
		}
		handled := cur.HandledBy
		if byOps {
			handled = audit.ActorFrom(ctx).String()
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.assist_requests SET status=$2, ops_note=CASE WHEN $3 = '' THEN ops_note ELSE $3 END,
			handled_by=left($4,200), updated_at=$5 WHERE id=$1`, id, status, note, handled, s.now()); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.assist.updated", "connect.assist_request", id.String(), map[string]any{"status": cur.Status},
			map[string]any{"status": status, "by_ops": byOps}); err != nil {
			return err
		}
		out, err = scanAssist(tx.QueryRow(ctx, `SELECT `+assistCols+` FROM connect.assist_requests WHERE id=$1`, id))
		return err
	})
	if err == nil && byOps {
		if n, nerr := ports.Get[contracts.Notifier](s.d.Ports); nerr == nil {
			_, _ = n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: "assist:" + id.String() + ":" + status,
				Data: map[string]string{"title": "Owletly's team answered your connection request", "title_bn": "Owletly টিম আপনার সংযোগ অনুরোধের উত্তর দিয়েছে",
					"body": note, "body_bn": note, "action_path": "/apps", "action_label": "Open Apps & channels"}})
		}
	}
	return out, err
}

// opsAssistRows lists requests across workspaces for ops (ids, platform, status, times; never the message).
func (s *service) opsAssistRows(ctx context.Context, status string) ([]map[string]any, error) {
	out := []map[string]any{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, tenant_id, platform, status, created_at, updated_at FROM connect.assist_rows($1, 200)`, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, t uuid.UUID
			var p, st string
			var c, u time.Time
			if err := rows.Scan(&id, &t, &p, &st, &c, &u); err != nil {
				return err
			}
			out = append(out, map[string]any{"id": id, "tenant_id": t, "platform": p, "status": st, "created_at": c, "updated_at": u})
		}
		return rows.Err()
	})
	return out, err
}

// --- HTTP ---------------------------------------------------------------------------------------------------------

func (m *Module) assistRoutes(r chi.Router) {
	read, manage := httpx.Require(PermRead), httpx.Require(PermManage)
	r.With(manage).Post("/assist-requests", httpx.H(m.requestAssist))
	r.With(read).Get("/assist-requests", httpx.H(m.listAssist))
	r.With(manage).Post("/assist-requests/{id}/cancel", httpx.H(m.cancelAssist))
}

func (m *Module) requestAssist(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in AssistInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.RequestAssist(r.Context(), tid, in)
	return httpx.ReplyStatus(w, http.StatusCreated, v, err)
}

func (m *Module) listAssist(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	v, err := m.svc.ListAssist(r.Context(), tid)
	return httpx.Reply(w, httpx.ListOf(v), err)
}

func (m *Module) cancelAssist(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.UpdateAssist(r.Context(), tid, id, assistCancelled, "", false)
	return httpx.Reply(w, v, err)
}
