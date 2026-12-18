package payments_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Adversarial review of the SSLCommerz card contingency (2026-12-03).

// TestSSLCommerzRefundWhoseAnswerWasLost: SSLCommerz accepted a refund but its answer (carrying refund_ref_id, the only
// key of the refund-status query) was lost. Every retry with the same refund_trans_id answers "processing — initiated
// already" WITHOUT refund_ref_id, so before the review the refund stayed pending forever: re-sent by the reconcile job
// every run, never polled, the payment never shown refunded, books never posting it, and the merchant unable to refund
// the rest (refund_in_progress). Now the refund is handed to the merchant as a manual refund: it is not re-sent, and the
// merchant confirms it with SSLCommerz's reference from its merchant panel (or cancels it when SSLCommerz shows none).
func TestSSLCommerzRefundWhoseAnswerWasLost(t *testing.T) {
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

	initiations := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.initiations
	}
	refundRow := func() (origin, status, provRef string) {
		t.Helper()
		if err := h.env.DB.InTenantReadTx(h.ctx, bd, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT origin, status, coalesce(provider_refund_id,'') FROM payments.refunds WHERE attempt_id = $1`, a.ID).
				Scan(&origin, &status, &provRef)
		}); err != nil {
			t.Fatal(err)
		}
		return
	}

	// the refund is initiated at SSLCommerz but the answer is lost (HTTP 502): pending, to be retried
	fake.loseReplies = 1
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(125000, "BDT"), "cancelled order")
	if err != nil || r.Status != contracts.PaymentRefundPending {
		t.Fatalf("refund %+v %v", r, err)
	}
	// the reconcile job retries with the same refund_trans_id: "processing", no reference → handed to the merchant
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	if origin, status, _ := refundRow(); origin != "manual" || status != "pending" {
		t.Fatalf("a refund that can never be polled must wait for the merchant: origin %s status %s", origin, status)
	}
	if n := h.count(t, bd, `SELECT count(*) FROM platform.audit_log WHERE action = 'payments.refund.manual_required' AND tenant_id = $1`, bd); n != 1 {
		t.Fatalf("handing the refund to the merchant is audited once: %d", n)
	}
	// ...and it is never sent again
	before := initiations()
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	if after := initiations(); after != before {
		t.Fatalf("the orphaned refund was sent to SSLCommerz again (%d → %d calls)", before, after)
	}
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || len(h.events(t, bd, contracts.EventPaymentRefunded)) != 0 {
		t.Fatalf("nothing is refunded in Owletly before the merchant confirms: %+v", g.Attempt)
	}

	// the merchant finds the refund in its SSLCommerz panel and confirms it with SSLCommerz's reference
	rec = h.do(t, "POST", "/v1/payments/refunds/"+r.ID.String()+"/confirm", h.owner(t, bd),
		map[string]any{"external_ref": "59bd63fea5455", "note": "seen in the SSLCommerz panel"})
	testkit.Status(t, rec, 200)
	// BUG-0539: the answer carries the reference as external_ref, as the SDK documents it (provider_refund_id stays)
	if body := testkit.JSON[map[string]any](t, rec); body["external_ref"] != "59bd63fea5455" || body["origin"] != "manual" ||
		body["provider_refund_id"] != "59bd63fea5455" {
		t.Fatalf("confirmed manual refund answer %v", body)
	}
	g := h.attempt(t, bd, a.ID)
	if g.Status != contracts.PaymentRefunded || g.AmountRefunded.Minor != 125000 || len(h.events(t, bd, contracts.EventPaymentRefunded)) != 1 {
		t.Fatalf("confirmed refund %+v", g.Attempt)
	}
	if len(g.Refunds) != 1 || g.Refunds[0].ExternalRef != "59bd63fea5455" {
		t.Fatalf("the attempt's refunds carry external_ref too: %+v", g.Refunds)
	}
	if ev, _ := h.events(t, bd, contracts.EventPaymentRefunded)[0]["refund"].(map[string]any); ev == nil || ev["external_ref"] != "59bd63fea5455" {
		t.Fatalf("payments.payment.refunded carries external_ref: %v", ev)
	}
	if _, status, ref := refundRow(); status != "succeeded" || ref != "59bd63fea5455" {
		t.Fatalf("refund row %s %s", status, ref)
	}
}
