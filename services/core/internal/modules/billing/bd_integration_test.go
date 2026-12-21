package billing

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestTrialStartsOnTheCountryPackRail(t *testing.T) {
	h := newHarness(t)
	now := h.env.Clock.Now()

	bd := h.view(h.env.Tenant)
	if bd.Rail != countrypack.RailBkash || bd.Collection != contracts.CollectionOwletlyManaged || bd.Currency != "BDT" ||
		bd.Status != StatusTrialing || bd.Plan != "growth" || bd.LegalIssuer != "Lumetrix · Owletly team" ||
		bd.TrialEnd == nil || !bd.TrialEnd.Equal(now.AddDate(0, 0, 14)) || bd.Banner.State != BannerTrial || bd.ProviderMode != payment.ModeSimulator {
		t.Fatalf("BD view %+v", bd)
	}
	if bd.Amount.Minor != 499_000 || bd.Amount.Currency != "BDT" || bd.PortalAvailable {
		t.Fatalf("BD price %+v", bd.Amount)
	}
	au := h.tenant("AU", "AUD")
	if v := h.view(au); v.Rail != countrypack.RailStripe || v.Collection != contracts.CollectionProviderManaged || v.Currency != "AUD" ||
		v.LegalIssuer != "Lumetrix · Owletly team" || v.Amount.Minor != 5_900 {
		t.Fatalf("AU view %+v", v)
	}
	us := h.tenant("US", "USD")
	if v := h.view(us); v.Rail != countrypack.RailStripe || v.Currency != "USD" || v.Amount.Minor != 3_900 {
		t.Fatalf("US view %+v", v)
	}

	// plans are priced in the billing currency; international prices are flagged placeholders
	rec := h.do("GET", "/v1/billing/plans", h.token(au), nil)
	testkit.Status(t, rec, 200)
	plans := testkit.JSON[struct {
		Data []PlanView `json:"data"`
	}](t, rec).Data
	if len(plans) != 6 || plans[4].Code != "growth" || plans[4].Amount.Currency != "AUD" || !plans[4].Placeholder || !plans[4].Current {
		t.Fatalf("AU plans %+v", plans)
	}
	rec = h.do("GET", "/v1/billing/plans", h.token(h.env.Tenant), nil)
	if p := testkit.JSON[struct {
		Data []PlanView `json:"data"`
	}](t, rec).Data[1]; p.Code != "closer" || p.Amount.Minor != 149_000 || p.Amount.Currency != "BDT" || p.Placeholder {
		t.Fatalf("BD closer %+v", p)
	}

	// the platform label follows the plan; the start was announced once (repeat reads do not restart it)
	if h.tenantRow(h.env.Tenant).Plan != "growth" {
		t.Fatal("tenant plan label")
	}
	h.view(h.env.Tenant)
	if ev := h.events(h.env.Tenant); count(ev, EventSubscriptionStarted) != 1 {
		t.Fatalf("events %v", ev)
	}

	// contracts.Billing for ops / other modules
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := b.Subscription(h.ctx, au)
	if err != nil || sum.Status != StatusTrialing || sum.Rail != countrypack.RailStripe || !sum.InGoodStanding() {
		t.Fatalf("summary %+v %v", sum, err)
	}
	ent, err := b.Entitlements(h.ctx, h.env.Tenant)
	if err != nil || ent.Plan != "growth" || !ent.HasModule("shield") || ent.Limits[LimitSeats] != 5 {
		t.Fatalf("entitlements %+v %v", ent, err)
	}
	other := h.tenant("BD", "BDT") // never touched billing: status none, trial-plan entitlements, nothing written
	if sum, _ := b.Subscription(h.ctx, other); sum.Status != contracts.SubscriptionNone {
		t.Fatalf("untouched tenant %+v", sum)
	}
	if _, err := h.s.read(h.ctx, other); err == nil {
		t.Fatal("a read through the port must not create a subscription")
	}

	// identity.tenant.created starts the trial (consumer, idempotent)
	if _, err := h.s.start(h.ctx, other, "tenant_created"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.start(h.ctx, other, "tenant_created"); err != nil {
		t.Fatal(err)
	}
	if h.sub(other).Status != StatusTrialing {
		t.Fatal("trial not started")
	}
}

func TestBkashCheckoutPaysThroughTheSimulatorAndActivates(t *testing.T) {
	h := newHarness(t)
	owner := h.token(h.env.Tenant)

	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[CheckoutResult](t, rec)
	year := h.env.Clock.Now().In(time.FixedZone("Dhaka", 6*3600)).Year()
	if res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) || res.Invoice == nil ||
		res.Invoice.Number != invoiceNumberFor("OWL-BD", year, 1) || res.Invoice.Kind != KindSubscribe || res.Invoice.Status != InvoiceOpen ||
		res.Invoice.AmountMinor != 149_000 || res.Invoice.LegalIssuer.Name != "Lumetrix · Owletly team" || res.Invoice.PayURL == "" {
		t.Fatalf("checkout %+v", res)
	}
	// the same checkout again reuses the invoice and the still-open bKash attempt
	rec = h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"})
	again := testkit.JSON[CheckoutResult](t, rec)
	if again.Invoice.ID != res.Invoice.ID || again.NextAction.URL != res.NextAction.URL {
		t.Fatalf("checkout not reused: %+v", again)
	}

	// the payer approves on the bKash TEST page: the unsigned hint is delivered, billing executes and verifies
	ss := h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if !strings.Contains(ss.RedirectURL, "/public/v1/billing/return/") || !strings.Contains(ss.RedirectURL, "status=success") {
		t.Fatalf("redirect %s", ss.RedirectURL)
	}
	sub := h.sub(h.env.Tenant)
	if sub.Status != StatusActive || sub.PlanCode != "closer" || sub.AmountMinor != 149_000 || sub.TrialEnd != nil ||
		!sub.CurrentPeriodEnd.Equal(h.env.Clock.Now().AddDate(0, 1, 0)) {
		t.Fatalf("after payment %+v", sub)
	}
	inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID)
	if inv.Status != InvoicePaid || inv.PaidAt == nil || !strings.HasPrefix(inv.PaymentRef, "simch") {
		t.Fatalf("invoice %+v", inv)
	}
	if h.tenantRow(h.env.Tenant).Plan != "closer" {
		t.Fatal("tenant plan label")
	}

	// the payer's browser comes back with the callback query: pull-to-verify, then the console
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != resultPaid ||
		!strings.HasPrefix(ret.Header().Get("Location"), "http://localhost:5173/billing") {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	// replaying every simulator delivery changes nothing (dedupe + idempotent apply)
	for _, d := range h.sim(payment.NameBkash).Deliveries() {
		if err := h.sim(payment.NameBkash).Redeliver(h.ctx, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	ev := h.events(h.env.Tenant)
	if count(ev, EventInvoicePaid) != 1 || count(ev, EventSubscriptionStarted) != 2 || count(ev, EventInvoiceIssued) != 1 {
		t.Fatalf("events %v", ev)
	}
	var stored int
	_ = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM billing.webhook_events`).Scan(&stored)
	})
	if stored == 0 {
		t.Fatal("verified simulator events are recorded for dedupe")
	}
	// a paid invoice's pay link sends the payer to the console instead of charging again
	tok := pathAfter(t, res.Invoice.PayURL, "/public/v1/billing/pay/")
	if rec := h.do("GET", "/public/v1/billing/pay/"+tok, "", nil); rec.Code != http.StatusSeeOther ||
		queryParam(t, rec.Header().Get("Location"), "result") != resultPaid {
		t.Fatalf("paid pay link %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

func invoiceNumberFor(prefix string, year int, seq int64) string {
	return invoiceNumber(prefix, year, seq)
}

func TestDeclinedPaymentIsRecordedAndCanBeRetried(t *testing.T) {
	h := newHarness(t)
	owner := h.token(h.env.Tenant)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"}))
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeDecline)
	if s := h.sub(h.env.Tenant); s.Status != StatusTrialing {
		t.Fatalf("declined payment changed the subscription: %+v", s)
	}
	if ev := h.events(h.env.Tenant); count(ev, EventPaymentFailed) != 1 {
		t.Fatalf("events %v", ev)
	}
	// paying again opens a fresh attempt (the failed one is finished)
	rec := h.do("POST", "/v1/billing/invoices/"+res.Invoice.ID.String()+"/pay", owner, nil)
	testkit.Status(t, rec, 200)
	pay := testkit.JSON[PayResult](t, rec)
	if pay.NextAction.URL == res.NextAction.URL || pay.Invoice.PaymentAttempts != 2 {
		t.Fatalf("retry %+v", pay)
	}
	h.complete(payment.NameBkash, pay.NextAction.URL, payment.OutcomeApprove)
	if s := h.sub(h.env.Tenant); s.Status != StatusActive || s.PlanCode != "growth" {
		t.Fatalf("after retry %+v", s)
	}
}

func TestInvoiceNumbersAreGaplessPerRail(t *testing.T) {
	h := newHarness(t)
	year := h.env.Clock.Now().In(time.FixedZone("Dhaka", 6*3600)).Year()
	a, b := h.env.Tenant, h.tenant("BD", "BDT")
	buy := func(tid uuid.UUID, plan string) Invoice {
		rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": plan})
		testkit.Status(t, rec, 200)
		return *testkit.JSON[CheckoutResult](t, rec).Invoice
	}
	i1 := buy(a, "closer")
	i2 := buy(b, "shield")
	i3 := buy(a, "growth") // supersedes (voids) i1: its number stays used
	if i1.Number != invoiceNumber("OWL-BD", year, 1) || i2.Number != invoiceNumber("OWL-BD", year, 2) || i3.Number != invoiceNumber("OWL-BD", year, 3) {
		t.Fatalf("numbers %s %s %s", i1.Number, i2.Number, i3.Number)
	}
	if v, _ := h.s.readInvoice(h.ctx, a, i1.ID); v.Status != InvoiceVoid || v.VoidReason != "superseded" {
		t.Fatalf("superseded invoice %+v", v)
	}
	// a rolled-back issue releases its number (the counter is taken in the same transaction); the number is checked
	// after the callback returns, never inside it (BUG-0517: a t.Fatal there leaves the transaction open)
	var next string
	err := h.env.DB.InTenantTx(h.ctx, a, func(tx pgx.Tx) error {
		n, err := h.s.st.nextNumber(h.ctx, tx, "OWL-BD", year)
		if err != nil {
			return err
		}
		next = n
		return errRollback
	})
	if err != errRollback {
		t.Fatal(err)
	}
	if next != invoiceNumber("OWL-BD", year, 4) {
		t.Fatalf("next %s", next)
	}
	if i4 := buy(b, "growth"); i4.Number != invoiceNumber("OWL-BD", year, 4) {
		t.Fatalf("gap after rollback: %s", i4.Number)
	}
	// the international rail has its own sequence
	au := h.tenant("AU", "AUD")
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "scale"}))
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(au)
	if _, err := h.sim(payment.NameStripe).Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	intl := h.invoices(au)
	if len(intl) != 1 || intl[0].Number != invoiceNumber("OWL-INT", h.env.Clock.Now().In(mustLoc(t, "Australia/Sydney")).Year(), 1) ||
		intl[0].Kind != KindProvider || intl[0].Status != InvoicePaid || intl[0].LegalIssuer.Name != "Lumetrix · Owletly team" {
		t.Fatalf("international invoices %+v", intl)
	}
	// invoices are tenant data: another workspace never sees them
	if rec := h.do("GET", "/v1/billing/invoices/"+i2.ID.String(), h.token(a), nil); rec.Code != 404 {
		t.Fatalf("cross-tenant invoice read: %d", rec.Code)
	}
	page := testkit.JSON[struct {
		Data []Invoice `json:"data"`
	}](t, h.do("GET", "/v1/billing/invoices", h.token(a), nil))
	if len(page.Data) != 2 {
		t.Fatalf("tenant a invoices %d", len(page.Data))
	}
	for _, inv := range page.Data {
		if inv.TenantID != a {
			t.Fatal("tenant leak")
		}
	}
}

type rollbackErr struct{}

func (rollbackErr) Error() string { return "rollback" }

var errRollback error = rollbackErr{}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// activate puts the BD tenant on growth, paid, through the bKash simulator.
func (h *harness) activate(tid uuid.UUID, plan string) {
	h.t.Helper()
	res := testkit.JSON[CheckoutResult](h.t, h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": plan}))
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if s := h.sub(tid); s.Status != StatusActive || s.PlanCode != plan {
		h.t.Fatalf("activate: %+v", s)
	}
}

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

// BUG-0495: ending the trial at its end date (POST /subscription/cancel while trialing) changes the banner to a
// scheduled cancellation that says the trial will not continue, never "choose a plan" — before and inside the reminder
// window, whose notice says the same; resuming brings the trial banner back; the trial then ends on the free plan.
func TestCancellingDuringTheTrialSaysItWillNotContinue(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	end := *h.view(tid).TrialEnd
	owner := h.token(tid)
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	v := h.view(tid)
	if v.Status != StatusTrialing || !v.CancelAtPeriodEnd || v.Banner.State != BannerCancelScheduled || v.Banner.Severity != SeverityInfo ||
		v.Banner.TrialEnd == nil || !strings.Contains(v.Banner.Message, "will not continue") || !strings.Contains(v.Banner.Message, "free plan") {
		t.Fatalf("cancelled trial %+v", v.Banner)
	}
	if ups := h.eventPayloads(tid, EventSubscriptionUpdated); len(ups) != 1 || ups[0]["reason"] != "cancel_scheduled" ||
		ups[0]["status"] != "trialing" || ups[0]["cancel_at_period_end"] != true || ups[0]["trial_end"] == nil {
		t.Fatalf("subscription.updated %v", ups)
	}
	// resuming is the uncancelled trial again
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/resume", owner, nil), 200)
	if v := h.view(tid); v.CancelAtPeriodEnd || v.Banner.State != BannerTrial {
		t.Fatalf("resumed trial %+v", v.Banner)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)

	h.env.Clock.Set(end.Add(-3 * 24 * time.Hour)) // reminder window
	h.runDunning()
	if v := h.view(tid); v.Banner.State != BannerCancelScheduled || strings.Contains(v.Banner.Message, "Choose a plan") {
		t.Fatalf("cancelled trial in the reminder window %+v", v.Banner)
	}
	ns := h.notices(tid, "trial_ending")
	if len(ns) != 1 || !strings.Contains(ns[0].Body, "will not continue") || !strings.Contains(ns[0].Body, "free plan") ||
		strings.Contains(ns[0].Body, "Choose a plan") || ns[0].Severity != SeverityInfo {
		t.Fatalf("reminder of a cancelled trial %+v", ns)
	}
	h.env.Clock.Set(end)
	h.runDunning()
	if s := h.sub(tid); s.Status != StatusActive || s.PlanCode != "free" || s.CancelAtPeriodEnd || h.view(tid).Banner.State != BannerNone {
		t.Fatalf("after the cancelled trial %+v", s)
	}
}

func TestOnlyTheOwnerManagesBillingAndTenantsAreIsolated(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	for _, role := range []string{"owner", "admin", "accountant"} {
		testkit.Status(t, h.do("GET", "/v1/billing/subscription", h.token(tid, role), nil), 200)
	}
	for _, role := range []string{"viewer", "sales", "warehouse", "marketer"} {
		if rec := h.do("GET", "/v1/billing/subscription", h.token(tid, role), nil); rec.Code != 403 {
			t.Fatalf("%s read billing: %d", role, rec.Code)
		}
	}
	for _, role := range []string{"admin", "accountant", "viewer"} {
		for _, p := range []string{"/v1/billing/subscription/checkout", "/v1/billing/subscription/cancel", "/v1/billing/portal"} {
			if rec := h.do("POST", p, h.token(tid, role), map[string]any{"plan_code": "closer"}); rec.Code != 403 {
				t.Fatalf("%s POST %s: %d", role, p, rec.Code)
			}
		}
	}
	if rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "nope"}); rec.Code != 400 {
		t.Fatalf("unknown plan: %d", rec.Code)
	}
	if rec := h.do("POST", "/v1/billing/portal", h.token(tid), nil); rec.Code != 422 || testkit.ProblemCode(rec) != "portal_not_available" {
		t.Fatalf("portal on the bKash rail: %d %s", rec.Code, rec.Body)
	}

	// RLS: a second tenant sees only its own rows; a forged pay token for another tenant's invoice is a 404
	other := h.tenant("BD", "BDT")
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "closer"}))
	if rec := h.do("POST", "/v1/billing/invoices/"+res.Invoice.ID.String()+"/pay", h.token(other), nil); rec.Code != 404 {
		t.Fatalf("pay another tenant's invoice: %d", rec.Code)
	}
	forged := signLink("not-the-link-secret-not-the-link-secret", linkClaims{K: tokenPay, T: tid, I: res.Invoice.ID, E: h.env.Clock.Now().Add(time.Hour).Unix()})
	if rec := h.do("GET", "/public/v1/billing/pay/"+forged, "", nil); rec.Code != 404 {
		t.Fatalf("forged pay token: %d", rec.Code)
	}
	mixed := signLink(h.env.Deps.Config.LinkSecret, linkClaims{K: tokenPay, T: other, I: res.Invoice.ID, E: h.env.Clock.Now().Add(time.Hour).Unix()})
	if rec := h.do("GET", "/public/v1/billing/pay/"+mixed, "", nil); rec.Code != http.StatusSeeOther ||
		queryParam(t, rec.Header().Get("Location"), "result") != "closed" {
		t.Fatalf("token of tenant B for tenant A's invoice must find nothing: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	var rows int
	if err := h.env.DB.InTenantReadTx(h.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT (SELECT count(*) FROM billing.invoices) + (SELECT count(*) FROM billing.subscriptions WHERE tenant_id <> $1)
			+ (SELECT count(*) FROM billing.notifications) + (SELECT count(*) FROM billing.dunning_events)`, other).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("tenant leak: %d rows", rows)
	}
	// every billing tenant table is under forced RLS. BUG-0517: never fail inside the transaction callback — t.Fatal
	// there (runtime.Goexit) leaves the transaction open and its connection acquired, and the harness cleanup then
	// waits on the pool until go test's 10-minute timeout; collect, return, then assert
	var notForced []string
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		r, err := tx.Query(h.ctx, `SELECT c.relname, c.relrowsecurity AND c.relforcerowsecurity FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'billing' AND c.relkind = 'r'`)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var name string
			var forced bool
			if err := r.Scan(&name, &forced); err != nil {
				return err
			}
			// platform-level tables hold no tenant data: invoice counters, the FX table, provider tax-rate ids
			if !forced && name != "invoice_sequences" && name != "fx_rates" && name != "provider_tax_rates" &&
				name != "fx_proposals" && name != "revenue_months" { // month-end rate proposals and closed months: platform aggregates (2026-12-07)
				notForced = append(notForced, name)
			}
		}
		return r.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(notForced) > 0 {
		t.Fatalf("billing tables not under forced RLS: %v", notForced)
	}
}

