package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds checkout's SQL. Every method takes the caller's tenant transaction, so row-level security
// scopes every statement; nothing here names a tenant in a WHERE clause on purpose.
type store struct{}

const linkCols = `id, tenant_id, token_hash, kind, purpose, order_id, parent_link_id, cart, contact_id, channel, source,
	coalesce(reservation_ref, ''), amount_minor, coalesce(currency, ''), expires_at, opened_at, last_opened_at, open_count,
	submitted_at, revoked_at, coalesce(revoke_reason, ''), expired_at, uses, max_uses, created_by, seeded, created_at, updated_at`

func scanLink(row pgx.Row) (Link, error) {
	var l Link
	var cart, src []byte
	var channel string
	err := row.Scan(&l.ID, &l.TenantID, &l.TokenHash, &l.Kind, &l.Purpose, &l.OrderID, &l.ParentLinkID, &cart, &l.ContactID,
		&channel, &src, &l.ReservationRef, &l.AmountMinor, &l.Currency, &l.ExpiresAt, &l.OpenedAt, &l.LastOpenedAt, &l.OpenCount,
		&l.SubmittedAt, &l.RevokedAt, &l.RevokeReason, &l.ExpiredAt, &l.Uses, &l.MaxUses, &l.CreatedBy, &l.Seeded,
		&l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		return l, err
	}
	l.Channel = contracts.Channel(channel)
	if err := json.Unmarshal(cart, &l.Cart); err != nil {
		return l, err
	}
	if len(src) > 0 {
		if err := json.Unmarshal(src, &l.Source); err != nil {
			return l, err
		}
	}
	l.Currency = strings.TrimSpace(l.Currency)
	return l, nil
}

func (store) insertLink(ctx context.Context, tx pgx.Tx, l *Link) error {
	cart, err := json.Marshal(nonNilCart(l.Cart))
	if err != nil {
		return err
	}
	src, err := json.Marshal(l.Source)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO checkout.links (id, tenant_id, token_hash, kind, purpose, order_id, parent_link_id, cart,
		contact_id, channel, source, reservation_ref, amount_minor, currency, expires_at, uses, max_uses, created_by, seeded,
		opened_at, last_opened_at, open_count, submitted_at, revoked_at, revoke_reason, expired_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28)`,
		l.ID, l.TenantID, l.TokenHash, l.Kind, l.Purpose, l.OrderID, l.ParentLinkID, cart, l.ContactID, string(l.Channel), src,
		nullIfEmpty(l.ReservationRef), l.AmountMinor, nullIfEmpty(l.Currency), l.ExpiresAt, l.Uses, l.MaxUses, l.CreatedBy, l.Seeded,
		l.OpenedAt, l.LastOpenedAt, l.OpenCount, l.SubmittedAt, l.RevokedAt, nullIfEmpty(l.RevokeReason), l.ExpiredAt,
		l.CreatedAt, l.UpdatedAt)
	return err
}

func nonNilCart(c []contracts.CartLine) []contracts.CartLine {
	if c == nil {
		return []contracts.CartLine{}
	}
	return c
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// getLink loads a link; forUpdate takes the row lock the submit path serialises on.
func (store) getLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Link, error) {
	q := `SELECT ` + linkCols + ` FROM checkout.links WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	l, err := scanLink(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, errLinkNotFound
	}
	return l, err
}

