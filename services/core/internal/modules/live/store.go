package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// store holds every SQL statement of the module. Every method runs inside a tenant transaction opened by the
// service (db.InTenantTx / InTenantReadTx): RLS scopes each query to the tenant, so no query filters on
// tenant_id except inserts (which must set it).
type store struct{}

// ---- sessions ---------------------------------------------------------------------------------

const sessionCols = `id, title, platform, account_id, external_video_id, status, scheduled_at, started_at, ended_at,
	lock_ttl_minutes, code_pattern, current_code, notes, stats, created_by, seeded, version, rev, created_at, updated_at`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	var stats []byte
	err := row.Scan(&s.ID, &s.Title, &s.Platform, &s.AccountID, &s.ExternalVideoID, &s.Status, &s.ScheduledAt,
		&s.StartedAt, &s.EndedAt, &s.LockTTLMinutes, &s.CodePattern, &s.CurrentCode, &s.Notes, &stats, &s.CreatedBy,
		&s.Seeded, &s.Version, &s.Rev, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	s.Stats = map[string]any{}
	if len(stats) > 0 {
		_ = json.Unmarshal(stats, &s.Stats)
	}
	s.Featured = []Featured{}
	return s, nil
}

func (store) insertSession(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Session) error {
	_, err := tx.Exec(ctx, `INSERT INTO live.sessions (id, tenant_id, title, platform, account_id, external_video_id, status,
		scheduled_at, started_at, ended_at, lock_ttl_minutes, code_pattern, current_code, notes, stats, created_by, seeded,
		version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,1,$18,$18)`,
		s.ID, tenantID, s.Title, s.Platform, s.AccountID, s.ExternalVideoID, s.Status, s.ScheduledAt, s.StartedAt, s.EndedAt,
		s.LockTTLMinutes, s.CodePattern, s.CurrentCode, s.Notes, mustJSON(nonNilMap(s.Stats)), s.CreatedBy, s.Seeded, s.CreatedAt)
	return mapUniqueErr(err)
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func mapUniqueErr(err error) error {
	if err != nil && apperr.HasCode(err, "already_exists") {
		return apperr.Conflict("video_in_use", "another open session already uses this live video")
	}
	return err
}

func (store) getSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock string) (Session, error) {
	q := `SELECT ` + sessionCols + ` FROM live.sessions WHERE id = $1`
	switch lock {
	case "update":
		q += ` FOR UPDATE`
	case "share":
		q += ` FOR SHARE`
	}
	s, err := scanSession(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("session", id)
	}
	return s, err
}

// updateSession writes every mutable column and bumps version (the caller checked the expected version).
func (store) updateSession(ctx context.Context, tx pgx.Tx, s Session) error {
	_, err := tx.Exec(ctx, `UPDATE live.sessions SET title=$2, platform=$3, account_id=$4, external_video_id=$5, status=$6,
		scheduled_at=$7, started_at=$8, ended_at=$9, lock_ttl_minutes=$10, code_pattern=$11, current_code=$12, notes=$13,
		stats=$14, version = version + 1, updated_at=$15 WHERE id = $1`,
		s.ID, s.Title, s.Platform, s.AccountID, s.ExternalVideoID, s.Status, s.ScheduledAt, s.StartedAt, s.EndedAt,
		s.LockTTLMinutes, s.CodePattern, s.CurrentCode, s.Notes, mustJSON(nonNilMap(s.Stats)), s.UpdatedAt)
	return mapUniqueErr(err)
}

