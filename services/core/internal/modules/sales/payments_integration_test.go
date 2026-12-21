package sales_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakePayments embeds the port and implements what sales calls (AttemptsFor, GetAttempt, Refund).
type fakePayments struct {
	contracts.Payments
	mu       sync.Mutex
	attempts map[uuid.UUID]*contracts.PaymentAttempt
	refunds  []contracts.PaymentRefund
	failNext error // returned (once) by the next Refund, after optionally applying it
	applyAnd bool  // with failNext: the refund happened at the provider before the error
}

func newFakePayments() *fakePayments {
	return &fakePayments{attempts: map[uuid.UUID]*contracts.PaymentAttempt{}}
}

func (f *fakePayments) add(orderID uuid.UUID, amount int64, at time.Time) contracts.PaymentAttempt {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &contracts.PaymentAttempt{ID: uuid.New(), Status: contracts.PaymentCaptured, Provider: "bkash", Purpose: contracts.PaymentPurposeOrderPrepayment,
		RefType: "sales.order", RefID: orderID, Amount: money.BDT(amount), AmountCaptured: money.BDT(amount), AmountRefunded: money.BDT(0),
		CreatedAt: at, Number: len(f.attempts) + 1}
	f.attempts[a.ID] = a
	return *a
}

func (f *fakePayments) AttemptsFor(_ context.Context, _ uuid.UUID, refType string, refID uuid.UUID) ([]contracts.PaymentAttempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.PaymentAttempt
	for _, a := range f.attempts {
		if a.RefType == refType && a.RefID == refID {
			out = append(out, *a)
		}
	}
	// newest first
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.After(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func (f *fakePayments) GetAttempt(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.PaymentAttempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.attempts[id]
	if !ok {
		return contracts.PaymentAttempt{}, contracts.ErrPaymentAttemptNotFound
	}
	return *a, nil
}

func (f *fakePayments) Refund(_ context.Context, _ uuid.UUID, id uuid.UUID, amount money.Amount, reason string) (contracts.PaymentRefund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.attempts[id]
	if a.AmountRefunded.Minor+amount.Minor > a.AmountCaptured.Minor {
		return contracts.PaymentRefund{}, contracts.ErrRefundExceedsCaptured
	}
	apply := func() contracts.PaymentRefund {
		a.AmountRefunded = money.BDT(a.AmountRefunded.Minor + amount.Minor)
		r := contracts.PaymentRefund{ID: uuid.New(), AttemptID: id, Amount: amount, Status: contracts.PaymentRefundSucceeded, Reason: reason}
		f.refunds = append(f.refunds, r)
		return r
	}
	if err := f.failNext; err != nil {
		f.failNext = nil
		if f.applyAnd {
			apply()
		}
		return contracts.PaymentRefund{}, err
	}
	return apply(), nil
}

func (f *fakePayments) refunded() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, r := range f.refunds {
		n += r.Amount.Minor
	}
	return n
}

func paymentEvent(o sales.Order, attemptID uuid.UUID, purpose string, amount int64) contracts.PaymentEvent {
	return contracts.PaymentEvent{AttemptID: attemptID, Number: 1, Purpose: purpose, RefType: "sales.order", RefID: o.ID, Provider: "bkash",
		Mode: contracts.PaymentModeSimulator, Status: contracts.PaymentCaptured, Amount: money.BDT(amount), AmountCaptured: money.BDT(amount),
		AmountRefunded: money.BDT(0)}
}

// Captures, refunds and lost chargebacks of online payments are recorded once on the order; books' echo of the
// same money (source_module payments) is ignored; Orders.RecordPayment and the consumer share the dedupe key.
func TestOnlinePaymentsAreRecordedOnTheOrder(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, err := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	b := orderBody(ln(h.panjabi.ID, "1")) // draft, ৳2,500 + ৳70 delivery
	b["payment_method"] = "bkash"
	o := h.create(t, b)
	total := o.TotalMinor
	attempt := uuid.New()

	// checkout records the capture itself (before confirming), then the consumer sees the same event: once
	snap, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "payments:" + attempt.String(),
		Kind: contracts.OrderPaymentPrepaid, Method: "bkash", Reference: attempt.String(), Amount: money.BDT(total)})
	if err != nil || !snap.IsPrepaid() || snap.Totals.Due.Minor != 0 || snap.PaymentMethod != "prepaid" {
		t.Fatalf("record payment: %+v %v", snap.Totals, err)
	}
	now := h.env.Clock.Now()
	h.publishAt(t, contracts.EventPaymentCaptured, now, paymentEvent(o, attempt, contracts.PaymentPurposeOrderPrepayment, total))
	// books' echo of the capture: ignored
	h.publishAt(t, "books.payment.recorded", now, map[string]any{"payment_id": uuid.New(), "method": "bkash", "amount_minor": total,
		"currency": "BDT", "order_id": o.ID, "external_ref": attempt.String(), "source_module": "payments"})
	h.env.Drain(t)
	got := h.get(t, o.ID)
	if got.PaidMinor != total || got.DueMinor != 0 || got.PaymentMethod != "prepaid" {
		t.Fatalf("after capture event: paid %d due %d method %s", got.PaidMinor, got.DueMinor, got.PaymentMethod)
	}
	// a capture of another order's attempt, a non-order ref and another purpose are ignored
	other := paymentEvent(o, uuid.New(), "invoice", 1000)
	h.publishAt(t, contracts.EventPaymentCaptured, now, other)
	nonOrder := paymentEvent(o, uuid.New(), contracts.PaymentPurposeOrderPrepayment, 1000)
	nonOrder.RefType = "checkout.session"
	h.publishAt(t, contracts.EventPaymentCaptured, now, nonOrder)
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.PaidMinor != total {
		t.Fatalf("foreign events changed paid: %d", got.PaidMinor)
	}

	// a partial refund lowers paid; replays do not
	ref := paymentEvent(o, attempt, contracts.PaymentPurposeOrderPrepayment, total)
	ref.Status, ref.AmountRefunded = contracts.PaymentPartiallyRefunded, money.BDT(50000)
	ref.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: attempt, Amount: money.BDT(50000), Status: contracts.PaymentRefundSucceeded}
	h.publishAt(t, contracts.EventPaymentRefunded, now, ref)
	h.publishAt(t, contracts.EventPaymentRefunded, now, ref)
	h.env.Drain(t)
	got = h.get(t, o.ID)
	if got.PaidMinor != total-50000 || got.DueMinor != 50000 || got.PaymentMethod != "partial" {
		t.Fatalf("after refund: paid %d due %d method %s", got.PaidMinor, got.DueMinor, got.PaymentMethod)
	}
	// a lost chargeback takes the money back; a won one changes nothing
	won := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: attempt, Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order",
		RefID: o.ID, Provider: "bkash", Status: "won", Outcome: "won", Amount: money.BDT(10000)}
	h.publishAt(t, contracts.EventDisputeClosed, now, won)
	lost := won
	lost.DisputeID, lost.Status, lost.Outcome = uuid.New(), "lost", "lost"
	h.publishAt(t, contracts.EventDisputeClosed, now, lost)
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.PaidMinor != total-60000 {
		t.Fatalf("after disputes: paid %d", got.PaidMinor)
	}

	// RecordPayment validation and currency
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{Kind: "gift", Amount: money.BDT(1)}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("invalid payment: %v", err)
	}
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "x:1", Kind: "payment", Amount: money.New(100, "USD")}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, uuid.New(), contracts.OrderPayment{DedupeKey: "x:2", Kind: "payment", Amount: money.BDT(1)}); !apperr.IsNotFound(err) {
		t.Fatalf("unknown order: %v", err)
	}
}