func TestOpsActions(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	run := func(key string, tenant *uuid.UUID, input string) (any, error) {
		return h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: key, TenantID: tenant, Input: []byte(input), Confirm: true}, h.env.Deps.Audit)
	}
	h.view(tid)
	trialEnd := *h.sub(tid).TrialEnd
	if _, err := run(ActionExtendTrial, &tid, `{"days":10}`); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(tid); !s.TrialEnd.Equal(trialEnd.AddDate(0, 0, 10)) {
		t.Fatalf("extend trial %+v", s.TrialEnd)
	}
	if _, err := run(ActionSetPlan, &tid, `{"plan_code":"scale","reason":"pilot"}`); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(tid); s.PlanCode != "scale" || s.Status != StatusActive || h.tenantRow(tid).Plan != "scale" {
		t.Fatalf("set plan %+v", s)
	}
	if _, err := run(ActionExtendTrial, &tid, `{"days":1}`); err == nil {
		t.Fatal("extend trial on an active plan")
	}
	// dangerous actions need confirmation
	if _, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionVoidInvoice, TenantID: &tid,
		Input: []byte(`{"invoice_id":"` + uuid.NewString() + `","reason":"test"}`)}, nil); err == nil {
		t.Fatal("void without confirm")
	}
	// renewal goes unpaid → suspended → ops reactivates with extra grace → ops voids → active
	start := h.sub(tid).CurrentPeriodEnd
	h.env.Clock.Set(start.Add(14 * 24 * time.Hour))
	h.runDunning()
	if h.sub(tid).Status != StatusSuspended {
		t.Fatal("not suspended")
	}
	if _, err := run(ActionSetPlan, &tid, `{"plan_code":"growth"}`); err == nil {
		t.Fatal("set plan while unpaid")
	}
	if _, err := run(ActionReactivate, &tid, `{"days":5,"reason":"promised to pay"}`); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(tid); s.Status != StatusGrace || s.GraceUntil == nil || h.tenantRow(tid).Status != tenancy.StatusActive {
		t.Fatalf("reactivated %+v", s)
	}
	h.env.Clock.Advance(4 * 24 * time.Hour)
	h.runDunning()
	if h.sub(tid).Status != StatusGrace {
		t.Fatal("re-suspended inside the ops grace")
	}
	inv := h.invoices(tid)[0]
	out, err := run(ActionVoidInvoice, &tid, `{"invoice_id":"`+inv.ID.String()+`","reason":"goodwill"}`)
	if err != nil {
		t.Fatal(err)
	}
	if v := out.(Invoice); v.Status != InvoiceVoid {
		t.Fatalf("void %+v", v)
	}
	if s := h.sub(tid); s.Status != StatusActive || s.PastDueSince != nil {
		t.Fatalf("after void %+v", s)
	}
	// BUG-0478: billing.invoice.voided and the ops billing.subscription.updated are binding (D-054)
	voided := h.eventPayloads(tid, EventInvoiceVoided)
	if len(voided) != 1 {
		t.Fatalf("invoice.voided %v", voided)
	}
	if p := voided[0]; p["invoice_id"] != inv.ID.String() || p["number"] != inv.Number || p["status"] != InvoiceVoid ||
		p["reason"] != "ops: goodwill" || p["kind"] != inv.Kind || p["plan"] != "scale" || p["rail"] != "bkash" || p["currency"] != "BDT" ||
		p["amount_minor"] != float64(inv.AmountMinor) || inv.AmountMinor <= 0 || p["subscription_id"] != h.sub(tid).ID.String() {
		t.Fatalf("invoice.voided %v (invoice %+v)", p, inv)
	}
	noPII(t, "invoice.voided", voided[0])
	reasons := map[string]map[string]any{}
	for _, p := range h.eventPayloads(tid, EventSubscriptionUpdated) {
		r, _ := p["reason"].(string)
		reasons[r] = p
		noPII(t, "subscription.updated", p)
	}
	p := reasons["trial_extended"]
	if p == nil || p["status"] != "trialing" {
		t.Fatalf("trial extended %v", reasons)
	}
	if s, _ := p["trial_end"].(string); s == "" {
		t.Fatalf("trial extended without trial_end %v", p)
	} else if at, err := time.Parse(time.RFC3339Nano, s); err != nil || !at.Equal(trialEnd.AddDate(0, 0, 10)) {
		t.Fatalf("trial extended to %v (%v)", p["trial_end"], err)
	}
	if p := reasons["ops"]; p == nil || p["plan"] != "scale" || p["status"] != "active" || p["previous_status"] != "trialing" {
		t.Fatalf("ops set plan %v", reasons)
	}
	// run_dunning: as_of is accepted outside production and moves the sweep's clock
	asOf := h.env.Clock.Now().Add(400 * 24 * time.Hour).UTC().Format(time.RFC3339)
	rep, err := run(ActionRunDunning, nil, `{"as_of":"`+asOf+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if r := rep.(sweepReport); r.Tenants != 1 || r.Actions["renewal"] != 1 {
		t.Fatalf("run dunning %+v", r)
	}
	if _, err := run(ActionSyncFromStripe, &tid, `{}`); err != nil {
		t.Fatal(err) // nothing to sync on the bKash rail
	}
	// every action is audited
	var audited int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action LIKE 'billing.%'`).Scan(&audited)
	})
	if audited < 6 {
		t.Fatalf("audit entries %d", audited)
	}
}

func TestEntitlementsEnforcementNeverDisablesPlatformModules(t *testing.T) {
	h := newHarness(t, stubModule{"identity", module.TierPlatform, nil}, stubModule{"ops", module.TierPlatform, nil},
		stubModule{"books", module.TierCore, nil}, stubModule{"sales", module.TierCore, []string{"books"}},
		stubModule{"shield", module.TierSuite, []string{"sales"}}, stubModule{"closer", module.TierSuite, nil})
	tid := h.env.Tenant
	mods := func() map[string]bool {
		m, err := h.env.Deps.Platform.Tenancy.Modules(h.ctx, tid)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// advisory by default: a plan change touches no module
	h.view(tid)
	if _, err := h.s.setPlan(h.ctx, h.cfg(), tid, "books_stock", "test"); err != nil {
		t.Fatal(err)
	}
	if m := mods(); !m["shield"] || !m["closer"] {
		t.Fatalf("advisory mode disabled modules: %v", m)
	}
	h.setFlag(nil, FlagEnforceEntitlements, true)
	if _, err := h.s.setPlan(h.ctx, h.cfg(), tid, "shield", "test"); err != nil {
		t.Fatal(err)
	}
	m := mods()
	if !m["shield"] || !m["sales"] || !m["books"] || m["closer"] {
		t.Fatalf("shield plan (with its dependencies): %v", m)
	}
	if !m["identity"] || !m["ops"] || !m[ModuleID] {
		t.Fatalf("platform modules must never be disabled: %v", m)
	}
	// the free plan (closer family) after a trial: shield off, identity / ops / billing still on
	if _, err := h.s.setPlan(h.ctx, h.cfg(), tid, "free", "test"); err != nil {
		t.Fatal(err)
	}
	if m := mods(); m["shield"] || !m["closer"] || !m["identity"] || !m["ops"] || !m[ModuleID] {
		t.Fatalf("free plan: %v", m)
	}
	if !slices.Contains(protectedModules, "identity") || !slices.Contains(protectedModules, "ops") {
		t.Fatal("identity and ops are protected")
	}
}

// BUG-0989: the "your trial ends soon, choose a plan" notice leaves the billing notices once it is outdated: a plan
// bought in the reminder window by bKash (the trial becomes the paid plan) or by card (the provider subscription keeps
// the rest of the trial), an operator's extension (a reminder of the new date follows), or the owner withdrawing the
// cancellation the reminder confirmed ("will not continue"). Before, only the owner could dismiss it, so it still asked
// them to choose a plan they had bought.
func TestTrialEndingNoticeClearsWhenAPlanIsBought(t *testing.T) {
	h := newHarness(t)
	bkash, card, extended, untouched := h.tenant("BD", "BDT"), h.tenant("AU", "AUD"), h.tenant("BD", "BDT"), h.tenant("BD", "BDT")
	resumed := h.tenant("BD", "BDT")
	tenants := []uuid.UUID{bkash, card, extended, untouched, resumed}
	for _, tid := range tenants {
		h.view(tid) // starts the trial
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", h.token(resumed), nil), 200)
	open := func(tid uuid.UUID) (n int) {
		t.Helper()
		for _, x := range h.view(tid).Notifications {
			if x.Kind == noticeTrialEnding {
				n++
			}
		}
		rec := h.do("GET", "/v1/billing/notifications", h.token(tid), nil)
		testkit.Status(t, rec, 200)
		listed := 0
		for _, x := range testkit.JSON[struct {
			Data []Notification `json:"data"`
		}](t, rec).Data {
			if x.Kind == noticeTrialEnding {
				listed++
			}
		}
		if listed != n {
			t.Fatalf("view %d, GET /notifications %d trial_ending notices", n, listed)
		}
		return n
	}
	end := *h.sub(bkash).TrialEnd
	h.env.Clock.Set(end.Add(-3 * 24 * time.Hour)) // the reminder window of every trial
	h.runDunning()
	for _, tid := range tenants {
		if n := open(tid); n != 1 {
			t.Fatalf("%s: %d reminders", tid, n)
		}
	}

	h.activate(bkash, "growth")
	if n := open(bkash); n != 0 {
		t.Fatalf("bought by bKash, the reminder stayed (%d)", n)
	}
	if all := h.notices(bkash, noticeTrialEnding); len(all) != 1 || all[0].DismissedAt == nil || !all[0].DismissedAt.Equal(h.env.Clock.Now()) {
		t.Fatalf("the reminder is kept, dismissed: %+v", all)
	}

	// the cancelled trial's reminder confirmed it "will not continue"; the owner withdraws the cancellation, so it goes
	if ns := h.notices(resumed, noticeTrialEnding); len(ns) != 1 || !strings.Contains(ns[0].Body, "will not continue") {
		t.Fatalf("reminder of the cancelled trial %+v", ns)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/resume", h.token(resumed), nil), 200)
	if n := open(resumed); n != 0 || h.sub(resumed).CancelAtPeriodEnd {
		t.Fatalf("resumed trial: %d reminders", n)
	}

	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(card), map[string]any{"plan_code": "growth"}))
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	if s := h.sub(card); s.Status != StatusTrialing || s.ProviderSubscriptionID == "" {
		t.Fatalf("card plan during the trial %+v", s)
	}
	if n := open(card); n != 0 {
		t.Fatalf("bought by card, the reminder stayed (%d)", n)
	}

	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionExtendTrial, &extended, `{"days":10}`)); err != nil {
		t.Fatal(err)
	}
	if n := open(extended); n != 0 {
		t.Fatalf("extended trial, the old date's reminder stayed (%d)", n)
	}
	h.env.Clock.Set(end.Add(7 * 24 * time.Hour)) // the new date's reminder window; the other trials ended
	h.runDunning()
	if n := open(extended); n != 1 {
		t.Fatalf("the new date's reminder: %d", n)
	}
	if ns := h.notices(extended, noticeTrialEnding); len(ns) != 2 || !strings.Contains(ns[0].Body, end.AddDate(0, 0, 10).Format("2 Jan 2006")) {
		t.Fatalf("reminders of the extended trial %+v", ns)
	}

	// the trial that simply ended: its reminder gave way to the trial_ended notice
	if n := open(untouched); n != 0 || len(h.notices(untouched, "trial_ended")) != 1 {
		t.Fatalf("ended trial: %d reminders, %+v", n, h.notices(untouched, ""))
	}
}
