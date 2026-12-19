package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

var taxDay = time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)

func decide(t *testing.T, cfg Settings, rail, country, currency string, p TaxProfile) (taxDecision, error) {
	t.Helper()
	if p.BusinessStatus == "" {
		p.BusinessStatus = StatusUnknownBuyer
	}
	return decideTax(cfg, taxpack.Builtin(), taxInput{Rail: rail, CustomerCountry: country, CustomerName: "Shop", Currency: currency, Profile: p, On: taxDay})
}

// The rule per (issuer, customer) pair: patiHash (BD) → BD customers: VAT5 (P1-03, D-1049); Lumetrix (AU) → AU customers: GST10;
// Lumetrix → customers abroad: GST-free export only with the evidence, else GST10; every other pair is locked.
func TestTaxDecisionPerIssuerCustomerPair(t *testing.T) {
	cfg := decodeDefaults(t)
	reviewed := taxDay
	cases := []struct {
		name, rail, country, currency string
		profile                       TaxProfile
		code, rule, title             string
		rate                          int
		inclusive, hold, withhold     bool
		locked                        bool
	}{
		{name: "BD issuer → BD customer", rail: countrypack.RailBkash, country: "BD", currency: "BDT", code: "VAT5", rule: ruleDomestic,
			title: "Tax Invoice", rate: 500, inclusive: true},
		{name: "BD withholding entity, reviewed", rail: countrypack.RailBkash, country: "BD", currency: "BDT",
			profile: TaxProfile{WithholdingEntity: true, TaxID: "000123456-0101", WithholdingReview: WithholdingApproved},
			code:    "VAT5", rule: ruleDomestic, title: "Tax Invoice", rate: 500, inclusive: true, withhold: true},
		// P2-07: a declaration alone no longer lowers the invoice (an operator reviews the BIN first)
		{name: "BD withholding entity, not reviewed", rail: countrypack.RailBkash, country: "BD", currency: "BDT",
			profile: TaxProfile{WithholdingEntity: true, TaxID: "000123456-0101"},
			code:    "VAT5", rule: ruleDomestic, title: "Tax Invoice", rate: 500, inclusive: true},
		{name: "BD withholding entity, rejected", rail: countrypack.RailBkash, country: "BD", currency: "BDT",
			profile: TaxProfile{WithholdingEntity: true, TaxID: "000123456-0101", WithholdingReview: WithholdingRejected},
			code:    "VAT5", rule: ruleDomestic, title: "Tax Invoice", rate: 500, inclusive: true},
		{name: "AU issuer → AU customer", rail: countrypack.RailStripe, country: "AU", currency: "AUD", code: "GST10", rule: ruleDomestic,
			title: "Tax invoice", rate: 1000, inclusive: true},
		{name: "AU issuer → US business, no AU establishment: export", rail: countrypack.RailStripe, country: "US", currency: "USD",
			profile: TaxProfile{BusinessStatus: StatusBusiness, TaxID: "EIN 12-3456789"}, code: "GST_EXPORT", rule: ruleForeign, title: "Tax invoice", inclusive: true},
		{name: "AU issuer → US, status unknown: fallback", rail: countrypack.RailStripe, country: "US", currency: "USD",
			code: "GST10", rule: ruleForeignFallback, title: "Tax invoice", rate: 1000, inclusive: true},
		{name: "AU issuer → US business with an AU establishment: fallback", rail: countrypack.RailStripe, country: "US", currency: "USD",
			profile: TaxProfile{BusinessStatus: StatusBusiness, AustralianEstablishment: true}, code: "GST10", rule: ruleForeignFallback,
			title: "Tax invoice", rate: 1000, inclusive: true},
		{name: "AU issuer → foreign consumer: held, fallback", rail: countrypack.RailStripe, country: "GB", currency: "USD",
			profile: TaxProfile{BusinessStatus: StatusConsumer}, code: "GST10", rule: ruleForeignFallback, title: "Tax invoice", rate: 1000, hold: true,
			inclusive: true},
		{name: "AU issuer → reviewed foreign consumer: export", rail: countrypack.RailStripe, country: "GB", currency: "USD",
			profile: TaxProfile{BusinessStatus: StatusConsumer, OperatorReviewedAt: &reviewed}, code: "GST_EXPORT", rule: ruleForeign, title: "Tax invoice",
			inclusive: true},
		{name: "AU issuer → BD customer: locked", rail: countrypack.RailStripe, country: "BD", currency: "USD", locked: true},
		{name: "BD issuer → AU customer: locked", rail: countrypack.RailBkash, country: "AU", currency: "BDT", locked: true},
		{name: "BD issuer → US customer: locked", rail: countrypack.RailBkash, country: "US", currency: "BDT", locked: true},
	}
	for _, c := range cases {
		dec, err := decide(t, cfg, c.rail, c.country, c.currency, c.profile)
		if c.locked {
			if apperr.From(err).Code != "billing_country_locked" {
				t.Errorf("%s: want billing_country_locked, got %v", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		s := dec.Snap
		if dec.Code != c.code || s.Rule != c.rule || s.Title != c.title || s.RateBps != c.rate || s.Inclusive != c.inclusive ||
			dec.Hold != c.hold || dec.Withhold != c.withhold || s.Status != TaxComputed || !s.TaxInvoice {
			t.Errorf("%s: code %s rule %s title %q rate %d inclusive %v hold %v withhold %v status %s", c.name, dec.Code, s.Rule, s.Title,
				s.RateBps, s.Inclusive, dec.Hold, dec.Withhold, s.Status)
		}
		if s.Country != cfg.issuer(c.rail).Country || s.Buyer.Country != c.country || s.VerifiedByAdviser || !s.DecisionRequired {
			t.Errorf("%s: snapshot %+v", c.name, s)
		}
	}
	// Mushak-6.3 particulars for BD; the BIN label for both parties
	bd, _ := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{})
	if bd.Snap.Form != "Mushak-6.3" || bd.Snap.TitleLocal == "" || bd.Snap.Issuer.IDLabel != "BIN" || bd.Snap.Buyer.IDLabel != "BIN" ||
		len(bd.Snap.RequiredFields) == 0 || bd.Snap.SourceURL == "" {
		t.Fatalf("BD snapshot %+v", bd.Snap)
	}
	// the issuer's missing registration id is flagged on the invoice, never invented
	if !strings.Contains(strings.Join(bd.Snap.Warnings, " "), "BIN is not configured") {
		t.Fatalf("warnings %v", bd.Snap.Warnings)
	}
}

func TestTaxDecisionUnregisteredAndUnconfiguredIssuers(t *testing.T) {
	cfg := decodeDefaults(t)
	cfg.IssuerBD.TaxRegistered = false
	dec, err := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{})
	if err != nil || dec.Code != "" || dec.Snap.Status != TaxNotRegistered || dec.Snap.Title != "Invoice" || dec.Snap.TaxInvoice {
		t.Fatalf("not registered %+v %v", dec.Snap, err)
	}
	// an international issuer moved to a country without a regime computes nothing and never borrows AU or BD
	cfg = decodeDefaults(t)
	cfg.IssuerIntl.Country = "GB"
	dec, err = decide(t, cfg, countrypack.RailStripe, "US", "USD", TaxProfile{BusinessStatus: StatusBusiness})
	if err != nil || dec.Code != "" || dec.Snap.Status != TaxUnconfigured || dec.Snap.Regime != taxpack.RegimeUnconfigured ||
		dec.Snap.Title != "Invoice" || !strings.Contains(dec.Snap.Footer, "GB are not configured") {
		t.Fatalf("unconfigured %+v %v", dec.Snap, err)
	}
	lines, net, tax, err := taxedLines(dec, []InvoiceLine{{AmountMinor: 3900}})
	if err != nil || net != 3900 || tax != 0 || lines[0].GrossMinor != 3900 {
		t.Fatalf("untaxed lines %+v %d %d %v", lines, net, tax, err)
	}
}

// Country lock: an operator cannot make the BD issuer charge AU GST — the settings schema only offers BD codes, the
// read-time rules refuse another regime's code, and the decision refuses it again against the effective registry.
func TestTaxCountryLock(t *testing.T) {
	sch, err := jsonschemax.Compile("billing", settingsSchema)
	if err != nil {
		t.Fatal(err)
	}
	bad := settingsDefaults()
	bad["tax"].(map[string]any)["rules"].(map[string]any)["BD"].(map[string]any)["domestic_code"] = "GST10"
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepted GST10 for the BD issuer")
	}
	bad = settingsDefaults()
	bad["tax"].(map[string]any)["rules"].(map[string]any)["AU"].(map[string]any)["domestic_code"] = "VAT15"
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepted VAT15 for the AU issuer")
	}
	bad = settingsDefaults()
	bad["issuer_bd"].(map[string]any)["country"] = "AU"
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepted an AU issuer for the bKash rail")
	}
	bad = settingsDefaults()
	bad["tax"].(map[string]any)["rules"].(map[string]any)["IN"] = map[string]any{"domestic_code": "GST18"}
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepted a rule for a country without a regime")
	}
	// settings written around the schema (or read from an older layer) fail the read-time rules: 503
	cfg := decodeDefaults(t)
	r := cfg.Tax.Rules["BD"]
	r.DomesticCode = "GST10"
	cfg.Tax.Rules["BD"] = r
	if err := cfg.validate(); err == nil || !strings.Contains(strings.ToLower(apperr.From(err).Message+fmtFields(err)), "tax_country_locked") {
		t.Fatalf("rules accepted GST10 for BD: %v", err)
	}
	// and the decision itself refuses it
	if _, err := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{}); apperr.From(err).Code != "tax_country_locked" {
		t.Fatalf("decision with an AU code for BD: %v", err)
	}
	cfg = decodeDefaults(t)
	cfg.IssuerIntl.Country = "BD"
	if err := cfg.validate(); err == nil {
		t.Fatal("the international issuer cannot be in BD")
	}
}

