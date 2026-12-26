package billing

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// defaultSettings decodes the defaults the way the settings store would.
func defaultSettings(t *testing.T) Settings {
	t.Helper()
	raw, err := json.Marshal(settingsSpec().Defaults)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDefaultCatalogIsValidAndAProposal(t *testing.T) {
	cfg := defaultSettings(t)
	if err := cfg.validate(); err != nil {
		t.Fatalf("defaults invalid: %v %v", err, apperr.From(err).Meta)
	}
	c := cfg.Catalog
	if c.Status != CatalogProposal || c.ApprovedBy != "" {
		t.Fatalf("the price list must ship as a proposal for the founders: %+v", c.Status)
	}
	// N-06: the founders approved v2 (plans and tokens), never these v1 module prices: the status stays proposal, but the
	// note shown in the console and ops says it is the legacy catalogue superseded by v2.2, not "not approved by the founders"
	for _, note := range []string{c.Note, catalogView(cfg, "BDT", "BD", taxDecision{}).Note} {
		if !strings.Contains(note, "superseded") || !strings.Contains(note, "plans and tokens") || !strings.Contains(note, "Legacy") ||
			strings.Contains(note, "not approved by the founders") || strings.Contains(note, "D-1") {
			t.Fatalf("catalogue note %q", note)
		}
	}
	if got := c.coreCodes(); !slices.Equal(got, []string{"base"}) {
		t.Fatalf("core modules %v", got)
	}
	edu, ok := c.module("edu")
	if !ok || edu.Kind != ModuleFree || len(edu.Prices) != 0 {
		t.Fatalf("owlEDU must be free and optional (B-10): %+v", edu)
	}
	connect, ok := c.module("connect")
	if !ok || connect.Kind != ModulePaid {
		t.Fatalf("connect is a billable module (P2-14): %+v", connect)
	}
	pos, ok := c.module("pos")
	if !ok || pos.Availability != ModuleAvailable || !slices.Equal(pos.Modules, []string{"pos"}) {
		t.Fatalf("owlERP POS is its own module (NEW-7), on sale since the public beta's track B3: %+v", pos)
	}
	for _, m := range c.Modules {
		if m.Kind == ModuleFree {
			continue
		}
		for _, cur := range []string{"BDT", "USD", "AUD"} {
			if m.Prices[cur] <= 0 {
				t.Errorf("%s has no %s price", m.Code, cur)
			}
		}
	}
	if p, ok := cfg.modularPlan(); !ok || p.Code != PlanModules {
		t.Fatalf("modular plan %+v", p)
	}
	for _, code := range []string{"closer", "shield", "books_stock", "growth", "scale"} {
		if p, _ := cfg.plan(code); !p.Legacy {
			t.Errorf("plan %s should be marked legacy (ADR-0026 §5)", code)
		}
	}
	// tax-inclusive in every catalogue currency (P2-05) and BD VAT 5 % for IT-enabled services (P1-03)
	for _, cur := range []string{"BDT", "USD", "AUD"} {
		if !cfg.Tax.inclusive(cur) {
			t.Errorf("%s prices must be tax-inclusive", cur)
		}
	}
	if cfg.Tax.Rules["BD"].DomesticCode != "VAT5" {
		t.Errorf("BD domestic code %s, want VAT5 (P1-03)", cfg.Tax.Rules["BD"].DomesticCode)
	}
	if cfg.Reporting.Currency != "AUD" {
		t.Errorf("reporting currency %s, want AUD (P2-08)", cfg.Reporting.Currency)
	}
}

func TestCatalogValidationRules(t *testing.T) {
	base := defaultSettings(t)
	cases := map[string]func(c *Settings){
		"duplicate code": func(c *Settings) { c.Catalog.Modules = append(c.Catalog.Modules, c.Catalog.Modules[1]) },
		"no core":        func(c *Settings) { c.Catalog.Modules[0].Kind = ModulePaid },
		"priced free module": func(c *Settings) {
			m, i := findModule(c, "edu")
			m.Prices = map[string]int64{"BDT": 100}
			c.Catalog.Modules[i] = m
		},
		"missing currency": func(c *Settings) { m, i := findModule(c, "shield"); delete(m.Prices, "AUD"); c.Catalog.Modules[i] = m },
		"unknown requirement": func(c *Settings) {
			m, i := findModule(c, "closer")
			m.Requires = []string{"nope"}
			c.Catalog.Modules[i] = m
		},
		"requires cycle": func(c *Settings) {
			m, i := findModule(c, "checkout")
			m.Requires = []string{"closer"}
			c.Catalog.Modules[i] = m
		},
		"bundle dearer":         func(c *Settings) { c.Catalog.Bundles[0].Prices["BDT"] = 99_999_999 },
		"bundle of free":        func(c *Settings) { c.Catalog.Bundles[0].Modules = []string{"edu", "closer"} },
		"approved without name": func(c *Settings) { c.Catalog.Status = CatalogApproved },
		"two modular plans": func(c *Settings) {
			p, _ := c.plan(PlanModules)
			p.Code = "modules_two"
			c.Plans = append(c.Plans, p)
		},
		"pilot discount": func(c *Settings) { c.Catalog.Pilot.DiscountBps = 10001 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := defaultSettings(t)
			mutate(&cfg)
			if err := cfg.validate(); err == nil || apperr.From(err).Code != "billing_settings_invalid" {
				t.Fatalf("want billing_settings_invalid, got %v", err)
			}
		})
	}
	_ = base
}

