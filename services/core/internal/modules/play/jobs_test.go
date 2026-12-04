package play_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// action runs a manifest action the way the ops console does (validation, confirmation, audit).
func (h *harness) action(key string, input any, confirm bool) (any, error) {
	h.t.Helper()
	raw, _ := json.Marshal(input)
	tid := h.env.Tenant
	return h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: key, TenantID: &tid, Input: raw, Confirm: confirm,
		Actor: audit.Actor{Type: audit.ActorPlatformAdmin, ID: "ops", Name: "ops"}}, h.env.Deps.Audit)
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTickEndsCampaignsAtTheirDeadline(t *testing.T) {
	h := setup(t)
	now := h.env.Clock.Now()
	c := h.liveCampaign(map[string]any{"ends_at": now.Add(2 * time.Hour).Format(time.RFC3339)}, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	h.mustPlay(l.Token)

	// nothing is due yet
	h.env.RunJobs(t, play.JobTick)
	if got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200); got.Status != "active" {
		t.Fatalf("ended early: %+v", got)
	}
	h.advance(3 * time.Hour)
	// the window has closed: unplayable immediately, the status catches up when the tick runs
	if got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200); got.Status != "active" || got.Phase != "ended" {
		t.Fatalf("before the tick: %+v", got)
	}
	h.env.RunJobs(t, play.JobTick)
	got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200)
	if got.Status != "ended" || got.EndedAt == nil {
		t.Fatalf("after the tick: %+v", got)
	}
	h.env.Drain(t)
	ended := h.eventsOf(play.EventCampaignEnded)
	if len(ended) != 1 || ended[0]["campaign_id"] != c.ID.String() || ended[0]["plays_count"] != float64(1) || ended[0]["awards_count"] != float64(1) || ended[0]["spent_minor"] != float64(5000) {
		t.Fatalf("ended event: %v", ended)
	}
	h.env.RunJobs(t, play.JobTick) // idempotent
	if n := h.eventCount(play.EventCampaignEnded); n != 1 {
		t.Fatalf("ended announced %d times", n)
	}
}

func TestTickOpensScheduledCampaigns(t *testing.T) {
	h := setup(t)
	start := h.env.Clock.Now().Add(90 * time.Minute)
	c := h.campaign(map[string]any{"starts_at": start.Format(time.RFC3339)}, amountOff("৳50 off", 5000, 1))
	h.activate(c.ID)
	h.env.RunJobs(t, play.JobTick)
	if n := h.eventCount(play.EventCampaignStarted); n != 0 {
		t.Fatalf("started before the window: %d", n)
	}
	h.advance(2 * time.Hour)
	h.env.RunJobs(t, play.JobTick)
	got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200)
	if got.StartedAt == nil || got.Status != "active" || got.Phase != "live" {
		t.Fatalf("opened: %+v", got)
	}
	if n := h.eventCount(play.EventCampaignStarted); n != 1 {
		t.Fatalf("started events: %d", n)
	}
	h.env.RunJobs(t, play.JobTick)
	if n := h.eventCount(play.EventCampaignStarted); n != 1 {
		t.Fatalf("started announced %d times", n)
	}
	// a paused campaign whose deadline passes is ended too, without a "started" it never had
	p := h.campaign(map[string]any{"ends_at": h.env.Clock.Now().Add(time.Hour).Format(time.RFC3339)}, amountOff("৳50 off", 5000, 1))
	h.activate(p.ID)
	api[campaignView](h, "POST", "/campaigns/"+p.ID.String()+"/pause", nil, 200)
	h.advance(2 * time.Hour)
	h.env.RunJobs(t, play.JobTick)
	if got := api[campaignView](h, "GET", "/campaigns/"+p.ID.String(), nil, 200); got.Status != "ended" {
		t.Fatalf("paused campaign past its deadline: %+v", got)
	}
}

