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

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeBkashMismatch is a bKash tokenized checkout (v1.2.0-beta shapes, no Void) whose payment query answers a payment
// of a configurable status and amount (by default a paid one: Completed), and counts the queries.
type fakeBkashMismatch struct {
	mu      sync.Mutex
	status  string // the transactionStatus the payment query reports ("" = Completed)
	amount  string // the amount the payment query reports ("450.00" for an attempt of 499.00: a mismatch; "" = none)
	down    bool   // the payment query answers 503 (bKash unreachable)
	queries int    // payment status queries and executes received
}

func (f *fakeBkashMismatch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/tokenized/checkout/token/grant":
		reply(map[string]any{"id_token": "tok-mismatch", "expires_in": 3600, "statusCode": "0000"})
	case "/tokenized/checkout/create":
		reply(map[string]any{"paymentID": "TRMISM01", "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=TRMISM01",
			"amount": body["amount"], "currency": "BDT", "transactionStatus": "Initiated", "merchantInvoiceNumber": body["merchantInvoiceNumber"],
			"statusCode": "0000"})
	case "/tokenized/checkout/payment/status", "/tokenized/checkout/execute":
		f.queries++
		if f.down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		status := f.status
		if status == "" {
			status = "Completed"
		}
		reply(map[string]any{"paymentID": body["paymentID"], "trxID": "TRX7MISM", "transactionStatus": status, "amount": f.amount,
			"currency": "BDT", "payerReference": "01711500001", "statusCode": "0000"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeBkashMismatch) set(amount string) { f.setRecord("", amount) }

// setRecord sets the status ("" = Completed) and amount the payment query reports.
func (f *fakeBkashMismatch) setRecord(status, amount string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.amount = status, amount
}

func (f *fakeBkashMismatch) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeBkashMismatch) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries
}

func newMismatchHarness(t *testing.T) (*harness, *fakeBkashMismatch, uuid.UUID) {
	t.Helper()
	fake := &fakeBkashMismatch{amount: "450.00"}
	srv := httptest.NewTLSServer(fake) // the endpoint override must be https (operator-only base_url)
	t.Cleanup(srv.Close)
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database)
	clk := testkit.Clock(d)
	d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, WebhookSecret: d.Config.LinkSecret, Clock: clk, Log: d.Log,
		HTTP: srv.Client()})
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: clk, Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	h := wire(t, env, mod)
	bd := h.tenant(t, "BD")
	if _, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_key": "app-key-mismatch", "app_secret": "app-secret", "username": "merchant", "password": "pw", "base_url": srv.URL,
		"mode": "test"}}}, "ops"); err != nil {
		t.Fatal(err)
	}
	h.enable(t, bd, "bkash")
	return h, fake, bd
}

// mismatches is payments_amount_mismatch_total for provider.
func (h *harness) mismatches(t *testing.T, provider string) float64 {
	t.Helper()
	samples, err := h.env.Deps.Metrics.Summary("payments_amount_mismatch_total")
	if err != nil {
		t.Fatal(err)
	}
	n := 0.0
	for _, s := range samples {
		if s.Labels["provider"] == provider {
			n += s.Value
		}
	}
	return n
}

// healthCounts are the counts of payments' module health.
func (h *harness) healthCounts(t *testing.T) (string, map[string]float64) {
	t.Helper()
	hl := h.mod.Health(h.ctx)
	raw, err := json.Marshal(hl.Details["counts"])
	if err != nil {
		t.Fatal(err)
	}
	var counts map[string]float64
	if err := json.Unmarshal(raw, &counts); err != nil {
		t.Fatalf("health counts %s: %v", raw, err)
	}
	return string(hl.Status), counts
}

