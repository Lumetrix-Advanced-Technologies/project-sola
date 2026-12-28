package closer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Meta's Data Deletion Request Callback and Deauthorize Callback (Facebook Login; App Review requires the first).
//
//	POST /public/v1/closer/meta/data-deletion   form signed_request → {"url": <status page>, "confirmation_code": <code>}
//	POST /public/v1/closer/meta/deauthorize     form signed_request → {"status": "ok"}
//	GET  /public/v1/closer/meta/data-deletion/{code}   the status page (HTML; JSON with Accept: application/json)
//
// The signed request is verified with owletly's Meta app secret (OWLETLY_META_APP_SECRET, D-1676; the simulated
// app's secret in simulator mode when none is configured), HMAC-SHA256 in
// constant time, algorithm checked. The request is recorded (an HMAC of the user id, never the id), the workspaces
// and Facebook logins of that user are looked up and a job erases them: sealed tokens and PINs deleted, webhook
// subscriptions removed where Meta still allows, the connected pages / Instagram accounts / WhatsApp numbers
// disconnected, the login's name and Facebook id replaced. Conversations, customers and orders are the shops'
// business records and stay. Idempotent: the same signed request gives the same confirmation code and is erased once.

const (
	MetaDataDeletionPath = "/public/v1/closer/meta/data-deletion"
	MetaDeauthorizePath  = "/public/v1/closer/meta/deauthorize"
	JobMetaDataDeletion  = "closer.meta_data_deletion"

	deletionKindData   = "data_deletion"
	deletionKindDeauth = "deauthorize"

	deletionReceived  = "received"
	deletionCompleted = "completed"
	deletionFailed    = "failed"

	// public, pre-authentication: per client IP
	metaDeletionRatePerMinute = 30
)

var deletionCodeRe = regexp.MustCompile(`^[A-Z0-9]{20}$`)

// metaDeletion is one request row (no personal data).
type metaDeletion struct {
	ID                 uuid.UUID        `json:"-"`
	ConfirmationCode   string           `json:"confirmation_code"`
	Kind               string           `json:"kind"`
	UserHash           string           `json:"-"`
	LegacyUserHash     string           `json:"-"` // keyed with the Meta app secret (catalogs connected before 2026-12-05)
	IssuedAt           time.Time        `json:"-"`
	Status             string           `json:"status"`
	Targets            []deletionTarget `json:"-"`
	Workspaces         int              `json:"workspaces"`
	LoginsErased       int              `json:"logins_erased"`
	AssetsDisconnected int              `json:"assets_disconnected"`
	CatalogFlagged     int              `json:"catalog_flagged"` // Meta catalog connections (connect) flagged for review
	Attempts           int              `json:"-"`
	LastError          string           `json:"-"`
	RequestedAt        time.Time        `json:"requested_at"`
	CompletedAt        *time.Time       `json:"completed_at,omitempty"`
}

type deletionTarget struct {
	TenantID uuid.UUID `json:"tenant_id"`
	LoginID  uuid.UUID `json:"login_id"`
}

func (s *service) registerDataDeletion() {
	s.d.Jobs.Register(JobMetaDataDeletion, s.runMetaDataDeletion, jobs.WithMaxAttempts(8), jobs.WithTimeout(5*time.Minute))
}

func (m *Module) dataDeletionRoutes(r chi.Router) {
	r.Post("/meta/data-deletion", httpx.H(m.metaDataDeletion(deletionKindData)))
	r.Post("/meta/deauthorize", httpx.H(m.metaDataDeletion(deletionKindDeauth)))
	r.Get("/meta/data-deletion/{code}", httpx.H(m.metaDataDeletionStatus))
}

// metaAppSecretFor is the secret signed requests are verified with ("" = none configured: refuse).
func (s *service) metaDeletionSecret(ctx context.Context) (string, Settings, error) {
	cfg, err := s.settings(ctx, uuid.Nil)
	if err != nil {
		return "", cfg, err
	}
	return s.webhookSecret(cfg), cfg, nil
}

// metaUserHash pseudonymises an app-scoped Facebook user id (2026-12-05): HMAC-SHA256 keyed with OWLETLY_PII_PEPPER,
// the server-side pepper of ADR-0010 (never stored in the database, per environment, rotated by the ADR's procedure),
// over a purpose label and the id. Requests of one user can be told apart and matched to the Meta catalog
// connections they granted (connect keeps this value) without keeping the id. Before 2026-12-05 the key was owletly's
// Meta app secret (legacyUserHash), so rotating the app secret broke the matching of every catalog connected before.
func metaUserHash(pepper, userID string) string {
	m := hmac.New(sha256.New, []byte(pepper))
	m.Write([]byte("owletly:meta:user:v1|" + userID))
	return hex.EncodeToString(m.Sum(nil))
}