func fmtFields(err error) string {
	var b strings.Builder
	if fes, ok := apperr.From(err).Meta["fields"].([]apperr.FieldError); ok {
		for _, f := range fes {
			b.WriteString(" " + f.Field + ":" + f.Code)
		}
	}
	return b.String()
}

// Inclusive / exclusive prices and rounding (half up; BD per line, AU per document — the ATO total invoice rule).
func TestTaxedLinesInclusiveExclusiveRounding(t *testing.T) {
	cfg := decodeDefaults(t)
	rule := cfg.Tax.Rules["BD"] // the arithmetic at 15 % (the default is VAT5 since P1-03; ops may choose VAT15)
	rule.DomesticCode = "VAT15"
	cfg.Tax.Rules["BD"] = rule
	bd, _ := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{})
	// Tk 4,990 VAT-inclusive at 15 %: 4,990 × 15 / 115 = 650.869… → Tk 650.87
	lines, net, tax, err := taxedLines(bd, []InvoiceLine{{AmountMinor: 499_000}})
	if err != nil || tax != 65_087 || net != 433_913 || lines[0].GrossMinor != 499_000 || lines[0].TaxCode != "VAT15" || lines[0].TaxRateBps != 1500 {
		t.Fatalf("BD inclusive %+v net %d tax %d %v", lines, net, tax, err)
	}
	// exclusive: Tk 4,990 + 15 % = Tk 5,738.50
	bd.Snap.Inclusive = false
	if _, net, tax, _ := taxedLines(bd, []InvoiceLine{{AmountMinor: 499_000}}); net != 499_000 || tax != 74_850 {
		t.Fatalf("BD exclusive net %d tax %d", net, tax)
	}
	// BD rounds per line: two lines of 10.05 at 15 % = 1.5075 → 1.51 each
	if _, _, tax, _ := taxedLines(bd, []InvoiceLine{{AmountMinor: 1005}, {AmountMinor: 1005}}); tax != 302 {
		t.Fatalf("BD per-line rounding %d", tax)
	}
	au, _ := decide(t, cfg, countrypack.RailStripe, "AU", "AUD", TaxProfile{})
	au.Snap.Inclusive = false
	// A$10.05 + GST: 100.5 cents → 101 (0.5 cent up; banker's rounding would give 100)
	if _, _, tax, _ := taxedLines(au, []InvoiceLine{{AmountMinor: 1005}}); tax != 101 {
		t.Fatalf("AU half up %d", tax)
	}
	// AU total invoice rule: 100.5 + 100.5 = 201 (per line it would be 202)
	if lines, _, tax, _ := taxedLines(au, []InvoiceLine{{AmountMinor: 1005}, {AmountMinor: 1005}}); tax != 201 || lines[0].TaxMinor+lines[1].TaxMinor != 201 {
		t.Fatalf("AU per-document rounding %d %+v", tax, lines)
	}
	// A$59 GST-inclusive: 5.3636… → 5.36
	au.Snap.Inclusive = true
	if _, net, tax, _ := taxedLines(au, []InvoiceLine{{AmountMinor: 5900}}); tax != 536 || net != 5364 {
		t.Fatalf("AU inclusive net %d tax %d", net, tax)
	}
	// an export line: 0 %, labelled
	ex, _ := decide(t, cfg, countrypack.RailStripe, "US", "USD", TaxProfile{BusinessStatus: StatusBusiness})
	if lines, net, tax, _ := taxedLines(ex, []InvoiceLine{{AmountMinor: 3900}}); tax != 0 || net != 3900 || lines[0].TaxCode != "GST_EXPORT" {
		t.Fatalf("export %+v", lines)
	}
}