// BUG-1006: an open bKash attempt (no Void) whose provider record is paid but for another amount, or paid without its
// amount, used to stay open for ever: the expire job pulled it every minute and failed for the tenant, the reconcile job
// pulled it every run and each pull added 1 to payments_amount_mismatch_total, and health counted it as overdue. It is
// now held for review once: the attempt stays open with failure_code amount_mismatch (nothing applied, nothing
// dropped), the jobs no longer pull it, the metric and the audit count it once, and health reports it under
// review_attempts. A matching record still applies. The record without its amount is the reviewer's case: a bKash query
// that answers Completed without a usable amount says the money was taken, only not how much, so the attempt is never
// expired over it (it was, with no trace, before this review).
func TestAmountMismatchIsHeldForReviewOnce(t *testing.T) {
	for _, tc := range []struct{ name, amount, message string }{
		{"paid record of another amount", "450.00", "disagrees with this payment"},
		{"paid record without its amount", "", "paid but not its amount"},
	} {
		t.Run(tc.name, func(t *testing.T) { testHeldForReviewOnce(t, tc.amount, tc.message) })
	}
}

func testHeldForReviewOnce(t *testing.T, amount, message string) {
	h, fake, bd := newMismatchHarness(t)
	fake.set(amount)
	tok := h.owner(t, bd)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	base := h.mismatches(t, "bkash")
	h.env.Clock.Advance(2 * time.Hour) // past its expiry

	// the expire action pulls it (bKash cannot void), finds the disagreeing record and holds it: not a failure
	if out := h.action(t, bd, payments.ActionExpireAttempts, map[string]any{}); out["expired"].(float64) != 0 {
		t.Fatalf("expire %+v", out)
	}
	g := h.attempt(t, bd, a.ID)
	if g.Status != contracts.PaymentRequiresAction || g.FailureCode != "amount_mismatch" || g.AmountCaptured.Minor != 0 || g.LastSyncedAt == nil ||
		!strings.Contains(g.FailureMessage, message) {
		t.Fatalf("held attempt %+v", g.Attempt)
	}
	if n := fake.count(); n != 1 {
		t.Fatalf("pulled %d times", n)
	}
	if m := h.mismatches(t, "bkash") - base; m != 1 {
		t.Fatalf("mismatch metric +%v", m)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.attempt.needs_review'
		AND resource_id = $2 AND after->>'remote_status' = 'captured'`, bd, a.ID.String()); n != 1 {
		t.Fatalf("needs_review audited %d times", n)
	}

	// the periodic jobs leave it alone: no tenant is due for it, no pull, no new count
	at := h.env.Clock.Now()
	for _, kind := range []string{"expire", "reconcile"} {
		if n := auditCount(t, h, `SELECT count(*) FROM payments.due_tenants($1, $2, $2, 500) WHERE tenant_id = $3`, kind, at.Add(time.Hour), bd); n != 0 {
			t.Fatalf("due_tenants(%s) still lists the workspace", kind)
		}
	}
	for range 2 {
		h.env.Clock.Advance(10 * time.Minute)
		if n := h.env.RunJobs(t, payments.JobExpire, payments.JobReconcile); n == 0 {
			t.Fatal("no job ran")
		}
	}
	if out := h.action(t, bd, payments.ActionExpireAttempts, map[string]any{}); out["expired"].(float64) != 0 {
		t.Fatalf("expire again %+v", out)
	}
	if n := fake.count(); n != 1 {
		t.Fatalf("the jobs pulled it again: %d pulls", n)
	}
	if m := h.mismatches(t, "bkash") - base; m != 1 {
		t.Fatalf("mismatch metric +%v after the jobs", m)
	}
	status, counts := h.healthCounts(t)
	if counts["review_attempts"] != 1 || counts["overdue_attempts"] != 0 || status != "degraded" {
		t.Fatalf("health %s %+v", status, counts)
	}

	// an operator's or the merchant's pull still asks bKash: still disagreeing, refused, not counted again
	problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	if out, _ := h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})["result"].(map[string]any); out["needs_review"] != 1.0 || out["errors"] != 0.0 {
		t.Fatalf("ops reconcile %+v", out)
	}
	if m := h.mismatches(t, "bkash") - base; m != 1 || fake.count() != 3 {
		t.Fatalf("held twice: metric +%v, %d pulls", m, fake.count())
	}

	// bKash's record agrees once corrected: the money is recorded as usual and the hold ends
	fake.set("499.00")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 200)
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || g.AmountCaptured.Minor != 49900 || g.FailureCode != "" {
		t.Fatalf("after a matching record %+v", g.Attempt)
	}
	if n := len(h.events(t, bd, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events %d", n)
	}
	if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 {
		t.Fatalf("health after the matching record %+v", counts)
	}
}

// BUG-1006 (review): a disagreeing record that says no money was taken holds nothing. An unpaid bKash record of
// another amount used to hold the attempt for review like a payment of another amount: the expire job then skipped it
// for ever and health stayed degraded although nothing was paid. Now it is counted each time it is reported, the
// attempt keeps its expiry, and the expire job closes it as usual. (A paid record without its amount is held: see
// TestAmountMismatchIsHeldForReviewOnce; only a Stripe session with nothing to charge says nothing was taken:
// TestStripeSessionWithNothingPaidStillExpires.)
func TestAmountMismatchWithoutMoneyTakenIsNotHeld(t *testing.T) {
	for _, tc := range []struct{ name, status, amount string }{
		{"unpaid record of another amount", "Initiated", "450.00"},
		{"failed record of another amount", "Failure", "450.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, fake, bd := newMismatchHarness(t)
			fake.setRecord(tc.status, tc.amount)
			tok := h.owner(t, bd)
			a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
			if err != nil {
				t.Fatal(err)
			}
			base := h.mismatches(t, "bkash")

			// the reconcile job and the merchant's sync pull it: refused, counted, nothing held
			h.env.Clock.Advance(3 * time.Minute)
			if n := h.env.RunJobs(t, payments.JobReconcile); n == 0 {
				t.Fatal("no job ran")
			}
			problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
			if out, _ := h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})["result"].(map[string]any); out["mismatched"] != 1.0 ||
				out["needs_review"] != 0.0 || out["errors"] != 0.0 {
				t.Fatalf("ops reconcile %+v", out)
			}
			g := h.attempt(t, bd, a.ID)
			if g.Status != contracts.PaymentRequiresAction || g.FailureCode != "" || g.AmountCaptured.Minor != 0 {
				t.Fatalf("attempt after the pulls %+v", g.Attempt)
			}
			if m := h.mismatches(t, "bkash") - base; m != 3 || fake.count() != 3 {
				t.Fatalf("metric +%v, %d pulls", m, fake.count())
			}
			if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.attempt.needs_review'`, bd); n != 0 {
				t.Fatalf("needs_review audited %d times", n)
			}
			if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 {
				t.Fatalf("health %+v", counts)
			}

			// past its expiry the expire job pulls it (bKash cannot void) and closes it: the record took no money
			h.env.Clock.Advance(2 * time.Hour)
			if n := auditCount(t, h, `SELECT count(*) FROM payments.due_tenants('expire', $1, $1, 500) WHERE tenant_id = $2`, h.env.Clock.Now(), bd); n != 1 {
				t.Fatal("due_tenants(expire) does not list the workspace")
			}
			if n := h.env.RunJobs(t, payments.JobExpire); n == 0 {
				t.Fatal("no job ran")
			}
			g = h.attempt(t, bd, a.ID)
			if g.Status != contracts.PaymentExpired || g.FailureCode != "" || g.AmountCaptured.Minor != 0 || g.LateCapture {
				t.Fatalf("attempt after its expiry %+v", g.Attempt)
			}
			if n := len(h.events(t, bd, contracts.EventPaymentCaptured)); n != 0 {
				t.Fatalf("captured events %d", n)
			}
			if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 || counts["overdue_attempts"] != 0 || counts["open_attempts"] != 0 {
				t.Fatalf("health after the expiry %+v", counts)
			}
		})
	}
}

