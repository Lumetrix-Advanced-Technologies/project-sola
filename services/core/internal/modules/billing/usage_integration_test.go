package billing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// usageFake stands in for the modules that count (identity, sales, shield, closer): fixed counts per key, a key that
// fails, and the period it was asked for.
type usageFake struct {
	mu       sync.Mutex
	n        map[string]int64
	fail     map[string]bool
	from, to time.Time
}

func (f *usageFake) CountUsage(_ context.Context, _ uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.from, f.to = from, to
	if f.fail[key] {
		return 0, false, errors.New("counting module down")
	}
	v, ok := f.n[key]
	return v, ok, nil
}

type (
	workspaceCounter struct {
		*fakeWorkspace
		*usageFake
	}
	ordersCounter struct {
		contracts.Orders
		*usageFake
	}
	riskCounter struct {
		contracts.Risk
		*usageFake
	}
	messengerCounter struct {
		contracts.Messenger
		*usageFake
	}
	branchesCounter struct {
		contracts.Branches
		*usageFake
	}
	posDaysCounter struct {
		contracts.POSDays
		*usageFake
	}
)

func (h *harness) usageView(tid uuid.UUID) UsageView {
	h.t.Helper()
	rec := h.do("GET", "/v1/billing/usage", h.token(tid), nil)
	testkit.Status(h.t, rec, 200)
	return testkit.JSON[UsageView](h.t, rec)
}

func usageOf(v UsageView, key string) UsageItem {
	for _, it := range v.Items {
		if it.Key == key {
			return it
		}
	}
	return UsageItem{}
}

func (h *harness) notificationKinds(tid uuid.UUID) map[string]int {
	h.t.Helper()
	out := map[string]int{}
	for _, n := range h.view(tid).Notifications {
		out[n.Kind]++
	}
	return out
}

// Usage counters with warn-first limits (P2-14, D-1059; review 2026-12-11 reported gap: limits were published but
// nothing counted them). Billing asks the modules that own the data for the month's counts (seats now), rates them
// against the plan's limits, shows them, and tells the owner once per limit, level and month — never refusing anything.
func TestUsageCountersWarnFirst(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	// no counting module running: every count is unknown, never a guess (and nothing is notified)
	v := h.usageView(bd)
	if v.Enforced || v.Plan != "growth" || len(v.Items) != 6 || usageOf(v, LimitSeats).State != UsageUnknown ||
		usageOf(v, LimitOrdersPerMonth).State != UsageUnknown || usageOf(v, LimitShieldChecks).Limit == nil ||
		usageOf(v, LimitLocations).State != UsageUnknown || usageOf(v, LimitLocations).Period != "now" ||
		usageOf(v, LimitPOSOutlets).State != UsageUnknown || usageOf(v, LimitPOSOutlets).Period != "now" || usageOf(v, LimitPOSOutlets).Label != "POS outlets" {
		t.Fatalf("usage without counters %+v", v)
	}

	f := &usageFake{n: map[string]int64{LimitSeats: 1, LimitOrdersPerMonth: 60, LimitAIConversations: 85, LimitShieldChecks: 10, LimitLocations: 2,
		LimitPOSOutlets: 3}, fail: map[string]bool{}}
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, workspaceCounter{h.ws, f})
	ports.Replace[contracts.Orders](h.env.Deps.Ports, ordersCounter{usageFake: f})
	ports.Replace[contracts.Risk](h.env.Deps.Ports, riskCounter{usageFake: f})
	ports.Replace[contracts.Messenger](h.env.Deps.Ports, messengerCounter{usageFake: f})
	ports.Replace[contracts.Branches](h.env.Deps.Ports, branchesCounter{usageFake: f})
	ports.Replace[contracts.POSDays](h.env.Deps.Ports, posDaysCounter{usageFake: f})

	// the trial plan (growth): orders are unlimited (counted all the same), the rest well within; the legacy ladder
	// never priced locations, so stock's count shows against no limit (the ERP tiers publish 1 or 3, B1)
	v = h.usageView(bd)
	if o := usageOf(v, LimitOrdersPerMonth); o.State != UsageUnlimited || o.Used != 60 || o.Limit != nil {
		t.Fatalf("unlimited orders %+v", o)
	}
	if l := usageOf(v, LimitLocations); l.State != UsageUnlimited || l.Used != 2 || l.Limit != nil {
		t.Fatalf("locations on a ladder plan %+v", l)
	}
	// POS outlets (track B9): pos's count, shown against no limit on a ladder plan (ERP Pro publishes one included)
	if o := usageOf(v, LimitPOSOutlets); o.State != UsageUnlimited || o.Used != 3 || o.Limit != nil {
		t.Fatalf("POS outlets on a ladder plan %+v", o)
	}
	if a := usageOf(v, LimitAIConversations); a.State != UsageOK || a.Percent != 8 || *a.Limit != 1_000 {
		t.Fatalf("ai on growth %+v", a)
	}
	// the month is the workspace's own (Asia/Dhaka for a Bangladeshi workspace)
	dhaka, _ := time.LoadLocation("Asia/Dhaka")
	now := h.env.Clock.Now().In(dhaka)
	if want := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, dhaka); !v.PeriodStart.Equal(want) || !v.PeriodEnd.Equal(want.AddDate(0, 1, 0)) ||
		v.Timezone != "Asia/Dhaka" || !f.from.Equal(want) {
		t.Fatalf("period %s – %s (%s), counted from %s", v.PeriodStart, v.PeriodEnd, v.Timezone, f.from)
	}

	// on the free plan (1 seat, 50 orders, 100 AI conversations, 50 checks): seats at the limit, orders over, AI near
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &bd, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	v = h.usageView(bd)
	if s := usageOf(v, LimitSeats); s.State != UsageNear || s.Percent != 100 || s.Period != "now" {
		t.Fatalf("seats %+v", s)
	}
	if o := usageOf(v, LimitOrdersPerMonth); o.State != UsageOver || o.Percent != 120 || *o.Limit != 50 {
		t.Fatalf("orders %+v", o)
	}
	if a := usageOf(v, LimitAIConversations); a.State != UsageNear || a.Percent != 85 {
		t.Fatalf("ai %+v", a)
	}
	if c := usageOf(v, LimitShieldChecks); c.State != UsageOK || c.Percent != 20 {
		t.Fatalf("checks %+v", c)
	}
	if v.Enforced || v.WarnPercent != 80 {
		t.Fatalf("warn first %+v", v)
	}

	// the hourly check tells the owner once per limit, level and month
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := h.notificationKinds(bd); k["usage_near"] != 2 || k["usage_over"] != 1 {
		t.Fatalf("usage notices %+v", k)
	}
	if h.auditCount("billing.usage.over") != 1 || h.auditCount("billing.usage.near") != 2 {
		t.Fatal("usage notices not audited once each")
	}
	// shield checks pass the warn line later in the month: one more notice, the others are not repeated
	f.mu.Lock()
	f.n[LimitShieldChecks] = 45
	f.mu.Unlock()
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := h.notificationKinds(bd); k["usage_near"] != 3 || k["usage_over"] != 1 {
		t.Fatalf("usage notices after the checks rose %+v", k)
	}

	// a counting module that fails: unknown, no notice; nothing is ever refused (warn first)
	f.mu.Lock()
	f.fail[LimitOrdersPerMonth] = true
	f.mu.Unlock()
	if o := usageOf(h.usageView(bd), LimitOrdersPerMonth); o.State != UsageUnknown || o.Used != 0 {
		t.Fatalf("a failed count %+v", o)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/quote", h.token(bd), map[string]any{"modules": []string{"shield"}}), 200)

	// switched off: counts still shown, no notices
	h.setSettings(map[string]any{"usage": map[string]any{"warn_percent": 50, "notify": false}})
	other := h.tenant("BD", "BDT")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &other, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := h.notificationKinds(other); k["usage_near"]+k["usage_over"] != 0 {
		t.Fatalf("notices while switched off %+v", k)
	}
	if c := usageOf(h.usageView(other), LimitShieldChecks); c.State != UsageNear || c.Percent != 90 {
		t.Fatalf("warn_percent 50: checks %+v", c)
	}
}

