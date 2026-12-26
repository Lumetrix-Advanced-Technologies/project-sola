package pulse

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Report conventions
//
//   - Money is minor units of the reporting currency (BDT); every response carries `currency`.
//   - Overview / KPI series are by event day: revenue on the day a parcel was delivered, shipping on the day it
//     was dispatched, ad spend on the day Meta billed it (the net realised profit of that day).
//   - Campaign, channel and funnel reports are by cohort: orders belong to the day they were placed (funnel: created),
//     so spend, orders and the eventual outcome of those orders line up; delivered / refused figures mature as
//     parcels arrive. `in_flight` tells how many orders have no outcome yet.

// RangeView is the echo of the requested range. Timezone is the IANA zone its days are counted in: the workspace's
// own (BUG-1043; Asia/Dhaka for a Bangladeshi workspace).
type RangeView struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Days     int    `json:"days"`
	Timezone string `json:"timezone" ts:"?"`
}

func rangeView(r DateRange) RangeView {
	return RangeView{From: r.FromDate(), To: r.ToDate(), Days: r.Days(), Timezone: clock.ZoneName(r.From.Location())}
}

// ProfitTiles are the profit figures of a period (hidden when the pulse.profit_dashboard flag is off).
type ProfitTiles struct {
	NetRevenueMinor int64   `json:"net_revenue_minor"`
	COGSMinor       int64   `json:"cogs_minor"`
	ShippingMinor   int64   `json:"shipping_minor"`
	RTOCostMinor    int64   `json:"rto_cost_minor"`
	FeesMinor       int64   `json:"fees_minor"`
	PackagingMinor  int64   `json:"packaging_minor"`
	NetProfitMinor  int64   `json:"net_profit_minor"`
	MarginBP        int64   `json:"margin_bp"` // net profit / net revenue
	ROAS            float64 `json:"roas"`      // net revenue ex VAT / ad spend (0 when nothing was spent)
}

// Tiles are the KPI tiles of a period.
type Tiles struct {
	Carts          int          `json:"carts"`
	Orders         int          `json:"orders"`
	Delivered      int          `json:"delivered"`
	Refused        int          `json:"refused"`
	Cancelled      int          `json:"cancelled"`
	GMVMinor       int64        `json:"gmv_minor"`
	AdSpendMinor   int64        `json:"ad_spend_minor"`
	Conversations  int          `json:"conversations"`
	ConversionBP   int64        `json:"conversion_bp"`    // orders / conversations
	DeliveryRateBP int64        `json:"delivery_rate_bp"` // delivered / (delivered + refused)
	RTORateBP      int64        `json:"rto_rate_bp"`      // refused / (delivered + refused)
	AOVMinor       int64        `json:"aov_minor"`        // gmv / orders
	CPAMinor       int64        `json:"cpa_minor"`        // ad spend / orders
	Profit         *ProfitTiles `json:"profit,omitempty"`
}

// DayPoint is one day of the series.
type DayPoint struct {
	Date          string     `json:"date"`
	Carts         int        `json:"carts"`
	Orders        int        `json:"orders"`
	Delivered     int        `json:"delivered"`
	Refused       int        `json:"refused"`
	Cancelled     int        `json:"cancelled"`
	GMVMinor      int64      `json:"gmv_minor"`
	AdSpendMinor  int64      `json:"ad_spend_minor"`
	Conversations int        `json:"conversations"`
	ConversionBP  int        `json:"conversion_bp"`
	Profit        *DayProfit `json:"profit,omitempty"`
}

// DayProfit are the profit columns of a day.
type DayProfit struct {
	NetRevenueMinor int64 `json:"net_revenue_minor"`
	COGSMinor       int64 `json:"cogs_minor"`
	ShippingMinor   int64 `json:"shipping_minor"`
	RTOCostMinor    int64 `json:"rto_cost_minor"`
	FeesMinor       int64 `json:"fees_minor"`
	PackagingMinor  int64 `json:"packaging_minor"`
	NetProfitMinor  int64 `json:"net_profit_minor"`
}

// Freshness tells how current the figures are.
type Freshness struct {
	KPIsComputedAt   *time.Time `json:"kpis_computed_at"`
	AdsSyncedAt      *time.Time `json:"ads_synced_at"`
	AdsSyncedThrough *string    `json:"ads_synced_through"`
	AdAccounts       int        `json:"ad_accounts"`
	AdAccountErrors  int        `json:"ad_account_errors"`
}

// OverviewView is GET /v1/pulse/overview. BranchID is set when the figures are one branch's (beta B1): they are then
// aggregated from order_economics on read (the daily KPI cache has no branch dimension), carts and conversations are
// not counted (a chat is not an outlet's) and ad spend is the ad cost allocated to the branch's orders, on the day
// they were placed, instead of the day Meta billed the account.
type OverviewView struct {
	Range         RangeView  `json:"range"`
	Previous      RangeView  `json:"previous_range"`
	Currency      string     `json:"currency"`
	BranchID      *uuid.UUID `json:"branch_id,omitempty"`
	ProfitEnabled bool       `json:"profit_enabled"`
	Totals        Tiles      `json:"totals"`
	PreviousTotal Tiles      `json:"previous_totals"`
	Series        []DayPoint `json:"series"`
	Freshness     Freshness  `json:"freshness"`
}

func tilesOf(k kpiRow, profit bool) Tiles {
	t := Tiles{Carts: k.Carts, Orders: k.Orders, Delivered: k.Delivered, Refused: k.Refused, Cancelled: k.Cancelled, GMVMinor: k.GMVMinor,
		AdSpendMinor: k.AdSpendMinor, Conversations: k.Conversations}
	t.ConversionBP = min(BP(int64(k.Orders), int64(k.Conversations)), 10000)
	out := int64(k.Delivered + k.Refused)
	t.DeliveryRateBP, t.RTORateBP = BP(int64(k.Delivered), out), BP(int64(k.Refused), out)
	if k.Orders > 0 {
		t.AOVMinor, t.CPAMinor = k.GMVMinor/int64(k.Orders), k.AdSpendMinor/int64(k.Orders)
	}
	if profit {
		t.Profit = &ProfitTiles{NetRevenueMinor: k.NetRevenueMinor, COGSMinor: k.COGSMinor, ShippingMinor: k.ShippingMinor, RTOCostMinor: k.RTOCostMinor,
			FeesMinor: k.FeesMinor, PackagingMinor: k.PackagingMinor, NetProfitMinor: k.NetProfitMinor,
			MarginBP: BP(k.NetProfitMinor, k.NetRevenueMinor), ROAS: Ratio(k.NetRevenueMinor, k.AdSpendMinor)}
	}
	return t
}

