package books

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// tax-per-market: a workspace's tax regime is chosen by its country; it can never use another country's codes.

func newCountryEnv(t *testing.T, country, currency string) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	ports.Replace[contracts.Workspace](e.Deps.Ports, fakeWorkspace{country: country, currency: currency})
	return e
}

func (e *testEnv) taxCodes(t *testing.T, archived bool) map[string]Tax {
	t.Helper()
	list, err := e.s.ListTaxes(e.ctx, e.Tenant, archived)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Tax{}
	for _, x := range list {
		out[x.Code] = x
	}
	return out
}

func wantCode(t *testing.T, err error, code string) *apperr.Error {
	t.Helper()
	e := apperr.From(err)
	if err == nil || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
	return e
}

func strp(s string) *string { return &s }

func (e *testEnv) declare(t *testing.T, status, taxID string) {
	t.Helper()
	if _, err := e.s.UpdateCompanyTax(e.ctx, e.Tenant, CompanyTaxPatch{TaxStatus: strp(status), TaxID: strp(taxID),
		Address: strp("1 Test Street")}); err != nil {
		t.Fatalf("declare %s: %v", status, err)
	}
}

func saleLine(code string, unitMinor int64) InvoiceLineInput {
	l := InvoiceLineInput{Description: "item", Qty: qty.Int(1), UnitPriceMinor: unitMinor}
	if code != "-" {
		l.TaxCode = &code
	}
	return l
}

func TestTaxCountryLockBangladesh(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	c := e.company(t)
	codes := e.taxCodes(t, false)
	// C-BD-1: the BD regime's nine codes (VAT7_5 / VAT7_5P added), all BD
	for _, r := range taxpack.For("BD").SeedRates() {
		x, ok := codes[r.Code]
		if !ok || x.Country != "BD" || x.RateBps != r.RateBps || x.Scope != r.Scope {
			t.Fatalf("seed %s: %+v", r.Code, x)
		}
	}
	if len(codes) != 9 {
		t.Fatalf("BD codes: %d", len(codes))
	}
	// API: another country's code, a code of no regime, a statutory rate change
	wantCode(t, func() error { _, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "GST10"}); return err }(), "tax_country_locked")
	wantCode(t, func() error { _, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT12"}); return err }(), "tax_country_locked")
	r1600 := 1600
	wantCode(t, func() error {
		_, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT15", RateBps: &r1600})
		return err
	}(), "tax_rate_locked")
	wantCode(t, func() error { _, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT15"}); return err }(), "tax_code_taken")
	// over HTTP the lock is a 422 problem
	rec := e.Do(t, "POST", "/v1/books/taxes", e.Token(t, "owner"), map[string]any{"code": "GST10"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "tax_country_locked") {
		t.Fatalf("POST /taxes GST10: %d %s", rec.Code, rec.Body)
	}
	// using a foreign code on an invoice or a journal entry (port)
	wantCode(t, func() error {
		_, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Lines: []InvoiceLineInput{saleLine("GST10", 10000)}})
		return err
	}(), "tax_country_locked")
	led, _ := ports.Get[contracts.Ledger](e.Deps.Ports)
	wantCode(t, func() error {
		_, err := led.Post(e.ctx, e.Tenant, contracts.JournalEntryInput{Date: e.Clock.Now(), SourceModule: "test", SourceRef: "gst",
			Currency: "BDT", Lines: []contracts.JournalLine{
				{AccountCode: "1101", Debit: money.BDT(11000)},
				{AccountCode: "4100", Credit: money.BDT(10000), TaxCode: "GST10"},
				{AccountCode: "2210", Credit: money.BDT(1000), TaxCode: "GST10"}}})
		return err
	}(), "tax_country_locked")
	// the database refuses it too (BK006 / CHECK)
	err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, rate_bps, scope, country, created_at, updated_at)
			VALUES ($1,$2,$3,'GSTX','GST X',0,'sales','AU',now(),now())`, uuid.New(), e.Tenant, c.ID)
		return mapPgErr(err)
	})
	wantCode(t, err, "tax_country_locked")
	err = e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, rate_bps, scope, country, created_at, updated_at)
			VALUES ($1,$2,$3,'GST_FREE','GST-free',0,'sales','BD',now(),now())`, uuid.New(), e.Tenant, c.ID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "taxes_regime_code_country") {
		t.Fatalf("an AU regime code in a BD company: %v", err)
	}
	// BD defaults stay: undeclared → default_sales_tax_bps (VAT15), the books still balance
	v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Post: true,
		Lines: []InvoiceLineInput{saleLine("-", 100000), saleLine("VAT7_5", 33333)}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Lines[0].TaxCode != "VAT15" || v.Lines[0].TaxMinor != 15000 || v.Lines[1].TaxMinor != 2500 || v.TaxRegime != "BD_VAT" || v.TaxCountry != "BD" {
		t.Fatalf("BD invoice: %+v", v)
	}
	if v.TaxDocument == nil || v.TaxDocument.TaxInvoice || v.TaxDocument.Title != "Invoice" {
		t.Fatalf("undeclared BD document must be a plain invoice: %+v", v.TaxDocument)
	}
	e.assertBooksSound(t)
}

