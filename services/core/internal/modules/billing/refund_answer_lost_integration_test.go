package billing

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// answerLostBkash is bKash whose refund calls fail after bKash may have executed them (the adapter's answer for a
// timeout, a dropped connection or a 5xx after the call was sent; BUG-1002).
type answerLostBkash struct {
	payment.Provider
	calls  *atomic.Int32
	giveUp func() // when set: the caller gives up (its deadline passes) while bKash executes the refund
}

func (b answerLostBkash) Refund(_ context.Context, req payment.RefundRequest) (payment.Refund, error) {
	b.calls.Add(1)
	if b.giveUp != nil {
		b.giveUp()
	}
	return payment.Refund{PaymentID: req.PaymentID, Amount: req.Amount, Status: payment.RefundPending, FailureCode: payment.RefundOutcomeUnknown}, nil
}

// BUG-1002: a refund of owletly's own duplicate bKash payment whose answer was lost after it reached bKash was a
// retryable error, and the refund job sent it again, which bKash (no idempotency key) could execute twice; with the
// adapter's new answer (pending, RefundOutcomeUnknown) billing would have recorded it as refunded with no reference.
// Now it waits for an operator, who looks in the bKash merchant panel, and the refund job never sends it again.
func TestBkashRefundWhoseAnswerWasLostWaitsForAnOperator(t *testing.T) {
	t.Run("answer lost", func(t *testing.T) { testBkashRefundAnswerLost(t, false) })
	// the refund job's deadline (or an operator's request) ending while bKash executes it: recording the hand-off used the
	// cancelled context and failed, so the refund stayed pending for the job to send again
	t.Run("caller gave up", func(t *testing.T) { testBkashRefundAnswerLost(t, true) })
}

func testBkashRefundAnswerLost(t *testing.T, gaveUp bool) {
	h := newHarness(t)
	tid := h.env.Tenant
	calls := &atomic.Int32{}
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	var giveUp func()
	if gaveUp {
		giveUp = cancel
	}
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		p, err := hub(name, creds)
		if err != nil || name != payment.NameBkash {
			return p, err
		}
		return answerLostBkash{Provider: p, calls: calls, giveUp: giveUp}, nil
	}
	// a duplicate bKash payment owletly owes back (as owe records it)
	now := h.env.Clock.Now()
	r := PaymentRefund{ID: ids.New(), TenantID: tid, Reason: RefundClosedInvoice, Provider: payment.NameBkash, PaymentRef: "TRXDUP1",
		ProviderPaymentID: "TRDUP0001", AmountMinor: 149_000, Currency: "BDT", Status: RefundPending, CreatedAt: now, UpdatedAt: now}
	if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
		_, err := h.s.st.insertRefund(h.ctx, tx, r)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := h.s.executeRefund(ctx, tid, r.ID)
	if err != nil || got.Status != RefundManualRequired || got.ProviderRefundID != "" || !strings.Contains(got.Failure, "answer was lost") {
		t.Fatalf("a bKash refund whose answer was lost %+v %v", got, err)
	}
	if len(h.notices(tid, "refund_done")) != 0 {
		t.Fatal("the owner was told it was refunded")
	}
	// the refund job (and its retries) never send it again
	if again, err := h.s.executeRefund(h.ctx, tid, r.ID); err != nil || again.Status != RefundManualRequired {
		t.Fatalf("run again %+v %v", again, err)
	}
	h.runRefunds()
	if n := calls.Load(); n != 1 {
		t.Fatalf("the refund was sent to bKash %d times", n)
	}
}

// refundingProvider makes every refund it is sent (a fake provider: bKash or Stripe). The first call can end without
// its outcome recorded (crash: the process dies once the provider made the refund), or stay under way until release is
// closed (arrived is signalled once it started).
type refundingProvider struct {
	payment.Provider
	mu               sync.Mutex
	keys             []string // the idempotency key of every call
	crash            bool
	arrived, release chan struct{}
}

type processKilled struct{}

func (p *refundingProvider) Refund(_ context.Context, req payment.RefundRequest) (payment.Refund, error) {
	p.mu.Lock()
	p.keys = append(p.keys, req.IdempotencyKey)
	first, crash := len(p.keys) == 1, p.crash
	p.mu.Unlock()
	if first && p.arrived != nil {
		p.arrived <- struct{}{}
		<-p.release
	}
	if first && crash {
		panic(processKilled{}) // the refund is made; the process dies before its outcome is recorded
	}
	return payment.Refund{ID: "RFD" + req.IdempotencyKey[len(req.IdempotencyKey)-8:], PaymentID: req.PaymentID, Amount: req.Amount,
		Status: payment.RefundSucceeded}, nil
}

func (p *refundingProvider) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.keys...)
}

// owedRefund records a refund owletly owes on provider (as owe records it) and routes provider's refunds to fake.
func owedRefund(h *harness, provider, currency string, minor int64, fake *refundingProvider) PaymentRefund {
	h.t.Helper()
	tid := h.env.Tenant
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		p, err := hub(name, creds)
		if err != nil || name != provider {
			return p, err
		}
		fake.Provider = p
		return fake, nil
	}
	now := h.env.Clock.Now()
	r := PaymentRefund{ID: ids.New(), TenantID: tid, Reason: RefundClosedInvoice, Provider: provider, PaymentRef: "TRXDUP-" + provider,
		ProviderPaymentID: "PAYDUP-" + provider, AmountMinor: minor, Currency: currency, Status: RefundPending, CreatedAt: now, UpdatedAt: now}
	if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
		_, err := h.s.st.insertRefund(h.ctx, tx, r)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return r
}

