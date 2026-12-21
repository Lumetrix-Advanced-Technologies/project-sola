package pulse

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

const flushBatch = 40 // days claimed per transaction

func (k kpiRow) isZero() bool {
	z := kpiRow{Currency: k.Currency}
	return k.sameFigures(z)
}

// runKPIFlush is the JobKPIFlush handler.
func (s *service) runKPIFlush(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("pulse: %s needs a tenant", JobKPIFlush))
	}
	_, err := s.flushKPIs(ctx, *j.TenantID)
	return err
}

// flushKPIs recomputes every dirty day of a tenant until none is left; it returns the number of days recomputed.
// Safe to run concurrently (a day is claimed by DELETE ... RETURNING exactly once).
func (s *service) flushKPIs(ctx context.Context, tenantID uuid.UUID) (int, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	total := 0
	for round := 0; round < 200; round++ {
		n := 0
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			days, err := s.st.claimDirty(ctx, tx, flushBatch)
			if err != nil {
				return err
			}
			for _, d := range days {
				if err := s.recomputeDay(ctx, tx, tenantID, cfg, d); err != nil {
					return err
				}
			}
			n = len(days)
			return nil
		}); err != nil {
			return total, err
		}
		if n == 0 {
			return total, nil
		}
		total += n
	}
	return total, nil
}

// recomputeDay rebuilds one daily_kpis row and publishes pulse.profit.recomputed when its figures changed.
func (s *service) recomputeDay(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, day string) error {
	k, err := s.st.computeKPI(ctx, tx, day, cfg.ReportingCurrency)
	if err != nil {
		return err
	}
	old, had, err := s.st.kpi(ctx, tx, day)
	if err != nil {
		return err
	}
	if (had && old.sameFigures(k)) || (!had && k.isZero()) {
		return nil
	}
	if err := s.st.saveKPI(ctx, tx, tenantID, day, k, s.now()); err != nil {
		return err
	}
	s.kpiDays.WithLabelValues().Inc()
	return s.publish(ctx, tx, tenantID, EvProfitRecomputed, day, profitPayload{Date: day, RevenueMinor: k.NetRevenueMinor, COGSMinor: k.COGSMinor,
		DeliveryMinor: k.ShippingMinor, RefusalLossMin: k.RTOCostMinor, AdSpendMinor: k.AdSpendMinor, FeesMinor: k.FeesMinor,
		PackagingMinor: k.PackagingMinor, NetProfitMinor: k.NetProfitMinor, Currency: k.Currency, Orders: k.Orders, DeliveredOrders: k.Delivered})
}

// recomputeKPIs rebuilds the KPI rows of [from, to] (the workspace's days) now, in batches.
func (s *service) recomputeKPIs(ctx context.Context, tenantID uuid.UUID, r DateRange) (int, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range chunkDays(r.From, r.To, flushBatch) {
		days := c.Dates()
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			for _, d := range days {
				if err := s.recomputeDay(ctx, tx, tenantID, cfg, d); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return n, err
		}
		n += len(days)
	}
	return n, nil
}

// --- alerts -------------------------------------------------------------------------------------

