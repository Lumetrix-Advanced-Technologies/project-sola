package checkout_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// vendorNamed reports shopper copy that names the software vendor, old or new (D-587: owletly appears to shoppers
// at most as the optional "Powered by owletly" footer, never inside the page's own text).
func vendorNamed(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "owletly") || strings.Contains(s, "ওলেটলি")
}

// sslcommerzStatus is the merchant's own SSLCommerz store as payments reports it: usable only while the operator's
// Bangladesh card contingency switch is on (D-585 / D-586); otherwise unavailable with reason contingency_off.
func sslcommerzStatus(on bool) contracts.PaymentProviderStatus {
	p := contracts.PaymentProviderStatus{Name: "sslcommerz", Available: on, Enabled: on, Ready: true,
		Mode: contracts.PaymentModeSimulator, Methods: []string{"card"}, RefundMode: contracts.PaymentRefundModeAPI}
	if !on {
		p.Reason = contracts.PaymentReasonContingencyOff
	}
	return p
}

// The card contingency at a Bangladeshi checkout: dormant by default (no card choice, nothing changed); once payments
// reports the merchant's SSLCommerz store usable, "Card (Visa / Mastercard)" appears after cash on delivery and bKash
// (Nagad is never a checkout choice since 2026-12-07), telling the shopper they pay the shop directly; the pay-first flow then runs exactly as for the wallets.
func TestPayFirstByCardContingency(t *testing.T) {
	h := setupOnline(t, bkashReady(), nagadReady(), sslcommerzStatus(false))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("dormant contingency changes nothing: %s", got)
	}
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("sslcommerz")); rec.Code != 400 {
		t.Fatalf("online:sslcommerz while dormant = %d %s", rec.Code, rec.Body)
	}

	h.pay.setProviders(bkashReady(), nagadReady(), sslcommerzStatus(true))
	// SSLCommerz's website review: the card only once the shop's pages carry its details and policies (BUG-0600,
	// TestSSLCommerzCardNeedsTheShopsSite)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("contingency on, shop's site incomplete = %s", got)
	}
	h.completeShopSite(t)
	p := h.page(t)
	if got := strings.Join(methods(p), ","); got != "cod,online:bkash,online:sslcommerz" || p.Default != "cod" {
		t.Fatalf("contingency on = %s (default %s)", got, p.Default)
	}
	card, _ := optionOf(p, "online:sslcommerz")
	if card.Kind != checkout.PayKindOnline || card.Provider != "sslcommerz" || card.Channel != "card" ||
		card.Label != "Pay now by card (Visa / Mastercard)" || card.LabelBN == "" || !strings.Contains(card.Note, "pay the shop directly") ||
		!strings.Contains(card.Note, "never on this page") || card.NoteBN == "" ||
		vendorNamed(card.Note) || vendorNamed(card.NoteBN) {
		t.Fatalf("card option = %+v", card)
	}
	// the wallets switched off by operations (bKash / Nagad rejected Owletly): card alone next to cash on delivery
	bk, ng := bkashReady(), nagadReady()
	bk.Enabled, bk.Reason = false, contracts.PaymentReasonKilled
	ng.Enabled, ng.Reason = false, contracts.PaymentReasonKilled
	h.pay.setProviders(bk, ng, sslcommerzStatus(true))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:sslcommerz" {
		t.Fatalf("wallets off = %s", got)
	}
	// a store that does not take cards keeps its choice
	h.set(t, map[string]any{"payment_methods": []any{"cod", "bkash"}})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("store without card = %s", got)
	}
	h.set(t, map[string]any{"payment_methods": []any{"cod", "bkash", "card"}})

	// pay-first by card: the attempt is opened with sslcommerz, the order records it; decline → retry → captured
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("sslcommerz"), h.agreeing(t, tok))), 201)
	if res.NextAction.Type != checkout.NextPayOnline || res.NextAction.Provider != "sslcommerz" || res.Payment == nil ||
		res.Payment.Provider != "sslcommerz" || res.Payment.Method != "card" {
		t.Fatalf("submit = %+v (payment %+v)", res.NextAction, res.Payment)
	}
	if req := h.pay.lastRequest(); req.Provider != "sslcommerz" || req.Purpose != contracts.PaymentPurposeOrderPrepayment || req.Amount.Currency != "BDT" {
		t.Fatalf("payment request = %+v", req)
	}
	var orderID uuid.UUID
	for id := range h.ord.orders {
		orderID = id
	}
	if call := h.ord.created[len(h.ord.created)-1]; call.In.PaymentMethod != "sslcommerz" || call.In.Submit {
		t.Fatalf("order created with %+v", call.In)
	}
	stURL := "/orders/" + res.PublicStatusToken
	a1 := attemptOf(res.NextAction.PaymentURL)
	h.publishPayment(t, contracts.EventPaymentFailed, h.pay.settle(a1, contracts.PaymentFailed))
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
	if st.NextAction.Type != checkout.NextPaymentFailed || !st.NextAction.CanRetry || st.Payment.Method != "card" {
		t.Fatalf("after the decline = %+v", st)
	}
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	a2 := attemptOf(st.NextAction.PaymentURL)
	if a2 == a1 || h.pay.lastRequest().Provider != "sslcommerz" {
		t.Fatalf("retry = %+v", h.pay.lastRequest())
	}
	h.publishPayment(t, contracts.EventPaymentCaptured, h.pay.settle(a2, contracts.PaymentCaptured))
	if o := h.ord.order(orderID); o.Status != contracts.StatusPendingVerification || o.Totals.Due.Minor != 0 {
		t.Fatalf("order after the capture = %s due %d", o.Status, o.Totals.Due.Minor)
	}
	if rec := h.ord.recordedFor(orderID); len(rec) != 1 || rec[0].Kind != "prepaid" {
		t.Fatalf("recorded = %+v", rec)
	}
	// the operator switches the contingency off again: the card choice disappears, the paid order is untouched
	h.pay.setProviders(bkashReady(), nagadReady(), sslcommerzStatus(false))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("switched off = %s", got)
	}
	if o := h.ord.order(orderID); o.Status != contracts.StatusPendingVerification {
		t.Fatalf("paid order changed: %s", o.Status)
	}
	// Australia never offers SSLCommerz, even if a provider list named it
	h.inCountry("AU")
	h.pay.setProviders(stripeStatus(true, true), sslcommerzStatus(true))
	if got := strings.Join(methods(h.page(t)), ","); got != "online:stripe" {
		t.Fatalf("AU = %s", got)
	}
}
