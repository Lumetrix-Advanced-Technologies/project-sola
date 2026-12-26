package billing

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Adversarial review (payments phase): the real bKash adapter reports an approved-but-not-executed payment as
// requires_action (bKash's query answers transactionStatus "Initiated" until execute; wallet.bkashStatus maps
// "authorized" to initiated too), never as authorised. Only the simulator answered authorised, so billing's
// "execute when the pull says authorised" never executed a real bKash payment: Bangladeshi invoices stayed open
// (and bKash reverses un-executed payments) although the merchant had approved the payment.

// bkashLike makes the bKash simulator answer pulls the way the real adapter does.
type bkashLike struct{ payment.Provider }

func (b bkashLike) Retrieve(ctx context.Context, id string) (payment.Attempt, error) {
	a, err := b.Provider.Retrieve(ctx, id)
	if err == nil && a.Status == payment.StatusAuthorised {
		a.Status = payment.StatusRequiresAction // "Initiated": approved by the payer, not executed yet
	}
	return a, err
}

func (h *harness) realisticBkash() {
	inner := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		p, err := inner(name, creds)
		if err != nil || name != payment.NameBkash {
			return p, err
		}
		return bkashLike{p}, nil
	}
}

func TestReviewApprovedBkashInvoiceIsExecutedOnTheCallbackHint(t *testing.T) {
	h := newHarness(t)
	h.realisticBkash()
	owner := h.token(h.env.Tenant)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)

	inv, err := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID)
	must.NoErr(t, err)
	if inv.Status != InvoicePaid {
		t.Fatalf("an approved bKash payment must be executed and the invoice paid; invoice is %s", inv.Status)
	}
	if s := h.sub(h.env.Tenant); s.Status != StatusActive || s.PlanCode != "closer" {
		t.Fatalf("subscription %+v", s)
	}
}

func TestReviewApprovedBkashInvoiceIsExecutedOnThePayersReturn(t *testing.T) {
	h := newHarness(t)
	h.realisticBkash()
	// the hint webhook never arrives: only the payer's browser comes back with ?paymentID=&status=success
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return nil })
	owner := h.token(h.env.Tenant)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	ss := h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if !strings.Contains(ss.RedirectURL, "status=success") {
		t.Fatalf("redirect %s", ss.RedirectURL)
	}
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != resultPaid {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	if inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID); inv.Status != InvoicePaid {
		t.Fatalf("invoice %s", inv.Status)
	}
}

func TestReviewForgedSuccessOnAnUnapprovedBkashPaymentChangesNothing(t *testing.T) {
	h := newHarness(t)
	h.realisticBkash()
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return nil })
	owner := h.token(h.env.Tenant)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID)
	// the payer never approved; a "status=success" on the return link (unsigned, D-057) is only a hint: bKash
	// refuses the execute, the pull still says open, nothing is recorded as paid or failed
	retURL := h.s.returnURL(h.s.mustSettings(t), h.env.Tenant, targetInvoice, inv.ID, "")
	ret := h.do("GET", strings.TrimPrefix(retURL, "http://localhost:8080")+"?paymentID="+inv.PaymentAttemptID+"&status=success", "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != resultPending {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	if inv, _ := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID); inv.Status != InvoiceOpen {
		t.Fatalf("invoice %s", inv.Status)
	}
	if n := count(h.events(h.env.Tenant), EventPaymentFailed); n != 0 {
		t.Fatalf("a refused execute of an unapproved payment is not a payment failure (%d)", n)
	}
	// the payer approves afterwards: the payment completes normally
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	ret = h.do("GET", strings.TrimPrefix(retURL, "http://localhost:8080")+"?paymentID="+inv.PaymentAttemptID+"&status=success", "", nil)
	if queryParam(t, ret.Header().Get("Location"), "result") != resultPaid {
		t.Fatalf("return after approval %s", ret.Header().Get("Location"))
	}
}

func (s *service) mustSettings(t *testing.T) Settings {
	t.Helper()
	cfg, err := s.settings(context.Background())
	must.NoErr(t, err)
	return cfg
}

// A payment captured for an invoice that was closed meanwhile (voided because the owner picked another plan in
// a second tab, or paid by a concurrent attempt) was dropped silently by applyInvoicePaid: the money sat in the
// team's bKash account with no trace in billing. It must at least be recorded on the invoice and surfaced.
type voidingCapture struct {
	payment.Provider
	before func()
}

func (v voidingCapture) Capture(ctx context.Context, req payment.CaptureRequest) (payment.Attempt, error) {
	if v.before != nil {
		v.before()
	}
	return v.Provider.Capture(ctx, req)
}

func TestReviewACaptureForAVoidedInvoiceIsRecordedNotDropped(t *testing.T) {
	h := newHarness(t)
	owner := h.token(h.env.Tenant)
	var once bool
	inner := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		p, err := inner(name, creds)
		if err != nil || name != payment.NameBkash {
			return p, err
		}
		return voidingCapture{Provider: p, before: func() {
			if once {
				return
			}
			once = true
			// the owner switches to another plan while the first payment is being executed
			if _, err := h.s.choosePlan(context.Background(), h.env.Tenant, "growth", ""); err != nil {
				t.Errorf("second checkout: %v", err)
			}
		}}, nil
	}
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)

	inv, err := h.s.readInvoice(h.ctx, h.env.Tenant, res.Invoice.ID)
	must.NoErr(t, err)
	if inv.Status != InvoiceVoid || !strings.HasPrefix(inv.PaymentRef, "simch") {
		t.Fatalf("the captured payment of a voided invoice must be recorded on it: status %s payment_ref %q", inv.Status, inv.PaymentRef)
	}
	var notes, audits int
	_ = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM billing.notifications WHERE kind = 'payment_unapplied' AND invoice_id = $1`, inv.ID).Scan(&notes); err != nil {
			return err
		}
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action = 'billing.payment.unapplied'`).Scan(&audits)
	})
	if notes != 1 || audits != 1 {
		t.Fatalf("an unapplied payment must be surfaced: notifications %d audit %d", notes, audits)
	}
	// the plan the owner switched to is untouched by the stray payment
	if s := h.sub(h.env.Tenant); s.Status != StatusTrialing {
		t.Fatalf("subscription %+v", s)
	}
}
