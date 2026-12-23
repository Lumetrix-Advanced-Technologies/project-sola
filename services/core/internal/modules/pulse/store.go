package pulse

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// store holds every SQL statement of pulse. All methods run inside a tenant transaction (RLS scopes the rows);
// parameters are always bound, never concatenated. Dates are calendar days in the workspace's zone (BUG-1043; Asia/Dhaka
// for a Bangladeshi workspace, pulse.day_zones says which).
type store struct{}

// --- locks --------------------------------------------------------------------------------------

// The global lock order (deadlock free): a transaction takes at most one order lock, then ad-cost group locks sorted
// by (day, campaign), then rows, then kpi_dirty days sorted. A transaction never holds the locks of two orders:
// code that re-derives several orders runs one transaction per order (mutateEach), and code that re-splits many
// groups (ads sync, rebuild) takes no order lock at all (BUG-0113).

// lockObserver, when set, sees every advisory lock request in the order a transaction makes it (orderID is
// uuid.Nil for a group lock). Tests only (export_test.go) use it to assert the global lock order; nil in production.
var lockObserver atomic.Pointer[func(tx pgx.Tx, orderID, campaignID uuid.UUID, day string)]

func observeLock(tx pgx.Tx, orderID, campaignID uuid.UUID, day string) {
	if f := lockObserver.Load(); f != nil {
		(*f)(tx, orderID, campaignID, day)
	}
}

// lockOrder serialises every mutation of one order's economics (events of different consumers race).
func (store) lockOrder(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID) error {
	observeLock(tx, orderID, uuid.Nil, "")
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "pulse:order:"+tenantID.String()+":"+orderID.String())
	return err
}

// lockGroup serialises ad-cost allocation of one (campaign, day).
func (store) lockGroup(ctx context.Context, tx pgx.Tx, tenantID, campaignID uuid.UUID, day string) error {
	observeLock(tx, uuid.Nil, campaignID, day)
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "pulse:alloc:"+tenantID.String()+":"+campaignID.String()+":"+day)
	return err
}

// --- order economics ----------------------------------------------------------------------------

// econRow mirrors pulse.order_economics (inputs from events + derived columns).
type econRow struct {
	ID                   uuid.UUID  `db:"id"`
	TenantID             uuid.UUID  `db:"tenant_id"`
	OrderID              uuid.UUID  `db:"order_id"`
	Number               string     `db:"number"`
	Status               string     `db:"status"`
	Stage                int        `db:"stage"`
	Channel              string     `db:"channel"`
	BranchID             uuid.UUID  `db:"branch_id"` // the order's branch (beta B1); the default branch when no event named one
	ContactID            *uuid.UUID `db:"contact_id"`
	ConversationID       *uuid.UUID `db:"conversation_id"`
	Currency             string     `db:"currency"`
	PaymentMethod        string     `db:"payment_method"`
	DeliveryZone         string     `db:"delivery_zone"`
	Source               string     `db:"source"`
	AdRef                string     `db:"ad_ref"`
	CampaignRef          string     `db:"campaign_ref"`
	PostID               string     `db:"post_id"`
	OrderVersion         int        `db:"order_version"`
	Seeded               bool       `db:"seeded"`
	TotalMinor           int64      `db:"total_minor"`
	TaxMinor             int64      `db:"tax_minor"`
	DeliveryChargeMinor  int64      `db:"delivery_charge_minor"`
	DiscountMinor        int64      `db:"discount_minor"`
	PrepaidMinor         int64      `db:"prepaid_minor"`
	CODCollectedMinor    *int64     `db:"cod_collected_minor"`
	Lines                []factLine `db:"lines"`
	LinesCostMinor       int64      `db:"lines_cost_minor"`
	LinesCostComplete    bool       `db:"lines_cost_complete"`
	CatalogCostMinor     *int64     `db:"catalog_cost_minor"`
	RevenueExVATMinor    int64      `db:"revenue_ex_vat_minor"`
	COGSMinor            int64      `db:"cogs_minor"`
	ForwardShippingMinor int64      `db:"forward_shipping_minor"`
	ReturnShippingMinor  int64      `db:"return_shipping_minor"`
	CODFeeMinor          int64      `db:"cod_fee_minor"`
	GatewayFeeMinor      int64      `db:"gateway_fee_minor"`
	PackagingMinor       int64      `db:"packaging_minor"`
	AdCostAllocatedMinor int64      `db:"ad_cost_allocated_minor"`
	NetProfitMinor       int64      `db:"net_profit_minor"`
	COGSSource           string     `db:"cogs_source"`
	ShippingSource       string     `db:"shipping_source"`
	CreatedAt            time.Time  `db:"created_at"`
	PlacedAt             *time.Time `db:"placed_at"`
	VerifiedAt           *time.Time `db:"verified_at"`
	DispatchedAt         *time.Time `db:"dispatched_at"`
	DeliveredAt          *time.Time `db:"delivered_at"`
	FailedAt             *time.Time `db:"failed_at"`
	CancelledAt          *time.Time `db:"cancelled_at"`
	CreatedOn            time.Time  `db:"created_on"`
	PlacedOn             *time.Time `db:"placed_on"`
	VerifiedOn           *time.Time `db:"verified_on"`
	DispatchedOn         *time.Time `db:"dispatched_on"`
	DeliveredOn          *time.Time `db:"delivered_on"`
	FailedOn             *time.Time `db:"failed_on"`
	CancelledOn          *time.Time `db:"cancelled_on"`
	UpdatedAt            time.Time  `db:"updated_at"`
}

