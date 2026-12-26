package pulse_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

type accountResp struct {
	ID            uuid.UUID `json:"id"`
	ExternalID    string    `json:"external_id"`
	Status        string    `json:"status"`
	Currency      string    `json:"currency"`
	LastError     *string   `json:"last_error"`
	SyncedThrough *string   `json:"synced_through"`
}

type syncResp struct {
	Status         string `json:"status"`
	Rows           int    `json:"rows"`
	Campaigns      int    `json:"campaigns"`
	Ads            int    `json:"ads"`
	SpendMinor     int64  `json:"spend_minor"`
	SpendBaseMinor int64  `json:"spend_base_minor"`
	Currency       string `json:"currency"`
	Error          string `json:"error"`
	From           string `json:"from"`
	To             string `json:"to"`
}

func (h *harness) connect(ext string) accountResp {
	h.t.Helper()
	return testkit.StatusJSON[accountResp](h.t, h.call("POST", "/ad-accounts", map[string]any{"external_id": ext, "name": "Test " + ext}), 201)
}

func (h *harness) syncNow(a accountResp) syncResp {
	h.t.Helper()
	return testkit.StatusJSON[syncResp](h.t, h.call("POST", "/ad-accounts/"+a.ID.String()+"/sync", nil), 200)
}

func row(date, campaign, ad string, spend int64) ads.SpendRow {
	return ads.SpendRow{Date: date, CampaignID: campaign, CampaignName: "Campaign " + campaign, AdSetID: campaign + "-set", AdID: ad, AdName: "Ad " + ad,
		SpendMinor: spend, Currency: "BDT", Impressions: spend / 10, Clicks: spend / 1000, Messages: spend / 10000}
}

type campaignsResp struct {
	Data []struct {
		ID                    uuid.UUID `json:"id"`
		ExternalID            string    `json:"external_id"`
		SpendMinor            int64     `json:"spend_minor"`
		Conversations         int       `json:"conversations"`
		Orders                int       `json:"orders"`
		Delivered             int       `json:"delivered"`
		Refused               int       `json:"refused"`
		Cancelled             int       `json:"cancelled"`
		InFlight              int       `json:"in_flight"`
		RevenueBookedMinor    int64     `json:"revenue_booked_minor"`
		RevenueDeliveredMinor int64     `json:"revenue_delivered_minor"`
		ROAS                  float64   `json:"roas"`
		TrueROAS              float64   `json:"true_roas"`
		CPAMinor              int64     `json:"cpa_minor"`
		TrueCPAMinor          int64     `json:"true_cpa_minor"`
		UnallocatedSpendMinor int64     `json:"unallocated_spend_minor"`
		NetProfitMinor        *int64    `json:"net_profit_minor"`
	} `json:"data"`
	Organic struct {
		Orders    int `json:"orders"`
		Delivered int `json:"delivered"`
	} `json:"organic"`
	Unmatched int `json:"unmatched_orders"`
}

func (h *harness) campaigns(from, to string) campaignsResp {
	h.t.Helper()
	return testkit.StatusJSON[campaignsResp](h.t, h.get("/campaigns?from="+from+"&to="+to), 200)
}

