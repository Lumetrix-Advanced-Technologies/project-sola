package pulse_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// payments.payment.* events bring the provider's real fee into the order's economics (gateway_fee_minor and net
// profit); redeliveries and out-of-order refunds converge; lost chargebacks count once; other references are ignored.
func TestOnlinePaymentFeesInEconomics(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	o.Paid = 100000 // sales recorded the online prepayment
	h.place(o)
	attempt := uuid.New()
	fee := money.BDT(1850)
	captured := contracts.PaymentEvent{AttemptID: attempt, Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order", RefID: o.ID,
		Provider: "bkash", Status: contracts.PaymentCaptured, Amount: money.BDT(100000), AmountCaptured: money.BDT(100000), Fee: &fee}
	h.emit(contracts.EventPaymentCaptured, attempt.String(), captured, h.at(5, 5))
	h.emit(contracts.EventPaymentCaptured, attempt.String(), captured, h.at(5, 5)) // redelivery
	h.deliver(o, 6000)
	e := h.econ(o)
	if e.GatewayFeeMinor != 1850 || e.CODFeeMinor != 0 {
		t.Fatalf("economics with the real fee: %+v", e)
	}
	if want := int64(100000 - 30000 - 6000 - 1850 - 2000); e.NetProfitMinor != want {
		t.Fatalf("net profit %d, want %d", e.NetProfitMinor, want)
	}
	// a refund keeps the fee (the provider does not give it back); out-of-order cumulative reports converge
	refunded := captured
	refunded.AmountRefunded = money.BDT(40000)
	refunded.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: attempt, Amount: money.BDT(40000)}
	h.emit(contracts.EventPaymentRefunded, attempt.String(), refunded, h.at(4, 0))
	early := refunded
	early.AmountRefunded = money.BDT(10000)
	h.emit(contracts.EventPaymentRefunded, attempt.String(), early, h.at(4, 1))
	if e := h.econ(o); e.GatewayFeeMinor != 1850 {
		t.Fatalf("after refund: %+v", e)
	}
	// a lost chargeback counts once
	lost := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: attempt, RefType: "sales.order", RefID: o.ID, Provider: "bkash",
		Status: "lost", Outcome: "lost", Amount: money.BDT(60000)}
	h.emit(contracts.EventDisputeClosed, attempt.String(), lost, h.at(3, 0))
	h.emit(contracts.EventDisputeClosed, attempt.String(), lost, h.at(3, 0))
	if n := h.sqlInt(`SELECT (online->$1->>'lost_minor')::bigint FROM pulse.order_costs WHERE order_id = $2`, attempt.String(), o.ID); n != 60000 {
		t.Fatalf("lost recorded %d times the amount", n/60000)
	}
	// a payment of something that is not an order is not pulse's business
	other := captured
	other.RefType, other.RefID, other.AttemptID = "billing.invoice", uuid.New(), uuid.New()
	h.emit(contracts.EventPaymentCaptured, other.AttemptID.String(), other, h.at(3, 0))
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_costs WHERE order_id = $1`, other.RefID); n != 0 {
		t.Fatalf("non-order payment stored")
	}
}
