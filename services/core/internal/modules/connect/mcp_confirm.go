package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Console confirmation above an amount (founders' NEW-18, D-1080, alpha-plan P2p; open-platform.md §4.5): an order an
// AI assistant creates through /mcp whose total is above open_platform.mcp_confirm_above for its currency stays a
// DRAFT until a signed-in person approves it in the console (the draft is then confirmed in that person's name) or
// rejects it (cancelled). Unanswered requests expire after open_platform.mcp_confirm_hours (the draft is cancelled).
// Smaller orders are confirmed at once, as before. The assistant is told plainly that the order waits for the owner.

// Confirmation statuses (connect.mcp_confirmations.status).
const (
	confirmPending  = "pending"
	confirmApproved = "approved"
	confirmRejected = "rejected"
	confirmExpired  = "expired"
	confirmFailed   = "failed"
)

// Sales permissions the console routes check (declared by sales; connect never imports it).
const (
	permOrderRead   = "sales.read"
	permOrderManage = "sales.order.manage"
)

// defaultConfirmAbove are the per-currency amounts (minor units) above which an assistant's order waits for a person:
// Tk 10,000, US$100, A$150 (founders to confirm; needs_from_founder). A currency not listed always waits.
var defaultConfirmAbove = map[string]any{"BDT": 1000000, "USD": 10000, "AUD": 15000}

// MCPConfirmation is one assistant order waiting for (or decided by) a person.
type MCPConfirmation struct {
	ID             uuid.UUID  `json:"id"`
	APIKeyID       uuid.UUID  `json:"api_key_id"`
	KeyName        string     `json:"key_name"`
	Tool           string     `json:"tool"`
	OrderID        uuid.UUID  `json:"order_id"`
	OrderNumber    string     `json:"order_number"`
	TotalMinor     int64      `json:"total_minor"`
	Currency       string     `json:"currency"`
	ThresholdMinor int64      `json:"threshold_minor"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	DecidedAt      *time.Time `json:"decided_at,omitempty"`
	DecidedBy      string     `json:"decided_by,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	Error          string     `json:"error,omitempty"`
}

const confirmCols = `id, api_key_id, key_name, tool, order_id, order_number, total_minor, currency, threshold_minor, status, created_at,
	expires_at, decided_at, decided_by, reason, error`

func scanConfirmation(row pgx.Row) (MCPConfirmation, error) {
	var c MCPConfirmation
	err := row.Scan(&c.ID, &c.APIKeyID, &c.KeyName, &c.Tool, &c.OrderID, &c.OrderNumber, &c.TotalMinor, &c.Currency, &c.ThresholdMinor,
		&c.Status, &c.CreatedAt, &c.ExpiresAt, &c.DecidedAt, &c.DecidedBy, &c.Reason, &c.Error)
	c.Currency = strings.TrimSpace(c.Currency)
	return c, err
}

// confirmThreshold returns the amount above which an order in currency waits (ok=false: always waits).
func (cfg openSettings) confirmThreshold(currency string) (int64, bool) {
	v, ok := cfg.OpenPlatform.MCPConfirmAbove[strings.ToUpper(currency)]
	if !ok || v < 0 {
		return 0, false
	}
	return v, true
}

// needsConfirmation reports whether an assistant's order of total in currency waits for a person.
func (cfg openSettings) needsConfirmation(total int64, currency string) (bool, int64) {
	limit, ok := cfg.confirmThreshold(currency)
	if !ok {
		return true, 0
	}
	return total > limit, limit
}

// holdForConfirmation records a draft order the assistant created above the amount (idempotent per order).
func (c *mcpCall) holdForConfirmation(o orderRow, limit int64) (MCPConfirmation, error) {
	s := c.sess
	now := s.op.s.now()
	hours := orInt(s.cfg.OpenPlatform.MCPConfirmHours, 48)
	var out MCPConfirmation
	err := s.op.d.DB.InTenantTx(c.ctx, s.tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(c.ctx, `INSERT INTO connect.mcp_confirmations (id, tenant_id, api_key_id, key_name, tool, order_id, order_number,
				total_minor, currency, threshold_minor, idempotency_key, created_at, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (tenant_id, order_id) DO NOTHING`,
			ids.New(), s.tid, *s.key.APIKeyID, truncateStr(strings.TrimPrefix(s.key.Name, "api key: "), 200), c.tool.Name, o.ID, o.Number, o.TotalMinor, o.Currency, limit,
			truncateStr(c.idemKey, 100), now, now.Add(time.Duration(hours)*time.Hour)); err != nil {
			return err
		}
		var err error
		out, err = scanConfirmation(tx.QueryRow(c.ctx, `SELECT `+confirmCols+` FROM connect.mcp_confirmations WHERE order_id=$1`, o.ID))
		if err != nil {
			return err
		}
		return s.op.d.Audit.Record(c.ctx, tx, audit.Entry{Action: "connect.mcp.confirmation_requested", Resource: "connect.mcp_confirmation",
			ResourceID: out.ID.String(), After: map[string]any{"order_id": o.ID, "order_number": o.Number, "total_minor": o.TotalMinor,
				"currency": o.Currency, "threshold_minor": limit, "tool": c.tool.Name}})
	})
	return out, err
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- console API (/v1/connect/mcp/confirmations) ---------------------------------------------------------------------

func (m *Module) mcpConfirmRoutes(r chi.Router) {
	r.With(httpx.Require(permOrderRead)).Get("/mcp/confirmations", httpx.H(m.listMCPConfirmations))
	r.With(httpx.Require(permOrderManage)).Post("/mcp/confirmations/{id}/approve", httpx.H(m.decideMCPConfirmation(true)))
	r.With(httpx.Require(permOrderManage)).Post("/mcp/confirmations/{id}/reject", httpx.H(m.decideMCPConfirmation(false)))
}

func (m *Module) listMCPConfirmations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = confirmPending
	}
	if status != "all" && status != confirmPending && status != confirmApproved && status != confirmRejected && status != confirmExpired && status != confirmFailed {
		return apperr.Invalid("bad status", apperr.Field("status", "invalid", "pending | approved | rejected | expired | failed | all"))
	}
	out := []MCPConfirmation{}
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+confirmCols+` FROM connect.mcp_confirmations WHERE ($1 = 'all' OR status = $1)
			ORDER BY created_at DESC LIMIT 200`, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanConfirmation(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[MCPConfirmation]{Data: out})
}