// econWriteCols are the columns an upsert writes (everything but the identity columns).
var econWriteCols = []string{"number", "status", "stage", "channel", "branch_id", "contact_id", "conversation_id", "currency", "payment_method",
	"delivery_zone", "source", "ad_ref", "campaign_ref", "post_id", "order_version", "seeded", "total_minor", "tax_minor",
	"delivery_charge_minor", "discount_minor", "prepaid_minor", "cod_collected_minor", "lines", "lines_cost_minor",
	"lines_cost_complete", "catalog_cost_minor", "revenue_ex_vat_minor", "cogs_minor", "forward_shipping_minor",
	"return_shipping_minor", "cod_fee_minor", "gateway_fee_minor", "packaging_minor", "ad_cost_allocated_minor",
	"net_profit_minor", "cogs_source", "shipping_source", "created_at", "placed_at", "verified_at", "dispatched_at",
	"delivered_at", "failed_at", "cancelled_at", "created_on", "placed_on", "verified_on", "dispatched_on", "delivered_on",
	"failed_on", "cancelled_on", "updated_at"}

var econUpsertSQL = func() string {
	cols := append([]string{"id", "tenant_id", "order_id"}, econWriteCols...)
	ph := make([]string, len(cols))
	for i, c := range cols {
		ph[i] = "@" + c
	}
	set := make([]string, len(econWriteCols))
	for i, c := range econWriteCols {
		set[i] = c + " = EXCLUDED." + c
	}
	return "INSERT INTO pulse.order_economics (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(ph, ", ") +
		") ON CONFLICT (tenant_id, order_id) DO UPDATE SET " + strings.Join(set, ", ")
}()

func (r *econRow) args() pgx.NamedArgs {
	lines := r.Lines
	if lines == nil {
		lines = []factLine{}
	}
	return pgx.NamedArgs{"id": r.ID, "tenant_id": r.TenantID, "order_id": r.OrderID, "number": r.Number, "status": r.Status,
		"stage": r.Stage, "channel": r.Channel, "branch_id": r.BranchID, "contact_id": r.ContactID, "conversation_id": r.ConversationID,
		"currency": r.Currency, "payment_method": r.PaymentMethod, "delivery_zone": r.DeliveryZone, "source": r.Source,
		"ad_ref": r.AdRef, "campaign_ref": r.CampaignRef, "post_id": r.PostID, "order_version": r.OrderVersion, "seeded": r.Seeded,
		"total_minor": r.TotalMinor, "tax_minor": r.TaxMinor, "delivery_charge_minor": r.DeliveryChargeMinor,
		"discount_minor": r.DiscountMinor, "prepaid_minor": r.PrepaidMinor, "cod_collected_minor": r.CODCollectedMinor,
		"lines": lines, "lines_cost_minor": r.LinesCostMinor, "lines_cost_complete": r.LinesCostComplete,
		"catalog_cost_minor": r.CatalogCostMinor, "revenue_ex_vat_minor": r.RevenueExVATMinor, "cogs_minor": r.COGSMinor,
		"forward_shipping_minor": r.ForwardShippingMinor, "return_shipping_minor": r.ReturnShippingMinor,
		"cod_fee_minor": r.CODFeeMinor, "gateway_fee_minor": r.GatewayFeeMinor, "packaging_minor": r.PackagingMinor,
		"ad_cost_allocated_minor": r.AdCostAllocatedMinor, "net_profit_minor": r.NetProfitMinor,
		"cogs_source": r.COGSSource, "shipping_source": r.ShippingSource, "created_at": r.CreatedAt, "placed_at": r.PlacedAt,
		"verified_at": r.VerifiedAt, "dispatched_at": r.DispatchedAt, "delivered_at": r.DeliveredAt, "failed_at": r.FailedAt,
		"cancelled_at": r.CancelledAt, "created_on": r.CreatedOn, "placed_on": r.PlacedOn, "verified_on": r.VerifiedOn,
		"dispatched_on": r.DispatchedOn, "delivered_on": r.DeliveredOn, "failed_on": r.FailedOn, "cancelled_on": r.CancelledOn,
		"updated_at": r.UpdatedAt}
}

func (store) saveOrder(ctx context.Context, tx pgx.Tx, r *econRow) error {
	_, err := tx.Exec(ctx, econUpsertSQL, r.args())
	return err
}