// evaluateAlerts raises the threshold alerts of the workspace (idempotent per kind / campaign / day) and returns
// how many were newly raised.
//
//	roas_below_threshold  a campaign that spent at least alert_min_spend_minor in the last 7 days returns less than
//	                      alert_min_roas of booked revenue (ex VAT, live orders) per taka spent
//	spend_spike           yesterday's spend of a campaign is at least alert_spend_spike_ratio x its average daily
//	                      spend of the 7 days before
//	negative_profit       yesterday's net realised profit is negative
func (s *service) evaluateAlerts(ctx context.Context, tenantID uuid.UUID, cfg Settings) (int, error) {
	now := s.now()
	today := clock.StartOfDayIn(now, cfg.Zone()) // "yesterday" is the workspace's (BUG-1043)
	raised := 0
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		raise := func(kind string, campaign *uuid.UUID, day string, detail map[string]any) error {
			ok, err := s.st.insertAlert(ctx, tx, tenantID, kind, campaign, day, detail, now)
			if err != nil || !ok {
				return err
			}
			raised++
			s.alertsRaised.WithLabelValues(kind).Inc()
			return s.publish(ctx, tx, tenantID, EvAlertRaised, day, alertPayload{Kind: kind, CampaignID: campaign, Date: day, Detail: detail})
		}
		if cfg.AlertNegativeProfit {
			y := today.AddDate(0, 0, -1).Format("2006-01-02")
			k, had, err := s.st.kpi(ctx, tx, y)
			if err != nil {
				return err
			}
			if had && k.NetProfitMinor < 0 && (k.AdSpendMinor > 0 || k.Orders > 0) {
				if err := raise("negative_profit", nil, y, map[string]any{"net_profit_minor": k.NetProfitMinor, "ad_spend_minor": k.AdSpendMinor,
					"net_revenue_minor": k.NetRevenueMinor, "currency": k.Currency}); err != nil {
					return err
				}
			}
		}
		if cfg.AlertMinROAS > 0 {
			from := today.AddDate(0, 0, -6).Format("2006-01-02")
			rows, err := tx.Query(ctx, `WITH s AS (
				  SELECT campaign_id, sum(spend_base_minor) AS spend FROM pulse.ad_spend_daily WHERE date BETWEEN $1::date AND $2::date
				  GROUP BY campaign_id HAVING sum(spend_base_minor) >= $3 AND sum(spend_base_minor) > 0),
				r AS (
				  SELECT a.campaign_id, sum(o.total_minor - o.tax_minor) AS rev
				  FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
				  WHERE a.order_on BETWEEN $1::date AND $2::date AND o.stage >= 1 AND o.status <> 'cancelled' GROUP BY a.campaign_id)
				SELECT s.campaign_id, c.name, s.spend, coalesce(r.rev, 0) FROM s JOIN pulse.campaigns c ON c.id = s.campaign_id
				LEFT JOIN r ON r.campaign_id = s.campaign_id ORDER BY s.campaign_id`, from, today.Format("2006-01-02"), cfg.AlertMinSpendMinor)
			if err != nil {
				return err
			}
			type low struct {
				id         uuid.UUID
				name       string
				spend, rev int64
			}
			var lows []low
			for rows.Next() {
				var l low
				if err := rows.Scan(&l.id, &l.name, &l.spend, &l.rev); err != nil {
					rows.Close()
					return err
				}
				if float64(l.rev)/float64(l.spend) < cfg.AlertMinROAS {
					lows = append(lows, l)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, l := range lows {
				id := l.id
				if err := raise("roas_below_threshold", &id, today.Format("2006-01-02"), map[string]any{"campaign_name": l.name, "window_days": 7,
					"spend_minor": l.spend, "booked_revenue_minor": l.rev, "roas": Ratio(l.rev, l.spend), "threshold": cfg.AlertMinROAS}); err != nil {
					return err
				}
			}
		}
		if cfg.AlertSpendSpikeRatio > 0 {
			y := today.AddDate(0, 0, -1)
			prevFrom := y.AddDate(0, 0, -7)
			rows, err := tx.Query(ctx, `SELECT d.campaign_id, c.name,
				  coalesce(sum(d.spend_base_minor) FILTER (WHERE d.date = $2::date), 0),
				  coalesce(sum(d.spend_base_minor) FILTER (WHERE d.date < $2::date), 0)
				FROM pulse.ad_spend_daily d JOIN pulse.campaigns c ON c.id = d.campaign_id
				WHERE d.date BETWEEN $1::date AND $2::date GROUP BY d.campaign_id, c.name ORDER BY d.campaign_id`,
				prevFrom.Format("2006-01-02"), y.Format("2006-01-02"))
			if err != nil {
				return err
			}
			type spike struct {
				id         uuid.UUID
				name       string
				yday, prev int64
			}
			var spikes []spike
			for rows.Next() {
				var sp spike
				if err := rows.Scan(&sp.id, &sp.name, &sp.yday, &sp.prev); err != nil {
					rows.Close()
					return err
				}
				avg := float64(sp.prev) / 7
				if avg > 0 && sp.yday >= cfg.AlertMinSpendMinor/7 && float64(sp.yday) >= cfg.AlertSpendSpikeRatio*avg {
					spikes = append(spikes, sp)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, sp := range spikes {
				id := sp.id
				if err := raise("spend_spike", &id, y.Format("2006-01-02"), map[string]any{"campaign_name": sp.name, "spend_minor": sp.yday,
					"average_daily_minor": int64(float64(sp.prev) / 7), "ratio": Ratio(sp.yday*7, sp.prev), "threshold": cfg.AlertSpendSpikeRatio}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return raised, err
}