func TestBuyerDetailsThresholds(t *testing.T) {
	cfg := decodeDefaults(t)
	dec, _ := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{})
	dec.buyerDetails(2_500_000, "BDT") // Tk 25,000 is not "above Tk 25,000"
	if dec.Snap.BuyerDetailsRequired {
		t.Fatal("Tk 25,000 needs no buyer details")
	}
	dec.buyerDetails(2_500_001, "BDT")
	if !dec.Snap.BuyerDetailsRequired || strings.Join(dec.Snap.BuyerDetailsMissing, ",") != "address,tax_id" {
		t.Fatalf("above Tk 25,000 %+v", dec.Snap)
	}
	full, _ := decide(t, cfg, countrypack.RailBkash, "BD", "BDT", TaxProfile{LegalName: "Dhaka Threads Ltd", Address: "Dhaka", TaxID: "000123456-0101"})
	full.buyerDetails(9_000_000, "BDT")
	if len(full.Snap.BuyerDetailsMissing) != 0 || full.Snap.Buyer.ID != "000123456-0101" {
		t.Fatalf("complete %+v", full.Snap)
	}
	// AU: A$1,000 or more
	au, _ := decide(t, cfg, countrypack.RailStripe, "AU", "AUD", TaxProfile{})
	au.buyerDetails(100_000, "AUD")
	if !au.Snap.BuyerDetailsRequired {
		t.Fatal("A$1,000 needs the buyer's identity or ABN")
	}
	// an export always keeps the customer's tax id as evidence
	ex, _ := decide(t, cfg, countrypack.RailStripe, "US", "USD", TaxProfile{BusinessStatus: StatusBusiness})
	if err := strictCheckout(&ex, 3900, "USD"); apperr.From(err).Code != "tax_profile_required" {
		t.Fatalf("export without tax id: %v", err)
	}
	held, _ := decide(t, cfg, countrypack.RailStripe, "GB", "USD", TaxProfile{BusinessStatus: StatusConsumer})
	if err := strictCheckout(&held, 3900, "USD"); apperr.From(err).Code != "tax_review_required" {
		t.Fatalf("foreign consumer: %v", err)
	}
}