// order loads one order's economics; ok is false when pulse has not seen the order.
func (store) order(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (econRow, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.order_economics WHERE order_id = $1`, orderID)
	if err != nil {
		return econRow{}, false, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[econRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return econRow{}, false, nil
	}
	return r, err == nil, err
}

// --- cost facts (shield, stock) -----------------------------------------------------------------

// costRow mirrors pulse.order_costs.
type costRow struct {
	ID              uuid.UUID        `db:"id"`
	TenantID        uuid.UUID        `db:"tenant_id"`
	OrderID         uuid.UUID        `db:"order_id"`
	Courier         string           `db:"courier"`
	ForwardFeeMinor *int64           `db:"forward_fee_minor"`
	ForwardFeeRank  int              `db:"forward_fee_rank"`
	ReturnFeeMinor  *int64           `db:"return_fee_minor"`
	CODFeeMinor     *int64           `db:"cod_fee_minor"`
	Advances        map[string]int64 `db:"advances"`
	AdvanceRefunds  map[string]int64 `db:"advance_refunds"`
	UpdatedAt       time.Time        `db:"updated_at"`
	// Online are the order's online payments (ADR-0021) keyed by payments attempt id.
	Online map[string]onlineFact `db:"online"`
}

// onlineFact is what payments reported about one online payment of an order (amounts are cumulative: the largest
// report wins, so redeliveries and out-of-order events converge).
type onlineFact struct {
	Provider string `json:"provider"`
	Captured int64  `json:"captured_minor"`
	Refunded int64  `json:"refunded_minor"`
	Lost     int64  `json:"lost_minor"` // chargebacks lost
	Fee      *int64 `json:"fee_minor,omitempty"`
}

// onlineTotals sums the online payments: money still held, the provider fees known, and the captured money those
// known fees cover (the rest of the paid money is estimated at gateway_fee_bps).
func (c costRow) onlineTotals() (net, fees, covered int64) {
	for k, f := range c.Online {
		if strings.HasPrefix(k, "dispute:") {
			continue // a dispute marker (applyOnlineDispute), not a payment
		}
		net += max(f.Captured-f.Refunded-f.Lost, 0)
		if f.Fee != nil {
			fees += *f.Fee
			covered += f.Captured
		}
	}
	return net, fees, covered
}

// advanceNet is the advance money the customer paid and did not get back.
func (c costRow) advanceNet() int64 {
	var n int64
	for id, v := range c.Advances {
		n += v - c.AdvanceRefunds[id]
	}
	for id, v := range c.AdvanceRefunds {
		if _, paid := c.Advances[id]; !paid {
			n -= v // a refund seen before its payment: the payment will net it out
		}
	}
	return max(n, 0)
}

func (store) costs(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (costRow, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.order_costs WHERE order_id = $1`, orderID)
	if err != nil {
		return costRow{}, false, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[costRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return costRow{}, false, nil
	}
	return r, err == nil, err
}

func (store) saveCosts(ctx context.Context, tx pgx.Tx, c *costRow) error {
	if c.Advances == nil {
		c.Advances = map[string]int64{}
	}
	if c.AdvanceRefunds == nil {
		c.AdvanceRefunds = map[string]int64{}
	}
	if c.Online == nil {
		c.Online = map[string]onlineFact{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO pulse.order_costs
		(id, tenant_id, order_id, courier, forward_fee_minor, forward_fee_rank, return_fee_minor, cod_fee_minor, advances, advance_refunds, updated_at, online)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (tenant_id, order_id) DO UPDATE SET courier = EXCLUDED.courier, forward_fee_minor = EXCLUDED.forward_fee_minor,
		  forward_fee_rank = EXCLUDED.forward_fee_rank, return_fee_minor = EXCLUDED.return_fee_minor,
		  cod_fee_minor = EXCLUDED.cod_fee_minor, advances = EXCLUDED.advances, advance_refunds = EXCLUDED.advance_refunds,
		  updated_at = EXCLUDED.updated_at, online = EXCLUDED.online`,
		c.ID, c.TenantID, c.OrderID, c.Courier, c.ForwardFeeMinor, c.ForwardFeeRank, c.ReturnFeeMinor, c.CODFeeMinor,
		c.Advances, c.AdvanceRefunds, c.UpdatedAt, c.Online)
	return err
}

// stockMove is one stock.move.completed operation of an order.
type stockMove struct {
	OperationID uuid.UUID
	OrderID     uuid.UUID
	Kind        string // outgoing | return
	CostMinor   int64
	DoneAt      time.Time
}

func (store) saveStockMove(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, m stockMove) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.stock_moves (id, tenant_id, operation_id, order_id, kind, cost_minor, done_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id, operation_id) DO UPDATE SET order_id = EXCLUDED.order_id, kind = EXCLUDED.kind,
		  cost_minor = EXCLUDED.cost_minor, done_at = EXCLUDED.done_at`,
		ids.New(), tenantID, m.OperationID, m.OrderID, m.Kind, m.CostMinor, m.DoneAt)
	return err
}

// stockCost is Σ outgoing − Σ return cost of the order; nil when stock reported no move for it.
func (store) stockCost(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*int64, error) {
	var n int
	var cost int64
	err := tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(CASE kind WHEN 'outgoing' THEN cost_minor ELSE -cost_minor END), 0)
		FROM pulse.stock_moves WHERE order_id = $1`, orderID).Scan(&n, &cost)
	if err != nil || n == 0 {
		return nil, err
	}
	return &cost, nil
}

// --- conversations, touches, carts --------------------------------------------------------------

type conversation struct {
	ConversationID uuid.UUID
	ContactID      *uuid.UUID
	Channel        string
	Source         string
	AdRef          string
	CampaignRef    string
	StartedAt      time.Time
	Seeded         bool
}

// upsertConversation merges a conversation: the earliest start wins; a known ad reference is never erased.
// started_on is the start's day in loc, the workspace's zone.
func (store) upsertConversation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c conversation, loc *time.Location) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.conversations
		(id, tenant_id, conversation_id, contact_id, channel, source, ad_ref, campaign_ref, started_at, started_on, seeded)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::date,$11)
		ON CONFLICT (tenant_id, conversation_id) DO UPDATE SET
		  contact_id = coalesce(pulse.conversations.contact_id, EXCLUDED.contact_id),
		  channel = CASE WHEN pulse.conversations.channel = '' THEN EXCLUDED.channel ELSE pulse.conversations.channel END,
		  source = CASE WHEN EXCLUDED.source = 'ad' OR pulse.conversations.source = 'organic' THEN EXCLUDED.source ELSE pulse.conversations.source END,
		  ad_ref = CASE WHEN EXCLUDED.ad_ref <> '' THEN EXCLUDED.ad_ref ELSE pulse.conversations.ad_ref END,
		  campaign_ref = CASE WHEN EXCLUDED.campaign_ref <> '' THEN EXCLUDED.campaign_ref ELSE pulse.conversations.campaign_ref END,
		  started_at = least(pulse.conversations.started_at, EXCLUDED.started_at),
		  started_on = (least(pulse.conversations.started_at, EXCLUDED.started_at) AT TIME ZONE $12::text)::date`,
		ids.New(), tenantID, c.ConversationID, c.ContactID, c.Channel, c.Source, c.AdRef, c.CampaignRef, c.StartedAt, dayOf(c.StartedAt, loc), c.Seeded,
		clock.ZoneName(loc))
	return err
}

