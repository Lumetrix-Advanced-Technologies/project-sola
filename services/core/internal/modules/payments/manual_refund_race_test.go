package payments_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0547: a confirm and a cancel of the same pending manual refund race. Both read it pending; the one that loses
// finds it settled when finishRefund locks it. Before the fix the loser still recorded its audit entry (a cancelled
// refund audited payments.refund.manual_confirmed) and a losing confirm wrote its reference onto the cancelled refund.

// pendingManualRefund captures a BDT payment through SSLCommerz and leaves a pending manual refund of all of it:
// SSLCommerz accepted the refund but its answer was lost, so the reconcile job handed it to the merchant (as in
// TestSSLCommerzRefundWhoseAnswerWasLost).
func pendingManualRefund(t *testing.T) (h *harness, tenant, attemptID, refundID uuid.UUID) {
	t.Helper()
	h, fake, bd := newSSLLiveHarness(t)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", "sslcommerz"))
	if err != nil {
		t.Fatal(err)
	}
	tranID := payment.SSLCommerzTranID(a.ID)
	fake.markPaid(tranID, "1250.00")
	req := httptest.NewRequest(http.MethodPost, "/hooks/payments/sslcommerz", strings.NewReader(ipn(map[string]string{"tran_id": tranID,
		"status": "VALID", "store_id": sslStoreID}, sslPasswd)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	if g := h.attempt(t, bd, a.ID); rec.Code != 200 || g.Status != contracts.PaymentCaptured {
		t.Fatalf("captured first: %d %+v", rec.Code, g.Attempt)
	}
	fake.loseReplies = 1
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(125000, "BDT"), "cancelled order")
	if err != nil || r.Status != contracts.PaymentRefundPending {
		t.Fatalf("refund %+v %v", r, err)
	}
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	if g := h.attempt(t, bd, a.ID); len(g.Refunds) != 1 || g.Refunds[0].Origin != "manual" || g.Refunds[0].Status != "pending" {
		t.Fatalf("a pending manual refund: %+v", g.Refunds)
	}
	return h, bd, a.ID, r.ID
}

// raceOnce makes the next confirm or cancel of refundID run the other request in its race window (once).
func raceOnce(t *testing.T, h *harness, refundID uuid.UUID, other func()) {
	t.Helper()
	fired := false
	h.mod.SetBeforeManualFinishForTest(func(id uuid.UUID) {
		if fired || id != refundID {
			return
		}
		fired = true
		other()
	})
	t.Cleanup(func() { h.mod.SetBeforeManualFinishForTest(nil) })
}

func manualAudits(t *testing.T, h *harness, tenant uuid.UUID, action string) int {
	t.Helper()
	return h.count(t, tenant, `SELECT count(*) FROM platform.audit_log WHERE action = $1 AND tenant_id = $2`, action, tenant)
}

func refundState(t *testing.T, h *harness, tenant, refundID uuid.UUID) (status, failure, provRef string) {
	t.Helper()
	if err := h.env.DB.InTenantReadTx(h.ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT status, coalesce(failure_code,''), coalesce(provider_refund_id,'') FROM payments.refunds WHERE id = $1`,
			refundID).Scan(&status, &failure, &provRef)
	}); err != nil {
		t.Fatal(err)
	}
	return
}

func TestManualRefundConfirmThatLostToACancel(t *testing.T) {
	h, bd, attemptID, refundID := pendingManualRefund(t)
	path := "/v1/payments/refunds/" + refundID.String()
	raceOnce(t, h, refundID, func() {
		testkit.Status(t, h.do(t, "POST", path+"/cancel", h.owner(t, bd), map[string]any{"reason": "nothing in the panel"}), 200)
	})
	rec := h.do(t, "POST", path+"/confirm", h.owner(t, bd), map[string]any{"external_ref": "59bd63fea5455"})
	testkit.Status(t, rec, http.StatusConflict)
	if code := testkit.ProblemCode(rec); code != "refund_not_manual_pending" {
		t.Fatalf("code %q: %s", code, rec.Body.String())
	}
	if status, failure, ref := refundState(t, h, bd, refundID); status != "failed" || failure != "manual_refund_cancelled" || ref != "" {
		t.Fatalf("the cancel won: the refund stays cancelled without the losing confirm's reference: %s %s %q", status, failure, ref)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_confirmed"); n != 0 {
		t.Fatalf("a confirm that changed nothing is not audited as a confirmation: %d", n)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_cancelled"); n != 1 {
		t.Fatalf("the cancel is audited once: %d", n)
	}
	if g := h.attempt(t, bd, attemptID); g.Status != contracts.PaymentCaptured || g.AmountRefunded.Minor != 0 ||
		len(h.events(t, bd, contracts.EventPaymentRefunded)) != 0 {
		t.Fatalf("nothing was refunded: %+v", g.Attempt)
	}
}

func TestManualRefundCancelThatLostToAConfirm(t *testing.T) {
	h, bd, attemptID, refundID := pendingManualRefund(t)
	path := "/v1/payments/refunds/" + refundID.String()
	raceOnce(t, h, refundID, func() {
		testkit.Status(t, h.do(t, "POST", path+"/confirm", h.owner(t, bd), map[string]any{"external_ref": "59bd63fea5455"}), 200)
	})
	rec := h.do(t, "POST", path+"/cancel", h.owner(t, bd), map[string]any{"reason": "nothing in the panel"})
	testkit.Status(t, rec, http.StatusConflict)
	if code := testkit.ProblemCode(rec); code != "refund_not_manual_pending" {
		t.Fatalf("code %q: %s", code, rec.Body.String())
	}
	if status, _, ref := refundState(t, h, bd, refundID); status != "succeeded" || ref != "59bd63fea5455" {
		t.Fatalf("the confirm won: %s %q", status, ref)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_cancelled"); n != 0 {
		t.Fatalf("a cancel that changed nothing is not audited as a cancellation: %d", n)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_confirmed"); n != 1 {
		t.Fatalf("the confirm is audited once: %d", n)
	}
	if g := h.attempt(t, bd, attemptID); g.Status != contracts.PaymentRefunded || len(h.events(t, bd, contracts.EventPaymentRefunded)) != 1 {
		t.Fatalf("refunded once: %+v", g.Attempt)
	}
}

// Two confirms racing (a double submit): the loser answers the confirmed refund unchanged, like a replay, and is not
// audited a second time.
func TestManualRefundConfirmThatLostToAConfirm(t *testing.T) {
	h, bd, _, refundID := pendingManualRefund(t)
	path := "/v1/payments/refunds/" + refundID.String()
	raceOnce(t, h, refundID, func() {
		testkit.Status(t, h.do(t, "POST", path+"/confirm", h.owner(t, bd), map[string]any{"external_ref": "59bd63fea5455"}), 200)
	})
	rec := h.do(t, "POST", path+"/confirm", h.owner(t, bd), map[string]any{"external_ref": "59bd63fea5455"})
	testkit.Status(t, rec, 200)
	if body := testkit.JSON[map[string]any](t, rec); body["status"] != "succeeded" || body["external_ref"] != "59bd63fea5455" {
		t.Fatalf("idempotent answer %v", body)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_confirmed"); n != 1 {
		t.Fatalf("confirmed once: %d", n)
	}
	if n := len(h.events(t, bd, contracts.EventPaymentRefunded)); n != 1 {
		t.Fatalf("refunded once: %d events", n)
	}
}

// pullSettlesRefund applies, in the race window, the record of a provider that reports its refunded amount once the
// merchant refunded in its panel (Nagad's query does; SSLCommerz's does not, so the record is applied directly): the
// pull settles every pending refund, manual ones included, with no reference (settleRefunds).
func pullSettlesRefund(t *testing.T, h *harness, tenant, attemptID uuid.UUID) func() {
	return func() {
		bdt := money.New(125000, "BDT")
		if err := h.mod.ApplyRemoteForTest(h.ctx, tenant, attemptID, payment.Attempt{Provider: payment.NameSSLCommerz,
			Status: payment.StatusRefunded, Amount: bdt, AmountCaptured: bdt, AmountRefunded: bdt}); err != nil {
			t.Fatal(err)
		}
	}
}

// BUG-0547 (review): a provider pull settles the pending manual refund in the confirm's race window. The losing
// confirm used to write its external_ref onto the refund the pull settled, with no audit entry. Now it changes
// nothing, like a confirm of a refund already settled when it was read: the refund ended as it wanted (200), as the
// pull left it, and nothing is audited as a confirmation.
func TestManualRefundConfirmThatLostToAPull(t *testing.T) {
	h, bd, attemptID, refundID := pendingManualRefund(t)
	raceOnce(t, h, refundID, pullSettlesRefund(t, h, bd, attemptID))
	rec := h.do(t, "POST", "/v1/payments/refunds/"+refundID.String()+"/confirm", h.owner(t, bd), map[string]any{"external_ref": "59bd63fea5455"})
	testkit.Status(t, rec, 200)
	if body := testkit.JSON[map[string]any](t, rec); body["status"] != "succeeded" || body["external_ref"] != nil || body["provider_refund_id"] != nil {
		t.Fatalf("the refund as the pull left it: %v", body)
	}
	if status, _, ref := refundState(t, h, bd, refundID); status != "succeeded" || ref != "" {
		t.Fatalf("a confirm that changed nothing leaves no reference: %s %q", status, ref)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_confirmed"); n != 0 {
		t.Fatalf("a confirm that changed nothing is not audited as a confirmation: %d", n)
	}
	if g := h.attempt(t, bd, attemptID); g.Status != contracts.PaymentRefunded || g.AmountRefunded.Minor != 125000 ||
		len(h.events(t, bd, contracts.EventPaymentRefunded)) != 1 {
		t.Fatalf("refunded once, by the pull: %+v", g.Attempt)
	}
}

// The mirror: a cancel that lost to a pull answers 409 (the refund was made) and is not audited.
func TestManualRefundCancelThatLostToAPull(t *testing.T) {
	h, bd, attemptID, refundID := pendingManualRefund(t)
	raceOnce(t, h, refundID, pullSettlesRefund(t, h, bd, attemptID))
	rec := h.do(t, "POST", "/v1/payments/refunds/"+refundID.String()+"/cancel", h.owner(t, bd), map[string]any{"reason": "nothing in the panel"})
	testkit.Status(t, rec, http.StatusConflict)
	if code := testkit.ProblemCode(rec); code != "refund_not_manual_pending" {
		t.Fatalf("code %q: %s", code, rec.Body.String())
	}
	if status, failure, _ := refundState(t, h, bd, refundID); status != "succeeded" || failure != "" {
		t.Fatalf("the pull won: %s %s", status, failure)
	}
	if n := manualAudits(t, h, bd, "payments.refund.manual_cancelled"); n != 0 {
		t.Fatalf("a cancel that changed nothing is not audited as a cancellation: %d", n)
	}
}