// legacyUserHash is the hash keyed with the Meta app secret (before 2026-12-05). It is still computed for each new
// request (with the app secret configured at that moment) so Meta catalog connections that stored it are matched;
// nothing new is stored keyed this way.
func legacyUserHash(appSecret, userID string) string {
	m := hmac.New(sha256.New, []byte("owletly:meta:data-deletion:user:"+appSecret))
	m.Write([]byte(userID))
	return hex.EncodeToString(m.Sum(nil))
}

// userHashes returns the current and the legacy hash of a user id ("" legacy when no app secret is given).
func (s *service) userHashes(appSecret, userID string) (current, legacy string) {
	current = metaUserHash(s.d.Config.PIIPepper, userID)
	if appSecret != "" {
		legacy = legacyUserHash(appSecret, userID)
	}
	return current, legacy
}

// confirmationCode is derived from the request (the same signed request → the same code): 20 characters A-Z2-7.
func confirmationCode(secret, kind, uh string, issuedAt int64) string {
	m := hmac.New(sha256.New, []byte("owletly:meta:data-deletion:code:"+secret))
	fmt.Fprintf(m, "%s|%s|%d", kind, uh, issuedAt)
	return base32.StdEncoding.EncodeToString(m.Sum(nil))[:20]
}

func (s *service) deletionStatusURL(cfg Settings, code string) string {
	base := strings.TrimRight(cfg.MetaPublicBaseURL, "/")
	if base == "" {
		if p, err := ports.Get[contracts.MetaApp](s.d.Ports); err == nil {
			if app, _, err := p.MetaAppConfig(context.Background()); err == nil {
				base = strings.TrimRight(app.PublicBaseURL, "/")
			}
		}
	}
	if base == "" {
		// the API's own origin, which serves /public/v1 (EDGE-7): the checkout's host does not once it is on a static host
		base = strings.TrimRight(s.d.Config.APIBaseURL(), "/")
	}
	return base + MetaDataDeletionPath + "/" + code
}

func (m *Module) metaDataDeletion(kind string) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		s := m.svc
		ctx := r.Context()
		if d, err := cache.RateLimit(ctx, s.d.Cache, "rl:closer:meta_deletion:"+httpx.ClientIP(ctx), cache.PerMinute(metaDeletionRatePerMinute)); err == nil && !d.Allowed {
			w.Header().Set("Retry-After", fmt.Sprint(max(int(d.RetryAfter/time.Second), 1)))
			return apperr.RateLimited("too many requests")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			return apperr.BadRequest("invalid_signed_request", "the signed_request is missing or invalid")
		}
		secret, cfg, err := s.metaDeletionSecret(ctx)
		if err != nil {
			return err
		}
		if secret == "" {
			return apperr.Unavailable(channel.CodeMetaNotConfigured, "Owletly's Meta app is not configured")
		}
		sr, err := channel.ParseSignedRequest(r.PostForm.Get("signed_request"), secret)
		if err != nil {
			s.d.Log.Warn("closer: Meta signed_request rejected", "kind", kind, "ip", httpx.ClientIP(ctx))
			return apperr.BadRequest("invalid_signed_request", "the signed_request is missing or invalid")
		}
		del, err := s.recordMetaDeletion(ctx, kind, secret, sr)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		if kind == deletionKindDeauth {
			return httpx.OK(w, map[string]any{"status": "ok"})
		}
		return httpx.OK(w, map[string]any{"url": s.deletionStatusURL(cfg, del.ConfirmationCode), "confirmation_code": del.ConfirmationCode})
	}
}