// BUG-0538: a Bangladeshi withholding entity pays Owletly's invoices net of VAT by either wallet (Nagad is a
// subscription rail since D-1120 and nets the withheld VAT like bKash), so the tax-details note names both.
// BUG-0993: it names only the wallets that are usable, like the collection notice (an ops kill flag removes one).
func TestBDTaxProfileNoteNamesBothWallets(t *testing.T) {
	notes := strings.Join(profileView(TaxProfile{}, countrypack.CodeBD, []string{"bkash", "nagad"}).Notes, " ")
	if !strings.Contains(notes, "net of VAT by bKash or Nagad") || strings.Contains(notes, "by bKash and") {
		t.Fatalf("withholding note: %s", notes)
	}
	notes = strings.Join(profileView(TaxProfile{}, countrypack.CodeBD, []string{"nagad"}).Notes, " ")
	if !strings.Contains(notes, "net of VAT by Nagad and record") || strings.Contains(notes, "bKash") {
		t.Fatalf("Nagad only: %s", notes)
	}
	notes = strings.Join(profileView(TaxProfile{}, countrypack.CodeBD, []string{"bkash"}).Notes, " ")
	if !strings.Contains(notes, "net of VAT by bKash and record") || strings.Contains(notes, "Nagad") {
		t.Fatalf("bKash only: %s", notes)
	}
	if notes = strings.Join(profileView(TaxProfile{}, countrypack.CodeBD, nil).Notes, " "); !strings.Contains(notes, "net of VAT by bKash and record") {
		t.Fatalf("no list: %s", notes)
	}
}

func TestInvoiceNumberFiscalYear(t *testing.T) {
	cfg := decodeDefaults(t)
	bd, au := cfg.IssuerBD, cfg.IssuerIntl
	for _, c := range []struct {
		is   Issuer
		at   time.Time
		want int
	}{
		{bd, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), 2026}, // FY 2026-27
		{bd, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), 2026},  // still FY 2026-27
		{bd, time.Date(2027, 6, 30, 17, 59, 0, 0, time.UTC), 2026},
		{bd, time.Date(2027, 6, 30, 18, 0, 0, 0, time.UTC), 2027}, // 1 July 00:00 in Dhaka
		{au, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), 2027},   // calendar year
	} {
		if got := c.is.numberYear(c.at); got != c.want {
			t.Errorf("%s at %s: %d, want %d", c.is.Name, c.at, got, c.want)
		}
	}
}

func TestProRataTaxAndProviderTax(t *testing.T) {
	if got := proRataTax(100_000, 499_000, 65_087); got != 13_043 { // 100,000 × 65,087 / 499,000 = 13,043.48
		t.Fatalf("pro rata %d", got)
	}
	if proRataTax(1, 0, 10) != 0 || proRataTax(0, 100, 10) != 0 {
		t.Fatal("degenerate pro rata")
	}
	cfg := decodeDefaults(t)
	dec, _ := decide(t, cfg, countrypack.RailStripe, "AU", "AUD", TaxProfile{})
	inv := Invoice{AmountMinor: 5900, Currency: "AUD", Lines: []InvoiceLine{{AmountMinor: 5900}}}
	applyProviderTax(&inv, dec, nil, &providerInvoice{ID: "in_1"})
	if inv.TaxStatus != TaxProvider || inv.TaxMinor != 0 || inv.NetMinor != 5900 ||
		!strings.Contains(strings.Join(inv.Tax.Warnings, " "), "provider charged AUD 0.00") {
		t.Fatalf("no provider tax %+v %v", inv.Tax, inv.Tax.Warnings)
	}
}

// --- FX and revenue -------------------------------------------------------------------------------------------

