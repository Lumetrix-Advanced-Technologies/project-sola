package pulse_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The Bangladesh card contingency (D-585 / D-586): a card payment through the merchant's own SSLCommerz store brings
// SSLCommerz's real fee (amount − store_amount from its validation API) into the order's economics like any provider's
// fee — the 2.5 % card fee replaces the 1.5 % wallet estimate — and keeps it after a refund.
func TestSSLCommerzCardFeeInEconomics(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 125000, 0, 30000)
	o.Paid = 125000
	h.place(o)
	attempt := uuid.New()
	fee := money.BDT(3125)
	captured := contracts.PaymentEvent{AttemptID: attempt, Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order", RefID: o.ID,
		Provider: "sslcommerz", Status: contracts.PaymentCaptured, Amount: money.BDT(125000), AmountCaptured: money.BDT(125000), Fee: &fee}
	h.emit(contracts.EventPaymentCaptured, attempt.String(), captured, h.at(5, 5))
	h.emit(contracts.EventPaymentCaptured, attempt.String(), captured, h.at(5, 5)) // redelivery
	h.deliver(o, 6000)
	if e := h.econ(o); e.GatewayFeeMinor != 3125 {
		t.Fatalf("economics with SSLCommerz's fee: %+v", e)
	}
	refunded := captured
	refunded.AmountRefunded = money.BDT(125000)
	refunded.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: attempt, Amount: money.BDT(125000)}
	h.emit(contracts.EventPaymentRefunded, attempt.String(), refunded, h.at(4, 0))
	if e := h.econ(o); e.GatewayFeeMinor != 3125 {
		t.Fatalf("the fee stays after a refund: %+v", e)
	}
}
