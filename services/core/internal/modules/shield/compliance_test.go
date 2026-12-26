package shield

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The Bangladeshi advance-fee rules are country-locked, clamped at run time and validated at write time
// (kb/legal/bangladesh-payments-and-bkash.md §5).
func TestAdvanceRulesAreCountryLocked(t *testing.T) {
	cfg := defaultSettings(t)
	if cfg.AdvanceRefundDueDays != 3 || cfg.AdvanceRefundForceMajeureHours != 72 || cfg.AdvanceRefundWindowDays != 60 ||
		!cfg.AdvanceFeeGoodsReadyToShip || cfg.AdvanceFeeCapPercentNotReady != 10 || !cfg.AdvanceRefundOnCancel {
		t.Fatalf("defaults %+v", cfg)
	}
	bd := rulesForCountry("BD", cfg)
	if !bd.Applies || bd.RefundDueDays != 3 || bd.ForceMajeureHours != 72 || bd.MaxDispatchSLAHours != 48 {
		t.Fatalf("BD rules %+v", bd)
	}
	// an ops write through the global layer cannot exceed the Bangladeshi bounds: clamped at run time
	wild := cfg
	wild.AdvanceRefundDueDays, wild.AdvanceRefundForceMajeureHours, wild.AdvanceFeeCapPercentNotReady = 30, 240, 100
	if r := rulesForCountry("BD", wild); r.RefundDueDays != 10 || r.ForceMajeureHours != 72 || r.CapPercentNotReady != 10 {
		t.Fatalf("clamps %+v", r)
	}
	if err := wild.ValidateForCountry("BD"); err == nil || len(apperr.From(err).Fields) != 3 {
		t.Fatalf("BD validation: %v", err)
	}
	// another country never gets Bangladesh's rules
	au := rulesForCountry("AU", wild)
	if au.Applies || au.RefundDueDays != 0 || wild.ValidateForCountry("AU") != nil {
		t.Fatalf("AU rules %+v", au)
	}
	if disclosuresFor(au, cfg, money.BDT(12000), "bkash") != nil {
		t.Fatal("disclosures outside Bangladesh")
	}
	if v := complianceView(au, cfg); v.Applies || len(v.Rules) != 0 || !strings.Contains(v.Disclaimer, "AU") {
		t.Fatalf("AU view %+v", v)
	}

	// A3: goods not ready to ship → at most 10 % of the goods value (total − delivery)
	o := contracts.OrderSnapshot{Totals: contracts.OrderTotals{Total: money.BDT(110000), Delivery: money.BDT(10000)}}
	if got := bd.capFee(50000, o); got != 50000 {
		t.Fatalf("ready to ship: %d", got)
	}
	nr := cfg
	nr.AdvanceFeeGoodsReadyToShip = false
	if got := rulesForCountry("BD", nr).capFee(50000, o); got != 10000 {
		t.Fatalf("not ready: %d", got)
	}
	if got := rulesForCountry("AU", nr).capFee(50000, o); got != 50000 {
		t.Fatalf("not ready outside BD: %d", got)
	}
	// BUG-0502: an order with a pre-order line is not ready to ship whatever the workspace attestation says
	pre := o
	pre.HasPreOrder = true
	if got := bd.capFee(50000, pre); !bd.GoodsReadyToShip || got != 10000 {
		t.Fatalf("pre-order with the attestation on: %d", got)
	}
	if got := rulesForCountry("AU", cfg).capFee(50000, pre); got != 50000 {
		t.Fatalf("pre-order outside BD: %d", got)
	}
	if !strings.Contains(notReadyReason(pre), "pre-order") || strings.Contains(notReadyReason(o), "pre-order") {
		t.Fatalf("not-ready reasons %q / %q", notReadyReason(pre), notReadyReason(o))
	}

	// A10: bKash refunds within 60 days of the payment only
	paid := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	adv := AdvancePayment{Provider: "bkash", PaidAt: &paid}
	must.NoErr(t, bd.refundWindowOpen(adv, paid.Add(59*24*time.Hour)), "day 59")
	if err := bd.refundWindowOpen(adv, paid.Add(61*24*time.Hour)); !apperr.HasCode(err, "refund_window_closed") {
		t.Fatalf("day 61: %v", err)
	}
	adv.Provider = "nagad"
	must.NoErr(t, bd.refundWindowOpen(adv, paid.Add(400*24*time.Hour)), "not bKash")

	// A8: force majeure / out of stock use the 72-hour clock
	for _, r := range []string{"out_of_stock", "Force majeure: flood", "out of stock"} {
		if !forceMajeureReason(r) {
			t.Errorf("%q is force majeure", r)
		}
	}
	if forceMajeureReason("customer changed their mind") {
		t.Error("a customer cancellation is not force majeure")
	}

	// A13: Bangla-first disclosures with the refund deadline in Bangla digits
	ds := disclosuresFor(bd, cfg, money.BDT(12000), "bkash")
	keys := map[string]Disclosure{}
	for _, d := range ds {
		keys[d.Key] = d
		if d.BN == "" || d.EN == "" || !strings.Contains(d.Source, "kb/legal/") {
			t.Errorf("disclosure %+v", d)
		}
	}
	if r := keys["refund"]; !strings.Contains(r.BN, "৩ দিনের") || !strings.Contains(r.BN, "বিকাশ") {
		t.Fatalf("refund disclosure %+v", r)
	}
	// BUG-0589: the refund statement names a provider only when it is known; otherwise the account the shopper paid
	// from, never bKash by default and never "the same the same payment method"
	refundOf := func(provider string) Disclosure {
		for _, d := range disclosuresFor(bd, cfg, money.BDT(12000), provider) {
			if d.Key == "refund" {
				return d
			}
		}
		t.Fatalf("no refund disclosure for %q", provider)
		return Disclosure{}
	}
	for _, p := range []string{"", "unknown_wallet"} {
		r := refundOf(p)
		if strings.Contains(r.EN, "bKash") || strings.Contains(r.BN, "বিকাশ") || strings.Contains(r.EN, "the same the same") ||
			!strings.Contains(r.EN, "to the same account you paid from within 3 days") || !strings.Contains(r.BN, "যে অ্যাকাউন্ট থেকে পেমেন্ট করেছেন") ||
			!strings.Contains(r.BN, "৩ দিনের") {
			t.Errorf("generic refund statement for %q: %+v", p, r)
		}
	}
	if r := refundOf(countrypack.ProviderSSLCommerz); !strings.Contains(r.EN, "to the same card account") || !strings.Contains(r.BN, "একই কার্ড অ্যাকাউন্টে") {
		t.Errorf("card refund statement (D-606): %+v", r)
	}
	if r := refundOf(countrypack.ProviderNagad); !strings.Contains(r.EN, "to the same Nagad account") || strings.Contains(r.EN, "bKash") {
		t.Errorf("Nagad refund statement: %+v", r)
	}
	if _, ok := keys["complaints"]; ok {
		t.Fatal("complaints disclosure without a complaint contact")
	}
	// D-587: shopper copy names the shop as the seller and never the software vendor (owletly appears to shoppers at
	// most as the optional "Powered by owletly" footer, which the merchant can turn off).
	vendor := func(s string) bool {
		l := strings.ToLower(s)
		return strings.Contains(l, "owletly") || strings.Contains(s, "ওলেটলি")
	}
	for _, d := range append(ds, disclosuresFor(bd, cfg, money.BDT(12000), countrypack.ProviderSSLCommerz)...) {
		if vendor(d.EN) || vendor(d.BN) {
			t.Errorf("disclosure %q names the vendor: %s / %s", d.Key, d.EN, d.BN)
		}
	}
	for p, n := range providerNotes {
		if vendor(n[0]) || vendor(n[1]) {
			t.Errorf("provider note %s names the vendor: %v", p, n)
		}
	}
	if bnDigits("2026") != "২০২৬" {
		t.Fatalf("bnDigits: %s", bnDigits("2026"))
	}
}