func TestTaxDocumentMushak63(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	e.declare(t, taxpack.BDRegisteredVAT, "")
	// above Tk 25,000 the buyer's name and BIN are required (Mushak-6.3)
	v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Rangdhonu Boutique", Post: true,
		Lines: []InvoiceLineInput{saleLine("-", 3000000)}})
	if err != nil {
		t.Fatal(err)
	}
	d := v.TaxDocument
	if d == nil || d.Title != "Tax Invoice" || d.TitleLocal != "কর চালানপত্র" || d.Form != "Mushak-6.3" || !d.TaxInvoice ||
		d.Issuer.RegistrationLabel != "BIN" || !d.Buyer.DetailsRequired || d.TaxName != "VAT" {
		t.Fatalf("tax document: %+v", d)
	}
	if !slices.Contains(d.Missing, "issuer BIN") || !slices.Contains(d.Missing, "buyer BIN") {
		t.Fatalf("missing: %v", d.Missing)
	}
	if len(d.Rates) != 1 || d.Rates[0].Code != "VAT15" || d.Rates[0].TaxMinor != 450000 || d.Rates[0].NetMinor != 3000000 {
		t.Fatalf("rates: %+v", d.Rates)
	}
	// the JSON block is on the invoice
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"tax_document":{"regime":"BD_VAT"`) {
		t.Fatalf("invoice JSON: %s", b)
	}
	// with the BIN on both sides nothing is missing; the credit note is a Mushak-6.7 and keeps the buyer BIN
	e.declare(t, taxpack.BDRegisteredVAT, "004587219-0101")
	v, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Rangdhonu Boutique", BuyerTaxID: "001234567-0202", Post: true,
		Lines: []InvoiceLineInput{saleLine("VAT15", 3000000)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.TaxDocument.Missing) != 0 || v.TaxDocument.Issuer.RegistrationID != "004587219-0101" || v.BuyerTaxID != "001234567-0202" {
		t.Fatalf("complete document: %+v", v.TaxDocument)
	}
	cn, err := e.s.CreditNote(e.ctx, e.Tenant, v.ID, "damaged")
	if err != nil {
		t.Fatal(err)
	}
	if cn.TaxDocument == nil || cn.TaxDocument.Form != "Mushak-6.7" || cn.TaxDocument.Title != "Credit Note" || cn.BuyerTaxID != "001234567-0202" {
		t.Fatalf("credit note: %+v", cn.TaxDocument)
	}
	// posted documents keep their snapshot (BK005)
	err = e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE books.invoices SET buyer_tax_id = 'x' WHERE id = $1`, v.ID)
		return mapPgErr(err)
	})
	wantCode(t, err, "invoice_frozen")
	// a status of another regime is refused
	_, err = e.s.UpdateCompanyTax(e.ctx, e.Tenant, CompanyTaxPatch{TaxStatus: strp(taxpack.AURegisteredGST)})
	wantCode(t, err, "validation_failed")
	// below the enlistment threshold: no VAT by default, taxable sales codes refused, plain invoices
	e.declare(t, taxpack.BDBelowEnlistment, "")
	v, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Walk-in", Lines: []InvoiceLineInput{saleLine("-", 10000)}})
	if err != nil || v.TaxMinor != 0 || v.TaxDocument.Title != "Invoice" {
		t.Fatalf("below enlistment: %+v %v", v.TaxDocument, err)
	}
	_, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Walk-in", Lines: []InvoiceLineInput{saleLine("VAT15", 10000)}})
	wantCode(t, err, "tax_not_registered")
	e.assertBooksSound(t)
}