func (store) linkExists(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM checkout.links WHERE id=$1)`, id).Scan(&ok)
	return ok, err
}

// markOpened records an open. first is true only for the call that set opened_at (race-safe: the UPDATE
// that matches opened_at IS NULL wins). Later opens are counted at most once per throttle window so a
// polling page does not turn every GET into a write.
func (store) markOpened(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time, throttle time.Duration) (first bool, err error) {
	ct, err := tx.Exec(ctx, `UPDATE checkout.links SET opened_at=$2, last_opened_at=$2, open_count=open_count+1, updated_at=$2
		WHERE id=$1 AND opened_at IS NULL`, id, now)
	if err != nil {
		return false, err
	}
	if ct.RowsAffected() == 1 {
		return true, nil
	}
	_, err = tx.Exec(ctx, `UPDATE checkout.links SET last_opened_at=$2, open_count=open_count+1, updated_at=$2
		WHERE id=$1 AND (last_opened_at IS NULL OR last_opened_at < $3)`, id, now, now.Add(-throttle))
	return false, err
}

// completeLink stamps a successful use: submitted_at, uses+1 and the order the link led to.
func (store) completeLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderID *uuid.UUID, now time.Time) error {
	ct, err := tx.Exec(ctx, `UPDATE checkout.links SET submitted_at=coalesce(submitted_at,$2), uses=uses+1,
		order_id=coalesce($3, order_id), updated_at=$2 WHERE id=$1 AND uses < max_uses AND revoked_at IS NULL`, id, now, orderID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() != 1 {
		return apperr.Conflict("link_used", "this link has already been used")
	}
	return nil
}

// completedFor reports whether a link of the purpose for the order was already completed (fee paid, order placed).
func (store) completedFor(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, purpose string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM checkout.links WHERE order_id=$1 AND purpose=$2 AND submitted_at IS NOT NULL)`,
		orderID, purpose).Scan(&ok)
	return ok, err
}

// revokeIDs revokes the given links that are still revocable (not revoked); it returns the ones that changed.
func (store) revokeIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, reason string, now time.Time) ([]Link, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `UPDATE checkout.links SET revoked_at=$2, revoke_reason=$3, updated_at=$2
		WHERE id = ANY($1) AND revoked_at IS NULL RETURNING `+linkCols, ids, now, nullIfEmpty(reason))
	if err != nil {
		return nil, err
	}
	return collectLinks(rows)
}

func collectLinks(rows pgx.Rows) ([]Link, error) {
	defer rows.Close()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// refFilter selects links by what they point at.
type refFilter struct {
	OrderID        *uuid.UUID
	ReservationRef string
	Purposes       []string
	ExceptID       *uuid.UUID
}

func (f refFilter) empty() bool { return f.OrderID == nil && f.ReservationRef == "" }

// activeByRef returns links that are still usable (not revoked, not used up, not expired) and match f.
func (st store) activeByRef(ctx context.Context, tx pgx.Tx, f refFilter, now time.Time, forUpdate bool) ([]Link, error) {
	return st.byRef(ctx, tx, f, &now, forUpdate)
}

// unusedByRef is activeByRef without the expiry condition: links that were never used nor revoked, alive or
// already past their lifetime (newest first). A payment confirmed after the link's lifetime still completes it.
func (st store) unusedByRef(ctx context.Context, tx pgx.Tx, f refFilter, forUpdate bool) ([]Link, error) {
	return st.byRef(ctx, tx, f, nil, forUpdate)
}

func (store) byRef(ctx context.Context, tx pgx.Tx, f refFilter, aliveAt *time.Time, forUpdate bool) ([]Link, error) {
	q := `SELECT ` + linkCols + ` FROM checkout.links
		WHERE revoked_at IS NULL AND uses < max_uses AND ($1::timestamptz IS NULL OR expires_at > $1)
		  AND ($2::uuid IS NULL OR order_id = $2) AND ($3::text = '' OR reservation_ref = $3)
		  AND (cardinality($4::text[]) = 0 OR purpose = ANY($4)) AND ($5::uuid IS NULL OR id <> $5)
		ORDER BY created_at DESC, id DESC`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q, aliveAt, f.OrderID, f.ReservationRef, nonNilStrings(f.Purposes), f.ExceptID)
	if err != nil {
		return nil, err
	}
	return collectLinks(rows)
}