func TestTickAnnouncesExpiredVouchersOnceAndKeepsTheChainAlive(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	var codes []string
	for i := 0; i < 3; i++ {
		r := h.mustPlay(h.link(c.ID, h.person("P"+string(rune('A'+i))).ID).Token)
		codes = append(codes, *r.VoucherCode)
	}
	// one is redeemed, one voided: neither expires
	if err := h.vouchers().Redeem(context.Background(), h.env.Tenant, codes[0], ids.New()); err != nil {
		t.Fatal(err)
	}
	vs := api[page[play.Voucher]](h, "GET", "/vouchers?code="+codes[1], nil, 200).Data
	api[play.Voucher](h, "POST", "/vouchers/"+vs[0].ID.String()+"/void", nil, 200)

	h.env.RunJobs(t, play.JobTick)
	if n := h.eventCount(play.EventVoucherExpired); n != 0 {
		t.Fatalf("expired before their time: %d", n)
	}
	for hour := 0; hour < 24*15; hour += 12 { // the hourly chain keeps rescheduling itself while vouchers are outstanding
		h.advance(12 * time.Hour)
		h.env.RunJobs(t, play.JobTick)
	}
	h.env.Drain(t)
	exp := h.eventsOf(play.EventVoucherExpired)
	if len(exp) != 1 || exp[0]["campaign_id"] != c.ID.String() {
		t.Fatalf("expired events: %v", exp)
	}
	h.advance(48 * time.Hour)
	h.env.RunJobs(t, play.JobTick)
	if n := h.eventCount(play.EventVoucherExpired); n != 1 {
		t.Fatalf("announced twice: %d", n)
	}
	if st := h.stats(c); st.Vouchers.Expired != 1 || st.Vouchers.Redeemed != 1 || st.Vouchers.Voided != 1 || st.Vouchers.Active != 0 || st.Vouchers.Issued != 3 {
		t.Fatalf("voucher stats: %+v", st.Vouchers)
	}
}

