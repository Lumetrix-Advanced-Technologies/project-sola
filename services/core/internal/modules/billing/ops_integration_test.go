package billing

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestSeedPutsDhakaThreadsOnGrowthIdempotently(t *testing.T) {
	mod := New().(*Module)
	env := testkit.New(t, identity.New(), mod)
	h := &harness{t: t, env: env, mod: mod, s: mod.svc, ctx: t.Context()}
	for range 2 { // idempotent
		if _, err := seed.Run(h.ctx, env.Deps); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(h.ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	sub := h.sub(demo.ID)
	now := env.Clock.Now()
	if sub.PlanCode != "growth" || sub.Status != StatusActive || sub.Rail != countrypack.RailBkash ||
		sub.Collection != contracts.CollectionOwletlyManaged || sub.Currency != "BDT" || sub.AmountMinor != 499_000 ||
		!sub.CurrentPeriodEnd.After(now.AddDate(0, 0, 14)) || h.tenantRow(demo.ID).Plan != "growth" {
		t.Fatalf("demo subscription %+v", sub)
	}
	invs := h.invoices(demo.ID)
	if len(invs) != 3 {
		t.Fatalf("demo invoices %d", len(invs))
	}
	for i, inv := range invs {
		if inv.Status != InvoicePaid || inv.PaidAt == nil || inv.LegalIssuer.Name != "Lumetrix · Owletly team" ||
			!strings.HasPrefix(inv.Number, "OWL-BD-") || inv.AmountMinor != 499_000 || (i > 0 && !inv.PeriodEnd.Equal(invs[i-1].PeriodStart)) {
			t.Fatalf("demo invoice %d %+v", i, inv)
		}
	}
	if !invs[0].PeriodEnd.Equal(sub.CurrentPeriodStart) {
		t.Fatal("history must end where the current period starts")
	}
	// nothing is due: a sweep now (and a week later) leaves the demo workspace alone
	for _, at := range []time.Time{now, now.AddDate(0, 0, 7)} {
		env.Clock.Set(at)
		h.runDunning()
	}
	if s := h.sub(demo.ID); s.Status != StatusActive || len(h.invoices(demo.ID)) != 3 || len(h.dunning(demo.ID)) != 0 {
		t.Fatalf("the demo workspace was touched by the sweep: %+v", s)
	}
	// real owners are notified through identity's contracts.Workspace
	if owners := h.s.ownerIDs(h.ctx, demo.ID); len(owners) != 1 {
		t.Fatalf("owners %v", owners)
	}
	// a trial the identity.tenant.created consumer started first becomes the demo state; a used one is kept
	fresh, used := h.tenant2(env), h.tenant2(env)
	for _, tid := range []uuid.UUID{fresh, used} {
		if _, err := h.s.start(h.ctx, tid, "tenant_created"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.s.extendTrial(h.ctx, h.cfg(), used, 3); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []uuid.UUID{fresh, used} {
		if err := mod.Seed(h.ctx, env.Deps, tid); err != nil {
			t.Fatal(err)
		}
	}
	if s := h.sub(fresh); s.PlanCode != "growth" || s.Status != StatusActive || len(h.invoices(fresh)) != 3 {
		t.Fatalf("fresh trial not converted: %+v", s)
	}
	if s := h.sub(used); s.Status != StatusTrialing || len(h.invoices(used)) != 0 {
		t.Fatalf("a used subscription was reset by the seeder: %+v", s)
	}
}

// tenant2 creates a BD workspace (identity registered: profiles and owners come from identity).
func (h *harness) tenant2(env *testkit.Env) uuid.UUID {
	h.t.Helper()
	tn, err := env.Deps.Platform.Tenancy.CreateTenant(h.ctx, tenancy.NewTenant{Slug: "s-" + ids.New().String()[28:], Name: "Seed shop"})
	if err != nil {
		h.t.Fatal(err)
	}
	return tn.ID
}

func TestPeriodicSweepJobProcessesTenantsThroughJobs(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	end := *h.view(tid).TrialEnd
	h.env.Clock.Set(end)
	if err := h.env.Deps.Jobs.EnsureSchedules(h.ctx); err != nil { // the worker does this at start
		t.Fatal(err)
	}
	n := 0
	for range 5 { // the sweep enqueues per-tenant jobs; run until the queue is drained
		n += h.env.RunJobs(t, JobSweep, JobTenant)
		if h.sub(tid).PlanCode == "free" {
			break
		}
		h.env.Clock.Advance(SweepInterval)
	}
	if s := h.sub(tid); s.PlanCode != "free" || s.Status != StatusActive || n == 0 {
		t.Fatalf("periodic sweep: %+v after %d job runs", s, n)
	}
}

func TestHooksRefuseForgeriesAndUnknownSimulators(t *testing.T) {
	h := newHarness(t)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(h.env.Tenant), map[string]any{"plan_code": "closer"}))
	post := func(name string, body []byte, sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/hooks/billing/simulator", bytes.NewReader(body))
		req.Header.Set(payment.SimProviderHeader, name)
		if sig != "" {
			req.Header.Set(payment.SimSignatureHeader, sig)
		}
		rec := httptest.NewRecorder()
		h.env.Handler.ServeHTTP(rec, req)
		return rec
	}
	ev := payment.Event{ID: "simevt_forged", Type: payment.EventPaymentSucceeded, Provider: payment.NameBkash, TenantID: h.env.Tenant,
		Owner: payment.OwnerBilling, Reference: res.Invoice.ID.String(), AttemptID: "simpay_whatever"}
	body, _ := json.Marshal(ev)
	if rec := post(payment.NameBkash, body, payment.SignTimestamped("attacker-key", h.env.Clock.Now(), body)); rec.Code != 401 {
		t.Fatalf("forged simulator webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := post(payment.NameBkash, body, ""); rec.Code != 401 {
		t.Fatalf("unsigned simulator webhook: %d", rec.Code)
	}
	if rec := post("../../etc", body, ""); rec.Code != 404 {
		t.Fatalf("unknown simulator name: %d", rec.Code)
	}
	if s := h.sub(h.env.Tenant); s.Status != StatusTrialing {
		t.Fatalf("a forged webhook changed state: %+v", s)
	}
	// a correctly signed simulator event that names an attempt of ANOTHER invoice is pulled and refused
	key := payment.SimulatorWebhookKey(h.env.Deps.Config.LinkSecret)
	if rec := post(payment.NameBkash, body, payment.SignTimestamped(key, h.env.Clock.Now(), body)); rec.Code != 200 {
		t.Fatalf("signed hint: %d %s", rec.Code, rec.Body)
	}
	if inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID); inv.Status != InvoiceOpen {
		t.Fatal("an unverifiable hint paid the invoice")
	}
	// the bKash hint endpoint needs a valid return token and only accepts this invoice's attempts
	if rec := h.do("GET", "/hooks/billing/bkash?paymentID=simpay_x&status=success&t=nope", "", nil); rec.Code != 404 {
		t.Fatalf("bkash hint without a token: %d", rec.Code)
	}
	ret := h.s.returnURL(h.cfg(), h.env.Tenant, targetInvoice, res.Invoice.ID, "")
	tok := pathAfter(t, ret, "/public/v1/billing/return/")
	page := res.NextAction.URL
	h.sim(payment.NameBkash).SetDeliverer(nil) // the payer approves but the webhook is lost …
	ss := h.complete(payment.NameBkash, page, payment.OutcomeApprove)
	h.env.Deps.Integr.SetPaymentDeliverer(nil)
	rec := h.do("GET", "/hooks/billing/bkash?t="+tok+"&paymentID="+ss.ID+"&status=success", "", nil)
	testkit.Status(t, rec, 200) // … the server-side hint pulls (bKash execute) and settles it
	if inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID); inv.Status != InvoicePaid {
		t.Fatalf("bkash hint did not settle the invoice: %+v", inv)
	}
}

func TestHealthReportsCountsAndMRR(t *testing.T) {
	h := newHarness(t)
	h.activate(h.env.Tenant, "growth")
	au := h.tenant("AU", "AUD")
	h.view(au)
	us := h.tenant("US", "USD")
	h.view(us)
	if _, err := h.s.setPlan(h.ctx, h.cfg(), us, "closer", "test"); err != nil {
		t.Fatal(err)
	}
	hl := h.mod.Health(h.ctx)
	if hl.Status != module.HealthOK {
		t.Fatalf("health %+v", hl)
	}
	counts := hl.Details["subscriptions"].(map[string]int)
	mrr := hl.Details["mrr_minor"].(map[string]int64)
	if counts[StatusActive] != 2 || counts[StatusTrialing] != 1 || mrr["BDT"] != 499_000 || mrr["USD"] != 1_200 || mrr["AUD"] != 0 {
		t.Fatalf("counts %v mrr %v", counts, mrr)
	}
	if hl.Details["integrations"] != "simulator" || hl.Details["stripe_configured"] != false {
		t.Fatalf("details %+v", hl.Details)
	}
	// broken catalog → degraded, and billing refuses to charge (503) rather than charge a wrong price
	h.setSettings(map[string]any{"free_plan": "growth"})
	if hl := h.mod.Health(h.ctx); hl.Status != module.HealthDegraded {
		t.Fatalf("invalid settings must degrade health: %+v", hl)
	}
	if rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "scale"}); rec.Code != 503 ||
		testkit.ProblemCode(rec) != "billing_settings_invalid" {
		t.Fatalf("checkout with invalid settings: %d %s", rec.Code, rec.Body)
	}
}