// linkCountFor counts every link of an order with one of purposes, whatever its state.
func (store) linkCountFor(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, purposes []string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM checkout.links WHERE order_id = $1 AND purpose = ANY($2)`, orderID, purposes).Scan(&n)
	return n, err
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// linkFilter is the list filter of the tenant API.
type linkFilter struct {
	Purpose   string
	Channel   string
	OrderID   *uuid.UUID
	ContactID *uuid.UUID
	State     string // open | submitted | expired | revoked
	Seeded    *bool
	Sandbox   *bool // test links from closer's sandbox
}

type linkCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// listLinks pages links newest first.
func (store) listLinks(ctx context.Context, tx pgx.Tx, f linkFilter, after *linkCursor, now time.Time, limit int) ([]Link, error) {
	q := `SELECT ` + linkCols + ` FROM checkout.links WHERE true`
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.Purpose != "" {
		q += ` AND purpose=` + arg(f.Purpose)
	}
	if f.Channel != "" {
		q += ` AND channel=` + arg(f.Channel)
	}
	if f.OrderID != nil {
		q += ` AND order_id=` + arg(*f.OrderID)
	}
	if f.ContactID != nil {
		q += ` AND contact_id=` + arg(*f.ContactID)
	}
	if f.Seeded != nil {
		q += ` AND seeded=` + arg(*f.Seeded)
	}
	if f.Sandbox != nil {
		q += ` AND coalesce((source->>'sandbox')::boolean, false)=` + arg(*f.Sandbox)
	}
	switch f.State {
	case StateRevoked:
		q += ` AND revoked_at IS NOT NULL`
	case StateSubmitted:
		q += ` AND revoked_at IS NULL AND (submitted_at IS NOT NULL OR uses >= max_uses)`
	case StateExpired:
		q += ` AND revoked_at IS NULL AND submitted_at IS NULL AND uses < max_uses AND expires_at <= ` + arg(now)
	case StateOpen:
		q += ` AND revoked_at IS NULL AND submitted_at IS NULL AND uses < max_uses AND expires_at > ` + arg(now)
	}
	if after != nil {
		q += ` AND (created_at, id) < (` + arg(after.At) + `, ` + arg(after.ID) + `)`
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ` + arg(limit)
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return collectLinks(rows)
}

// ---------------------------------------------------------------------------------------------------
// Expiry sweep and purge
// ---------------------------------------------------------------------------------------------------

// expireDue stamps expired_at on links whose lifetime ended without use and returns them (the caller
// publishes checkout.link.expired for each). The partial index links_sweep_idx makes this a range scan.
func (store) expireDue(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]Link, error) {
	rows, err := tx.Query(ctx, `UPDATE checkout.links SET expired_at=$1, updated_at=$1 WHERE id IN (
		SELECT id FROM checkout.links
		WHERE submitted_at IS NULL AND revoked_at IS NULL AND expired_at IS NULL AND uses < max_uses AND expires_at <= $1
		ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED) RETURNING `+linkCols, now, limit)
	if err != nil {
		return nil, err
	}
	return collectLinks(rows)
}

// nextExpiry is the earliest expiry among links that can still expire (zero time: none).
func (store) nextExpiry(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var t *time.Time
	err := tx.QueryRow(ctx, `SELECT min(expires_at) FROM checkout.links
		WHERE submitted_at IS NULL AND revoked_at IS NULL AND expired_at IS NULL AND uses < max_uses`).Scan(&t)
	if err != nil || t == nil {
		return time.Time{}, err
	}
	return *t, nil
}

// purgeDead deletes links that died (expired or revoked) before cutoff and never produced a submission nor a consent
// (an advance-fee page's shopper agreed to the shop's policies and then did not pay: kept as that record). An expired
// link is deleted only once the sweep stamped (and announced) its expiry: a link nobody heard expire must not vanish,
// however many expiries were due at once. With dryRun it only counts, and counts what a real manual purge deletes:
// that one stamps and announces every due expiry first (service.Purge).
func (store) purgeDead(ctx context.Context, tx pgx.Tx, cutoff time.Time, dryRun bool) (int64, error) {
	const dead = `FROM checkout.links l
		WHERE l.submitted_at IS NULL AND l.uses = 0
		  AND ((l.revoked_at IS NOT NULL AND l.revoked_at < $1) OR (l.revoked_at IS NULL AND ($2 OR l.expired_at IS NOT NULL) AND l.expires_at < $1))
		  AND NOT EXISTS (SELECT 1 FROM checkout.submissions s WHERE s.link_id = l.id)
		  AND NOT EXISTS (SELECT 1 FROM checkout.consents k WHERE k.link_id = l.id)
		  AND NOT EXISTS (SELECT 1 FROM checkout.links c WHERE c.parent_link_id = l.id)`
	if dryRun {
		var n int64
		err := tx.QueryRow(ctx, `SELECT count(*) `+dead, cutoff, true).Scan(&n)
		return n, err
	}
	ct, err := tx.Exec(ctx, `DELETE FROM checkout.links WHERE id IN (SELECT l.id `+dead+`)`, cutoff, false)
	return ct.RowsAffected(), err
}