// touchRow mirrors pulse.touches.
type touchRow struct {
	ID             uuid.UUID  `db:"id"`
	TenantID       uuid.UUID  `db:"tenant_id"`
	ConversationID uuid.UUID  `db:"conversation_id"`
	ContactID      *uuid.UUID `db:"contact_id"`
	Channel        string     `db:"channel"`
	AdRef          string     `db:"ad_ref"`
	CampaignRef    string     `db:"campaign_ref"`
	Source         string     `db:"source"`
	TouchedAt      time.Time  `db:"touched_at"`
}

// insertTouch records an ad touch once per (conversation, ad, campaign); the earliest time is kept.
func (store) insertTouch(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, t touchRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.touches (id, tenant_id, conversation_id, contact_id, channel, ad_ref, campaign_ref, source, touched_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (tenant_id, conversation_id, ad_ref, campaign_ref) DO UPDATE SET
		  contact_id = coalesce(pulse.touches.contact_id, EXCLUDED.contact_id),
		  touched_at = least(pulse.touches.touched_at, EXCLUDED.touched_at)`,
		ids.New(), tenantID, t.ConversationID, t.ContactID, t.Channel, t.AdRef, t.CampaignRef, t.Source, t.TouchedAt)
	return err
}

// touchesFor loads the touches of a conversation or a contact between lo and hi.
func (store) touchesFor(ctx context.Context, tx pgx.Tx, conversationID, contactID *uuid.UUID, lo, hi time.Time) ([]Touch, error) {
	rows, err := tx.Query(ctx, `SELECT conversation_id, contact_id, ad_ref, campaign_ref, touched_at FROM pulse.touches
		WHERE (conversation_id = $1 OR contact_id = $2) AND touched_at BETWEEN $3 AND $4
		ORDER BY touched_at, ad_ref, campaign_ref LIMIT 200`, conversationID, contactID, lo, hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Touch
	for rows.Next() {
		var t Touch
		if err := rows.Scan(&t.ConversationID, &t.ContactID, &t.AdRef, &t.CampaignRef, &t.At); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ordersForTouch lists orders a new touch could earn: same conversation or contact, created after the touch
// (minus grace) and inside the window.
func (store) ordersForTouch(ctx context.Context, tx pgx.Tx, conversationID uuid.UUID, contactID *uuid.UUID, lo, hi time.Time, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT order_id FROM pulse.order_economics
		WHERE (conversation_id = $1 OR contact_id = $2) AND created_at BETWEEN $3 AND $4
		ORDER BY created_at LIMIT $5`, conversationID, contactID, lo, hi, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

type cart struct {
	JTI            uuid.UUID
	Channel        string
	ConversationID *uuid.UUID
	ContactID      *uuid.UUID
	OrderID        *uuid.UUID
	AmountMinor    *int64
	Currency       string
	IssuedAt       time.Time
	OpenedAt       *time.Time
	CompletedAt    *time.Time
	Seeded         bool
}

// upsertCart merges link facts: issued / opened / completed events may arrive in any order. issued_on is the day in
// loc, the workspace's zone.
func (store) upsertCart(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c cart, loc *time.Location) error {
	cur := c.Currency
	if cur == "" {
		cur = "BDT"
	}
	_, err := tx.Exec(ctx, `INSERT INTO pulse.carts (id, tenant_id, jti, purpose, channel, conversation_id, contact_id, order_id,
		  amount_minor, currency, issued_at, issued_on, opened_at, completed_at, seeded)
		VALUES ($1,$2,$3,'order',$4,$5,$6,$7,$8,$9,$10,$11::date,$12,$13,$14)
		ON CONFLICT (tenant_id, jti) DO UPDATE SET
		  channel = CASE WHEN pulse.carts.channel = '' THEN EXCLUDED.channel ELSE pulse.carts.channel END,
		  conversation_id = coalesce(pulse.carts.conversation_id, EXCLUDED.conversation_id),
		  contact_id = coalesce(pulse.carts.contact_id, EXCLUDED.contact_id),
		  order_id = coalesce(EXCLUDED.order_id, pulse.carts.order_id),
		  amount_minor = coalesce(EXCLUDED.amount_minor, pulse.carts.amount_minor),
		  issued_at = least(pulse.carts.issued_at, EXCLUDED.issued_at),
		  issued_on = (least(pulse.carts.issued_at, EXCLUDED.issued_at) AT TIME ZONE $15::text)::date,
		  opened_at = coalesce(pulse.carts.opened_at, EXCLUDED.opened_at),
		  completed_at = coalesce(EXCLUDED.completed_at, pulse.carts.completed_at)`,
		ids.New(), tenantID, c.JTI, c.Channel, c.ConversationID, c.ContactID, c.OrderID, c.AmountMinor, cur, c.IssuedAt,
		dayOf(c.IssuedAt, loc), c.OpenedAt, c.CompletedAt, c.Seeded, clock.ZoneName(loc))
	return err
}

// --- attributions -------------------------------------------------------------------------------

// attrRow mirrors pulse.attributions.
type attrRow struct {
	ID             uuid.UUID  `db:"id"`
	TenantID       uuid.UUID  `db:"tenant_id"`
	OrderID        uuid.UUID  `db:"order_id"`
	ConversationID *uuid.UUID `db:"conversation_id"`
	ContactID      *uuid.UUID `db:"contact_id"`
	AdRef          string     `db:"ad_ref"`
	CampaignRef    string     `db:"campaign_ref"`
	AdID           *uuid.UUID `db:"ad_id"`
	CampaignID     *uuid.UUID `db:"campaign_id"`
	Model          string     `db:"model"`
	TouchedAt      time.Time  `db:"touched_at"`
	OrderOn        time.Time  `db:"order_on"`
	WeightBP       int        `db:"weight_bp"`
	CreatedAt      time.Time  `db:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"`
}

func (store) attribution(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (attrRow, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.attributions WHERE order_id = $1`, orderID)
	if err != nil {
		return attrRow{}, false, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[attrRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return attrRow{}, false, nil
	}
	return r, err == nil, err
}

func (store) saveAttribution(ctx context.Context, tx pgx.Tx, a *attrRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.attributions (id, tenant_id, order_id, conversation_id, contact_id, ad_ref, campaign_ref,
		  ad_id, campaign_id, model, touched_at, order_on, weight_bp, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$14)
		ON CONFLICT (tenant_id, order_id) DO UPDATE SET conversation_id = EXCLUDED.conversation_id, contact_id = EXCLUDED.contact_id,
		  ad_ref = EXCLUDED.ad_ref, campaign_ref = EXCLUDED.campaign_ref, ad_id = EXCLUDED.ad_id, campaign_id = EXCLUDED.campaign_id,
		  model = EXCLUDED.model, touched_at = EXCLUDED.touched_at, order_on = EXCLUDED.order_on,
		  weight_bp = EXCLUDED.weight_bp, updated_at = EXCLUDED.updated_at`,
		a.ID, a.TenantID, a.OrderID, a.ConversationID, a.ContactID, a.AdRef, a.CampaignRef, a.AdID, a.CampaignID, a.Model,
		a.TouchedAt, a.OrderOn, a.WeightBP, a.UpdatedAt)
	return err
}

// resolveAd maps a Meta ad id to pulse's ad and campaign rows (nil, nil when not synced yet).
func (store) resolveAd(ctx context.Context, tx pgx.Tx, ref string) (adID, campaignID *uuid.UUID, err error) {
	if ref == "" {
		return nil, nil, nil
	}
	var a, c uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id, campaign_id FROM pulse.ads WHERE external_id = $1`, ref).Scan(&a, &c)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &a, &c, nil
}

func (store) resolveCampaign(ctx context.Context, tx pgx.Tx, ref string) (*uuid.UUID, error) {
	if ref == "" {
		return nil, nil
	}
	var c uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM pulse.campaigns WHERE external_id = $1`, ref).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// unresolvedAttributions lists attributions whose ad / campaign rows were unknown when recorded and are known now
// (the ones a re-derivation resolves; references that are still unknown are left for a later sync).
func (store) unresolvedAttributions(ctx context.Context, tx pgx.Tx, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT a.order_id FROM pulse.attributions a
		WHERE a.campaign_id IS NULL
		  AND ((a.ad_ref <> '' AND EXISTS (SELECT 1 FROM pulse.ads x WHERE x.external_id = a.ad_ref))
		    OR (a.campaign_ref <> '' AND EXISTS (SELECT 1 FROM pulse.campaigns c WHERE c.external_id = a.campaign_ref)))
		ORDER BY a.created_at, a.order_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// --- ad-cost allocation -------------------------------------------------------------------------

type allocOrder struct {
	OrderID uuid.UUID
	Live    bool // placed and not cancelled: shares the campaign's spend of the day
}

// groupOrders lists the orders attributed to a campaign on a Dhaka day, oldest first (earlier orders get the
// extra paisa of an uneven split).
func (store) groupOrders(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID, day string) ([]allocOrder, error) {
	rows, err := tx.Query(ctx, `SELECT o.order_id, (o.stage >= 1 AND o.status <> 'cancelled') AS live
		FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
		WHERE a.campaign_id = $1 AND a.order_on = $2::date
		ORDER BY coalesce(o.placed_at, o.created_at), o.order_id`, campaignID, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []allocOrder
	for rows.Next() {
		var a allocOrder
		if err := rows.Scan(&a.OrderID, &a.Live); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (store) groupSpend(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID, day string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(spend_base_minor), 0) FROM pulse.ad_spend_daily WHERE campaign_id = $1 AND date = $2::date`,
		campaignID, day).Scan(&n)
	return n, err
}

// setAllocation stores an order's share of ad cost and keeps net profit consistent with it.
func (store) setAllocation(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, amount int64, at time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE pulse.order_economics SET ad_cost_allocated_minor = $2,
		  net_profit_minor = revenue_ex_vat_minor - cogs_minor - forward_shipping_minor - return_shipping_minor
		    - cod_fee_minor - gateway_fee_minor - packaging_minor - $2, updated_at = $3
		WHERE order_id = $1 AND ad_cost_allocated_minor IS DISTINCT FROM $2`, orderID, amount, at)
	return tag.RowsAffected() > 0, err
}

// --- ad hierarchy -------------------------------------------------------------------------------

// AdAccount is a connected Meta ad account.
type AdAccount struct {
	ID            uuid.UUID  `json:"id" db:"id"`
	TenantID      uuid.UUID  `json:"-" db:"tenant_id"`
	ExternalID    string     `json:"external_id" db:"external_id"`
	Name          string     `json:"name" db:"name"`
	Provider      string     `json:"provider" db:"provider"`
	Currency      string     `json:"currency" db:"currency"`
	Status        string     `json:"status" db:"status"` // active | paused | error
	LastSyncedAt  *time.Time `json:"last_synced_at" db:"last_synced_at"`
	SyncedThrough *time.Time `json:"-" db:"synced_through"`
	LastError     *string    `json:"last_error" db:"last_error"`
	CreatedAt     time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at" db:"updated_at"`
}

func (store) adAccounts(ctx context.Context, tx pgx.Tx) ([]AdAccount, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[AdAccount])
}

func (store) adAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) (AdAccount, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts WHERE id = $1`, id)
	if err != nil {
		return AdAccount{}, err
	}
	a, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[AdAccount])
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("ad account", id)
	}
	return a, err
}

func (store) adAccountByExternal(ctx context.Context, tx pgx.Tx, external string) (AdAccount, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts WHERE external_id = $1`, external)
	if err != nil {
		return AdAccount{}, false, err
	}
	a, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[AdAccount])
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (store) insertAdAccount(ctx context.Context, tx pgx.Tx, a AdAccount) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.ad_accounts (id, tenant_id, external_id, name, provider, currency, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)`, a.ID, a.TenantID, a.ExternalID, a.Name, a.Provider, a.Currency, a.Status, a.CreatedAt)
	return err
}

func (store) updateAdAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, name, status string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END, status = $3, updated_at = $4 WHERE id = $1`,
		id, name, status, at)
	return err
}