func (store) deleteSession(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM live.sessions WHERE id = $1`, id)
	return err
}

type sessionFilter struct {
	Status   string
	Platform string
	Q        string
}

type pageCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func (store) listSessions(ctx context.Context, tx pgx.Tx, f sessionFilter, after *pageCursor, limit int) ([]Session, error) {
	args := []any{}
	var where []string
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.Status != "" {
		add("status = $%d", f.Status)
	}
	if f.Platform != "" {
		add("platform = $%d", f.Platform)
	}
	if f.Q != "" {
		add("title ILIKE '%%' || $%d || '%%'", f.Q)
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT ` + sessionCols + ` FROM live.sessions`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (store) sessionCounts(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]*SessionCounts, error) {
	out := map[uuid.UUID]*SessionCounts{}
	for _, id := range ids {
		out[id] = &SessionCounts{}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT session_id, count(*) FROM live.comments WHERE session_id = ANY($1) GROUP BY session_id`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id uuid.UUID
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		out[id].Comments = n
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT session_id, count(*), count(*) FILTER (WHERE status = 'locked'),
		count(*) FILTER (WHERE status IN ('ordered','cancelled'))
		FROM live.claims WHERE session_id = ANY($1) GROUP BY session_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var c SessionCounts
		if err := rows.Scan(&id, &c.Claims, &c.Locked, &c.Ordered); err != nil {
			return nil, err
		}
		c.Comments = out[id].Comments
		*out[id] = c
	}
	return out, rows.Err()
}

func (store) sessionHasComments(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM live.comments WHERE session_id = $1)`, id).Scan(&ok)
	return ok, err
}

// ---- code mappings (featured products) --------------------------------------------------------