// recordMetaDeletion stores the request (idempotent by its confirmation code), finds the user's Facebook logins in
// every workspace and queues the erasure.
func (s *service) recordMetaDeletion(ctx context.Context, kind, secret string, sr channel.SignedRequest) (metaDeletion, error) {
	now := s.now()
	uh, legacy := s.userHashes(secret, sr.UserID)
	code := confirmationCode(secret, kind, uh, sr.IssuedAt)
	var targets []deletionTarget
	var del metaDeletion
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, id FROM closer.meta_logins WHERE kind='facebook' AND external_id=$1 ORDER BY tenant_id, id`, sr.UserID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t deletionTarget
			if err := rows.Scan(&t.TenantID, &t.LoginID); err != nil {
				rows.Close()
				return err
			}
			targets = append(targets, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		tj, _ := json.Marshal(nonNilTargets(targets))
		if _, err := tx.Exec(ctx, `INSERT INTO closer.meta_data_deletions (id, confirmation_code, kind, user_hash, legacy_user_hash,
			issued_at, targets, requested_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8) ON CONFLICT (confirmation_code) DO NOTHING`,
			ids.New(), code, kind, uh, legacy, time.Unix(sr.IssuedAt, 0).UTC(), tj, now); err != nil {
			return err
		}
		if del, err = getDeletion(ctx, tx, code, true); err != nil {
			return err
		}
		if del.Status == deletionCompleted {
			return nil // already erased: the same answer again
		}
		// a retried request (or one whose user connected again meanwhile) erases what exists now
		merged := mergeTargets(del.Targets, targets)
		mj, _ := json.Marshal(merged)
		if _, err := tx.Exec(ctx, `UPDATE closer.meta_data_deletions SET targets=$2, status='received', updated_at=$3 WHERE id=$1`, del.ID, mj, now); err != nil {
			return err
		}
		_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobMetaDataDeletion, Payload: jobs.MustJSON(map[string]any{"id": del.ID}),
			UniqueKey: "closer:meta_data_deletion:" + del.ID.String()})
		return err
	})
	if err != nil {
		return metaDeletion{}, err
	}
	s.d.Log.Info("closer: Meta data deletion request recorded", "kind", kind, "confirmation_code", code, "workspaces", len(distinctTenants(targets)))
	return del, nil
}

func nonNilTargets(t []deletionTarget) []deletionTarget {
	if t == nil {
		return []deletionTarget{}
	}
	return t
}

func mergeTargets(a, b []deletionTarget) []deletionTarget {
	seen := map[deletionTarget]bool{}
	out := []deletionTarget{}
	for _, x := range append(append([]deletionTarget{}, a...), b...) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func distinctTenants(t []deletionTarget) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, x := range t {
		out[x.TenantID] = true
	}
	return out
}

const deletionCols = `id, confirmation_code, kind, user_hash, issued_at, status, targets, workspaces, logins_erased, assets_disconnected,
	attempts, last_error, requested_at, completed_at, catalog_flagged, legacy_user_hash`

func getDeletion(ctx context.Context, tx pgx.Tx, code string, lock bool) (metaDeletion, error) {
	q := `SELECT ` + deletionCols + ` FROM closer.meta_data_deletions WHERE confirmation_code=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanDeletion(tx.QueryRow(ctx, q, code))
}

func scanDeletion(row pgx.Row) (metaDeletion, error) {
	var d metaDeletion
	var targets []byte
	err := row.Scan(&d.ID, &d.ConfirmationCode, &d.Kind, &d.UserHash, &d.IssuedAt, &d.Status, &targets, &d.Workspaces, &d.LoginsErased,
		&d.AssetsDisconnected, &d.Attempts, &d.LastError, &d.RequestedAt, &d.CompletedAt, &d.CatalogFlagged, &d.LegacyUserHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperr.NotFound("data_deletion_request", nil)
	}
	if err != nil {
		return d, err
	}
	_ = json.Unmarshal(targets, &d.Targets)
	return d, nil
}

// runMetaDataDeletion erases every target of one request (each workspace in its own transactions; idempotent).
func (s *service) runMetaDataDeletion(ctx context.Context, j jobs.Job) error {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := j.Decode(&in); err != nil || in.ID == uuid.Nil {
		return jobs.Permanent(errors.New("closer: bad data deletion job"))
	}
	var del metaDeletion
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		del, err = scanDeletion(tx.QueryRow(ctx, `SELECT `+deletionCols+` FROM closer.meta_data_deletions WHERE id=$1`, in.ID))
		return err
	}); err != nil {
		return err
	}
	if del.Status == deletionCompleted {
		return nil
	}
	logins, assets := 0, 0
	var firstErr error
	// the person's Meta catalog connections (connect): disconnected automatically and flagged for an operator's
	// review with a deadline; the shop's owner is told and reconnects in one click (P2i, NEW-16; connect's setting
	// meta_deletion_auto_disconnect off = flagged only, connect.resolve_privacy_review decides)
	flagged, ferr := s.flagMetaCatalogs(ctx, del)
	if ferr != nil {
		firstErr = ferr
	}
	for _, t := range del.Targets {
		a, err := s.eraseMetaLogin(ctx, t, del)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		logins++
		assets += a
	}
	now := s.now()
	status, lastErr := deletionCompleted, ""
	if firstErr != nil {
		status, lastErr = deletionReceived, truncate(apperr.From(firstErr).Code, 200)
		if j.IsLastAttempt() {
			status = deletionFailed
		}
	}
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var completed *time.Time
		if status == deletionCompleted {
			completed = &now
		}
		_, err := tx.Exec(ctx, `UPDATE closer.meta_data_deletions SET status=$2, workspaces=$3, logins_erased=greatest(logins_erased, $4),
			assets_disconnected=assets_disconnected+$5, attempts=attempts+1, last_error=$6, completed_at=$7, updated_at=$8,
			catalog_flagged=greatest(catalog_flagged, $9) WHERE id=$1`,
			del.ID, status, len(distinctTenants(del.Targets)), logins, assets, lastErr, completed, now, flagged)
		return err
	}); err != nil {
		return err
	}
	if firstErr != nil {
		return firstErr
	}
	return nil
}

