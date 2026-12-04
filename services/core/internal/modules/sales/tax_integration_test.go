package sales_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeTax stands in for books' contracts.TaxRegimes: the built-in regime of country with a declared status.
type fakeTax struct {
	contracts.TaxRegimes
	country, status string
}

func (f fakeTax) Workspace(_ context.Context, tid uuid.UUID) (contracts.WorkspaceTax, error) {
	r := taxpack.For(f.country)
	st, _ := r.RegStatus(f.status)
	ws := contracts.WorkspaceTax{TenantID: tid, Country: f.country, Regime: r, Configured: r.Configured(), RegistrationStatus: f.status,
		ChargesTax: r.Configured() && st.ChargesTax, PricesInclusive: r.PricesInclusive}
	if x, ok := r.Rate(st.DefaultSalesCode); ok {
		ws.DefaultSalesCode, ws.DefaultSalesRateBps = x.Code, x.RateBps
	}
	return ws, nil
}

// Pricing takes the regime of the workspace country: default rate and inclusivity from the regime and the declared
// status, half-up rounding, the regime's codes, and no tax at all where the country has no regime or the merchant
// charges none (tax per market, 2026-12-02).
func TestPricingFollowsTheTaxRegime(t *testing.T) {
	h := setup(t)
	vat := h.cat.add("VAT-750", "Resold scarf", 33333, true)
	h.inv.stock(vat.ID, 50)
	h.inv.stock(h.wrap.ID, 50)
	odd := h.cat.add("ODD-1005", "A$10.05 item", 1005, true)
	h.inv.stock(odd.ID, 50)
	taxed := h.cat.add("RATE-1500", "Product with its own 15% rate", 100000, true)
	h.inv.stock(taxed.ID, 50)
	setRate := func(p contracts.Product, bp int64) {
		h.cat.mu.Lock()
		x := h.cat.products[p.ID]
		x.TaxRateBP = bp
		h.cat.products[p.ID] = x
		h.cat.mu.Unlock()
	}
	setRate(vat, 750)
	setRate(taxed, 1500)
	use := func(country, status string) {
		ports.Replace[contracts.TaxRegimes](h.env.Deps.Ports, fakeTax{country: country, status: status})
	}
	line := func(o sales.Order, i int) (int64, int64, string) {
		return o.Lines[i].TaxRateBP, o.Lines[i].TaxMinor, o.Lines[i].TaxRuleCode
	}

	// Australia, registered for GST: GST10 by default, consumer prices GST-inclusive
	use("AU", taxpack.AURegisteredGST)
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if bp, tax, code := line(o, 0); bp != 1000 || tax != 22727 || code != "GST10" || !o.VATInclusive {
		t.Fatalf("AU GST line: %d %d %s inclusive=%v", bp, tax, code, o.VATInclusive)
	}
	if len(o.Taxes) != 1 || o.Taxes[0].Code != "GST10" {
		t.Fatalf("AU tax summary %+v", o.Taxes)
	}
	// a product carrying another country's rate is refused (country lock; adversarial review 2026-12-02 — it used to
	// be charged as "GST15"): TestReviewPricingRefusesRatesOutsideTheRegime
	testkit.Status(t, h.do(t, "POST", "/orders", "sales", orderBody(ln(taxed.ID, "1"))), 422)
	// ATO rule: 0.5 cent rounds up (A$10.05 ex GST → A$1.01, banker's rounding gave A$1.00)
	h.setSettings(t, map[string]any{"vat_inclusive": false})
	o = h.create(t, orderBody(ln(odd.ID, "1")))
	if bp, tax, _ := line(o, 0); bp != 1000 || tax != 101 || o.VATInclusive {
		t.Fatalf("AU half-up: %d %d inclusive=%v", bp, tax, o.VATInclusive)
	}
	h.setSettings(t, map[string]any{"vat_inclusive": nil})
	// not registered for GST: nothing is charged, even on a product with its own rate (C-AU-4)
	use("AU", taxpack.AUNotRegistered)
	o = h.create(t, orderBody(ln(taxed.ID, "1"), ln(h.panjabi.ID, "1")))
	if o.TaxMinor != 0 || o.Lines[0].TaxRateBP != 0 || o.Lines[0].TaxRuleCode != "NO_TAX" { // never GST_FREE (C-AU-4; review 2026-12-02)
		t.Fatalf("AU not registered: %+v", o.Lines[0])
	}

	// a country without a regime: no tax computed, never VAT or GST
	use("KE", "")
	o = h.create(t, orderBody(ln(taxed.ID, "1")))
	if bp, tax, code := line(o, 0); bp != 0 || tax != 0 || code != "NO_TAX" || o.TaxMinor != 0 {
		t.Fatalf("KE: %d %d %s", bp, tax, code)
	}

	// Bangladesh, VAT registered: VAT15 by default; a product's own 7.5 % trading-stage rate is VAT7_5
	use("BD", taxpack.BDRegisteredVAT)
	o = h.create(t, orderBody(ln(h.panjabi.ID, "1"), ln(vat.ID, "1")))
	if bp, tax, code := line(o, 0); bp != 1500 || tax != 32609 || code != "VAT15" {
		t.Fatalf("BD VAT15: %d %d %s", bp, tax, code)
	}
	if bp, tax, code := line(o, 1); bp != 750 || tax != 2326 || code != "VAT7_5" {
		t.Fatalf("BD VAT7_5: %d %d %s", bp, tax, code)
	}
	// below the enlistment threshold: no VAT on sales
	use("BD", taxpack.BDBelowEnlistment)
	o = h.create(t, orderBody(ln(taxed.ID, "1")))
	if bp, tax, code := line(o, 0); bp != 0 || tax != 0 || code != "NO_TAX" { // outside VAT, not exempt (review 2026-12-02)
		t.Fatalf("BD below enlistment: %d %d %s", bp, tax, code)
	}
	// undeclared: the settings default stays (0 % = VAT-exempt SME), product rates apply as before
	use("BD", "")
	o = h.create(t, orderBody(ln(h.wrap.ID, "1"), ln(taxed.ID, "1")))
	if bp, _, code := line(o, 0); bp != 0 || code != "VATEX" {
		t.Fatalf("BD undeclared default: %d %s", bp, code)
	}
	if bp, tax, code := line(o, 1); bp != 1500 || tax != 13043 || code != "VAT15" {
		t.Fatalf("BD undeclared product rate: %d %d %s", bp, tax, code)
	}
	// the stored code survives a reload
	rec := h.do(t, "GET", "/orders/"+o.ID.String(), "sales", nil)
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[sales.Order](t, rec); got.Lines[1].TaxRuleCode != "VAT15" || got.Lines[0].TaxRuleCode != "VATEX" {
		t.Fatalf("reloaded codes: %+v", got.Lines)
	}
	// the order-entry metadata names the regime
	rec = h.do(t, "GET", "/meta", "sales", nil)
	testkit.Status(t, rec, 200)
	meta := testkit.JSON[struct {
		Settings struct {
			TaxRegime string `json:"tax_regime"`
			TaxName   string `json:"tax_name"`
		} `json:"settings"`
	}](t, rec)
	if meta.Settings.TaxRegime != "BD_VAT" || meta.Settings.TaxName != "VAT" {
		t.Fatalf("meta: %+v", meta.Settings)
	}
}
