package shield_test

// BUG-0503 (review): the owners hear of a refund they must make by hand however payments answers the refund — not
// only when it refuses at once — and a refund made on the legacy wallet kind stops the refund clock.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/notify"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// paySim is the simulator the real payments module calls for provider.
func (h *payHarness) paySim(t *testing.T, provider string) *payment.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Payment(provider, nil)
	must.NoErr(t, err)
	sim, err := payment.AsSimulator(p)
	must.NoErr(t, err)
	return sim
}

// refundsOf counts the payments refunds of an attempt in a status.
func (h *payHarness) refundsOf(t *testing.T, attemptID uuid.UUID, status string) int {
	t.Helper()
	return h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM payments.refunds WHERE attempt_id=$1 AND status=$2`, attemptID, status)
}

// refusedDue is the refund_due events of the order that carry a failure_code (not the cancellation's own).
func (h *payHarness) refusedDue(t *testing.T, orderID uuid.UUID) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue) {
		if e["order_id"] == orderID.String() && e["failure_code"] != nil {
			out = append(out, e)
		}
	}
	return out
}

// TestPendingAdvanceRefundIsFollowed: payments publishes only a refund's success, so a refund it answered as pending
// used to be followed by nobody — when its retry failed for good, or when it was handed to the merchant, the owners
// heard nothing until the overdue alert at the deadline. shield now checks the refund until it settles.
func TestPendingAdvanceRefundIsFollowed(t *testing.T) {
	h := newPayHarness(t, notify.NewWithConfig(messaging.Config{}))
	sim := h.paySim(t, "bkash")
	defer sim.FailWith("refund", nil)
	cancel := func(o contracts.OrderSnapshot) {
		t.Helper()
		h.orders.setStatus(o.ID, contracts.StatusCancelled)
		h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
		h.settle(t)
	}

	// 1. bKash does not answer the automatic refund: payments keeps it pending (its reconcile job sends it again)
	o, tok := h.advanceOrder(t, "+8801711000893", 150000, 12000)
	h.complete(t, h.payWith(t, tok, ""), payment.OutcomeApprove)
	sim.FailWith("refund", ikit.Unavailable("bkash", errors.New("timeout")))
	cancel(o)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.NetPaid() != 12000 || adv.RefundDueAt == nil || h.refundsOf(t, *adv.PaymentAttemptID, "pending") != 1 {
		t.Fatalf("refund in flight %+v", adv)
	}
	if n := len(h.notices(t, notify.TplAdvanceRefundDue)); n != 0 {
		t.Fatalf("an automatic refund in flight told the owner: %d", n)
	}
	// the retry is refused for good (the merchant's bKash collection balance is too low): payments publishes nothing;
	// shield's check finds the failure and the owner is told days before the deadline, with the reason
	sim.FailWith("refund", apperr.Unprocessable("insufficient_provider_balance", "bkash (simulated): collection balance too low"))
	h.advance(t, 10*time.Minute) // payments' reconcile job sends it again
	if h.refundsOf(t, *adv.PaymentAttemptID, "failed") != 1 {
		t.Fatal("the retried refund did not fail")
	}
	h.advance(t, 10*time.Minute) // shield's check, 15 minutes after the refund
	refused := h.refusedDue(t, o.ID)
	if len(refused) != 1 || refused[0]["automatic"] != false || refused[0]["failure_code"] != "insufficient_provider_balance" ||
		refused[0]["payment_refund_id"] == nil || refused[0]["amount_minor"].(float64) != 12000 {
		t.Fatalf("refund_due after the failed retry %+v", refused)
	}
	due := h.notices(t, notify.TplAdvanceRefundDue)
	if len(due) != 1 || !strings.Contains(due[0].BodyText, o.Number) || !strings.Contains(due[0].BodyText, "insufficient provider balance") {
		t.Fatalf("owner notice %+v", due)
	}
	h.advance(t, 24*time.Hour) // nothing follows a settled refund
	if n := len(h.notices(t, notify.TplAdvanceRefundDue)); n != 1 || len(h.refusedDue(t, o.ID)) != 1 {
		t.Fatalf("notices after the refund settled: %d", n)
	}
	// the merchant tops the balance up and refunds: the clock stops
	sim.FailWith("refund", nil)
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "balance topped up"})
	if p := testkit.StatusJSON[shield.AdvancePayment](t, rec, 200); p.Status != shield.PayRefunded || p.NetPaid() != 0 || p.RefundDueAt != nil {
		t.Fatalf("refund by hand %+v", p)
	}

	// 2. a pending refund that payments' retry completes says nothing to the owner
	o2, tok2 := h.advanceOrder(t, "+8801711000903", 150000, 12000)
	h.complete(t, h.payWith(t, tok2, ""), payment.OutcomeApprove)
	sim.FailWith("refund", ikit.Unavailable("bkash", errors.New("timeout")))
	cancel(o2)
	sim.FailWith("refund", nil)
	h.advance(t, 10*time.Minute)
	h.advance(t, 10*time.Minute)
	if a2 := h.view(t, o2.ID).Advances[0]; a2.Status != shield.PayRefunded || a2.NetPaid() != 0 || a2.RefundDueAt != nil {
		t.Fatalf("refund completed by payments' retry %+v", a2)
	}
	if n := len(h.refusedDue(t, o2.ID)); n != 0 || len(h.notices(t, notify.TplAdvanceRefundDue)) != 1 {
		t.Fatalf("a refund that went through was announced: %d", n)
	}

	// 3. the refund is handed to the merchant (SSLCommerz answered a retried refund "processing" without its
	// reference, so payments cannot ask for it): it waits for the merchant's panel — told at once, not at the deadline
	real := h.pay
	ports.Replace[contracts.Payments](h.env.Deps.Ports, lostReference{Payments: real, h: h})
	o3, tok3 := h.advanceOrder(t, "+8801711000913", 150000, 12000)
	h.complete(t, h.payWith(t, tok3, ""), payment.OutcomeApprove)
	sim.FailWith("refund", ikit.Unavailable("bkash", errors.New("timeout")))
	cancel(o3)
	ports.Replace[contracts.Payments](h.env.Deps.Ports, real)
	sim.FailWith("refund", nil)
	manual := h.refusedDue(t, o3.ID)
	// BUG-1002: bKash has a refund API, so a refund handed to the merchant is one whose answer was lost: refund_due says
	// so (refund_mode api) and the owners are told to look in the bKash panel before refunding, never to refund outright
	if len(manual) != 1 || manual[0]["failure_code"] != "refund_manual_required" || manual[0]["automatic"] != false || manual[0]["payment_refund_id"] == nil ||
		manual[0]["refund_mode"] != contracts.PaymentRefundModeAPI {
		t.Fatalf("refund_due of a refund handed to the merchant %+v", manual)
	}
	due = h.notices(t, notify.TplAdvanceRefundDue) // Bangla: a BD workspace
	if len(due) != 2 || !strings.Contains(due[1].BodyText, o3.Number) || !strings.Contains(due[1].BodyText, "bKash মার্চেন্ট প্যানেল") ||
		!strings.Contains(due[1].BodyText, "Payments") || strings.Contains(due[1].BodyText, "Refund to the customer") ||
		!strings.Contains(due[1].BodyText, "হয়তো গ্রাহককে টাকা ফেরত দিয়ে ফেলেছে") || !strings.Contains(due[1].BodyText, "ফেরতটি খুঁজে দেখুন") ||
		strings.Contains(due[1].BodyText, "মার্চেন্ট প্যানেল থেকে পুরো টাকা ফেরত দিন") {
		t.Fatalf("manual refund notice %+v", due)
	}
	// later checks add nothing; the merchant confirms the refund made in the panel and the clock stops
	h.advance(t, 2*time.Hour)
	if n := len(h.refusedDue(t, o3.ID)); n != 1 {
		t.Fatalf("manual refund announced %d times", n)
	}
	rid, _ := uuid.Parse(manual[0]["payment_refund_id"].(string))
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/refunds/"+rid.String()+"/confirm", h.env.Token(t),
		map[string]any{"external_ref": "BK-REF-0913", "note": "refunded in the bKash panel"}), 200)
	h.settle(t)
	if a3 := h.view(t, o3.ID).Advances[0]; a3.Status != shield.PayRefunded || a3.NetPaid() != 0 || a3.RefundDueAt != nil {
		t.Fatalf("confirmed manual refund %+v", a3)
	}
	h.advance(t, 4*24*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
		t.Fatalf("overdue after the refunds: %d", n)
	}
}

// lostReference is payments as it answers when SSLCommerz accepted a refund without its reference (payment.
// RefundReferenceLost): the pending refund becomes a manual one the merchant confirms from the provider's panel
// (payments' refundToMerchant: the same UPDATE).
type lostReference struct {
	contracts.Payments
	h *payHarness
}

func (p lostReference) Refund(ctx context.Context, tenantID, attemptID uuid.UUID, amount money.Amount, reason string) (contracts.PaymentRefund, error) {
	rf, err := p.Payments.Refund(ctx, tenantID, attemptID, amount, reason)
	if err != nil || rf.Status != contracts.PaymentRefundPending {
		return rf, err
	}
	if err := p.h.env.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.refunds SET origin='manual' WHERE id=$1 AND status='pending'`, rf.ID)
		return err
	}); err != nil {
		return rf, err
	}
	rf.Origin = contracts.PaymentRefundOriginManual
	return rf, nil
}