// stripeAttempt connects an AU workspace's Stripe account at the fake and opens a Checkout Session for 50.00 AUD.
func stripeAttempt(t *testing.T, h *harness) (uuid.UUID, string, contracts.PaymentAttempt, string) {
	t.Helper()
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body := stripeEvent(t, "evt_acct_1", "account.updated", "acct_test1", acct, h.env.Clock.Now())
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, h.env.Clock.Now(), body)), 200)
	a, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	return au, tok, a, h.attempt(t, au, a.ID).ProviderRef
}

// completeSession makes the fake's session complete with payment_status and amount_total (no PaymentIntent) and
// returns it as Stripe renders it.
func (f *fakeStripe) completeSession(ref, paymentStatus string, total int64) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	cs := f.sessions[ref]
	cs["status"], cs["payment_status"], cs["amount_total"] = "complete", paymentStatus, total
	return f.expanded(cs)
}

// BUG-1006 (review), the reviewer's case: a Stripe Checkout Session that completed with nothing paid
// (no_payment_required, amount_total 0: BUG-0473) is refused, but it holds nothing. The webhook and the reconcile pull
// used to hold the attempt for review, so it stayed requires_action for ever with health degraded; it now expires at
// its expiry as before BUG-1006, and the expire job counts it.
func TestStripeSessionWithNothingPaidStillExpires(t *testing.T) {
	h, fake := newLiveHarness(t)
	au, _, a, ref := stripeAttempt(t, h)
	free := fake.completeSession(ref, "no_payment_required", 0)
	now := h.env.Clock.Now()
	body := stripeEvent(t, "evt_cs_free", "checkout.session.completed", "acct_test1", free, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	h.env.Clock.Advance(3 * time.Minute)
	if n := h.env.RunJobs(t, payments.JobReconcile); n == 0 {
		t.Fatal("no job ran")
	}
	g := h.attempt(t, au, a.ID)
	if g.Status != contracts.PaymentRequiresAction || g.FailureCode != "" || g.AmountCaptured.Minor != 0 {
		t.Fatalf("attempt of a session with nothing paid %+v", g.Attempt)
	}
	if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 {
		t.Fatalf("health %+v", counts)
	}

	h.env.Clock.Advance(25 * time.Hour) // past the attempt's and the session's expiry
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{}); out["expired"] != 1.0 {
		t.Fatalf("expire %+v", out)
	}
	g = h.attempt(t, au, a.ID)
	if g.Status != contracts.PaymentExpired || g.AmountCaptured.Minor != 0 || g.LateCapture {
		t.Fatalf("after its expiry %+v", g.Attempt)
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 0 {
		t.Fatalf("captured events %d", n)
	}
	if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 || counts["overdue_attempts"] != 0 {
		t.Fatalf("health after the expiry %+v", counts)
	}
}

// BUG-1006 (review): on Stripe, which voids, the expire job closes the attempt before it pulls. When that later pull
// finds money taken for another amount (the session's webhooks were lost), the attempt was closed all the same, but
// the expire job's count left it out. It is counted now, not reported as a failure, and the record is counted once.
// A held attempt is the other way round: it is pulled before anything closes it, so the merchant's cancel answers
// amount_mismatch and leaves it open and held, until an operator closes it after review (payments.resolve_review).
func TestStripeMismatchAroundTheClose(t *testing.T) {
	t.Run("closed before the pull disagreed", func(t *testing.T) {
		h, fake := newLiveHarness(t)
		au, _, a, ref := stripeAttempt(t, h)
		fake.completeSession(ref, "paid", 4500)
		base := h.mismatches(t, "stripe")
		h.env.Clock.Advance(25 * time.Hour)
		if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{}); out["expired"] != 1.0 {
			t.Fatalf("expire %+v", out)
		}
		if g := h.attempt(t, au, a.ID); g.Status != contracts.PaymentExpired || g.AmountCaptured.Minor != 0 {
			t.Fatalf("after its expiry %+v", g.Attempt)
		}
		if m := h.mismatches(t, "stripe") - base; m != 1 {
			t.Fatalf("mismatch metric +%v", m)
		}
	})
	t.Run("held: pulled before it is cancelled", func(t *testing.T) {
		h, fake := newLiveHarness(t)
		au, tok, a, ref := stripeAttempt(t, h)
		paid := fake.completeSession(ref, "paid", 4500)
		now := h.env.Clock.Now()
		body := stripeEvent(t, "evt_cs_other", "checkout.session.completed", "acct_test1", paid, now)
		testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
		if g := h.attempt(t, au, a.ID); g.Status != contracts.PaymentRequiresAction || g.FailureCode != "amount_mismatch" {
			t.Fatalf("held %+v", g.Attempt)
		}
		// the event that held it is processed: the hold is the one item to review, not also a failed webhook that kept
		// health degraded after the review closed the attempt (a replay pulls the same record)
		if n := h.count(t, au, `SELECT count(*) FROM payments.webhook_events WHERE event_id = 'evt_cs_other' AND status = 'processed'`); n != 1 {
			t.Fatalf("webhook row of the held session: %d processed", n)
		}
		if _, counts := h.healthCounts(t); counts["failed_webhooks"] != 0 {
			t.Fatalf("health while held %+v", counts)
		}
		problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/cancel", tok, map[string]any{"reason": "customer changed their mind"}),
			422, "amount_mismatch")
		if g := h.attempt(t, au, a.ID); g.Status != contracts.PaymentRequiresAction || g.FailureCode != "amount_mismatch" {
			t.Fatalf("after the cancel %+v", g.Attempt)
		}
		if n := len(fake.find(http.MethodPost, "/v1/checkout/sessions/"+ref+"/expire")); n != 0 {
			t.Fatalf("voided a held session %d times", n)
		}
		h.env.Clock.Advance(25 * time.Hour)
		if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{}); out["expired"] != 0.0 {
			t.Fatalf("expire %+v", out)
		}
		if _, counts := h.healthCounts(t); counts["review_attempts"] != 1 || counts["overdue_attempts"] != 0 {
			t.Fatalf("health %+v", counts)
		}

		// the review (the reviewer's case: before BUG-1006 the expire job closed this attempt, so health recovered; a held
		// one stayed open for good): an operator who settled the other amount with the merchant closes it. Stripe is
		// pulled first (still the other amount), nothing is voided, and health recovers
		out := h.action(t, au, payments.ActionResolveReview, map[string]any{"attempt_id": a.ID, "reason": "Merchant refunded the payer in Stripe"})
		if out["closed"] != true || out["status"] != contracts.PaymentFailed || out["pulled"] != true {
			t.Fatalf("resolve %+v", out)
		}
		if g := h.attempt(t, au, a.ID); g.Status != contracts.PaymentFailed || g.FailureCode != "amount_mismatch" || g.AmountCaptured.Minor != 0 {
			t.Fatalf("after the review %+v", g.Attempt)
		}
		if n := len(fake.find(http.MethodPost, "/v1/checkout/sessions/"+ref+"/expire")); n != 0 {
			t.Fatalf("voided a reviewed session %d times", n)
		}
		if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 || counts["open_attempts"] != 0 || counts["failed_webhooks"] != 0 {
			t.Fatalf("health after the review %+v", counts)
		}
	})
}

