package sales_test

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Adversarial review 2026-12-02 (tax per market, country lock): a catalog product or the sales default rate carrying
// a rate that is not one of the workspace regime's sales rates (15 % — Bangladesh's VAT — in an Australian
// workspace, 10 % — Australia's GST — in a Bangladeshi one) used to be charged anyway under an invented label
// ("GST15", "VAT10"), and books then created that code outside the regime when invoicing the order. A workspace can
// only charge its own country's rates: such a line is refused with 422 tax_country_locked.
func TestReviewPricingRefusesRatesOutsideTheRegime(t *testing.T) {
	h := setup(t)
	foreign := h.cat.add("RATE-1500", "Product with a 15% rate", 100000, true)
	h.inv.stock(foreign.ID, 50)
	gst := h.cat.add("RATE-1000", "Product with a 10% rate", 100000, true)
	h.inv.stock(gst.ID, 50)
	setRate := func(p contracts.Product, bp int64) {
		h.cat.mu.Lock()
		x := h.cat.products[p.ID]
		x.TaxRateBP = bp
		h.cat.products[p.ID] = x
		h.cat.mu.Unlock()
	}
	setRate(foreign, 1500)
	setRate(gst, 1000)
	use := func(country, status string) {
		ports.Replace[contracts.TaxRegimes](h.env.Deps.Ports, fakeTax{country: country, status: status})
	}
	locked := func(what string, body map[string]any) {
		t.Helper()
		rec := h.do(t, "POST", "/orders", "sales", body)
		testkit.Status(t, rec, 422)
		if !strings.Contains(rec.Body.String(), "tax_country_locked") {
			t.Fatalf("%s: want tax_country_locked, got %s", what, rec.Body.String())
		}
	}

	// Australia (GST registered): a 15 % product is not an Australian rate
	use("AU", taxpack.AURegisteredGST)
	locked("AU product at 15%", orderBody(ln(foreign.ID, "1")))
	// the regime's own rate still prices
	o := h.create(t, orderBody(ln(gst.ID, "1")))
	if o.Lines[0].TaxRuleCode != "GST10" || o.Lines[0].TaxRateBP != 1000 {
		t.Fatalf("AU GST10 line: %+v", o.Lines[0])
	}
	// an operator / merchant default of 15 % applies to products without their own rate: refused the same way
	h.setSettings(t, map[string]any{"default_tax_bps": 1500})
	locked("AU default 15%", orderBody(ln(h.panjabi.ID, "1")))
	h.setSettings(t, map[string]any{"default_tax_bps": nil})

	// Bangladesh (VAT registered): Australia's 10 % is not a Bangladeshi rate
	use("BD", taxpack.BDRegisteredVAT)
	locked("BD product at 10%", orderBody(ln(gst.ID, "1")))
	o = h.create(t, orderBody(ln(foreign.ID, "1")))
	if o.Lines[0].TaxRuleCode != "VAT15" {
		t.Fatalf("BD VAT15 line: %+v", o.Lines[0])
	}

	// no tax is computed where the merchant charges none or the country has no regime: nothing to refuse
	use("AU", taxpack.AUNotRegistered)
	if o = h.create(t, orderBody(ln(foreign.ID, "1"))); o.TaxMinor != 0 {
		t.Fatalf("AU not registered: %+v", o.Lines[0])
	}
	use("KE", "")
	if o = h.create(t, orderBody(ln(foreign.ID, "1"))); o.TaxMinor != 0 {
		t.Fatalf("KE: %+v", o.Lines[0])
	}
}

// Adversarial review 2026-12-02 (C-AU-4): a merchant whose declared status charges no tax (AU not registered for
// GST, BD below the enlistment threshold) makes no supply under the regime: its lines carry NO_TAX, never GST_FREE /
// VATEX (a GST-free / exempt supply is a registered person's treatment). A BD registered startup's sales are
// exempt supplies (its status's own code VATEX).
func TestReviewUnregisteredMerchantLinesAreNotZeroRated(t *testing.T) {
	h := setup(t)
	use := func(country, status string) {
		ports.Replace[contracts.TaxRegimes](h.env.Deps.Ports, fakeTax{country: country, status: status})
	}
	for _, c := range []struct{ country, status, want string }{
		{"AU", taxpack.AUNotRegistered, "NO_TAX"},
		{"BD", taxpack.BDBelowEnlistment, "NO_TAX"},
		{"BD", taxpack.BDEnlistedTurnoverTax, "NO_TAX"},
		{"BD", taxpack.BDRegisteredStartupExe, "VATEX"},
		{"AU", taxpack.AURegisteredGST, "GST10"},
	} {
		use(c.country, c.status)
		o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
		if got := o.Lines[0].TaxRuleCode; got != c.want || (c.want != "GST10" && o.TaxMinor != 0) {
			t.Fatalf("%s %s: line code %s tax %d (want %s)", c.country, c.status, got, o.TaxMinor, c.want)
		}
		if len(o.Taxes) != 1 || o.Taxes[0].Code != c.want {
			t.Fatalf("%s %s: tax summary %+v", c.country, c.status, o.Taxes)
		}
	}
}