// decideMCPConfirmation approves (confirms the draft as the signed-in person) or rejects (cancels it) a pending
// confirmation. Only a person decides: an API key or an assistant never confirms its own order.
func (m *Module) decideMCPConfirmation(approve bool) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		p := httpx.MustPrincipal(ctx)
		if p.IsAPIKey() || p.UserID == uuid.Nil {
			return apperr.Forbidden("person_required", "an assistant's order is confirmed by a signed-in person, never by an API key")
		}
		id, err := httpx.URLParamUUID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength > 0 {
			if err := httpx.Decode(r, &in); err != nil {
				return err
			}
		}
		c, err := m.op.decideConfirmation(ctx, p, id, approve, strings.TrimSpace(in.Reason))
		if err != nil {
			return err
		}
		return httpx.OK(w, c)
	}
}

func (op *openPlatform) decideConfirmation(ctx context.Context, p httpx.Principal, id uuid.UUID, approve bool, reason string) (MCPConfirmation, error) {
	var c MCPConfirmation
	// claim it first (pending → deciding is the decided status itself), so two people cannot both act
	status := confirmRejected
	if approve {
		status = confirmApproved
	}
	now := op.s.now()
	err := op.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		var err error
		c, err = scanConfirmation(tx.QueryRow(ctx, `UPDATE connect.mcp_confirmations SET status=$2, decided_at=$3, decided_by=$4, reason=$5
			WHERE id=$1 AND status='pending' RETURNING `+confirmCols, id, status, now, truncateStr(p.Name, 200), truncateStr(reason, 500)))
		if errors.Is(err, pgx.ErrNoRows) {
			var cur string
			if e := tx.QueryRow(ctx, `SELECT status FROM connect.mcp_confirmations WHERE id=$1`, id).Scan(&cur); e != nil {
				return apperr.NotFound("confirmation", id)
			}
			return apperr.Conflict("confirmation_decided", "this order was already "+cur)
		}
		return err
	})
	if err != nil {
		return MCPConfirmation{}, err
	}
	path := "/v1/sales/orders/" + c.OrderID.String() + "/cancel"
	var body any = map[string]any{"reason": "an AI assistant's order rejected in the console"}
	if approve {
		path, body = "/v1/sales/orders/"+c.OrderID.String()+"/confirm", nil
	} else if reason != "" {
		body = map[string]any{"reason": truncateStr("rejected in the console: "+reason, 200)}
	}
	callErr := op.callAs(ctx, p, http.MethodPost, path, body)
	action := "connect.mcp.confirmation_" + status
	err = op.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		after := map[string]any{"order_id": c.OrderID, "order_number": c.OrderNumber, "total_minor": c.TotalMinor, "currency": c.Currency}
		if callErr != nil { // the order could not be confirmed or cancelled (changed meanwhile): recorded, shown in the console
			c.Status, c.Error = confirmFailed, truncateStr(callErr.Error(), 500)
			if _, err := tx.Exec(ctx, `UPDATE connect.mcp_confirmations SET status=$2, error=$3 WHERE id=$1`, c.ID, c.Status, c.Error); err != nil {
				return err
			}
			after["error"] = c.Error
			action = "connect.mcp.confirmation_failed"
		}
		return op.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: "connect.mcp_confirmation", ResourceID: c.ID.String(), After: after})
	})
	if err != nil {
		return MCPConfirmation{}, err
	}
	if callErr != nil {
		return c, apperr.Unprocessable("confirmation_failed", "the order could not be "+map[bool]string{true: "confirmed", false: "cancelled"}[approve]+": "+callErr.Error())
	}
	return c, nil
}

