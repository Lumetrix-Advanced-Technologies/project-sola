package books

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestAdvanceRefundRecordedOutsideIsNotBooked (BUG-1021): shield records a refund the merchant made outside Owletly
// (POST /v1/shield/advance-payments/{id}/record-refund) and publishes shield.advance_fee.refunded with
// recorded_outside. No money moved through Owletly and shield tells the merchant to record the refund in Books, so
// books does not book it: on the wallet rail (what its one refund left) it would otherwise pay the advance back twice,
// or, delivered before the wallet refund, book the rest under the wallet refund's reference.
func TestAdvanceRefundRecordedOutsideIsNotBooked(t *testing.T) {
	e := newTestEnv(t)
	order, advID := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvAdvancePaid, day, map[string]any{"advance_fee_id": advID, "order_id": order, "amount_minor": 7000, "currency": "BDT",
		"wallet_provider": "bkash", "trx_id": "BKADV1021", "paid_at": day, "rail": "wallet"})
	e.drain(t)
	if got := e.balance(t, "2310", Date{}); got != 7000 {
		t.Fatalf("setup: 2310 = %d", got)
	}
	// the rest, refunded from the merchant's bKash panel and recorded in shield, is delivered first
	e.publish(t, EvAdvanceRefunded, day.Add(2*time.Hour), map[string]any{"advance_fee_id": advID, "order_id": order, "amount_minor": 4500,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "BKADV1021", "refund_ref": "BKRF1021-OUT", "rail": "wallet",
		"refunded_total_minor": 7000, "recorded_outside": true})
	e.drain(t)
	if got := e.balance(t, "2310", Date{}); got != 7000 {
		t.Fatalf("a refund recorded outside Owletly was booked: 2310 = %d", got)
	}
	// the wallet refund itself (৳25) is booked as before
	e.publish(t, EvAdvanceRefunded, day.Add(time.Hour), map[string]any{"advance_fee_id": advID, "order_id": order, "amount_minor": 2500,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "BKADV1021", "refund_ref": "BKRF1021-W", "rail": "wallet"})
	e.drain(t)
	if got := e.balance(t, "2310", Date{}); got != 4500 {
		t.Fatalf("after the wallet refund: 2310 = %d, want 4500", got)
	}
	e.assertBooksSound(t)
}