func TestExpireVouchersAction(t *testing.T) {
	h := setup(t)
	a := h.liveCampaign(map[string]any{"name": "A"}, amountOff("৳50 off", 5000, 1))
	b := h.liveCampaign(map[string]any{"name": "B"}, amountOff("৳50 off", 5000, 1))
	for i, c := range []campaignView{a, a, b} {
		h.mustPlay(h.link(c.ID, h.person("P"+string(rune('A'+i))).ID).Token)
	}
	h.advance(15 * 24 * time.Hour)

	res, err := h.action(play.ActionExpire, map[string]any{"dry_run": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if m := asMap(t, res); m["expired"] != float64(3) || m["dry_run"] != true {
		t.Fatalf("dry run: %v", m)
	}
	if n := h.eventCount(play.EventVoucherExpired); n != 0 {
		t.Fatalf("dry run announced %d", n)
	}
	res, err = h.action(play.ActionExpire, map[string]any{"campaign_id": a.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if m := asMap(t, res); m["expired"] != float64(2) || len(m["voucher_ids"].([]any)) != 2 {
		t.Fatalf("campaign A: %v", m)
	}
	res, _ = h.action(play.ActionExpire, map[string]any{}, false)
	if m := asMap(t, res); m["expired"] != float64(1) {
		t.Fatalf("the rest: %v", m)
	}
	res, _ = h.action(play.ActionExpire, nil, false)
	if m := asMap(t, res); m["expired"] != float64(0) {
		t.Fatalf("again: %v", m)
	}
	if n := h.eventCount(play.EventVoucherExpired); n != 3 {
		t.Fatalf("expired events: %d", n)
	}
	// schema validation
	if _, err := h.action(play.ActionExpire, map[string]any{"campaign_id": "nope"}, false); err == nil {
		t.Fatal("bad campaign id accepted")
	}
	if _, err := h.action(play.ActionExpire, map[string]any{"surprise": 1}, false); err == nil {
		t.Fatal("unknown input accepted")
	}
}

func TestPauseAllCampaignsAction(t *testing.T) {
	h := setup(t)
	a, b := h.liveCampaign(map[string]any{"name": "A"}), h.liveCampaign(map[string]any{"name": "B"})
	draft := h.campaign(map[string]any{"name": "C"})
	ended := h.liveCampaign(map[string]any{"name": "D"})
	api[campaignView](h, "POST", "/campaigns/"+ended.ID.String()+"/end", nil, 200)
	w := h.win(amountOff("৳50 off", 5000, 1))

	if _, err := h.action(play.ActionPauseAll, nil, false); !apperr.HasCode(err, "confirmation_required") {
		t.Fatalf("dangerous action without confirm: %v", err)
	}
	res, err := h.action(play.ActionPauseAll, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if m := asMap(t, res); m["paused"] != float64(3) { // A, B and the winner's campaign
		t.Fatalf("paused: %v", m)
	}
	for _, c := range []campaignView{a, b, w.Campaign} {
		if got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200); got.Status != "paused" {
			t.Fatalf("%s: %s", c.Name, got.Status)
		}
	}
	if got := api[campaignView](h, "GET", "/campaigns/"+draft.ID.String(), nil, 200); got.Status != "draft" {
		t.Fatalf("draft touched: %s", got.Status)
	}
	if got := api[campaignView](h, "GET", "/campaigns/"+ended.ID.String(), nil, 200); got.Status != "ended" {
		t.Fatalf("ended touched: %s", got.Status)
	}
	// customers see "inactive", but the vouchers they already hold keep working
	if _, err := check(h, w.Code, &w.Contact.ID, 100000); err != nil {
		t.Fatalf("voucher after pause-all: %v", err)
	}
	// and the action is audited by the platform
	if res, _ := h.action(play.ActionPauseAll, nil, true); asMap(t, res)["paused"] != float64(0) {
		t.Fatal("second run paused something")
	}
}

func TestSimulateDistributionAction(t *testing.T) {
	h := setup(t)
	c := h.campaign(nil)
	res, err := h.action(play.ActionSimulation, map[string]any{"campaign_id": c.ID, "n": 40000}, false)
	if err != nil {
		t.Fatal(err)
	}
	var sim play.SimResult
	b, _ := json.Marshal(res)
	if err := json.Unmarshal(b, &sim); err != nil {
		t.Fatal(err)
	}
	if sim.N != 40000 || !sim.Fair || len(sim.Rows) != 4 || sim.RespectLimits || sim.NoPrize != 0 {
		t.Fatalf("simulation: %+v", sim)
	}
	byLabel := map[string]play.SimRow{}
	for _, r := range sim.Rows {
		byLabel[r.Label] = r
	}
	if r := byLabel["10% off"]; r.ConfiguredBP != 3000 || r.Weight != 30 || !r.WithinTolerance || r.Wins < 11000 || r.Wins > 13000 {
		t.Fatalf("10%% row: %+v", r)
	}
	// nothing was written: counters and plays are untouched
	if cv := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200); cv.PlaysCount != 0 || cv.SpentMinor != 0 {
		t.Fatalf("simulation wrote: %+v", cv)
	}
	if ps := h.prizesOf(c); ps[0].AwardedCount != 0 {
		t.Fatalf("prize counters moved: %+v", ps[0])
	}
	// default n, limits mode: a small budget shifts the mix toward free prizes and a stocked prize runs out
	c2 := h.campaign(map[string]any{"budget_minor": 100000}, prizeSpec{"label": "Rare", "type": "amount_off", "value": 10000, "weight": 50, "max_awards": 4}, nothing(50))
	res, err = h.action(play.ActionSimulation, map[string]any{"campaign_id": c2.ID, "respect_limits": true, "n": 2000}, false)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(res)
	sim = play.SimResult{}
	_ = json.Unmarshal(b, &sim)
	var rare play.SimRow
	for _, r := range sim.Rows {
		if r.Label == "Rare" {
			rare = r
		}
	}
	if !sim.RespectLimits || rare.Wins != 4 || sim.NoPrize != 0 {
		t.Fatalf("limits mode: rare=%+v sim=%+v", rare, sim)
	}
	// validation
	for name, in := range map[string]any{
		"unknown campaign": map[string]any{"campaign_id": ids.New()},
		"n too big":        map[string]any{"campaign_id": c.ID, "n": 1_000_001},
		"n zero":           map[string]any{"campaign_id": c.ID, "n": 0},
		"missing campaign": map[string]any{"n": 10},
		"not a uuid":       map[string]any{"campaign_id": "x"},
	} {
		if _, err := h.action(play.ActionSimulation, in, false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if res, err := h.action(play.ActionSimulation, map[string]any{"campaign_id": c.ID}, false); err != nil || asMap(t, res)["n"] != float64(10000) {
		t.Fatalf("default n: %v %v", res, err)
	}
}

func TestActionsAreTenantScoped(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil)
	other := testkit.NewTenant(t, h.env.DB)
	raw, _ := json.Marshal(map[string]any{"campaign_id": c.ID, "n": 10})
	_, err := h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: play.ActionSimulation, TenantID: &other, Input: raw,
		Actor: audit.Actor{Type: audit.ActorPlatformAdmin, ID: "ops"}}, h.env.Deps.Audit)
	if err == nil {
		t.Fatal("simulated another tenant's campaign")
	}
	if _, err := h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: play.ActionPauseAll, Confirm: true,
		Actor: audit.Actor{Type: audit.ActorPlatformAdmin, ID: "ops"}}, h.env.Deps.Audit); err == nil {
		t.Fatal("a tenant action ran without a tenant")
	}
}

