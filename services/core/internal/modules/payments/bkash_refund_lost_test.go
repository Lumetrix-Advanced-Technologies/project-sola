package payments_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeBkashAPI is a bKash tokenized checkout (v1.2.0-beta shapes) that executes refunds and can lose their answers.
type fakeBkashAPI struct {
	mu     sync.Mutex
	status string // transactionStatus of the payment query
	lost   string // the next refund's answer: "drop" (executed, connection closed unanswered), "hang" (executed, no answer before the caller gives up), "hold" (executed, answered once release is closed), "cut" (executed, a 200 whose body never arrives), "empty" (executed, a 200 with an empty body), "429" (throttled, not executed)
	// cutExecute: the next execute is made, its 200 answer cut off part way
	cutExecute bool
	posts      int // refund calls received
	executed   int // refunds executed
	// hold mode: arrived is signalled once bKash executes the refund; its answer waits for release
	arrived, release chan struct{}
	// during, when set, runs once while bKash executes the next refund (before it answers)
	during func()
}

func (f *fakeBkashAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/tokenized/checkout/token/grant":
		reply(200, map[string]any{"id_token": "tok-refund-lost", "expires_in": 3600, "statusCode": "0000"})
	case "/tokenized/checkout/create":
		reply(200, map[string]any{"paymentID": "TRLOST01", "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=TRLOST01",
			"amount": body["amount"], "currency": "BDT", "transactionStatus": "Initiated", "merchantInvoiceNumber": body["merchantInvoiceNumber"],
			"statusCode": "0000"})
	case "/tokenized/checkout/payment/status", "/tokenized/checkout/execute":
		if r.URL.Path == "/tokenized/checkout/execute" && f.cutExecute {
			f.cutExecute, f.status = false, "Completed" // executed; the answer is lost on the way
			cutOff(w, `{"paymentID":"`+body["paymentID"]+`","trxID":"TRX7LOST","transactionStatus":"Comp`)
			return
		}
		reply(200, map[string]any{"paymentID": body["paymentID"], "trxID": "TRX7LOST", "transactionStatus": f.status, "amount": "499.00",
			"currency": "BDT", "payerReference": "01711500001", "statusCode": "0000"})
	case "/tokenized/checkout/payment/refund":
		f.posts++
		lost := f.lost
		f.lost = ""
		if lost == "429" {
			reply(http.StatusTooManyRequests, map[string]any{"message": "Too Many Requests"})
			return
		}
		f.executed++
		if lost == "drop" { // bKash executed the refund; its answer never arrives
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		if lost == "cut" || lost == "empty" { // bKash executed the refund; its answer cannot be read
			if lost == "cut" {
				cutOff(w, "")
			} else {
				w.WriteHeader(http.StatusOK)
			}
			return
		}
		if lost == "hang" { // bKash executed the refund and answers only after the caller gave up
			f.mu.Unlock()
			<-r.Context().Done()
			f.mu.Lock()
			return
		}
		if lost == "hold" { // bKash executed the refund; its answer is on its way
			arrived, release := f.arrived, f.release
			f.mu.Unlock()
			arrived <- struct{}{}
			<-release
			f.mu.Lock()
		}
		if during := f.during; during != nil {
			f.during = nil
			f.mu.Unlock()
			during()
			f.mu.Lock()
		}
		reply(200, map[string]any{"originalTrxID": body["trxID"], "refundTrxID": "RFDOK" + body["amount"], "transactionStatus": "Completed",
			"amount": body["amount"], "currency": "BDT", "statusCode": "0000"})
	default:
		reply(404, map[string]any{})
	}
}

// cutOff answers 200 with a Content-Length the body never reaches (body is what arrives), then drops the connection.
func cutOff(w http.ResponseWriter, body string) {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body)+64, body)
	_ = buf.Flush()
	_ = conn.Close()
}

func (f *fakeBkashAPI) counts() (posts, executed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts, f.executed
}

func newBkashLiveHarness(t *testing.T) (*harness, *fakeBkashAPI, uuid.UUID) {
	t.Helper()
	fake := &fakeBkashAPI{status: "Initiated"}
	h, bd := newBkashTestHarness(t, fake, "app-key-refund-lost")
	return h, fake, bd
}