func TestUsageState(t *testing.T) {
	l := func(n int64) *int64 { return &n }
	for _, c := range []struct {
		used  int64
		limit *int64
		state string
		pct   int
	}{
		{5, nil, UsageUnlimited, 0}, {0, l(100), UsageOK, 0}, {79, l(100), UsageOK, 79}, {80, l(100), UsageNear, 80},
		{100, l(100), UsageNear, 100}, {101, l(100), UsageOver, 101}, {0, l(0), UsageOK, 0}, {1, l(0), UsageOver, 100},
		{1_000_000, l(1), UsageOver, 10_000},
	} {
		if s, p := usageState(c.used, c.limit, 80); s != c.state || p != c.pct {
			t.Errorf("usageState(%d, %v) = %s %d, want %s %d", c.used, c.limit, s, p, c.state, c.pct)
		}
	}
}

// POS outlets are never "near" (track B9 review): ERP Pro includes one outlet, so a workspace running it is using its
// plan, and the add-on that would cover more is coming soon. At the limit the row is ok at 100 % and the owner is told
// nothing; an outlet past it is over and told once, warn-first as every limit.
func TestUsagePOSOutletsAtTheLimitAreNoWarning(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	plans := settingsSpec().Defaults["plans"].([]any)
	for _, p := range plans {
		if pm := p.(map[string]any); pm["code"] == "free" {
			pm["entitlements"].(map[string]any)["limits"].(map[string]any)[LimitPOSOutlets] = 1 // as ERP Pro grants
		}
	}
	h.setSettings(map[string]any{"plans": plans})
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &bd, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	f := &usageFake{n: map[string]int64{LimitPOSOutlets: 1}, fail: map[string]bool{}}
	ports.Replace[contracts.POSDays](h.env.Deps.Ports, posDaysCounter{usageFake: f})

	if o := usageOf(h.usageView(bd), LimitPOSOutlets); o.State != UsageOK || o.Percent != 100 || o.Limit == nil || *o.Limit != 1 {
		t.Fatalf("the included outlet in use %+v, want ok at 100 %%", o)
	}
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := h.notificationKinds(bd); k["usage_near"]+k["usage_over"] != 0 {
		t.Fatalf("notices for the included outlet %+v", k)
	}
	f.mu.Lock()
	f.n[LimitPOSOutlets] = 2
	f.mu.Unlock()
	if o := usageOf(h.usageView(bd), LimitPOSOutlets); o.State != UsageOver || o.Percent != 200 {
		t.Fatalf("an outlet past the limit %+v", o)
	}
	if err := h.s.runUsageJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := h.notificationKinds(bd); k["usage_over"] != 1 || k["usage_near"] != 0 {
		t.Fatalf("notices for an outlet past the limit %+v", k)
	}
}
