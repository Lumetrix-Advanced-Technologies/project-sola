package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// legacyTax is the tax setting before the founders' answers of 2026-12-07 (BD VAT15, USD prices tax-exclusive), with
// extra price bases: the older tax tests pin it to keep their arithmetic. The new defaults (VAT5 for IT-enabled
// services, every price tax-inclusive, an AUD reporting total) are tested in catalog_test.go and here.
func legacyTax(basis map[string]any) map[string]any {
	b := map[string]any{"USD": BasisExclusive}
	for k, v := range basis {
		b[k] = v
	}
	return map[string]any{"price_basis": b, "rules": map[string]any{"BD": map[string]any{"domestic_code": "VAT15"}}}
}

// pinLegacyTaxDefaults pins legacyTax and the USD reporting total.
func (h *harness) pinLegacyTaxDefaults() {
	h.t.Helper()
	h.setSettings(map[string]any{"tax": legacyTax(nil), "reporting": map[string]any{"currency": "USD"}})
}

// buyModules runs the configurator for a BD workspace and pays its invoice through the bKash simulator.
func (h *harness) buyModules(tid uuid.UUID, body map[string]any) ModulesResult {
	h.t.Helper()
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(tid), body)
	res := testkit.StatusJSON[ModulesResult](h.t, rec, 200)
	if res.NextAction.Type == NextRedirect {
		h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	}
	return res
}

func (h *harness) items(tid uuid.UUID) map[string]Item {
	h.t.Helper()
	out := map[string]Item{}
	err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		items, err := h.s.st.items(h.ctx, tx, tid)
		for _, it := range items {
			out[it.Code] = it
		}
		return err
	})
	must.NoErr(h.t, err)
	return out
}

func TestBuyModulesOnTheBangladeshRail(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	// the quote previews a purchase, tax-inclusive, VAT 5 % (P1-03)
	rec := h.do("POST", "/v1/billing/quote", h.token(tid), map[string]any{"modules": []string{"closer"}})
	pq := testkit.StatusJSON[TenantQuoteResult](t, rec, 200)
	if pq.Preview.Kind != ChangePurchase || pq.Quote.TotalMinor != 149_000+99_000+299_000 || pq.Quote.Tax.Code != "VAT5" ||
		!pq.Quote.Tax.Inclusive || pq.Quote.Country != "BD" {
		t.Fatalf("quote %+v", pq)
	}
	res := h.buyModules(tid, map[string]any{"modules": []string{"closer"}})
	if res.Change.Kind != ChangePurchase || res.Invoice == nil || res.Invoice.Kind != KindSubscribe || res.Invoice.PlanCode != PlanModules ||
		len(res.Invoice.Lines) != 3 || res.Invoice.AmountMinor != 547_000 {
		t.Fatalf("purchase %+v", res)
	}
	codes := []string{}
	for _, l := range res.Invoice.Lines {
		codes = append(codes, l.Code)
		if l.TaxCode != "VAT5" || l.NetMinor+l.TaxMinor != l.AmountMinor {
			t.Fatalf("line tax %+v", l)
		}
	}
	if !slices.Equal(codes, []string{"base", "checkout", "closer"}) {
		t.Fatalf("lines %v", codes)
	}
	sub := h.sub(tid)
	if sub.PlanCode != PlanModules || sub.Status != StatusActive || sub.AmountMinor != 547_000 || sub.Interval != IntervalMonth {
		t.Fatalf("after payment %+v", sub)
	}
	items := h.items(tid)
	if len(items) != 3 || items["closer"].Status != ItemActive || items["checkout"].UnitAmountMinor != 99_000 {
		t.Fatalf("items %+v", items)
	}
	v := h.view(tid)
	if !slices.Contains(v.Entitlements.Modules, "closer") || !slices.Contains(v.Entitlements.Modules, "edu") ||
		slices.Contains(v.Entitlements.Modules, "shield") || v.Entitlements.Plan != PlanModules || len(v.Items) != 3 {
		t.Fatalf("entitlements %+v items %d", v.Entitlements, len(v.Items))
	}
	// the catalogue marks what the workspace has
	cat := testkit.JSON[CatalogView](t, h.do("GET", "/v1/billing/catalog", h.token(tid), nil))
	for _, m := range cat.Modules {
		want := slices.Contains([]string{"base", "checkout", "closer", "edu"}, m.Code)
		if m.Current != want {
			t.Errorf("catalogue %s current=%v", m.Code, m.Current)
		}
	}
	if cat.Status != CatalogProposal || cat.Currency != "BDT" || !cat.TaxInclusive {
		t.Fatalf("catalogue %+v", cat)
	}
}

