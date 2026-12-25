package crm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ---------------------------------------------------------------------------
// activities
// ---------------------------------------------------------------------------

const activityCols = `a.id, a.type, a.subject, a.body, a.due_at, a.done_at, a.contact_id, a.deal_id, a.user_id, a.created_by,
	coalesce(a.source_ref, ''), a.created_at, a.updated_at`

func scanActivity(row pgx.Row) (Activity, error) {
	var x Activity
	err := row.Scan(&x.ID, &x.Type, &x.Subject, &x.Body, &x.DueAt, &x.DoneAt, &x.ContactID, &x.DealID, &x.UserID, &x.CreatedBy,
		&x.SourceRef, &x.CreatedAt, &x.UpdatedAt)
	x.Done = x.DoneAt != nil
	return x, err
}

func collectActivities(rows pgx.Rows, err error) ([]Activity, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		x, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (store) activityByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Activity, error) {
	x, err := scanActivity(tx.QueryRow(ctx, `SELECT `+activityCols+` FROM crm.activities a WHERE a.id=$1`+lockClause(forUpdate), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("activity", id)
	}
	return x, err
}

// insertActivity inserts x; a duplicate SourceRef inserts nothing (false).
func (store) insertActivity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, x Activity) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO crm.activities (id, tenant_id, type, subject, body, due_at, done_at, contact_id, deal_id,
			user_id, created_by, source_ref, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)
		ON CONFLICT (tenant_id, source_ref) WHERE source_ref IS NOT NULL DO NOTHING`,
		x.ID, tenantID, x.Type, x.Subject, x.Body, x.DueAt, x.DoneAt, x.ContactID, x.DealID, x.UserID, x.CreatedBy,
		nullStr(x.SourceRef), x.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateActivity(ctx context.Context, tx pgx.Tx, x Activity, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.activities SET type=$2, subject=$3, body=$4, due_at=$5, done_at=$6, contact_id=$7, deal_id=$8,
			user_id=$9, updated_at=$10 WHERE id=$1`,
		x.ID, x.Type, x.Subject, x.Body, x.DueAt, x.DoneAt, x.ContactID, x.DealID, x.UserID, now)
	return err
}

func (store) deleteActivity(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM crm.activities WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound("activity", id)
	}
	return err
}

// activityFilter narrows GET /activities and /tasks/mine.
type activityFilter struct {
	ContactID *uuid.UUID
	DealID    *uuid.UUID
	UserID    *uuid.UUID
	// OrUnassigned widens UserID to "assigned to UserID or to nobody" (team queue).
	OrUnassigned bool
	Type         ActivityType
	Open         *bool      // tasks: done_at IS NULL (true) / NOT NULL (false)
	DueBefore    *time.Time // due_at < (overdue / due today)
}

type activityCursor struct {
	CreatedAt time.Time `json:"c"`
	ID        uuid.UUID `json:"i"`
}

type taskCursor struct {
	DueAt *time.Time `json:"d"`
	ID    uuid.UUID  `json:"i"`
}

func activityConds(f activityFilter, a *sqlArgs) []string {
	conds := []string{"true"}
	if f.ContactID != nil {
		conds = append(conds, "a.contact_id = "+a.add(*f.ContactID))
	}
	if f.DealID != nil {
		conds = append(conds, "a.deal_id = "+a.add(*f.DealID))
	}
	if f.UserID != nil {
		if f.OrUnassigned {
			conds = append(conds, "(a.user_id = "+a.add(*f.UserID)+" OR a.user_id IS NULL)")
		} else {
			conds = append(conds, "a.user_id = "+a.add(*f.UserID))
		}
	}
	if f.Type != "" {
		conds = append(conds, "a.type = "+a.add(string(f.Type)))
	}
	if f.Open != nil {
		if *f.Open {
			conds = append(conds, "a.done_at IS NULL")
		} else {
			conds = append(conds, "a.done_at IS NOT NULL")
		}
	}
	if f.DueBefore != nil {
		conds = append(conds, "a.due_at < "+a.add(*f.DueBefore)+"::timestamptz")
	}
	return conds
}

func (store) listActivities(ctx context.Context, tx pgx.Tx, f activityFilter, after *activityCursor, limit int) ([]Activity, error) {
	a := &sqlArgs{}
	conds := activityConds(f, a)
	if after != nil {
		conds = append(conds, "(a.created_at, a.id) < ("+a.add(after.CreatedAt)+"::timestamptz, "+a.add(after.ID)+"::uuid)")
	}
	q := `SELECT ` + activityCols + ` FROM crm.activities a WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY a.created_at DESC, a.id DESC LIMIT ` + a.add(limit)
	return collectActivities(tx.Query(ctx, q, a.args...))
}