// TestLegacyWalletRefundStopsTheRefundClock: an advance paid on the deprecated wallet kind is refunded automatically
// when its order is cancelled, like one on payments, but its refund write left refund_due_at set — the console then
// showed "Refund overdue … Refund it now" on an advance refunded in full. A partial refund keeps the clock for the rest.
func TestLegacyWalletRefundStopsTheRefundClock(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711000923", 250000, 12500)
	h.payWithBkash(t, token) // Nagad's wallet connection has no refund call (BUG-1021)
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 1 || due[0]["rail"] != shield.RailWallet || due[0]["due_at"] == nil {
		t.Fatalf("refund_due %+v", due)
	}
	adv := h.view(t, o.ID).Advances[0]
	if adv.Rail != shield.RailWallet || adv.Status != shield.PayRefunded || adv.NetPaid() != 0 || adv.RefundDueAt != nil || adv.RefundDueReason != nil {
		t.Fatalf("wallet advance after the automatic refund %+v", adv)
	}
	h.advance(t, 4*24*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
		t.Fatalf("overdue after a full refund: %d", n)
	}

	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false})
	o2, tok2 := h.advanceOrder(t, "+8801711000933", 250000, 12500)
	h.payWithBkash(t, tok2)
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	h.orderEvent(t, o2, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	a2 := h.view(t, o2.ID).Advances[0]
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+a2.ID.String()+"/refund", map[string]any{"reason": "part refunded", "amount_minor": 1000})
	if p := testkit.StatusJSON[shield.AdvancePayment](t, rec, 200); p.Status != shield.PayRefunded || p.NetPaid() != a2.NetPaid()-1000 || p.RefundDueAt == nil {
		t.Fatalf("partial wallet refund %+v", p)
	}
}