func TestUpgradeProratedAndDowngradeAtPeriodEnd(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	sub := h.sub(tid)
	start, end := sub.CurrentPeriodStart, sub.CurrentPeriodEnd
	mid := start.Add(end.Sub(start) / 2)
	h.env.Clock.Set(mid)

	// add connect half way: charged at once for half the period (connect Tk 2,490 → Tk 1,245), started when paid
	res := h.buyModules(tid, map[string]any{"modules": []string{"shield", "connect"}})
	if res.Change.Kind != ChangeUpgrade || res.Invoice == nil || res.Invoice.Kind != KindUpgrade || res.Invoice.AmountMinor != 124_500 ||
		!res.Invoice.PeriodEnd.Equal(end) || len(res.Invoice.Lines) != 1 || res.Invoice.Lines[0].Code != "connect" {
		t.Fatalf("upgrade %+v invoice %+v", res.Change, res.Invoice)
	}
	items := h.items(tid)
	if items["connect"].Status != ItemActive || items["connect"].Source != SourceUpgrade {
		t.Fatalf("connect after paying the upgrade %+v", items)
	}
	sub = h.sub(tid)
	if sub.AmountMinor != 149_000+199_000+249_000 || !sub.CurrentPeriodEnd.Equal(end) {
		t.Fatalf("renewal price and period after upgrade %+v", sub)
	}

	// remove shield: it stays until the period ends and is not renewed
	res = h.buyModules(tid, map[string]any{"modules": []string{"connect"}})
	if res.Change.Kind != ChangeImmediate || !slices.Equal(res.Change.Removed, []string{"shield"}) || res.Change.RemoveAt == nil ||
		!res.Change.RemoveAt.Equal(end) || res.Invoice != nil {
		t.Fatalf("downgrade %+v", res.Change)
	}
	items = h.items(tid)
	if items["shield"].Status != ItemRemoving || h.sub(tid).AmountMinor != 149_000+249_000 {
		t.Fatalf("removing %+v amount %d", items["shield"], h.sub(tid).AmountMinor)
	}
	if !slices.Contains(h.view(tid).Entitlements.Modules, "shield") {
		t.Fatal("a module removed mid-period stays until the period ends")
	}
	// the renewal drops it and bills per module
	h.env.Clock.Set(end)
	h.runDunning()
	items = h.items(tid)
	if _, ok := items["shield"]; ok {
		t.Fatalf("shield renewed: %+v", items)
	}
	inv := h.invoices(tid)[0]
	if inv.Kind != KindRenewal || inv.PlanCode != PlanModules || inv.AmountMinor != 149_000+249_000 || len(inv.Lines) != 2 {
		t.Fatalf("renewal %+v", inv)
	}
	if slices.Contains(h.view(tid).Entitlements.Modules, "shield") {
		t.Fatal("shield still entitled after the period")
	}
	// audit trail of the change
	if h.auditCount("billing.subscription.modules_changed") < 1 || h.auditCount("billing.subscription.modules_upgraded") != 1 {
		t.Fatalf("audit modules_changed=%d upgraded=%d", h.auditCount("billing.subscription.modules_changed"), h.auditCount("billing.subscription.modules_upgraded"))
	}
}

func TestUnpaidUpgradeAddsNothingAndExpires(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	h.env.Clock.Set(h.sub(tid).CurrentPeriodStart.Add(24 * time.Hour))
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{"shield", "pulse"}})
	res := testkit.StatusJSON[ModulesResult](t, rec, 200)
	if res.Invoice == nil || res.Invoice.Kind != KindUpgrade {
		t.Fatalf("upgrade invoice %+v", res)
	}
	if _, ok := h.items(tid)["pulse"]; ok {
		t.Fatal("a module started before its upgrade was paid")
	}
	// a second click reuses the same open upgrade invoice
	again := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{"shield", "pulse"}}))
	if again.Invoice == nil || again.Invoice.ID != res.Invoice.ID {
		t.Fatalf("upgrade invoice not reused %+v", again.Invoice)
	}
	h.env.Clock.Set(h.env.Clock.Now().Add(8 * 24 * time.Hour))
	h.runDunning()
	for _, inv := range h.invoices(tid) {
		if inv.ID == res.Invoice.ID && (inv.Status != InvoiceVoid || inv.VoidReason != "expired") {
			t.Fatalf("unpaid upgrade not voided: %+v", inv)
		}
	}
	if h.sub(tid).Status != StatusActive {
		t.Fatal("an unpaid upgrade must never start dunning")
	}
}