// ---------------------------------------------------------------------------------------------------
// Submissions
// ---------------------------------------------------------------------------------------------------

// Submission is a row of checkout.submissions.
type Submission struct {
	ID            uuid.UUID       `json:"id"`
	LinkID        uuid.UUID       `json:"link_id"`
	Outcome       string          `json:"outcome"`
	RejectCode    string          `json:"reject_code,omitempty"`
	OrderID       *uuid.UUID      `json:"order_id,omitempty"`
	OrderNumber   string          `json:"order_number,omitempty"`
	PaymentMethod string          `json:"payment_method,omitempty"`
	IP            string          `json:"ip,omitempty"`
	UserAgent     string          `json:"user_agent,omitempty"`
	Payload       json.RawMessage `json:"payload"`
	SubmittedAt   time.Time       `json:"submitted_at"`
	PhoneHMAC     string          `json:"-"`
}

const submissionCols = `id, link_id, outcome, coalesce(reject_code,''), order_id, coalesce(order_number,''),
	coalesce(payment_method,''), coalesce(ip,''), coalesce(user_agent,''), payload, submitted_at, coalesce(phone_hmac,'')`

func scanSubmission(row pgx.Row) (Submission, error) {
	var s Submission
	var payload []byte
	err := row.Scan(&s.ID, &s.LinkID, &s.Outcome, &s.RejectCode, &s.OrderID, &s.OrderNumber, &s.PaymentMethod, &s.IP, &s.UserAgent,
		&payload, &s.SubmittedAt, &s.PhoneHMAC)
	s.Payload = payload
	return s, err
}

func (store) insertSubmission(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Submission) error {
	payload := s.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	_, err := tx.Exec(ctx, `INSERT INTO checkout.submissions (id, tenant_id, link_id, outcome, reject_code, order_id, order_number,
		phone_hmac, payment_method, ip, user_agent, payload, submitted_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		s.ID, tenantID, s.LinkID, s.Outcome, nullIfEmpty(s.RejectCode), s.OrderID, nullIfEmpty(s.OrderNumber),
		nullIfEmpty(s.PhoneHMAC), nullIfEmpty(s.PaymentMethod), nullIfEmpty(s.IP), nullIfEmpty(s.UserAgent), []byte(payload), s.SubmittedAt)
	return err
}

// acceptedSubmission returns the one accepted submission of a link, if any.
func (store) acceptedSubmission(ctx context.Context, tx pgx.Tx, linkID uuid.UUID) (Submission, bool, error) {
	s, err := scanSubmission(tx.QueryRow(ctx, `SELECT `+submissionCols+` FROM checkout.submissions
		WHERE link_id=$1 AND outcome <> 'rejected'`, linkID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

func (store) submissionsOfLink(ctx context.Context, tx pgx.Tx, linkID uuid.UUID, limit int) ([]Submission, error) {
	rows, err := tx.Query(ctx, `SELECT `+submissionCols+` FROM checkout.submissions WHERE link_id=$1
		ORDER BY submitted_at DESC, id DESC LIMIT $2`, linkID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Submission{}
	for rows.Next() {
		s, err := scanSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// liveStatusLink finds the tracking link to hand back for a used link: the newest still-usable order_status link
// of its order (there is at most one, D-117), else one issued from the link itself (parent). The order's link wins
// because the one issued at submit may have been superseded since, and a draft-order submit re-uses the tracking
// link staff had already sent, which has no parent.
func (store) liveStatusLink(ctx context.Context, tx pgx.Tx, parent uuid.UUID, orderID *uuid.UUID, now time.Time) (Link, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM checkout.links
		WHERE purpose='order_status' AND revoked_at IS NULL AND expires_at > $3
		  AND (parent_link_id=$1 OR ($2::uuid IS NOT NULL AND order_id=$2))
		ORDER BY created_at DESC, id DESC LIMIT 1`, parent, orderID, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, false, nil
	}
	return l, err == nil, err
}