// Spend of a campaign-day is split evenly over its live orders (earlier orders take the extra paisa); orders that
// were cancelled or never attributed carry nothing; spend on a day without orders is reported as unallocated.
// Orders that arrived before the ads were synced are resolved and allocated when the spend lands.
func TestAdCostAllocation(t *testing.T) {
	h := newHarness(t)
	d, d1 := h.day(3), h.day(2)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{
		row(d, "camp-1", "ad-1", 30000), row(d, "camp-1", "ad-2", 20000), // 50000 on day D
		row(d1, "camp-1", "ad-1", 10000), // 10000 on a day without orders
		row(d, "camp-2", "ad-9", 7000),   // another campaign, no orders
	})
	var os []*order
	for i := 0; i < 3; i++ { // placed before any spend is known
		o := newOrder(h.at(3, i*10), 120000, 10000, 40000)
		o.AdRef = "ad-1"
		h.place(o)
		os = append(os, o)
	}
	cancelled := newOrder(h.at(3, 40), 120000, 10000, 40000)
	cancelled.AdRef = "ad-1"
	h.place(cancelled)
	h.status(cancelled, "cancelled", h.at(3, 50), nil)
	organic := newOrder(h.at(3, 45), 100000, 0, 30000)
	h.place(organic)
	for _, o := range os {
		h.deliver(o, 7000)
	}
	// before the sync the attribution exists but cannot be resolved to a campaign
	if c := h.campaigns(d, d); c.Unmatched != 4 {
		t.Fatalf("before sync: %d unmatched orders, want 4", c.Unmatched)
	}
	if e := h.econ(os[0]); e.AdCostAllocatedMinor != 0 || e.Attribution == nil || e.Attribution.Model != "ref_code" || e.Attribution.CampaignID != nil {
		t.Fatalf("before sync: %+v", e)
	}

	res := h.syncNow(acct)
	if res.Status != "ok" || res.Rows != 4 || res.Campaigns < 2 || res.SpendBaseMinor != 67000 {
		t.Fatalf("sync result: %+v", res)
	}
	want := []int64{16667, 16667, 16666} // 50000 ÷ 3, earliest orders first
	var sum int64
	for i, o := range os {
		e := h.econ(o)
		if e.AdCostAllocatedMinor != want[i] {
			t.Fatalf("order %d allocated %d, want %d", i, e.AdCostAllocatedMinor, want[i])
		}
		// 110000 revenue − 40000 cogs − 7000 courier − 1200 cod − 2000 packaging − ad share
		if wantNP := 59800 - want[i]; e.NetProfitMinor != wantNP {
			t.Fatalf("order %d net profit %d, want %d", i, e.NetProfitMinor, wantNP)
		}
		if e.Attribution == nil || e.Attribution.CampaignID == nil || e.Attribution.CampaignName != "Campaign camp-1" {
			t.Fatalf("order %d attribution not resolved: %+v", i, e.Attribution)
		}
		sum += e.AdCostAllocatedMinor
	}
	if sum != 50000 {
		t.Fatalf("allocated %d of 50000", sum)
	}
	if e := h.econ(cancelled); e.AdCostAllocatedMinor != 0 {
		t.Fatalf("cancelled order carries ad cost: %+v", e)
	}
	if e := h.econ(organic); e.AdCostAllocatedMinor != 0 || e.Attribution != nil {
		t.Fatalf("organic order: %+v", e)
	}

	c := h.campaigns(d, d1)
	if len(c.Data) != 2 {
		t.Fatalf("campaigns: %+v", c.Data)
	}
	c1 := c.Data[0] // sorted by spend: camp-1 (60000) before camp-2 (7000)
	if c1.ExternalID != "camp-1" || c1.SpendMinor != 60000 || c1.Orders != 3 || c1.Delivered != 3 || c1.Cancelled != 1 || c1.InFlight != 0 {
		t.Fatalf("camp-1: %+v", c1)
	}
	// booked revenue = 3 × 110000; true ROAS counts delivered only (all three): same here
	if c1.RevenueBookedMinor != 330000 || c1.RevenueDeliveredMinor != 330000 || c1.ROAS != 5.5 || c1.TrueROAS != 5.5 {
		t.Fatalf("camp-1 revenue / roas: %+v", c1)
	}
	if c1.CPAMinor != 20000 || c1.TrueCPAMinor != 20000 || c1.UnallocatedSpendMinor != 10000 {
		t.Fatalf("camp-1 cpa / unallocated: %+v", c1)
	}
	// profit of the campaign = Σ order profit before ad cost (3 × 59800) − all spend (60000)
	if c1.NetProfitMinor == nil || *c1.NetProfitMinor != 3*59800-60000 {
		t.Fatalf("camp-1 net profit: %v", c1.NetProfitMinor)
	}
	if c.Data[1].ExternalID != "camp-2" || c.Data[1].SpendMinor != 7000 || c.Data[1].Orders != 0 || c.Data[1].UnallocatedSpendMinor != 7000 {
		t.Fatalf("camp-2: %+v", c.Data[1])
	}
	if c.Organic.Orders != 1 {
		t.Fatalf("organic: %+v", c.Organic)
	}

	// KPI invariant: net realised profit of the period = Σ order profit + spend nobody could be charged with
	ov := h.overview(d, h.day(0))
	var orderNP int64
	for _, o := range append(os, organic) {
		orderNP += h.econ(o).NetProfitMinor
	}
	if ov.Totals.AdSpendMinor != 67000 {
		t.Fatalf("overview spend %d", ov.Totals.AdSpendMinor)
	}
	// organic order never shipped (profit 0 so far); unallocated = 67000 − 50000
	if want := orderNP - (67000 - 50000); ov.Totals.Profit.NetProfitMinor != want {
		t.Fatalf("overview net profit %d, want Σ orders %d − unallocated 17000 = %d", ov.Totals.Profit.NetProfitMinor, orderNP, want)
	}
}