// TestFailedPendingRefundIsAnnouncedWithoutAClock (BUG-1016): outside Bangladesh there is no refund clock
// (refund_due_at stays null), yet a cancelled order's advance is owed back all the same. An automatic refund refused
// at once was announced to the owners, but one payments first answered as pending and that then failed was only
// logged, because the refund check announced only money owed back by a deadline. Both now tell the owners.
func TestFailedPendingRefundIsAnnouncedWithoutAClock(t *testing.T) {
	h := newPayHarness(t, notify.NewWithConfig(messaging.Config{}))
	sim := h.paySim(t, "bkash")
	defer sim.FailWith("refund", nil)
	o, tok := h.advanceOrder(t, "+8801711000943", 150000, 12000)
	h.complete(t, h.payWith(t, tok, ""), payment.OutcomeApprove)

	// the workspace's country has no refund rule (an Australian one): the cancellation starts no clock, but the
	// automatic refund (advance_refund_on_cancel, on by default) is made; bKash does not answer it, payments keeps it
	// pending
	h.ws.set(h.env.Tenant, "AU")
	sim.FailWith("refund", ikit.Unavailable("bkash", errors.New("timeout")))
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.NetPaid() != 12000 || adv.RefundDueAt != nil || adv.RefundDueReason == nil ||
		h.refundsOf(t, *adv.PaymentAttemptID, "pending") != 1 {
		t.Fatalf("unclocked refund in flight %+v", adv)
	}
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 1 || due[0]["automatic"] != true || due[0]["due_at"] != nil {
		t.Fatalf("refund_due of the cancellation %+v", due)
	}

	// the retry is refused for good: shield's check announces it, without a deadline
	sim.FailWith("refund", apperr.Unprocessable("insufficient_provider_balance", "bkash (simulated): collection balance too low"))
	h.advance(t, 10*time.Minute) // payments' reconcile job sends it again
	if h.refundsOf(t, *adv.PaymentAttemptID, "failed") != 1 {
		t.Fatal("the retried refund did not fail")
	}
	h.advance(t, 10*time.Minute) // shield's check, 15 minutes after the refund
	refused := h.refusedDue(t, o.ID)
	if len(refused) != 1 || refused[0]["automatic"] != false || refused[0]["failure_code"] != "insufficient_provider_balance" ||
		refused[0]["payment_refund_id"] == nil || refused[0]["due_at"] != nil || refused[0]["amount_minor"].(float64) != 12000 {
		t.Fatalf("refund_due after the failed retry without a clock %+v", refused)
	}
	due := h.notices(t, notify.TplAdvanceRefundDue)
	if len(due) != 1 || !strings.Contains(due[0].BodyText, o.Number) || !strings.Contains(due[0].BodyText, "insufficient provider balance") {
		t.Fatalf("owner notice %+v", due)
	}
	h.advance(t, 24*time.Hour) // nothing follows a settled refund
	if n := len(h.notices(t, notify.TplAdvanceRefundDue)); n != 1 || len(h.refusedDue(t, o.ID)) != 1 {
		t.Fatalf("notices after the refund settled: %d", n)
	}
}