func dayPointOf(date string, k kpiRow, profit bool) DayPoint {
	p := DayPoint{Date: date, Carts: k.Carts, Orders: k.Orders, Delivered: k.Delivered, Refused: k.Refused, Cancelled: k.Cancelled,
		GMVMinor: k.GMVMinor, AdSpendMinor: k.AdSpendMinor, Conversations: k.Conversations, ConversionBP: k.ConversionBP}
	if profit {
		p.Profit = &DayProfit{NetRevenueMinor: k.NetRevenueMinor, COGSMinor: k.COGSMinor, ShippingMinor: k.ShippingMinor, RTOCostMinor: k.RTOCostMinor,
			FeesMinor: k.FeesMinor, PackagingMinor: k.PackagingMinor, NetProfitMinor: k.NetProfitMinor}
	}
	return p
}

// sumKPIs adds daily rows (conversion is recomputed by tilesOf).
func sumKPIs(rows []kpiRow) kpiRow {
	var t kpiRow
	for _, k := range rows {
		t.Carts += k.Carts
		t.Orders += k.Orders
		t.Delivered += k.Delivered
		t.Refused += k.Refused
		t.Cancelled += k.Cancelled
		t.GMVMinor += k.GMVMinor
		t.NetRevenueMinor += k.NetRevenueMinor
		t.COGSMinor += k.COGSMinor
		t.AdSpendMinor += k.AdSpendMinor
		t.ShippingMinor += k.ShippingMinor
		t.RTOCostMinor += k.RTOCostMinor
		t.FeesMinor += k.FeesMinor
		t.PackagingMinor += k.PackagingMinor
		t.NetProfitMinor += k.NetProfitMinor
		t.Conversations += k.Conversations
	}
	return t
}