// markSynced records a successful sync (and the account's billing currency).
func (store) markSynced(ctx context.Context, tx pgx.Tx, id uuid.UUID, through string, currency string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET last_synced_at = $2, synced_through = $3::date, last_error = NULL,
		  status = CASE WHEN status = 'paused' THEN status ELSE 'active' END,
		  currency = CASE WHEN $4 <> '' THEN $4 ELSE currency END, updated_at = $2 WHERE id = $1`, id, at, through, currency)
	return err
}

func (store) markSyncFailed(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET last_error = $2, status = CASE WHEN status = 'paused' THEN status ELSE 'error' END,
		  updated_at = $3 WHERE id = $1`, id, truncate(msg, 500), at)
	return err
}

func (store) insertSyncRun(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r syncRun) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.sync_runs (id, tenant_id, ad_account_id, trigger, from_date, to_date, status, rows,
		  spend_base_minor, error, started_at, finished_at)
		VALUES ($1,$2,$3,$4,$5::date,$6::date,$7,$8,$9,$10,$11,$12)`,
		ids.New(), tenantID, r.AdAccountID, r.Trigger, r.From, r.To, r.Status, r.Rows, r.SpendBaseMinor, nullable(r.Error),
		r.StartedAt, r.FinishedAt)
	return err
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// syncRun is one ads sync attempt.
type syncRun struct {
	AdAccountID    uuid.UUID `json:"ad_account_id"`
	Trigger        string    `json:"trigger"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	Status         string    `json:"status"`
	Rows           int       `json:"rows"`
	SpendBaseMinor int64     `json:"spend_base_minor"`
	Error          string    `json:"error,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
}

func (store) syncRuns(ctx context.Context, tx pgx.Tx, limit int) ([]syncRun, error) {
	rows, err := tx.Query(ctx, `SELECT ad_account_id, trigger, from_date::text, to_date::text, status, rows, spend_base_minor,
		  coalesce(error, ''), started_at, finished_at FROM pulse.sync_runs ORDER BY started_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []syncRun{}
	for rows.Next() {
		var r syncRun
		var acct *uuid.UUID
		if err := rows.Scan(&acct, &r.Trigger, &r.From, &r.To, &r.Status, &r.Rows, &r.SpendBaseMinor, &r.Error, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		if acct != nil {
			r.AdAccountID = *acct
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) upsertCampaign(ctx context.Context, tx pgx.Tx, tenantID, accountID uuid.UUID, ext, name, status, objective string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.campaigns (id, tenant_id, ad_account_id, external_id, name, status, objective, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET ad_account_id = EXCLUDED.ad_account_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.campaigns.name END,
		  status = EXCLUDED.status,
		  objective = CASE WHEN EXCLUDED.objective <> '' THEN EXCLUDED.objective ELSE pulse.campaigns.objective END,
		  updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, accountID, ext, name, status, objective, at).Scan(&id)
	return id, err
}

func (store) upsertAdset(ctx context.Context, tx pgx.Tx, tenantID, campaignID uuid.UUID, ext, name string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.adsets (id, tenant_id, campaign_id, external_id, name, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET campaign_id = EXCLUDED.campaign_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.adsets.name END, updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, campaignID, ext, name, at).Scan(&id)
	return id, err
}

func (store) upsertAd(ctx context.Context, tx pgx.Tx, tenantID, campaignID uuid.UUID, adsetID *uuid.UUID, ext, name, postID string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.ads (id, tenant_id, campaign_id, adset_id, external_id, name, post_id, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET campaign_id = EXCLUDED.campaign_id, adset_id = EXCLUDED.adset_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.ads.name END,
		  post_id = CASE WHEN EXCLUDED.post_id <> '' THEN EXCLUDED.post_id ELSE pulse.ads.post_id END,
		  updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, campaignID, adsetID, ext, name, postID, at).Scan(&id)
	return id, err
}

type spendRow struct {
	AccountID, CampaignID, AdID   uuid.UUID
	Date                          string
	SpendMinor, SpendBaseMinor    int64
	Currency                      string
	Impressions, Clicks, Messages int64
	SyncedAt                      time.Time
}

func (store) upsertSpend(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r spendRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.ad_spend_daily (id, tenant_id, ad_account_id, campaign_id, ad_id, date, spend_minor, currency,
		  spend_base_minor, impressions, clicks, messages, synced_at)
		VALUES ($1,$2,$3,$4,$5,$6::date,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (tenant_id, ad_id, date) DO UPDATE SET ad_account_id = EXCLUDED.ad_account_id, campaign_id = EXCLUDED.campaign_id,
		  spend_minor = EXCLUDED.spend_minor, currency = EXCLUDED.currency, spend_base_minor = EXCLUDED.spend_base_minor,
		  impressions = EXCLUDED.impressions, clicks = EXCLUDED.clicks, messages = EXCLUDED.messages, synced_at = EXCLUDED.synced_at`,
		ids.New(), tenantID, r.AccountID, r.CampaignID, r.AdID, r.Date, r.SpendMinor, r.Currency, r.SpendBaseMinor,
		r.Impressions, r.Clicks, r.Messages, r.SyncedAt)
	return err
}

// deleteStaleSpend drops rows of an account inside [from, to] that this run did not refresh (keep lists the
// refreshed ad ids and dates pairwise): Meta restated them away (or the ad was deleted), and keeping them would
// double count. Key based, so it does not depend on the clock moving between two syncs.
func (store) deleteStaleSpend(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, from, to string, keepAds []uuid.UUID, keepDates []string) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM pulse.ad_spend_daily d WHERE d.ad_account_id = $1 AND d.date BETWEEN $2::date AND $3::date
		AND NOT EXISTS (SELECT 1 FROM unnest($4::uuid[], $5::text[]) AS k(ad_id, dt) WHERE k.ad_id = d.ad_id AND k.dt = d.date::text)`,
		accountID, from, to, keepAds, keepDates)
	return tag.RowsAffected(), err
}

// spendGroups lists the (campaign, day) pairs with attributed orders inside [from, to] (to re-allocate after a sync).
func (store) attributedGroups(ctx context.Context, tx pgx.Tx, from, to string) ([]groupKey, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT campaign_id, order_on::text FROM pulse.attributions
		WHERE campaign_id IS NOT NULL AND order_on BETWEEN $1::date AND $2::date ORDER BY order_on, campaign_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []groupKey
	for rows.Next() {
		var g groupKey
		if err := rows.Scan(&g.CampaignID, &g.Day); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// groupKey identifies one ad-cost allocation group.
type groupKey struct {
	CampaignID uuid.UUID
	Day        string
}

// --- KPIs ---------------------------------------------------------------------------------------

// kpiRow mirrors pulse.daily_kpis.
type kpiRow struct {
	ID              uuid.UUID `db:"id" json:"-"`
	TenantID        uuid.UUID `db:"tenant_id" json:"-"`
	Date            time.Time `db:"date" json:"-"`
	Currency        string    `db:"currency" json:"currency"`
	Carts           int       `db:"carts" json:"carts"`
	Orders          int       `db:"orders" json:"orders"`
	Delivered       int       `db:"delivered" json:"delivered"`
	Refused         int       `db:"refused" json:"refused"`
	Cancelled       int       `db:"cancelled" json:"cancelled"`
	GMVMinor        int64     `db:"gmv_minor" json:"gmv_minor"`
	NetRevenueMinor int64     `db:"net_revenue_minor" json:"net_revenue_minor"`
	COGSMinor       int64     `db:"cogs_minor" json:"cogs_minor"`
	AdSpendMinor    int64     `db:"ad_spend_minor" json:"ad_spend_minor"`
	ShippingMinor   int64     `db:"shipping_minor" json:"shipping_minor"`
	RTOCostMinor    int64     `db:"rto_cost_minor" json:"rto_cost_minor"`
	FeesMinor       int64     `db:"fees_minor" json:"fees_minor"`
	PackagingMinor  int64     `db:"packaging_minor" json:"packaging_minor"`
	NetProfitMinor  int64     `db:"net_profit_minor" json:"net_profit_minor"`
	Conversations   int       `db:"conversations" json:"conversations"`
	ConversionBP    int       `db:"conversion_bp" json:"conversion_bp"`
	ComputedAt      time.Time `db:"computed_at" json:"-"`
}

// sameFigures reports whether two KPI rows carry the same numbers (computed_at and ids ignored).
func (k kpiRow) sameFigures(o kpiRow) bool {
	a, b := k, o
	a.ID, b.ID, a.ComputedAt, b.ComputedAt, a.TenantID, b.TenantID = uuid.Nil, uuid.Nil, time.Time{}, time.Time{}, uuid.Nil, uuid.Nil
	a.Date, b.Date = time.Time{}, time.Time{}
	return a == b
}

func (store) kpi(ctx context.Context, tx pgx.Tx, day string) (kpiRow, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.daily_kpis WHERE date = $1::date`, day)
	if err != nil {
		return kpiRow{}, false, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[kpiRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// computeKPI aggregates one Dhaka day from the order economics, carts, conversations and ad spend.
// Revenue, cost of goods and COD fees land on the day the parcel was delivered, courier fees and packaging
// on the day it was dispatched, return fees on the day it came back, gateway fees on the day the order was
// placed, ad spend on the day Meta billed it: the net realised profit of the day.
func (store) computeKPI(ctx context.Context, tx pgx.Tx, day, currency string) (kpiRow, error) {
	k := kpiRow{Currency: currency}
	err := tx.QueryRow(ctx, `SELECT
		  count(*) FILTER (WHERE placed_on = $1::date),
		  count(*) FILTER (WHERE delivered_on = $1::date),
		  count(*) FILTER (WHERE failed_on = $1::date),
		  count(*) FILTER (WHERE cancelled_on = $1::date),
		  coalesce(sum(total_minor) FILTER (WHERE placed_on = $1::date), 0),
		  coalesce(sum(revenue_ex_vat_minor) FILTER (WHERE delivered_on = $1::date), 0),
		  coalesce(sum(cogs_minor) FILTER (WHERE delivered_on = $1::date), 0),
		  coalesce(sum(forward_shipping_minor) FILTER (WHERE dispatched_on = $1::date), 0),
		  coalesce(sum(return_shipping_minor) FILTER (WHERE failed_on = $1::date), 0),
		  coalesce(sum(cod_fee_minor) FILTER (WHERE delivered_on = $1::date), 0)
		    + coalesce(sum(gateway_fee_minor) FILTER (WHERE placed_on = $1::date), 0),
		  coalesce(sum(packaging_minor) FILTER (WHERE dispatched_on = $1::date), 0)
		FROM pulse.order_economics
		WHERE placed_on = $1::date OR delivered_on = $1::date OR failed_on = $1::date OR cancelled_on = $1::date OR dispatched_on = $1::date`,
		day).Scan(&k.Orders, &k.Delivered, &k.Refused, &k.Cancelled, &k.GMVMinor, &k.NetRevenueMinor, &k.COGSMinor,
		&k.ShippingMinor, &k.RTOCostMinor, &k.FeesMinor, &k.PackagingMinor)
	if err != nil {
		return k, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pulse.carts WHERE issued_on = $1::date`, day).Scan(&k.Carts); err != nil {
		return k, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pulse.conversations WHERE started_on = $1::date`, day).Scan(&k.Conversations); err != nil {
		return k, err
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(spend_base_minor), 0) FROM pulse.ad_spend_daily WHERE date = $1::date`, day).Scan(&k.AdSpendMinor); err != nil {
		return k, err
	}
	k.NetProfitMinor = k.NetRevenueMinor - k.COGSMinor - k.AdSpendMinor - k.ShippingMinor - k.RTOCostMinor - k.FeesMinor - k.PackagingMinor
	k.ConversionBP = int(min(BP(int64(k.Orders), int64(k.Conversations)), 10000))
	return k, nil
}

func (store) saveKPI(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, day string, k kpiRow, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.daily_kpis (id, tenant_id, date, currency, carts, orders, delivered, refused, cancelled,
		  gmv_minor, net_revenue_minor, cogs_minor, ad_spend_minor, shipping_minor, rto_cost_minor, fees_minor, packaging_minor,
		  net_profit_minor, conversations, conversion_bp, computed_at)
		VALUES ($1,$2,$3::date,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
		ON CONFLICT (tenant_id, date) DO UPDATE SET currency = EXCLUDED.currency, carts = EXCLUDED.carts, orders = EXCLUDED.orders,
		  delivered = EXCLUDED.delivered, refused = EXCLUDED.refused, cancelled = EXCLUDED.cancelled, gmv_minor = EXCLUDED.gmv_minor,
		  net_revenue_minor = EXCLUDED.net_revenue_minor, cogs_minor = EXCLUDED.cogs_minor, ad_spend_minor = EXCLUDED.ad_spend_minor,
		  shipping_minor = EXCLUDED.shipping_minor, rto_cost_minor = EXCLUDED.rto_cost_minor, fees_minor = EXCLUDED.fees_minor,
		  packaging_minor = EXCLUDED.packaging_minor, net_profit_minor = EXCLUDED.net_profit_minor,
		  conversations = EXCLUDED.conversations, conversion_bp = EXCLUDED.conversion_bp, computed_at = EXCLUDED.computed_at`,
		ids.New(), tenantID, day, k.Currency, k.Carts, k.Orders, k.Delivered, k.Refused, k.Cancelled, k.GMVMinor, k.NetRevenueMinor,
		k.COGSMinor, k.AdSpendMinor, k.ShippingMinor, k.RTOCostMinor, k.FeesMinor, k.PackagingMinor, k.NetProfitMinor,
		k.Conversations, k.ConversionBP, at)
	return err
}

// markDirty queues KPI days. Days are inserted once each in ascending order: a concurrent insert of the same new
// kpi_dirty row waits for the first transaction, so two transactions inserting [D1, D2] and [D2, D1] deadlocked.
func (store) markDirty(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, days []string, at time.Time) error {
	days = append([]string(nil), days...)
	sortStrings(days)
	for i, d := range days {
		if d == "" || (i > 0 && d == days[i-1]) {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pulse.kpi_dirty (tenant_id, date, marked_at) VALUES ($1, $2::date, $3)
			ON CONFLICT (tenant_id, date) DO NOTHING`, tenantID, d, at); err != nil {
			return err
		}
	}
	return nil
}

// claimDirty removes and returns the dirty days (a concurrent flush waits on the delete and finds none).
func (store) claimDirty(ctx context.Context, tx pgx.Tx, limit int) ([]string, error) {
	rows, err := tx.Query(ctx, `DELETE FROM pulse.kpi_dirty WHERE date IN (SELECT date FROM pulse.kpi_dirty ORDER BY date LIMIT $1)
		RETURNING date::text`, limit)
	if err != nil {
		return nil, err
	}
	days, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	sortStrings(days)
	return days, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// --- alerts -------------------------------------------------------------------------------------

// insertAlert records an alert once per (kind, campaign, day); false when it already existed.
func (store) insertAlert(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, kind string, campaignID *uuid.UUID, day string, detail map[string]any, at time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO pulse.alerts (id, tenant_id, kind, campaign_id, date, detail, raised_at)
		VALUES ($1,$2,$3,$4,$5::date,$6,$7) ON CONFLICT DO NOTHING`, ids.New(), tenantID, kind, campaignID, day, detail, at)
	return tag.RowsAffected() > 0, err
}

// Alert is a raised threshold alert.
type Alert struct {
	ID         uuid.UUID      `json:"id"`
	Kind       string         `json:"kind"`
	CampaignID *uuid.UUID     `json:"campaign_id"`
	Campaign   string         `json:"campaign_name,omitempty"`
	Date       string         `json:"date"`
	Detail     map[string]any `json:"detail"`
	RaisedAt   time.Time      `json:"raised_at"`
}

func (store) alerts(ctx context.Context, tx pgx.Tx, limit int) ([]Alert, error) {
	rows, err := tx.Query(ctx, `SELECT a.id, a.kind, a.campaign_id, coalesce(c.name, ''), a.date::text, a.detail, a.raised_at
		FROM pulse.alerts a LEFT JOIN pulse.campaigns c ON c.id = a.campaign_id
		ORDER BY a.raised_at DESC, a.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.Kind, &a.CampaignID, &a.Campaign, &a.Date, &a.Detail, &a.RaisedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
