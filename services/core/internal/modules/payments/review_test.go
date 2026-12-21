package payments_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Adversarial review (payments phase). The webhook ingress persists the provider event id BEFORE processing and
// answers a known id as "duplicate". When processing failed (an internal error answered 500 so that the provider
// retries, or the process stopped between persisting and finishing), the provider's redelivery was swallowed as a
// duplicate and the event was never processed: a dispute was lost for good (replay cannot rebuild it, the raw
// body is not stored), and the "let the provider retry" path was dead.

// connectedAU onboards an AU workspace on the fake Stripe and opens a card attempt.
func connectedAU(t *testing.T, h *harness) (uuid.UUID, contracts.PaymentAttempt, time.Time) {
	t.Helper()
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	now := h.env.Clock.Now()
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body := stripeEvent(t, "evt_acct_rv", "account.updated", "acct_test1", acct, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	a, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	return au, a, now
}

// recordWebhook stores a webhook row as an earlier delivery left it.
func recordWebhook(t *testing.T, h *harness, tenant uuid.UUID, eventID, status string, receivedAt time.Time) {
	t.Helper()
	if err := h.env.DB.InTenantTx(h.ctx, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO payments.webhook_events (id, tenant_id, provider, event_id, type, provider_type, verified,
			account, payload_digest, status, error, received_at, processed_at, process_count)
			VALUES ($1, $2, 'stripe', $3, 'checkout.completed', 'checkout.session.completed', true, 'acct_test1', 'x', $4::text,
			        CASE WHEN $4::text = 'failed' THEN 'internal' END, $5::timestamptz,
			        CASE WHEN $4::text = 'failed' THEN $5::timestamptz END, CASE WHEN $4::text = 'failed' THEN 1 ELSE 0 END)`,
			uuid.New(), tenant, eventID, status, receivedAt)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRedeliveryOfAFailedWebhookIsProcessed(t *testing.T) {
	h, fake := newLiveHarness(t)
	au, a, now := connectedAU(t, h)
	paid := fake.pay("cs_test_1")
	body := stripeEvent(t, "evt_cs_failed", "checkout.session.completed", "acct_test1", paid, now)
	recordWebhook(t, h, au, "evt_cs_failed", "failed", now.Add(-time.Minute)) // the first delivery failed with a 500

	rec := h.postStripe(t, body, payment.SignTimestamped(whsec, now, body))
	testkit.Status(t, rec, 200)
	if strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("the provider's redelivery of a failed event was dropped as a duplicate: %s", rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("attempt %s", got.Status)
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.webhook_events WHERE event_id = 'evt_cs_failed' AND status = 'processed'`); n != 1 {
		t.Fatalf("webhook rows processed %d", n)
	}
	// once processed, further deliveries are duplicates again (processed once)
	rec = h.postStripe(t, body, payment.SignTimestamped(whsec, now, body))
	if !strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("processed event redelivered: %s", rec.Body.String())
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events %d", n)
	}
}

