package taxpack

import (
	"encoding/json"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
)

func ip(v int) *int { return &v }

func bp(v bool) *bool { return &v }

// C-LOCK-1: the regime is chosen by the country alone; unknown countries get UNCONFIGURED, never BD or AU.
func TestForCountryLock(t *testing.T) {
	cases := []struct{ country, code, tax string }{
		{"BD", RegimeBDVAT, "VAT"}, {"bd", RegimeBDVAT, "VAT"}, {" AU ", RegimeAUGST, "GST"},
		{"KE", RegimeUnconfigured, ""}, {"US", RegimeUnconfigured, ""}, {"GB", RegimeUnconfigured, ""}, {"", RegimeUnconfigured, ""},
	}
	for _, c := range cases {
		r := For(c.country)
		if r.Code != c.code || r.TaxName != c.tax || r.Country != NormCountry(c.country) {
			t.Errorf("%q: got %s/%s/%s", c.country, r.Code, r.TaxName, r.Country)
		}
		if CodeFor(c.country) != c.code {
			t.Errorf("CodeFor(%q) = %s", c.country, CodeFor(c.country))
		}
		if (c.code != RegimeUnconfigured) != r.Configured() {
			t.Errorf("%q: configured = %v", c.country, r.Configured())
		}
	}
	ke := For("KE")
	if len(ke.Rates) != 0 || len(ke.Warnings) == 0 || !strings.Contains(ke.Warnings[0], "KE") {
		t.Fatalf("unconfigured regime: %+v", ke)
	}
	if title, ti := ke.DocumentTitle(""); title != "Invoice" || ti {
		t.Fatalf("unconfigured title %q %v", title, ti)
	}
	if f := ke.Footer(); !strings.Contains(f, "Tax rules for KE are not configured") {
		t.Fatalf("footer %q", f)
	}
	// BUG-0498: every regime names both books tax accounts, and only BD's names say VAT or Mushak
	for _, r := range []Regime{For("BD"), For("AU"), ke, For("")} {
		for _, code := range []string{"2210", "1170"} {
			n := r.TaxAccountNames[code]
			if n == "" || (r.Code != RegimeBDVAT && (strings.Contains(n, "Mushak") || strings.Contains(n, "VAT"))) {
				t.Errorf("%s: tax account %s named %q", r.Code, code, n)
			}
		}
	}
	if got := Builtin().Countries(); !slices.Equal(got, []string{"AU", "BD"}) {
		t.Fatalf("countries %v", got)
	}
}

func TestCheckCode(t *testing.T) {
	bd, au, ke := For("BD"), For("AU"), For("KE")
	if r, err := bd.CheckCode(" vat15 ", ScopeSales); err != nil || r.RateBps != 1500 || r.Treatment != TreatmentTaxable {
		t.Fatalf("VAT15: %+v %v", r, err)
	}
	cases := []struct {
		r           Regime
		code, scope string
		want        string
		codeCountry string
	}{
		{bd, "GST10", ScopeSales, "tax_country_locked", "AU"},
		{au, "VAT15", "", "tax_country_locked", "BD"},
		{au, "VAT15P", ScopePurchase, "tax_country_locked", "BD"},
		{bd, "FOO", "", "tax_country_locked", ""},
		{bd, "VAT15P", ScopeSales, "tax_scope_mismatch", ""},
		{ke, "VAT15", ScopeSales, "tax_regime_unconfigured", ""},
		{ke, "GST10", "", "tax_regime_unconfigured", ""},
	}
	for _, c := range cases {
		_, err := c.r.CheckCode(c.code, c.scope)
		e := apperr.From(err)
		if e.Code != c.want || e.Status() != 422 {
			t.Errorf("%s/%s: got %v", c.r.Code, c.code, err)
			continue
		}
		if c.codeCountry != "" && e.Meta["code_country"] != c.codeCountry {
			t.Errorf("%s/%s: meta %v", c.r.Code, c.code, e.Meta)
		}
	}
	// codes are disjoint across regimes (the lock relies on it)
	seen := map[string]string{}
	for _, r := range Builtin().All() {
		for _, x := range r.Rates {
			if other, ok := seen[x.Code]; ok {
				t.Fatalf("code %s in %s and %s", x.Code, other, r.Code)
			}
			seen[x.Code] = r.Code
		}
	}
}