func TestFreeModuleSwitchOffAndOwnerOnly(t *testing.T) {
	h := newHarness(t, stubModule{id: "edu", tier: "suite"}, stubModule{id: "shield", tier: "suite"})
	tid := h.env.Tenant
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	// owlEDU is free and optional (B-10): switching it off costs nothing and turns the module off at once
	res := h.buyModules(tid, map[string]any{"modules": []string{"shield"}, "switch_off": []string{"edu"}})
	if res.Change.Kind != ChangeImmediate || !slices.Equal(res.Change.SwitchedOff, []string{"edu"}) || res.Invoice != nil {
		t.Fatalf("switch off %+v", res.Change)
	}
	mods, err := h.env.Deps.Platform.Tenancy.Modules(h.ctx, tid)
	must.NoErr(t, err)
	if mods["edu"] {
		t.Fatal("edu still enabled after the owner switched it off")
	}
	if !mods["shield"] {
		t.Fatal("enforcement is off: paid modules are never switched by billing")
	}
	if slices.Contains(h.view(tid).Entitlements.Modules, "edu") {
		t.Fatal("edu still entitled")
	}
	// and back on
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	if mods, _ = h.env.Deps.Platform.Tenancy.Modules(h.ctx, tid); !mods["edu"] {
		t.Fatal("edu not switched back on")
	}
	// only the owner chooses modules; admins and accountants may read the catalogue and quote
	for _, role := range []string{rbac.Admin, rbac.Accountant} {
		tok := h.token(tid, role)
		testkit.Status(t, h.do("POST", "/v1/billing/subscription/modules", tok, map[string]any{"modules": []string{"shield"}}), 403)
		testkit.Status(t, h.do("GET", "/v1/billing/catalog", tok, nil), 200)
		testkit.Status(t, h.do("POST", "/v1/billing/quote", tok, map[string]any{"modules": []string{"shield"}}), 200)
	}
	testkit.Status(t, h.do("GET", "/v1/billing/catalog", h.token(tid, rbac.Sales), nil), 403)
}

func TestEnforcedEntitlementsFollowModules(t *testing.T) {
	h := newHarness(t, stubModule{id: "edu", tier: "suite"}, stubModule{id: "shield", tier: "suite"},
		stubModule{id: "connect", tier: "suite"}, stubModule{id: "notify", tier: "platform"})
	tid := h.env.Tenant
	h.setFlag(nil, FlagEnforceEntitlements, true)
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	mods, _ := h.env.Deps.Platform.Tenancy.Modules(h.ctx, tid)
	if !mods["shield"] || mods["connect"] || !mods["edu"] || !mods["notify"] || !mods[ModuleID] {
		t.Fatalf("enforced modules %v", mods)
	}
}

func TestLegacyPlanMovesToModulesAtRenewal(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "growth")
	end := h.sub(tid).CurrentPeriodEnd
	// the owner chooses modules: the paid growth period is kept, modules start at the renewal
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{"shield"}}))
	if res.Change.Kind != ChangeScheduled || res.Change.StartsAt == nil || !res.Change.StartsAt.Equal(end) || res.Invoice != nil {
		t.Fatalf("scheduled %+v", res.Change)
	}
	sub := h.sub(tid)
	if sub.PlanCode != "growth" || sub.PendingPlanCode != PlanModules || h.items(tid)["shield"].Status != ItemScheduled {
		t.Fatalf("pending %+v", sub)
	}
	if !slices.Contains(h.view(tid).Entitlements.Modules, "live") {
		t.Fatal("growth's modules stay until the period ends")
	}
	h.env.Clock.Set(end)
	h.runDunning()
	sub = h.sub(tid)
	inv := h.invoices(tid)[0]
	if sub.PlanCode != PlanModules || sub.AmountMinor != 149_000+199_000 || inv.PlanCode != PlanModules || inv.AmountMinor != 348_000 ||
		h.items(tid)["shield"].Status != ItemActive {
		t.Fatalf("renewed into modules %+v %+v", sub, inv)
	}
}