// BUG-1006 (review): a matching record ends a review hold whatever its status. An authorisation (bKash v2 Auth &
// Capture, a Stripe manual capture) used to leave failure_code amount_mismatch on the attempt, so the jobs kept
// skipping it, the expire job never released the hold on the payer's money, and review_attempts stayed above 0.
func TestMatchingAuthorisationEndsTheReviewHold(t *testing.T) {
	h, fake, bd := newMismatchHarness(t)
	tok := h.owner(t, bd)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	g := h.attempt(t, bd, a.ID)
	if g.FailureCode != "amount_mismatch" {
		t.Fatalf("not held %+v", g.Attempt)
	}
	if err := h.mod.ApplyRemoteForTest(h.ctx, bd, a.ID, payment.Attempt{Provider: payment.NameBkash, ID: g.ProviderRef,
		PaymentID: g.ProviderRef, Status: payment.StatusAuthorised, Amount: money.New(49900, "BDT"), AmountCaptured: money.Zero("BDT"),
		AmountRefunded: money.Zero("BDT")}); err != nil {
		t.Fatal(err)
	}
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentAuthorised || g.FailureCode != "" || g.FailureMessage != "" {
		t.Fatalf("after a matching authorisation %+v", g.Attempt)
	}
	if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 {
		t.Fatalf("health %+v", counts)
	}
	// the jobs take it again: past its expiry it is due, pulled and closed (bKash's record now agrees, nothing taken)
	fake.setRecord("Initiated", "499.00")
	h.env.Clock.Advance(2 * time.Hour)
	for _, kind := range []string{"expire", "reconcile"} {
		if n := auditCount(t, h, `SELECT count(*) FROM payments.due_tenants($1, $2, $2, 500) WHERE tenant_id = $3`, kind, h.env.Clock.Now(), bd); n != 1 {
			t.Fatalf("due_tenants(%s) does not list the workspace", kind)
		}
	}
	if out := h.action(t, bd, payments.ActionExpireAttempts, map[string]any{}); out["expired"] != 1.0 {
		t.Fatalf("expire %+v", out)
	}
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentExpired || g.FailureCode != "" {
		t.Fatalf("after its expiry %+v", g.Attempt)
	}
}