func TestHealth(t *testing.T) {
	h := setup(t)
	m, _ := h.env.Deps.Platform.Registry.Get("play")
	hc, ok := m.(module.HealthChecker)
	if !ok {
		t.Fatal("play is not a HealthChecker")
	}
	got := hc.Health(context.Background())
	if got.Status != module.HealthOK || got.Details["db"] != "ok" || got.Details["vouchers"] != true || got.Details["contacts"] != true {
		t.Fatalf("health: %+v", got)
	}
	caps := module.CapabilitiesOf(m)
	if !caps.Router || !caps.PublicRouter || !caps.Subscriber || !caps.ActionRunner || !caps.HealthChecker || !caps.Seeder || !caps.Migrations {
		t.Fatalf("capabilities: %+v", caps)
	}
	// without crm the module reports degraded, not down: staff can still run campaigns
	env := testkit.New(t, play.New())
	m2, _ := env.Deps.Platform.Registry.Get("play")
	if got := m2.(module.HealthChecker).Health(context.Background()); got.Status != module.HealthDegraded || got.Details["contacts"] != false {
		t.Fatalf("health without crm: %+v", got)
	}
}

// Regression (UI review 2026-12-01): the simulation was only an ops action; the console now has a tenant
// read route with the same engine.
func TestSimulateTenantRoute(t *testing.T) {
	h := setup(t)
	c := h.campaign(nil)
	viewer := h.env.Token(t, "viewer")
	rec := h.do("POST", "/v1/play/campaigns/"+c.ID.String()+"/simulate", viewer, map[string]any{"n": 20000})
	testkit.Status(t, rec, 200)
	sim := testkit.JSON[play.SimResult](t, rec)
	if sim.N != 20000 || !sim.Fair || len(sim.Rows) != 4 || sim.CampaignID != c.ID {
		t.Fatalf("simulation: %+v", sim)
	}
	if rec := h.do("POST", "/v1/play/campaigns/"+c.ID.String()+"/simulate", viewer, nil); rec.Code != 200 {
		t.Fatalf("default n: %d %s", rec.Code, rec.Body)
	}
	h.problem("POST", "/v1/play/campaigns/"+c.ID.String()+"/simulate", viewer, map[string]any{"n": 1_000_000}, 400, "validation_failed")
	if cv := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200); cv.PlaysCount != 0 {
		t.Fatalf("simulation wrote: %+v", cv)
	}
}