// killedWhileRefunding runs the refund job's executeRefund until the process "dies" in the provider call.
func killedWhileRefunding(h *harness, id uuid.UUID) {
	h.t.Helper()
	defer func() {
		if _, ok := recover().(processKilled); !ok {
			h.t.Fatal("the process was not killed in the refund call")
		}
	}()
	_, _ = h.s.executeRefund(h.ctx, h.env.Tenant, id)
}

func (h *harness) sendingSince(id uuid.UUID) *time.Time {
	h.t.Helper()
	var since *time.Time
	if err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT sending_since FROM billing.payment_refunds WHERE id = $1`, id).Scan(&since)
	}); err != nil {
		h.t.Fatal(err)
	}
	return since
}

// BUG-1002 (review): the refund job could send one refund twice although bKash takes no idempotency key. A refund
// bKash made whose outcome was never recorded (the process killed before the write, or the write failing) stayed
// pending, and the job's retry sent it again; an operator's retry while the job's call was under way sent it a second
// time at once. Now the refund is claimed for one call: a second caller gets 409 refund_in_flight, and a claim left by
// a call that ended unrecorded hands a bKash refund to an operator (who looks in the bKash panel) once it is stale,
// while Stripe, which honours the key, gets it again.
func TestRefundJobNeverSendsOneRefundTwice(t *testing.T) {
	t.Run("bkash, killed before the outcome was recorded", func(t *testing.T) {
		h := newHarness(t)
		fake := &refundingProvider{crash: true}
		r := owedRefund(h, payment.NameBkash, "BDT", 149_000, fake)
		killedWhileRefunding(h, r.ID)
		if h.sendingSince(r.ID) == nil {
			t.Fatal("the call's claim was not recorded")
		}
		// the job's retry while the call may still be under way: no second call, the job comes back later
		payload, _ := json.Marshal(refundJob{TenantID: h.env.Tenant, RefundID: r.ID})
		if err := h.s.runRefundJob(h.ctx, jobs.Job{Kind: JobRefund, Payload: payload}); !apperr.HasCode(err, codeRefundInFlight) {
			t.Fatalf("a retry while the call may be under way: %v", err)
		}
		// once the claim is stale the refund waits for an operator; bKash is never called again
		h.env.Clock.Advance(refundInFlight + time.Minute)
		got, err := h.s.executeRefund(h.ctx, h.env.Tenant, r.ID)
		if err != nil || got.Status != RefundManualRequired || !strings.Contains(got.Failure, "answer was lost") || h.sendingSince(r.ID) != nil {
			t.Fatalf("a bKash refund whose outcome was never recorded %+v %v", got, err)
		}
		h.runRefunds()
		if n := len(fake.sent()); n != 1 {
			t.Fatalf("the refund was sent to bKash %d times", n)
		}
		// the operator finds it in the bKash panel and records it
		done, err := h.s.resolveRefund(h.ctx, h.env.Tenant, RefundResolution{RefundID: r.ID, Resolution: "refunded", Reference: "RFDPANEL1"}, "ops")
		if err != nil || done.Status != RefundDone || done.ProviderRefundID != "RFDPANEL1" || len(fake.sent()) != 1 {
			t.Fatalf("recorded from the panel %+v %v", done, err)
		}
	})

	t.Run("stripe, killed before the outcome was recorded", func(t *testing.T) {
		h := newHarness(t)
		fake := &refundingProvider{crash: true}
		r := owedRefund(h, payment.NameStripe, "USD", 20_000, fake)
		killedWhileRefunding(h, r.ID)
		if _, err := h.s.executeRefund(h.ctx, h.env.Tenant, r.ID); !apperr.HasCode(err, codeRefundInFlight) {
			t.Fatalf("a retry while the call may be under way: %v", err)
		}
		h.env.Clock.Advance(refundInFlight + time.Minute)
		got, err := h.s.executeRefund(h.ctx, h.env.Tenant, r.ID)
		keys := fake.sent()
		if err != nil || got.Status != RefundDone || len(keys) != 2 || keys[0] != keys[1] || h.sendingSince(r.ID) != nil {
			t.Fatalf("Stripe gets it again with the same key %+v %v %v", got, err, keys)
		}
	})

	t.Run("an operator's retry while the job's call is under way", func(t *testing.T) {
		h := newHarness(t)
		fake := &refundingProvider{arrived: make(chan struct{}), release: make(chan struct{})}
		r := owedRefund(h, payment.NameBkash, "BDT", 149_000, fake)
		type result struct {
			r   PaymentRefund
			err error
		}
		done := make(chan result, 1)
		go func() {
			got, err := h.s.executeRefund(h.ctx, h.env.Tenant, r.ID) // the refund job
			done <- result{got, err}
		}()
		select {
		case <-fake.arrived:
		case <-time.After(10 * time.Second):
			t.Fatal("the refund never reached bKash")
		}
		_, err := h.s.resolveRefund(h.ctx, h.env.Tenant, RefundResolution{RefundID: r.ID, Resolution: "retry"}, "ops")
		close(fake.release)
		res := <-done
		if !apperr.HasCode(err, codeRefundInFlight) {
			t.Fatalf("an operator's retry while the job's call is under way: %v", err)
		}
		if res.err != nil || res.r.Status != RefundDone || len(fake.sent()) != 1 || h.sendingSince(r.ID) != nil {
			t.Fatalf("the job's call %+v %v; %d calls", res.r, res.err, len(fake.sent()))
		}
		// an operator's retry of a refund the job settled meanwhile is refused, never sent again
		if _, err := h.s.resolveRefund(h.ctx, h.env.Tenant, RefundResolution{RefundID: r.ID, Resolution: "retry"}, "ops"); !apperr.HasCode(err, "refund_settled") ||
			len(fake.sent()) != 1 {
			t.Fatalf("a retry of a refunded refund: %v", err)
		}
	})
}