// flagMetaCatalogs asks connect (when installed) to flag — and disconnect — the person's Meta catalog connections.
func (s *service) flagMetaCatalogs(ctx context.Context, del metaDeletion) (int, error) {
	rv, err := ports.Get[contracts.MetaCatalogReview](s.d.Ports)
	if err != nil {
		return 0, nil // connect not installed: no catalog connections exist
	}
	flagged := map[contracts.ConnectionRef]bool{}
	for _, h := range []string{del.UserHash, del.LegacyUserHash} { // the legacy hash: catalogs connected before 2026-12-05
		if h == "" {
			continue
		}
		refs, err := rv.FlagMetaCatalogUser(ctx, h, del.ConfirmationCode)
		if err != nil {
			return len(flagged), err
		}
		for _, r := range refs {
			flagged[r] = true
		}
	}
	return len(flagged), nil
}

// eraseMetaLogin disconnects one Facebook login and everything connected with it in one workspace (the same path as
// the owner's disconnect, without the kill-switch refusal: an erasure is not postponed by an incident), then replaces
// the login's name and Facebook id. It returns how many assets it disconnected.
func (s *service) eraseMetaLogin(ctx context.Context, t deletionTarget, del metaDeletion) (int, error) {
	ctx = audit.WithActor(ctx, audit.System("meta:"+del.Kind))
	before := 0
	if err := s.d.DB.InTenantReadTx(ctx, t.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM closer.meta_assets WHERE login_id=$1 AND status <> 'disconnected'`, t.LoginID).Scan(&before)
	}); err != nil {
		return 0, err
	}
	reason := "Meta data deletion request " + del.ConfirmationCode
	if del.Kind == deletionKindDeauth {
		reason = "the Facebook user removed Owletly's app (" + del.ConfirmationCode + ")"
	}
	// the person's identity goes first (the disconnect below audits the login), then everything connected with it
	erased := "erased:" + t.LoginID.String() // unique per login (the user may connect again and be erased again)
	if err := s.d.DB.InTenantTx(ctx, t.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE closer.meta_logins SET external_id=$2, name='', business_id='', scopes='{}', token_type='',
			last_error=$3 WHERE id=$1 AND kind='facebook' AND external_id NOT LIKE 'erased:%'`, t.LoginID, erased, truncate(reason, 500))
		if err != nil || tag.RowsAffected() == 0 { // already erased by an earlier attempt: no second audit entry
			return err
		}
		return s.audit(ctx, tx, "closer.meta_login.erased", "closer.meta_login", t.LoginID.String(), nil,
			map[string]any{"kind": del.Kind, "confirmation_code": del.ConfirmationCode, "assets_disconnected": before})
	}); err != nil {
		return 0, err
	}
	id := t.LoginID
	if _, err := s.disconnectMeta(ctx, t.TenantID, contracts.MetaDisconnectInput{LoginID: &id, Reason: reason}); err != nil && !apperr.IsNotFound(err) {
		return 0, err
	}
	// a login already disconnected before the request still loses its sealed token
	err := s.d.DB.InTenantTx(ctx, t.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE closer.meta_logins SET sealed_token='', token_hint='', key_id='', status='disconnected' WHERE id=$1`, t.LoginID)
		return err
	})
	return before, err
}

// --- the status page ------------------------------------------------------------------------------------------------

var deletionTpl = template.Must(template.New("deletion").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Owletly · data deletion request</title>
<style>
body{font-family:system-ui,sans-serif;background:#f6f7f7;color:#0e2e32;margin:0;padding:24px;line-height:1.5}
main{max-width:560px;margin:0 auto;background:#fff;border-radius:12px;padding:24px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{font-size:20px;margin:0 0 12px} code{background:#eef2f2;padding:2px 6px;border-radius:4px;font-size:15px}
.st{display:inline-block;padding:2px 10px;border-radius:999px;font-weight:600;background:#e7f5ec;color:#14532d}
.st.pending{background:#fff7e0;color:#7a4b00} .st.failed{background:#fdecec;color:#7f1d1d} small{color:#4b5d60}
</style></head><body><main>
{{if .Unknown}}
<h1>Data deletion request not found</h1>
<p>We have no request with this confirmation code. Check the code Facebook showed you, or write to privacy@owletly.com.</p>
{{else}}
<h1>Your data deletion request to Owletly</h1>
<p>Confirmation code: <code>{{.D.ConfirmationCode}}</code></p>
<p>Status: {{if eq .D.Status "completed"}}<span class="st">Completed</span>{{else if eq .D.Status "failed"}}<span class="st failed">Needs attention</span>{{else}}<span class="st pending">In progress</span>{{end}}</p>
<p><small>Received {{.Requested}}{{if .Completed}} · completed {{.Completed}}{{end}}</small></p>
{{if eq .D.Status "completed"}}
<p>Owletly deleted the Facebook access tokens it held for you, removed your name and Facebook ID from its records and
disconnected the Facebook Pages, Instagram accounts and WhatsApp numbers you had connected
({{.D.AssetsDisconnected}} in {{.D.Workspaces}} {{if eq .D.Workspaces 1}}shop{{else}}shops{{end}}).</p>
{{if .D.CatalogFlagged}}<p>You also connected {{.D.CatalogFlagged}} product {{if eq .D.CatalogFlagged 1}}catalog{{else}}catalogs{{end}} for a shop: Owletly
disconnected your access to {{if eq .D.CatalogFlagged 1}}it{{else}}them{{end}} straight away. The catalog itself belongs to the shop and stays on
Meta (nothing is deleted there); the shop can connect it again through another administrator, and our team checks
each such disconnection with the shop.</p>{{end}}
{{else if eq .D.Status "failed"}}
<p>We could not finish deleting your data automatically. Our team has been alerted; write to privacy@owletly.com with
this code and we will complete it.</p>
{{else}}
<p>We are deleting the Facebook access tokens Owletly holds for you and disconnecting what you connected. This usually
takes a few minutes; refresh this page to see the result.</p>
{{end}}
<p><small>What stays, and why: messages customers sent to a shop and the shop's orders are that business's own records
(it needs them for accounting, delivery and its customers), so they stay with the shop. Ask the shop to delete them, or
write to privacy@owletly.com.</small></p>
{{end}}
</main></body></html>`))

