package checkout_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
)

func nagadReady() contracts.PaymentProviderStatus {
	return contracts.PaymentProviderStatus{Name: "nagad", Available: true, Enabled: true, Ready: true,
		Mode: contracts.PaymentModeSimulator, Methods: []string{"nagad"}, RefundMode: contracts.PaymentRefundModeManual}
}

// Founders' decision of 2026-12-02: bKash and Nagad are both first-class Bangladesh providers. A Bangladeshi cart link
// offers cash on delivery (default), bKash and Nagad, each only while payments says the provider is usable; the
// shopper's choice opens the attempt with that provider and the order records it.
func TestPayFirstWithNagad(t *testing.T) {
	h := setupOnline(t, bkashReady(), nagadReady())
	p := h.page(t)
	if got := strings.Join(methods(p), ","); got != "cod,online:bkash,online:nagad" || p.Default != "cod" {
		t.Fatalf("BD options = %s (default %s)", got, p.Default)
	}
	ng, _ := optionOf(p, "online:nagad")
	if ng.Kind != checkout.PayKindOnline || ng.Provider != "nagad" || ng.Channel != "nagad" || ng.Mode != "simulator" ||
		ng.Label != "Pay now with Nagad" || ng.LabelBN == "" {
		t.Fatalf("nagad option = %+v", ng)
	}

	// the shopper chooses Nagad: the attempt is opened with Nagad, the draft order records nagad as its method
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("nagad")), 201)
	if res.NextAction.Type != checkout.NextPayOnline || res.NextAction.Provider != "nagad" || res.Payment == nil ||
		res.Payment.Provider != "nagad" || res.Payment.Method != "nagad" {
		t.Fatalf("submit = %+v (payment %+v)", res.NextAction, res.Payment)
	}
	if req := h.pay.lastRequest(); req.Provider != "nagad" || req.Purpose != contracts.PaymentPurposeOrderPrepayment {
		t.Fatalf("payment request = %+v", req)
	}
	if call := h.ord.created[len(h.ord.created)-1]; call.In.PaymentMethod != "nagad" || call.In.Submit {
		t.Fatalf("order created with %+v", call.In)
	}
	var orderID uuid.UUID
	for id := range h.ord.orders {
		orderID = id
	}

	// declined at Nagad: the hold is released, the shopper may retry (Nagad again) or take cash on delivery
	stURL := "/orders/" + res.PublicStatusToken
	a1 := attemptOf(res.NextAction.PaymentURL)
	h.publishPayment(t, contracts.EventPaymentFailed, h.pay.settle(a1, contracts.PaymentFailed))
	st := mustJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
	if st.NextAction.Type != checkout.NextPaymentFailed || !st.NextAction.CanRetry || st.Payment.State != "failed" || st.Payment.Provider != "nagad" {
		t.Fatalf("after the decline = %+v", st)
	}
	st = mustJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	a2 := attemptOf(st.NextAction.PaymentURL)
	if a2 == a1 || h.pay.lastRequest().Provider != "nagad" || !strings.HasSuffix(h.pay.lastRequest().IdempotencyKey, ":2") {
		t.Fatalf("retry = %+v", h.pay.lastRequest())
	}
	// the second attempt expires (abandoned on Nagad's page): released again
	h.publishPayment(t, contracts.EventPaymentExpired, h.pay.settle(a2, contracts.PaymentExpired))
	if st = mustJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200); st.Payment.State != "failed" ||
		st.NextAction.FailureCode != "payment_expired" {
		t.Fatalf("after the expiry = %+v", st)
	}
	// third attempt captured: the order is confirmed already paid, the money recorded as Nagad's
	st = mustJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	a3 := attemptOf(st.NextAction.PaymentURL)
	h.publishPayment(t, contracts.EventPaymentCaptured, h.pay.settle(a3, contracts.PaymentCaptured))
	o := h.ord.order(orderID)
	if o.Status != contracts.StatusPendingVerification || o.Totals.Due.Minor != 0 {
		t.Fatalf("order after the capture = %s due %d", o.Status, o.Totals.Due.Minor)
	}
	if rec := h.ord.recordedFor(orderID); len(rec) != 1 || rec[0].Method != "nagad" || rec[0].Kind != "prepaid" {
		t.Fatalf("recorded = %+v", rec)
	}
}

// Each provider is offered only while it is usable: Nagad killed by its own switch (or not ready) leaves bKash and
// cash on delivery; a store may drop Nagad from payment_methods; Nagad never exists outside Bangladesh.
func TestNagadChoiceFollowsReadinessAndCountry(t *testing.T) {
	h := setupOnline(t, bkashReady(), nagadReady())
	killed := nagadReady()
	killed.Enabled, killed.Reason = false, contracts.PaymentReasonKilled
	h.pay.setProviders(bkashReady(), killed)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("nagad killed = %s", got)
	}
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("nagad")); rec.Code != 400 || !strings.Contains(rec.Body.String(), "payment_method") {
		t.Fatalf("online:nagad while killed = %d %s", rec.Code, rec.Body)
	}
	notReady := nagadReady()
	notReady.Ready, notReady.Reason = false, contracts.PaymentReasonCredentialsMissing
	h.pay.setProviders(bkashReady(), notReady)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("nagad not ready = %s", got)
	}
	// bKash killed, Nagad ready: Nagad alone
	bk := bkashReady()
	bk.Enabled, bk.Reason = false, contracts.PaymentReasonKilled
	h.pay.setProviders(bk, nagadReady())
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:nagad" {
		t.Fatalf("bkash killed = %s", got)
	}
	// the store does not take Nagad
	h.pay.setProviders(bkashReady(), nagadReady())
	h.set(t, map[string]any{"payment_methods": []any{"cod", "bkash"}})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("store without nagad = %s", got)
	}
	// Australia: the pack has no wallets, whatever a provider list says
	h.set(t, map[string]any{"payment_methods": []any{"cod", "bkash", "nagad", "card"}})
	h.inCountry("AU")
	h.pay.setProviders(stripeStatus(true, true), nagadReady())
	if got := strings.Join(methods(h.page(t)), ","); got != "online:stripe" {
		t.Fatalf("AU = %s", got)
	}
}

func optionOf(p *checkout.PublicPayment, method string) (checkout.PaymentOption, bool) {
	for _, o := range p.Options {
		if o.Method == method {
			return o, true
		}
	}
	return checkout.PaymentOption{}, false
}