// newBkashTestHarness wires payments in live mode against fake, a stand-in for bKash's API, for a BD workspace whose
// bKash credentials carry appKey and point at it.
func newBkashTestHarness(t *testing.T, fake http.Handler, appKey string) (*harness, uuid.UUID) {
	t.Helper()
	srv := httptest.NewTLSServer(fake) // the endpoint override must be https (operator-only base_url)
	t.Cleanup(srv.Close)
	h := liveWith(t, srv.Client())
	bd := h.tenant(t, "BD")
	_, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_key": appKey, "app_secret": "app-secret", "username": "merchant", "password": "pw", "base_url": srv.URL,
		"mode": "test"}}}, "ops")
	must.NoErr(t, err)
	h.enable(t, bd, "bkash")
	return h, bd
}

// BUG-1002: bKash's refund call takes no idempotency key and allows up to 10 partial refunds per payment. A refund bKash
// executed whose answer was lost (here the connection drops after bKash executed it) used to stay a pending refund that
// the reconcile job sent again ("same idempotency key: never refunds twice" held only for providers that honour one),
// paying the shopper twice. Now it is handed to the merchant at once as a pending manual refund: the reconcile job never
// sends it again, and the merchant confirms it with bKash's refund reference from the bKash panel. A refund bKash never
// executed (throttled) is still retried by the reconcile job.
func TestBkashRefundWhoseAnswerWasLostIsNeverSentAgain(t *testing.T) {
	h, fake, bd := newBkashLiveHarness(t)
	a := capturedBkash(t, h, fake, bd) // the shopper paid; the pull records it

	fake.mu.Lock()
	fake.lost = "drop"
	fake.mu.Unlock()
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "size exchange")
	if err != nil || r.Status != contracts.PaymentRefundPending || r.Origin != contracts.PaymentRefundOriginManual {
		t.Fatalf("a refund whose answer was lost must wait for the merchant: %+v %v", r, err)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.refund.manual_required'
		AND after->>'reason' = $2`, bd, payment.RefundOutcomeUnknown); n != 1 {
		t.Fatalf("handing the refund to the merchant audited %d times", n)
	}
	// the reconcile job and the ops action never send it again
	sentOnce(t, h, fake, bd)
	nothingRefunded(t, h, bd, a.ID)

	// the merchant finds it in the bKash panel and confirms it with bKash's refund transaction id
	testkit.Status(t, h.do(t, "POST", "/v1/payments/refunds/"+r.ID.String()+"/confirm", h.owner(t, bd),
		map[string]any{"external_ref": "RFDLOST1", "note": "seen in the bKash panel"}), 200)
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentPartiallyRefunded || g.AmountRefunded.Minor != 10000 {
		t.Fatalf("confirmed refund %+v", g.Attempt)
	}

	// a refund bKash refused before executing it (throttled) is not lost: it stays pending and the reconcile job sends
	// it again, once
	fake.mu.Lock()
	fake.lost = "429"
	fake.mu.Unlock()
	r2, err := h.port.Refund(h.ctx, bd, a.ID, money.New(5000, "BDT"), "second item")
	if err != nil || r2.Status != contracts.PaymentRefundPending || r2.Origin != contracts.PaymentRefundOriginOwletly {
		t.Fatalf("a throttled refund %+v %v", r2, err)
	}
	h.env.Clock.Advance(10 * time.Minute)
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})
	if posts, executed := fake.counts(); posts != 3 || executed != 2 {
		t.Fatalf("after the throttled refund: %d refund calls, %d executed", posts, executed)
	}
	var status, ref string
	if err := h.env.DB.InTenantReadTx(h.ctx, bd, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT status, coalesce(provider_refund_id, '') FROM payments.refunds WHERE id = $1`, r2.ID).Scan(&status, &ref)
	}); err != nil || status != "succeeded" || ref != "RFDOK50.00" {
		t.Fatalf("the retried refund: %s %s %v", status, ref, err)
	}
	if g := h.attempt(t, bd, a.ID); g.AmountRefunded.Minor != 15000 {
		t.Fatalf("refunded %d", g.AmountRefunded.Minor)
	}
}