// A new order on a day with spend re-splits the day for everyone; cancelling gives the share back.
func TestAllocationRebalancesOnNewAndCancelledOrders(t *testing.T) {
	h := newHarness(t)
	d := h.day(2)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d, "camp-1", "ad-1", 90000)})
	h.syncNow(acct)
	mk := func(minutes int) *order {
		o := newOrder(h.at(2, minutes), 100000, 0, 30000)
		o.AdRef = "ad-1"
		h.place(o)
		return o
	}
	a, b := mk(0), mk(10)
	if ea, eb := h.econ(a), h.econ(b); ea.AdCostAllocatedMinor != 45000 || eb.AdCostAllocatedMinor != 45000 {
		t.Fatalf("two orders: %d / %d", ea.AdCostAllocatedMinor, eb.AdCostAllocatedMinor)
	}
	c := mk(20)
	for _, o := range []*order{a, b, c} {
		if e := h.econ(o); e.AdCostAllocatedMinor != 30000 {
			t.Fatalf("three orders: %+v", e)
		}
	}
	h.status(b, "cancelled", h.at(2, 30), nil)
	if ea, eb, ec := h.econ(a), h.econ(b), h.econ(c); ea.AdCostAllocatedMinor != 45000 || eb.AdCostAllocatedMinor != 0 || ec.AdCostAllocatedMinor != 45000 {
		t.Fatalf("after cancel: %d / %d / %d", ea.AdCostAllocatedMinor, eb.AdCostAllocatedMinor, ec.AdCostAllocatedMinor)
	}
}