func TestMigrateLadderPlansAction(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "growth")
	other := h.tenant("BD", "BDT")
	h.view(other) // trialing: not paying, the owner chooses
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionMigrateToModules, nil, `{"dry_run":true}`))
	must.NoErr(t, err)
	rep := out.(map[string]any)
	if rep["counts"].(map[string]int)["would_schedule"] != 1 || h.sub(tid).PendingPlanCode != "" {
		t.Fatalf("dry run %+v", rep)
	}
	_, err = h.mod.RunAction(h.ctx, actionCall(ActionMigrateToModules, nil, `{}`))
	must.NoErr(t, err)
	sub := h.sub(tid)
	items := h.items(tid)
	if sub.PendingPlanCode != PlanModules || len(items) != 8 || items["live"].Status != ItemScheduled || items["live"].Source != SourceMigration {
		t.Fatalf("migrated %+v %+v", sub, items)
	}
	if len(h.notices(tid, "modules_scheduled")) != 1 {
		t.Fatal("the owner is told the new price")
	}
	if h.sub(other).PendingPlanCode != "" {
		t.Fatal("a trial was migrated")
	}
}

func TestPilotIsFreeUntilChargingAndOperatorActions(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	_, err := h.mod.RunAction(h.ctx, actionCall(ActionEnrolPilot, &tid, `{"modules":["closer","shield"],"reason":"design partner"}`))
	must.NoErr(t, err)
	sub := h.sub(tid)
	if sub.PilotUntil == nil || sub.PlanCode != PlanModules || sub.AmountMinor != 0 || sub.Status != StatusActive {
		t.Fatalf("pilot %+v", sub)
	}
	v := h.view(tid)
	if v.Pilot == nil || v.Pilot.Charging || !slices.Contains(v.Entitlements.Modules, "closer") {
		t.Fatalf("pilot view %+v", v.Pilot)
	}
	// nothing is invoiced while charging is off (CF-24)
	h.env.Clock.Set(sub.CurrentPeriodEnd)
	h.runDunning()
	if len(h.invoices(tid)) != 0 {
		t.Fatalf("pilot invoiced: %+v", h.invoices(tid))
	}
	// charging on: the next period costs half
	h.setSettings(map[string]any{"catalog": map[string]any{"pilot": map[string]any{"charging": true, "discount_bps": 5000, "months": 6}}})
	h.env.Clock.Set(h.sub(tid).CurrentPeriodEnd)
	h.runDunning()
	inv := h.invoices(tid)[0]
	if inv.AmountMinor != (149_000+479_000)/2 || inv.Kind != KindRenewal {
		t.Fatalf("pilot renewal at 50 %%: %+v", inv)
	}
	_, err = h.mod.RunAction(h.ctx, actionCall(ActionEndPilot, &tid, `{"reason":"pilot over"}`))
	must.NoErr(t, err)
	if s := h.sub(tid); s.PilotUntil == nil || s.PilotUntil.After(h.env.Clock.Now()) {
		t.Fatalf("pilot not ended %+v", s.PilotUntil)
	}
}

func TestAlphaPlanAndModularPlanGuards(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	// the modular plan is chosen on the configurator, never through the old plan endpoints
	rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": PlanModules})
	testkit.Status(t, rec, 422)
	for _, p := range testkit.JSON[map[string][]PlanView](t, h.do("GET", "/v1/billing/plans", h.token(tid), nil))["data"] {
		if p.Code == PlanModules {
			t.Fatal("the modular plan is listed on the plan ladder")
		}
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &tid, `{"plan_code":"modules"}`)); err == nil {
		t.Fatal("set_plan to modules accepted")
	}
	_, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &tid, `{"plan_code":"alpha"}`))
	must.NoErr(t, err)
	rec = h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{"shield"}})
	testkit.Status(t, rec, 409)
	if !strings.Contains(rec.Body.String(), "plan_managed_by_owletly") {
		t.Fatalf("alpha: %s", rec.Body)
	}
	// with the ladder retired, its plans are no longer sold (the workspace on one keeps it)
	h.setSettings(map[string]any{"catalog": map[string]any{"offer_legacy_plans": false}})
	other := h.tenant("BD", "BDT")
	rec = h.do("POST", "/v1/billing/subscription/checkout", h.token(other), map[string]any{"plan_code": "scale"})
	testkit.Status(t, rec, 403)
	for _, p := range testkit.JSON[map[string][]PlanView](t, h.do("GET", "/v1/billing/plans", h.token(other), nil))["data"] {
		if p.Code != "free" && p.Code != "growth" { // growth: the trial plan the workspace is on
			t.Fatalf("retired plan %s still listed", p.Code)
		}
	}
}