// Worked examples (kb/legal/tax-per-market.md §3.5, §4.3, §7).
func TestComputeTable(t *testing.T) {
	bd, au := For("BD"), For("AU")
	cases := []struct {
		name               string
		r                  Regime
		doc                Document
		net, tax           int64
		lineTax            []int64
		reverse            int64
		wantLevel, wantErr string
	}{
		{name: "BD 15% exclusive Tk 1,000", r: bd, doc: Document{Lines: []Line{{Code: "VAT15", AmountMinor: 100000}}}, net: 100000, tax: 15000},
		{name: "BD 15% inclusive Tk 1,150", r: bd, doc: Document{Inclusive: true, Lines: []Line{{Code: "VAT15", AmountMinor: 115000}}}, net: 100000, tax: 15000},
		{name: "BD MRP Tk 1,490 incl. VAT", r: bd, doc: Document{Inclusive: true, Lines: []Line{{Code: "VAT15", AmountMinor: 149000}}}, net: 129565, tax: 19435},
		{name: "BD 7.5% trading stage Tk 333.33", r: bd, doc: Document{Lines: []Line{{Code: "VAT7_5", AmountMinor: 33333}}}, net: 33333, tax: 2500},
		{name: "BD 5% half poisha rounds up", r: bd, doc: Document{Lines: []Line{{Code: "VAT5", AmountMinor: 10}}}, net: 10, tax: 1},
		{name: "BD export zero-rated", r: bd, doc: Document{Lines: []Line{{Code: "VAT0", AmountMinor: 500000}}}, net: 500000, tax: 0},
		{name: "BD exempt", r: bd, doc: Document{Inclusive: true, Lines: []Line{{Code: "VATEX", AmountMinor: 77700}}}, net: 77700, tax: 0},
		{name: "BD multi-rate per line", r: bd, doc: Document{Lines: []Line{{Code: "VAT15", AmountMinor: 100000}, {Code: "VAT5", AmountMinor: 20000},
			{Code: "VATEX", AmountMinor: 5000}, {Code: "", AmountMinor: 6000}}}, net: 131000, tax: 16000, lineTax: []int64{15000, 1000, 0, 0}},
		{name: "BD credit line mirrors", r: bd, doc: Document{Lines: []Line{{Code: "VAT5", AmountMinor: -10}}}, net: -10, tax: -1},
		{name: "AU A$10.05 GST 100.5c rounds up (ATO 0.5c up)", r: au, doc: Document{Lines: []Line{{Code: "GST10", AmountMinor: 1005}}}, net: 1005, tax: 101},
		{name: "AU A$110 incl. GST", r: au, doc: Document{Inclusive: true, Lines: []Line{{Code: "GST10", AmountMinor: 11000}}}, net: 10000, tax: 1000},
		{name: "AU total invoice rule: 3 × 5c", r: au, doc: Document{Lines: []Line{{Code: "GST10", AmountMinor: 5}, {Code: "GST10", AmountMinor: 5},
			{Code: "GST10", AmountMinor: 5}}}, net: 15, tax: 2, lineTax: []int64{1, 1, 0}, wantLevel: LevelPerDocument},
		{name: "AU taxable supply rule: 3 × 5c per line", r: au, doc: Document{Level: LevelPerLine, Lines: []Line{{Code: "GST10", AmountMinor: 5},
			{Code: "GST10", AmountMinor: 5}, {Code: "GST10", AmountMinor: 5}}}, net: 15, tax: 3, lineTax: []int64{1, 1, 1}, wantLevel: LevelPerLine},
		{name: "AU mixed: GST, GST-free, export", r: au, doc: Document{Inclusive: true, Lines: []Line{{Code: "GST10", AmountMinor: 5500},
			{Code: "GST_FREE", AmountMinor: 1200}, {Code: "GST_EXPORT", AmountMinor: 9900}, {Code: "GST10", AmountMinor: 3300}}},
			net: 19100, tax: 800, lineTax: []int64{500, 0, 0, 300}},
		{name: "AU reverse charge (Div 84)", r: au, doc: Document{Scope: ScopePurchase, Lines: []Line{{Code: "GST10_RC", AmountMinor: 250000}}}, net: 250000, tax: 0, reverse: 25000},
		{name: "AU credit lines per document", r: au, doc: Document{Lines: []Line{{Code: "GST10", AmountMinor: -1005}, {Code: "GST10", AmountMinor: -1005}}}, net: -2010, tax: -201},
		{name: "BD cannot use GST", r: bd, doc: Document{Lines: []Line{{Code: "GST10", AmountMinor: 100}}}, wantErr: "tax_country_locked"},
		{name: "AU cannot use VAT", r: au, doc: Document{Lines: []Line{{Code: "VAT15", AmountMinor: 100}}}, wantErr: "tax_country_locked"},
		{name: "unconfigured untaxed ok", r: For("KE"), doc: Document{Lines: []Line{{AmountMinor: 100}}}, net: 100, tax: 0},
		{name: "unconfigured no codes", r: For("KE"), doc: Document{Lines: []Line{{Code: "VAT15", AmountMinor: 100}}}, wantErr: "tax_regime_unconfigured"},
		{name: "scope enforced", r: bd, doc: Document{Scope: ScopeSales, Lines: []Line{{Code: "VAT15P", AmountMinor: 100}}}, wantErr: "tax_scope_mismatch"},
	}
	for _, c := range cases {
		res, err := c.r.Compute(c.doc)
		if c.wantErr != "" {
			if !apperr.HasCode(err, c.wantErr) {
				t.Errorf("%s: want %s, got %v", c.name, c.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if res.NetMinor != c.net || res.TaxMinor != c.tax || res.GrossMinor != c.net+c.tax || res.ReverseChargeMinor != c.reverse {
			t.Errorf("%s: net %d tax %d gross %d reverse %d", c.name, res.NetMinor, res.TaxMinor, res.GrossMinor, res.ReverseChargeMinor)
		}
		if c.wantLevel != "" && res.Level != c.wantLevel {
			t.Errorf("%s: level %s", c.name, res.Level)
		}
		var sum, gross int64
		for i, l := range res.Lines {
			if l.NetMinor+l.TaxMinor != l.GrossMinor {
				t.Errorf("%s: line %d does not add up", c.name, i)
			}
			if c.doc.Inclusive && l.GrossMinor != c.doc.Lines[i].AmountMinor {
				t.Errorf("%s: inclusive line %d gross %d", c.name, i, l.GrossMinor)
			}
			if c.lineTax != nil && l.TaxMinor != c.lineTax[i] {
				t.Errorf("%s: line %d tax %d want %d", c.name, i, l.TaxMinor, c.lineTax[i])
			}
			sum += l.TaxMinor
			gross += l.GrossMinor
		}
		var byTax int64
		for _, ct := range res.ByCode {
			byTax += ct.TaxMinor
		}
		if sum != res.TaxMinor || byTax != res.TaxMinor || gross != res.GrossMinor {
			t.Errorf("%s: totals do not equal Σ lines", c.name)
		}
	}
}

func TestRoundingModes(t *testing.T) {
	cases := []struct {
		n, d     int64
		up, even int64
	}{
		{5, 10, 1, 0}, {15, 10, 2, 2}, {25, 10, 3, 2}, {-5, 10, -1, 0}, {-15, 10, -2, -2}, {14, 10, 1, 1}, {16, 10, 2, 2}, {0, 7, 0, 0},
	}
	for _, c := range cases {
		up, _ := RoundDiv(big.NewInt(c.n), big.NewInt(c.d), RoundHalfUp)
		even, _ := RoundDiv(big.NewInt(c.n), big.NewInt(c.d), RoundHalfEven)
		if up != c.up || even != c.even {
			t.Errorf("%d/%d: up %d even %d", c.n, c.d, up, even)
		}
	}
	// the S4 one-cent case from tax-per-market §7.1: banker's rounding gives A$1.00, the ATO rule A$1.01
	if _, tax, _ := TaxOn(1005, 1000, false, RoundHalfEven); tax != 100 {
		t.Fatalf("half even %d", tax)
	}
	if _, tax, _ := TaxOn(1005, 1000, false, RoundHalfUp); tax != 101 {
		t.Fatalf("half up %d", tax)
	}
	if _, _, err := TaxOn(1, 10001, false, RoundHalfUp); err == nil {
		t.Fatal("rate out of range accepted")
	}
	for _, doc := range []Document{
		{Lines: []Line{{Code: "GST10", AmountMinor: math.MaxInt64 - 5}}},                                    // net + tax
		{Lines: []Line{{Code: "GST10", AmountMinor: math.MaxInt64 - 5}, {Code: "GST10", AmountMinor: 10}}},  // Σ per document
		{Lines: []Line{{Code: "GST_FREE", AmountMinor: math.MaxInt64}, {Code: "GST_FREE", AmountMinor: 1}}}, // Σ lines
		{Level: LevelPerLine, Lines: []Line{{Code: "GST10", AmountMinor: math.MinInt64 + 5}}},               // negative
	} {
		if _, err := For("AU").Compute(doc); !apperr.HasCode(err, "tax_amount_overflow") {
			t.Fatalf("overflow %+v: %v", doc.Lines, err)
		}
	}
	if PercentLabel(750) != "7.5%" || PercentLabel(1500) != "15%" || PercentLabel(1025) != "10.25%" {
		t.Fatal("percent label")
	}
}

func TestDefaultsAndDocuments(t *testing.T) {
	bd, au := For("BD"), For("AU")
	cases := []struct {
		r                 Regime
		status, sales, pu string
		title             string
		taxInvoice        bool
	}{
		{bd, BDRegisteredVAT, "VAT15", "VAT15P", "Tax Invoice", true},
		{bd, BDRegisteredStartupExe, "VATEX", "VATEXP", "Tax Invoice", true},
		{bd, BDBelowEnlistment, "", "", "Invoice", false},
		{bd, BDEnlistedTurnoverTax, "", "", "Invoice", false},
		{bd, "", "", "", "Invoice", false},
		{au, AURegisteredGST, "GST10", "GST10P", "Tax invoice", true},
		{au, AUNotRegistered, "", "", "Invoice", false},
	}
	for _, c := range cases {
		st, ok := c.r.RegStatus(c.status)
		if !ok || st.DefaultSalesCode != c.sales || st.DefaultPurchaseCode != c.pu {
			t.Errorf("%s/%s: %+v", c.r.Code, c.status, st)
		}
		if title, ti := c.r.DocumentTitle(c.status); title != c.title || ti != c.taxInvoice {
			t.Errorf("%s/%s: title %q %v", c.r.Code, c.status, title, ti)
		}
		if c.sales != "" {
			if _, err := c.r.CheckCode(c.sales, ScopeSales); err != nil {
				t.Errorf("default %s not a sales code: %v", c.sales, err)
			}
		}
	}
	if err := bd.ValidateStatus(AURegisteredGST); err == nil {
		t.Fatal("AU status accepted for BD")
	}
	if err := For("KE").ValidateStatus(BDRegisteredVAT); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("unconfigured status: %v", err)
	}
	if !bd.PricesInclusive || !au.PricesInclusive || bd.Invoice.Form != "Mushak-6.3" || au.Invoice.Form != "" {
		t.Fatal("inclusive / form")
	}
	// buyer details: BD above Tk 25,000; AU A$1,000 or more
	if bd.Invoice.BuyerDetailsRequired(2500000) || !bd.Invoice.BuyerDetailsRequired(2500001) {
		t.Fatal("BD buyer threshold")
	}
	if au.Invoice.BuyerDetailsRequired(99999) || !au.Invoice.BuyerDetailsRequired(100000) {
		t.Fatal("AU buyer threshold")
	}
	// rate-only callers (sales order lines)
	for _, c := range []struct {
		r     Regime
		scope string
		bps   int
		code  string
		ok    bool
	}{
		{bd, ScopeSales, 1500, "VAT15", true}, {bd, ScopeSales, 0, "VATEX", true}, {bd, ScopeSales, 750, "VAT7_5", true},
		{bd, ScopePurchase, 1500, "VAT15P", true}, {bd, ScopeSales, 1000, "", false},
		{au, ScopeSales, 1000, "GST10", true}, {au, ScopeSales, 0, "GST_FREE", true}, {au, ScopePurchase, 1000, "GST10P", true},
		{au, ScopeSales, 1500, "", false}, {For("KE"), ScopeSales, 0, "", false},
	} {
		r, ok := c.r.CodeForRate(c.scope, c.bps)
		if ok != c.ok || r.Code != c.code {
			t.Errorf("%s %s %d: %s %v", c.r.Code, c.scope, c.bps, r.Code, ok)
		}
	}
	// seeds: BD gains VAT7_5 / VAT7_5P (C-BD-1); AU seeds the research list (C-AU-1), not the non-creditable code
	var bdSeed, auSeed []string
	for _, x := range bd.SeedRates() {
		bdSeed = append(bdSeed, x.Code)
	}
	for _, x := range au.SeedRates() {
		auSeed = append(auSeed, x.Code)
	}
	if !slices.Equal(bdSeed, []string{"VAT15", "VAT7_5", "VAT5", "VAT0", "VATEX", "VAT15P", "VAT7_5P", "VAT5P", "VATEXP"}) {
		t.Fatalf("BD seed %v", bdSeed)
	}
	if !slices.Equal(auSeed, []string{"GST10", "GST_FREE", "GST_EXPORT", "INPUT_TAXED", "GST10P", "GST10_CAP", "GST_FREE_P"}) {
		t.Fatalf("AU seed %v", auSeed)
	}
	// every rate carries provenance; taxable rates name a tax account; nothing is adviser-verified yet
	for _, r := range Builtin().All() {
		for _, x := range r.Rates {
			if x.Confidence == "" || x.VerifiedByAdviser {
				t.Errorf("%s: provenance %+v", x.Code, x.Provenance)
			}
			if x.Treatment == TreatmentTaxable && x.AccountCode == "" {
				t.Errorf("%s: taxable without account", x.Code)
			}
			if zeroTreatments[x.Treatment] && x.RateBps != 0 {
				t.Errorf("%s: zero treatment with a rate", x.Code)
			}
		}
	}
}

func TestRegistryIsolation(t *testing.T) {
	r := For("BD")
	r.Rates[0].RateBps = 1
	r.Rates[0].ReturnLabels[0] = "x"
	r.TaxAccountNames["2210"] = "x"
	again := For("BD")
	if again.Rates[0].RateBps != 1500 || again.Rates[0].ReturnLabels[0] != "9.1-note-4" || again.TaxAccountNames["2210"] == "x" {
		t.Fatal("registry data leaked through a returned regime")
	}
}

func TestOverrides(t *testing.T) {
	ov := Overrides{"BD": {"VAT15": {RateBps: ip(1600), EffectiveFrom: "2027-07-01", SourceURL: "https://nbr.gov.bd/example",
		VerifiedAt: "2027-06-01", Confidence: ConfidenceHigh}, "VAT5": {Note: "adviser reviewed", VerifiedByAdviser: bp(true)}}}
	reg, err := NewRegistry(ov)
	if err != nil {
		t.Fatal(err)
	}
	bd := reg.For("BD")
	vat15, _ := bd.Rate("VAT15")
	if vat15.RateBps != 1600 || vat15.PreviousRateBps == nil || *vat15.PreviousRateBps != 1500 || !vat15.Overridden || vat15.VerifiedByAdviser {
		t.Fatalf("override: %+v", vat15)
	}
	if vat15.BpsOn("2027-06-30") != 1500 || vat15.BpsOn("2027-07-01") != 1600 || vat15.BpsOn("") != 1600 {
		t.Fatal("effective dating")
	}
	if bd.At("2027-01-01").Rates[0].RateBps != 1500 {
		t.Fatal("At before the change")
	}
	for _, c := range []struct {
		on  string
		tax int64
	}{{"2027-06-30", 15000}, {"2027-07-01", 16000}} {
		res, err := bd.Compute(Document{On: c.on, Lines: []Line{{Code: "VAT15", AmountMinor: 100000}}})
		if err != nil || res.TaxMinor != c.tax {
			t.Fatalf("on %s: %d %v", c.on, res.TaxMinor, err)
		}
	}
	vat5, _ := bd.Rate("VAT5")
	if !vat5.VerifiedByAdviser || vat5.RateBps != 500 || vat5.Note != "adviser reviewed" {
		t.Fatalf("metadata override %+v", vat5)
	}
	if For("BD").Rates[0].RateBps != 1500 || reg.For("AU").Rates[0].Overridden {
		t.Fatal("built-in registry or other country changed")
	}
	if got := reg.Overrides(); got["BD"]["VAT15"].RateBps == nil {
		t.Fatal("overrides not kept")
	}
	// an immediate change keeps no previous rate
	reg2, err := NewRegistry(Overrides{"AU": {"GST10": {RateBps: ip(1100), SourceRef: "hypothetical"}}})
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := reg2.For("AU").Rate("GST10"); g.RateBps != 1100 || g.PreviousRateBps != nil || g.BpsOn("2000-01-01") != 1100 {
		t.Fatalf("immediate override %+v", g)
	}

	bad := []struct {
		ov    Overrides
		field string
		code  string
	}{
		{Overrides{"AU": {"VAT15": {RateBps: ip(1500), SourceRef: "x"}}}, "tax_rate_overrides.AU.VAT15", "tax_country_locked"},
		{Overrides{"BD": {"GST10": {Note: "x"}}}, "tax_rate_overrides.BD.GST10", "tax_country_locked"},
		{Overrides{"BD": {"FOO": {}}}, "tax_rate_overrides.BD.FOO", "tax_country_locked"},
		{Overrides{"KE": {"VAT16": {}}}, "tax_rate_overrides.KE", "tax_regime_unconfigured"},
		{Overrides{"BD": {"VATEX": {RateBps: ip(500), SourceRef: "x"}}}, "tax_rate_overrides.BD.VATEX.rate_bps", "out_of_range"},
		{Overrides{"BD": {"VAT15": {RateBps: ip(0), SourceRef: "x"}}}, "tax_rate_overrides.BD.VAT15.rate_bps", "out_of_range"},
		{Overrides{"BD": {"VAT15": {RateBps: ip(1600)}}}, "tax_rate_overrides.BD.VAT15.source_url", "source_required"},
		{Overrides{"BD": {"VAT15": {EffectiveFrom: "1 July"}}}, "tax_rate_overrides.BD.VAT15.effective_from", "invalid"},
		{Overrides{"BD": {"VAT15": {Confidence: "certain"}}}, "tax_rate_overrides.BD.VAT15.confidence", "invalid"},
		{Overrides{"BD": {"VAT15": {SourceURL: "nbr.gov.bd"}}}, "tax_rate_overrides.BD.VAT15.source_url", "invalid"},
	}
	for _, c := range bad {
		_, err := NewRegistry(c.ov)
		e := apperr.From(err)
		found := false
		for _, f := range e.Fields {
			if f.Field == c.field && f.Code == c.code {
				found = true
			}
		}
		if !found {
			t.Errorf("%v: want %s %s, got %v %+v", c.ov, c.field, c.code, err, e.Fields)
		}
	}
	if reg, err := NewRegistry(nil); err != nil || reg != Builtin() {
		t.Fatal("empty overrides should return the built-in registry")
	}
}

// The settings schema refuses the same overrides (an ops write is validated against it).
func TestOverridesSchema(t *testing.T) {
	sch, err := jsonschemax.Compile("tax_rate_overrides", OverridesSchema())
	if err != nil {
		t.Fatal(err)
	}
	decode := func(s string) any {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ok := []string{
		`{}`,
		`{"BD":{"VAT15":{"rate_bps":1600,"effective_from":"2027-07-01","source_url":"https://nbr.gov.bd/x","verified_at":"2027-06-01","confidence":"high"}}}`,
		`{"AU":{"GST10":{"verified_by_adviser":true,"note":"reviewed by agent"}}}`,
		`{"BD":{"VAT0":{"rate_bps":0,"source_ref":"s.21"}}}`,
	}
	for _, s := range ok {
		if err := sch.Validate(decode(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	bad := []string{
		`{"AU":{"VAT15":{"rate_bps":1500,"source_ref":"x"}}}`,         // country lock
		`{"BD":{"GST10":{"note":"x"}}}`,                               // country lock
		`{"KE":{"VAT16":{}}}`,                                         // no regime
		`{"BD":{"VATEX":{"rate_bps":500,"source_ref":"x"}}}`,          // exempt stays 0
		`{"BD":{"VAT15":{"rate_bps":0,"source_ref":"x"}}}`,            // taxable stays > 0
		`{"BD":{"VAT15":{"rate_bps":1600}}}`,                          // source required
		`{"BD":{"VAT15":{"effective_from":"July 2027"}}}`,             // date
		`{"BD":{"VAT15":{"rate_bps":1600,"source_ref":"x","foo":1}}}`, // unknown key
	}
	for _, s := range bad {
		if err := sch.Validate(decode(s)); err == nil {
			t.Errorf("%s accepted", s)
		}
		var ov Overrides
		if err := json.Unmarshal([]byte(s), &ov); err == nil && !strings.Contains(s, `"foo"`) {
			if err := ov.Validate(); err == nil {
				t.Errorf("%s: Go validation accepted", s)
			}
		}
	}
	// BUG-0555: a taxable rate change is written with the date it applies from (books.tax_rate_switch, which moves the
	// codes stored in merchants' books, only sees dated changes; an immediate correction is dated today). Reading stays
	// lenient: an undated override stored before keeps applying, never a fall-back to the built-in rates.
	// BUG-1022: the date is the settings check RateDated on each taxable code ("x-check"), not JSON Schema: settings
	// validate the whole merged document on every write, so a schema rule let one stored undated override refuse every
	// books settings write. The schema accepts the stored override; the check refuses the code when a write sets it.
	undated := `{"BD":{"VAT15":{"rate_bps":1600,"source_ref":"x"}}}`
	if err := sch.Validate(decode(undated)); err != nil {
		t.Errorf("the schema must accept a stored undated override (the date is the x-check): %v", err)
	}
	props := func(n any) map[string]any { return n.(map[string]any)["properties"].(map[string]any) }
	codes := props(props(OverridesSchema())["BD"])
	if codes["VAT15"].(map[string]any)["x-check"] != CheckRateDated || codes["VAT5"].(map[string]any)["x-check"] != CheckRateDated {
		t.Errorf("taxable codes carry no date check: %v", codes["VAT15"])
	}
	if _, ok := codes["VATEX"].(map[string]any)["x-check"]; ok {
		t.Errorf("a 0 %% code cannot change and needs no date: %v", codes["VATEX"])
	}
	if msg := RateDated(decode(undated).(map[string]any)["BD"].(map[string]any)["VAT15"], time.Time{}); !strings.Contains(msg, "effective_from") {
		t.Errorf("an undated rate change was not refused on effective_from: %q", msg)
	}
	for _, ok := range []string{`{"rate_bps":1600,"effective_from":"2027-07-01","source_ref":"x"}`, `{"note":"reviewed"}`, `{"verified_by_adviser":true}`} {
		if msg := RateDated(decode(ok), time.Time{}); msg != "" {
			t.Errorf("%s refused: %q", ok, msg)
		}
	}
	var stored Overrides
	if err := json.Unmarshal([]byte(undated), &stored); err != nil || stored.Validate() != nil {
		t.Errorf("a stored undated override must still read: %v %v", err, stored.Validate())
	}
	if err := sch.Validate(decode(`{"AU":{"GST10":{"rate_bps":1100,"effective_from":"2026-12-13","source_ref":"x"}}}`)); err != nil {
		t.Errorf("a rate change dated today: %v", err)
	}
	ov, err := ParseOverrides(decode(ok[1]))
	if err != nil || *ov["BD"]["VAT15"].RateBps != 1600 {
		t.Fatalf("parse: %v %+v", err, ov)
	}
	if ov, err := ParseOverrides(nil); err != nil || len(ov) != 0 {
		t.Fatal("parse nil")
	}
}

// The Go data must match the research JSON (kb/legal/tax-regimes.proposed.json): same codes, rates, scopes and seed
// lists; Go-only codes are engine extras and never seeded.
func TestParityWithResearchJSON(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "..", "kb", "legal", "tax-regimes.proposed.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("research JSON not found: %v", err)
	}
	var doc struct {
		Regimes []struct {
			Country    string `json:"country"`
			RegimeCode string `json:"regime_code"`
			Rates      []struct {
				Code    string `json:"code"`
				RateBps int    `json:"rate_bps"`
				Scope   string `json:"scope"`
			} `json:"rates"`
			DefaultInclusive bool `json:"default_inclusive"`
			Rounding         struct {
				Mode string `json:"mode"`
			} `json:"rounding"`
			Invoice struct {
				Title                      string `json:"title"`
				BuyerDetailsThresholdMinor int64  `json:"buyer_details_threshold_minor"`
			} `json:"invoice"`
			MerchantDefaults struct {
				CodesToSeed []string           `json:"codes_to_seed"`
				ByStatus    map[string]*string `json:"default_sales_code_by_status"`
			} `json:"merchant_defaults"`
		} `json:"regimes"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Regimes) != len(Builtin().Countries()) {
		t.Fatalf("research has %d regimes, Go %d", len(doc.Regimes), len(Builtin().Countries()))
	}
	for _, jr := range doc.Regimes {
		r := For(jr.Country)
		if r.Code != jr.RegimeCode || r.PricesInclusive != jr.DefaultInclusive || r.Rounding.Mode != jr.Rounding.Mode ||
			r.Invoice.TaxInvoiceTitle != jr.Invoice.Title || r.Invoice.BuyerDetailsThresholdMinor != jr.Invoice.BuyerDetailsThresholdMinor {
			t.Errorf("%s: regime header differs", jr.Country)
		}
		jsonCodes := map[string]bool{}
		for _, jx := range jr.Rates {
			jsonCodes[jx.Code] = true
			x, ok := r.Rate(jx.Code)
			if !ok || x.RateBps != jx.RateBps || x.Scope != jx.Scope {
				t.Errorf("%s %s: Go %+v", jr.Country, jx.Code, x)
			}
		}
		for _, x := range r.Rates {
			if !jsonCodes[x.Code] && x.Seed {
				t.Errorf("%s: Go-only code %s must not be seeded", jr.Country, x.Code)
			}
		}
		var seed []string
		for _, x := range r.SeedRates() {
			seed = append(seed, x.Code)
		}
		if !slices.Equal(seed, jr.MerchantDefaults.CodesToSeed) {
			t.Errorf("%s: seed %v, research %v", jr.Country, seed, jr.MerchantDefaults.CodesToSeed)
		}
		for status, code := range jr.MerchantDefaults.ByStatus {
			st, ok := r.RegStatus(status)
			want := ""
			if code != nil {
				want = *code
			}
			if !ok || st.DefaultSalesCode != want {
				t.Errorf("%s/%s: default %q, research %q", jr.Country, status, st.DefaultSalesCode, want)
			}
		}
	}
}

// TestEveryRateCitesASourceOrIsMarkedUnresearched (BUG-0562, legal care): every rate of a configured regime cites its
// source (source_url or source_ref) with the date it was checked, or says plainly that it is unresearched. Five AU
// codes used to carry only a confidence value.
func TestEveryRateCitesASourceOrIsMarkedUnresearched(t *testing.T) {
	for _, cc := range Builtin().Countries() {
		for _, r := range For(cc).Rates {
			cited := strings.TrimSpace(r.SourceURL) != "" || strings.TrimSpace(r.SourceRef) != ""
			if !cited && !strings.HasPrefix(r.Note, "Unresearched") {
				t.Errorf("%s %s cites no source and is not marked unresearched", cc, r.Code)
			}
			if r.SourceURL != "" && !urlRe.MatchString(r.SourceURL) {
				t.Errorf("%s %s source_url %q", cc, r.Code, r.SourceURL)
			}
			if r.VerifiedByAdviser {
				t.Errorf("%s %s claims adviser verification", cc, r.Code)
			}
		}
	}
	for _, code := range []string{"GST_FREE", "INPUT_TAXED", "GST10_CAP", "GST_FREE_P", "INPUT_TAXED_P"} {
		if r, _ := For("AU").Rate(code); r.SourceURL == "" || r.SourceRef == "" || !dateRe.MatchString(r.VerifiedAt) {
			t.Errorf("AU %s: %+v", code, r.Provenance)
		}
	}
}