// BUG-1006 (review): a held attempt could leave the hold only when the provider's record came to match, and a wallet's
// record of another amount never does. The merchant who refunds the payment of the wrong amount in bKash's panel then
// got 422 amount_mismatch on every cancel, the jobs skipped the attempt and payments health stayed degraded for good. A
// record refunded in full now ends the review: nothing is kept against the attempt and that bKash payment can no longer
// pay it, so it closes as failed (failure_code amount_mismatch kept) with payments.payment.failed and an audit entry,
// whichever pull finds it (the merchant's cancel or sync, the reconcile job for one never held), counted once.
func TestRefundedMismatchEndsTheReview(t *testing.T) {
	for _, how := range []string{"cancel", "sync", "never held: the reconcile job"} {
		t.Run(how, func(t *testing.T) {
			h, fake, bd := newMismatchHarness(t)
			tok := h.owner(t, bd)
			a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
			if err != nil {
				t.Fatal(err)
			}
			base := h.mismatches(t, "bkash")
			held := how != "never held: the reconcile job"
			if held {
				problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
				if g := h.attempt(t, bd, a.ID); g.FailureCode != "amount_mismatch" || g.Status != contracts.PaymentRequiresAction {
					t.Fatalf("not held %+v", g.Attempt)
				}
				// still taken: the merchant's cancel is refused and the attempt stays held
				problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/cancel", tok, map[string]any{"reason": "wrong amount"}),
					422, "amount_mismatch")
			}

			fake.setRecord("Refunded", "450.00") // the merchant refunded the 450.00 in bKash's panel
			switch how {
			case "cancel":
				testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/cancel", tok, map[string]any{"reason": "wrong amount"}), 200)
			case "sync":
				testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 200)
			default:
				h.env.Clock.Advance(3 * time.Minute)
				if n := h.env.RunJobs(t, payments.JobReconcile); n == 0 {
					t.Fatal("no job ran")
				}
			}
			g := h.attempt(t, bd, a.ID)
			if g.Status != contracts.PaymentFailed || g.FailureCode != "amount_mismatch" || !strings.Contains(g.FailureMessage, "refunded it in full") ||
				g.AmountCaptured.Minor != 0 || g.AmountRefunded.Minor != 0 || g.FinishedAt == nil || g.LateCapture {
				t.Fatalf("after the refund %+v", g.Attempt)
			}
			if n := len(h.events(t, bd, contracts.EventPaymentFailed)); n != 1 {
				t.Fatalf("failed events %d", n)
			}
			if n := len(h.events(t, bd, contracts.EventPaymentCaptured)) + len(h.events(t, bd, contracts.EventPaymentCancelled)); n != 0 {
				t.Fatalf("captured or cancelled events %d", n)
			}
			if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.attempt.review_closed'
				AND resource_id = $2 AND after->>'resolution' = 'refunded_at_provider' AND (after->>'was_held')::boolean = $3`, bd, a.ID.String(), held); n != 1 {
				t.Fatalf("review_closed audited %d times", n)
			}
			if m := h.mismatches(t, "bkash") - base; m != 1 {
				t.Fatalf("mismatch metric +%v", m)
			}
			if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 || counts["overdue_attempts"] != 0 || counts["open_attempts"] != 0 {
				t.Fatalf("health %+v", counts)
			}
			// closed: the jobs leave it, a later pull changes nothing
			h.env.Clock.Advance(2 * time.Hour)
			pulls := fake.count()
			h.env.RunJobs(t, payments.JobExpire, payments.JobReconcile)
			if fake.count() != pulls {
				t.Fatalf("pulled a closed attempt: %d → %d", pulls, fake.count())
			}
		})
	}
}

// BUG-1006 (review): a held attempt whose provider no longer says money was taken (here bKash reports the payment of
// the other amount as expired) leaves the hold on the next pull instead of staying held for good; the attempt keeps its
// expiry and the expire job closes it as usual.
func TestHoldEndsWhenTheProviderNoLongerReportsMoney(t *testing.T) {
	h, fake, bd := newMismatchHarness(t)
	tok := h.owner(t, bd)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	base := h.mismatches(t, "bkash")
	problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	fake.setRecord("Expired", "450.00")
	problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentRequiresAction || g.FailureCode != "" || g.FailureMessage != "" {
		t.Fatalf("still held %+v", g.Attempt)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.attempt.review_released'
		AND resource_id = $2`, bd, a.ID.String()); n != 1 {
		t.Fatalf("review_released audited %d times", n)
	}
	if m := h.mismatches(t, "bkash") - base; m != 1 {
		t.Fatalf("mismatch metric +%v", m)
	}
	h.env.Clock.Advance(2 * time.Hour)
	if n := h.env.RunJobs(t, payments.JobExpire); n == 0 {
		t.Fatal("no job ran")
	}
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentExpired || g.FailureCode != "" {
		t.Fatalf("after its expiry %+v", g.Attempt)
	}
	if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 || counts["open_attempts"] != 0 {
		t.Fatalf("health %+v", counts)
	}
}