// ---------------------------------------------------------------------------------------------------
// Stats
// ---------------------------------------------------------------------------------------------------

// funnelRow is one aggregate row of the funnel queries.
type funnelRow struct {
	Key       string `json:"key"`
	Issued    int64  `json:"issued"`
	Opened    int64  `json:"opened"`
	Submitted int64  `json:"submitted"`
	Expired   int64  `json:"expired"`
	Revoked   int64  `json:"revoked"`
}

// funnelBy aggregates links created in [from, to) grouped by an expression (purpose, channel or day).
// groupExpr is a trusted constant chosen by the caller, never user input.
// sandboxCond keeps test links out unless $n (a boolean "include sandbox" argument) is true.
func sandboxCond(arg string) string {
	return `(` + arg + `::boolean OR NOT coalesce((source->>'sandbox')::boolean, false))`
}

// funnelBy groups the links created in [from, to) by groupExpr (a column or an expression of this package, never
// input); extra are bound as $6, $7, ... for groupExpr (the day grouping's time zone).
func (store) funnelBy(ctx context.Context, tx pgx.Tx, groupExpr string, from, to, now time.Time, purposes []string, includeSandbox bool, extra ...any) ([]funnelRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+groupExpr+` AS k,
		count(*),
		count(*) FILTER (WHERE opened_at IS NOT NULL),
		count(*) FILTER (WHERE submitted_at IS NOT NULL),
		count(*) FILTER (WHERE submitted_at IS NULL AND revoked_at IS NULL AND expires_at <= $3),
		count(*) FILTER (WHERE revoked_at IS NOT NULL)
		FROM checkout.links
		WHERE created_at >= $1 AND created_at < $2 AND (cardinality($4::text[]) = 0 OR purpose = ANY($4)) AND `+sandboxCond("$5")+`
		GROUP BY k ORDER BY k`, append([]any{from, to, now, nonNilStrings(purposes), includeSandbox}, extra...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []funnelRow{}
	for rows.Next() {
		var r funnelRow
		if err := rows.Scan(&r.Key, &r.Issued, &r.Opened, &r.Submitted, &r.Expired, &r.Revoked); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type submissionStats struct {
	Accepted int64            `json:"accepted"`
	Rejected int64            `json:"rejected"`
	Reasons  map[string]int64 `json:"reject_codes"`
}

func (store) submissionStats(ctx context.Context, tx pgx.Tx, from, to time.Time, includeSandbox bool) (submissionStats, error) {
	out := submissionStats{Reasons: map[string]int64{}}
	rows, err := tx.Query(ctx, `SELECT s.outcome, coalesce(s.reject_code,''), count(*) FROM checkout.submissions s
		JOIN checkout.links l ON l.id = s.link_id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 AND ($3::boolean OR NOT coalesce((l.source->>'sandbox')::boolean, false))
		GROUP BY 1, 2`, from, to, includeSandbox)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var outcome, code string
		var n int64
		if err := rows.Scan(&outcome, &code, &n); err != nil {
			return out, err
		}
		if outcome == OutcomeRejected {
			out.Rejected += n
			out.Reasons[code] += n
		} else {
			out.Accepted += n
		}
	}
	return out, rows.Err()
}

// medianMinutesToSubmit is the median time from creation to submission for links submitted in the window.
func (store) medianMinutesToSubmit(ctx context.Context, tx pgx.Tx, from, to time.Time, includeSandbox bool) (*float64, error) {
	var v *float64
	err := tx.QueryRow(ctx, `SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM (submitted_at - created_at)) / 60.0)
		FROM checkout.links WHERE submitted_at >= $1 AND submitted_at < $2 AND purpose IN ('checkout','live_checkout')
		AND `+sandboxCond("$3"), from, to, includeSandbox).Scan(&v)
	return v, err
}

// liveCounts are the current (not windowed) link counts for Health.
func (store) liveCounts(ctx context.Context, tx pgx.Tx, now time.Time) (active, total int64, err error) {
	err = tx.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE revoked_at IS NULL AND submitted_at IS NULL AND uses < max_uses AND expires_at > $1),
		count(*) FROM checkout.links`, now).Scan(&active, &total)
	return
}