// Orders.SetPaymentMethod switches a draft to cash on delivery (online fallback) and refuses confirmed orders.
func TestSetPaymentMethodOnDrafts(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	b := orderBody(ln(h.panjabi.ID, "1"))
	b["payment_method"] = "stripe"
	o := h.create(t, b)
	if o.PaymentMethod != "prepaid" || o.PaymentProvider != "stripe" {
		t.Fatalf("created %s/%s", o.PaymentMethod, o.PaymentProvider)
	}
	snap, err := orders.SetPaymentMethod(ctx, h.env.Tenant, o.ID, "cod", "customer chose cash on delivery")
	if err != nil || snap.PaymentMethod != "cod" {
		t.Fatalf("set cod: %+v %v", snap.PaymentMethod, err)
	}
	if got := h.get(t, o.ID); got.PaymentProvider != "" {
		t.Fatalf("provider kept: %q", got.PaymentProvider)
	}
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusPendingVerification, nil), 200)
	if _, err := orders.SetPaymentMethod(ctx, h.env.Tenant, o.ID, "bkash", ""); !apperr.HasCode(err, "order_not_draft") {
		t.Fatalf("confirmed order: %v", err)
	}
}

// due_minor is what is still to collect: 0 for refused, returned and cancelled orders (the E2E saw refused orders
// owing their total) and for delivered COD orders; refund_due_minor is the money held for an order closed without
// delivery. The snapshot and the events agree, and a refused order is never "prepaid".
func TestDueAndRefundDueFollowTheOutcome(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)

	walk := func(prepaid int64, steps ...contracts.OrderStatus) sales.Order {
		b := submitted(orderBody(ln(h.panjabi.ID, "1")))
		if prepaid > 0 {
			b["prepaid_minor"], b["payment_method"] = prepaid, "bkash"
		}
		o := h.create(t, b)
		for _, st := range steps {
			testkit.Status(t, h.transition(t, o.ID, st, nil), 200)
		}
		return h.get(t, o.ID)
	}
	open := walk(0)
	if open.DueMinor != open.TotalMinor || open.RefundDueMinor != 0 {
		t.Fatalf("open: due %d refund %d", open.DueMinor, open.RefundDueMinor)
	}
	refused := walk(0, contracts.StatusDispatched, contracts.StatusRefused)
	if refused.DueMinor != 0 || refused.RefundDueMinor != 0 {
		t.Fatalf("refused COD: due %d refund %d", refused.DueMinor, refused.RefundDueMinor)
	}
	snap, _ := orders.GetOrder(ctx, h.env.Tenant, refused.ID)
	if snap.Totals.Due.Minor != 0 || snap.IsPrepaid() {
		t.Fatalf("refused snapshot: due %d prepaid %v", snap.Totals.Due.Minor, snap.IsPrepaid())
	}
	for _, ev := range h.events(t, refused.ID.String()) {
		if ev.Type == "sales.order.refused" && ev.Data["due_minor"].(float64) != 0 {
			t.Fatalf("refused event due_minor = %v", ev.Data["due_minor"])
		}
	}
	advRefused := walk(13000, contracts.StatusDispatched, contracts.StatusReturned)
	if advRefused.DueMinor != 0 || advRefused.RefundDueMinor != 13000 || advRefused.PaidMinor != 13000 {
		t.Fatalf("returned with advance: due %d refund %d paid %d", advRefused.DueMinor, advRefused.RefundDueMinor, advRefused.PaidMinor)
	}
	delivered := walk(13000, contracts.StatusDispatched, contracts.StatusDelivered)
	if delivered.DueMinor != 0 || delivered.RefundDueMinor != 0 || delivered.CODCollectedMinor != delivered.TotalMinor-13000 {
		t.Fatalf("delivered: due %d refund %d cod %d", delivered.DueMinor, delivered.RefundDueMinor, delivered.CODCollectedMinor)
	}
	if s, _ := orders.GetOrder(ctx, h.env.Tenant, delivered.ID); s.IsPrepaid() || s.Totals.Due.Minor != 0 {
		t.Fatalf("a delivered COD order is not prepaid (due %d)", s.Totals.Due.Minor)
	}
	// books records the courier's COD collection as a payment of the order: paid = total, still nothing due or owed back
	h.publishAt(t, "books.payment.recorded", h.env.Clock.Now(), map[string]any{"payment_id": uuid.New(), "method": "cod_courier",
		"amount_minor": delivered.TotalMinor - 13000, "currency": "BDT", "order_id": delivered.ID, "external_ref": "steadfast:SF-1"})
	h.env.Drain(t)
	if got := h.get(t, delivered.ID); got.PaidMinor != got.TotalMinor || got.DueMinor != 0 || got.RefundDueMinor != 0 {
		t.Fatalf("delivered after books' COD payment: paid %d due %d refund %d", got.PaidMinor, got.DueMinor, got.RefundDueMinor)
	}
	cancelled := walk(13000, contracts.StatusCancelled)
	if cancelled.DueMinor != 0 || cancelled.RefundDueMinor != 13000 {
		t.Fatalf("cancelled: due %d refund %d", cancelled.DueMinor, cancelled.RefundDueMinor)
	}
	full := walk(0)
	_, err := orders.RecordPayment(ctx, h.env.Tenant, full.ID, contracts.OrderPayment{DedupeKey: "payments:" + uuid.NewString(),
		Kind: contracts.OrderPaymentPrepaid, Method: "bkash", Amount: money.BDT(full.TotalMinor + 5000)})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, full.ID); got.DueMinor != 0 || got.RefundDueMinor != 5000 {
		t.Fatalf("overpaid: due %d refund %d", got.DueMinor, got.RefundDueMinor)
	}
}