func (store) kpiRange(ctx context.Context, tx pgx.Tx, r DateRange) (map[string]kpiRow, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.daily_kpis WHERE date BETWEEN $1::date AND $2::date`, r.FromDate(), r.ToDate())
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByName[kpiRow])
	if err != nil {
		return nil, err
	}
	out := make(map[string]kpiRow, len(all))
	for _, k := range all {
		out[k.Date.Format("2006-01-02")] = k
	}
	return out, nil
}

// branchKPIRange is kpiRange for one branch (beta B1), aggregated from order_economics like computeKPI does for a day:
// orders and GMV on the placed day, revenue, cost of goods and COD fees on the delivery day, courier fees and
// packaging on the dispatch day, return fees on the failed day, gateway fees on the placed day. Ad spend is the ad
// cost allocated to the branch's orders (on their placed day): Meta bills the account, not an outlet. Carts and
// conversations are not an outlet's either and stay 0, so the conversion rate is 0.
func (store) branchKPIRange(ctx context.Context, tx pgx.Tx, r DateRange, branchID uuid.UUID, currency string) (map[string]kpiRow, error) {
	rows, err := tx.Query(ctx, `WITH d AS (SELECT generate_series($1::date, $2::date, '1 day')::date AS day),
		  o AS (SELECT * FROM pulse.order_economics WHERE branch_id = $3
		          AND (placed_on BETWEEN $1::date AND $2::date OR delivered_on BETWEEN $1::date AND $2::date
		            OR failed_on BETWEEN $1::date AND $2::date OR cancelled_on BETWEEN $1::date AND $2::date
		            OR dispatched_on BETWEEN $1::date AND $2::date))
		SELECT d.day,
		  count(o.order_id) FILTER (WHERE o.placed_on = d.day),
		  count(o.order_id) FILTER (WHERE o.delivered_on = d.day),
		  count(o.order_id) FILTER (WHERE o.failed_on = d.day),
		  count(o.order_id) FILTER (WHERE o.cancelled_on = d.day),
		  coalesce(sum(o.total_minor) FILTER (WHERE o.placed_on = d.day), 0),
		  coalesce(sum(o.revenue_ex_vat_minor) FILTER (WHERE o.delivered_on = d.day), 0),
		  coalesce(sum(o.cogs_minor) FILTER (WHERE o.delivered_on = d.day), 0),
		  coalesce(sum(o.ad_cost_allocated_minor) FILTER (WHERE o.placed_on = d.day), 0),
		  coalesce(sum(o.forward_shipping_minor) FILTER (WHERE o.dispatched_on = d.day), 0),
		  coalesce(sum(o.return_shipping_minor) FILTER (WHERE o.failed_on = d.day), 0),
		  coalesce(sum(o.cod_fee_minor) FILTER (WHERE o.delivered_on = d.day), 0)
		    + coalesce(sum(o.gateway_fee_minor) FILTER (WHERE o.placed_on = d.day), 0),
		  coalesce(sum(o.packaging_minor) FILTER (WHERE o.dispatched_on = d.day), 0)
		FROM d LEFT JOIN o ON d.day IN (o.placed_on, o.delivered_on, o.failed_on, o.cancelled_on, o.dispatched_on)
		GROUP BY d.day ORDER BY d.day`, r.FromDate(), r.ToDate(), branchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]kpiRow{}
	for rows.Next() {
		k := kpiRow{Currency: currency}
		if err := rows.Scan(&k.Date, &k.Orders, &k.Delivered, &k.Refused, &k.Cancelled, &k.GMVMinor, &k.NetRevenueMinor, &k.COGSMinor,
			&k.AdSpendMinor, &k.ShippingMinor, &k.RTOCostMinor, &k.FeesMinor, &k.PackagingMinor); err != nil {
			return nil, err
		}
		k.NetProfitMinor = k.NetRevenueMinor - k.COGSMinor - k.AdSpendMinor - k.ShippingMinor - k.RTOCostMinor - k.FeesMinor - k.PackagingMinor
		out[k.Date.Format("2006-01-02")] = k
	}
	return out, rows.Err()
}

// profitEnabled reports the pulse.profit_dashboard flag.
func (s *service) profitEnabled(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags.Enabled(ctx, tenantID, FlagProfitDashboard)
}

// Overview serves the KPI tiles (with the previous equally long period) and the zero-filled daily series; branchID
// narrows them to one branch's orders (nil = the workspace; see OverviewView).
func (s *service) Overview(ctx context.Context, tenantID uuid.UUID, r DateRange, branchID *uuid.UUID) (OverviewView, error) {
	// B2: a branch-scoped caller sees their branch's figures (the lone one unasked), never the workspace's
	branchID, err := httpx.BranchScopeFrom(ctx).One(branchID)
	if err != nil {
		return OverviewView{}, err
	}
	if _, err := s.flushKPIs(ctx, tenantID); err != nil { // a read always sees every event delivered so far
		return OverviewView{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return OverviewView{}, err
	}
	profit := s.profitEnabled(ctx, tenantID)
	prev := r.Previous()
	v := OverviewView{Range: rangeView(r), Previous: rangeView(prev), Currency: cfg.ReportingCurrency, BranchID: branchID, ProfitEnabled: profit,
		Series: []DayPoint{}}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		kpis := s.st.kpiRange
		if branchID != nil {
			kpis = func(ctx context.Context, tx pgx.Tx, r DateRange) (map[string]kpiRow, error) {
				return s.st.branchKPIRange(ctx, tx, r, *branchID, cfg.ReportingCurrency)
			}
		}
		cur, err := kpis(ctx, tx, r)
		if err != nil {
			return err
		}
		old, err := kpis(ctx, tx, prev)
		if err != nil {
			return err
		}
		var curRows, oldRows []kpiRow
		for _, d := range r.Dates() {
			k := cur[d]
			curRows = append(curRows, k)
			v.Series = append(v.Series, dayPointOf(d, k, profit))
			if !k.ComputedAt.IsZero() && (v.Freshness.KPIsComputedAt == nil || k.ComputedAt.After(*v.Freshness.KPIsComputedAt)) {
				at := k.ComputedAt
				v.Freshness.KPIsComputedAt = &at
			}
		}
		for _, k := range old {
			oldRows = append(oldRows, k)
		}
		v.Totals, v.PreviousTotal = tilesOf(sumKPIs(curRows), profit), tilesOf(sumKPIs(oldRows), profit)
		accts, err := s.st.adAccounts(ctx, tx)
		if err != nil {
			return err
		}
		for _, a := range accts {
			if a.Status == "paused" {
				continue
			}
			v.Freshness.AdAccounts++
			if a.Status == "error" {
				v.Freshness.AdAccountErrors++
			}
			if a.LastSyncedAt != nil && (v.Freshness.AdsSyncedAt == nil || a.LastSyncedAt.After(*v.Freshness.AdsSyncedAt)) {
				at := *a.LastSyncedAt
				v.Freshness.AdsSyncedAt = &at
			}
			if a.SyncedThrough != nil {
				d := a.SyncedThrough.Format("2006-01-02")
				if v.Freshness.AdsSyncedThrough == nil || d > *v.Freshness.AdsSyncedThrough {
					v.Freshness.AdsSyncedThrough = &d
				}
			}
		}
		return nil
	})
	return v, err
}

// --- campaigns ----------------------------------------------------------------------------------

// CampaignRow is one campaign of GET /v1/pulse/campaigns.
type CampaignRow struct {
	ID                    uuid.UUID  `json:"id"`
	ExternalID            string     `json:"external_id"`
	Name                  string     `json:"name"`
	Status                string     `json:"status" ts:"'active' | 'paused' | 'archived' | (string & {})"`
	Objective             string     `json:"objective"`
	AdAccountID           *uuid.UUID `json:"ad_account_id"`
	SpendMinor            int64      `json:"spend_minor"`
	Impressions           int64      `json:"impressions"`
	Clicks                int64      `json:"clicks"`
	Messages              int64      `json:"messages"` // conversations Meta says the ads started
	Conversations         int        `json:"conversations"`
	Orders                int        `json:"orders"` // live (placed, not cancelled) attributed orders
	Delivered             int        `json:"delivered"`
	Refused               int        `json:"refused"` // refused + returned
	Cancelled             int        `json:"cancelled"`
	InFlight              int        `json:"in_flight"`
	RevenueBookedMinor    int64      `json:"revenue_booked_minor"`    // ex VAT of every live order
	RevenueDeliveredMinor int64      `json:"revenue_delivered_minor"` // ex VAT of delivered orders
	ROAS                  float64    `json:"roas"`                    // booked revenue / spend: what the ad claims
	TrueROAS              float64    `json:"true_roas"`               // delivered revenue / spend: after refusals and returns
	CPAMinor              int64      `json:"cpa_minor"`               // spend / orders
	TrueCPAMinor          int64      `json:"true_cpa_minor"`          // spend / delivered orders
	DeliveryRateBP        int64      `json:"delivery_rate_bp"`
	UnallocatedSpendMinor int64      `json:"unallocated_spend_minor"` // spend of days without live orders
	NetProfitMinor        *int64     `json:"net_profit_minor,omitempty"`
	MarginBP              *int64     `json:"margin_bp,omitempty"`
}

// OrganicRow summarises orders no ad claimed.
type OrganicRow struct {
	Orders                int    `json:"orders"`
	Delivered             int    `json:"delivered"`
	Refused               int    `json:"refused"`
	Cancelled             int    `json:"cancelled"`
	InFlight              int    `json:"in_flight"`
	RevenueBookedMinor    int64  `json:"revenue_booked_minor"`
	RevenueDeliveredMinor int64  `json:"revenue_delivered_minor"`
	DeliveryRateBP        int64  `json:"delivery_rate_bp"`
	NetProfitMinor        *int64 `json:"net_profit_minor,omitempty"`
}

// CampaignsView is GET /v1/pulse/campaigns.
type CampaignsView struct {
	Range         RangeView     `json:"range"`
	Currency      string        `json:"currency"`
	ProfitEnabled bool          `json:"profit_enabled"`
	Data          []CampaignRow `json:"data"`
	Totals        CampaignRow   `json:"totals"`
	Organic       OrganicRow    `json:"organic"`
	Unmatched     int           `json:"unmatched_orders"` // attributed to an ad pulse has not synced yet
}

// touchDay is a touch's day in the workspace's zone ($3, BUG-1043).
const touchDay = `(t.touched_at AT TIME ZONE $3::text)::date`

const campaignsSQL = `
WITH sp AS (
  SELECT campaign_id, sum(spend_base_minor) AS spend, sum(impressions) AS imp, sum(clicks) AS clk, sum(messages) AS msg
  FROM pulse.ad_spend_daily WHERE date BETWEEN $1::date AND $2::date GROUP BY campaign_id),
od AS (
  SELECT a.campaign_id,
    count(*) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled') AS orders,
    count(*) FILTER (WHERE o.status = 'delivered') AS delivered,
    count(*) FILTER (WHERE o.status IN ('refused', 'returned')) AS refused,
    count(*) FILTER (WHERE o.stage >= 1 AND o.status = 'cancelled') AS cancelled,
    coalesce(sum(o.total_minor - o.tax_minor) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'), 0) AS booked,
    coalesce(sum(o.revenue_ex_vat_minor) FILTER (WHERE o.status = 'delivered'), 0) AS delivered_rev,
    coalesce(sum(o.net_profit_minor) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'), 0) AS np,
    coalesce(sum(o.ad_cost_allocated_minor) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'), 0) AS alloc
  FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
  WHERE a.campaign_id IS NOT NULL AND a.order_on BETWEEN $1::date AND $2::date GROUP BY a.campaign_id),
cv AS (
  SELECT campaign_id, count(DISTINCT conversation_id) AS convs FROM (
    SELECT c.id AS campaign_id, t.conversation_id FROM pulse.touches t JOIN pulse.campaigns c ON c.external_id = t.campaign_ref
      WHERE t.campaign_ref <> '' AND ` + touchDay + ` BETWEEN $1::date AND $2::date
    UNION
    SELECT ad.campaign_id, t.conversation_id FROM pulse.touches t JOIN pulse.ads ad ON ad.external_id = t.ad_ref
      WHERE t.ad_ref <> '' AND ` + touchDay + ` BETWEEN $1::date AND $2::date) x GROUP BY campaign_id)
SELECT c.id, c.external_id, c.name, c.status, c.objective, c.ad_account_id,
  coalesce(sp.spend, 0), coalesce(sp.imp, 0), coalesce(sp.clk, 0), coalesce(sp.msg, 0), coalesce(cv.convs, 0),
  coalesce(od.orders, 0), coalesce(od.delivered, 0), coalesce(od.refused, 0), coalesce(od.cancelled, 0),
  coalesce(od.booked, 0), coalesce(od.delivered_rev, 0), coalesce(od.np, 0), coalesce(od.alloc, 0)
FROM pulse.campaigns c
LEFT JOIN sp ON sp.campaign_id = c.id LEFT JOIN od ON od.campaign_id = c.id LEFT JOIN cv ON cv.campaign_id = c.id
WHERE sp.campaign_id IS NOT NULL OR od.campaign_id IS NOT NULL OR cv.campaign_id IS NOT NULL
ORDER BY coalesce(sp.spend, 0) DESC, c.name, c.id`

// finishCampaign derives the ratios of a campaign row from its sums.
func finishCampaign(c *CampaignRow, np, alloc int64, profit bool) {
	c.InFlight = max(c.Orders-c.Delivered-c.Refused, 0)
	c.ROAS, c.TrueROAS = Ratio(c.RevenueBookedMinor, c.SpendMinor), Ratio(c.RevenueDeliveredMinor, c.SpendMinor)
	if c.Orders > 0 {
		c.CPAMinor = c.SpendMinor / int64(c.Orders)
	}
	if c.Delivered > 0 {
		c.TrueCPAMinor = c.SpendMinor / int64(c.Delivered)
	}
	c.DeliveryRateBP = BP(int64(c.Delivered), int64(c.Delivered+c.Refused))
	c.UnallocatedSpendMinor = max(c.SpendMinor-alloc, 0)
	if profit {
		// order net profit already carries its allocated ad cost; spend nobody could be charged with is lost too
		n := np - (c.SpendMinor - alloc)
		c.NetProfitMinor = &n
		m := BP(n, c.RevenueDeliveredMinor)
		c.MarginBP = &m
	}
}

// Campaigns reports spend, funnel and profit per campaign for the orders placed in the range.
func (s *service) Campaigns(ctx context.Context, tenantID uuid.UUID, r DateRange) (CampaignsView, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return CampaignsView{}, err
	}
	profit := s.profitEnabled(ctx, tenantID)
	v := CampaignsView{Range: rangeView(r), Currency: cfg.ReportingCurrency, ProfitEnabled: profit, Data: []CampaignRow{}}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, campaignsSQL, r.FromDate(), r.ToDate(), clock.ZoneName(r.From.Location()))
		if err != nil {
			return err
		}
		defer rows.Close()
		var tNP, tAlloc int64
		for rows.Next() {
			var c CampaignRow
			var np, alloc int64
			if err := rows.Scan(&c.ID, &c.ExternalID, &c.Name, &c.Status, &c.Objective, &c.AdAccountID, &c.SpendMinor, &c.Impressions, &c.Clicks,
				&c.Messages, &c.Conversations, &c.Orders, &c.Delivered, &c.Refused, &c.Cancelled, &c.RevenueBookedMinor, &c.RevenueDeliveredMinor,
				&np, &alloc); err != nil {
				return err
			}
			finishCampaign(&c, np, alloc, profit)
			v.Data = append(v.Data, c)
			t := &v.Totals
			t.SpendMinor += c.SpendMinor
			t.Impressions += c.Impressions
			t.Clicks += c.Clicks
			t.Messages += c.Messages
			t.Conversations += c.Conversations
			t.Orders += c.Orders
			t.Delivered += c.Delivered
			t.Refused += c.Refused
			t.Cancelled += c.Cancelled
			t.RevenueBookedMinor += c.RevenueBookedMinor
			t.RevenueDeliveredMinor += c.RevenueDeliveredMinor
			tNP += np
			tAlloc += alloc
		}
		if err := rows.Err(); err != nil {
			return err
		}
		v.Totals.Name = "All campaigns"
		finishCampaign(&v.Totals, tNP, tAlloc, profit)
		var og OrganicRow
		var np int64
		if err := tx.QueryRow(ctx, `SELECT
			  count(*) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'),
			  count(*) FILTER (WHERE o.status = 'delivered'),
			  count(*) FILTER (WHERE o.status IN ('refused', 'returned')),
			  count(*) FILTER (WHERE o.stage >= 1 AND o.status = 'cancelled'),
			  coalesce(sum(o.total_minor - o.tax_minor) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'), 0),
			  coalesce(sum(o.revenue_ex_vat_minor) FILTER (WHERE o.status = 'delivered'), 0),
			  coalesce(sum(o.net_profit_minor) FILTER (WHERE o.stage >= 1 AND o.status <> 'cancelled'), 0)
			FROM pulse.order_economics o
			WHERE o.placed_on BETWEEN $1::date AND $2::date
			  AND NOT EXISTS (SELECT 1 FROM pulse.attributions a WHERE a.order_id = o.order_id AND a.tenant_id = o.tenant_id)`,
			r.FromDate(), r.ToDate()).Scan(&og.Orders, &og.Delivered, &og.Refused, &og.Cancelled, &og.RevenueBookedMinor, &og.RevenueDeliveredMinor, &np); err != nil {
			return err
		}
		og.InFlight = max(og.Orders-og.Delivered-og.Refused, 0)
		og.DeliveryRateBP = BP(int64(og.Delivered), int64(og.Delivered+og.Refused))
		if profit {
			og.NetProfitMinor = &np
		}
		v.Organic = og
		return tx.QueryRow(ctx, `SELECT count(*) FROM pulse.attributions WHERE campaign_id IS NULL AND order_on BETWEEN $1::date AND $2::date`,
			r.FromDate(), r.ToDate()).Scan(&v.Unmatched)
	})
	return v, err
}

// AdRow is one ad of a campaign detail.
type AdRow struct {
	ID          uuid.UUID `json:"id"`
	ExternalID  string    `json:"external_id"`
	Name        string    `json:"name"`
	PostID      string    `json:"post_id"`
	SpendMinor  int64     `json:"spend_minor"`
	Impressions int64     `json:"impressions"`
	Clicks      int64     `json:"clicks"`
	Messages    int64     `json:"messages"`
	Orders      int       `json:"orders"`
	Delivered   int       `json:"delivered"`
}

// SpendDay is one day of a campaign's spend.
type SpendDay struct {
	Date       string `json:"date"`
	SpendMinor int64  `json:"spend_minor"`
	Orders     int    `json:"orders"`
}

// CampaignDetailView is GET /v1/pulse/campaigns/{id}.
type CampaignDetailView struct {
	Campaign CampaignRow `json:"campaign"`
	Ads      []AdRow     `json:"ads"`
	Daily    []SpendDay  `json:"daily"`
	Range    RangeView   `json:"range"`
	Currency string      `json:"currency"`
}

// CampaignDetail drills into one campaign: its ads and the daily spend / order series.
func (s *service) CampaignDetail(ctx context.Context, tenantID, id uuid.UUID, r DateRange) (CampaignDetailView, error) {
	all, err := s.Campaigns(ctx, tenantID, r)
	if err != nil {
		return CampaignDetailView{}, err
	}
	v := CampaignDetailView{Range: all.Range, Currency: all.Currency, Ads: []AdRow{}, Daily: []SpendDay{}}
	found := false
	for _, c := range all.Data {
		if c.ID == id {
			v.Campaign, found = c, true
		}
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if !found { // a campaign without spend or orders in the range still exists
			var c CampaignRow
			err := tx.QueryRow(ctx, `SELECT id, external_id, name, status, objective, ad_account_id FROM pulse.campaigns WHERE id = $1`, id).
				Scan(&c.ID, &c.ExternalID, &c.Name, &c.Status, &c.Objective, &c.AdAccountID)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("campaign", id)
			}
			if err != nil {
				return err
			}
			v.Campaign = c
		}
		rows, err := tx.Query(ctx, `SELECT ad.id, ad.external_id, ad.name, ad.post_id,
			  coalesce(sum(d.spend_base_minor), 0), coalesce(sum(d.impressions), 0), coalesce(sum(d.clicks), 0), coalesce(sum(d.messages), 0),
			  (SELECT count(*) FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
			    WHERE a.ad_id = ad.id AND a.order_on BETWEEN $2::date AND $3::date AND o.stage >= 1 AND o.status <> 'cancelled'),
			  (SELECT count(*) FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
			    WHERE a.ad_id = ad.id AND a.order_on BETWEEN $2::date AND $3::date AND o.status = 'delivered')
			FROM pulse.ads ad LEFT JOIN pulse.ad_spend_daily d ON d.ad_id = ad.id AND d.date BETWEEN $2::date AND $3::date
			WHERE ad.campaign_id = $1 GROUP BY ad.id, ad.external_id, ad.name, ad.post_id ORDER BY 5 DESC, ad.name, ad.id`, id, r.FromDate(), r.ToDate())
		if err != nil {
			return err
		}
		for rows.Next() {
			var a AdRow
			if err := rows.Scan(&a.ID, &a.ExternalID, &a.Name, &a.PostID, &a.SpendMinor, &a.Impressions, &a.Clicks, &a.Messages, &a.Orders, &a.Delivered); err != nil {
				rows.Close()
				return err
			}
			v.Ads = append(v.Ads, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		days := map[string]*SpendDay{}
		for _, d := range r.Dates() {
			days[d] = &SpendDay{Date: d}
		}
		srows, err := tx.Query(ctx, `SELECT date::text, sum(spend_base_minor) FROM pulse.ad_spend_daily
			WHERE campaign_id = $1 AND date BETWEEN $2::date AND $3::date GROUP BY date`, id, r.FromDate(), r.ToDate())
		if err != nil {
			return err
		}
		for srows.Next() {
			var d string
			var n int64
			if err := srows.Scan(&d, &n); err != nil {
				srows.Close()
				return err
			}
			if x, ok := days[d]; ok {
				x.SpendMinor = n
			}
		}
		srows.Close()
		orows, err := tx.Query(ctx, `SELECT a.order_on::text, count(*) FROM pulse.attributions a
			JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
			WHERE a.campaign_id = $1 AND a.order_on BETWEEN $2::date AND $3::date AND o.stage >= 1 AND o.status <> 'cancelled' GROUP BY a.order_on`,
			id, r.FromDate(), r.ToDate())
		if err != nil {
			return err
		}
		for orows.Next() {
			var d string
			var n int
			if err := orows.Scan(&d, &n); err != nil {
				orows.Close()
				return err
			}
			if x, ok := days[d]; ok {
				x.Orders = n
			}
		}
		orows.Close()
		for _, d := range r.Dates() {
			v.Daily = append(v.Daily, *days[d])
		}
		return orows.Err()
	})
	return v, err
}

// --- funnel -------------------------------------------------------------------------------------

// FunnelStep is one step of the funnel.
type FunnelStep struct {
	Key          string `json:"key" ts:"FunnelKey"`
	Label        string `json:"label"`
	Count        int    `json:"count"`
	RateBP       int64  `json:"rate_bp"`       // of the previous step (10000 for the first)
	CumulativeBP int64  `json:"cumulative_bp"` // of the first step
}

// FunnelView is GET /v1/pulse/funnel.
type FunnelView struct {
	Range        RangeView    `json:"range"`
	Steps        []FunnelStep `json:"steps"`
	CartsOpened  int          `json:"carts_opened"`
	Cancelled    int          `json:"cancelled"`
	Refused      int          `json:"refused"` // refused + returned
	InFlight     int          `json:"in_flight"`
	DeliveryRate int64        `json:"delivery_rate_bp"`
}

// Funnel reports conversations → carts → orders → confirmed → verified → dispatched → delivered for the orders
// created in the range (a cohort: later steps fill in as parcels move).
func (s *service) Funnel(ctx context.Context, tenantID uuid.UUID, r DateRange) (FunnelView, error) {
	v := FunnelView{Range: rangeView(r)}
	var convs, carts, opened, created, confirmed, verified, dispatched, delivered int
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pulse.conversations WHERE started_on BETWEEN $1::date AND $2::date`, r.FromDate(), r.ToDate()).Scan(&convs); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*), count(opened_at) FROM pulse.carts WHERE issued_on BETWEEN $1::date AND $2::date`,
			r.FromDate(), r.ToDate()).Scan(&carts, &opened); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE stage >= 1), count(*) FILTER (WHERE stage >= 2), count(*) FILTER (WHERE stage >= 3),
			  count(*) FILTER (WHERE stage >= 4), count(*) FILTER (WHERE status = 'cancelled'),
			  count(*) FILTER (WHERE status IN ('refused', 'returned')),
			  count(*) FILTER (WHERE stage >= 1 AND status NOT IN ('delivered', 'refused', 'returned', 'cancelled'))
			FROM pulse.order_economics WHERE created_on BETWEEN $1::date AND $2::date`, r.FromDate(), r.ToDate()).
			Scan(&created, &confirmed, &verified, &dispatched, &delivered, &v.Cancelled, &v.Refused, &v.InFlight)
	})
	if err != nil {
		return v, err
	}
	v.CartsOpened = opened
	raw := []struct {
		key, label string
		n          int
	}{{"conversations", "Conversations", convs}, {"carts", "Carts (checkout links)", carts}, {"orders", "Orders created", created},
		{"confirmed", "Confirmed by customer", confirmed}, {"verified", "Verified for dispatch", verified},
		{"dispatched", "Dispatched", dispatched}, {"delivered", "Delivered", delivered}}
	for i, st := range raw {
		step := FunnelStep{Key: st.key, Label: st.label, Count: st.n, RateBP: 10000, CumulativeBP: 10000}
		if i > 0 {
			step.RateBP = BP(int64(st.n), int64(raw[i-1].n))
			step.CumulativeBP = BP(int64(st.n), int64(raw[0].n))
		}
		v.Steps = append(v.Steps, step)
	}
	v.DeliveryRate = BP(int64(delivered), int64(delivered+v.Refused))
	return v, nil
}

