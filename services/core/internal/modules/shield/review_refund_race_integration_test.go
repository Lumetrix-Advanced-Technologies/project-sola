package shield_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Adversarial review 2026-12-02 (refund on cancel under a webhook race). The shopper is on the provider's page when the
// merchant cancels the order: shield processes the cancellation first (advance cancelled, nothing paid yet, nothing
// to refund), then the capture lands (a provider that captures on its own page — SSLCommerz of the Bangladesh card
// contingency; Nagad until it left the shopper rails on 2026-12-07 — payments records a late capture). The money
// is held for a cancelled order: with advance_refund_on_cancel (default on) its refund must start automatically,
// exactly like an advance paid a moment before the cancellation (TestAdvanceRefundsOnCancellation). It used to stay
// unallocated with only the overdue alert at the deadline. (bKash cannot capture late: Owletly executes its payments.)
func TestReviewCaptureAfterCancellationIsRefundedAutomatically(t *testing.T) {
	h := newPayHarness(t)
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000953", 150000, 12000)
	start := h.payWith(t, token, "sslcommerz")

	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	if a := h.view(t, o.ID).Advances[0]; a.Status != shield.PayCancelled {
		t.Fatalf("after the cancellation: %+v", a)
	}
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 0 {
		t.Fatalf("nothing was paid yet: %+v", due)
	}

	// the shopper completes the card page anyway: a late capture of a cancelled order's advance
	h.complete(t, start, payment.OutcomeApprove)
	h.settle(t)

	var adv shield.AdvancePayment
	for _, a := range h.view(t, o.ID).Advances {
		if a.PaymentAttemptID != nil && *a.PaymentAttemptID == *start.AttemptID {
			adv = a
		}
	}
	if !adv.Unallocated || adv.Status != shield.PayPaid || adv.RefundDueAt == nil {
		t.Fatalf("late capture %+v", adv)
	}
	// the automatic refund started at the provider
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM payments.refunds WHERE attempt_id=$1`, *start.AttemptID); n != 1 {
		t.Fatalf("automatic refund of a late capture on a cancelled order: %d refunds", n)
	}
	due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
	if len(due) == 0 || due[len(due)-1]["automatic"] != true || due[len(due)-1]["advance_fee_id"] != adv.ID.String() {
		t.Fatalf("refund_due %+v", due)
	}
	// the order stays cancelled; nothing is approved for dispatch
	if st := h.orders.status(o.ID); st != contracts.StatusCancelled {
		t.Fatalf("order is %s", st)
	}

	// with automatic refunds off, the late capture is only owed back (refund clock + overdue alert)
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false})
	o2, tok2 := h.advanceOrder(t, "+8801711000963", 150000, 12000)
	s2 := h.payWith(t, tok2, "sslcommerz")
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	h.orderEvent(t, o2, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	h.complete(t, s2, payment.OutcomeApprove)
	h.settle(t)
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM payments.refunds WHERE attempt_id=$1`, *s2.AttemptID); n != 0 {
		t.Fatalf("refund started with advance_refund_on_cancel off: %d", n)
	}
	found := false
	for _, a := range h.view(t, o2.ID).Advances {
		if a.PaymentAttemptID != nil && *a.PaymentAttemptID == *s2.AttemptID {
			found = true
			if a.Status != shield.PayPaid || !a.Unallocated || a.RefundDueAt == nil {
				t.Fatalf("manual mode late capture %+v", a)
			}
		}
	}
	if !found {
		t.Fatal("late capture not recorded")
	}
}