func (m *Module) metaDataDeletionStatus(w http.ResponseWriter, r *http.Request) error {
	s := m.svc
	ctx := r.Context()
	if d, err := cache.RateLimit(ctx, s.d.Cache, "rl:closer:meta_deletion_status:"+httpx.ClientIP(ctx), cache.PerMinute(120)); err == nil && !d.Allowed {
		return apperr.RateLimited("too many requests")
	}
	code := strings.ToUpper(strings.TrimSpace(chi.URLParam(r, "code")))
	var del metaDeletion
	err := errors.New("unknown")
	if deletionCodeRe.MatchString(code) {
		err = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var gerr error
			del, gerr = getDeletion(ctx, tx, code, false)
			return gerr
		})
	}
	if err != nil && !apperr.IsNotFound(err) && err.Error() != "unknown" {
		return err
	}
	unknown := err != nil
	if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
		w.Header().Set("Cache-Control", "no-store")
		if unknown {
			return apperr.NotFound("data_deletion_request", nil)
		}
		return httpx.OK(w, del)
	}
	consentHeaders(w)
	view := struct {
		Unknown              bool
		D                    metaDeletion
		Requested, Completed string
	}{Unknown: unknown, D: del, Requested: del.RequestedAt.Format("2 January 2006, 15:04 UTC")}
	if del.CompletedAt != nil {
		view.Completed = del.CompletedAt.Format("2 January 2006, 15:04 UTC")
	}
	var buf bytes.Buffer
	if err := deletionTpl.Execute(&buf, view); err != nil {
		return apperr.Internal(err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if unknown {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write(buf.Bytes())
	return nil
}