// Meta restates recent spend: rows it no longer reports disappear, changed rows are overwritten, and the orders'
// shares follow. The sync re-reads the lookback window.
func TestRestatedSpendReplacesAndRemoves(t *testing.T) {
	h := newHarness(t)
	d := h.day(1)
	acct := h.connect("act_test")
	sim := h.simulator()
	sim.SetSpend("act_test", []ads.SpendRow{row(d, "camp-1", "ad-1", 40000), row(d, "camp-1", "ad-2", 20000)})
	o := newOrder(h.at(1, 0), 100000, 0, 30000)
	o.AdRef = "ad-1"
	h.place(o)
	if r := h.syncNow(acct); r.Rows != 2 {
		t.Fatalf("first sync: %+v", r)
	}
	if e := h.econ(o); e.AdCostAllocatedMinor != 60000 {
		t.Fatalf("allocated %d, want 60000", e.AdCostAllocatedMinor)
	}
	sim.SetSpend("act_test", []ads.SpendRow{row(d, "camp-1", "ad-1", 35000)}) // ad-2 restated away, ad-1 corrected
	if r := h.syncNow(acct); r.Rows != 1 || r.SpendBaseMinor != 35000 {
		t.Fatalf("second sync: %+v", r)
	}
	if e := h.econ(o); e.AdCostAllocatedMinor != 35000 {
		t.Fatalf("after restatement allocated %d, want 35000", e.AdCostAllocatedMinor)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 1 {
		t.Fatalf("%d spend rows, want 1", n)
	}
	if ov := h.overview(d, d); ov.Totals.AdSpendMinor != 35000 {
		t.Fatalf("KPI spend %d, want 35000 (the day was marked dirty)", ov.Totals.AdSpendMinor)
	}
}

// A USD ad account is converted with the fx_rates setting; without a rate the sync fails with a clear error and
// stores nothing.
func TestForeignCurrencySpend(t *testing.T) {
	h := newHarness(t)
	d := h.day(1)
	acct := h.connect("act_usd")
	usd := row(d, "camp-u", "ad-u", 2550) // $25.50
	usd.Currency = "USD"
	h.simulator().SetSpend("act_usd", []ads.SpendRow{usd})
	r := h.syncNow(acct)
	if r.Status != "failed" || r.Error == "" {
		t.Fatalf("expected a failed sync without an fx rate: %+v", r)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 0 {
		t.Fatalf("failed sync stored %d rows", n)
	}
	h.setSettings(map[string]any{"fx_rates": map[string]any{"USD": "122.50"}})
	r = h.syncNow(acct)
	if r.Status != "ok" || r.SpendMinor != 2550 || r.SpendBaseMinor != 312375 || r.Currency != "USD" { // 25.50 × 122.50 = ৳3,123.75
		t.Fatalf("converted sync: %+v", r)
	}
	if ov := h.overview(d, d); ov.Totals.AdSpendMinor != 312375 {
		t.Fatalf("KPI spend %d, want 312375", ov.Totals.AdSpendMinor)
	}
}

// Provider failures are recorded on the account and in the run log, never leak the token, and heal on the next sync.
func TestSyncFailureIsRecordedAndHeals(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	sim := h.simulator()
	sim.FailWith("spend", errors.New("graph said no for token EAAB-SECRET-TOKEN-1234"))
	h.setSettings(map[string]any{"meta_ads_access_token": "EAAB-SECRET-TOKEN-1234"})
	r := h.syncNow(acct)
	if r.Status != "failed" || r.Error == "" {
		t.Fatalf("expected failure: %+v", r)
	}
	if contains(r.Error, "EAAB-SECRET-TOKEN-1234") {
		t.Fatalf("token leaked in %q", r.Error)
	}
	accts := testkit.StatusJSON[struct {
		Data []accountResp `json:"data"`
	}](t, h.get("/ad-accounts"), 200).Data
	if len(accts) != 1 || accts[0].Status != "error" || accts[0].LastError == nil || contains(*accts[0].LastError, "SECRET") {
		t.Fatalf("account after failure: %+v", accts)
	}
	runs := testkit.StatusJSON[struct {
		Data []struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"data"`
	}](t, h.get("/sync-runs"), 200).Data
	if len(runs) != 1 || runs[0].Status != "failed" {
		t.Fatalf("sync runs: %+v", runs)
	}
	sim.FailWith("spend", nil)
	if r := h.syncNow(acct); r.Status != "ok" {
		t.Fatalf("sync did not heal: %+v", r)
	}
	accts = testkit.StatusJSON[struct {
		Data []accountResp `json:"data"`
	}](t, h.get("/ad-accounts"), 200).Data
	if accts[0].Status != "active" || accts[0].LastError != nil || accts[0].SyncedThrough == nil || *accts[0].SyncedThrough != h.day(0) {
		t.Fatalf("account after heal: %+v", accts[0])
	}
}

func contains(s, sub string) bool { return len(sub) > 0 && len(s) >= len(sub) && indexOf(s, sub) >= 0 }

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// Connecting stores the id (and write-only token) in the tenant's settings, queues the first sync, and is idempotent;
// disconnecting keeps history but stops syncing.
func TestConnectAndDisconnectAccount(t *testing.T) {
	h := newHarness(t)
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(1), "camp-1", "ad-1", 5000)})
	a := testkit.StatusJSON[accountResp](t, h.call("POST", "/ad-accounts", map[string]any{"external_id": "act_test", "name": "Main", "access_token": "tok-123456789"}), 201)
	if a.Status != "active" || a.ExternalID != "act_test" {
		t.Fatalf("connected: %+v", a)
	}
	again := testkit.StatusJSON[accountResp](t, h.call("POST", "/ad-accounts", map[string]any{"external_id": "act_test", "name": "Main renamed"}), 201)
	if again.ID != a.ID {
		t.Fatalf("connect is not idempotent: %v vs %v", again.ID, a.ID)
	}
	st := testkit.StatusJSON[struct {
		Settings   map[string]any  `json:"settings"`
		SecretsSet map[string]bool `json:"secrets_set"`
	}](t, h.get("/settings"), 200)
	if ids, _ := st.Settings["ad_account_ids"].([]any); len(ids) != 1 || ids[0] != "act_test" {
		t.Fatalf("ad_account_ids: %v", st.Settings["ad_account_ids"])
	}
	if tok, _ := st.Settings["meta_ads_access_token"].(string); tok == "tok-123456789" || tok == "" || !st.SecretsSet["meta_ads_access_token"] {
		t.Fatalf("token must be masked but flagged as set: %q", tok)
	}
	if n := h.env.RunJobs(t, "pulse.ads_sync"); n == 0 {
		t.Fatalf("connecting must queue the first sync")
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 1 {
		t.Fatalf("first sync stored %d rows", n)
	}
	if rec := h.call("POST", "/ad-accounts", map[string]any{"external_id": "bad id!"}); rec.Code != 400 {
		t.Fatalf("invalid account id accepted: %d", rec.Code)
	}
	del := testkit.StatusJSON[accountResp](t, h.call("DELETE", "/ad-accounts/"+a.ID.String(), nil), 200)
	if del.Status != "paused" {
		t.Fatalf("disconnected: %+v", del)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 1 {
		t.Fatalf("history deleted on disconnect")
	}
	st = testkit.StatusJSON[struct {
		Settings   map[string]any  `json:"settings"`
		SecretsSet map[string]bool `json:"secrets_set"`
	}](t, h.get("/settings"), 200)
	if ids, _ := st.Settings["ad_account_ids"].([]any); len(ids) != 0 {
		t.Fatalf("account still configured: %v", ids)
	}
}

// The sync chain: a scheduled run enqueues its successor first, so one failure never ends the chain; turning the
// flag off ends it quietly.
func TestScheduledSyncChain(t *testing.T) {
	h := newHarness(t)
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(0), "camp-1", "ad-1", 5000)})
	a := h.connect("act_test")
	h.env.RunJobs(t) // the connect job
	if got := h.sqlInt(`SELECT count(*) FROM platform.jobs WHERE kind = 'pulse.ads_sync' AND status = 'pending'`); got != 1 {
		t.Fatalf("%d pending ads_sync jobs, want exactly the next scheduled slot", got)
	}
	h.env.Clock.Advance(61 * time.Minute) // the interval slot is due
	h.simulator().FailWith("spend", errors.New("meta is down"))
	h.env.RunJobs(t, "pulse.ads_sync")
	if got := h.sqlInt(`SELECT count(*) FROM platform.jobs WHERE kind = 'pulse.ads_sync' AND status = 'pending'`); got != 1 {
		t.Fatalf("the chain broke after a failed sync: %d pending jobs", got)
	}
	_ = a
	h.simulator().FailWith("spend", nil)
	// flag off: the next run ends the chain without syncing
	must.NoErr(t, h.env.Deps.Flags.Set(context.Background(), &h.tid, "pulse.ads_sync", false, "test"))
	h.env.Clock.Advance(61 * time.Minute)
	h.env.RunJobs(t, "pulse.ads_sync")
	if got := h.sqlInt(`SELECT count(*) FROM platform.jobs WHERE kind = 'pulse.ads_sync' AND status = 'pending'`); got != 0 {
		t.Fatalf("chain should have ended with the flag off, %d pending", got)
	}
	if rec := h.call("POST", "/ad-accounts/"+a.ID.String()+"/sync", nil); rec.Code != 422 {
		t.Fatalf("manual sync with the flag off: %d %s", rec.Code, rec.Body.String())
	}
}

// The campaign drill-down: per-ad spend and order counts, a zero-filled daily series, and 404 for unknown ids.
func TestCampaignDetail(t *testing.T) {
	h := newHarness(t)
	d1, d2 := h.day(2), h.day(1)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d1, "camp-1", "ad-1", 30000), row(d1, "camp-1", "ad-2", 10000), row(d2, "camp-1", "ad-1", 20000)})
	h.syncNow(acct)
	for i := 0; i < 2; i++ {
		o := newOrder(h.at(2, i), 100000, 0, 30000)
		o.AdRef = "ad-1"
		h.place(o)
		h.deliver(o, 6000)
	}
	c := h.campaigns(h.day(5), h.day(0))
	if len(c.Data) != 1 {
		t.Fatalf("campaigns: %+v", c.Data)
	}
	d := testkit.StatusJSON[struct {
		Campaign struct {
			ExternalID string `json:"external_id"`
			SpendMinor int64  `json:"spend_minor"`
			Orders     int    `json:"orders"`
		} `json:"campaign"`
		Ads []struct {
			ExternalID string `json:"external_id"`
			SpendMinor int64  `json:"spend_minor"`
			Orders     int    `json:"orders"`
			Delivered  int    `json:"delivered"`
		} `json:"ads"`
		Daily []struct {
			Date       string `json:"date"`
			SpendMinor int64  `json:"spend_minor"`
			Orders     int    `json:"orders"`
		} `json:"daily"`
	}](t, h.get("/campaigns/"+c.Data[0].ID.String()+"?from="+h.day(3)+"&to="+h.day(0)), 200)
	if d.Campaign.ExternalID != "camp-1" || d.Campaign.SpendMinor != 60000 || d.Campaign.Orders != 2 {
		t.Fatalf("campaign: %+v", d.Campaign)
	}
	if len(d.Ads) != 2 || d.Ads[0].ExternalID != "ad-1" || d.Ads[0].SpendMinor != 50000 || d.Ads[0].Orders != 2 || d.Ads[0].Delivered != 2 ||
		d.Ads[1].ExternalID != "ad-2" || d.Ads[1].SpendMinor != 10000 || d.Ads[1].Orders != 0 {
		t.Fatalf("ads: %+v", d.Ads)
	}
	if len(d.Daily) != 4 || d.Daily[0].Date != h.day(3) || d.Daily[0].SpendMinor != 0 || d.Daily[1].Date != d1 || d.Daily[1].SpendMinor != 40000 ||
		d.Daily[1].Orders != 2 || d.Daily[2].SpendMinor != 20000 || d.Daily[2].Orders != 0 {
		t.Fatalf("daily: %+v", d.Daily)
	}
	// a campaign with nothing in the range still resolves (empty figures), an unknown id is 404
	if rec := h.get("/campaigns/" + c.Data[0].ID.String() + "?from=2026-01-01&to=2026-01-10"); rec.Code != 200 {
		t.Fatalf("empty range: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.get("/campaigns/" + uuid.NewString()); rec.Code != 404 {
		t.Fatalf("unknown campaign: %d", rec.Code)
	}
	if rec := h.get("/campaigns/not-a-uuid"); rec.Code != 400 && rec.Code != 404 {
		t.Fatalf("malformed id: %d", rec.Code)
	}
}
