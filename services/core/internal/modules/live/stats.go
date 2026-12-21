package live

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Session statistics are computed from the module's own rows (comments, claims) on demand: they are cheap
// (tenant + session leading indexes) and always reflect late conversions, so nothing is incremented. A snapshot
// is frozen into live.sessions.stats when the session ends (the live.session.ended payload carries it).

// statsTx computes the console numbers of one session.
func (s *service) statsTx(ctx context.Context, tx pgx.Tx, sess Session) (Stats, error) {
	st := Stats{SessionID: sess.ID, Status: sess.Status, CommentsByAction: map[string]int{}, ClaimsByStatus: map[string]int{},
		TopProducts: []ProductStat{}, Currency: "BDT", ComputedAt: s.now()}
	for _, a := range CommentActions {
		st.CommentsByAction[a] = 0
	}
	for _, c := range ClaimStatuses {
		st.ClaimsByStatus[c] = 0
	}

	// comments
	rows, err := tx.Query(ctx, `SELECT action, count(*) FROM live.comments WHERE session_id = $1 GROUP BY action`, sess.ID)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var a string
		var n int
		if err := rows.Scan(&a, &n); err != nil {
			rows.Close()
			return st, err
		}
		st.CommentsByAction[a] = n
		st.Comments += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT author_external_id),
			count(*) FILTER (WHERE reply_status = 'sent'), count(*) FILTER (WHERE reply_status = 'failed')
		FROM live.comments WHERE session_id = $1`, sess.ID).Scan(&st.Viewers, &st.RepliesSent, &st.RepliesFailed); err != nil {
		return st, err
	}

	// claims
	var avg *float64
	var cur *string
	if err := tx.QueryRow(ctx, `SELECT
			count(*),
			count(*) FILTER (WHERE status = 'locked'),
			count(*) FILTER (WHERE status = 'ordered'),
			count(*) FILTER (WHERE status = 'expired'),
			count(*) FILTER (WHERE status = 'released'),
			count(*) FILTER (WHERE status = 'cancelled'),
			count(DISTINCT order_id) FILTER (WHERE status = 'ordered'),
			coalesce(sum(round(unit_price_minor * qty)), 0)::bigint,
			coalesce(sum(round(unit_price_minor * qty)) FILTER (WHERE status = 'locked'), 0)::bigint,
			coalesce(sum(round(unit_price_minor * qty)) FILTER (WHERE status = 'ordered'), 0)::bigint,
			avg(extract(epoch FROM ordered_at - created_at)) FILTER (WHERE status IN ('ordered','cancelled') AND ordered_at >= created_at),
			mode() WITHIN GROUP (ORDER BY currency)
		FROM live.claims WHERE session_id = $1`, sess.ID).Scan(&st.Claims, &st.Locked, &st.Ordered, &st.Expired, &st.Released,
		&st.Cancelled, &st.Orders, &st.ClaimedValueMinor, &st.LockedValueMinor, &st.OrderedValueMinor, &avg, &cur); err != nil {
		return st, err
	}
	if cur != nil && *cur != "" {
		st.Currency = *cur
	}
	if avg != nil {
		v := int64(*avg + 0.5)
		st.AvgLockToOrderSecs = &v
	}
	st.ClaimsByStatus[ClaimLocked], st.ClaimsByStatus[ClaimOrdered] = st.Locked, st.Ordered
	st.ClaimsByStatus[ClaimExpired], st.ClaimsByStatus[ClaimReleased], st.ClaimsByStatus[ClaimCancelled] = st.Expired, st.Released, st.Cancelled

	// revenue: distinct orders (one order may carry several claims of the same viewer), cancelled excluded
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(t), 0)::bigint FROM (
			SELECT DISTINCT ON (order_id) order_total_minor AS t FROM live.claims
			 WHERE session_id = $1 AND status = 'ordered' AND order_id IS NOT NULL AND order_total_minor IS NOT NULL
			   AND coalesce(order_currency, currency) = $2
			 ORDER BY order_id, ordered_at) d`, sess.ID, st.Currency).Scan(&st.RevenueMinor); err != nil {
		return st, err
	}
	st.ConversionBP = conversionBP(st.Ordered+st.Cancelled, st.Claims)
	st.ConversionRate = float64(st.ConversionBP) / 10000

	// per product
	rows, err = tx.Query(ctx, `SELECT product_id, max(code), max(product_name), count(*),
			count(*) FILTER (WHERE status IN ('ordered','cancelled')),
			coalesce(sum(qty), 0)::text, coalesce(sum(qty) FILTER (WHERE status IN ('ordered','cancelled')), 0)::text,
			coalesce(sum(round(unit_price_minor * qty)), 0)::bigint, max(created_at)
		FROM live.claims WHERE session_id = $1 GROUP BY product_id ORDER BY count(*) DESC, max(created_at) DESC LIMIT 20`, sess.ID)
	if err != nil {
		return st, err
	}
	idx := map[uuid.UUID]int{}
	for rows.Next() {
		var p ProductStat
		var q1, q2 string
		if err := rows.Scan(&p.ProductID, &p.Code, &p.Name, &p.Claims, &p.Ordered, &q1, &q2, &p.ValueMinor, &p.LastClaimAt); err != nil {
			rows.Close()
			return st, err
		}
		p.QtyClaimed, _ = qty.Parse(q1)
		p.QtyOrdered, _ = qty.Parse(q2)
		idx[p.ProductID] = len(st.TopProducts)
		st.TopProducts = append(st.TopProducts, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	rows, err = tx.Query(ctx, `SELECT product_id, count(*) FILTER (WHERE action = 'out_of_stock'),
			count(*) FILTER (WHERE action = 'none' AND action_reason = 'price_question')
		FROM live.comments WHERE session_id = $1 AND product_id IS NOT NULL GROUP BY product_id`, sess.ID)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid uuid.UUID
		var oos, asks int
		if err := rows.Scan(&pid, &oos, &asks); err != nil {
			return st, err
		}
		if i, ok := idx[pid]; ok {
			st.TopProducts[i].OutOfStock, st.TopProducts[i].PriceAsks = oos, asks
		}
	}
	return st, rows.Err()
}