// --- channels -----------------------------------------------------------------------------------

// ChannelRow is one sales channel.
type ChannelRow struct {
	Channel               string `json:"channel"`
	Orders                int    `json:"orders"`
	Delivered             int    `json:"delivered"`
	Refused               int    `json:"refused"`
	Cancelled             int    `json:"cancelled"`
	InFlight              int    `json:"in_flight"`
	GMVMinor              int64  `json:"gmv_minor"`
	RevenueDeliveredMinor int64  `json:"revenue_delivered_minor"`
	AOVMinor              int64  `json:"aov_minor"`
	DeliveryRateBP        int64  `json:"delivery_rate_bp"`
	ShareBP               int64  `json:"share_bp"` // of all orders
	NetProfitMinor        *int64 `json:"net_profit_minor,omitempty"`
}

// ChannelsView is GET /v1/pulse/channels.
type ChannelsView struct {
	Range         RangeView    `json:"range"`
	Currency      string       `json:"currency"`
	ProfitEnabled bool         `json:"profit_enabled"`
	Data          []ChannelRow `json:"data"`
	// AdSpendMinor is the ad spend of the range; UnallocatedAdSpendMinor the part no order placed in the range
	// carries (days without attributed orders). Channel net profits already include their allocated ad cost,
	// so Σ net_profit_minor − unallocated_ad_spend_minor is the range's net profit on a placed-date basis.
	AdSpendMinor            int64 `json:"ad_spend_minor"`
	UnallocatedAdSpendMinor int64 `json:"unallocated_ad_spend_minor"`
}

