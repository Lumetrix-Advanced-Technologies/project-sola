package identity

// Privacy requests (E7, 2026-12-23; security.md §6.7, kb/runbooks/privacy.md). This file is "Close workspace" and the
// wiring of both privacy requests into the module:
//
//   - An owner asks to close the workspace (POST /v1/identity/privacy/closure). The request is confirmed from an
//     email (a single-use 24-hour token; POST /public/v1/identity/privacy/closure/confirm), which schedules the
//     deletion 30 days later and tells every owner. Until then the workspace works as before and the owner (console)
//     or an operator (privacy@, ops Privacy page) can cancel it.
//   - On the day, the hourly job identity.privacy_purge_due closes access (the tenant is archived), unlinks the
//     export archives and deletes every row of the workspace with devprune.DeleteWorkspaceWith on the OWNER
//     connection (books' posted ledger is immutable for the runtime role), keeping Owletly's own invoices to the
//     merchant and their tax records for the statutory period (closureKeep; security.md §6.3, §6.5). The tenant row
//     is kept and anonymised (the kept rows reference it), the people who were members of nothing else are deleted.
//   - Operators see every closure and export (contracts.PrivacyOps; ops Privacy page). The closure row outlives the
//     purge (workspace_id, not tenant_id: migration 0020) so what was deleted, when and what was kept stays visible.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// JobPurgeDue runs the purge of every closure whose 30 days passed (hourly).
const JobPurgeDue = "identity.privacy_purge_due"

const (
	closureConfirmTTL = 24 * time.Hour      // the emailed confirmation link
	closureDelay      = 30 * 24 * time.Hour // confirmation → deletion
	// consolePrivacyPath is the console page of both requests (apps/console/src/pages/settings/PrivacyPage.tsx); the
	// confirmation link opens it with ?closure=<token>.
	consolePrivacyPath = "/settings/privacy"
)

// closureKeep lists the tables a closed workspace leaves behind for the statutory period (security.md §6.3 "Ledger
// and invoices"): Owletly's own invoices to the merchant, their credits and refunds, the gapless numbering and the
// monthly revenue figures the tax returns were made from. devprune.KeepClosure adds what they reference
// (billing.subscriptions). The merchant's own books leave with the merchant (the export) and are deleted.
var closureKeep = []string{"billing.invoices", "billing.credit_notes", "billing.payment_refunds", "billing.invoice_sequences", "billing.revenue_months"}

// confirmRate limits closure confirmations per client address (on top of the per-IP limit every /public route has):
// the token is 256 random bits, so this is about noise, not guessing.
var confirmRate = cache.Rate{Limit: 10, Per: time.Hour, Burst: 10}

// WorkspaceClosure is a closure as the console sees it (GET /v1/identity/privacy, POST/DELETE /v1/identity/privacy/closure).
type WorkspaceClosure struct {
	Status       string     `json:"status"` // pending_confirmation | scheduled | purging | done | cancelled
	RequestedAt  time.Time  `json:"requested_at"`
	ConfirmedAt  *time.Time `json:"confirmed_at,omitempty"`
	ScheduledFor *time.Time `json:"scheduled_for,omitempty"`
	CancelledAt  *time.Time `json:"cancelled_at,omitempty"`
	CancelledBy  string     `json:"cancelled_by,omitempty"` // "owner" or "operator"
	Reason       string     `json:"reason,omitempty"`
	// ConfirmExpiresAt: how long the emailed link works (pending_confirmation only).
	ConfirmExpiresAt *time.Time `json:"confirm_expires_at,omitempty"`
}

// PrivacyView is GET /v1/identity/privacy: the workspace's privacy requests.
type PrivacyView struct {
	Export  *WorkspaceExport  `json:"export"`  // the most recent export (nil when none)
	Closure *WorkspaceClosure `json:"closure"` // the current closure (nil when none or cancelled)
	// ExportNextAllowedAt: when the next export can be requested (nil = now).
	ExportNextAllowedAt *time.Time `json:"export_next_allowed_at,omitempty"`
	// Kept names what a closure leaves behind (so the owner reads it before confirming).
	Kept []string `json:"kept"`
}

// ClosureInput is POST /v1/identity/privacy/closure.
type ClosureInput struct {
	Reason string `json:"reason"` // optional, at most 500 characters
}

// ConfirmClosureInput is POST /public/v1/identity/privacy/closure/confirm.
type ConfirmClosureInput struct {
	Token string `json:"token"`
}