// Compaction F5 (R2's review): a 2xx refund answer that cannot be read (cut off before its body, or empty) read as an
// empty answer, so a refund bKash executed was recorded as failed (refund_failed) and the merchant was invited to refund
// again: the shopper paid twice. Its outcome is unknown now, as for a dropped connection: a pending manual refund the
// reconcile job never sends again. An execute whose answer was lost is settled by bKash's query, at once.
func TestBkashRefundWhoseAnswerCannotBeReadIsNeverSentAgain(t *testing.T) {
	for _, lost := range []string{"cut", "empty"} {
		t.Run(lost, func(t *testing.T) {
			h, fake, bd := newBkashLiveHarness(t)
			a := h.pay(t, bd, 49900, "BDT", "bkash")
			fake.mu.Lock()
			fake.cutExecute = true
			fake.mu.Unlock()
			testkit.Status(t, h.do(t, "GET", "/hooks/payments/bkash?paymentID=TRLOST01&status=success", "", nil), 200)
			if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || g.AmountCaptured.Minor != 49900 {
				t.Fatalf("an execute whose answer was cut off is settled by the query: %+v", g.Attempt)
			}

			fake.mu.Lock()
			fake.lost = lost
			fake.mu.Unlock()
			r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "size exchange")
			if err != nil || r.Status != contracts.PaymentRefundPending || r.Origin != contracts.PaymentRefundOriginManual {
				t.Fatalf("a refund whose answer cannot be read must wait for the merchant: %+v %v", r, err)
			}
			if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.refund.manual_required'
				AND after->>'reason' = $2`, bd, payment.RefundOutcomeUnknown); n != 1 {
				t.Fatalf("handing the refund to the merchant audited %d times", n)
			}
			sentOnce(t, h, fake, bd) // never recorded as failed, never sent again
			if row := onlyRefund(t, h, bd, a.ID); row.status != contracts.PaymentRefundPending || row.origin != contracts.PaymentRefundOriginManual {
				t.Fatalf("the refund %+v", row)
			}
			if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || g.AmountRefunded.Minor != 0 {
				t.Fatalf("nothing is refunded in Owletly before the merchant confirms: %+v", g.Attempt)
			}
		})
	}
}

// BUG-1002: the caller giving up (its request's deadline, a client that went away) while bKash executes the refund is a
// lost answer too. Recording it used the caller's cancelled context, so the hand-off to the merchant failed and the
// refund stayed pending for the reconcile job to send again. Its answer is now recorded whatever happened to the caller.
func TestBkashRefundWhoseCallerGaveUpIsNeverSentAgain(t *testing.T) {
	h, fake, bd := newBkashLiveHarness(t)
	a := capturedBkash(t, h, fake, bd)

	fake.mu.Lock()
	fake.lost = "hang"
	fake.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.ctx, time.Second)
	defer cancel()
	r, err := h.port.Refund(ctx, bd, a.ID, money.New(10000, "BDT"), "size exchange")
	if err != nil || r.Status != contracts.PaymentRefundPending || r.Origin != contracts.PaymentRefundOriginManual {
		t.Fatalf("a refund whose caller gave up must wait for the merchant: %+v %v", r, err)
	}
	for range 3 {
		h.env.Clock.Advance(10 * time.Minute)
		h.env.RunJobs(t, payments.JobReconcile)
	}
	if posts, executed := fake.counts(); posts != 1 || executed != 1 {
		t.Fatalf("the refund was sent to bKash %d times (%d executed)", posts, executed)
	}
	var origin string
	if err := h.env.DB.InTenantReadTx(h.ctx, bd, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT origin FROM payments.refunds WHERE id = $1`, r.ID).Scan(&origin)
	}); err != nil || origin != contracts.PaymentRefundOriginManual {
		t.Fatalf("the refund's origin %q %v", origin, err)
	}
}

// sentOnce runs the reconcile job and action three times, ten minutes apart, and fails the test unless bKash got the
// refund once and executed it once.
func sentOnce(t *testing.T, h *harness, fake *fakeBkashAPI, bd uuid.UUID) {
	t.Helper()
	for range 3 {
		h.env.Clock.Advance(10 * time.Minute)
		h.env.RunJobs(t, payments.JobReconcile)
		h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})
	}
	if posts, executed := fake.counts(); posts != 1 || executed != 1 {
		t.Fatalf("the refund was sent to bKash %d times (%d executed)", posts, executed)
	}
}

// nothingRefunded fails unless the attempt is still captured, with nothing refunded in Owletly and no
// payments.payment.refunded: what a refund the merchant has not confirmed leaves.
func nothingRefunded(t *testing.T, h *harness, bd, attemptID uuid.UUID) {
	t.Helper()
	if g := h.attempt(t, bd, attemptID); g.Status != contracts.PaymentCaptured || g.AmountRefunded.Minor != 0 ||
		len(h.events(t, bd, contracts.EventPaymentRefunded)) != 0 {
		t.Fatalf("nothing is refunded in Owletly before the merchant confirms: %+v", g.Attempt)
	}
}