// Channels breaks the orders placed in the range down by sales channel.
func (s *service) Channels(ctx context.Context, tenantID uuid.UUID, r DateRange) (ChannelsView, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ChannelsView{}, err
	}
	profit := s.profitEnabled(ctx, tenantID)
	v := ChannelsView{Range: rangeView(r), Currency: cfg.ReportingCurrency, ProfitEnabled: profit, Data: []ChannelRow{}}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT channel,
			  count(*) FILTER (WHERE status <> 'cancelled'),
			  count(*) FILTER (WHERE status = 'delivered'),
			  count(*) FILTER (WHERE status IN ('refused', 'returned')),
			  count(*) FILTER (WHERE status = 'cancelled'),
			  coalesce(sum(total_minor) FILTER (WHERE status <> 'cancelled'), 0),
			  coalesce(sum(revenue_ex_vat_minor) FILTER (WHERE status = 'delivered'), 0),
			  coalesce(sum(net_profit_minor) FILTER (WHERE status <> 'cancelled'), 0)
			FROM pulse.order_economics WHERE stage >= 1 AND placed_on BETWEEN $1::date AND $2::date
			GROUP BY channel ORDER BY 2 DESC, channel`, r.FromDate(), r.ToDate())
		if err != nil {
			return err
		}
		defer rows.Close()
		var total int
		for rows.Next() {
			var c ChannelRow
			var np int64
			if err := rows.Scan(&c.Channel, &c.Orders, &c.Delivered, &c.Refused, &c.Cancelled, &c.GMVMinor, &c.RevenueDeliveredMinor, &np); err != nil {
				return err
			}
			if c.Channel == "" {
				c.Channel = "unknown"
			}
			c.InFlight = max(c.Orders-c.Delivered-c.Refused, 0)
			if c.Orders > 0 {
				c.AOVMinor = c.GMVMinor / int64(c.Orders)
			}
			c.DeliveryRateBP = BP(int64(c.Delivered), int64(c.Delivered+c.Refused))
			if profit {
				n := np
				c.NetProfitMinor = &n
			}
			total += c.Orders
			v.Data = append(v.Data, c)
		}
		for i := range v.Data {
			v.Data[i].ShareBP = BP(int64(v.Data[i].Orders), int64(total))
		}
		if err := rows.Err(); err != nil {
			return err
		}
		var alloc int64
		if err := tx.QueryRow(ctx, `SELECT
			  (SELECT coalesce(sum(spend_base_minor), 0) FROM pulse.ad_spend_daily WHERE date BETWEEN $1::date AND $2::date),
			  (SELECT coalesce(sum(ad_cost_allocated_minor), 0) FROM pulse.order_economics
			    WHERE stage >= 1 AND status <> 'cancelled' AND placed_on BETWEEN $1::date AND $2::date)`,
			r.FromDate(), r.ToDate()).Scan(&v.AdSpendMinor, &alloc); err != nil {
			return err
		}
		v.UnallocatedAdSpendMinor = max(v.AdSpendMinor-alloc, 0)
		return nil
	})
	return v, err
}

// --- order economics ----------------------------------------------------------------------------

// WaterfallStep is one bar of an order's profit waterfall (positive adds, negative subtracts).
type WaterfallStep struct {
	Key         string `json:"key" ts:"'ad_cost' | 'cod_fee' | 'cogs' | 'forward_shipping' | 'gateway_fee' | 'net_profit' | 'packaging' | 'return_shipping' | 'revenue'"`
	Label       string `json:"label"`
	AmountMinor int64  `json:"amount_minor"`
}

// OrderAttributionView is how an order was attributed.
type OrderAttributionView struct {
	Model        AttributionModel `json:"model"`
	AdRef        string           `json:"ad_ref"`
	CampaignRef  string           `json:"campaign_ref"`
	AdID         *uuid.UUID       `json:"ad_id"`
	AdName       string           `json:"ad_name,omitempty"`
	CampaignID   *uuid.UUID       `json:"campaign_id"`
	CampaignName string           `json:"campaign_name,omitempty"`
	TouchedAt    time.Time        `json:"touched_at"`
}

// OrderTimeline lists when each milestone was reported.
type OrderTimeline struct {
	CreatedAt    time.Time  `json:"created_at"`
	PlacedAt     *time.Time `json:"placed_at"`
	VerifiedAt   *time.Time `json:"verified_at"`
	DispatchedAt *time.Time `json:"dispatched_at"`
	DeliveredAt  *time.Time `json:"delivered_at"`
	FailedAt     *time.Time `json:"failed_at"`
	CancelledAt  *time.Time `json:"cancelled_at"`
}

// OrderEconomicsView is GET /v1/pulse/orders/{id}/economics.
type OrderEconomicsView struct {
	OrderID              uuid.UUID             `json:"order_id"`
	Number               string                `json:"number"`
	Status               string                `json:"status"`
	Stage                int                   `json:"stage" ts:"0 | 1 | 2 | 3 | 4"`
	Channel              string                `json:"channel"`
	PaymentMethod        string                `json:"payment_method"`
	DeliveryZone         string                `json:"delivery_zone"`
	Source               string                `json:"source"`
	Currency             string                `json:"currency"`
	TotalMinor           int64                 `json:"total_minor"`
	TaxMinor             int64                 `json:"tax_minor"`
	PrepaidMinor         int64                 `json:"prepaid_minor"`
	RevenueExVATMinor    int64                 `json:"revenue_ex_vat_minor"`
	COGSMinor            int64                 `json:"cogs_minor"`
	ForwardShippingMinor int64                 `json:"forward_shipping_minor"`
	ReturnShippingMinor  int64                 `json:"return_shipping_minor"`
	CODFeeMinor          int64                 `json:"cod_fee_minor"`
	GatewayFeeMinor      int64                 `json:"gateway_fee_minor"`
	PackagingMinor       int64                 `json:"packaging_minor"`
	AdCostAllocatedMinor int64                 `json:"ad_cost_allocated_minor"`
	NetProfitMinor       int64                 `json:"net_profit_minor"`
	COGSSource           CogsSource            `json:"cogs_source"`     // stock | order_lines | catalog | none
	ShippingSource       ShippingSource        `json:"shipping_source"` // settled | delivered | booked | estimate | none
	Settled              bool                  `json:"settled"`         // the figures come from the courier / stock, not estimates
	Attribution          *OrderAttributionView `json:"attribution"`
	Timeline             OrderTimeline         `json:"timeline"`
	Waterfall            []WaterfallStep       `json:"waterfall"`
	Lines                []factLine            `json:"lines"`
	UpdatedAt            time.Time             `json:"updated_at"`
}

func waterfallOf(r econRow) []WaterfallStep {
	w := []WaterfallStep{{"revenue", "Revenue (ex VAT)", r.RevenueExVATMinor}}
	for _, c := range []WaterfallStep{{"cogs", "Cost of goods", -r.COGSMinor}, {"forward_shipping", "Courier fee", -r.ForwardShippingMinor},
		{"return_shipping", "Return courier fee", -r.ReturnShippingMinor}, {"cod_fee", "COD collection fee", -r.CODFeeMinor},
		{"gateway_fee", "Wallet / gateway fee", -r.GatewayFeeMinor}, {"packaging", "Packaging", -r.PackagingMinor},
		{"ad_cost", "Ad cost (allocated)", -r.AdCostAllocatedMinor}} {
		if c.AmountMinor != 0 {
			w = append(w, c)
		}
	}
	return append(w, WaterfallStep{"net_profit", "Net realised profit", r.NetProfitMinor})
}

// OrderEconomics returns the economics of one order. Unknown orders are 404.
func (s *service) OrderEconomics(ctx context.Context, tenantID, orderID uuid.UUID) (OrderEconomicsView, error) {
	var r econRow
	var a attrRow
	var hasAttr bool
	var adName, campName string
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var found bool
		var err error
		if r, found, err = s.st.order(ctx, tx, orderID); err != nil {
			return err
		}
		if !found {
			return apperr.NotFound("order economics", orderID)
		}
		if a, hasAttr, err = s.st.attribution(ctx, tx, orderID); err != nil {
			return err
		}
		if hasAttr {
			if a.AdID != nil {
				_ = tx.QueryRow(ctx, `SELECT name FROM pulse.ads WHERE id = $1`, *a.AdID).Scan(&adName)
			}
			if a.CampaignID != nil {
				_ = tx.QueryRow(ctx, `SELECT name FROM pulse.campaigns WHERE id = $1`, *a.CampaignID).Scan(&campName)
			}
		}
		return nil
	})
	if err != nil {
		return OrderEconomicsView{}, err
	}
	v := OrderEconomicsView{OrderID: r.OrderID, Number: r.Number, Status: r.Status, Stage: r.Stage, Channel: r.Channel, PaymentMethod: r.PaymentMethod,
		DeliveryZone: r.DeliveryZone, Source: r.Source, Currency: r.Currency, TotalMinor: r.TotalMinor, TaxMinor: r.TaxMinor, PrepaidMinor: r.PrepaidMinor,
		RevenueExVATMinor: r.RevenueExVATMinor, COGSMinor: r.COGSMinor, ForwardShippingMinor: r.ForwardShippingMinor,
		ReturnShippingMinor: r.ReturnShippingMinor, CODFeeMinor: r.CODFeeMinor, GatewayFeeMinor: r.GatewayFeeMinor, PackagingMinor: r.PackagingMinor,
		AdCostAllocatedMinor: r.AdCostAllocatedMinor, NetProfitMinor: r.NetProfitMinor, COGSSource: r.COGSSource, ShippingSource: r.ShippingSource,
		Settled: (r.COGSSource == CogsStock || r.COGSSource == CogsOrderLines || r.Status != "delivered") && (r.ShippingSource == ShipSettled || r.ShippingSource == ShipDelivered),
		Timeline: OrderTimeline{CreatedAt: r.CreatedAt, PlacedAt: r.PlacedAt, VerifiedAt: r.VerifiedAt, DispatchedAt: r.DispatchedAt,
			DeliveredAt: r.DeliveredAt, FailedAt: r.FailedAt, CancelledAt: r.CancelledAt},
		Waterfall: waterfallOf(r), Lines: r.Lines, UpdatedAt: r.UpdatedAt}
	if v.Lines == nil {
		v.Lines = []factLine{}
	}
	if hasAttr {
		v.Attribution = &OrderAttributionView{Model: a.Model, AdRef: a.AdRef, CampaignRef: a.CampaignRef, AdID: a.AdID, AdName: adName,
			CampaignID: a.CampaignID, CampaignName: campName, TouchedAt: a.TouchedAt}
	}
	return v, nil
}

// OrderRow is one order of the economics list.
type OrderRow struct {
	OrderID        uuid.UUID  `json:"order_id"`
	Number         string     `json:"number"`
	Status         string     `json:"status"`
	Channel        string     `json:"channel"`
	BranchID       uuid.UUID  `json:"branch_id"` // the order's branch (beta B1)
	TotalMinor     int64      `json:"total_minor"`
	NetProfitMinor int64      `json:"net_profit_minor"`
	AdCostMinor    int64      `json:"ad_cost_allocated_minor"`
	CampaignID     *uuid.UUID `json:"campaign_id"`
	CreatedAt      time.Time  `json:"created_at"`
}

// OrderFilter narrows the economics list.
type OrderFilter struct {
	Range      DateRange
	Status     string
	Channel    string
	CampaignID *uuid.UUID
	BranchID   *uuid.UUID  // the order's branch (beta B1)
	BranchIDs  []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
	After      *struct {
		At time.Time
		ID uuid.UUID
	}
	Limit int
}

// Orders lists order economics newest first (created in the range), optionally by status, channel, campaign or branch.
func (s *service) Orders(ctx context.Context, tenantID uuid.UUID, f OrderFilter) ([]OrderRow, error) {
	var out []OrderRow
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil { // B2: the caller's branches
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var afterAt *time.Time
		var afterID *uuid.UUID
		if f.After != nil {
			afterAt, afterID = &f.After.At, &f.After.ID
		}
		rows, err := tx.Query(ctx, `SELECT o.order_id, o.number, o.status, o.channel, o.branch_id, o.total_minor, o.net_profit_minor,
			  o.ad_cost_allocated_minor, a.campaign_id, o.created_at
			FROM pulse.order_economics o LEFT JOIN pulse.attributions a ON a.tenant_id = o.tenant_id AND a.order_id = o.order_id
			WHERE o.created_on BETWEEN $1::date AND $2::date
			  AND ($3 = '' OR o.status = $3) AND ($4 = '' OR o.channel = $4) AND ($5::uuid IS NULL OR a.campaign_id = $5)
			  AND ($9::uuid[] IS NULL OR o.branch_id = ANY($9))
			  AND ($6::timestamptz IS NULL OR (o.created_at, o.order_id) < ($6, $7::uuid))
			ORDER BY o.created_at DESC, o.order_id DESC LIMIT $8`,
			f.Range.FromDate(), f.Range.ToDate(), f.Status, f.Channel, f.CampaignID, afterAt, afterID, f.Limit, f.BranchIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o OrderRow
			if err := rows.Scan(&o.OrderID, &o.Number, &o.Status, &o.Channel, &o.BranchID, &o.TotalMinor, &o.NetProfitMinor, &o.AdCostMinor, &o.CampaignID,
				&o.CreatedAt); err != nil {
				return err
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	if out == nil {
		out = []OrderRow{}
	}
	return out, err
}
