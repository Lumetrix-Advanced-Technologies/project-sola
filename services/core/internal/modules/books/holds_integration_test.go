package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// advanceCapture is payments.payment.captured of an advance fee shield collected through payments.
func advanceCapture(order, attempt uuid.UUID, amount int64) contracts.PaymentEvent {
	ev := capturedEvent(order, attempt, "bkash", amount)
	ev.Purpose = contracts.PaymentPurposeAdvanceFee
	return ev
}

// heldAdvance is shield.advance_fee.paid of a late, duplicate or mismatching advance shield holds to refund: on rail
// payments (attempt) or, attempt nil, on the deprecated wallet rail.
func heldAdvance(order, advance uuid.UUID, attempt *uuid.UUID, amount int64, at time.Time) map[string]any {
	ev := map[string]any{"advance_fee_id": advance, "order_id": order, "amount_minor": amount, "currency": "BDT", "wallet_provider": "bkash",
		"trx_id": "BKHELD-" + advance.String()[:8], "paid_at": at, "unallocated": true, "rail": "wallet", "provider": "bkash"}
	if attempt != nil {
		ev["rail"], ev["payment_attempt_id"], ev["trx_id"] = "payments", *attempt, ""
	}
	return ev
}

func (e *testEnv) heldFlag(t *testing.T, sourceModule, ref string) bool {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM books.payments WHERE source_module = $1 AND source_ref = $2 AND held_for_refund`, sourceModule, ref) == 1
}

// BUG-1009: an advance shield holds to refund (a duplicate or late payment) stays a customer advance owed back to the
// shopper: whether its hold or its capture is seen first, it does not settle the order's invoice at dispatch; a
// capture applied to the open invoice before its hold arrives is un-applied; its refund pays the shopper back without
// touching the invoice, and the courier's COD then settles exactly the rest. Before, books applied every advance
// capture to the invoice, so the invoice looked paid by money that went back to the shopper.
func TestHeldAdvanceNotAppliedToInvoice(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	a1, d1, d2 := uuid.New(), uuid.New(), uuid.New()

	// the allocated advance, then a duplicate whose hold arrives before its capture
	e.publish(t, contracts.EventPaymentCaptured, day, advanceCapture(order, a1, 7000))
	e.drain(t)
	e.publish(t, EvAdvancePaid, day, heldAdvance(order, uuid.New(), &d1, 7000, day))
	e.drain(t)
	e.publish(t, contracts.EventPaymentCaptured, day, advanceCapture(order, d1, 7000))
	e.drain(t)
	if !e.heldFlag(t, "payments", refCapture(d1)+":advance") || e.heldFlag(t, "payments", refCapture(a1)+":advance") {
		t.Fatal("only the duplicate is held")
	}
	if e.balance(t, "2310", Date{}) != 14000 {
		t.Fatalf("customer advances %d", e.balance(t, "2310", Date{}))
	}
	// dispatch: the invoice takes the allocated advance only
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order, contact, "SO-H1", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.AmountDueMinor != 250000 || e.balance(t, "2310", Date{}) != 7000 {
		t.Fatalf("invoice %+v; held advances %d", inv, e.balance(t, "2310", Date{}))
	}

	// a late duplicate captured after dispatch settles the open invoice until its hold arrives, then is un-applied
	e.publish(t, contracts.EventPaymentCaptured, day.Add(30*time.Hour), advanceCapture(order, d2, 7000))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.AmountDueMinor != 243000 {
		t.Fatalf("before the hold: due %d", inv.AmountDueMinor)
	}
	e.publish(t, EvAdvancePaid, day.Add(30*time.Hour), heldAdvance(order, uuid.New(), &d2, 7000, day.Add(30*time.Hour)))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.AmountDueMinor != 250000 || !e.heldFlag(t, "payments", refCapture(d2)+":advance") {
		t.Fatalf("after the hold: due %d", inv.AmountDueMinor)
	}

	// delivery: the courier collected total − the allocated advance, which settles the invoice exactly
	e.publish(t, EvOrderDelivered, day.Add(48*time.Hour), orderEvent(order, contact, "SO-H1",
		map[string]any{"delivered_at": day.Add(48 * time.Hour), "cod_collected_minor": 250000}))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.State != InvPaid || e.balance(t, "1131", Date{}) != 250000 {
		t.Fatalf("after delivery %+v; courier receivable %d", inv, e.balance(t, "1131", Date{}))
	}
	// shield refunds both duplicates: the shopper gets them back, the invoice is untouched
	e.publish(t, contracts.EventPaymentRefunded, day.Add(50*time.Hour), refundedEvent(advanceCapture(order, d1, 7000), 7000))
	e.publish(t, contracts.EventPaymentRefunded, day.Add(50*time.Hour), refundedEvent(advanceCapture(order, d2, 7000), 7000))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.State != InvPaid || e.balance(t, "2310", Date{}) != 0 || e.balance(t, "1120", Date{}) != 0 ||
		e.balance(t, "1150", Date{}) != 7000 {
		t.Fatalf("after the refunds %+v; advances %d AR %d wallet %d", inv, e.balance(t, "2310", Date{}), e.balance(t, "1120", Date{}),
			e.balance(t, "1150", Date{}))
	}
	e.assertBooksSound(t)
}

// BUG-1009: the advance policy (retain on cancellation) forfeits the order's own advance but never a held one: that
// money goes back to the shopper (legal A11), and its refund still posts afterwards.
func TestHeldAdvanceIsNotForfeited(t *testing.T) {
	e := newTestEnv(t)
	tid := e.Tenant
	_, err := e.Deps.Settings.Set(e.ctx, &tid, ModuleID, map[string]any{"advance_on_cancel": AdvanceRetain}, "test")
	must.NoErr(t, err)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	a1, d1 := uuid.New(), uuid.New()
	e.publish(t, contracts.EventPaymentCaptured, day, advanceCapture(order, a1, 7000))
	e.publish(t, contracts.EventPaymentCaptured, day, advanceCapture(order, d1, 7000))
	e.drain(t)
	e.publish(t, EvAdvancePaid, day, heldAdvance(order, uuid.New(), &d1, 7000, day)) // the hold after the capture
	e.drain(t)
	e.publish(t, EvOrderCancelled, day.Add(time.Hour), orderEvent(order, contact, "SO-H2", nil))
	e.drain(t)
	if e.balance(t, "4900", Date{}) != 7000 || e.balance(t, "2310", Date{}) != 7000 {
		t.Fatalf("cancelled: forfeited %d advances %d", e.balance(t, "4900", Date{}), e.balance(t, "2310", Date{}))
	}
	e.publish(t, contracts.EventPaymentRefunded, day.Add(2*time.Hour), refundedEvent(advanceCapture(order, d1, 7000), 7000))
	e.drain(t)
	if e.balance(t, "2310", Date{}) != 0 || e.balance(t, "1150", Date{}) != 7000 {
		t.Fatalf("refunded: advances %d wallet %d", e.balance(t, "2310", Date{}), e.balance(t, "1150", Date{}))
	}
	e.assertBooksSound(t)
}

// BUG-1009: when the merchant reinstates the order (shield.advance_fee.allocated), the held advance settles the open
// invoice like any advance; a reinstatement seen before its hold wins (the payment is never held). Both rails.
func TestReinstatedAdvanceSettlesTheInvoice(t *testing.T) {
	e := newTestEnv(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

	// rail payments: held, dispatched without it, then reinstated
	order, contact, late := uuid.New(), uuid.New(), uuid.New()
	adv := uuid.New()
	e.publish(t, EvAdvancePaid, day, heldAdvance(order, adv, &late, 7000, day))
	e.publish(t, contracts.EventPaymentCaptured, day, advanceCapture(order, late, 7000))
	e.drain(t)
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order, contact, "SO-H3", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.AmountDueMinor != 257000 {
		t.Fatalf("dispatched with a held advance: due %d", inv.AmountDueMinor)
	}
	e.publish(t, EvAdvanceAllocated, day.Add(25*time.Hour), map[string]any{"advance_fee_id": adv, "order_id": order, "amount_minor": 7000,
		"currency": "BDT", "rail": "payments", "provider": "bkash", "payment_attempt_id": late, "reason": "order reinstated"})
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order); inv.AmountDueMinor != 250000 || e.heldFlag(t, "payments", refCapture(late)+":advance") {
		t.Fatalf("reinstated: due %d", inv.AmountDueMinor)
	}

	// the deprecated wallet rail: held, then reinstated before dispatch: the invoice takes it at dispatch
	order2, wal := uuid.New(), uuid.New()
	e.publish(t, EvAdvancePaid, day, heldAdvance(order2, wal, nil, 7000, day))
	e.drain(t)
	if !e.heldFlag(t, "shield", refAdvance(wal)) {
		t.Fatal("wallet advance not held")
	}
	e.publish(t, EvAdvanceAllocated, day.Add(time.Hour), map[string]any{"advance_fee_id": wal, "order_id": order2, "amount_minor": 7000,
		"currency": "BDT", "rail": "wallet"})
	e.drain(t)
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order2, contact, "SO-H4", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order2); inv.AmountDueMinor != 250000 || e.heldFlag(t, "shield", refAdvance(wal)) {
		t.Fatalf("wallet advance reinstated: due %d", inv.AmountDueMinor)
	}

	// a reinstatement seen before its hold: the payment is booked unheld and settles the open invoice at capture
	order3, att3, adv3 := uuid.New(), uuid.New(), uuid.New()
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order3, contact, "SO-H5", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	e.publish(t, EvAdvanceAllocated, day.Add(25*time.Hour), map[string]any{"advance_fee_id": adv3, "order_id": order3, "rail": "payments",
		"payment_attempt_id": att3})
	e.drain(t)
	e.publish(t, EvAdvancePaid, day.Add(25*time.Hour), heldAdvance(order3, adv3, &att3, 7000, day))
	e.publish(t, contracts.EventPaymentCaptured, day.Add(25*time.Hour), advanceCapture(order3, att3, 7000))
	e.drain(t)
	if inv, _ := e.orderInvoice(t, order3); inv.AmountDueMinor != 250000 || e.heldFlag(t, "payments", refCapture(att3)+":advance") {
		t.Fatalf("released before its hold: due %d", inv.AmountDueMinor)
	}
	e.assertBooksSound(t)
}