// closureRow is identity.workspace_closures.
type closureRow struct {
	WorkspaceID      uuid.UUID
	Slug             string
	RequestedBy      uuid.UUID
	RequestedAt      time.Time
	Reason           string
	ConfirmDigest    string
	ConfirmExpiresAt *time.Time
	ConfirmedAt      *time.Time
	ScheduledFor     *time.Time
	CancelledAt      *time.Time
	CancelledBy      string
	CancelReason     string
	StartedAt        *time.Time
	ExecutedAt       *time.Time
	Status           string
	RowsDeleted      int64
	Kept             []string
	Error            string
	// Members: who belonged to the workspace when access closed (migration 0021). The purge deletes the memberships
	// before the people, in separate transactions; a resumed purge reads this instead of the rows that are gone.
	// Cleared once the purge is done.
	Members   []closureMember
	CreatedAt time.Time
	UpdatedAt time.Time
}

// closureMember is one entry of closureRow.Members.
type closureMember struct {
	UserID uuid.UUID `json:"user_id"`
	Email  string    `json:"email,omitempty"`
	Name   string    `json:"name,omitempty"`
	Owner  bool      `json:"owner,omitempty"`
}

func (c closureRow) open() bool {
	return c.Status == contracts.ClosurePendingConfirmation || c.Status == contracts.ClosureScheduled || c.Status == contracts.ClosurePurging
}

const closureCols = `workspace_id, slug, requested_by, requested_at, reason, confirm_digest, confirm_expires_at, confirmed_at, scheduled_for,
	cancelled_at, cancelled_by, cancel_reason, started_at, executed_at, status, rows_deleted, kept, error, members, created_at, updated_at`

func scanClosure(row pgx.Row) (closureRow, error) {
	var c closureRow
	err := row.Scan(&c.WorkspaceID, &c.Slug, &c.RequestedBy, &c.RequestedAt, &c.Reason, &c.ConfirmDigest, &c.ConfirmExpiresAt, &c.ConfirmedAt,
		&c.ScheduledFor, &c.CancelledAt, &c.CancelledBy, &c.CancelReason, &c.StartedAt, &c.ExecutedAt, &c.Status, &c.RowsDeleted, &c.Kept,
		&c.Error, &c.Members, &c.CreatedAt, &c.UpdatedAt)
	if c.Kept == nil {
		c.Kept = []string{}
	}
	return c, err
}

