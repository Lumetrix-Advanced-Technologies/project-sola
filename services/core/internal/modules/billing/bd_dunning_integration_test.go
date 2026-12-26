package billing

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestDunningSuspendsAndAPaymentReactivates(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "growth")
	start := h.sub(tid).CurrentPeriodEnd

	h.env.Clock.Set(start) // day 0: renewal invoice + reminder 0, still active
	h.runDunning()
	sub := h.sub(tid)
	open := h.invoices(tid)[0]
	if sub.Status != StatusActive || !sub.CurrentPeriodStart.Equal(start) || open.Kind != KindRenewal || open.Status != InvoiceOpen ||
		!open.DueAt.Equal(start) || open.AmountMinor != 499_000 {
		t.Fatalf("day 0: %+v %+v", sub, open)
	}
	if v := h.view(tid); v.Banner.State != BannerInvoiceDue || v.Banner.PayURL == "" || len(v.Notifications) == 0 {
		t.Fatalf("day 0 banner %+v", v.Banner)
	}

	h.env.Clock.Set(start.Add(24 * time.Hour)) // day 1: past due
	h.runDunning()
	if s := h.sub(tid); s.Status != StatusPastDue || s.PastDueSince == nil || !s.PastDueSince.Equal(start) {
		t.Fatalf("day 1: %+v", s)
	}
	h.env.Clock.Set(start.Add(3 * 24 * time.Hour))
	h.runDunning()
	h.env.Clock.Set(start.Add(7 * 24 * time.Hour)) // last reminder: grace
	h.runDunning()
	if v := h.view(tid); v.Status != StatusGrace || v.Banner.State != BannerGrace || v.SuspendAt == nil || !v.SuspendAt.Equal(start.Add(14*24*time.Hour)) {
		t.Fatalf("day 7: %+v", v)
	}
	h.env.Clock.Set(start.Add(14*24*time.Hour - time.Minute))
	h.runDunning()
	if h.sub(tid).Status != StatusGrace {
		t.Fatal("suspended early")
	}
	h.env.Clock.Set(start.Add(14 * 24 * time.Hour)) // grace over: suspended through the tenant_suspended path
	h.runDunning()
	h.runDunning() // idempotent
	sub = h.sub(tid)
	if sub.Status != StatusSuspended || !sub.SuspendedByBilling || h.tenantRow(tid).Status != tenancy.StatusSuspended {
		t.Fatalf("day 14: %+v tenant %s", sub, h.tenantRow(tid).Status)
	}
	kinds := map[string]int{}
	for _, e := range h.dunning(tid) {
		kinds[e.Kind]++
	}
	if kinds[DunReminder] != 3 || kinds[DunPastDue] != 1 || kinds[DunGrace] != 1 || kinds[DunSuspended] != 1 {
		t.Fatalf("dunning events %v", kinds)
	}
	ev := h.events(tid)
	if count(ev, EventSubscriptionPastDue) != 1 || count(ev, EventSubscriptionSuspended) != 1 {
		t.Fatalf("events %v", ev)
	}
	// suspension never touches identity / ops / billing enablement: it is a tenant status, not module switches
	mods, err := h.env.Deps.Platform.Tenancy.Modules(h.ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	if !mods[ModuleID] {
		t.Fatalf("modules after suspension %v", mods)
	}
	if err := h.env.Deps.Platform.Tenancy.Check(h.ctx, tid, "identity", true); err == nil {
		t.Fatal("the guard must report tenant_suspended")
	}
	// the tenant API is closed by the guard (403 tenant_suspended) ...
	if rec := h.do("GET", "/v1/billing/subscription", h.token(tid), nil); rec.Code != 403 || testkit.ProblemCode(rec) != "tenant_suspended" {
		t.Fatalf("suspended tenant API: %d %s", rec.Code, rec.Body)
	}
	// ... but the public pay link still works: paying is how the suspension ends
	tok := pathAfter(t, h.s.payURL(h.cfg(), open), "/public/v1/billing/pay/")
	rec := h.do("GET", "/public/v1/billing/pay/"+tok, "", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), payment.SimPagePath) {
		t.Fatalf("pay link %d %s", rec.Code, rec.Header().Get("Location"))
	}
	paidAt := h.env.Clock.Now()
	h.complete(payment.NameBkash, rec.Header().Get("Location"), payment.OutcomeApprove)
	sub = h.sub(tid)
	if sub.Status != StatusActive || sub.SuspendedByBilling || sub.PastDueSince != nil || h.tenantRow(tid).Status != tenancy.StatusActive ||
		!sub.CurrentPeriodStart.Equal(start) {
		t.Fatalf("after payment %+v tenant %s", sub, h.tenantRow(tid).Status)
	}
	_ = paidAt
	if ev := h.events(tid); count(ev, EventSubscriptionReactivated) != 1 || count(ev, EventInvoicePaid) != 2 {
		t.Fatalf("events %v", ev)
	}
	if v := h.view(tid); v.Banner.State != BannerNone {
		t.Fatalf("banner after payment %+v", v.Banner)
	}
}

