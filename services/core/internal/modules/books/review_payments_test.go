package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Adversarial review (payments phase): a payout that has not arrived (in transit) or never will (failed,
// cancelled) is not money in the bank. payments now publishes only paid payouts; books refuses the others too
// (defence in depth), and the same settlement posts once it arrives.
func TestReviewOnlyPaidSettlementsReachTheBank(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	c := capturedEvent(uuid.New(), uuid.New(), "stripe", 100000)
	e.publish(t, contracts.EventPaymentCaptured, day, c)
	e.drain(t)
	arrival := day.Add(48 * time.Hour)
	set := contracts.SettlementEvent{SettlementID: uuid.New(), Provider: "stripe", ProviderSettlementID: "po_rv", Status: "in_transit",
		Gross: money.BDT(100000), Fees: money.BDT(2900), Net: money.BDT(97100), ArrivalDate: &arrival, Lines: 1}
	for _, st := range []string{"in_transit", "pending", "failed", "canceled"} {
		set.Status = st
		e.publish(t, contracts.EventSettlementRecorded, arrival, set)
	}
	e.drain(t)
	if e.balance(t, "1110", Date{}) != 0 || e.balance(t, "1156", Date{}) != 100000 {
		t.Fatalf("a payout that did not arrive was posted: bank %d clearing %d", e.balance(t, "1110", Date{}), e.balance(t, "1156", Date{}))
	}
	set.Status = "paid"
	e.publish(t, contracts.EventSettlementRecorded, arrival, set)
	e.drain(t)
	if e.balance(t, "1110", Date{}) != 97100 || e.balance(t, "1156", Date{}) != 0 || e.balance(t, "6310", Date{}) != 2900 {
		t.Fatalf("paid payout: bank %d clearing %d fees %d", e.balance(t, "1110", Date{}), e.balance(t, "1156", Date{}), e.balance(t, "6310", Date{}))
	}
	e.assertBooksSound(t)
}