func TestRunDunningRefusesAsOfInProduction(t *testing.T) {
	mod := New().(*Module)
	env := testkit.NewWith(t, []module.Module{mod}, []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })})
	_, err := env.Deps.Platform.Registry.Invoke(t.Context(), module.ActionCall{Key: ActionRunDunning, Input: []byte(`{"as_of":"2030-01-01T00:00:00Z"}`)}, nil)
	if apperr.From(err).Code != "as_of_not_allowed" {
		t.Fatalf("as_of in production: %v", err)
	}
	if _, err := env.Deps.Platform.Registry.Invoke(t.Context(), module.ActionCall{Key: ActionRunDunning}, nil); err != nil {
		t.Fatalf("running the sweep now is allowed in production: %v", err)
	}
}

// On a disposable copy of the production stack (prod + simulator on a reserved test domain: the rehearsal and the E2E
// copy, config.Disposable) the sweep may move time; in live mode it never may, whatever the domain.
func TestRunDunningAsOfOnADisposableProductionCopy(t *testing.T) {
	disposable := func(c *config.Config) {
		c.Env, c.Alpha, c.PublicBaseURL = config.EnvProd, true, "https://pay.owletly.test:18443"
	}
	env := testkit.NewWith(t, []module.Module{New().(*Module)}, []testkit.Option{testkit.WithConfig(disposable)})
	if _, err := env.Deps.Platform.Registry.Invoke(t.Context(), module.ActionCall{Key: ActionRunDunning, Input: []byte(`{"as_of":"2030-01-01T00:00:00Z"}`)}, nil); err != nil {
		t.Fatalf("as_of on a disposable copy: %v", err)
	}
	live := testkit.NewWith(t, []module.Module{New().(*Module)}, []testkit.Option{testkit.WithConfig(disposable), testkit.WithIntegrationsMode(config.ModeLive)})
	_, err := live.Deps.Platform.Registry.Invoke(t.Context(), module.ActionCall{Key: ActionRunDunning, Input: []byte(`{"as_of":"2030-01-01T00:00:00Z"}`)}, nil)
	if apperr.From(err).Code != "as_of_not_allowed" {
		t.Fatalf("as_of in live mode on a test domain: %v", err)
	}
}