// closureByWorkspace loads a workspace's closure row (platform transaction); ok=false when it never asked.
func (store) closureByWorkspace(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (closureRow, bool, error) {
	q := `SELECT ` + closureCols + ` FROM identity.workspace_closures WHERE workspace_id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanClosure(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// closureByDigest finds the pending closure an emailed token belongs to (platform transaction).
func (store) closureByDigest(ctx context.Context, tx pgx.Tx, digest string) (closureRow, bool, error) {
	c, err := scanClosure(tx.QueryRow(ctx, `SELECT `+closureCols+` FROM identity.workspace_closures
		WHERE confirm_digest = $1 AND status = $2 FOR UPDATE`, digest, contracts.ClosurePendingConfirmation))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// upsertClosure writes the row (one per workspace: a new request after a cancellation reuses it).
func (store) upsertClosure(ctx context.Context, tx pgx.Tx, c closureRow) error {
	members := c.Members
	if members == nil {
		members = []closureMember{} // '[]', never 'null'
	}
	_, err := tx.Exec(ctx, `INSERT INTO identity.workspace_closures (`+closureCols+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
		ON CONFLICT (workspace_id) DO UPDATE SET slug=EXCLUDED.slug, requested_by=EXCLUDED.requested_by, requested_at=EXCLUDED.requested_at,
		  reason=EXCLUDED.reason, confirm_digest=EXCLUDED.confirm_digest, confirm_expires_at=EXCLUDED.confirm_expires_at,
		  confirmed_at=EXCLUDED.confirmed_at, scheduled_for=EXCLUDED.scheduled_for, cancelled_at=EXCLUDED.cancelled_at,
		  cancelled_by=EXCLUDED.cancelled_by, cancel_reason=EXCLUDED.cancel_reason, started_at=EXCLUDED.started_at,
		  executed_at=EXCLUDED.executed_at, status=EXCLUDED.status, rows_deleted=EXCLUDED.rows_deleted, kept=EXCLUDED.kept,
		  error=EXCLUDED.error, members=EXCLUDED.members, updated_at=EXCLUDED.updated_at`,
		c.WorkspaceID, c.Slug, c.RequestedBy, c.RequestedAt, c.Reason, c.ConfirmDigest, c.ConfirmExpiresAt, c.ConfirmedAt, c.ScheduledFor,
		c.CancelledAt, c.CancelledBy, c.CancelReason, c.StartedAt, c.ExecutedAt, c.Status, c.RowsDeleted, c.Kept, c.Error, members, c.CreatedAt, c.UpdatedAt)
	return err
}

// listClosures is every closure, the ones in progress first then the most recent (platform transaction; ops).
func (store) listClosures(ctx context.Context, tx pgx.Tx, status []string, limit int) ([]closureRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+closureCols+` FROM identity.workspace_closures
		WHERE cardinality($1::text[]) = 0 OR status = ANY($1)
		ORDER BY (status IN ('purging', 'scheduled', 'pending_confirmation')) DESC, updated_at DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []closureRow
	for rows.Next() {
		c, err := scanClosure(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// dueClosures lists the closures to purge: scheduled ones whose day came, and purging ones waiting to be retried.
func (store) dueClosures(ctx context.Context, tx pgx.Tx, now time.Time) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT workspace_id FROM identity.workspace_closures
		WHERE (status = $1 AND scheduled_for <= $3) OR status = $2 ORDER BY scheduled_for LIMIT 20`,
		contracts.ClosureScheduled, contracts.ClosurePurging, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// tenantExportOIDs lists the export archives of a workspace (platform transaction), to unlink before the purge.
func (store) tenantExportOIDs(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]uint32, error) {
	rows, err := tx.Query(ctx, `SELECT archive_oid FROM identity.workspace_exports WHERE tenant_id = $1 AND archive_oid IS NOT NULL`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	for rows.Next() {
		var oid uint32
		if err := rows.Scan(&oid); err != nil {
			return nil, err
		}
		out = append(out, oid)
	}
	return out, rows.Err()
}

// --- the owner's requests -----------------------------------------------------------------------------------------

func (s *service) closureView(c closureRow) *WorkspaceClosure {
	v := &WorkspaceClosure{Status: c.Status, RequestedAt: c.RequestedAt, ConfirmedAt: c.ConfirmedAt, ScheduledFor: c.ScheduledFor,
		CancelledAt: c.CancelledAt, Reason: c.Reason}
	switch c.CancelledBy {
	case "", "owner":
		v.CancelledBy = c.CancelledBy
	default:
		v.CancelledBy = "operator" // never the operator's name to the merchant
	}
	if c.Status == contracts.ClosurePendingConfirmation {
		v.ConfirmExpiresAt = c.ConfirmExpiresAt
	}
	return v
}

// Privacy is GET /v1/identity/privacy (owners).
func (s *service) Privacy(ctx context.Context, p httpx.Principal) (PrivacyView, error) {
	if err := requireOwnerUser(p); err != nil {
		return PrivacyView{}, err
	}
	out := PrivacyView{Kept: append([]string(nil), closureKeep...)}
	x, err := s.latestExportView(ctx, p.TenantID)
	if err != nil {
		return out, err
	}
	out.Export = x
	if x != nil && x.Status != contracts.ExportFailed {
		if next := x.RequestedAt.Add(exportInterval); s.d.Clock.Now().Before(next) {
			out.ExportNextAllowedAt = &next
		}
	}
	err = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		c, ok, err := s.st.closureByWorkspace(ctx, tx, p.TenantID, false)
		if err != nil || !ok || c.Status == contracts.ClosureCancelled {
			return err
		}
		out.Closure = s.closureView(c)
		return nil
	})
	return out, err
}