// A refunded return of an order paid online is paid back through contracts.Payments (newest attempt first, at most
// what is held online), exactly once across retries — including a retry after payments did the refund but the
// answer was lost.
func TestReturnRefundGoesBackThroughPayments(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	pay := newFakePayments()
	ports.Replace[contracts.Payments](h.env.Deps.Ports, pay)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)

	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "2")))) // ৳5,000 + ৳70
	now := h.env.Clock.Now()
	a1 := pay.add(o.ID, 300000, now.Add(-time.Hour))
	a2 := pay.add(o.ID, o.TotalMinor-300000, now)
	for _, a := range []contracts.PaymentAttempt{a1, a2} {
		if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "payments:" + a.ID.String(),
			Kind: contracts.OrderPaymentPrepaid, Method: "bkash", Amount: a.AmountCaptured}); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
	rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "refund_minor": 300000})
	testkit.Status(t, rec, 201)
	ret := testkit.JSON[sales.Return](t, rec)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/receive", "sales", map[string]any{}), 200)

	// the provider refunds the first ask (newest attempt) but the answer is lost: the run moves on to the older
	// attempt for the rest, then fails so the job retries; the retry must not refund the newest attempt again
	pay.failNext, pay.applyAnd = apperr.Unavailable("provider_down", "timeout"), true
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/refund", "sales", map[string]any{}), 200)
	h.env.RunJobs(t, sales.JobRefundOnline)
	if pay.refunded() != 300000 {
		t.Fatalf("first run refunded %d, want 300000", pay.refunded())
	}
	testkit.Clock(h.env.Deps).Advance(10 * time.Minute)
	h.env.RunJobs(t, sales.JobRefundOnline)
	testkit.Clock(h.env.Deps).Advance(time.Hour)
	h.env.RunJobs(t, sales.JobRefundOnline)
	if pay.refunded() != 300000 {
		t.Fatalf("refunded %d through payments, want 300000 exactly", pay.refunded())
	}
	// the second refund came from the older attempt, the rest of the newer one was untouched
	got1, _ := pay.GetAttempt(ctx, h.env.Tenant, a1.ID)
	got2, _ := pay.GetAttempt(ctx, h.env.Tenant, a2.ID)
	if got2.AmountRefunded.Minor != a2.AmountCaptured.Minor || got1.AmountRefunded.Minor != 300000-a2.AmountCaptured.Minor {
		t.Fatalf("refund split: a1 %d a2 %d", got1.AmountRefunded.Minor, got2.AmountRefunded.Minor)
	}

	// a COD order's return has nothing online: no job
	cod := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	testkit.Status(t, h.transition(t, cod.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, cod.ID, contracts.StatusDelivered, nil), 200)
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": cod.ID, "refund_minor": 1000})
	testkit.Status(t, rec, 201)
	r2 := testkit.JSON[sales.Return](t, rec)
	testkit.Status(t, h.do(t, "POST", "/returns/"+r2.ID.String()+"/receive", "sales", map[string]any{}), 200)
	testkit.Status(t, h.do(t, "POST", "/returns/"+r2.ID.String()+"/refund", "sales", map[string]any{}), 200)
	if n := h.env.RunJobs(t, sales.JobRefundOnline); n != 0 {
		t.Fatalf("COD return ran %d online refund jobs", n)
	}
	if pay.refunded() != 300000 {
		t.Fatalf("COD return refunded online: %d", pay.refunded())
	}
}