func (h *harness) cfg() Settings {
	h.t.Helper()
	c, err := h.s.settings(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func TestSuspensionFlagOffStopsAtGraceAndOperatorSuspensionIsKept(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "closer")
	h.setFlag(&tid, FlagSuspendOnNonpayment, false)
	start := h.sub(tid).CurrentPeriodEnd
	for _, d := range []int{0, 1, 7, 14, 30} {
		h.env.Clock.Set(start.Add(time.Duration(d) * 24 * time.Hour))
		h.runDunning()
	}
	if s := h.sub(tid); s.Status != StatusGrace || h.tenantRow(tid).Status != tenancy.StatusActive {
		t.Fatalf("flag off: %+v", s)
	}
	skipped := 0
	for _, e := range h.dunning(tid) {
		if e.Kind == DunSuspensionSkipped {
			skipped++
		}
	}
	if skipped != 1 {
		t.Fatalf("suspension_skipped recorded %d times", skipped)
	}

	// an operator suspension (not billing's) is never lifted by a payment
	st := tenancy.StatusSuspended
	if _, _, err := h.env.Deps.Platform.Tenancy.UpdateTenant(h.ctx, tid, tenancy.TenantPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
	open := h.invoices(tid)[0]
	if _, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: ActionMarkInvoicePaid, TenantID: &tid,
		Input: []byte(`{"invoice_id":"` + open.ID.String() + `","reference":"BKTRX123"}`)}); err != nil {
		t.Fatal(err)
	}
	if h.tenantRow(tid).Status != tenancy.StatusSuspended {
		t.Fatal("billing lifted an operator suspension")
	}
	if s := h.sub(tid); s.Status != StatusActive || s.SuspendedByBilling {
		t.Fatalf("after manual payment %+v", s)
	}
	if inv, _ := h.s.readInvoice(h.ctx, tid, open.ID); inv.Status != InvoicePaid || inv.PaymentRef != "manual:BKTRX123" {
		t.Fatalf("manual reconciliation %+v", inv)
	}
}