// RequestClosure is POST /v1/identity/privacy/closure: records the request and emails the requesting owner a
// confirmation link (409 closure_exists while one is pending, scheduled or running).
func (s *service) RequestClosure(ctx context.Context, p httpx.Principal, in ClosureInput) (*WorkspaceClosure, error) {
	if err := requireOwnerUser(p); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 500 {
		return nil, apperr.Invalid("reason too long", apperr.Field("reason", "too_long", "at most 500 characters"))
	}
	token, digest, err := newLinkToken()
	if err != nil {
		return nil, err
	}
	t, err := s.d.Platform.Tenancy.GetTenant(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	now := s.d.Clock.Now()
	expires := now.Add(closureConfirmTTL)
	c := closureRow{WorkspaceID: p.TenantID, Slug: t.Slug, RequestedBy: p.UserID, RequestedAt: now, Reason: in.Reason, ConfirmDigest: digest,
		ConfirmExpiresAt: &expires, Status: contracts.ClosurePendingConfirmation, Kept: []string{}, CreatedAt: now, UpdatedAt: now}
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		prev, ok, err := s.st.closureByWorkspace(ctx, tx, p.TenantID, true)
		if err != nil {
			return err
		}
		if ok && prev.open() {
			// a fresh link for a request still waiting for its confirmation (the first email may be lost); anything
			// further along is refused
			if prev.Status != contracts.ClosurePendingConfirmation || prev.RequestedBy != p.UserID {
				return apperr.Conflict("closure_exists", "this workspace is already being closed ("+prev.Status+"); cancel that first").
					WithMeta("status", prev.Status)
			}
			c.CreatedAt = prev.CreatedAt
		}
		if ok && !prev.open() {
			c.CreatedAt = prev.CreatedAt
		}
		if err := s.st.upsertClosure(ctx, tx, c); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &p.TenantID, Action: "identity.workspace.closure_requested",
			Resource: "identity.workspace_closure", ResourceID: p.TenantID.String(), After: map[string]any{"status": c.Status, "reason": in.Reason}})
	})
	if err != nil {
		return nil, err
	}
	if n, ok := s.notifier(); ok {
		when := expires.UTC().Format("2006-01-02 15:04") + " UTC"
		if _, err := n.Notify(ctx, p.TenantID, contracts.Notice{Template: "generic_alert", Audience: contracts.NoticeUser, UserID: p.UserID,
			Data: map[string]string{
				"title":        "Confirm closing your Owletly workspace",
				"title_bn":     "আপনার Owletly ওয়ার্কস্পেস বন্ধ করা নিশ্চিত করুন",
				"body":         "You asked to close the workspace " + t.Name + ". Confirm it with the button below (the link works until " + when + "). Once confirmed, everything in the workspace is deleted 30 days later; until then any owner can cancel from Settings → Privacy. Owletly keeps its invoices to you for the statutory period.",
				"body_bn":      "আপনি " + t.Name + " ওয়ার্কস্পেসটি বন্ধ করতে চেয়েছেন। নিচের বোতামে নিশ্চিত করুন (লিংকটি " + when + " পর্যন্ত কাজ করবে)। নিশ্চিত করার ৩০ দিন পরে ওয়ার্কস্পেসের সবকিছু মুছে যাবে; তার আগে যেকোনো মালিক Settings → Privacy থেকে বাতিল করতে পারেন।",
				"action_url":   s.consoleURL(ctx) + consolePrivacyPath + "?closure=" + token,
				"action_label": "Confirm closing the workspace",
			}}); err != nil {
			s.d.Log.Warn("identity: closure confirmation not emailed", "tenant", p.TenantID, "code", apperr.From(err).Code)
		}
	} else {
		s.d.Log.Warn("identity: no notifier: the closure confirmation link cannot be emailed", "tenant", p.TenantID)
	}
	return s.closureView(c), nil
}

// ConfirmClosure is POST /public/v1/identity/privacy/closure/confirm: the emailed token schedules the deletion 30
// days later. Every refusal is the same 401 invalid_token (no session: the link is the capability).
func (s *service) ConfirmClosure(ctx context.Context, in ConfirmClosureInput) (*WorkspaceClosure, error) {
	if ip := httpx.ClientIP(ctx); ip != "" {
		if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:closure_confirm:ip:"+ip, confirmRate); err == nil && !d.Allowed {
			return nil, apperr.RateLimited("too many attempts; try again later").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
		}
	}
	token := strings.TrimSpace(in.Token)
	if !validLinkToken(token) {
		return nil, errInvalidLink()
	}
	now := s.d.Clock.Now()
	var c closureRow
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var ok bool
		var err error
		c, ok, err = s.st.closureByDigest(ctx, tx, hashLinkToken(token))
		if err != nil {
			return err
		}
		if !ok || c.ConfirmExpiresAt == nil || !now.Before(*c.ConfirmExpiresAt) {
			return errInvalidLink()
		}
		scheduled := now.Add(closureDelay)
		c.ConfirmDigest, c.ConfirmExpiresAt, c.ConfirmedAt, c.ScheduledFor, c.Status, c.UpdatedAt = "", nil, &now, &scheduled, contracts.ClosureScheduled, now
		if err := s.st.upsertClosure(ctx, tx, c); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &c.WorkspaceID, Action: "identity.workspace.closure_confirmed",
			Resource: "identity.workspace_closure", ResourceID: c.WorkspaceID.String(), Actor: audit.System("email-link"), IP: httpx.ClientIP(ctx), At: now,
			After: map[string]any{"status": c.Status, "scheduled_for": scheduled.UTC().Format(time.RFC3339)}})
	})
	if err != nil {
		return nil, err
	}
	s.noticeClosure(ctx, c.WorkspaceID, "closure_scheduled:"+c.ScheduledFor.UTC().Format(time.RFC3339),
		"Your Owletly workspace will be deleted on "+c.ScheduledFor.UTC().Format("2 January 2006"),
		"আপনার Owletly ওয়ার্কস্পেস "+c.ScheduledFor.UTC().Format("2006-01-02")+" তারিখে মুছে যাবে",
		"An owner confirmed closing this workspace. Everything in it is deleted on that day; until then any owner can cancel from Settings → Privacy, and you can download an export of your data from the same page. Owletly keeps its invoices to you for the statutory period.",
		"একজন মালিক এই ওয়ার্কস্পেস বন্ধ করা নিশ্চিত করেছেন। সেই দিন এর সবকিছু মুছে যাবে; তার আগে যেকোনো মালিক Settings → Privacy থেকে বাতিল করতে পারেন এবং একই পাতা থেকে আপনার ডেটার এক্সপোর্ট নামাতে পারেন।")
	return s.closureView(c), nil
}

