package books

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func capturedEvent(order, attempt uuid.UUID, provider string, amount int64) contracts.PaymentEvent {
	return contracts.PaymentEvent{AttemptID: attempt, Number: 1, Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order",
		RefID: order, Provider: provider, Mode: contracts.PaymentModeSimulator, Status: contracts.PaymentCaptured,
		Amount: money.BDT(amount), AmountCaptured: money.BDT(amount), AmountRefunded: money.BDT(0)}
}

func refundedEvent(captured contracts.PaymentEvent, amount int64) contracts.PaymentEvent {
	ev := captured
	ev.Status, ev.AmountRefunded = contracts.PaymentPartiallyRefunded, money.BDT(amount)
	ev.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: captured.AttemptID, Amount: money.BDT(amount), Status: contracts.PaymentRefundSucceeded}
	return ev
}

func (e *testEnv) paymentBySource(t *testing.T, ref string) (Payment, bool) {
	t.Helper()
	var p Payment
	var ok bool
	if err := e.s.readTx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, ok, err = paymentWhere(ctx, tx, false, `p.source_module = 'payments' AND p.source_ref = $1`, ref)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return p, ok
}

// A bKash prepayment captured online is a customer advance in the bKash wallet, applied to the invoice at dispatch;
// a partial refund before dispatch pays the advance back; duplicates post once; the books echo is tagged payments.
func TestOnlinePrepaymentCaptureAndRefund(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	cap1 := capturedEvent(order, uuid.New(), "bkash", 257000)
	e.publish(t, contracts.EventPaymentCaptured, day, cap1)
	e.publish(t, contracts.EventPaymentCaptured, day, cap1) // duplicate delivery
	e.drain(t)
	if e.balance(t, "1150", Date{}) != 257000 || e.balance(t, "2310", Date{}) != 257000 {
		t.Fatalf("capture: 1150 %d 2310 %d", e.balance(t, "1150", Date{}), e.balance(t, "2310", Date{}))
	}
	p, ok := e.paymentBySource(t, refCapture(cap1.AttemptID))
	if !ok || p.Method != MethodBkash || p.OrderID == nil || *p.OrderID != order || p.Ref != cap1.AttemptID.String() {
		t.Fatalf("books payment %+v (found %v)", p, ok)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.outbox WHERE type = 'books.payment.recorded' AND data->>'source_module' = 'payments'`); n != 1 {
		t.Fatalf("payment echoes tagged payments = %d", n)
	}
	// dispatch: the invoice takes the online prepayment in full
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order, contact, "SO-9", map[string]any{"payment_method": "prepaid",
		"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.State != InvPaid || inv.AmountDueMinor != 0 || e.balance(t, "2310", Date{}) != 0 {
		t.Fatalf("invoice %+v; 2310 %d", inv, e.balance(t, "2310", Date{}))
	}
	// a refund after dispatch (a goodwill refund without a return): the payment is un-applied and paid back
	ref := refundedEvent(cap1, 7000)
	e.publish(t, contracts.EventPaymentRefunded, day.Add(48*time.Hour), ref)
	e.publish(t, contracts.EventPaymentRefunded, day.Add(48*time.Hour), ref)
	e.drain(t)
	if e.balance(t, "1150", Date{}) != 250000 || e.balance(t, "1120", Date{}) != 7000 || e.balance(t, "2310", Date{}) != 0 {
		t.Fatalf("refund: 1150 %d AR %d", e.balance(t, "1150", Date{}), e.balance(t, "1120", Date{}))
	}
	if _, ok := e.paymentBySource(t, "refund:"+ref.Refund.ID.String()); !ok {
		t.Fatal("refund payment not tagged payments")
	}
	e.assertBooksSound(t)
}

// A Stripe capture goes to the card processor clearing account (added to charts provisioned before it existed); a
// refund of a returned order pays the open credit note; the payout clears the account with the fees expensed; a
// chargeback holds the money and, lost, pays the capture back from the hold — and clearing nets to zero.
func TestCardClearingSettlementAndDisputes(t *testing.T) {
	e := newTestEnv(t)
	e.company(t) // a chart provisioned before the payments accounts: they are added on first use
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	o1, o2, contact := uuid.New(), uuid.New(), uuid.New()
	c1 := capturedEvent(o1, uuid.New(), "stripe", 257000)
	c2 := capturedEvent(o2, uuid.New(), "stripe", 257000)
	e.publish(t, contracts.EventPaymentCaptured, day, c1)
	e.publish(t, contracts.EventPaymentCaptured, day, c2)
	e.drain(t)
	if e.balance(t, "1156", Date{}) != 514000 || e.balance(t, "2310", Date{}) != 514000 {
		t.Fatalf("captures: 1156 %d 2310 %d", e.balance(t, "1156", Date{}), e.balance(t, "2310", Date{}))
	}
	if p, _ := e.paymentBySource(t, refCapture(c1.AttemptID)); p.Method != MethodCard {
		t.Fatalf("stripe capture method %s", p.Method)
	}
	// order 1 is delivered then partly returned: the return's credit note is paid by the online refund
	for _, ev := range []string{EvOrderDispatched, EvOrderDelivered} {
		e.publish(t, ev, day.Add(time.Hour), orderEvent(o1, contact, "SO-11", map[string]any{"payment_method": "prepaid", "cod_collected_minor": 0}))
	}
	e.drain(t)
	e.publish(t, EvReturnRefunded, day.Add(2*time.Hour), map[string]any{"return_id": uuid.New(), "number": "RET-1", "order_id": o1,
		"order_number": "SO-11", "state": "refunded", "currency": "BDT", "refund_minor": 125000, "contact_id": contact})
	e.drain(t)
	r1 := refundedEvent(c1, 125000)
	e.publish(t, contracts.EventPaymentRefunded, day.Add(3*time.Hour), r1)
	e.drain(t)
	if _, ok := e.paymentBySource(t, "refund:"+r1.Refund.ID.String()+":cn"); !ok {
		t.Fatal("the refund did not pay the credit note")
	}
	var openCN int
	if err := e.s.readTx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, ok, err := openOrderCreditNote(ctx, tx, o1, false)
		if ok {
			openCN = 1
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if openCN != 0 {
		t.Fatal("credit note still open after the refund")
	}
	// order 2: chargeback opened (money held), then lost (paid back from the hold)
	disp := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: c2.AttemptID, Purpose: c2.Purpose, RefType: "sales.order", RefID: o2,
		Provider: "stripe", Status: "open", Reason: "fraudulent", Amount: money.BDT(257000)}
	e.publish(t, contracts.EventDisputeOpened, day.Add(4*time.Hour), disp)
	e.drain(t)
	if e.balance(t, "1157", Date{}) != 257000 {
		t.Fatalf("held %d", e.balance(t, "1157", Date{}))
	}
	lost := disp
	lost.Status, lost.Outcome = "lost", "lost"
	e.publish(t, contracts.EventDisputeClosed, day.Add(5*time.Hour), lost)
	e.publish(t, contracts.EventDisputeClosed, day.Add(5*time.Hour), lost)
	e.publish(t, contracts.EventDisputeOpened, day.Add(6*time.Hour), disp) // a late duplicate of the opening
	e.drain(t)
	if e.balance(t, "1157", Date{}) != 0 || e.balance(t, "2310", Date{}) != 0 {
		t.Fatalf("after lost chargeback: held %d advances %d", e.balance(t, "1157", Date{}), e.balance(t, "2310", Date{}))
	}
	// the payout: gross = what is left in clearing, fees expensed, net to the bank
	gross := e.balance(t, "1156", Date{})
	if gross != 257000-125000 {
		t.Fatalf("clearing before payout %d", gross)
	}
	arrival := day.Add(72 * time.Hour)
	set := contracts.SettlementEvent{SettlementID: uuid.New(), Provider: "stripe", ProviderSettlementID: "po_123", Status: "paid",
		Gross: money.BDT(gross), Fees: money.BDT(3900), Net: money.BDT(gross - 3900), ArrivalDate: &arrival, Lines: 2}
	e.publish(t, contracts.EventSettlementRecorded, arrival, set)
	e.publish(t, contracts.EventSettlementRecorded, arrival, set)
	e.drain(t)
	if e.balance(t, "1156", Date{}) != 0 || e.balance(t, "6310", Date{}) != 3900 || e.balance(t, "1110", Date{}) != gross-3900 {
		t.Fatalf("payout: clearing %d fees %d bank %d", e.balance(t, "1156", Date{}), e.balance(t, "6310", Date{}), e.balance(t, "1110", Date{}))
	}
	// a won chargeback releases the hold back to clearing
	c3 := capturedEvent(uuid.New(), uuid.New(), "stripe", 50000)
	e.publish(t, contracts.EventPaymentCaptured, day, c3)
	won := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: c3.AttemptID, Purpose: c3.Purpose, RefType: "sales.order", RefID: c3.RefID,
		Provider: "stripe", Status: "open", Amount: money.BDT(50000)}
	e.publish(t, contracts.EventDisputeOpened, day.Add(time.Hour), won)
	won.Status, won.Outcome = "won", "won"
	e.publish(t, contracts.EventDisputeClosed, day.Add(2*time.Hour), won)
	e.drain(t)
	if e.balance(t, "1157", Date{}) != 0 || e.balance(t, "1156", Date{}) != 50000 {
		t.Fatalf("won: held %d clearing %d", e.balance(t, "1157", Date{}), e.balance(t, "1156", Date{}))
	}
	e.assertBooksSound(t)
}

// An online order prepayment is never forfeited by the advance policy (retain is for advance fees, D-051): a
// cancelled order keeps it as a liability until the refund.
func TestOnlinePrepaymentIsNotForfeited(t *testing.T) {
	e := newTestEnv(t)
	tid := e.Tenant
	if _, err := e.Deps.Settings.Set(e.ctx, &tid, ModuleID, map[string]any{"advance_on_cancel": AdvanceRetain}, "test"); err != nil {
		t.Fatal(err)
	}
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	cp := capturedEvent(order, uuid.New(), "bkash", 257000)
	e.publish(t, contracts.EventPaymentCaptured, day, cp)
	adv := capturedEvent(order, uuid.New(), "bkash", 7000)
	adv.Purpose = contracts.PaymentPurposeAdvanceFee
	e.publish(t, contracts.EventPaymentCaptured, day, adv)
	e.drain(t)
	e.publish(t, EvOrderCancelled, day.Add(time.Hour), orderEvent(order, contact, "SO-12", nil))
	e.drain(t)
	if e.balance(t, "2310", Date{}) != 257000 || e.balance(t, "4900", Date{}) != 7000 {
		t.Fatalf("cancelled: advances %d forfeited %d", e.balance(t, "2310", Date{}), e.balance(t, "4900", Date{}))
	}
	e.publish(t, contracts.EventPaymentRefunded, day.Add(2*time.Hour), refundedEvent(cp, 257000))
	e.drain(t)
	if e.balance(t, "2310", Date{}) != 0 || e.balance(t, "1150", Date{}) != 7000 {
		t.Fatalf("refunded: advances %d wallet %d", e.balance(t, "2310", Date{}), e.balance(t, "1150", Date{}))
	}
	e.assertBooksSound(t)
}