func TestTrialEndsOnTheFreePlanAndRenewalsHonourScheduledChanges(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	sub := h.view(tid)
	end := *sub.TrialEnd

	h.env.Clock.Set(end.Add(-3 * 24 * time.Hour)) // reminder window
	h.runDunning()
	h.runDunning()
	n := 0
	for _, e := range h.dunning(tid) {
		if e.Kind == DunTrialEnding {
			n++
		}
	}
	if n != 1 || h.view(tid).Banner.State != BannerTrialEnding {
		t.Fatalf("trial reminder %d", n)
	}
	h.env.Clock.Set(end)
	h.runDunning()
	s := h.sub(tid)
	if s.Status != StatusActive || s.PlanCode != "free" || s.AmountMinor != 0 || h.tenantRow(tid).Plan != "free" {
		t.Fatalf("after trial %+v", s)
	}
	ent, _ := port{h.s}.Entitlements(h.ctx, tid)
	if ent.Plan != "free" || ent.Limits[LimitOrdersPerMonth] != 50 {
		t.Fatalf("free entitlements %+v", ent)
	}
	// free → closer: bought now; then a scheduled downgrade to free applies at the renewal without an invoice
	h.activate(tid, "closer")
	owner := h.token(tid)
	rec := h.do("POST", "/v1/billing/subscription/change-plan", owner, map[string]any{"plan_code": "scale"})
	testkit.Status(t, rec, 200)
	if r := testkit.JSON[CheckoutResult](t, rec); !r.Scheduled || r.Subscription.PendingPlan != "scale" || r.NextAction.Type != NextNone ||
		r.Subscription.NextInvoice == nil || r.Subscription.NextInvoice.Amount.Minor != 1_499_000 {
		t.Fatalf("scheduled change %+v", r)
	}
	periodEnd := h.sub(tid).CurrentPeriodEnd
	h.env.Clock.Set(periodEnd)
	h.runDunning()
	s = h.sub(tid)
	invs := h.invoices(tid)
	if s.PlanCode != "scale" || s.PendingPlanCode != "" || invs[0].Kind != KindRenewal || invs[0].AmountMinor != 1_499_000 || invs[0].PlanCode != "scale" {
		t.Fatalf("renewal with the scheduled plan %+v %+v", s, invs[0])
	}
	// cancel at period end → the plan ends on the free plan (status cancelled), nothing is invoiced
	payRec := h.do("POST", "/v1/billing/invoices/"+invs[0].ID.String()+"/pay", h.token(tid), nil)
	testkit.Status(t, payRec, 200)
	h.complete(payment.NameBkash, testkit.JSON[PayResult](t, payRec).NextAction.URL, payment.OutcomeApprove)
	owner = h.token(tid) // the clock moved a month: a fresh token
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	if !h.sub(tid).CancelAtPeriodEnd {
		t.Fatal("cancel not scheduled")
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/resume", owner, nil), 200)
	if h.sub(tid).CancelAtPeriodEnd {
		t.Fatal("resume")
	}
	// BUG-0478: billing.subscription.updated is binding (D-054): the cancel and the resume each publish one, ids,
	// codes, amounts and states only
	ups, cur := h.eventPayloads(tid, EventSubscriptionUpdated), h.sub(tid)
	if len(ups) < 2 {
		t.Fatalf("subscription.updated %v", ups)
	}
	for i, want := range []struct {
		reason string
		cancel bool
	}{{"cancel_scheduled", true}, {"resumed", false}} {
		p := ups[len(ups)-2+i]
		if p["reason"] != want.reason || p["cancel_at_period_end"] != want.cancel || p["subscription_id"] != cur.ID.String() ||
			p["plan"] != "scale" || p["status"] != "active" || p["rail"] != "bkash" || p["collection"] != "owletly_managed" ||
			p["currency"] != "BDT" || p["amount_minor"] != float64(1_499_000) || p["interval"] != cur.Interval || p["current_period_end"] == nil {
			t.Fatalf("subscription.updated %s: %v", want.reason, p)
		}
		noPII(t, "subscription.updated", p)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	before := len(h.invoices(tid))
	h.env.Clock.Set(h.sub(tid).CurrentPeriodEnd)
	h.runDunning()
	s = h.sub(tid)
	if s.Status != StatusCancelled || s.PlanCode != "free" || len(h.invoices(tid)) != before {
		t.Fatalf("after cancellation %+v", s)
	}
	if ev := h.events(tid); count(ev, EventSubscriptionCancelled) != 1 {
		t.Fatalf("events %v", ev)
	}
	if rec := h.do("POST", "/v1/billing/subscription/cancel", h.token(tid), nil); rec.Code != 409 {
		t.Fatalf("cancel twice: %d", rec.Code)
	}
}