// CancelClosure is DELETE /v1/identity/privacy/closure (owner): a pending or scheduled closure is cancelled (409
// closure_not_cancellable once the purge has started, 404 when there is none).
func (s *service) CancelClosure(ctx context.Context, p httpx.Principal) (*WorkspaceClosure, error) {
	if err := requireOwnerUser(p); err != nil {
		return nil, err
	}
	c, err := s.cancelClosure(ctx, p.TenantID, "owner", "", p.Actor())
	if err != nil {
		return nil, err
	}
	s.noticeClosure(ctx, c.WorkspaceID, "closure_cancelled:"+c.CancelledAt.UTC().Format(time.RFC3339),
		"Closing your Owletly workspace was cancelled", "আপনার Owletly ওয়ার্কস্পেস বন্ধ করা বাতিল হয়েছে",
		"An owner cancelled the request to close this workspace. Nothing is deleted.", "একজন মালিক এই ওয়ার্কস্পেস বন্ধ করার অনুরোধ বাতিল করেছেন। কিছুই মুছে যায়নি।")
	return s.closureView(c), nil
}

func (s *service) cancelClosure(ctx context.Context, workspaceID uuid.UUID, by, reason string, actor audit.Actor) (closureRow, error) {
	now := s.d.Clock.Now()
	var c closureRow
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var ok bool
		var err error
		c, ok, err = s.st.closureByWorkspace(ctx, tx, workspaceID, true)
		if err != nil {
			return err
		}
		if !ok || c.Status == contracts.ClosureCancelled {
			return apperr.NotFound("closure", workspaceID)
		}
		if c.Status != contracts.ClosurePendingConfirmation && c.Status != contracts.ClosureScheduled {
			return apperr.Conflict("closure_not_cancellable", "the deletion has started ("+c.Status+"); it cannot be cancelled").WithMeta("status", c.Status)
		}
		before := c.Status
		c.Status, c.CancelledAt, c.CancelledBy, c.CancelReason, c.ConfirmDigest, c.ConfirmExpiresAt, c.UpdatedAt = contracts.ClosureCancelled, &now, by, reason, "", nil, now
		if err := s.st.upsertClosure(ctx, tx, c); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &workspaceID, Action: "identity.workspace.closure_cancelled",
			Resource: "identity.workspace_closure", ResourceID: workspaceID.String(), Actor: actor, At: now,
			Before: map[string]any{"status": before}, After: map[string]any{"status": c.Status, "by": by, "reason": reason}})
	})
	return c, err
}

// noticeClosure tells every owner of the workspace about a closure step (best effort).
func (s *service) noticeClosure(ctx context.Context, tenantID uuid.UUID, dedupe, title, titleBn, body, bodyBn string) {
	n, ok := s.notifier()
	if !ok {
		return
	}
	if _, err := n.Notify(ctx, tenantID, contracts.Notice{Template: "generic_alert", Audience: contracts.NoticeOwners,
		DedupeKey: "identity." + dedupe + ":" + tenantID.String(),
		Data: map[string]string{"title": title, "title_bn": titleBn, "body": body, "body_bn": bodyBn,
			"action_path": consolePrivacyPath, "action_label": "Open Privacy settings"}}); err != nil {
		s.d.Log.Warn("identity: owners not told about the closure", "tenant", tenantID, "code", apperr.From(err).Code)
	}
}

// --- the purge --------------------------------------------------------------------------------------------------

// purgeConn is the OWNER connection a purge runs on (devprune.CheckOwner): opened on first use from
// OWLETLY_MIGRATE_DATABASE_URL (in dev the compose superuser of OWLETLY_DATABASE_URL). Tests replace it
// (SetPurgeDB). A worker without the owner URL leaves every due closure in "purging" with the reason shown to the
// operators, and the hourly job tries again (kb/runbooks/privacy.md).
type purgeConn struct {
	mu   sync.Mutex
	db   *db.DB
	open func(ctx context.Context) (*db.DB, error)
}

func (p *purgeConn) get(ctx context.Context) (*db.DB, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db != nil {
		return p.db, nil
	}
	d, err := p.open(ctx)
	if err != nil {
		return nil, err
	}
	if err := devprune.CheckOwner(ctx, d); err != nil {
		d.Close()
		return nil, err
	}
	p.db = d
	return d, nil
}

