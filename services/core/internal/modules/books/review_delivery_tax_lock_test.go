package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Adversarial review 2026-12-02 (country lock, order invoices). The delivery charge's tax rate is the books setting
// delivery_tax_bps, a merchant setting that was never checked against the workspace's regime: an Australian
// workspace with 15 % (Bangladesh's VAT rate) got a self-made "GST15" code on its order invoices, a Kenyan one
// (no regime: no tax may be computed, C-LOCK-4) got a "TAX15" code and a tax liability, and a merchant not
// registered for GST still extracted GST from delivery. Delivery tax now follows the lock: only a sales rate of the
// company's regime, only where the declared status charges tax; otherwise delivery income is untaxed.
func TestReviewDeliveryTaxIsCountryLocked(t *testing.T) {
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	untaxedOrder := func(number, currency string) map[string]any {
		return orderEvent(uuid.New(), uuid.New(), number, map[string]any{"currency": currency, "tax_minor": 0, "total_minor": 257000,
			"delivery_charge_minor": 7000,
			"lines": []map[string]any{{"product_id": uuid.New(), "sku": "ITEM-1", "name": "Item", "qty": "2", "unit_price_minor": 125000,
				"unit_cost_minor": 52000, "discount_minor": 0, "order_discount_minor": 0, "tax_rule_code": "NO_TAX", "tax_rate_bp": 0,
				"tax_minor": 0, "line_total_minor": 250000}},
			"taxes": []map[string]any{}})
	}
	invoiceOf := func(e *testEnv, ev map[string]any) Invoice {
		t.Helper()
		e.publish(t, EvOrderDispatched, day, ev)
		e.drain(t)
		inv, ok := e.orderInvoice(t, ev["order_id"].(uuid.UUID))
		if !ok {
			t.Fatalf("order %s not invoiced", ev["number"])
		}
		return inv
	}

	// Kenya: no regime, so no tax at all and no merchant-made code
	ke := newCountryEnv(t, "KE", "KES")
	ke.company(t)
	ke.setSettings(t, map[string]any{"delivery_tax_bps": 1500})
	inv := invoiceOf(ke, untaxedOrder("KE-1", "KES"))
	if inv.TaxMinor != 0 || inv.TotalMinor != 257000 {
		t.Fatalf("KE invoice carries tax: %+v", inv)
	}
	for code := range ke.taxCodes(t, true) {
		t.Fatalf("KE got a tax code %s", code)
	}

	// Australia, GST registered: 15 % is not an Australian rate — never a self-made GST15
	au := newCountryEnv(t, "AU", "AUD")
	au.company(t)
	au.declare(t, taxpack.AURegisteredGST, "51 824 753 556")
	au.setSettings(t, map[string]any{"delivery_tax_bps": 1500})
	inv = invoiceOf(au, untaxedOrder("AU-1", "AUD"))
	if inv.TaxMinor != 0 {
		t.Fatalf("AU invoice taxed delivery at a foreign rate: %+v", inv)
	}
	if _, ok := au.taxCodes(t, true)["GST15"]; ok {
		t.Fatal("AU got a self-made GST15 code")
	}
	// the regime's own rate still applies (GST10 extracted from the GST-inclusive delivery charge)
	au.setSettings(t, map[string]any{"delivery_tax_bps": 1000})
	inv = invoiceOf(au, untaxedOrder("AU-2", "AUD"))
	if inv.TaxMinor != 636 {
		t.Fatalf("AU delivery GST10: tax %d", inv.TaxMinor)
	}
	full, err := au.s.GetInvoice(au.ctx, au.Tenant, inv.ID)
	must.NoErr(t, err)
	var codes []string
	for _, l := range full.Lines {
		codes = append(codes, l.TaxCode)
	}
	if len(codes) == 0 || codes[len(codes)-1] != "GST10" {
		t.Fatalf("AU delivery line code %v", codes)
	}

	// not registered for GST: nothing is extracted from delivery (C-AU-4)
	au.declare(t, taxpack.AUNotRegistered, "")
	inv = invoiceOf(au, untaxedOrder("AU-3", "AUD"))
	if inv.TaxMinor != 0 {
		t.Fatalf("AU not registered extracted GST from delivery: %+v", inv)
	}
}

// Adversarial review 2026-12-02 (C-AU-4: a merchant not registered for GST never gets GST codes applied; BD below
// the enlistment threshold is outside VAT, not "VAT exempt"). An untaxed order line of such a merchant used to be
// invoiced under the regime's 0 % code (GST_FREE / VATEX), i.e. declared a GST-free / exempt supply. It is now
// untaxed (no code); a registered startup's exempt supplies keep VATEX (its status's own code).
func TestReviewUnregisteredMerchantsGetNoZeroRateCode(t *testing.T) {
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	order := func(number, currency string) map[string]any {
		return orderEvent(uuid.New(), uuid.New(), number, map[string]any{"currency": currency, "tax_minor": 0, "total_minor": 250000,
			"delivery_charge_minor": 0,
			"lines": []map[string]any{{"product_id": uuid.New(), "sku": "ITEM-1", "name": "Item", "qty": "2", "unit_price_minor": 125000,
				"unit_cost_minor": 52000, "discount_minor": 0, "order_discount_minor": 0, "tax_rule_code": "NO_TAX", "tax_rate_bp": 0,
				"tax_minor": 0, "line_total_minor": 250000}},
			"taxes": []map[string]any{}})
	}
	codesOf := func(e *testEnv, ev map[string]any) []string {
		t.Helper()
		e.publish(t, EvOrderDispatched, day, ev)
		e.drain(t)
		inv, ok := e.orderInvoice(t, ev["order_id"].(uuid.UUID))
		if !ok {
			t.Fatalf("order %s not invoiced", ev["number"])
		}
		full, err := e.s.GetInvoice(e.ctx, e.Tenant, inv.ID)
		must.NoErr(t, err)
		var out []string
		for _, l := range full.Lines {
			out = append(out, l.TaxCode)
		}
		return out
	}
	au := newCountryEnv(t, "AU", "AUD")
	au.company(t)
	au.declare(t, taxpack.AUNotRegistered, "")
	if c := codesOf(au, order("AU-NR-1", "AUD")); len(c) != 1 || c[0] != "" {
		t.Fatalf("AU not registered: line codes %v (want untaxed, never GST_FREE)", c)
	}
	// registered: an untaxed order line is a GST-free supply
	au.declare(t, taxpack.AURegisteredGST, "51 824 753 556")
	if c := codesOf(au, order("AU-R-1", "AUD")); len(c) != 1 || c[0] != "GST_FREE" {
		t.Fatalf("AU registered: line codes %v", c)
	}

	bd := newCountryEnv(t, "BD", "BDT")
	bd.company(t)
	bd.declare(t, taxpack.BDBelowEnlistment, "")
	if c := codesOf(bd, order("BD-BE-1", "BDT")); len(c) != 1 || c[0] != "" {
		t.Fatalf("BD below enlistment: line codes %v (want untaxed, never VATEX)", c)
	}
	bd.declare(t, taxpack.BDRegisteredStartupExe, "000111222-0101")
	if c := codesOf(bd, order("BD-SU-1", "BDT")); len(c) != 1 || c[0] != "VATEX" {
		t.Fatalf("BD registered startup: line codes %v", c)
	}
}