func TestFXRates(t *testing.T) {
	r, err := parseFXRate("0.00817")
	if err != nil || r.String() != "0.00817" {
		t.Fatalf("parse %v %v", r, err)
	}
	for _, bad := range []string{"", "0", "-1", "1.123456789", "abc", "1e3"} {
		if _, err := parseFXRate(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := parseFXRate("1.123456780"); err != nil {
		t.Error("trailing zeros beyond 8 decimals are harmless")
	}
	// Tk 4,990.00 at 0.00817 USD/BDT = $40.77 (40.7683 → 40.77)
	if got := r.convert(499_000, "BDT", "USD"); got != 4077 {
		t.Fatalf("BDT→USD %d", got)
	}
	// exponents: ¥1,000 (0 decimals) at 0.0067 USD/JPY = $6.70; $1.00 at 150 JPY/USD = ¥150
	jpy, _ := parseFXRate("0.0067")
	if got := jpy.convert(1000, "JPY", "USD"); got != 670 {
		t.Fatalf("JPY→USD %d", got)
	}
	usdjpy, _ := parseFXRate("150")
	if got := usdjpy.convert(100, "USD", "JPY"); got != 150 {
		t.Fatalf("USD→JPY %d", got)
	}
	// half away from zero on negatives (refund lines)
	half, _ := parseFXRate("0.5")
	if half.convert(-3, "USD", "EUR") != -2 || half.convert(3, "USD", "EUR") != 2 {
		t.Fatal("rounding")
	}
	usdbdt, _ := parseFXRate("122.4")
	if inv := usdbdt.invert(); inv.String() != "0.00816993" {
		t.Fatalf("invert %s", inv)
	}
	d1 := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tbl := fxTable{ // newest first
		{FromCurrency: "USD", ToCurrency: "BDT", Rate: "122.4", AsOf: "2026-12-01", Source: "BB", rate: usdbdt, asOf: d2},
		{FromCurrency: "BDT", ToCurrency: "USD", Rate: "0.00817", AsOf: "2026-11-30", Source: "bank", rate: r, asOf: d1},
	}
	// the reverse pair is newer: it wins, inverted
	if _, u, ok := tbl.lookup("BDT", "USD"); !ok || !u.Inverted || u.AsOf != "2026-12-01" || u.Rate != "0.00816993" {
		t.Fatalf("lookup %+v", u)
	}
	if _, _, ok := tbl.lookup("AUD", "USD"); ok {
		t.Fatal("no AUD rate exists")
	}
}

func revCfg(t *testing.T) Settings { return decodeDefaults(t) }

// Revenue math: account and holder split (bKash and Nagad under patiHash, Stripe under Lumetrix), multi-currency,
// invoiced vs collected vs refunded vs outstanding, VAT withheld at source, net of tax, FX total with the rates used
// (per account, per holder, total — reconciling exactly), a currency without a rate left out and named, and totals
// that reconcile to the invoice sums.
func TestBuildRevenue(t *testing.T) {
	cfg := revCfg(t)
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(d int) time.Time { return from.AddDate(0, 0, d) }
	ptr := func(t time.Time) *time.Time { return &t }
	f := revFacts{
		Invoices: []revInvoice{
			// BD: paid in the period, VAT-inclusive Tk 4,990
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "growth", Status: InvoicePaid, Issued: at(2), Paid: ptr(at(3)), Amount: 499_000,
				Net: 433_913, Tax: 65_087, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
			// BD withholding entity: paid net of VAT; VAT settled by certificate
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "growth", Status: InvoicePaid, Issued: at(4), Paid: ptr(at(5)), Amount: 499_000,
				Net: 433_913, Tax: 65_087, VDS: 65_087, VDSStatus: VDSPending, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
			// BD open at the end: outstanding
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "closer", Status: InvoiceOpen, Issued: at(20), Amount: 149_000, Net: 129_565, Tax: 19_435,
				TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
			// BD voided: not invoiced, not outstanding
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "closer", Status: InvoiceVoid, Issued: at(21), Voided: ptr(at(22)), Amount: 149_000, Net: 149_000,
				TaxStatus: TaxComputed},
			// BD legacy invoice issued last month, paid in this one: collected, no tax
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "growth", Status: InvoicePaid, Issued: from.AddDate(0, 0, -3), Paid: ptr(at(1)), Amount: 499_000,
				Net: 499_000, TaxStatus: TaxLegacy},
			// AU (Lumetrix): AUD GST-inclusive, paid
			{Rail: "stripe", Account: "stripe", Currency: "AUD", Plan: "growth", Status: InvoicePaid, Issued: at(6), Paid: ptr(at(6)), Amount: 5900, Net: 5364, Tax: 536,
				TaxStatus: TaxProvider, Regime: "AU_GST", Country: "AU", Code: "GST10", RateBps: 1000},
			// Lumetrix: USD export, paid
			{Rail: "stripe", Account: "stripe", Currency: "USD", Plan: "growth", Status: InvoicePaid, Issued: at(7), Paid: ptr(at(7)), Amount: 3900, Net: 3900,
				TaxStatus: TaxProvider, Regime: "AU_GST", Country: "AU", Code: "GST_EXPORT"},
			// BD paid by Nagad (patiHash's Nagad merchant account)
			{Rail: "bkash", Account: "nagad", Currency: "BDT", Plan: "closer", Status: InvoicePaid, Issued: at(8), Paid: ptr(at(9)), Amount: 149_000,
				Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
			// Lumetrix: paid after the period: invoiced and outstanding at the end
			{Rail: "stripe", Account: "stripe", Currency: "USD", Plan: "scale", Status: InvoicePaid, Issued: at(29), Paid: ptr(to.Add(time.Hour)), Amount: 11_900, Net: 11_900,
				TaxStatus: TaxProvider, Regime: "AU_GST", Country: "AU", Code: "GST_EXPORT"},
		},
		Credits: []revCredit{
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "growth", At: at(10), Amount: 100_000, Net: 86_957, Tax: 13_043, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "growth", At: to.Add(time.Hour), Amount: 1, Net: 1}, // after the period
			// a partial refund of the Nagad payment leaves the Nagad account
			{Rail: "bkash", Account: "nagad", Currency: "BDT", Plan: "closer", At: at(12), Amount: 49_000, Net: 42_609, Tax: 6_391, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
		},
		Subs: []revSub{
			{Rail: "bkash", Currency: "BDT", Interval: IntervalMonth, Amount: 499_000, RateBps: ptrInt(1500), Inclusive: true},
			{Rail: "bkash", Currency: "BDT", Interval: IntervalYear, Amount: 4_788_000}, // legacy: no tax assumed
			{Rail: "stripe", Currency: "USD", Interval: IntervalMonth, Amount: 3900, RateBps: ptrInt(0)},
		},
	}
	bdtUSD, _ := parseFXRate("0.00817")
	audUSD, _ := parseFXRate("0.65")
	f.FX = fxTable{
		{FromCurrency: "BDT", ToCurrency: "USD", Rate: "0.00817", AsOf: "2026-11-30", Source: "Bangladesh Bank", rate: bdtUSD, asOf: at(29)},
		{FromCurrency: "AUD", ToCurrency: "USD", Rate: "0.65", AsOf: "2026-11-30", Source: "RBA", rate: audUSD, asOf: at(29)},
	}
	cfg.Reporting.Currency = "USD" // these rates convert to USD (the default is AUD since P2-08)
	q, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to}, cfg)
	if err != nil || q.ReportingCurrency != "USD" {
		t.Fatalf("query %+v %v", q, err)
	}
	rep := buildRevenue(q, cfg, f, to)
	byHolder, byAccount := map[string]contracts.RevenueRow{}, map[string]contracts.RevenueRow{}
	for _, r := range rep.ByHolder {
		byHolder[r.Holder+"/"+r.Currency] = r
	}
	for _, r := range rep.ByAccount {
		byAccount[r.Account+"/"+r.Currency] = r
	}
	// the bKash account (patiHash)
	bd := byAccount["bkash/BDT"]
	if bd.Holder != contracts.HolderPatiHash || bd.HolderEntity != "patiHash" || bd.HolderCountry != "BD" ||
		bd.AccountLabel != "bKash merchant account" {
		t.Fatalf("bKash account %+v", bd)
	}
	// invoiced: 2 × 4,990 + 1,490 (the void one excluded; the legacy one was issued last month)
	if bd.InvoicedMinor != 1_147_000 || bd.InvoicedTaxMinor != 149_609 || bd.InvoicedNetMinor != 997_391 || bd.Invoices != 3 {
		t.Fatalf("BD invoiced %+v", bd.RevenueFigures)
	}
	// collected: 4,990 + (4,990 − VAT withheld) + legacy 4,990; withheld VAT is paid VAT, not receivable
	if bd.CollectedMinor != 499_000+433_913+499_000 || bd.VATWithheldMinor != 65_087 || bd.TaxCollectedMinor != 130_174 || bd.PaidInvoices != 3 {
		t.Fatalf("BD collected %+v", bd.RevenueFigures)
	}
	// collected + withheld = paid invoice totals
	if bd.CollectedMinor+bd.VATWithheldMinor != 3*499_000 {
		t.Fatal("collected + withheld must equal the paid totals")
	}
	if bd.RefundedMinor != 100_000 || bd.RefundedTaxMinor != 13_043 || bd.Refunds != 1 || bd.OutstandingMinor != 149_000 {
		t.Fatalf("BD refunds / outstanding %+v", bd.RevenueFigures)
	}
	// net revenue excludes tax: paid nets − refund net
	if bd.NetRevenueMinor != 433_913+433_913+499_000-86_957 {
		t.Fatalf("BD net revenue %d", bd.NetRevenueMinor)
	}
	// the Nagad account (patiHash): its payment and the refund that left it
	ng := byAccount["nagad/BDT"]
	if ng.Holder != contracts.HolderPatiHash || ng.AccountLabel != "Nagad merchant account" || ng.InvoicedMinor != 149_000 || ng.Invoices != 1 ||
		ng.CollectedMinor != 149_000 || ng.TaxCollectedMinor != 19_435 || ng.RefundedMinor != 49_000 || ng.RefundedTaxMinor != 6_391 ||
		ng.NetRevenueMinor != 129_565-42_609 || ng.OutstandingMinor != 0 || ng.Refunds != 1 {
		t.Fatalf("Nagad account %+v", ng)
	}
	// the holder patiHash is exactly its two accounts
	var pati contracts.RevenueFigures
	addFigures(&pati, bd.RevenueFigures)
	addFigures(&pati, ng.RevenueFigures)
	if ph := byHolder["patihash/BDT"]; ph.RevenueFigures != pati || ph.Account != "" || ph.HolderEntity != "patiHash" {
		t.Fatalf("patiHash %+v ≠ bKash + Nagad %+v", ph, pati)
	}
	usd := byHolder["lumetrix/USD"]
	if usd.InvoicedMinor != 15_800 || usd.CollectedMinor != 3900 || usd.OutstandingMinor != 11_900 || usd.HolderEntity != "Lumetrix" ||
		usd.RevenueFigures != byAccount["stripe/USD"].RevenueFigures || byAccount["stripe/USD"].Holder != contracts.HolderLumetrix {
		t.Fatalf("Lumetrix USD %+v", usd)
	}
	if aud := byHolder["lumetrix/AUD"]; aud.TaxCollectedMinor != 536 || aud.NetRevenueMinor != 5364 {
		t.Fatalf("Lumetrix AUD %+v", aud)
	}
	if len(rep.ByAccount) != 4 || len(rep.ByHolder) != 3 || rep.ByAccount[0].Account != "bkash" || rep.ByAccount[1].Account != "nagad" ||
		rep.ByHolder[0].Holder != contracts.HolderPatiHash {
		t.Fatalf("levels / order %+v %+v", rep.ByAccount, rep.ByHolder)
	}
	// rows reconcile to account totals and to the invoice sums
	var sum contracts.RevenueFigures
	for _, r := range rep.Rows {
		if r.Account == "bkash" {
			addFigures(&sum, r.RevenueFigures)
		}
		if r.Month != "2026-11" && r.Month != "2026-12" {
			t.Fatalf("month %q", r.Month)
		}
		if r.Holder != contracts.HolderOfAccount(r.Account) {
			t.Fatalf("row holder %+v", r)
		}
	}
	if sum != bd.RevenueFigures {
		t.Fatalf("rows %+v ≠ account %+v", sum, bd.RevenueFigures)
	}
	if !rep.Reconciliation.Balanced || rep.Reconciliation.Checked < 10 || len(rep.Reconciliation.Mismatches) != 0 {
		t.Fatalf("reconciliation %+v", rep.Reconciliation)
	}
	// tax by regime, never netted across regimes; legacy invoices under LEGACY
	regimes := map[string]contracts.RevenueTaxRow{}
	for _, x := range rep.TaxByRegime {
		regimes[x.Holder+"/"+x.Regime+"/"+x.Currency] = x
	}
	// tax is the holder's: bKash and Nagad VAT together under patiHash
	if regimes["patihash/BD_VAT/BDT"].TaxCollectedMinor != 130_174+19_435 || regimes["patihash/BD_VAT/BDT"].RefundedTaxMinor != 13_043+6_391 ||
		regimes["lumetrix/AU_GST/AUD"].TaxCollectedMinor != 536 || regimes["patihash/LEGACY/BDT"].TaxCollectedMinor != 0 || len(regimes) != 4 {
		t.Fatalf("tax by regime %+v", rep.TaxByRegime)
	}
	// MRR per holder: monthly 4,990 + yearly 47,880 / 12 = 3,990; net excl. VAT for the taxed one
	mrr := map[string]contracts.MRRRow{}
	for _, m := range rep.MRR {
		mrr[m.Holder+"/"+m.Currency] = m
	}
	if m := mrr["patihash/BDT"]; m.MRRMinor != 499_000+399_000 || m.MRRNetMinor != 433_913+399_000 || m.ARRMinor != 12*m.MRRMinor || m.Subscriptions != 2 {
		t.Fatalf("MRR %+v", m)
	}
	// the USD total converts each currency at its listed rate
	tot := rep.Total
	if !tot.Complete || len(tot.Missing) != 0 || len(tot.Rates) != 2 || tot.Currency != "USD" || !strings.Contains(tot.Label, "Management view") {
		t.Fatalf("total %+v", tot)
	}
	bkUSD, ngUSD := bdtUSD.convert(bd.CollectedMinor, "BDT", "USD"), bdtUSD.convert(ng.CollectedMinor, "BDT", "USD")
	wantCollected := bkUSD + ngUSD + audUSD.convert(5900, "AUD", "USD") + 3900
	if tot.CollectedMinor != wantCollected || tot.Invoices != 3+1+1+2 {
		t.Fatalf("total collected %d want %d (%+v)", tot.CollectedMinor, wantCollected, tot.RevenueFigures)
	}
	// the converted total per account and per holder: accounts add up to their holder, holders to the total
	conv := map[string]contracts.ConvertedRow{}
	for _, c := range append(slices.Clone(tot.ByAccount), tot.ByHolder...) {
		conv[c.Holder+"/"+c.Account] = c
	}
	if len(tot.ByAccount) != 3 || len(tot.ByHolder) != 2 || conv["patihash/bkash"].CollectedMinor != bkUSD || conv["patihash/nagad"].CollectedMinor != ngUSD ||
		conv["patihash/"].CollectedMinor != bkUSD+ngUSD || conv["lumetrix/stripe"].CollectedMinor != audUSD.convert(5900, "AUD", "USD")+3900 ||
		conv["patihash/"].CollectedMinor+conv["lumetrix/"].CollectedMinor != tot.CollectedMinor ||
		conv["patihash/"].MRRMinor+conv["lumetrix/"].MRRMinor != tot.MRRMinor || conv["patihash/"].MRRMinor == 0 || conv["patihash/nagad"].MRRMinor != 0 ||
		!conv["lumetrix/stripe"].Complete {
		t.Fatalf("converted levels %+v / %+v", tot.ByAccount, tot.ByHolder)
	}
	// without an AUD rate the AUD figures are left out and named (on the total and on the rows they touch)
	f.FX = f.FX[:1]
	rep = buildRevenue(q, cfg, f, to)
	if rep.Total.Complete || strings.Join(rep.Total.Missing, ",") != "AUD" || rep.Total.CollectedMinor != bkUSD+ngUSD+3900 {
		t.Fatalf("incomplete total %+v", rep.Total)
	}
	for _, c := range append(slices.Clone(rep.Total.ByAccount), rep.Total.ByHolder...) {
		if c.Complete == (c.Holder == contracts.HolderLumetrix) || (c.Holder == contracts.HolderLumetrix && strings.Join(c.Missing, ",") != "AUD") {
			t.Fatalf("incomplete row %+v", c)
		}
	}
	if !rep.Reconciliation.Balanced {
		t.Fatalf("reconciliation without a rate %+v", rep.Reconciliation)
	}
	// filters: one holder; one account (holder-level MRR covers the account's holder); the legacy holder=<account>
	q.Holder = contracts.HolderLumetrix
	rep = buildRevenue(q, cfg, f, to)
	for _, r := range append(slices.Clone(rep.ByHolder), rep.ByAccount...) {
		if r.Holder != contracts.HolderLumetrix {
			t.Fatalf("holder filter %+v", r)
		}
	}
	q.Holder, q.Account = "", "nagad"
	rep = buildRevenue(q, cfg, f, to)
	if len(rep.ByAccount) != 1 || rep.ByAccount[0].Account != "nagad" || len(rep.ByHolder) != 1 || rep.ByHolder[0].RevenueFigures != ng.RevenueFigures ||
		len(rep.MRR) != 1 || rep.MRR[0].Holder != contracts.HolderPatiHash || len(rep.TaxByRegime) != 1 || rep.TaxByRegime[0].TaxCollectedMinor != 19_435 {
		t.Fatalf("account filter %+v", rep)
	}
	if lq, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: "Stripe"}, cfg); err != nil || lq.Account != "stripe" || lq.Holder != "" {
		t.Fatalf("legacy holder=stripe %+v %v", lq, err)
	}
	// invalid queries
	for _, bad := range []contracts.RevenueQuery{{}, {From: to, To: from}, {From: from, To: to, Holder: "paypal"}, {From: from, To: to, Account: "paypal"},
		{From: from, To: to, Holder: contracts.HolderLumetrix, Account: "nagad"},
		{From: from, To: to, ReportingCurrency: "us"}, {From: from, To: from.AddDate(2, 0, 0)}} {
		if _, err := normaliseRevenueQuery(bad, cfg); apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("query %+v accepted", bad)
		}
	}
	// a tampered level is caught by the reconciliation
	q.Account = ""
	rep = buildRevenue(q, cfg, f, to)
	rep.ByHolder[0].CollectedMinor++
	if rc := reconcile(rep); rc.Balanced || len(rc.Mismatches) != 2 || !strings.Contains(rc.Mismatches[0], "accounts → holder patihash/BDT") {
		t.Fatalf("tampered reconciliation %+v", rc)
	}

	// the tax summary: per holder, regime, code, month; legacy invoices counted apart; credit notes adjust
	sum2 := buildTaxSummary(contracts.TaxSummaryQuery{From: from, To: to}, cfg, f, to)
	var vat15 *contracts.TaxSummaryRow
	for i, r := range sum2.Rows {
		if r.Holder == contracts.HolderPatiHash && r.Code == "VAT15" && r.Period == "2026-11" {
			vat15 = &sum2.Rows[i]
		}
	}
	// bKash and Nagad invoices together: the VAT is patiHash's whichever account collected it
	if vat15 == nil || vat15.Invoices != 4 || vat15.TaxMinor != 149_609+19_435 || vat15.TaxableMinor != 997_391+129_565 ||
		vat15.TaxPaidMinor != 130_174+19_435 || vat15.VATWithheldMinor != 65_087 || vat15.CertificatesPending != 1 || vat15.CreditNotes != 2 ||
		vat15.NetTaxMinor != 149_609+19_435-13_043-6_391 || vat15.TaxName != "VAT" || vat15.Regime != "BD_VAT" || vat15.HolderEntity != "patiHash" {
		t.Fatalf("VAT15 row %+v (rows %+v)", vat15, sum2.Rows)
	}
	if _, err := normaliseTaxQuery(contracts.TaxSummaryQuery{From: from, To: to, Holder: "paypal"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatal("tax summary holder paypal accepted")
	}
	if tq, err := normaliseTaxQuery(contracts.TaxSummaryQuery{From: from, To: to, Holder: "nagad"}); err != nil || tq.Holder != contracts.HolderPatiHash {
		t.Fatalf("legacy tax holder=nagad %+v %v", tq, err)
	}
	if sum2.LegacyInvoices != 0 { // the legacy invoice was issued last month
		t.Fatalf("legacy %d", sum2.LegacyInvoices)
	}
}

func ptrInt(v int) *int { return &v }