// runPurgeDue is the hourly job: every closure whose day came is purged, one after the other; a workspace that
// cannot be purged yet does not stop the others.
func (s *service) runPurgeDue(ctx context.Context, _ jobs.Job) error {
	var due []uuid.UUID
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		due, err = s.st.dueClosures(ctx, tx, s.d.Clock.Now())
		return err
	}); err != nil {
		return err
	}
	var failed int
	for _, id := range due {
		if err := s.purgeWorkspace(ctx, id); err != nil {
			failed++
			s.d.Log.Error("identity: workspace purge", "workspace", id, "err", err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("identity: %d of %d due closure(s) could not be purged", failed, len(due))
	}
	return nil
}

// purgeWorkspace closes access, then deletes the workspace. Idempotent: a closure already done is left alone, a
// purge that stopped half-way (the owner connection missing, the worker gone between the rows and the people) is
// resumed from the closure row, which remembers the members (migration 0021) once their rows may be gone.
func (s *service) purgeWorkspace(ctx context.Context, id uuid.UUID) error {
	now := s.d.Clock.Now()
	var c closureRow
	// 1. close access: the tenant is archived (every request answers 403 tenant_archived; sessions end), the members
	//    are recorded and the closure moves to "purging"
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var ok bool
		var err error
		c, ok, err = s.st.closureByWorkspace(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !ok || (c.Status != contracts.ClosureScheduled && c.Status != contracts.ClosurePurging) {
			return nil
		}
		if c.Status == contracts.ClosureScheduled && (c.ScheduledFor == nil || now.Before(*c.ScheduledFor)) {
			return nil
		}
		if c.Status == contracts.ClosurePurging && len(c.Members) > 0 {
			return nil // a resume: the members as they were when access closed
		}
		if c.Members, err = closureMembers(ctx, tx, id); err != nil {
			return err
		}
		c.UpdatedAt = now
		if c.Status == contracts.ClosurePurging { // a resume of a purge recorded before 0021, its rows still there
			return s.st.upsertClosure(ctx, tx, c)
		}
		c.Status, c.StartedAt = contracts.ClosurePurging, &now
		if err := s.st.upsertClosure(ctx, tx, c); err != nil {
			return err
		}
		archived := tenancy.StatusArchived
		if _, _, err := s.d.Platform.Tenancy.UpdateTenantTx(ctx, tx, id, tenancy.TenantPatch{Status: &archived}); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &id, Action: "identity.workspace.purge_started", Resource: "identity.workspace_closure",
			ResourceID: id.String(), Actor: audit.System("identity"), At: now, After: map[string]any{"status": c.Status, "members": len(c.Members)}})
	})
	if err != nil || c.Status != contracts.ClosurePurging {
		return err
	}
	members := make([]uuid.UUID, 0, len(c.Members))
	var owners []closureMember // who to tell afterwards; their rows are about to go
	for _, m := range c.Members {
		members = append(members, m.UserID)
		if m.Owner && m.Email != "" {
			owners = append(owners, m)
		}
	}
	s.d.Platform.Tenancy.Invalidate()
	for _, uid := range members {
		s.forgetPrincipal(ctx, uid, id)
	}
	// 2. the owner connection
	owner, err := s.purge.get(ctx)
	if err != nil {
		return s.closureWaits(ctx, c, "waiting for the owner database connection: "+err.Error())
	}
	keep, err := devprune.KeepClosure(ctx, owner, closureKeep)
	if err != nil {
		return s.closureWaits(ctx, c, "listing the tables to keep: "+err.Error())
	}
	// 3. the export archives (large objects belong to the runtime role: unlinked on the runtime connection)
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		oids, err := s.st.tenantExportOIDs(ctx, tx, id)
		for _, oid := range oids {
			oid := oid
			unlinkArchive(ctx, tx, &oid)
		}
		return err
	}); err != nil {
		return s.closureWaits(ctx, c, "unlinking the export archives: "+err.Error())
	}
	// 4. every row of the workspace, the tenant row kept for what stays
	n, err := devprune.DeleteWorkspaceWith(ctx, owner, id, devprune.PurgeOptions{Keep: keep, KeepTenant: true})
	if err != nil {
		return s.closureWaits(ctx, c, "deleting the rows: "+err.Error())
	}
	// 5. the tenant row anonymised, the people who were members of nothing else deleted, the closure done
	done := s.d.Clock.Now()
	var usersGone int64
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE platform.tenants SET name = 'Closed workspace', slug = $2, status = $3,
			metadata = coalesce(metadata, '{}'::jsonb) || jsonb_build_object('closed_at', $4::text, 'closed_slug_was', slug::text), updated_at = $5 WHERE id = $1`,
			id, "closed-"+strings.ReplaceAll(id.String(), "-", "")[:12], tenancy.StatusArchived, done.UTC().Format(time.RFC3339), done); err != nil {
			return fmt.Errorf("anonymise the tenant: %w", err)
		}
		if len(members) > 0 {
			tag, err := tx.Exec(ctx, `DELETE FROM identity.users u WHERE u.id = ANY($1) AND NOT u.is_platform_admin
				AND NOT EXISTS (SELECT 1 FROM identity.memberships m WHERE m.user_id = u.id)`, members)
			if err != nil {
				return fmt.Errorf("delete the members: %w", err)
			}
			usersGone = tag.RowsAffected()
		}
		c.Status, c.ExecutedAt, c.RowsDeleted, c.Kept, c.Error, c.UpdatedAt = contracts.ClosureDone, &done, n, keep, "", done
		c.Members = nil // the people are gone; the row keeps nothing about them
		if err := s.st.upsertClosure(ctx, tx, c); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &id, Action: "identity.workspace.closed", Resource: "identity.workspace_closure",
			ResourceID: id.String(), Actor: audit.System("identity"), At: done,
			After: map[string]any{"rows_deleted": n, "users_deleted": usersGone, "kept": keep, "slug_was": c.Slug}})
	})
	if err != nil {
		return s.closureWaits(ctx, c, "recording the purge: "+err.Error())
	}
	s.d.Platform.Tenancy.Invalidate()
	for _, uid := range members {
		s.forgetPrincipal(ctx, uid, uuid.Nil)
	}
	if n, ok := s.notifier(); ok {
		for _, o := range owners {
			if o.Email == "" {
				continue
			}
			if _, err := n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "generic_alert", Audience: contracts.NoticeEmail, Email: o.Email, Name: o.Name,
				DedupeKey: "identity.closure_done:" + id.String() + ":" + o.Email,
				Data: map[string]string{
					"title":    "Your Owletly workspace has been deleted",
					"title_bn": "আপনার Owletly ওয়ার্কস্পেস মুছে ফেলা হয়েছে",
					"body":     "The workspace " + c.Slug + " and everything in it were deleted as requested. Owletly keeps its invoices to you for the statutory period, and a record that this request was completed.",
					"body_bn":  c.Slug + " ওয়ার্কস্পেস এবং এর সবকিছু অনুরোধ অনুযায়ী মুছে ফেলা হয়েছে। Owletly আইনগত সময়কালের জন্য আপনাকে দেওয়া ইনভয়েসগুলি রাখে।",
				}}); err != nil {
				s.d.Log.Warn("identity: owner not told the workspace was deleted", "workspace", id, "code", apperr.From(err).Code)
			}
		}
	}
	s.d.Log.Info("identity: workspace closed", "workspace", id, "rows_deleted", n, "users_deleted", usersGone, "kept", len(keep))
	return nil
}

// closureMembers lists the workspace's members as the purge needs them: who to delete afterwards (members of nothing
// else) and which owners to tell.
func closureMembers(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]closureMember, error) {
	rows, err := tx.Query(ctx, `SELECT m.user_id, u.email::text, u.name, $2 = ANY(m.roles) FROM identity.memberships m
		JOIN identity.users u ON u.id = m.user_id WHERE m.tenant_id = $1 ORDER BY m.user_id`, id, rbac.Owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []closureMember{}
	for rows.Next() {
		var m closureMember
		if err := rows.Scan(&m.UserID, &m.Email, &m.Name, &m.Owner); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// closureWaits records why a purge stopped (the operators act on it) and returns the cause; the hourly job retries.
func (s *service) closureWaits(ctx context.Context, c closureRow, why string) error {
	now := s.d.Clock.Now()
	c.Error, c.UpdatedAt = why, now
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.st.upsertClosure(ctx, tx, c) }); err != nil {
		return fmt.Errorf("%s (and recording it: %v)", why, err)
	}
	return errors.New(why)
}

// --- the operators' view (contracts.PrivacyOps) --------------------------------------------------------------------

type privacyOps struct{ s *service }

var _ contracts.PrivacyOps = privacyOps{}

func closureOpsView(c closureRow) contracts.WorkspaceClosureView {
	return contracts.WorkspaceClosureView{WorkspaceID: c.WorkspaceID, Slug: c.Slug, Status: c.Status, RequestedBy: c.RequestedBy, RequestedAt: c.RequestedAt,
		ConfirmedAt: c.ConfirmedAt, ScheduledFor: c.ScheduledFor, CancelledAt: c.CancelledAt, CancelledBy: c.CancelledBy, CancelReason: c.CancelReason,
		StartedAt: c.StartedAt, ExecutedAt: c.ExecutedAt, RowsDeleted: c.RowsDeleted, Kept: c.Kept, Reason: c.Reason, Error: c.Error, UpdatedAt: c.UpdatedAt}
}

func (p privacyOps) ListWorkspaceClosures(ctx context.Context, q contracts.ClosureQuery) ([]contracts.WorkspaceClosureView, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	status := []string{}
	for _, st := range q.Status {
		switch st {
		case contracts.ClosurePendingConfirmation, contracts.ClosureScheduled, contracts.ClosurePurging, contracts.ClosureDone, contracts.ClosureCancelled:
			status = append(status, st)
		default:
			return nil, apperr.Invalid("unknown status", apperr.Field("status", "invalid", "pending_confirmation | scheduled | purging | done | cancelled"))
		}
	}
	out := []contracts.WorkspaceClosureView{}
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := p.s.st.listClosures(ctx, tx, status, limit)
		for _, c := range rows {
			out = append(out, closureOpsView(c))
		}
		return err
	})
	return out, err
}

func (p privacyOps) ListWorkspaceExports(ctx context.Context, limit int) ([]contracts.WorkspaceExportView, error) {
	return p.s.listExportsForOps(ctx, limit)
}

func (p privacyOps) CancelWorkspaceClosure(ctx context.Context, workspaceID uuid.UUID, by, reason string) (contracts.WorkspaceClosureView, error) {
	by, reason = strings.TrimSpace(by), strings.TrimSpace(reason)
	if by == "" || reason == "" {
		return contracts.WorkspaceClosureView{}, apperr.Invalid("who and why are required",
			apperr.Field("by", "required", "the operator"), apperr.Field("reason", "required", "the ticket or the owner's message"))
	}
	actor := audit.ActorFrom(ctx)
	if actor.Type == "" {
		actor = audit.Actor{Type: audit.ActorPlatformAdmin, ID: by, Name: by}
	}
	c, err := p.s.cancelClosure(ctx, workspaceID, "operator:"+by, reason, actor)
	if err != nil {
		return contracts.WorkspaceClosureView{}, err
	}
	p.s.noticeClosure(ctx, c.WorkspaceID, "closure_cancelled:"+c.CancelledAt.UTC().Format(time.RFC3339),
		"Closing your Owletly workspace was cancelled", "আপনার Owletly ওয়ার্কস্পেস বন্ধ করা বাতিল হয়েছে",
		"The Owletly team cancelled the request to close this workspace, as asked. Nothing is deleted.", "অনুরোধ অনুযায়ী Owletly টিম এই ওয়ার্কস্পেস বন্ধ করার অনুরোধ বাতিল করেছে। কিছুই মুছে যায়নি।")
	return closureOpsView(c), nil
}

// --- wiring -----------------------------------------------------------------------------------------------------

// initPrivacy registers the jobs and the operators' port (called from Init).
func (m *Module) initPrivacy(d *module.Deps) {
	s := m.svc
	s.purge = &purgeConn{open: func(ctx context.Context) (*db.DB, error) {
		return db.Open(ctx, d.Config.MigrateURL(), db.Options{Admin: true, MaxConns: 2, AppName: "owletly-privacy-purge", Log: d.Log})
	}}
	ports.ProvideAs[contracts.PrivacyOps](d.Ports, ModuleID, privacyOps{s: s})
	if d.Jobs == nil {
		return
	}
	d.Jobs.Register(JobWorkspaceExport, s.runWorkspaceExport, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Minute))
	d.Jobs.Register(JobExpireExports, s.runExpireExports, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobExpireExports, time.Hour)
	d.Jobs.Register(JobPurgeDue, s.runPurgeDue, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Minute))
	d.Jobs.Every(JobPurgeDue, time.Hour)
}

// privacyRoutes are the owners' routes under /v1/identity/privacy (inside the tenant group of Routes).
func (m *Module) privacyRoutes(r chi.Router) {
	r.Get("/privacy", httpx.H(m.privacy))
	r.Post("/privacy/exports", httpx.H(m.requestExport))
	r.Post("/privacy/closure", httpx.H(m.requestClosure))
	r.Delete("/privacy/closure", httpx.H(m.cancelClosure))
}

// privacyPublicRoutes are the link routes under /public/v1/identity/privacy (no session; per-IP rate limit).
func (m *Module) privacyPublicRoutes(r chi.Router) {
	r.Get("/privacy/exports/{id}/download", httpx.H(m.downloadExport))
	r.Post("/privacy/closure/confirm", httpx.H(m.confirmClosure))
}

func (m *Module) privacy(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.Privacy(r.Context(), httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) requestExport(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.RequestExport(r.Context(), httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, out)
}

func (m *Module) requestClosure(w http.ResponseWriter, r *http.Request) error {
	var in ClosureInput
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	out, err := m.svc.RequestClosure(r.Context(), httpx.MustPrincipal(r.Context()), in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, out)
}

func (m *Module) cancelClosure(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.CancelClosure(r.Context(), httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) confirmClosure(w http.ResponseWriter, r *http.Request) error {
	var in ConfirmClosureInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.ConfirmClosure(r.Context(), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the token is spent
	return httpx.OK(w, out)
}