// capturedBkash is a bKash payment of BDT 499 the shopper paid, as recorded by a pull.
func capturedBkash(t *testing.T, h *harness, fake *fakeBkashAPI, bd uuid.UUID) contracts.PaymentAttempt {
	t.Helper()
	a := h.pay(t, bd, 49900, "BDT", "bkash")
	fake.mu.Lock()
	fake.status = "Completed"
	fake.mu.Unlock()
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", h.owner(t, bd), nil), 200)
	if g := h.attempt(t, bd, a.ID); g.Status != contracts.PaymentCaptured || g.AmountCaptured.Minor != 49900 {
		t.Fatalf("captured first: %+v", g.Attempt)
	}
	return a
}

// refundRow is a refund as stored, with its claim (sending_since).
type refundRow struct {
	id                  uuid.UUID
	status, origin, ref string
	sendingSince        *time.Time
}

func onlyRefund(t *testing.T, h *harness, tenant, attemptID uuid.UUID) refundRow {
	t.Helper()
	var r refundRow
	must.NoErr(t, h.env.DB.InTenantReadTx(h.ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT id, status, origin, coalesce(provider_refund_id, ''), sending_since FROM payments.refunds
			WHERE attempt_id = $1`, attemptID).Scan(&r.id, &r.status, &r.origin, &r.ref, &r.sendingSince)
	}))
	return r
}

// BUG-1002 (review): bKash executed a refund and answered, but the answer could not be recorded. Here a lost chargeback,
// recorded while bKash executed the refund, leaves less captured than the refund (refund_exceeds_captured); a failed
// write, or the process killed before the write, leaves the same state. The refund stayed pending, origin owletly, and
// the reconcile job sent it to bKash again two minutes later. Now its claim stays: nothing sends it while the call may be
// under way, and once the claim is stale the job hands it to the merchant (a pending manual refund, reason
// provider_outcome_unknown) instead of sending it again.
func TestBkashRefundAnsweredButNotRecordedIsNeverSentAgain(t *testing.T) {
	h, fake, bd := newBkashLiveHarness(t)
	a := capturedBkash(t, h, fake, bd)
	fake.mu.Lock()
	fake.during = func() { // a chargeback lost meanwhile: nothing captured is left for the refund in Owletly
		if err := h.env.DB.InTenantTx(h.ctx, bd, func(tx pgx.Tx) error {
			_, err := tx.Exec(h.ctx, `UPDATE payments.attempts SET dispute_lost_minor = captured_minor WHERE id = $1`, a.ID)
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	fake.mu.Unlock()
	if _, err := h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "size exchange"); !errors.Is(err, contracts.ErrRefundExceedsCaptured) {
		t.Fatalf("recording bKash's answer must fail: %v", err)
	}
	if r := onlyRefund(t, h, bd, a.ID); r.status != contracts.PaymentRefundPending || r.origin != contracts.PaymentRefundOriginOwletly {
		t.Fatalf("the refund %+v", r)
	}

	// while the call may still be under way nothing sends it: the ops action (cutoff now) and the job
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})
	h.env.Clock.Advance(3 * time.Minute)
	if n := h.env.RunJobs(t, payments.JobReconcile); n == 0 {
		t.Fatal("the reconcile job did not run")
	}
	if posts, _ := fake.counts(); posts != 1 {
		t.Fatalf("a refund whose call may be under way was sent again (%d calls)", posts)
	}
	if r := onlyRefund(t, h, bd, a.ID); r.status != contracts.PaymentRefundPending || r.origin != contracts.PaymentRefundOriginOwletly ||
		r.sendingSince == nil {
		t.Fatalf("the refund keeps its claim while its call may be under way: %+v", r)
	}

	// once the claim is stale the job hands it to the merchant; it is never sent again
	h.env.Clock.Advance(6 * time.Minute)
	if n := h.env.RunJobs(t, payments.JobReconcile); n == 0 {
		t.Fatal("the reconcile job did not run")
	}
	r := onlyRefund(t, h, bd, a.ID)
	if r.status != contracts.PaymentRefundPending || r.origin != contracts.PaymentRefundOriginManual || r.sendingSince != nil {
		t.Fatalf("a refund whose answer was never recorded must wait for the merchant: %+v", r)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.refund.manual_required'
		AND after->>'reason' = $2`, bd, payment.RefundOutcomeUnknown); n != 1 {
		t.Fatalf("handing the refund to the merchant audited %d times", n)
	}
	sentOnce(t, h, fake, bd)
}

// BUG-1002 (review): the ops action payments.reconcile retries pending refunds with cutoff now, and nothing claimed a
// refund before sending it, so a refund still in flight from Refund (bKash executing it, its answer on its way) was sent
// a second time at once: a second refund, or, when bKash's duplicate guard refused the copy, a refund recorded as failed
// that the first call's success could no longer settle. The refund is claimed before its call now, and the ops action
// leaves a refund whose call is under way to that call.
func TestBkashRefundInFlightIsNotSentAgainByTheOpsReconcile(t *testing.T) {
	h, fake, bd := newBkashLiveHarness(t)
	a := capturedBkash(t, h, fake, bd)
	arrived, release := make(chan struct{}), make(chan struct{})
	fake.mu.Lock()
	fake.lost, fake.arrived, fake.release = "hold", arrived, release
	fake.mu.Unlock()
	type result struct {
		r   contracts.PaymentRefund
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "size exchange")
		done <- result{r, err}
	}()
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the refund never reached bKash")
	}
	// bKash is executing the refund and its answer is on its way: the operator reconciles bKash meanwhile
	out := h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "bkash"})
	close(release)
	res := <-done
	if res.err != nil || res.r.Status != contracts.PaymentRefundSucceeded {
		t.Fatalf("the refund in flight %+v %v", res.r, res.err)
	}
	if posts, executed := fake.counts(); posts != 1 || executed != 1 {
		t.Fatalf("the refund was sent to bKash %d times (%d executed)", posts, executed)
	}
	if res, _ := out["result"].(map[string]any); res["refunds_retried"] != float64(0) {
		t.Fatalf("the ops action retried a refund in flight: %+v", out)
	}
	if g := h.attempt(t, bd, a.ID); g.AmountRefunded.Minor != 10000 || len(h.events(t, bd, contracts.EventPaymentRefunded)) != 1 {
		t.Fatalf("refunded once: %+v", g.Attempt)
	}
	if r := onlyRefund(t, h, bd, a.ID); r.ref != "RFDOK100.00" || r.sendingSince != nil {
		t.Fatalf("a recorded answer ends the claim: %+v", r)
	}
}