// listTasks orders tasks by due date (no due date last), then id.
func (store) listTasks(ctx context.Context, tx pgx.Tx, f activityFilter, after *taskCursor, limit int) ([]Activity, error) {
	a := &sqlArgs{}
	f.Type = ActivityTask
	conds := activityConds(f, a)
	if after != nil {
		// keyset over (due_at NULLS LAST, id): rows strictly after the cursor
		if after.DueAt != nil {
			d, id := a.add(*after.DueAt), a.add(after.ID)
			conds = append(conds, "(a.due_at IS NULL OR a.due_at > "+d+"::timestamptz OR (a.due_at = "+d+"::timestamptz AND a.id > "+id+"::uuid))")
		} else {
			conds = append(conds, "(a.due_at IS NULL AND a.id > "+a.add(after.ID)+"::uuid)")
		}
	}
	q := `SELECT ` + activityCols + ` FROM crm.activities a WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY a.due_at ASC NULLS LAST, a.id ASC LIMIT ` + a.add(limit)
	return collectActivities(tx.Query(ctx, q, a.args...))
}

// ---------------------------------------------------------------------------
// timeline
// ---------------------------------------------------------------------------

// insertTimeline writes a timeline event; a duplicate dedupe key is ignored.
func (store) insertTimeline(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, e timelineEvent, now time.Time) error {
	data := e.Data
	if data == nil {
		data = map[string]any{}
	}
	if e.ID == uuid.Nil {
		return errors.New("crm: timeline id required")
	}
	_, err := tx.Exec(ctx, `INSERT INTO crm.timeline_events (id, tenant_id, contact_id, kind, summary, data, occurred_at, dedupe_key, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (tenant_id, dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING`,
		e.ID, tenantID, e.ContactID, e.Kind, truncate(e.Summary, 500), mustJSON(data), e.OccurredAt, nullStr(e.DedupeKey), now)
	return err
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

type timelineCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func (store) timeline(ctx context.Context, tx pgx.Tx, contactID uuid.UUID, after *timelineCursor, limit int) ([]TimelineItem, error) {
	var at *time.Time
	var aid uuid.UUID
	if after != nil {
		at, aid = &after.At, after.ID
	}
	rows, err := tx.Query(ctx, `SELECT kind, id, at, typ, title, body, data, deal_id, user_id, due_at, done_at FROM (
			SELECT 'activity' AS kind, a.id, a.created_at AS at, a.type AS typ, a.subject AS title, a.body, NULL::jsonb AS data,
				a.deal_id, a.user_id, a.due_at, a.done_at
			FROM crm.activities a
			WHERE a.contact_id = $1 OR a.deal_id IN (SELECT id FROM crm.deals WHERE contact_id = $1)
			UNION ALL
			SELECT 'event', e.id, e.occurred_at, e.kind, e.summary, '', e.data, NULL::uuid, NULL::uuid, NULL::timestamptz, NULL::timestamptz
			FROM crm.timeline_events e WHERE e.contact_id = $1
		) t
		WHERE $2::timestamptz IS NULL OR (t.at, t.id) < ($2::timestamptz, $3::uuid)
		ORDER BY t.at DESC, t.id DESC LIMIT $4`, contactID, at, aid, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimelineItem{}
	for rows.Next() {
		var it TimelineItem
		var data []byte
		if err := rows.Scan(&it.Kind, &it.ID, &it.At, &it.Type, &it.Title, &it.Body, &data, &it.DealID, &it.UserID, &it.DueAt, &it.DoneAt); err != nil {
			return nil, err
		}
		if len(data) > 0 && string(data) != "{}" {
			it.Data = json.RawMessage(data)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// order facts + stats
// ---------------------------------------------------------------------------

func (store) orderFact(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, forUpdate bool) (*orderFact, error) {
	var f orderFact
	var status, cur string
	err := tx.QueryRow(ctx, `SELECT id, contact_id, number, status, status_at, total_minor, total_at, currency, coalesce(channel, ''),
			placed_at, delivered_at, source
		FROM crm.order_facts WHERE id=$1`+lockClause(forUpdate), orderID).
		Scan(&f.OrderID, &f.ContactID, &f.Number, &status, &f.StatusAt, &f.TotalMinor, &f.TotalAt, &cur, &f.Channel,
			&f.PlacedAt, &f.DeliveredAt, &f.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.Status = contracts.OrderStatus(status)
	f.Currency = strings.TrimSpace(cur)
	f.HasTotal = !f.TotalAt.IsZero()
	f.StatusAt, f.TotalAt = f.StatusAt.UTC(), f.TotalAt.UTC()
	return &f, nil
}

// writeOrderFact inserts or updates f (callers hold the per-order lock).
// A zero TotalAt/StatusAt (Go zero time, 0001-01-01 UTC) means "not observed yet".
func (store) writeOrderFact(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, f orderFact, exists bool, now time.Time) error {
	totalAt := f.TotalAt
	if !f.HasTotal {
		totalAt = time.Time{}
	}
	cur := f.Currency
	if cur == "" {
		cur = defaultCurrency
	}
	src := f.Source
	if src == "" {
		src = "sales"
	}
	if exists {
		_, err := tx.Exec(ctx, `UPDATE crm.order_facts SET number=$2, status=$3, status_rank=$4, status_at=$5, total_minor=$6,
				total_at=$7, currency=$8, channel=$9, placed_at=$10, delivered_at=$11, updated_at=$12 WHERE id=$1`,
			f.OrderID, f.Number, string(f.Status), statusRank(f.Status), f.StatusAt.UTC(), f.TotalMinor, totalAt.UTC(), cur, nullStr(f.Channel),
			f.PlacedAt, f.DeliveredAt, now)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO crm.order_facts (id, tenant_id, contact_id, number, status, status_rank, status_at, total_minor,
			total_at, currency, channel, placed_at, delivered_at, source, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15) ON CONFLICT (id) DO NOTHING`,
		f.OrderID, tenantID, f.ContactID, f.Number, string(f.Status), statusRank(f.Status), f.StatusAt.UTC(), f.TotalMinor, totalAt.UTC(), cur,
		nullStr(f.Channel), f.PlacedAt, f.DeliveredAt, src, now)
	return err
}

func (store) factsOf(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) ([]orderFact, error) {
	rows, err := tx.Query(ctx, `SELECT id, contact_id, number, status, total_minor, currency, placed_at, delivered_at, source
		FROM crm.order_facts WHERE contact_id=$1 ORDER BY placed_at NULLS LAST, id`, contactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []orderFact
	for rows.Next() {
		var f orderFact
		var st, cur string
		if err := rows.Scan(&f.OrderID, &f.ContactID, &f.Number, &st, &f.TotalMinor, &cur, &f.PlacedAt, &f.DeliveredAt, &f.Source); err != nil {
			return nil, err
		}
		f.Status, f.Currency, f.HasTotal = contracts.OrderStatus(st), strings.TrimSpace(cur), true
		out = append(out, f)
	}
	return out, rows.Err()
}

// lifecycleChange reports a contact whose lifecycle a recompute changed.
type lifecycleChange struct {
	ContactID uuid.UUID
	From, To  Lifecycle
}

// recomputeStats rebuilds the stats columns of ids (nil = every live contact)
// from crm.order_facts and promotes leads with a delivered order to
// customer (drafts never count; the lifetime value counts delivered orders in the
// contact's currency; vendors and blocked contacts keep their lifecycle). Rows whose stats did not change are not written.
func (store) recomputeStats(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, now time.Time) (int, []lifecycleChange, error) {
	rows, err := tx.Query(ctx, `WITH target AS (
			SELECT id, lifecycle, currency FROM crm.contacts
			WHERE merged_into_id IS NULL AND ($1::uuid[] IS NULL OR id = ANY($1))
			FOR UPDATE
		), agg AS (
			SELECT f.contact_id,
				count(*) FILTER (WHERE f.status <> 'draft')                                       AS orders,
				count(*) FILTER (WHERE f.status = 'delivered')                                    AS delivered,
				count(*) FILTER (WHERE f.status = 'refused')                                      AS refused,
				count(*) FILTER (WHERE f.status = 'returned')                                     AS returned,
				count(*) FILTER (WHERE f.status = 'cancelled')                                    AS cancelled,
				coalesce(sum(greatest(f.total_minor - coalesce(r.refunded, 0), 0)) FILTER (WHERE f.status = 'delivered' AND f.currency = t.currency), 0) AS ltv,
				max(f.placed_at) FILTER (WHERE f.status <> 'draft')                               AS last_order_at
			FROM crm.order_facts f JOIN target t ON t.id = f.contact_id
			LEFT JOIN (SELECT order_id, currency, sum(refund_minor) AS refunded FROM crm.order_refunds GROUP BY order_id, currency) r
				ON r.order_id = f.id AND r.currency = f.currency
			GROUP BY f.contact_id
		), next AS (
			SELECT t.id, t.lifecycle AS old_lifecycle,
				coalesce(a.orders, 0) AS orders, coalesce(a.delivered, 0) AS delivered, coalesce(a.refused, 0) AS refused,
				coalesce(a.returned, 0) AS returned, coalesce(a.cancelled, 0) AS cancelled, coalesce(a.ltv, 0) AS ltv,
				a.last_order_at,
				CASE WHEN t.lifecycle = 'lead' AND coalesce(a.delivered, 0) > 0 THEN 'customer' ELSE t.lifecycle END AS lifecycle
			FROM target t LEFT JOIN agg a ON a.contact_id = t.id
		)
		UPDATE crm.contacts c SET orders_count = n.orders, delivered_count = n.delivered, refused_count = n.refused,
			returned_count = n.returned, cancelled_count = n.cancelled, ltv_minor = n.ltv, last_order_at = n.last_order_at,
			lifecycle = n.lifecycle, updated_at = $2
		FROM next n
		WHERE c.id = n.id AND (c.orders_count, c.delivered_count, c.refused_count, c.returned_count, c.cancelled_count, c.ltv_minor,
			c.last_order_at, c.lifecycle) IS DISTINCT FROM (n.orders::int, n.delivered::int, n.refused::int, n.returned::int,
			n.cancelled::int, n.ltv::bigint, n.last_order_at, n.lifecycle)
		RETURNING c.id, n.old_lifecycle, c.lifecycle`, idsArg(ids), now)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	n := 0
	var changes []lifecycleChange
	for rows.Next() {
		var ch lifecycleChange
		if err := rows.Scan(&ch.ContactID, &ch.From, &ch.To); err != nil {
			return 0, nil, err
		}
		n++
		if ch.From != ch.To {
			changes = append(changes, ch)
		}
	}
	return n, changes, rows.Err()
}

func idsArg(ids []uuid.UUID) any {
	if ids == nil {
		return nil
	}
	return ids
}

// ---------------------------------------------------------------------------
// segments
// ---------------------------------------------------------------------------

const segmentCols = `id, name, description, rules, created_by, created_at, updated_at`

func scanSegment(row pgx.Row) (Segment, error) {
	var s Segment
	var rules []byte
	if err := row.Scan(&s.ID, &s.Name, &s.Description, &rules, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return s, err
	}
	return s, json.Unmarshal(rules, &s.Rules)
}

func (store) segments(ctx context.Context, tx pgx.Tx) ([]Segment, error) {
	rows, err := tx.Query(ctx, `SELECT `+segmentCols+` FROM crm.segments ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Segment{}
	for rows.Next() {
		s, err := scanSegment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (store) segmentByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Segment, error) {
	s, err := scanSegment(tx.QueryRow(ctx, `SELECT `+segmentCols+` FROM crm.segments WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("segment", id)
	}
	return s, err
}

func (store) insertSegment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Segment) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO crm.segments (id, tenant_id, name, description, rules, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$7) ON CONFLICT DO NOTHING`,
		s.ID, tenantID, s.Name, s.Description, mustJSON(s.Rules), s.CreatedBy, s.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateSegment(ctx context.Context, tx pgx.Tx, s Segment, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.segments SET name=$2, description=$3, rules=$4, updated_at=$5 WHERE id=$1`,
		s.ID, s.Name, s.Description, mustJSON(s.Rules), now)
	return err
}

func (store) deleteSegment(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM crm.segments WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound("segment", id)
	}
	return err
}

func (store) segmentNameTaken(ctx context.Context, tx pgx.Tx, name string, except uuid.UUID) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM crm.segments WHERE lower(name) = lower($1) AND id <> $2`, name, except).Scan(&n)
	return n > 0, err
}

// setOrderFactContact re-assigns an order fact to another contact (the order's
// customer changed, e.g. an amended phone).
func (store) setOrderFactContact(ctx context.Context, tx pgx.Tx, orderID, contactID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.order_facts SET contact_id=$2, updated_at=$3 WHERE id=$1`, orderID, contactID, now)
	return err
}

// healthCounts returns headline numbers for Health (one tenant).
func (store) healthCounts(ctx context.Context, tx pgx.Tx) (contacts, openDeals, openTasks int, err error) {
	err = tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM crm.contacts WHERE merged_into_id IS NULL AND archived_at IS NULL),
			(SELECT count(*) FROM crm.deals WHERE status = 'open' AND archived_at IS NULL),
			(SELECT count(*) FROM crm.activities WHERE type = 'task' AND done_at IS NULL)`).Scan(&contacts, &openDeals, &openTasks)
	return
}