// conversionBP is converted / claims in basis points (integer, rounded half up).
func conversionBP(converted, claims int) int {
	if claims <= 0 {
		return 0
	}
	return (converted*10000 + claims/2) / claims
}

// snapshot is the frozen form stored in live.sessions.stats when the session ends.
func (st Stats) snapshot() map[string]any {
	return map[string]any{
		"comments": st.Comments, "viewers": st.Viewers, "claims": st.Claims, "locked": st.Locked, "ordered": st.Ordered,
		"expired": st.Expired, "released": st.Released, "cancelled": st.Cancelled, "orders": st.Orders,
		"conversion_bp": st.ConversionBP, "revenue_minor": st.RevenueMinor, "claimed_value_minor": st.ClaimedValueMinor,
		"currency": st.Currency, "replies_sent": st.RepliesSent, "computed_at": st.ComputedAt.Format(time.RFC3339),
	}
}

// Stats returns the console numbers of a session.
func (s *service) Stats(ctx context.Context, tenantID, sessionID uuid.UUID) (Stats, error) {
	var st Stats
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, sessionID, "")
		if err != nil {
			return err
		}
		st, err = s.statsTx(ctx, tx, sess)
		return err
	})
	return st, err
}

// Overview aggregates stats over the tenant's sessions in a window (console dashboard header).
type Overview struct {
	From           time.Time `json:"from"`
	To             time.Time `json:"to"`
	Sessions       int       `json:"sessions"`
	LiveNow        int       `json:"live_now"`
	Comments       int       `json:"comments"`
	Claims         int       `json:"claims"`
	Ordered        int       `json:"ordered"`
	Expired        int       `json:"expired"`
	Locked         int       `json:"locked"`
	Orders         int       `json:"orders"`
	ConversionBP   int       `json:"conversion_bp"`
	ConversionRate float64   `json:"conversion_rate"`
	RevenueMinor   int64     `json:"revenue_minor"`
	Currency       string    `json:"currency"`
	// Timezone: the IANA zone a `from`/`to` date was read in — the workspace's (D-024, BUG-1043), Asia/Dhaka while it
	// cannot be read (the handler logs a warning then). Set by the HTTP handler.
	Timezone string `json:"timezone,omitempty"`
}

// Overview computes tenant-wide live numbers for sessions created in [from, to).
func (s *service) Overview(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (Overview, error) {
	o := Overview{From: from, To: to, Currency: "BDT"}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'live') FROM live.sessions
			WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(&o.Sessions, &o.LiveNow); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM live.comments c JOIN live.sessions s ON s.id = c.session_id
			WHERE s.created_at >= $1 AND s.created_at < $2`, from, to).Scan(&o.Comments); err != nil {
			return err
		}
		var cancelled int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE c.status = 'ordered'),
				count(*) FILTER (WHERE c.status = 'expired'), count(*) FILTER (WHERE c.status = 'locked'),
				count(*) FILTER (WHERE c.status = 'cancelled'), count(DISTINCT c.order_id) FILTER (WHERE c.status = 'ordered')
			FROM live.claims c JOIN live.sessions s ON s.id = c.session_id
			WHERE s.created_at >= $1 AND s.created_at < $2`, from, to).Scan(&o.Claims, &o.Ordered, &o.Expired, &o.Locked,
			&cancelled, &o.Orders); err != nil {
			return err
		}
		o.ConversionBP = conversionBP(o.Ordered+cancelled, o.Claims)
		o.ConversionRate = float64(o.ConversionBP) / 10000
		return tx.QueryRow(ctx, `SELECT coalesce(sum(t), 0)::bigint FROM (
				SELECT DISTINCT ON (c.order_id) c.order_total_minor AS t FROM live.claims c JOIN live.sessions s ON s.id = c.session_id
				 WHERE s.created_at >= $1 AND s.created_at < $2 AND c.status = 'ordered' AND c.order_id IS NOT NULL
				   AND c.order_total_minor IS NOT NULL AND coalesce(c.order_currency, c.currency) = 'BDT'
				 ORDER BY c.order_id, c.ordered_at) d`, from, to).Scan(&o.RevenueMinor)
	})
	return o, err
}
