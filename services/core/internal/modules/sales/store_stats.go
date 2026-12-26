package sales

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- sweeps, events, stats -------------------------------------------------------------

// staleOrders returns ids of orders eligible for auto-cancel (no money paid).
func (store) staleOrders(ctx context.Context, tx pgx.Tx, statuses []string, confirmedBefore time.Time,
	draftsBefore *time.Time, limit int) ([]uuid.UUID, error) {
	return db.All(ctx, tx, db.Column[uuid.UUID], `SELECT id FROM sales.orders
		WHERE paid_minor = 0 AND (
		  (status = ANY($1) AND confirmed_at < $2)
		  OR ($3::timestamptz IS NOT NULL AND status = 'draft' AND created_at < $3::timestamptz))
		ORDER BY created_at LIMIT $4`, statuses, confirmedBefore, draftsBefore, limit)
}

// hasUnverified reports whether any order could still become stale (keeps the hourly sweep chain alive).
func (store) hasOpenForSweep(ctx context.Context, tx pgx.Tx) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sales.orders
		WHERE status IN ('draft','pending_verification','voice_confirming','advance_required'))`).Scan(&ok)
	return ok, err
}

func (store) ordersByReservationRef(ctx context.Context, tx pgx.Tx, ref string) ([]uuid.UUID, error) {
	return db.All(ctx, tx, db.Column[uuid.UUID], `SELECT id FROM sales.orders WHERE reservation_ref = $1`, ref)
}

// peerModuleEnabled reports whether another module is enabled for the tenant,
// as last told by ops.module.enabled/disabled (no record = enabled).
func (store) peerModuleEnabled(ctx context.Context, tx pgx.Tx, moduleID string) (bool, error) {
	var on bool
	err := tx.QueryRow(ctx, `SELECT enabled FROM sales.peer_modules WHERE module_id = $1`, moduleID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	return on, err
}

// setPeerModule records a module enablement change; older changes than the
// stored one are ignored (events may arrive out of order). Reports whether it applied.
func (store) setPeerModule(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, moduleID string, enabled bool,
	at time.Time, eventID uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO sales.peer_modules (id, tenant_id, module_id, enabled, changed_at, source_event_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant_id, module_id) DO UPDATE SET enabled = EXCLUDED.enabled, changed_at = EXCLUDED.changed_at,
		  source_event_id = EXCLUDED.source_event_id
		WHERE sales.peer_modules.changed_at < EXCLUDED.changed_at`, ids.New(), tenantID, moduleID, enabled, at, eventID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ordersOfContact returns the ids of a contact's orders (oldest first).
func (store) ordersOfContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) ([]uuid.UUID, error) {
	return db.All(ctx, tx, db.Column[uuid.UUID], `SELECT id FROM sales.orders WHERE contact_id = $1 ORDER BY created_at, id`, contactID)
}

// erasePIIText blanks the free-text fields of an order's lines and returns
// that may name or describe the customer (data-subject erasure).
func (store) erasePIIText(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE sales.order_lines SET note = '' WHERE order_id = $1 AND note <> ''`, orderID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE sales.returns SET notes = '', updated_at = now(), version = version + 1 WHERE order_id = $1 AND notes <> ''`, orderID)
	return err
}

