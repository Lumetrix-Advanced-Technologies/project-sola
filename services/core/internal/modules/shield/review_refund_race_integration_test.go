package shield_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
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

// TestRefundDueIsPublishedOnceWhenTheCancellationIsRedelivered (BUG-0546): a cancellation delivered again under a new
// event id (the inbox cannot dedupe it) starts nothing new — no second shield.advance_fee.refund_due, no second refund —
// whether the automatic refund is still queued, in flight at the provider, done, refused for good, or off; a payment
// already owed back on the live order gets the cancellation's automatic refund once.
func TestRefundDueIsPublishedOnceWhenTheCancellationIsRedelivered(t *testing.T) {
	h := newPayHarness(t)
	cancelled := func(o contracts.OrderSnapshot) { // one delivery of sales.order.cancelled, under a new event id
		t.Helper()
		h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	}
	dueOf := func(orderID uuid.UUID) []map[string]any {
		var out []map[string]any
		for _, e := range h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue) {
			if e["order_id"] == orderID.String() {
				out = append(out, e)
			}
		}
		return out
	}
	refunds := func(attemptID uuid.UUID) int {
		return h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM payments.refunds WHERE attempt_id=$1`, attemptID)
	}

	// 1. delivered three times before the automatic refund runs: one refund_due, one refund; once refunded, a fourth
	// delivery finds nothing held
	o, tok := h.advanceOrder(t, "+8801711000973", 150000, 12000)
	h.complete(t, h.payWith(t, tok, ""), payment.OutcomeApprove)
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	cancelled(o)
	cancelled(o)
	cancelled(o)
	h.settle(t)
	adv := h.view(t, o.ID).Advances[0]
	if due := dueOf(o.ID); len(due) != 1 || due[0]["automatic"] != true || due[0]["advance_fee_id"] != adv.ID.String() {
		t.Fatalf("refund_due of a cancellation delivered three times %+v", due)
	}
	if adv.Status != shield.PayRefunded || adv.NetPaid() != 0 || refunds(*adv.PaymentAttemptID) != 1 {
		t.Fatalf("refunded once %+v (%d refunds)", adv, refunds(*adv.PaymentAttemptID))
	}
	cancelled(o)
	h.settle(t)
	if n := len(dueOf(o.ID)); n != 1 || refunds(*adv.PaymentAttemptID) != 1 {
		t.Fatalf("after the refund: %d refund_due, %d refunds", n, refunds(*adv.PaymentAttemptID))
	}

	// 2. the automatic refund in flight at the provider (bKash does not answer: payments keeps it pending and owns its
	// retry): a redelivery queues no second refund job and says nothing new
	p, err := h.env.Deps.Integr.Payment("bkash", nil)
	must.NoErr(t, err)
	sim, err := payment.AsSimulator(p)
	must.NoErr(t, err)
	defer sim.FailWith("refund", nil)
	o2, tok2 := h.advanceOrder(t, "+8801711000983", 150000, 12000)
	h.complete(t, h.payWith(t, tok2, ""), payment.OutcomeApprove)
	sim.FailWith("refund", ikit.Unavailable("bkash", errors.New("timeout")))
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	cancelled(o2)
	h.settle(t)
	a2 := h.view(t, o2.ID).Advances[0]
	if a2.Status != shield.PayPaid || a2.NetPaid() != 12000 || refunds(*a2.PaymentAttemptID) != 1 {
		t.Fatalf("refund in flight %+v (%d refunds)", a2, refunds(*a2.PaymentAttemptID))
	}
	cancelled(o2)
	cancelled(o2)
	h.settle(t)
	if due := dueOf(o2.ID); len(due) != 1 || due[0]["automatic"] != true || refunds(*a2.PaymentAttemptID) != 1 {
		t.Fatalf("redelivered while the refund is in flight: %+v (%d refunds)", due, refunds(*a2.PaymentAttemptID))
	}
	sim.FailWith("refund", nil)

	// 3. automatic refunds off: the owners are told once, and the deadline does not move
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false})
	o3, tok3 := h.advanceOrder(t, "+8801711000993", 150000, 12000)
	h.complete(t, h.payWith(t, tok3, ""), payment.OutcomeApprove)
	h.orders.setStatus(o3.ID, contracts.StatusCancelled)
	cancelled(o3)
	h.settle(t)
	before := h.view(t, o3.ID).Advances[0]
	h.env.Clock.Advance(time.Hour)
	cancelled(o3)
	cancelled(o3)
	h.settle(t)
	a3 := h.view(t, o3.ID).Advances[0]
	if due := dueOf(o3.ID); len(due) != 1 || due[0]["automatic"] != false {
		t.Fatalf("refund_due with automatic refunds off %+v", due)
	}
	if a3.Status != shield.PayPaid || before.RefundDueAt == nil || a3.RefundDueAt == nil || !a3.RefundDueAt.Equal(*before.RefundDueAt) ||
		refunds(*a3.PaymentAttemptID) != 0 {
		t.Fatalf("manual refund clock %+v → %+v", before, a3)
	}

	// 4. the automatic refund refused for good (bKash refunds within 60 days only): the owners were told once that it
	// is automatic and once that it was refused; a redelivery neither retries it nor says either again (the finished
	// job no longer holds its unique key, so the job queue alone could not tell)
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": true})
	o4, tok4 := h.advanceOrder(t, "+8801711001003", 150000, 12000)
	h.complete(t, h.payWith(t, tok4, ""), payment.OutcomeApprove)
	h.env.Clock.Advance(61 * 24 * time.Hour)
	h.orders.setStatus(o4.ID, contracts.StatusCancelled)
	cancelled(o4)
	h.settle(t)
	refused := func() []map[string]any {
		t.Helper()
		due := dueOf(o4.ID)
		if len(due) != 2 || due[0]["automatic"] != true || due[1]["automatic"] != false || due[1]["failure_code"] != "refund_window_closed" {
			t.Fatalf("refund_due of a refund refused for good %+v", due)
		}
		return due
	}
	refused()
	cancelled(o4)
	cancelled(o4)
	h.settle(t)
	refused()
	if a4 := h.view(t, o4.ID).Advances[0]; a4.Status != shield.PayPaid || a4.NetPaid() != 12000 || refunds(*a4.PaymentAttemptID) != 0 {
		t.Fatalf("refused refund retried %+v (%d refunds)", a4, refunds(*a4.PaymentAttemptID))
	}

	// 5. a second payment owed back on a live order (refund_due, by hand), then the order is cancelled: that starts the
	// automatic refund — one more refund_due, automatic, with the cancellation's reason — and a redelivery nothing
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o5, tok5 := h.advanceOrder(t, "+8801711001023", 150000, 12000)
	card := h.payWith(t, tok5, "sslcommerz")
	h.complete(t, h.payWith(t, tok5, "bkash"), payment.OutcomeApprove)
	h.complete(t, card, payment.OutcomeApprove) // a late capture: kept, owed back
	dupOf := func() shield.AdvancePayment {
		t.Helper()
		for _, a := range h.view(t, o5.ID).Advances {
			if a.Unallocated {
				return a
			}
		}
		t.Fatal("no second payment")
		return shield.AdvancePayment{}
	}
	dup := dupOf()
	if due := dueOf(o5.ID); len(due) != 1 || due[0]["advance_fee_id"] != dup.ID.String() || due[0]["automatic"] != false {
		t.Fatalf("refund_due of the second payment %+v", due)
	}
	h.orders.setStatus(o5.ID, contracts.StatusCancelled)
	cancelled(o5)
	cancelled(o5)
	h.settle(t)
	h.advance(t, 10*time.Minute) // payments' reconcile job asks the card gateway for the refund's status
	cancelled(o5)
	h.settle(t)
	var dupDue []map[string]any
	for _, e := range dueOf(o5.ID) {
		if e["advance_fee_id"] == dup.ID.String() {
			dupDue = append(dupDue, e)
		}
	}
	if len(dupDue) != 2 || dupDue[1]["automatic"] != true || !strings.HasPrefix(dupDue[1]["reason"].(string), "order cancelled: customer changed") {
		t.Fatalf("refund_due of the second payment once cancelled %+v", dupDue)
	}
	if len(dueOf(o5.ID)) != 3 || refunds(*dup.PaymentAttemptID) != 1 {
		t.Fatalf("after the cancellation: %+v (%d refunds of the second payment)", dueOf(o5.ID), refunds(*dup.PaymentAttemptID))
	}
}
