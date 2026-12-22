package shield_test

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// lostWalletRefund pays a wallet-rail bKash advance and makes the simulator what a live bKash is when the connection
// drops after the refund request was sent: the refund is made, the answer is lost (wallet.ErrRefundOutcomeUnknown).
func lostWalletRefund(t *testing.T, h *harness, phone string) (contracts.OrderSnapshot, shield.AdvancePayment) {
	t.Helper()
	o, token := h.advanceOrder(t, phone, 250000, 12500)
	h.payWithBkash(t, token)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.Rail != shield.RailWallet || adv.Provider != "bkash" || adv.RefundOutside != "" {
		t.Fatalf("setup: %+v", adv)
	}
	h.walletSim(t, "bkash").LoseAnswer("refund", true)
	return o, adv
}

// lastRefundDue is the last refund_due event published for the tenant.
func lastRefundDue(t *testing.T, h *harness) map[string]any {
	t.Helper()
	due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
	if len(due) == 0 {
		t.Fatal("no refund_due event")
	}
	return due[len(due)-1]
}

// TestBUG1092WalletRefundWithLostAnswerIsNeverSentTwice: on the deprecated wallet rail, a bKash refund whose answer was
// lost used to release shield's refund claim with the 503, so a second click (or a second operator) sent the same
// refund again after bKash's duplicate guard, and the shopper was refunded twice. The claim is now kept, the advance
// carries refund_outcome_unknown and every further refund call is refused with refund_outside_owletly: the owners look
// in the bKash merchant panel first and record the refund they find (or make) there.
func TestBUG1092WalletRefundWithLostAnswerIsNeverSentTwice(t *testing.T) {
	h := newHarness(t)
	o, adv := lostWalletRefund(t, h, "+8801711001092")
	paid := *adv.PaidAmountMinor

	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "customer asked for it back"})
	if rec.Code != 503 || testkit.ProblemCode(rec) != "refund_outcome_unknown" {
		t.Fatalf("refund with the answer lost: %d %s", rec.Code, rec.Body.String())
	}
	if n := h.walletRefunds(t, adv); n != 1 {
		t.Fatalf("bKash refunds after the lost answer: %d", n)
	}
	v := h.view(t, o.ID).Advances[0]
	if v.Status != shield.PayPaid || v.NetPaid() != paid || v.RefundOutside != shield.RefundOutsideOutcomeUnknown {
		t.Fatalf("advance after the lost answer: %+v", v)
	}
	// the owners are told to look in the panel before refunding (notify's lost wording: refund_manual_required, api)
	due := lastRefundDue(t, h)
	if due["failure_code"] != "refund_manual_required" || due["refund_mode"] != "api" || due["automatic"] != false || due["rail"] != shield.RailWallet {
		t.Fatalf("refund_due after the lost answer: %v", due)
	}
	// a second click, at once and after the claim's TTL: refused, bKash is not asked again
	for _, wait := range []time.Duration{0, 11 * time.Minute} {
		if wait > 0 {
			h.advance(t, wait)
		}
		rec = h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "try again"})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_outside_owletly" || !strings.Contains(rec.Body.String(), "merchant panel") ||
			!strings.Contains(rec.Body.String(), "record-refund") {
			t.Fatalf("second refund after %s: %d %s", wait, rec.Code, rec.Body.String())
		}
		if n := h.walletRefunds(t, adv); n != 1 {
			t.Fatalf("bKash refunds after a second click (%s): %d", wait, n)
		}
	}
	// the panel shows the refund: recorded, and the advance is settled
	code, _, got := h.recordRefund(t, adv, map[string]any{"reference": "BKRF1092", "reason": "found in the bKash panel"})
	if code != 200 || got.Status != shield.PayRefunded || got.NetPaid() != 0 || *got.RefundedAmountMinor != paid || got.FailureCode != nil {
		t.Fatalf("record the refund found in the panel: %d %+v", code, got)
	}
	if n := h.walletRefunds(t, adv); n != 1 {
		t.Fatalf("bKash refunds at the end: %d", n)
	}
}

// TestBUG1108AutomaticWalletRefundWithLostAnswerIsNotRetried: the automatic refund of a cancelled order's wallet-rail
// advance (job shield.advance_refund) treated the lost answer as a transient outage and sent the same bKash refund
// again on its next attempts; the second one was refused and the owners were told to refund by hand, which paid the
// shopper twice. The job now stops at the lost answer: bKash is asked once, refund_due tells the owners to look in the
// panel first, and no further attempt reaches bKash.
func TestBUG1108AutomaticWalletRefundWithLostAnswerIsNotRetried(t *testing.T) {
	h := newHarness(t)
	o, adv := lostWalletRefund(t, h, "+8801711001180") // last digit 0-6: the simulator completes the payment
	paid := *adv.PaidAmountMinor

	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	if n := h.walletRefunds(t, adv); n != 1 {
		t.Fatalf("bKash refunds after the automatic refund: %d", n)
	}
	v := h.view(t, o.ID).Advances[0]
	if v.Status != shield.PayPaid || v.NetPaid() != paid || v.RefundOutside != shield.RefundOutsideOutcomeUnknown || v.RefundDueAt == nil {
		t.Fatalf("advance after the automatic refund: %+v", v)
	}
	due := lastRefundDue(t, h)
	if due["failure_code"] != "refund_manual_required" || due["refund_mode"] != "api" || due["automatic"] != false {
		t.Fatalf("refund_due after the lost answer: %v", due)
	}
	// later job runs (the claim's TTL passed, the refund deadline nears): still one bKash refund
	h.advance(t, 11*time.Minute)
	h.advance(t, 3*24*time.Hour)
	if n := h.walletRefunds(t, adv); n != 1 {
		t.Fatalf("bKash refunds after later job runs: %d", n)
	}
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.advance_payments WHERE id = $1 AND failure_code = 'refund_outcome_unknown'
		AND refund_started_at IS NOT NULL`, adv.ID); n != 1 {
		t.Fatalf("the advance should keep its claim and the lost-answer mark: %d", n)
	}
	code, _, got := h.recordRefund(t, adv, map[string]any{"reference": "BKRF1108", "reason": "found in the bKash panel"})
	if code != 200 || got.Status != shield.PayRefunded || got.NetPaid() != 0 || got.RefundDueAt != nil {
		t.Fatalf("record the refund found in the panel: %d %+v", code, got)
	}
}