func (store) listMappings(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) ([]Featured, error) {
	rows, err := tx.Query(ctx, `SELECT code, product_id, sku, name, live_price_minor, currency, max_per_customer, position
		FROM live.code_mappings WHERE session_id = $1 ORDER BY position, code`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Featured{}
	for rows.Next() {
		var f Featured
		if err := rows.Scan(&f.Code, &f.ProductID, &f.SKU, &f.Name, &f.LivePriceMinor, &f.Currency, &f.MaxPerCustomer, &f.Position); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// mappingsFor loads the featured products of several sessions (session list).
func (store) mappingsFor(ctx context.Context, tx pgx.Tx, sessionIDs []uuid.UUID) (map[uuid.UUID][]Featured, error) {
	out := map[uuid.UUID][]Featured{}
	if len(sessionIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT session_id, code, product_id, sku, name, live_price_minor, currency, max_per_customer, position
		FROM live.code_mappings WHERE session_id = ANY($1) ORDER BY session_id, position, code`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sid uuid.UUID
		var f Featured
		if err := rows.Scan(&sid, &f.Code, &f.ProductID, &f.SKU, &f.Name, &f.LivePriceMinor, &f.Currency, &f.MaxPerCustomer, &f.Position); err != nil {
			return nil, err
		}
		out[sid] = append(out[sid], f)
	}
	return out, rows.Err()
}

func (store) replaceMappings(ctx context.Context, tx pgx.Tx, tenantID, sessionID uuid.UUID, fs []Featured, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM live.code_mappings WHERE session_id = $1`, sessionID); err != nil {
		return err
	}
	for i, f := range fs {
		if _, err := tx.Exec(ctx, `INSERT INTO live.code_mappings (id, tenant_id, session_id, code, product_id, sku, name,
			live_price_minor, currency, max_per_customer, position, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12)`,
			ids.New(), tenantID, sessionID, f.Code, f.ProductID, f.SKU, f.Name, f.LivePriceMinor, f.Currency,
			f.MaxPerCustomer, i, now); err != nil {
			return err
		}
	}
	return nil
}

// ---- comments ---------------------------------------------------------------------------------

const commentCols = `id, session_id, platform, external_comment_id, author_external_id, author_name, text, source, parsed,
	action, action_reason, product_id, claim_id, contact_id, reply_kind, reply_context, reply_status, reply_error, replied_at,
	public_reply_status, commented_at, processed_at, rev, changed_at, created_at, updated_at`

func scanComment(row pgx.Row) (Comment, error) {
	var c Comment
	var parsed, rctx []byte
	err := row.Scan(&c.ID, &c.SessionID, &c.Platform, &c.ExternalCommentID, &c.AuthorExternalID, &c.AuthorName, &c.Text,
		&c.Source, &parsed, &c.Action, &c.ActionReason, &c.ProductID, &c.ClaimID, &c.ContactID, &c.ReplyKind, &rctx,
		&c.ReplyStatus, &c.ReplyError, &c.RepliedAt, &c.PublicReplyStatus, &c.CommentedAt, &c.ProcessedAt, &c.Rev,
		&c.changedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, err
	}
	if len(parsed) > 0 {
		_ = json.Unmarshal(parsed, &c.Parsed)
	}
	if len(rctx) > 0 {
		_ = json.Unmarshal(rctx, &c.replyCtx)
	}
	return c, nil
}

// insertComment stores a comment; inserted=false when (platform, external_comment_id) already exists
// (Meta redelivery), in which case existing is the stored row.
func (st store) insertComment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Comment) (existing Comment, inserted bool, err error) {
	tag, err := tx.Exec(ctx, `INSERT INTO live.comments (id, tenant_id, session_id, platform, external_comment_id,
		author_external_id, author_name, text, source, parsed, action, action_reason, product_id, claim_id, contact_id,
		reply_kind, reply_context, reply_status, reply_error, replied_at, public_reply_status, commented_at, processed_at,
		created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$24)
		ON CONFLICT (tenant_id, platform, external_comment_id) DO NOTHING`,
		c.ID, tenantID, c.SessionID, c.Platform, c.ExternalCommentID, c.AuthorExternalID, c.AuthorName, c.Text, c.Source,
		mustJSON(c.Parsed), c.Action, c.ActionReason, c.ProductID, c.ClaimID, c.ContactID, c.ReplyKind, mustJSON(c.replyCtx),
		c.ReplyStatus, c.ReplyError, c.RepliedAt, c.PublicReplyStatus, c.CommentedAt, c.ProcessedAt, c.CreatedAt)
	if err != nil {
		return Comment{}, false, err
	}
	if tag.RowsAffected() == 1 {
		return c, true, nil
	}
	existing, err = scanComment(tx.QueryRow(ctx, `SELECT `+commentCols+` FROM live.comments
		WHERE platform = $1 AND external_comment_id = $2`, c.Platform, c.ExternalCommentID))
	return existing, false, err
}

func (store) getComment(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Comment, error) {
	q := `SELECT ` + commentCols + ` FROM live.comments WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanComment(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("comment", id)
	}
	return c, err
}

// updateComment writes the outcome columns of a processed comment.
func (store) updateComment(ctx context.Context, tx pgx.Tx, c Comment) error {
	_, err := tx.Exec(ctx, `UPDATE live.comments SET parsed=$2, action=$3, action_reason=$4, product_id=$5, claim_id=$6,
		contact_id=$7, reply_kind=$8, reply_context=$9, reply_status=$10, reply_error=$11, replied_at=$12,
		public_reply_status=$13, processed_at=$14, updated_at=$15 WHERE id = $1`,
		c.ID, mustJSON(c.Parsed), c.Action, c.ActionReason, c.ProductID, c.ClaimID, c.ContactID, c.ReplyKind,
		mustJSON(c.replyCtx), c.ReplyStatus, c.ReplyError, c.RepliedAt, c.PublicReplyStatus, c.ProcessedAt, c.UpdatedAt)
	return err
}

type commentFilter struct {
	SessionID uuid.UUID
	Action    string
	Author    string
}

func (store) listComments(ctx context.Context, tx pgx.Tx, f commentFilter, after *pageCursor, limit int, newestFirst bool) ([]Comment, error) {
	args := []any{f.SessionID}
	where := []string{"session_id = $1"}
	if f.Action != "" {
		args = append(args, f.Action)
		where = append(where, fmt.Sprintf("action = $%d", len(args)))
	}
	if f.Author != "" {
		args = append(args, f.Author)
		where = append(where, fmt.Sprintf("author_external_id = $%d", len(args)))
	}
	order, cmp := "ASC", ">"
	if newestFirst {
		order, cmp = "DESC", "<"
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		where = append(where, fmt.Sprintf("(created_at, id) %s ($%d, $%d)", cmp, len(args)-1, len(args)))
	}
	args = append(args, limit)
	rows, err := tx.Query(ctx, `SELECT `+commentCols+` FROM live.comments WHERE `+strings.Join(where, " AND ")+
		fmt.Sprintf(" ORDER BY created_at %s, id %s LIMIT $%d", order, order, len(args)), args...)
	if err != nil {
		return nil, err
	}
	return collectComments(rows)
}

func collectComments(rows pgx.Rows) ([]Comment, error) {
	defer rows.Close()
	var out []Comment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// commentsChangedSince returns comments of a session changed after since (DB clock), oldest change first.
func (store) commentsChangedSince(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, since time.Time, limit int) ([]Comment, error) {
	rows, err := tx.Query(ctx, `SELECT `+commentCols+` FROM live.comments WHERE session_id = $1 AND changed_at > $2
		ORDER BY changed_at, id LIMIT $3`, sessionID, since, limit)
	if err != nil {
		return nil, err
	}
	return collectComments(rows)
}

// commentsForReplay returns the comments of a session that never produced a claim, oldest first.
func (store) commentsForReplay(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, limit int) ([]Comment, error) {
	rows, err := tx.Query(ctx, `SELECT `+commentCols+` FROM live.comments WHERE session_id = $1 AND claim_id IS NULL
		ORDER BY created_at, id LIMIT $2`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	return collectComments(rows)
}

// ---- claims -----------------------------------------------------------------------------------

const claimCols = `id, session_id, comment_id, author_external_id, author_name, contact_id, product_id, code, sku,
	product_name, variant_label, qty::text, requested_qty::text, unit_price_minor, currency, reservation_ref, reservation_id,
	link_id, checkout_url, status, expires_at, order_id, order_number, order_total_minor, order_currency, ordered_at,
	expired_at, released_at, cancelled_at, released_by, release_reason, pinned, seeded, rev, changed_at, created_at, updated_at`

func scanClaim(row pgx.Row) (Claim, error) {
	var c Claim
	var q, rq string
	var oc *string
	err := row.Scan(&c.ID, &c.SessionID, &c.CommentID, &c.AuthorExternalID, &c.AuthorName, &c.ContactID, &c.ProductID,
		&c.Code, &c.SKU, &c.ProductName, &c.VariantLabel, &q, &rq, &c.UnitPriceMinor, &c.Currency, &c.ReservationRef,
		&c.ReservationID, &c.LinkID, &c.CheckoutURL, &c.Status, &c.ExpiresAt, &c.OrderID, &c.OrderNumber,
		&c.OrderTotalMinor, &oc, &c.OrderedAt, &c.ExpiredAt, &c.ReleasedAt, &c.CancelledAt, &c.ReleasedBy,
		&c.ReleaseReason, &c.Pinned, &c.Seeded, &c.Rev, &c.changedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, err
	}
	if c.Qty, err = qty.Parse(q); err != nil {
		return c, err
	}
	if c.RequestedQty, err = qty.Parse(rq); err != nil {
		return c, err
	}
	if oc != nil {
		c.OrderCurrency = *oc
	}
	c.value()
	return c, nil
}

func (store) insertClaim(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Claim) error {
	var oc *string
	if c.OrderCurrency != "" {
		oc = &c.OrderCurrency
	}
	_, err := tx.Exec(ctx, `INSERT INTO live.claims (id, tenant_id, session_id, comment_id, author_external_id, author_name,
		contact_id, product_id, code, sku, product_name, variant_label, qty, requested_qty, unit_price_minor, currency,
		reservation_ref, reservation_id, link_id, checkout_url, status, expires_at, order_id, order_number, order_total_minor,
		order_currency, ordered_at, expired_at, released_at, cancelled_at, released_by, release_reason, pinned, seeded,
		created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::numeric,$14::numeric,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,
		        $26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$35)`,
		c.ID, tenantID, c.SessionID, c.CommentID, c.AuthorExternalID, c.AuthorName, c.ContactID, c.ProductID, c.Code, c.SKU,
		c.ProductName, c.VariantLabel, c.Qty.String(), c.RequestedQty.String(), c.UnitPriceMinor, c.Currency,
		c.ReservationRef, c.ReservationID, c.LinkID, c.CheckoutURL, c.Status, c.ExpiresAt, c.OrderID, c.OrderNumber,
		c.OrderTotalMinor, oc, c.OrderedAt, c.ExpiredAt, c.ReleasedAt, c.CancelledAt, c.ReleasedBy, c.ReleaseReason,
		c.Pinned, c.Seeded, c.CreatedAt)
	return err
}

// updateClaim writes the mutable columns of a claim.
func (store) updateClaim(ctx context.Context, tx pgx.Tx, c Claim) error {
	var oc *string
	if c.OrderCurrency != "" {
		oc = &c.OrderCurrency
	}
	_, err := tx.Exec(ctx, `UPDATE live.claims SET contact_id=$2, reservation_id=$3, link_id=$4, checkout_url=$5, status=$6,
		expires_at=$7, order_id=$8, order_number=$9, order_total_minor=$10, order_currency=$11, ordered_at=$12, expired_at=$13,
		released_at=$14, cancelled_at=$15, released_by=$16, release_reason=$17, pinned=$18, updated_at=$19 WHERE id = $1`,
		c.ID, c.ContactID, c.ReservationID, c.LinkID, c.CheckoutURL, c.Status, c.ExpiresAt, c.OrderID, c.OrderNumber,
		c.OrderTotalMinor, oc, c.OrderedAt, c.ExpiredAt, c.ReleasedAt, c.CancelledAt, c.ReleasedBy, c.ReleaseReason,
		c.Pinned, c.UpdatedAt)
	return err
}

func (store) getClaim(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Claim, error) {
	q := `SELECT ` + claimCols + ` FROM live.claims WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanClaim(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("claim", id)
	}
	return c, err
}

// claimByRef returns the claim of a reservation ref (ok=false when none).
func (store) claimByRef(ctx context.Context, tx pgx.Tx, ref string, forUpdate bool) (Claim, bool, error) {
	q := `SELECT ` + claimCols + ` FROM live.claims WHERE reservation_ref = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanClaim(tx.QueryRow(ctx, q, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// openClaimFor finds the viewer's locked or ordered claim of a product in a session (dedupe).
func (store) openClaimFor(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, author string, productID uuid.UUID) (Claim, bool, error) {
	c, err := scanClaim(tx.QueryRow(ctx, `SELECT `+claimCols+` FROM live.claims WHERE session_id = $1 AND author_external_id = $2
		AND product_id = $3 AND status IN ('locked','ordered') ORDER BY created_at DESC LIMIT 1`, sessionID, author, productID))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// viewerQtyForCode sums the quantity a viewer holds or ordered under a featured code in a session (every
// size/colour of it; max_per_customer).
func (store) viewerQtyForCode(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, author, code string) (qty.Qty, error) {
	var s string
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(qty), 0)::text FROM live.claims WHERE session_id = $1 AND author_external_id = $2
		AND code = $3 AND status IN ('locked','ordered')`, sessionID, author, code).Scan(&s)
	if err != nil {
		return 0, err
	}
	return qty.Parse(s)
}

type claimFilter struct {
	SessionID *uuid.UUID
	Status    string
	ContactID *uuid.UUID
	ProductID *uuid.UUID
}

func (store) listClaims(ctx context.Context, tx pgx.Tx, f claimFilter, after *pageCursor, limit int) ([]Claim, error) {
	args := []any{}
	var where []string
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.SessionID != nil {
		add("session_id = $%d", *f.SessionID)
	}
	if f.Status != "" {
		add("status = $%d", f.Status)
	}
	if f.ContactID != nil {
		add("contact_id = $%d", *f.ContactID)
	}
	if f.ProductID != nil {
		add("product_id = $%d", *f.ProductID)
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT ` + claimCols + ` FROM live.claims`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return collectClaims(rows)
}

func collectClaims(rows pgx.Rows) ([]Claim, error) {
	defer rows.Close()
	var out []Claim
	for rows.Next() {
		c, err := scanClaim(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (store) claimsChangedSince(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, since time.Time, limit int) ([]Claim, error) {
	rows, err := tx.Query(ctx, `SELECT `+claimCols+` FROM live.claims WHERE session_id = $1 AND changed_at > $2
		ORDER BY changed_at, id LIMIT $3`, sessionID, since, limit)
	if err != nil {
		return nil, err
	}
	return collectClaims(rows)
}

// dueClaims lists locked claims whose link expired before cutoff (optionally of one session).
func (store) dueClaims(ctx context.Context, tx pgx.Tx, cutoff time.Time, sessionID *uuid.UUID, limit int) ([]uuid.UUID, error) {
	q := `SELECT id FROM live.claims WHERE status = 'locked' AND expires_at <= $1`
	args := []any{cutoff}
	if sessionID != nil {
		args = append(args, *sessionID)
		q += ` AND session_id = $2`
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY expires_at LIMIT $%d`, len(args))
	rows, err := tx.Query(ctx, q, args...)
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

func (store) lockedClaimIDs(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM live.claims WHERE session_id = $1 AND status = 'locked' ORDER BY created_at`, sessionID)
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

// claimsOfOrder returns the claims converted into an order (FOR UPDATE).
func (store) claimsOfOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]Claim, error) {
	rows, err := tx.Query(ctx, `SELECT `+claimCols+` FROM live.claims WHERE order_id = $1 ORDER BY created_at FOR UPDATE`, orderID)
	if err != nil {
		return nil, err
	}
	return collectClaims(rows)
}

// sessionClaimsForContact returns the not-yet-ordered claims of contacts in a session (manual orders taken for a
// live session without the link), FOR UPDATE.
func (store) sessionClaimsForContacts(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, contactIDs []uuid.UUID) ([]Claim, error) {
	rows, err := tx.Query(ctx, `SELECT `+claimCols+` FROM live.claims WHERE session_id = $1 AND contact_id = ANY($2)
		AND status IN ('locked','expired','released') AND order_id IS NULL ORDER BY created_at FOR UPDATE`, sessionID, contactIDs)
	if err != nil {
		return nil, err
	}
	return collectClaims(rows)
}

func (store) repointContact(ctx context.Context, tx pgx.Tx, winner uuid.UUID, merged []uuid.UUID, now time.Time) (int64, error) {
	t1, err := tx.Exec(ctx, `UPDATE live.claims SET contact_id = $1, updated_at = $3 WHERE contact_id = ANY($2)`, winner, merged, now)
	if err != nil {
		return 0, err
	}
	t2, err := tx.Exec(ctx, `UPDATE live.comments SET contact_id = $1, updated_at = $3 WHERE contact_id = ANY($2)`, winner, merged, now)
	if err != nil {
		return 0, err
	}
	return t1.RowsAffected() + t2.RowsAffected(), nil
}

// dbNow returns the database clock (stream cursors use it: changed_at is stamped with clock_timestamp()).
func (store) dbNow(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var t time.Time
	err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&t)
	return t, err
}

// ---- routing (SECURITY DEFINER) ---------------------------------------------------------------

func (store) routeClaim(ctx context.Context, tx pgx.Tx, platform, key string, tenantID, sessionID uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT live.route_claim($1, $2, $3, $4)`, platform, key, tenantID, sessionID).Scan(&ok)
	return ok, err
}

func (store) routeRelease(ctx context.Context, tx pgx.Tx, tenantID, sessionID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT live.route_release($1, $2)`, tenantID, sessionID)
	return err
}

type route struct {
	Key       string
	TenantID  uuid.UUID
	SessionID uuid.UUID
}

func (store) routeLookup(ctx context.Context, tx pgx.Tx, platform string, keys []string) ([]route, error) {
	rows, err := tx.Query(ctx, `SELECT video_key, tenant_id, session_id FROM live.route_lookup($1, $2)`, platform, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []route
	for rows.Next() {
		var r route
		if err := rows.Scan(&r.Key, &r.TenantID, &r.SessionID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// dueClaimTenants lists tenants with locked claims expired before cutoff (SECURITY DEFINER, ids only).
func (store) dueClaimTenants(ctx context.Context, tx pgx.Tx, cutoff time.Time, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT tenant_id FROM live.due_claim_tenants($1, $2)`, cutoff, limit)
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

type healthCounts struct {
	LiveSessions, LockedClaims, OverdueClaims, PendingComments int64
}

// healthCounts reads platform-wide counters for Health (SECURITY DEFINER, counts only).
func (store) healthCounts(ctx context.Context, tx pgx.Tx, overdueBefore time.Time) (healthCounts, error) {
	var h healthCounts
	err := tx.QueryRow(ctx, `SELECT live_sessions, locked_claims, overdue_claims, pending_comments FROM live.health_counts($1)`,
		overdueBefore).Scan(&h.LiveSessions, &h.LockedClaims, &h.OverdueClaims, &h.PendingComments)
	return h, err
}