func TestPublicCatalogAndQuote(t *testing.T) {
	h := newHarness(t)
	rec := h.do("GET", "/public/v1/billing/catalog?country=AU", "", nil)
	cat := testkit.StatusJSON[CatalogView](t, rec, 200)
	if cat.Currency != "AUD" || cat.Country != "AU" || !cat.TaxInclusive || !strings.Contains(cat.TaxLabel, "GST") || len(cat.Bundles) != 3 ||
		cat.Status != CatalogProposal {
		t.Fatalf("AU catalogue %+v", cat)
	}
	rec = h.do("GET", "/public/v1/billing/quote?modules=closer,shield&country=AU", "", nil)
	q := testkit.StatusJSON[TaxedQuote](t, rec, 200)
	// base A$29 + social seller A$89, GST 10 % inclusive (1/11 per document)
	if q.TotalMinor != 11_800 || q.Tax.Code != "GST10" || q.TaxMinor != 1_073 || q.Bundle == nil {
		t.Fatalf("AU quote %+v", q)
	}
	rec = h.do("POST", "/public/v1/billing/quote", "", map[string]any{"modules": []string{"shield"}, "country": "US", "interval": "year"})
	q = testkit.StatusJSON[TaxedQuote](t, rec, 200)
	if q.Currency != "USD" || q.TaxMinor != 0 || q.Tax.Code != "GST_EXPORT" || q.TotalMinor != (1_900+2_500)*10 || q.MonthlyMinor != 3_667 {
		t.Fatalf("US yearly quote %+v", q)
	}
	// the POST is not cacheable: plain CORS, varying by Origin like every other route
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Origin") {
		t.Fatalf("POST quote CORS %v", rec.Header())
	}
	// the cacheable GETs answer "*" to every origin and do not vary by it, so one cached copy serves all (EDGE-9)
	for _, path := range []string{"/public/v1/billing/catalog?country=AU", "/public/v1/billing/quote?modules=closer&country=AU"} {
		for _, origin := range []string{"", "https://shop.example", "http://localhost:5173"} {
			var hdr []string
			if origin != "" {
				hdr = []string{"Origin", origin}
			}
			rec = h.env.Do(t, "GET", path, "", nil, hdr...)
			testkit.Status(t, rec, 200)
			if rec.Header().Get("Access-Control-Allow-Origin") != "*" || rec.Header().Get("Access-Control-Allow-Credentials") != "" ||
				strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Origin") || rec.Header().Get("Cache-Control") != "public, max-age=300" {
				t.Fatalf("%s from %q: %v", path, origin, rec.Header())
			}
		}
	}
	// "*" is for simple GETs (the SDK's publicCatalog sends only Accept): a GET that needs a preflight is answered by
	// the platform's CORS list, so a listed origin passes and any other gets no "*" (no OPTIONS route here; billing.md
	// §3.11.6, hosting-topology §8)
	for origin, want := range map[string]string{"http://localhost:5174": "http://localhost:5174", "https://shop.example": ""} {
		rec = h.env.Do(t, "OPTIONS", "/public/v1/billing/catalog?country=AU", "", nil,
			"Origin", origin, "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "x-request-id")
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != want || (want != "") != (rec.Code == 204) {
			t.Fatalf("preflight from %s: %d %v", origin, rec.Code, rec.Header())
		}
	}
	rec = h.do("GET", "/public/v1/billing/quote?modules=shield&country=BD&currency=USD", "", nil)
	testkit.Status(t, rec, 422) // country lock: Bangladesh is billed in BDT
	rec = h.do("GET", "/public/v1/billing/quote?modules=nope", "", nil)
	testkit.Status(t, rec, 400)
}
