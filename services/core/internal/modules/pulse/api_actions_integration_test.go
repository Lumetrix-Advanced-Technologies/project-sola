package pulse_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) sqlIntPlatform(q string, args ...any) int64 {
	h.t.Helper()
	var n int64
	if err := h.env.Deps.DB.InPlatformReadTx(context.Background(), func(tx pgxTx) error { return tx.QueryRow(context.Background(), q, args...).Scan(&n) }); err != nil {
		h.t.Fatalf("sql %q: %v", q, err)
	}
	return n
}

// Changing the cost model changes nothing until the economics are rebuilt; the action applies it everywhere.
func TestRebuildEconomicsAppliesNewSettings(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	if e := h.econ(o); e.CODFeeMinor != 1000 || e.PackagingMinor != 2000 {
		t.Fatalf("before: %+v", e)
	}
	h.setSettings(map[string]any{"cod_fee_bps": 300, "packaging_cost_minor": 3500})
	if e := h.econ(o); e.CODFeeMinor != 1000 {
		t.Fatalf("settings must not rewrite history by themselves: %+v", e)
	}
	out, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": h.day(10), "to": h.day(0)})
	if err != nil {
		t.Fatal(err)
	}
	if res := out.(pulse.RebuildResult); res.Orders != 1 {
		t.Fatalf("rebuild result: %+v", res)
	}
	e := h.econ(o)
	if e.CODFeeMinor != 3000 || e.PackagingMinor != 3500 || e.NetProfitMinor != 100000-30000-6000-3000-3500 {
		t.Fatalf("after rebuild: %+v", e)
	}
	if ov := h.overview(h.day(10), h.day(0)); ov.Totals.Profit.PackagingMinor != 3500 || ov.Totals.Profit.FeesMinor != 3000 {
		t.Fatalf("KPIs not rebuilt: %+v", ov.Totals.Profit)
	}
	h.assertProfitInvariant()
	// a range excluding the order leaves it alone
	h.setSettings(map[string]any{"packaging_cost_minor": 9000})
	if _, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": h.day(40), "to": h.day(30)}); err != nil {
		t.Fatal(err)
	}
	if e := h.econ(o); e.PackagingMinor != 3500 {
		t.Fatalf("rebuild outside the range changed the order: %+v", e)
	}
	if _, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": "2026-02-01", "to": "2026-01-01"}); err == nil {
		t.Fatal("reversed range accepted")
	}
}