func TestReviewRedeliveryOfAnInterruptedWebhookIsProcessedButNotAnInFlightOne(t *testing.T) {
	h, fake := newLiveHarness(t)
	au, a, now := connectedAU(t, h)
	paid := fake.pay("cs_test_1")

	// a delivery being processed right now (received a moment ago): a concurrent copy stays a duplicate
	inflight := stripeEvent(t, "evt_cs_inflight", "checkout.session.completed", "acct_test1", paid, now)
	recordWebhook(t, h, au, "evt_cs_inflight", "received", now.Add(-10*time.Second))
	rec := h.postStripe(t, inflight, payment.SignTimestamped(whsec, now, inflight))
	if !strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("an in-flight event must not be processed twice concurrently: %s", rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status == contracts.PaymentCaptured {
		t.Fatal("processed through the in-flight copy")
	}

	// a delivery whose processing stopped long ago (the process restarted): the redelivery processes it
	stuck := stripeEvent(t, "evt_cs_stuck", "checkout.session.completed", "acct_test1", paid, now)
	recordWebhook(t, h, au, "evt_cs_stuck", "received", now.Add(-10*time.Minute))
	rec = h.postStripe(t, stuck, payment.SignTimestamped(whsec, now, stuck))
	if strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("interrupted event dropped: %s", rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("attempt %s", got.Status)
	}
}

// Settlements: Stripe lists payouts in every status. A payout that is still pending / in transit (or that failed
// or was cancelled) was recorded and published as payments.settlement.recorded at once, so books moved the money
// from the clearing account into the bank before it arrived — and for a failed payout, money that never arrived.
// Only paid payouts are settlements; a pending one is published when it is paid.

type payoutFake struct {
	mu      sync.Mutex
	payouts []map[string]any
	inner   http.Handler
}

func (p *payoutFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/payouts":
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "has_more": false, "data": p.payouts})
	case "/v1/balance_transactions":
		po := r.URL.Query().Get("payout")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "has_more": false, "data": []any{
			map[string]any{"id": "txn_ch_" + po, "object": "balance_transaction", "amount": 5000, "fee": 175, "net": 4825, "currency": "aud",
				"type": "charge", "reporting_category": "charge", "source": map[string]any{"id": "ch_x", "payment_intent": "pi_x"}},
			map[string]any{"id": "txn_po_" + po, "object": "balance_transaction", "amount": -4825, "fee": 0, "net": -4825, "currency": "aud",
				"type": "payout", "reporting_category": "payout", "source": po},
		}})
	default:
		p.inner.ServeHTTP(w, r)
	}
}

func (p *payoutFake) set(id, status string, created time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, po := range p.payouts {
		if po["id"] == id {
			po["status"] = status
			return
		}
	}
	p.payouts = append(p.payouts, map[string]any{"id": id, "object": "payout", "amount": 4825, "currency": "aud", "status": status,
		"arrival_date": created.Add(48 * time.Hour).Unix(), "created": created.Unix()})
}

func TestReviewOnlyPaidPayoutsAreSettlements(t *testing.T) {
	h, fake := newLiveHarness(t)
	au, _, now := connectedAU(t, h)
	pf := &payoutFake{inner: fake}
	srv := httptest.NewServer(pf)
	t.Cleanup(srv.Close)
	h.setGlobal(t, map[string]any{"stripe": map[string]any{"secret_key": "sk_test_platform_0123456789abcdef", "connect_webhook_secret": whsec,
		"base_url": srv.URL, "mode": "test", "publishable_key": "pk_test_abc"}})
	sync := func() {
		t.Helper()
		if _, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: payments.ActionSyncSettlements, TenantID: &au, Input: []byte(`{}`), Confirm: true}); err != nil {
			t.Fatal(err)
		}
	}
	recorded := func() []map[string]any { return h.events(t, au, contracts.EventSettlementRecorded) }

	pf.set("po_transit", "in_transit", now.Add(-2*time.Hour))
	pf.set("po_failed", "failed", now.Add(-3*time.Hour))
	pf.set("po_cancel", "canceled", now.Add(-4*time.Hour))
	sync()
	if evs := recorded(); len(evs) != 0 {
		t.Fatalf("payouts that did not arrive were published as settlements: %+v", evs)
	}
	// a newer payout is paid first: the older one still in transit must not fall out of the sync window
	pf.set("po_newer", "paid", now.Add(-time.Hour))
	sync()
	if evs := recorded(); len(evs) != 1 || evs[0]["provider_settlement_id"] != "po_newer" {
		t.Fatalf("after the newer payout %+v", evs)
	}
	pf.set("po_transit", "paid", now.Add(-2*time.Hour))
	sync()
	sync() // idempotent
	evs := recorded()
	if len(evs) != 2 || evs[1]["provider_settlement_id"] != "po_transit" || evs[1]["status"] != "paid" {
		t.Fatalf("after the transit payout arrived %+v", evs)
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.settlement_lines l JOIN payments.settlements s ON s.id = l.settlement_id
		WHERE s.provider_settlement_id = 'po_transit'`); n != 1 {
		t.Fatalf("lines of the transit payout %d", n)
	}
}