// run_dunning {tenant_id} takes only that workspace through its sweep steps (as_of included): an operator or the
// E2E suite moving one workspace weeks ahead must not renew, dun or suspend every other workspace on the stack.
func TestRunDunningForOneWorkspace(t *testing.T) {
	h := newHarness(t)
	a, b := h.env.Tenant, h.tenant("BD", "BDT")
	h.activate(a, "growth")
	h.activate(b, "growth")
	asOf := h.sub(a).CurrentPeriodEnd.Add(15 * 24 * time.Hour).UTC().Format(time.RFC3339)
	run := func(input string) sweepReport {
		t.Helper()
		out, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionRunDunning, Input: []byte(input)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.(sweepReport)
	}
	if rep := run(`{"as_of":"` + asOf + `","tenant_id":"` + b.String() + `"}`); rep.Tenants != 1 || rep.Actions["renewal"] != 1 {
		t.Fatalf("scoped run: %+v", rep)
	}
	if s := h.sub(b); s.Status != StatusSuspended || h.tenantRow(b).Status != tenancy.StatusSuspended {
		t.Fatalf("the scoped workspace was not taken through renewal and dunning: %+v", s)
	}
	if s := h.sub(a); s.Status != StatusActive || len(h.invoices(a)) != 1 || h.tenantRow(a).Status != tenancy.StatusActive {
		t.Fatalf("another workspace was touched by a scoped run: %+v (%d invoices)", s, len(h.invoices(a)))
	}
	// a workspace that needs nothing: an empty report, nothing else processed
	if rep := run(`{"as_of":"` + asOf + `","tenant_id":"` + uuid.NewString() + `"}`); rep.Tenants != 0 || len(rep.Actions) != 0 {
		t.Fatalf("unknown workspace: %+v", rep)
	}
	if s := h.sub(a); s.Status != StatusActive {
		t.Fatalf("unknown-workspace run touched %v: %+v", a, s)
	}
	// the input is validated by the manifest schema
	if _, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionRunDunning, Input: []byte(`{"tenant_id":"nope"}`)}, nil); err == nil {
		t.Fatal("a malformed tenant_id was accepted")
	}
	// without tenant_id every candidate is processed (unchanged behaviour)
	if rep := run(`{"as_of":"` + asOf + `"}`); rep.Actions["renewal"] != 1 {
		t.Fatalf("unscoped run: %+v", rep)
	}
	if s := h.sub(a); s.Status != StatusSuspended {
		t.Fatalf("unscoped run did not process the other workspace: %+v", s)
	}
}