func findModule(c *Settings, code string) (CatalogModule, int) {
	for i, m := range c.Catalog.Modules {
		if m.Code == code {
			return m, i
		}
	}
	return CatalogModule{}, -1
}

func TestQuoteAddsCoreRequirementsAndFreeModules(t *testing.T) {
	c := defaultSettings(t).Catalog
	q, err := c.quote(QuoteInput{Modules: []string{"closer"}, Currency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	codes := []string{}
	for _, l := range q.Lines {
		codes = append(codes, l.Code+":"+l.Reason)
	}
	want := []string{"base:core", "checkout:required", "closer:selected", "edu:free"}
	if !slices.Equal(codes, want) {
		t.Fatalf("lines %v, want %v", codes, want)
	}
	// base 1,490 + checkout 990 + closer 2,990 (no bundle without shield)
	if q.PriceMinor != 149_000+99_000+299_000 || q.ListMinor != q.PriceMinor || q.Bundle != nil {
		t.Fatalf("price %d list %d bundle %v", q.PriceMinor, q.ListMinor, q.Bundle)
	}
	if q.Lines[1].RequiredBy != "closer" {
		t.Fatalf("required_by %q", q.Lines[1].RequiredBy)
	}
	if !slices.Contains(q.Entitled, "edu") || !slices.Contains(q.Entitled, "books") || !slices.Contains(q.Entitled, "checkout") {
		t.Fatalf("entitled %v", q.Entitled)
	}
	if q.Limits[LimitAIConversations] != 1_000 || q.Limits[LimitSeats] != 3 {
		t.Fatalf("limits %v", q.Limits)
	}
	if !slices.Equal(q.Codes(), []string{"base", "checkout", "closer"}) {
		t.Fatalf("billed codes %v", q.Codes())
	}
}

func TestQuoteSwitchOffFreeModuleOnly(t *testing.T) {
	c := defaultSettings(t).Catalog
	q, err := c.quote(QuoteInput{SwitchOff: []string{"edu"}, Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Lines) != 1 || q.Lines[0].Code != "base" || slices.Contains(q.Entitled, "edu") || !slices.Equal(q.SwitchedOff, []string{"edu"}) {
		t.Fatalf("a one-person shop without owlEDU: %+v", q)
	}
	if _, err := c.quote(QuoteInput{SwitchOff: []string{"base"}, Currency: "USD"}); apperr.From(err).Code != "module_not_optional" {
		t.Fatalf("core switched off: %v", err)
	}
	if q, err := c.quote(QuoteInput{Modules: []string{"pos"}, Currency: "USD"}); err != nil || !slices.Contains(q.Entitled, "pos") {
		t.Fatalf("owlERP POS bought (B3): %+v %v", q, err)
	}
	soon := c
	soon.Modules = slices.Clone(c.Modules)
	for i := range soon.Modules {
		if soon.Modules[i].Code == "pos" {
			soon.Modules[i].Availability = ModuleComingSoon // the rule for a module still to come
		}
	}
	if _, err := soon.quote(QuoteInput{Modules: []string{"pos"}, Currency: "USD"}); apperr.From(err).Code != "module_not_available" {
		t.Fatalf("coming soon bought: %v", err)
	}
	if _, err := c.quote(QuoteInput{Modules: []string{"nope"}, Currency: "USD"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("unknown module: %v", err)
	}
	if _, err := c.quote(QuoteInput{Modules: []string{"shield"}, Currency: "EUR"}); apperr.From(err).Code != "currency_not_offered" {
		t.Fatalf("EUR: %v", err)
	}
	if _, err := c.quote(QuoteInput{Currency: "BDT", Interval: "week"}); err == nil {
		t.Fatal("week interval accepted")
	}
}

func TestQuoteBestBundleAndExactAllocation(t *testing.T) {
	c := defaultSettings(t).Catalog
	all := []string{"checkout", "closer", "shield", "connect", "pulse", "live", "play", "try"}
	q, err := c.quote(QuoteInput{Modules: all, Currency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	if q.Bundle == nil || q.Bundle.Code != "suite" {
		t.Fatalf("the suite saves most: %+v", q.Bundle)
	}
	if q.PriceMinor != 149_000+849_000 || q.BundleSavingMinor != q.ListMinor-q.PriceMinor {
		t.Fatalf("price %d (list %d, saving %d)", q.PriceMinor, q.ListMinor, q.BundleSavingMinor)
	}
	var sum int64
	for _, l := range q.Lines {
		sum += l.AmountMinor
		if l.Kind == ModulePaid && l.Bundle != "suite" {
			t.Errorf("%s not allocated to the bundle", l.Code)
		}
	}
	if sum != q.PriceMinor {
		t.Fatalf("lines %d ≠ price %d", sum, q.PriceMinor)
	}
	// a smaller bundle: social seller
	q2, err := c.quote(QuoteInput{Modules: []string{"closer", "shield"}, Currency: "AUD"})
	if err != nil {
		t.Fatal(err)
	}
	if q2.Bundle == nil || q2.Bundle.Code != "social_seller" || q2.PriceMinor != 2_900+8_900 {
		t.Fatalf("social seller %+v price %d", q2.Bundle, q2.PriceMinor)
	}
	// yearly: annual_months (10) months
	q3, err := c.quote(QuoteInput{Modules: []string{"shield"}, Currency: "USD", Interval: IntervalYear})
	if err != nil {
		t.Fatal(err)
	}
	if q3.PriceMinor != (1_900+2_500)*10 {
		t.Fatalf("yearly %d", q3.PriceMinor)
	}
}

func TestQuotePilotFreeUntilChargingThenDiscounted(t *testing.T) {
	c := defaultSettings(t).Catalog
	q, err := c.quote(QuoteInput{Modules: []string{"shield"}, Currency: "BDT", Pilot: true})
	if err != nil {
		t.Fatal(err)
	}
	if q.PriceMinor != 0 || q.PilotDiscountMinor != 149_000+199_000 {
		t.Fatalf("pilot before CF-24 must be free: %+v", q)
	}
	c.Pilot.Charging = true
	q, err = c.quote(QuoteInput{Modules: []string{"shield"}, Currency: "BDT", Pilot: true})
	if err != nil {
		t.Fatal(err)
	}
	if q.PriceMinor != (149_000+199_000)/2 || q.PilotDiscountMinor != (149_000+199_000)/2 {
		t.Fatalf("pilot at 50 %%: %+v", q)
	}
	var sum int64
	for _, l := range q.Lines {
		sum += l.AmountMinor
	}
	if sum != q.PriceMinor {
		t.Fatalf("lines %d ≠ price %d", sum, q.PriceMinor)
	}
}

func TestAllocateAndProrate(t *testing.T) {
	parts := allocate(1000, []int64{1, 1, 1})
	if parts[0]+parts[1]+parts[2] != 1000 || parts[0] != 334 {
		t.Fatalf("allocate %v", parts)
	}
	if p := allocate(7, []int64{0, 0}); p[0]+p[1] != 7 {
		t.Fatalf("zero weights %v", p)
	}
	day := 24 * time.Hour
	if got := prorate(30_000, 15*day, 30*day); got != 15_000 {
		t.Fatalf("half a period %d", got)
	}
	if got := prorate(100, 10*day, 30*day); got != 33 {
		t.Fatalf("a third, half up %d", got)
	}
	if prorate(-5, day, 30*day) != 0 || prorate(100, 0, 30*day) != 0 || prorate(100, 40*day, 30*day) != 100 {
		t.Fatal("prorate bounds")
	}
}

func TestEntitledByIsFailSafe(t *testing.T) {
	c := defaultSettings(t).Catalog
	mods, limits := c.entitledBy([]string{"closer", "removed_by_ops"}, []string{"edu"})
	for _, want := range []string{"books", "stock", "crm", "sales", "payments", "closer", "checkout", "removed_by_ops"} {
		if !slices.Contains(mods, want) {
			t.Errorf("missing %s in %v", want, mods)
		}
	}
	if slices.Contains(mods, "edu") {
		t.Errorf("edu switched off but entitled")
	}
	if limits[LimitAIConversations] != 1_000 {
		t.Errorf("limits %v", limits)
	}
}

func TestLegacyPlansMapToModules(t *testing.T) {
	cfg := defaultSettings(t)
	growth, _ := cfg.plan("growth")
	got := cfg.legacyCodes(growth)
	want := []string{"checkout", "closer", "shield", "pulse", "live", "play", "try"}
	if !slices.Equal(got, want) {
		t.Fatalf("growth → %v, want %v", got, want)
	}
	books, _ := cfg.plan("books_stock")
	if len(cfg.legacyCodes(books)) != 0 {
		t.Fatalf("books_stock is the base only: %v", cfg.legacyCodes(books))
	}
}

func TestQuoteTaxBDVAT5InclusivePerLine(t *testing.T) {
	cfg := defaultSettings(t)
	q, err := cfg.Catalog.quote(QuoteInput{Modules: []string{"shield"}, Currency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decideTax(cfg, taxpack.Builtin(), taxInput{Rail: "bkash", CustomerCountry: "BD", Currency: "BDT", On: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	tq, err := taxQuote(q, dec, "BD", cfg.IssuerBD.Name)
	if err != nil {
		t.Fatal(err)
	}
	// inclusive: the total is the price; VAT 5 % carved out per line (1,490 → 70.95; 1,990 → 94.76)
	if tq.TotalMinor != q.PriceMinor || tq.Tax.Code != "VAT5" || !tq.Tax.Inclusive || tq.TaxMinor != 7_095+9_476 {
		t.Fatalf("taxed quote %+v", tq)
	}
	if !strings.Contains(tq.Tax.Label, "5") || tq.Issuer != "Lumetrix · Owletly team" {
		t.Fatalf("label %q issuer %q", tq.Tax.Label, tq.Issuer)
	}
}
