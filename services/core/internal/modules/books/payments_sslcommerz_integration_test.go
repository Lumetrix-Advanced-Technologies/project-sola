package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The Bangladesh card contingency (D-585 / D-586): an SSLCommerz capture is a customer advance in card & gateway
// clearing 1155; SSLCommerz's own fee (amount − store_amount, reported by its validation API) is posted at capture
// (Dr 6310 / Cr 1155) because SSLCommerz pays out net with no payout report — exactly once whatever the deliveries; a
// refund pays the advance back out of 1155. Other providers' fees are not posted at capture (bKash: from the bank).
func TestSSLCommerzCaptureFeeAndRefund(t *testing.T) {
	e := newTestEnv(t)
	order := uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	cap1 := capturedEvent(order, uuid.New(), "sslcommerz", 125000)
	fee := money.BDT(3125)
	cap1.Fee = &fee
	e.publish(t, contracts.EventPaymentCaptured, day, cap1)
	e.publish(t, contracts.EventPaymentCaptured, day, cap1) // duplicate delivery
	e.drain(t)
	if c, f, adv := e.balance(t, "1155", Date{}), e.balance(t, "6310", Date{}), e.balance(t, "2310", Date{}); c != 121875 || f != 3125 || adv != 125000 {
		t.Fatalf("capture: 1155 %d 6310 %d 2310 %d", c, f, adv)
	}
	p, ok := e.paymentBySource(t, refCapture(cap1.AttemptID))
	if !ok || p.Method != MethodCard || p.OrderID == nil || *p.OrderID != order {
		t.Fatalf("books payment %+v (found %v)", p, ok)
	}
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_module = 'payments' AND source_ref = $1`, refCapture(cap1.AttemptID)+":fee"); n != 1 {
		t.Fatalf("fee entries = %d", n)
	}
	// an advance-fee capture by card: the same clearing, its fee too
	adv := capturedEvent(uuid.New(), uuid.New(), "sslcommerz", 12000)
	adv.Purpose = contracts.PaymentPurposeAdvanceFee
	f2 := money.BDT(300)
	adv.Fee = &f2
	e.publish(t, contracts.EventPaymentCaptured, day, adv)
	e.drain(t)
	if c := e.balance(t, "1155", Date{}); c != 121875+11700 {
		t.Fatalf("advance by card: 1155 %d", c)
	}
	// refund of 250.00 before dispatch: paid back from the advance out of 1155
	ref := refundedEvent(cap1, 25000)
	e.publish(t, contracts.EventPaymentRefunded, day.Add(time.Hour), ref)
	e.drain(t)
	if c, a := e.balance(t, "1155", Date{}), e.balance(t, "2310", Date{}); c != 121875+11700-25000 || a != 125000+12000-25000 {
		t.Fatalf("refund: 1155 %d 2310 %d", c, a)
	}
	// bKash keeps its fee out of capture postings (booked from the bank reconciliation, unchanged behaviour)
	bk := capturedEvent(uuid.New(), uuid.New(), "bkash", 50000)
	bf := money.BDT(750)
	bk.Fee = &bf
	e.publish(t, contracts.EventPaymentCaptured, day, bk)
	e.drain(t)
	if f := e.balance(t, "6310", Date{}); f != 3125+300 {
		t.Fatalf("bKash fee must not be posted at capture: 6310 %d", f)
	}
}
