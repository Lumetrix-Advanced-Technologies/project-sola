package billing

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Adversarial review 2026-12-02 (revenue: tax excluded from net revenue). A subscription's amount is its price per
// interval as the catalog declares it (renewals re-price it and re-apply the tax). Paying a purchase invoice used to
// store the invoice TOTAL as the subscription amount: with a tax-exclusive price basis that is price + VAT, so the
// revenue report's MRR "net" included the VAT (Tk 1,713.50 instead of Tk 1,490 for closer at 15 %), and a renewal
// priced from the subscription amount would tax the tax.
func TestReviewSubscriptionAmountIsThePriceNotTheTaxedTotal(t *testing.T) {
	h := newHarness(t)
	h.setSettings(map[string]any{"tax": legacyTax(map[string]any{"BDT": BasisExclusive})})
	tid := h.tenant("BD", "BDT")
	res, inv := h.checkoutInvoice(tid, "closer", nil)
	if inv.AmountMinor != 171_350 || inv.NetMinor != 149_000 || inv.TaxMinor != 22_350 {
		t.Fatalf("exclusive purchase invoice %+v", inv)
	}
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(tid)
	if sub.Status != StatusActive || sub.AmountMinor != 149_000 {
		t.Fatalf("subscription amount %d (want the price 149000, not the taxed total)", sub.AmountMinor)
	}
	now := h.env.Clock.Now()
	rep, err := h.s.revenue(h.ctx, contracts.RevenueQuery{From: now.Add(-24 * time.Hour), To: now.Add(24 * time.Hour), ReportingCurrency: "BDT"})
	must.NoErr(t, err)
	var mrr *contracts.MRRRow
	for i := range rep.MRR {
		if rep.MRR[i].Currency == "BDT" {
			mrr = &rep.MRR[i]
		}
	}
	if mrr == nil || mrr.MRRNetMinor != 149_000 {
		t.Fatalf("MRR net must exclude VAT: %+v", rep.MRR)
	}
	// the stored subscription row agrees with the API
	got := testkit.JSON[map[string]any](t, h.do("GET", "/v1/billing/subscription", h.token(tid), nil))
	if s, _ := got["subscription"].(map[string]any); s != nil && s["amount_minor"] != float64(149_000) {
		t.Fatalf("subscription view %v", s)
	}
}