func TestTaxCountryLockAustralia(t *testing.T) {
	e := newCountryEnv(t, "AU", "AUD")
	c := e.company(t)
	codes := e.taxCodes(t, true)
	want := []string{"GST10", "GST_FREE", "GST_EXPORT", "INPUT_TAXED", "GST10P", "GST10_CAP", "GST_FREE_P"}
	for _, code := range want {
		if x, ok := codes[code]; !ok || x.Country != "AU" {
			t.Fatalf("AU seed %s: %+v", code, x)
		}
	}
	if len(codes) != len(want) {
		t.Fatalf("an AU company must only have GST codes: %d", len(codes))
	}
	// the tax accounts are named for GST
	err := e.s.readTx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		m, err := accountsByCodes(ctx, tx, c.ID, []string{"2210", "1170"})
		if err != nil {
			return err
		}
		if m["2210"].Name != "GST collected" || m["1170"].Name != "GST paid" {
			t.Errorf("AU tax accounts: %q / %q", m["2210"].Name, m["1170"].Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// BD VAT can never be used: API, invoice, port
	le := wantCode(t, func() error { _, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT15"}); return err }(), "tax_country_locked")
	if le.Meta["code_country"] != "BD" {
		t.Fatalf("meta %v", le.Meta)
	}
	wantCode(t, func() error {
		_, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Currency: "AUD", Lines: []InvoiceLineInput{saleLine("VAT15", 1000)}})
		return err
	}(), "tax_country_locked")
	// undeclared AU merchant: the BD default rate (1500) finds no AU code → untaxed; never VAT
	v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Lines: []InvoiceLineInput{saleLine("-", 1000)}})
	if err != nil || v.TaxMinor != 0 || v.TaxRegime != "AU_GST" {
		t.Fatalf("undeclared AU: %+v %v", v, err)
	}
	// registered for GST: GST10 by default, "Tax invoice", total invoice rule (3 × 5c → 2c, not 3c)
	e.declare(t, taxpack.AURegisteredGST, "51 824 753 556")
	v, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Sydney Retail Pty Ltd", Post: true,
		Lines: []InvoiceLineInput{saleLine("-", 5), saleLine("-", 5), saleLine("-", 5)}})
	if err != nil {
		t.Fatal(err)
	}
	if v.TaxMinor != 2 || v.Lines[0].TaxCode != "GST10" || v.TaxDocument.Title != "Tax invoice" || v.TaxDocument.Form != "" ||
		v.TaxDocument.Issuer.RegistrationLabel != "ABN" || v.TaxDocument.Buyer.DetailsRequired {
		t.Fatalf("AU tax invoice: tax %d %+v", v.TaxMinor, v.TaxDocument)
	}
	// A$1,000 or more: buyer identity or ABN
	v, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Sydney Retail Pty Ltd", Lines: []InvoiceLineInput{saleLine("GST10", 100000)}})
	if err != nil || !v.TaxDocument.Buyer.DetailsRequired || !slices.Contains(v.TaxDocument.Missing, "buyer ABN") {
		t.Fatalf("AU buyer threshold: %+v %v", v.TaxDocument, err)
	}
	// order rates resolve to regime codes; an off-regime rate gets a GST-named custom code (never VAT)
	err = e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		r := e.s.regimeOf(ctx, c)
		t10, err := e.s.ensureTaxForRate(ctx, tx, c, r, "sales", 1000)
		if err != nil || t10.Code != "GST10" {
			t.Errorf("1000 bps → %+v %v", t10, err)
		}
		t15, err := e.s.ensureTaxForRate(ctx, tx, c, r, "sales", 1500)
		if err != nil || t15.Code != "GST15" || t15.Country != "AU" {
			t.Errorf("1500 bps → %+v %v", t15, err)
		}
		z, ok, err := e.s.zeroRateTax(ctx, tx, c, r, "sales")
		if err != nil || !ok || z.Code != "GST_FREE" {
			t.Errorf("0 bps → %+v %v", z, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// not registered: GST codes are never applied (C-AU-4)
	e.declare(t, taxpack.AUNotRegistered, "")
	_, err = e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Lines: []InvoiceLineInput{saleLine("GST10", 1000)}})
	wantCode(t, err, "tax_not_registered")
	// the port reports the workspace's position
	tr, _ := ports.Get[contracts.TaxRegimes](e.Deps.Ports)
	ws, err := tr.Workspace(e.ctx, e.Tenant)
	if err != nil || ws.Regime.Code != "AU_GST" || ws.ChargesTax || ws.DefaultSalesCode != "" || !ws.PricesInclusive || ws.DocumentTitle != "Invoice" {
		t.Fatalf("workspace tax: %+v %v", ws, err)
	}
	e.assertBooksSound(t)
}