// BUG-1002: the claim does not cost a provider that honours the refund's idempotency key anything. A refund whose call
// did not reach Stripe (retryable) releases its claim and is retried; one whose call ended without its answer recorded
// (a crash: the claim is left) is left alone while the call may be under way and then sent again with the same key,
// which Stripe answers with the same refund.
func TestStaleRefundClaimIsSentAgainToAnIdempotentProvider(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	sim := h.stripeSim(t)
	a := h.pay(t, au, 10000, "AUD", "")
	h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	sim.FailWith("refund", ikit.Unavailable("stripe", errors.New("timeout")))
	r, err := h.port.Refund(h.ctx, au, a.ID, money.New(2500, "AUD"), "size exchange")
	sim.FailWith("refund", nil)
	if err != nil || r.Status != contracts.PaymentRefundPending {
		t.Fatalf("a refund Stripe did not answer stays pending: %+v %v", r, err)
	}
	if row := onlyRefund(t, h, au, a.ID); row.sendingSince != nil {
		t.Fatalf("a retryable error releases the claim: %+v", row)
	}
	// a call that ended without its answer recorded (the process killed while Stripe answered) leaves its claim
	claimed := h.env.Clock.Now().Add(-time.Minute)
	must.NoErr(t, h.env.DB.InTenantTx(h.ctx, au, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE payments.refunds SET sending_since = $2 WHERE id = $1`, r.ID, claimed)
		return err
	}))
	stripeRefunds := func() (n int) {
		for _, sr := range sim.Refunds() {
			if sr.Amount.Minor == 2500 && sr.Amount.Currency == "AUD" {
				n++
			}
		}
		return n
	}
	h.action(t, au, payments.ActionReconcile, map[string]any{"provider": "stripe"})
	if n := stripeRefunds(); n != 0 {
		t.Fatalf("a refund whose call may be under way was sent (%d)", n)
	}
	h.env.Clock.Advance(10 * time.Minute)
	h.env.RunJobs(t, payments.JobReconcile)
	h.action(t, au, payments.ActionReconcile, map[string]any{"provider": "stripe"})
	got := onlyRefund(t, h, au, a.ID)
	if got.status != contracts.PaymentRefundSucceeded || got.origin != contracts.PaymentRefundOriginOwletly || got.sendingSince != nil {
		t.Fatalf("a stale claim on Stripe is sent again: %+v", got)
	}
	if n := stripeRefunds(); n != 1 {
		t.Fatalf("Stripe made %d refunds", n)
	}
	if g := h.attempt(t, au, a.ID); g.AmountRefunded.Minor != 2500 {
		t.Fatalf("refunded %d", g.AmountRefunded.Minor)
	}
}