func (store) repointContact(ctx context.Context, tx pgx.Tx, winner uuid.UUID, merged []uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE sales.orders SET contact_id = $1, updated_at = $3, version = version + 1
		WHERE contact_id = ANY($2) AND contact_id <> $1`, winner, merged, now)
	return tag.RowsAffected(), err
}

// StatusCount is one bucket of the dashboard.
type StatusCount struct {
	Status contracts.OrderStatus `json:"status"`
	Count  int64                 `json:"count"`
}

// Window summarises orders created in [From, To) in one currency (the workspace's, Stats.Currency); orders in other
// currencies are counted and summed per currency in OtherCurrencies (BUG-1025: totals of every currency were added up).
type Window struct {
	From          time.Time     `json:"from"`
	To            time.Time     `json:"to"`
	Orders        int64         `json:"orders"`
	ByStatus      []StatusCount `json:"by_status"`
	GMVMinor      int64         `json:"gmv_minor"` // Σ total of confirmed (non-draft, non-cancelled) orders
	AOVMinor      int64         `json:"aov_minor"`
	Delivered     int64         `json:"delivered"`
	Refused       int64         `json:"refused"`
	Returned      int64         `json:"returned"`
	Cancelled     int64         `json:"cancelled"`
	DeliveryRate  *float64      `json:"delivery_rate"` // delivered / (delivered + refused + returned); null when none
	ByChannel     []ChannelGMV  `json:"by_channel"`
	DeliveredGMV  int64         `json:"delivered_gmv_minor"`
	PendingAction int64         `json:"pending_action"` // pending_verification + voice + advance + ready_for_dispatch
	// OtherCurrencies are the window's orders in currencies other than Stats.Currency, most orders first; empty in a
	// single-currency workspace.
	OtherCurrencies []CurrencyGMV `json:"other_currencies" ts:"?"`
}

// CurrencyGMV is a window's volume in one other currency: Orders counted as Window.Orders (drafts and cancelled
// included), GMVMinor as Window.GMVMinor and ByChannel as Window.ByChannel, in that currency's minor units. ByChannel
// lets a page count the channels of every order (the home page's channel mix) without adding currencies together.
type CurrencyGMV struct {
	Currency  string       `json:"currency"`
	Orders    int64        `json:"orders"`
	GMVMinor  int64        `json:"gmv_minor"`
	ByChannel []ChannelGMV `json:"by_channel" ts:"?"`
}

// ChannelGMV is per-channel volume.
type ChannelGMV struct {
	Channel  contracts.Channel `json:"channel"`
	Orders   int64             `json:"orders"`
	GMVMinor int64             `json:"gmv_minor"`
}

// branchClause narrows a dashboard query to branches (httpx.BranchScope.Narrow, public beta B2): nil = every branch,
// else `AND branch_id = ANY($4)`; the ids ride as the query's fourth argument.
func branchClause(branches []uuid.UUID) (string, []any) {
	if branches == nil {
		return "", nil
	}
	return " AND branch_id = ANY($4)", []any{branches}
}

// window summarises the orders created in [from, to) in one currency, every branch's or only those in branches.
func (store) window(ctx context.Context, tx pgx.Tx, from, to time.Time, currency string, branches []uuid.UUID) (Window, error) {
	w := Window{From: from, To: to, ByStatus: []StatusCount{}, ByChannel: []ChannelGMV{}, OtherCurrencies: []CurrencyGMV{}}
	br, brArgs := branchClause(branches)
	args := append([]any{from, to, currency}, brArgs...)
	rows, err := tx.Query(ctx, `SELECT status, count(*), coalesce(sum(total_minor), 0)::bigint FROM sales.orders
		WHERE created_at >= $1 AND created_at < $2 AND currency = $3`+br+` GROUP BY status ORDER BY status`, args...)
	if err != nil {
		return w, err
	}
	for rows.Next() {
		var st string
		var n, total int64
		if err := rows.Scan(&st, &n, &total); err != nil {
			rows.Close()
			return w, err
		}
		s := contracts.OrderStatus(st)
		w.ByStatus = append(w.ByStatus, StatusCount{Status: s, Count: n})
		w.Orders += n
		switch s {
		case contracts.StatusDraft:
		case contracts.StatusCancelled:
			w.Cancelled += n
		default:
			w.GMVMinor += total
		}
		switch s {
		case contracts.StatusDelivered:
			w.Delivered += n
			w.DeliveredGMV += total
		case contracts.StatusRefused:
			w.Refused += n
		case contracts.StatusReturned:
			w.Returned += n
		case contracts.StatusPendingVerification, contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired,
			contracts.StatusReadyForDispatch:
			w.PendingAction += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return w, err
	}
	confirmed := w.Orders - w.Cancelled
	for _, b := range w.ByStatus {
		if b.Status == contracts.StatusDraft {
			confirmed -= b.Count
		}
	}
	if confirmed > 0 {
		w.AOVMinor = w.GMVMinor / confirmed
	}
	if done := w.Delivered + w.Refused + w.Returned; done > 0 {
		r := float64(w.Delivered) / float64(done)
		w.DeliveryRate = &r
	}
	rows, err = tx.Query(ctx, `SELECT channel, count(*), coalesce(sum(total_minor), 0)::bigint FROM sales.orders
		WHERE created_at >= $1 AND created_at < $2 AND currency = $3 AND status NOT IN ('draft','cancelled')`+br+`
		GROUP BY channel ORDER BY 3 DESC, channel`, args...)
	if err != nil {
		return w, err
	}
	for rows.Next() {
		var c ChannelGMV
		var ch string
		if err := rows.Scan(&ch, &c.Orders, &c.GMVMinor); err != nil {
			rows.Close()
			return w, err
		}
		c.Channel = contracts.Channel(ch)
		w.ByChannel = append(w.ByChannel, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return w, err
	}
	rows, err = tx.Query(ctx, `SELECT currency, count(*),
		coalesce(sum(total_minor) FILTER (WHERE status NOT IN ('draft','cancelled')), 0)::bigint FROM sales.orders
		WHERE created_at >= $1 AND created_at < $2 AND currency <> $3`+br+`
		GROUP BY currency ORDER BY 2 DESC, currency`, args...)
	if err != nil {
		return w, err
	}
	at := map[string]int{}
	for rows.Next() {
		c := CurrencyGMV{ByChannel: []ChannelGMV{}}
		if err := rows.Scan(&c.Currency, &c.Orders, &c.GMVMinor); err != nil {
			rows.Close()
			return w, err
		}
		at[c.Currency] = len(w.OtherCurrencies)
		w.OtherCurrencies = append(w.OtherCurrencies, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(w.OtherCurrencies) == 0 {
		return w, err
	}
	rows, err = tx.Query(ctx, `SELECT currency, channel, count(*), coalesce(sum(total_minor), 0)::bigint FROM sales.orders
		WHERE created_at >= $1 AND created_at < $2 AND currency <> $3 AND status NOT IN ('draft','cancelled')`+br+`
		GROUP BY currency, channel ORDER BY currency, 4 DESC, channel`, args...)
	if err != nil {
		return w, err
	}
	defer rows.Close()
	for rows.Next() {
		var c ChannelGMV
		var cur, ch string
		if err := rows.Scan(&cur, &ch, &c.Orders, &c.GMVMinor); err != nil {
			return w, err
		}
		c.Channel = contracts.Channel(ch)
		if i, ok := at[cur]; ok {
			w.OtherCurrencies[i].ByChannel = append(w.OtherCurrencies[i].ByChannel, c)
		}
	}
	return w, rows.Err()
}

// openByStatus counts every order currently in each status (all time), every branch's or only those in branches.
func (store) openByStatus(ctx context.Context, tx pgx.Tx, branches []uuid.UUID) ([]StatusCount, error) {
	q, args := `SELECT status, count(*) FROM sales.orders`, []any{}
	if branches != nil {
		q, args = q+` WHERE branch_id = ANY($1)`, []any{branches}
	}
	rows, err := tx.Query(ctx, q+` GROUP BY status ORDER BY status`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StatusCount{}
	for rows.Next() {
		var st string
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out = append(out, StatusCount{Status: contracts.OrderStatus(st), Count: n})
	}
	return out, rows.Err()
}