func TestTaxUnconfiguredCountry(t *testing.T) {
	e := newCountryEnv(t, "KE", "KES")
	c := e.company(t)
	if n := len(e.taxCodes(t, true)); n != 0 {
		t.Fatalf("an unconfigured country gets no tax codes: %d", n)
	}
	// BUG-0498: the tax accounts carry neutral names, never the Bangladeshi template's "(Mushak)"
	taxAccounts := func() map[string]Account {
		t.Helper()
		var m map[string]Account
		if err := e.s.readTx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			m, err = accountsByCodes(ctx, tx, c.ID, []string{"2210", "1170"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := taxAccounts(); m["2210"].Name != taxpack.UnconfiguredOutputTaxAccount || m["1170"].Name != taxpack.UnconfiguredInputTaxAccount ||
		strings.Contains(m["2210"].NameBn+m["1170"].NameBn, "ভ্যাট") {
		t.Fatalf("KE tax accounts: %+v / %+v", m["2210"], m["1170"])
	}
	// a chart provisioned while every country got the BD names is renamed on the next tax read; a merchant's own
	// name is kept
	if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE books.accounts SET name = CASE code WHEN '2210' THEN 'VAT output payable (Mushak)' ELSE 'Input tax (own name)' END,
			name_bn = CASE code WHEN '2210' THEN 'প্রদেয় ভ্যাট (আউটপুট)' ELSE name_bn END WHERE company_id = $1 AND code IN ('2210','1170')`, c.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ListTaxes(e.ctx, e.Tenant, false); err != nil {
		t.Fatal(err)
	}
	if m := taxAccounts(); m["2210"].Name != taxpack.UnconfiguredOutputTaxAccount || m["2210"].NameBn != taxpack.UnconfiguredOutputTaxAccount ||
		m["1170"].Name != "Input tax (own name)" {
		t.Fatalf("KE tax accounts after the rename: %+v / %+v", m["2210"], m["1170"])
	}
	wantCode(t, func() error { _, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT15"}); return err }(), "tax_regime_unconfigured")
	_, err := e.s.UpdateCompanyTax(e.ctx, e.Tenant, CompanyTaxPatch{TaxStatus: strp(taxpack.BDRegisteredVAT)})
	wantCode(t, err, "validation_failed")
	// no tax computed although default_sales_tax_bps is 1500; plain invoice with the footer
	v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Nairobi Buyer", Post: true, Lines: []InvoiceLineInput{saleLine("-", 50000)}})
	if err != nil || v.TaxMinor != 0 || v.TaxRegime != "UNCONFIGURED" {
		t.Fatalf("KE invoice: %+v %v", v, err)
	}
	if d := v.TaxDocument; d.Title != "Invoice" || d.TaxInvoice || !strings.Contains(d.Footer, "Tax rules for KE are not configured") || len(d.Warnings) == 0 {
		t.Fatalf("KE document: %+v", d)
	}
	view, err := e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil || view.Configured || view.Regime.Code != "UNCONFIGURED" || len(view.Warnings) == 0 || !strings.Contains(view.Warnings[0], "KE") {
		t.Fatalf("KE regime view: %+v %v", view, err)
	}
	rec := e.Do(t, "GET", "/v1/books/tax-regime", e.Token(t, "viewer"), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("GET tax-regime: %d %s", rec.Code, rec.Body)
	}
	e.assertBooksSound(t)
}

// Operators own the rates (global layer, country-locked schema); merchants see the drift.
func TestTaxRateOverrides(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	// the settings schema refuses an edit of a code under another country
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"AU": map[string]any{"VAT15": map[string]any{"rate_bps": 1500, "source_ref": "x"}}}}, "test"); err == nil {
		t.Fatal("AU.VAT15 override accepted")
	}
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1600}}}}, "test"); err == nil {
		t.Fatal("override without a source accepted")
	}
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1600, "effective_from": e.today().String(), // dated: BUG-0555
			"source_url": "https://nbr.gov.bd/example", "verified_at": "2026-12-01"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	// a tenant-layer value is ignored (merchants never own statutory rates)
	tid := e.Tenant
	if _, err := e.Deps.Settings.Set(e.ctx, &tid, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT5": map[string]any{"rate_bps": 100, "effective_from": e.today().String(), "source_ref": "tenant"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	view, err := e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	vat15, _ := view.Regime.Rate("VAT15")
	vat5, _ := view.Regime.Rate("VAT5")
	if vat15.RateBps != 1600 || !vat15.Overridden || vat5.RateBps != 500 {
		t.Fatalf("effective regime: VAT15 %+v VAT5 %+v", vat15, vat5)
	}
	if len(view.Drift) != 1 || view.Drift[0].Code != "VAT15" || *view.Drift[0].RegimeRateBps != 1600 || view.Drift[0].RateBps != 1500 {
		t.Fatalf("drift: %+v", view.Drift)
	}
	// a merchant cannot create the code at the old rate any more, nor at a rate of its choosing
	r := 1500
	wantCode(t, func() error {
		_, err := e.s.CreateTax(e.ctx, e.Tenant, TaxInput{Code: "VAT15", RateBps: &r})
		return err
	}(), "tax_rate_locked")
	// a new workspace is seeded at the operator's rate; the port serves the same registry to billing
	other := newCountryEnvSameDB(t, e)
	if x := other.taxCodes(t, false)["VAT15"]; x.RateBps != 1600 {
		t.Fatalf("new workspace VAT15 %+v", x)
	}
	tr, _ := ports.Get[contracts.TaxRegimes](e.Deps.Ports)
	reg, err := tr.Registry(e.ctx, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := reg.For("BD").Rate("VAT15"); x.RateBps != 1600 {
		t.Fatalf("port registry %+v", x)
	}
}

func newTenantID(t *testing.T, e *testEnv) uuid.UUID { t.Helper(); return testkit.NewTenant(t, e.DB) }

// newCountryEnvSameDB is a second tenant of e's database and module instance.
func newCountryEnvSameDB(t *testing.T, e *testEnv) *testEnv {
	t.Helper()
	cp := *e
	env := *e.Env
	env.Tenant = newTenantID(t, e)
	cp.Env = &env
	return &cp
}

// The books engine and taxpack agree (per line and per document) on every regime rate.
func TestBooksComputeMatchesTaxpack(t *testing.T) {
	amounts := []int64{1, 5, 10, 15, 99, 101, 1005, 3333, 33333, 115000, 149000, 999999, 1234567}
	for _, cc := range []string{"BD", "AU"} {
		r := taxpack.For(cc)
		for _, rate := range r.RatesFor(taxpack.ScopeSales) {
			for _, inclusive := range []bool{false, true} {
				for _, level := range []struct{ books, pack string }{{RoundPerLine, taxpack.LevelPerLine}, {RoundGlobal, taxpack.LevelPerDocument}} {
					var in []LineCalcInput
					var lines []taxpack.Line
					for _, a := range amounts {
						in = append(in, LineCalcInput{Qty: qty.Int(1), UnitPriceMinor: a, RateBps: rate.RateBps, TaxKey: rate.Code})
						lines = append(lines, taxpack.Line{Code: rate.Code, AmountMinor: a})
					}
					got, err := ComputeLines(in, inclusive, level.books)
					if err != nil {
						t.Fatal(err)
					}
					want, err := r.Compute(taxpack.Document{Inclusive: inclusive, Level: level.pack, Lines: lines})
					if err != nil {
						t.Fatal(err)
					}
					if got.TaxMinor != want.TaxMinor || got.SubtotalMinor != want.NetMinor {
						t.Errorf("%s %s incl=%v %s: books tax %d net %d, taxpack tax %d net %d", cc, rate.Code, inclusive, level.books,
							got.TaxMinor, got.SubtotalMinor, want.TaxMinor, want.NetMinor)
					}
					for i := range got.Lines {
						if got.Lines[i].TaxMinor != want.Lines[i].TaxMinor {
							t.Errorf("%s %s incl=%v %s line %d: %d vs %d", cc, rate.Code, inclusive, level.books, i, got.Lines[i].TaxMinor, want.Lines[i].TaxMinor)
						}
					}
				}
			}
		}
	}
}

// Documents issued under a code that later became locked (another country's code left behind by a country change,
// or BD VAT seeded into an AU workspace before the lock) can still be reversed and credited: a reversal mirrors the
// original code (it removes that tax), a credit note re-codes to the company regime's code for the same rate.
func TestLockedCodesStillReverseAndCredit(t *testing.T) {
	e := newCountryEnv(t, "AU", "AUD")
	c := e.company(t)
	e.declare(t, taxpack.AURegisteredGST, "51 824 753 556")
	a, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Post: true,
		Lines: []InvoiceLineInput{saleLine("GST_FREE", 5000), saleLine("GST10", 11000)}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Post: true,
		Lines: []InvoiceLineInput{saleLine("GST_FREE", 7000), saleLine("GST10", 22000)}})
	if err != nil {
		t.Fatal(err)
	}
	// the company moves to Bangladesh (an ops migration): its AU codes are now locked
	if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE books.companies SET country = 'BD', tax_status = '' WHERE id = $1`, c.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, func() error {
		_, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{PartnerName: "Buyer", Lines: []InvoiceLineInput{saleLine("GST10", 1000)}})
		return err
	}(), "tax_country_locked")
	if _, err := e.s.CancelInvoice(e.ctx, e.Tenant, a.ID, "issued in error"); err != nil {
		t.Fatalf("reversing a document with a locked code: %v", err)
	}
	cn, err := e.s.CreditNote(e.ctx, e.Tenant, b.ID, "returned")
	if err != nil {
		t.Fatalf("crediting a document with a locked code: %v", err)
	}
	var codes []string
	for _, l := range cn.Lines {
		codes = append(codes, l.TaxCode)
	}
	if !slices.Equal(codes, []string{"VATEX", "VAT10"}) || cn.TaxMinor != b.TaxMinor {
		t.Fatalf("credit note codes %v tax %d (invoice %d)", codes, cn.TaxMinor, b.TaxMinor)
	}
	e.assertBooksSound(t)
}

// A company provisioned before the country lock (no regime codes) gets them the next time its taxes are listed;
// codes the merchant archived stay archived.
func TestPreLockCompanyGetsItsRegimeCodes(t *testing.T) {
	e := newCountryEnv(t, "AU", "AUD")
	c := e.company(t)
	if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM books.taxes WHERE company_id = $1 AND code <> 'GST_EXPORT'`, c.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE books.taxes SET archived_at = now() WHERE company_id = $1 AND code = 'GST_EXPORT'`, c.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	active := e.taxCodes(t, false)
	if _, ok := active["GST10"]; !ok || len(active) != 6 {
		t.Fatalf("re-seeded active codes: %d", len(active))
	}
	if x := e.taxCodes(t, true)["GST_EXPORT"]; x.ArchivedAt == nil {
		t.Fatal("a code the merchant archived was restored")
	}
}