func TestRecomputeKPIsAndUnknownAction(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	// corrupt a KPI row, then recompute from the order facts
	if err := h.env.Deps.DB.InTenantTx(context.Background(), h.tid, func(tx pgxTx) error {
		_, err := tx.Exec(context.Background(), `UPDATE pulse.daily_kpis SET net_profit_minor = 1, gmv_minor = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h.overview(h.day(9), h.day(0))
	out, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(9), "to": h.day(0)})
	if err != nil {
		t.Fatal(err)
	}
	if res := out.(pulse.RecomputeResult); res.Days != 10 {
		t.Fatalf("recompute: %+v", res)
	}
	h.assertProfitInvariant()
	if ov := h.overview(h.day(9), h.day(0)); ov.Totals.GMVMinor != 100000 {
		t.Fatalf("gmv %d", ov.Totals.GMVMinor)
	}
	if _, err := h.runAction("pulse.no_such_action", nil); err == nil {
		t.Fatal("unknown action accepted")
	}
}

// pulse.sync_ads_now: all accounts, optional days override, refused with the flag off.
func TestSyncAdsAction(t *testing.T) {
	h := newHarness(t)
	h.connect("act_a")
	h.connect("act_b")
	h.simulator().SetSpend("act_a", []ads.SpendRow{row(h.day(1), "ca", "aa", 1000)})
	h.simulator().SetSpend("act_b", []ads.SpendRow{row(h.day(1), "cb", "ab", 2000)})
	out, err := h.runAction("pulse.sync_ads_now", map[string]any{"days": 5})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["accounts"] != 2 || m["ok"] != 2 || m["failed"] != 0 {
		t.Fatalf("result: %+v", m)
	}
	if n := h.sqlInt(`SELECT sum(spend_base_minor) FROM pulse.ad_spend_daily`); n != 3000 {
		t.Fatalf("spend %d", n)
	}
	q := h.simulator().Queries()
	if len(q) == 0 || !strings.Contains(q[len(q)-1], ":"+h.day(4)+":") {
		t.Fatalf("days override ignored: %v", q)
	}
	if err := h.env.Deps.Flags.Set(context.Background(), &h.tid, "pulse.ads_sync", false, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runAction("pulse.sync_ads_now", nil); err == nil {
		t.Fatal("sync allowed with the flag off")
	}
}

// Alerts: negative profit, low ROAS and spend spikes are raised once per day and published.
func TestAlerts(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	var rows []ads.SpendRow
	for i := 8; i >= 2; i-- { // a quiet week: 10,000 a day …
		rows = append(rows, row(h.day(i), "camp-1", "ad-1", 10000))
	}
	rows = append(rows, row(h.day(1), "camp-1", "ad-1", 60000)) // … then yesterday: 6×
	h.simulator().SetSpend("act_test", rows)
	o := newOrder(h.at(1, 0), 30000, 0, 10000) // the only order, small revenue
	o.AdRef = "ad-1"
	h.place(o)
	h.syncNow(acct)
	h.setSettings(map[string]any{"alert_min_spend_minor": 10000})
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	al := testkit.StatusJSON[struct {
		Data []struct {
			Kind       string         `json:"kind"`
			CampaignID *uuid.UUID     `json:"campaign_id"`
			Date       string         `json:"date"`
			Detail     map[string]any `json:"detail"`
		} `json:"data"`
	}](t, h.get("/alerts"), 200).Data
	kinds := map[string]int{}
	for _, a := range al {
		kinds[a.Kind]++
	}
	// 7-day spend 120000 vs booked revenue 30000 → ROAS 0.25 < 1.0; yesterday 60000 ≥ 2.5 × 10000; yesterday's profit is negative
	if kinds["roas_below_threshold"] != 1 || kinds["spend_spike"] != 1 || kinds["negative_profit"] != 1 || len(al) != 3 {
		t.Fatalf("alerts: %+v", al)
	}
	for _, a := range al {
		if a.Kind != "negative_profit" && a.CampaignID == nil {
			t.Errorf("campaign alert without campaign: %+v", a)
		}
		if a.Kind == "spend_spike" && (a.Date != h.day(1) || a.Detail["spend_minor"] != float64(60000)) {
			t.Errorf("spike alert: %+v", a)
		}
	}
	// a second evaluation raises nothing new and publishes nothing new
	before := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.alert.raised'`)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if after := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.alert.raised'`); after != before || before != 3 {
		t.Fatalf("alert events: %d then %d", before, after)
	}
	// thresholds are settings: switched off, nothing is raised on a fresh day
	h.setSettings(map[string]any{"alert_min_roas": 0, "alert_spend_spike_ratio": 0, "alert_negative_profit": false})
	h.env.Clock.Advance(24 * time.Hour)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.alerts`); n != 3 {
		t.Fatalf("alerts raised with every threshold off: %d", n)
	}
}

// Every pulse event is published with the documented payload (this is what flips the catalog rows to implemented).
func TestPublishedEventPayloads(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(2), "camp-1", "ad-1", 40000)})
	o := newOrder(h.at(2, 0), 100000, 0, 30000)
	o.AdRef = "ad-1"
	h.place(o)
	h.syncNow(acct)
	h.deliver(o, 6000)
	h.overview(h.day(5), h.day(0))
	payload := func(typ string) map[string]any {
		t.Helper()
		var raw []byte
		err := h.env.Deps.DB.InPlatformReadTx(context.Background(), func(tx pgxTx) error {
			return tx.QueryRow(context.Background(), `SELECT data FROM platform.outbox WHERE type = $1 AND tenant_id = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, typ, h.tid).Scan(&raw)
		})
		if err != nil {
			t.Fatalf("no %s event: %v", typ, err)
		}
		return decodeMap(t, raw)
	}
	a := payload("pulse.attribution.recorded")
	if a["order_id"] != o.ID.String() || a["model"] != "ref_code" || a["campaign_id"] == nil || a["ad_id"] == nil || a["weight"] != float64(1) {
		t.Fatalf("attribution.recorded: %v", a)
	}
	s := payload("pulse.ad_spend.synced")
	if s["ad_account_id"] != acct.ID.String() || s["spend_minor"] != float64(40000) || s["currency"] != "BDT" || s["from"] == nil || s["to"] != h.day(0) {
		t.Fatalf("ad_spend.synced: %v", s)
	}
	p := payload("pulse.profit.recomputed")
	for _, k := range []string{"date", "revenue_minor", "cogs_minor", "delivery_minor", "refusal_loss_minor", "ad_spend_minor", "net_profit_minor", "currency"} {
		if _, ok := p[k]; !ok {
			t.Errorf("profit.recomputed misses %s: %v", k, p)
		}
	}
	// a re-flush with nothing changed publishes nothing
	n := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.profit.recomputed'`)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(5), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if m := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.profit.recomputed'`); m != n {
		t.Fatalf("unchanged KPI days were republished: %d → %d", n, m)
	}
}

// Order events in a foreign currency are converted with fx_rates; without a rate the event is retried, not guessed.
func TestForeignCurrencyOrders(t *testing.T) {
	h := newHarness(t)
	h.setSettings(map[string]any{"fx_rates": map[string]any{"USD": "100"}})
	o := newOrder(h.at(3, 0), 1000, 0, 300) // $10.00 total, $3.00 cost
	h.status(o, "created", o.CreatedAt, map[string]any{"currency": "USD"})
	conf := o.CreatedAt.Add(time.Minute)
	o.ConfirmedAt = &conf
	h.status(o, "pending_verification", conf, map[string]any{"currency": "USD"})
	h.status(o, "dispatched", conf.Add(time.Hour), map[string]any{"currency": "USD", "dispatched_at": conf.Add(time.Hour)})
	h.status(o, "delivered", conf.Add(24*time.Hour), map[string]any{"currency": "USD", "delivered_at": conf.Add(24 * time.Hour), "cod_collected_minor": 1000})
	e := h.econ(o)
	if e.RevenueExVATMinor != 100000 || e.COGSMinor != 30000 {
		t.Fatalf("converted economics: %+v", e)
	}
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	hc := h.pulseModule().(module.HealthChecker).Health(context.Background())
	if hc.Status != module.HealthOK || hc.Details["db"] != "ok" || hc.Details["integrations_mode"] != "simulator" {
		t.Fatalf("health: %+v", hc)
	}
}

// An operator can only be stopped by the JSON Schema in the ops console. The one cross-field rule it cannot express
// (lookback <= backfill) must not make every pulse handler of the workspace fail: it is clamped on read.
func TestOperatorEditedSettingsNeverBreakHandlers(t *testing.T) {
	h := newHarness(t)
	h.setSettings(map[string]any{"ads_lookback_days": 30, "ads_backfill_days": 10}) // bypasses the tenant API on purpose
	o := newOrder(h.at(3, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	if e := h.econ(o); e.Status != "delivered" {
		t.Fatalf("handlers failed under operator-edited settings: %+v", e)
	}
	if rec := h.get("/overview"); rec.Code != 200 {
		t.Fatalf("overview: %d %s", rec.Code, rec.Body.String())
	}
	// the tenant API still refuses the combination before storing it
	if rec := h.call("PUT", "/settings", map[string]any{"ads_lookback_days": 25, "ads_backfill_days": 5}); rec.Code != 400 && rec.Code != 422 {
		t.Fatalf("PUT accepted lookback > backfill: %d", rec.Code)
	}
}