// callAs calls owletly's own REST API in process as p (the full router: module guard, RBAC, validation, audit).
func (op *openPlatform) callAs(ctx context.Context, p httpx.Principal, method, path string, body any) error {
	if op.self == nil {
		return apperr.Unavailable("mcp_unavailable", "the API is not wired")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	ctx = context.WithValue(ctx, chi.RouteCtxKey, (*chi.Context)(nil))
	actor := audit.ActorFrom(ctx)
	ctx = httpx.WithPrincipal(ctx, p)
	if actor.Type == audit.ActorSystem {
		ctx = audit.WithActor(ctx, actor)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := &memWriter{h: http.Header{}}
	op.self().ServeHTTP(w, req)
	if w.status == 0 || w.status < 300 {
		return nil
	}
	var prob struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(w.buf.Bytes(), &prob)
	return fmt.Errorf("%s (%d): %s", prob.Code, w.status, prob.Detail)
}

// expireConfirmations cancels the drafts of confirmations nobody answered in time (open-platform sweep).
func (op *openPlatform) expireConfirmations(ctx context.Context, now time.Time) error {
	type due struct{ tenant, id uuid.UUID }
	var list []due
	if err := op.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, confirmation_id FROM connect.due_mcp_confirmations($1, $2)`, now, 200)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d due
			if err := rows.Scan(&d.tenant, &d.id); err != nil {
				return err
			}
			list = append(list, d)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	sys := audit.System("connect.mcp_confirmations")
	for _, d := range list {
		// the system cancels the draft (an owner-role principal inside the workspace; audited as the system)
		p := httpx.Principal{TenantID: d.tenant, Roles: []string{rbac.Owner}, Name: "Owletly (assistant order not confirmed in time)"}
		ctx := audit.WithActor(ctx, sys)
		var c MCPConfirmation
		err := op.d.DB.InTenantTx(ctx, d.tenant, func(tx pgx.Tx) error {
			var err error
			c, err = scanConfirmation(tx.QueryRow(ctx, `UPDATE connect.mcp_confirmations SET status='expired', decided_at=$2, decided_by='expired'
				WHERE id=$1 AND status='pending' RETURNING `+confirmCols, d.id, now))
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		callErr := op.callAs(ctx, p, http.MethodPost, "/v1/sales/orders/"+c.OrderID.String()+"/cancel",
			map[string]any{"reason": "an AI assistant's order was not confirmed in time"})
		if err := op.d.DB.InTenantTx(ctx, d.tenant, func(tx pgx.Tx) error {
			after := map[string]any{"order_id": c.OrderID, "order_number": c.OrderNumber}
			if callErr != nil {
				after["error"] = callErr.Error()
				if _, err := tx.Exec(ctx, `UPDATE connect.mcp_confirmations SET error=$2 WHERE id=$1`, c.ID, truncateStr(callErr.Error(), 500)); err != nil {
					return err
				}
			}
			return op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.mcp.confirmation_expired", Resource: "connect.mcp_confirmation",
				ResourceID: c.ID.String(), After: after})
		}); err != nil {
			return err
		}
	}
	return nil
}
