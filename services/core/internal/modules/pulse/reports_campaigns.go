package pulse

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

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