// BUG-1006 (review): payments.resolve_review, the operator's way out of a review the provider's record will never
// settle. It needs a reason and a held attempt, pulls the provider first (a record that agrees now is applied
// instead), closes a still-held attempt as failed even when the provider cannot be reached, audits it, and keeps the
// money visible: a capture bKash reports afterwards is recorded as a late capture, never dropped.
func TestResolveReviewClosesAHeldAttempt(t *testing.T) {
	spec := func(h *harness) (dangerous, found bool) {
		for _, a := range h.mod.Manifest().Actions {
			if a.Key == payments.ActionResolveReview {
				return a.Dangerous, true
			}
		}
		return false, false
	}
	hold := func(t *testing.T, h *harness, bd uuid.UUID, tok string, a contracts.PaymentAttempt) {
		t.Helper()
		problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	}
	open := func(t *testing.T, h *harness, bd uuid.UUID) contracts.PaymentAttempt {
		t.Helper()
		a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	run := func(h *harness, bd uuid.UUID, input map[string]any) (map[string]any, error) {
		raw, _ := json.Marshal(input)
		out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: payments.ActionResolveReview, TenantID: &bd, Input: raw, Actor: audit.System("ops-test")})
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m, nil
	}

	t.Run("closed by the operator, bKash unreachable", func(t *testing.T) {
		h, fake, bd := newMismatchHarness(t)
		if dangerous, found := spec(h); !found || !dangerous {
			t.Fatalf("action spec found %v dangerous %v", found, dangerous)
		}
		tok := h.owner(t, bd)
		a := open(t, h, bd)
		if _, err := run(h, bd, map[string]any{"attempt_id": a.ID, "reason": "Settled with the merchant"}); apperr.From(err).Code != "not_held_for_review" {
			t.Fatalf("not held: %v", err)
		}
		hold(t, h, bd, tok, a)

		for _, in := range []map[string]any{{"attempt_id": a.ID, "reason": " x "}, {"attempt_id": a.ID, "reason": "card 4242 4242 4242 4242"},
			{"reason": "Settled with the merchant"}} {
			if _, err := run(h, bd, in); apperr.From(err).Code != "validation_failed" {
				t.Fatalf("input %v: %v", in, err)
			}
		}

		fake.setDown(true)
		pulls := fake.count()
		out, err := run(h, bd, map[string]any{"attempt_id": a.ID, "reason": "Merchant kept 450.00 against the order, payer agreed"})
		if err != nil {
			t.Fatal(err)
		}
		if out["closed"] != true || out["resolution"] != "operator" || out["pulled"] != false || out["pull_error"] == nil || out["status"] != contracts.PaymentFailed ||
			out["failure_code"] != "amount_mismatch" || fake.count() != pulls+1 {
			t.Fatalf("resolve %+v (pulls %d → %d)", out, pulls, fake.count())
		}
		g := h.attempt(t, bd, a.ID)
		if g.Status != contracts.PaymentFailed || g.FailureCode != "amount_mismatch" || g.FinishedAt == nil ||
			g.FailureMessage != "closed after review: Merchant kept 450.00 against the order, payer agreed" {
			t.Fatalf("after the review %+v", g.Attempt)
		}
		if n := len(h.events(t, bd, contracts.EventPaymentFailed)); n != 1 {
			t.Fatalf("failed events %d", n)
		}
		if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.attempt.review_closed'
			AND resource_id = $2 AND after->>'resolution' = 'operator' AND after->>'note' LIKE 'Merchant kept%' AND before->>'failure_code' = 'amount_mismatch'`,
			bd, a.ID.String()); n != 1 {
			t.Fatalf("review_closed audited %d times", n)
		}
		if _, counts := h.healthCounts(t); counts["review_attempts"] != 0 {
			t.Fatalf("health %+v", counts)
		}
		// closed: a second call is refused, and the money bKash reports later is still recorded (late capture)
		if _, err := run(h, bd, map[string]any{"attempt_id": a.ID, "reason": "Settled with the merchant"}); apperr.From(err).Code != "not_held_for_review" {
			t.Fatalf("second resolve: %v", err)
		}
		fake.setDown(false)
		fake.set("499.00")
		testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 200)
		if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || !g.LateCapture || g.AmountCaptured.Minor != 49900 {
			t.Fatalf("a later capture %+v", g.Attempt)
		}
	})

	t.Run("the provider's record agrees now", func(t *testing.T) {
		h, fake, bd := newMismatchHarness(t)
		tok := h.owner(t, bd)
		a := open(t, h, bd)
		hold(t, h, bd, tok, a)
		fake.set("499.00")
		out, err := run(h, bd, map[string]any{"attempt_id": a.ID, "reason": "Settled with the merchant"})
		if err != nil {
			t.Fatal(err)
		}
		if out["closed"] != false || out["resolution"] != "provider_record" || out["pulled"] != true || out["status"] != contracts.PaymentCaptured {
			t.Fatalf("resolve %+v", out)
		}
		if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || g.FailureCode != "" || g.LateCapture {
			t.Fatalf("after the review %+v", g.Attempt)
		}
		if n := len(h.events(t, bd, contracts.EventPaymentFailed)); n != 0 {
			t.Fatalf("failed events %d", n)
		}
	})
}
