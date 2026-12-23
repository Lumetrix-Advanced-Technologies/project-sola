package payment

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

const testSecret = "dev-only-insecure-link-secret-change-me-000"

// checkoutSimRoute is the token shape the checkout app serves at /pay/sim/<token> (apps/checkout/src/lib/route.ts:
// [A-Za-z0-9_-][A-Za-z0-9_.-]{3,2047}; Go's regexp caps repeat counts at 1000, so the length is checked apart).
var checkoutSimRoute = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{3,}$`)

// hook captures deliveries the way an owner's /hooks/<owner>/simulator handler receives them.
type hook struct {
	mu    sync.Mutex
	got   []Event
	owner []string
	fail  error
	sim   *Simulator
}

func (h *hook) deliver(_ context.Context, owner string, body []byte, hdr http.Header) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fail != nil {
		return h.fail
	}
	ev, err := h.sim.ParseWebhook(WebhookInput{Body: body, Header: hdr}) // the owner verifies before parsing
	if err != nil {
		return err
	}
	h.got = append(h.got, ev)
	h.owner = append(h.owner, owner)
	return nil
}

func (h *hook) types() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, e := range h.got {
		out = append(out, e.Type)
	}
	return out
}

func (h *hook) last() Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.got[len(h.got)-1]
}

func newSim(t *testing.T, name string) (*Simulator, *hook, *clock.Fixed) {
	t.Helper()
	clk := clock.NewFixed(time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC))
	h := &hook{}
	s := NewSimulator(ikit.Config{Name: name, Clock: clk, WebhookSecret: testSecret}, SimOptions{PublicBaseURL: "https://pay.owletly.test/", Deliver: h.deliver})
	h.sim = s
	return s, h, clk
}

func payReq(t *testing.T, ref string, minor int64, cur string) PaymentRequest {
	return PaymentRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, ref, 1, ""), TenantID: tenantA, Owner: OwnerPayments,
		Purpose: PurposeOrderPrepayment, Reference: ref, Amount: money.New(minor, cur), Description: "Order " + ref,
		Payer: Payer{Name: "Rahim", Phone: "+8801712345678"}, ReturnURL: "https://shop.test/return?cs={CHECKOUT_SESSION_ID}",
		CancelURL: "https://shop.test/cancel"}
}

func tokenOf(t *testing.T, a Attempt) string {
	t.Helper()
	i := strings.Index(a.NextAction.URL, SimPagePath)
	if a.NextAction.Type != NextActionRedirect || i < 0 {
		t.Fatalf("next action %+v", a.NextAction)
	}
	return a.NextAction.URL[i+len(SimPagePath):]
}

func TestSimulatorPaymentApprove(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameStripe)
	req := payReq(t, "order-1", 125000, "usd")
	a, err := s.CreatePayment(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusRequiresAction || a.Amount != money.New(125000, "USD") || a.Mode != ModeSimulator || a.Reference != "order-1" ||
		!strings.HasPrefix(a.NextAction.URL, "https://pay.owletly.test/pay/sim/sim_") || a.Metadata[MetaTenant] != tenantA.String() || a.ExpiresAt == nil {
		t.Fatalf("attempt %+v", a)
	}
	// idempotent create; a different request under the same key is a conflict
	if again, err := s.CreatePayment(ctx, req); err != nil || again.ID != a.ID || len(s.Attempts()) != 1 {
		t.Fatalf("idempotency: %v %v", again.ID, err)
	}
	other := req
	other.Amount = money.New(1, "USD")
	if _, err := s.CreatePayment(ctx, other); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflict: %v", err)
	}

	tok := tokenOf(t, a)
	info, err := ParseSimToken(testSecret, tok)
	if err != nil || info.Provider != NameStripe || info.Owner != OwnerPayments || info.TenantID != tenantA || info.ID != a.ID || info.Kind != SimKindPayment {
		t.Fatalf("token info %+v %v", info, err)
	}
	if _, err := ParseSimToken("another-secret", tok); !apperr.IsNotFound(err) {
		t.Fatal("token verified with the wrong secret")
	}
	if _, err := ParseSimToken(testSecret, tok[:len(tok)-2]+"AA"); !apperr.IsNotFound(err) {
		t.Fatal("tampered token accepted")
	}
	view, err := s.Session(tok)
	if err != nil || !view.Test || view.Status != StatusRequiresAction || view.Amount.Minor != 125000 || view.RedirectURL != "" || view.Description != "Order order-1" {
		t.Fatalf("session %+v %v", view, err)
	}

	done, err := s.Complete(ctx, tok, OutcomeApprove)
	if err != nil || done.Status != StatusCaptured || done.RedirectURL != "https://shop.test/return?cs="+a.ID {
		t.Fatalf("complete %+v %v", done, err)
	}
	got, _ := s.Retrieve(ctx, a.ID)
	if got.Status != StatusCaptured || got.AmountCaptured.Minor != 125000 || got.PaymentMethod == nil || got.PaymentMethod.Last4 != "4242" ||
		got.Fee == nil || got.Fee.Minor != 125000*290/10000+30 || got.CapturedAt == nil || got.ChargeID == "" {
		t.Fatalf("retrieved %+v", got)
	}
	if ts := h.types(); len(ts) != 1 || ts[0] != EventPaymentSucceeded {
		t.Fatalf("events %v", ts)
	}
	ev := h.last()
	if !ev.Verified || ev.NextStep != "" || ev.AttemptID != a.ID || ev.TenantID != tenantA || ev.Owner != OwnerPayments || ev.Amount.Minor != 125000 ||
		ev.Reference != "order-1" || ev.ID == "" || h.owner[0] != OwnerPayments {
		t.Fatalf("event %+v", ev)
	}
	// completing again changes nothing and sends nothing
	if again, err := s.Complete(ctx, tok, OutcomeDecline); err != nil || again.Status != StatusCaptured || len(h.types()) != 1 {
		t.Fatalf("second complete: %+v %v", again, err)
	}
	if _, err := s.Complete(ctx, tok, "maybe"); err == nil {
		t.Fatal("unknown outcome accepted")
	}
}

func TestSimulatorDeclineCancelExpire(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, ikit.SimulatorName)
	a1, _ := s.CreatePayment(ctx, payReq(t, "d1", 5000, "BDT"))
	a2, _ := s.CreatePayment(ctx, payReq(t, "d2", 5000, "BDT"))
	r3 := payReq(t, "d3", 5000, "BDT")
	r3.ExpiresAt = clk.Now().Add(30 * time.Minute)
	a3, _ := s.CreatePayment(ctx, r3)

	v1, _ := s.Complete(ctx, tokenOf(t, a1), OutcomeDecline)
	v2, _ := s.Complete(ctx, tokenOf(t, a2), OutcomeCancel)
	if v1.Status != StatusFailed || v2.Status != StatusFailed || v1.RedirectURL != "https://shop.test/cancel" {
		t.Fatalf("views %+v %+v", v1, v2)
	}
	g1, _ := s.Retrieve(ctx, a1.ID)
	g2, _ := s.Retrieve(ctx, a2.ID)
	if g1.FailureCode != "card_declined" || g2.FailureCode != "customer_cancelled" {
		t.Fatalf("failure codes %q %q", g1.FailureCode, g2.FailureCode)
	}
	clk.Advance(31 * time.Minute)
	v3, _ := s.Complete(ctx, tokenOf(t, a3), OutcomeApprove)
	if v3.Status != StatusExpired {
		t.Fatalf("approve after expiry: %+v", v3)
	}
	if ts := h.types(); strings.Join(ts, ",") != "payment.failed,payment.failed,payment.expired" {
		t.Fatalf("events %v", ts)
	}
	// ExpireDue sweeps the rest
	a4, _ := s.CreatePayment(ctx, payReq(t, "d4", 5000, "BDT"))
	clk.Advance(25 * time.Hour)
	if n := s.ExpireDue(ctx); n != 1 {
		t.Fatalf("ExpireDue = %d", n)
	}
	if g, _ := s.Retrieve(ctx, a4.ID); g.Status != StatusExpired {
		t.Fatalf("a4 %s", g.Status)
	}
}

func TestSimulatorAuthCaptureVoidRefundDisputePayout(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameStripe)
	r := payReq(t, "m1", 10000, "AUD")
	r.CaptureMethod = CaptureManual
	a, _ := s.CreatePayment(ctx, r)
	_, _ = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if g, _ := s.Retrieve(ctx, a.ID); g.Status != StatusAuthorised {
		t.Fatalf("manual: %s", g.Status)
	}
	if _, err := s.Capture(ctx, CaptureRequest{ID: a.ID}); err == nil {
		t.Fatal("capture without idempotency key")
	}
	part := money.New(8000, "AUD")
	c, err := s.Capture(ctx, CaptureRequest{ID: a.ID, Amount: &part, IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "capture")})
	if err != nil || c.Status != StatusCaptured || c.AmountCaptured.Minor != 8000 {
		t.Fatalf("partial capture %+v %v", c, err)
	}
	if again, err := s.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "capture")}); err != nil || again.AmountCaptured.Minor != 8000 {
		t.Fatalf("capture is idempotent: %+v %v", again, err)
	}

	// void: an authorisation is voided, an open session expires, a capture cannot be voided
	r2 := payReq(t, "m2", 3000, "AUD")
	r2.CaptureMethod = CaptureManual
	a2, _ := s.CreatePayment(ctx, r2)
	_, _ = s.Complete(ctx, tokenOf(t, a2), OutcomeApprove)
	if v, err := s.Void(ctx, VoidRequest{ID: a2.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "m2", 1, "void")}); err != nil || v.Status != StatusVoided {
		t.Fatalf("void %+v %v", v, err)
	}
	a3, _ := s.CreatePayment(ctx, payReq(t, "m3", 3000, "AUD"))
	if v, _ := s.Void(ctx, VoidRequest{ID: a3.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "m3", 1, "void")}); v.Status != StatusExpired {
		t.Fatalf("void open session: %s", v.Status)
	}
	if _, err := s.Void(ctx, VoidRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "void")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("void captured: %v", err)
	}

	// refunds: partial, idempotent, bounded, full
	rk := key(t, PurposeOrderPrepayment, "m1", 1, "refund-1")
	ref, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(3000, "AUD"), Reason: "size", IdempotencyKey: rk})
	if err != nil || ref.Status != RefundSucceeded {
		t.Fatalf("refund %+v %v", ref, err)
	}
	if again, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(3000, "AUD"), IdempotencyKey: rk}); err != nil || again.ID != ref.ID || len(s.Refunds()) != 1 {
		t.Fatalf("refund idempotency %+v %v", again, err)
	}
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(2999, "AUD"), IdempotencyKey: rk}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("refund key reuse: %v", err)
	}
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(5001, "AUD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "refund-2")}); err == nil {
		t.Fatal("refund beyond captured accepted")
	}
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(100, "USD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "refund-3")}); err == nil {
		t.Fatal("refund in another currency accepted")
	}
	if g, _ := s.Retrieve(ctx, a.ID); g.Status != StatusPartiallyRefunded || g.AmountRefunded.Minor != 3000 {
		t.Fatalf("after partial refund %+v", g)
	}
	if ev := h.last(); ev.Type != EventPaymentRefunded || ev.Amount.Minor != 3000 || ev.RefundID != ref.ID {
		t.Fatalf("refund event %+v", ev)
	}

	// dispute lost → refunded
	if d, err := s.Dispute(ctx, a.ID); err != nil || d.Status != StatusDisputed || h.last().Type != EventDisputeOpened || h.last().Amount.Minor != 5000 {
		t.Fatalf("dispute %+v %v", d, err)
	}
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(1, "AUD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "m1", 1, "refund-4")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("refund while disputed: %v", err)
	}
	if d, _ := s.ResolveDispute(ctx, a.ID, true); d.Status != StatusPartiallyRefunded || h.last().Status != "won" {
		t.Fatalf("dispute won: %s", d.Status)
	}

	// payout: captured 8000 − refunded 3000 − fee(8000)
	sts, err := s.Payout(ctx, tenantA)
	if err != nil || len(sts) != 1 {
		t.Fatalf("payout %v %v", sts, err)
	}
	st := sts[0]
	fee := int64(8000*290/10000 + 30)
	if st.Gross.Minor != 5000 || st.Fees.Minor != fee || st.Net.Minor != 5000-fee || st.Net.Currency != "AUD" || len(st.Lines) != 2 {
		t.Fatalf("settlement %+v", st)
	}
	if ev := h.last(); ev.Type != EventPayoutPaid || ev.PayoutID != st.ID || ev.Amount.Minor != st.Net.Minor {
		t.Fatalf("payout event %+v", ev)
	}
	if again, _ := s.Payout(ctx, tenantA); len(again) != 0 {
		t.Fatal("a second payout re-settled the same money")
	}
	list, err := s.ListSettlements(ctx, SettlementQuery{TenantID: tenantA})
	if err != nil || len(list) != 1 || list[0].ID != st.ID {
		t.Fatalf("list %v %v", list, err)
	}
	if list, _ := s.ListSettlements(ctx, SettlementQuery{TenantID: tenantA, From: st.CreatedAt.Add(time.Second)}); len(list) != 0 {
		t.Fatal("date filter")
	}
}

func TestSimulatorBkashMimicsBkash(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameBkash)
	caps := s.Capabilities()
	if caps.AuthCapture || caps.Recurring || caps.SignedWebhooks || !caps.ConfirmRequired || caps.Settlements {
		t.Fatalf("bkash sim caps %+v", caps)
	}
	if _, err := s.CreatePayment(ctx, payReq(t, "u1", 100, "USD")); !errors.Is(err, ErrCurrencyUnsupported) {
		t.Fatalf("USD on bkash: %v", err)
	}
	req := payReq(t, "b1", 49900, "BDT")
	req.ReturnURL = "https://core.test/hooks/payments/bkash/callback?attempt=b1"
	a, err := s.CreatePayment(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if v.Status != StatusAuthorised {
		t.Fatalf("approved bkash payment must await execute: %s", v.Status)
	}
	// the TEST page redirects like bKash: callback URL + paymentID + status
	u, _ := url.Parse(v.RedirectURL)
	if u.Query().Get("paymentID") != a.ID || u.Query().Get("status") != "success" || u.Query().Get("attempt") != "b1" {
		t.Fatalf("redirect %s", v.RedirectURL)
	}
	// the callback is a hint, never trusted
	hint, err := s.ParseWebhook(WebhookInput{Query: u.Query()})
	if err != nil || hint.Verified || hint.NextStep != NextStepCapture || hint.AttemptID != a.ID || hint.ID != "" {
		t.Fatalf("callback hint %+v %v", hint, err)
	}
	// so is the signed simulator webhook (bKash itself does not sign)
	if ev := h.last(); ev.Verified || ev.NextStep != NextStepCapture || ev.Type != EventPaymentAuthorised {
		t.Fatalf("bkash sim event %+v", ev)
	}
	// execute
	c, err := s.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "b1", 1, "execute")})
	if err != nil || c.Status != StatusCaptured || c.PaymentMethod.Type != "bkash" || c.PaymentMethod.Last4 != "5678" || c.Fee.Minor != 748 { // 1.5 % of 49 900 = 748.5 → half-even 748
		t.Fatalf("execute %+v %v", c, err)
	}
	if ev := h.last(); ev.Type != EventPaymentSucceeded || ev.NextStep != NextStepRetrieve {
		t.Fatalf("after execute %+v", ev)
	}
	// unsupported on bKash
	part := money.New(100, "BDT")
	if _, err := s.Capture(ctx, CaptureRequest{ID: a.ID, Amount: &part, IdempotencyKey: key(t, PurposeOrderPrepayment, "b1", 1, "x")}); err != nil {
		t.Fatalf("capture of a captured payment is idempotent even with an amount: %v", err)
	}
	if _, err := s.Void(ctx, VoidRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "b1", 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void: %v", err)
	}
	if _, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "t1", 1, "")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("customers: %v", err)
	}
	if _, err := s.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: "simcus_x"}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("customer update: %v", err)
	}
	if _, err := s.ListSettlements(ctx, SettlementQuery{}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("settlements: %v", err)
	}
	if _, ok := AsAccounts(s); ok {
		t.Fatal("bkash sim has no connected accounts")
	}
	// decline → bKash failure redirect and insufficient balance
	a2, _ := s.CreatePayment(ctx, payReq(t, "b2", 100, "BDT"))
	v2, _ := s.Complete(ctx, tokenOf(t, a2), OutcomeDecline)
	if g, _ := s.Retrieve(ctx, a2.ID); g.FailureCode != "insufficient_balance" || !strings.Contains(v2.RedirectURL, "status=failure") {
		t.Fatalf("decline %+v %s", g, v2.RedirectURL)
	}
}

// TestSimulatorNagadMimicsNagad: the nagad simulator behaves like the Nagad adapter — no execute step (approved =
// captured), Nagad-style callback redirect (?payment_ref_id=&status=Success|Aborted) that is only a hint, a wallet
// decline, expiry, and no refund API (manual refunds).
func TestSimulatorNagadMimicsNagad(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameNagad)
	caps := s.Capabilities()
	if caps.ConfirmRequired || caps.AuthCapture || caps.Void || caps.RefundPartial || !caps.ManualRefunds || caps.SignedWebhooks ||
		len(caps.Methods) != 1 || caps.Methods[0] != "nagad" || caps.SupportsCurrency("USD") {
		t.Fatalf("nagad sim caps %+v", caps)
	}
	req := payReq(t, "n1", 12000, "BDT")
	req.ReturnURL = "https://core.test/public/v1/payments/return/tok"
	a, err := s.CreatePayment(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if v.Status != StatusCaptured {
		t.Fatalf("approved nagad payment is captured at once (no execute): %s", v.Status)
	}
	u, _ := url.Parse(v.RedirectURL)
	if u.Query().Get("payment_ref_id") != a.ID || u.Query().Get("status") != "Success" || u.Path != "/public/v1/payments/return/tok" {
		t.Fatalf("redirect %s", v.RedirectURL)
	}
	hint, err := s.ParseWebhook(WebhookInput{Query: u.Query()})
	if err != nil || hint.Verified || hint.NextStep != NextStepRetrieve || hint.AttemptID != a.ID || hint.ID != "" || hint.Provider != NameNagad {
		t.Fatalf("callback hint %+v %v", hint, err)
	}
	if ev := h.last(); ev.Verified || ev.NextStep != NextStepRetrieve || ev.Type != EventPaymentSucceeded {
		t.Fatalf("nagad sim event %+v", ev)
	}
	g, _ := s.Retrieve(ctx, a.ID)
	if g.PaymentMethod == nil || g.PaymentMethod.Type != "nagad" || g.PaymentMethod.Last4 != "5678" || g.Fee == nil || g.Fee.Minor != 180 {
		t.Fatalf("captured nagad payment %+v", g)
	}
	// no refund API: the merchant refunds from the Nagad panel and records it in Owletly
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(12000, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "n1", 1, "refund-1")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("nagad refund: %v", err)
	}
	if _, err := s.Void(ctx, VoidRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "n1", 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void: %v", err)
	}
	// decline → wallet failure, Aborted callback
	r2 := payReq(t, "n2", 12000, "BDT")
	r2.ReturnURL = "https://core.test/public/v1/payments/return/tok2"
	a2, _ := s.CreatePayment(ctx, r2)
	v2, _ := s.Complete(ctx, tokenOf(t, a2), OutcomeDecline)
	if g, _ := s.Retrieve(ctx, a2.ID); g.FailureCode != "insufficient_balance" || !strings.Contains(v2.RedirectURL, "status=Aborted") {
		t.Fatalf("decline %+v %s", g, v2.RedirectURL)
	}
	if hint, _ := s.ParseWebhook(WebhookInput{Query: url.Values{"payment_ref_id": {a2.ID}, "status": {"Aborted"}}}); hint.Type != EventPaymentFailed || hint.NextStep != NextStepRetrieve {
		t.Fatalf("aborted hint %+v", hint)
	}
	// expiry
	r3 := payReq(t, "n3", 12000, "BDT")
	r3.ExpiresAt = clk.Now().Add(30 * time.Minute)
	a3, _ := s.CreatePayment(ctx, r3)
	clk.Advance(31 * time.Minute)
	if n := s.ExpireDue(ctx); n != 1 {
		t.Fatalf("ExpireDue = %d", n)
	}
	if g, _ := s.Retrieve(ctx, a3.ID); g.Status != StatusExpired {
		t.Fatalf("expired nagad %s", g.Status)
	}
	if _, err := s.ParseWebhook(WebhookInput{Query: url.Values{"payment_ref_id": {""}}}); err == nil {
		t.Fatal("an empty callback must be refused")
	}
}

func TestSimulatorSubscriptions(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	cust, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test", InvoiceFooter: "Owletly is a business name of Lumetrix."})
	if err != nil || !strings.HasPrefix(cust.ID, "simcus_") || cust.InvoiceFooter != "Owletly is a business name of Lumetrix." {
		t.Fatalf("customer %+v %v", cust, err)
	}
	// the seller's legal line is replaced in place once the ABN is recorded (beta E15)
	if upd, err := s.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: cust.ID, InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."}); err != nil ||
		upd.ID != cust.ID || upd.InvoiceFooter != "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901." || s.Customers()[0].InvoiceFooter != upd.InvoiceFooter {
		t.Fatalf("update customer %+v %v", upd, err)
	}
	if _, err := s.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: "simcus_missing", InvoiceFooter: "x"}); apperr.From(err).Kind != apperr.KindNotFound {
		t.Fatalf("update of an unknown customer: %v", err)
	}
	price := Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth}
	chk := SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""), TenantID: tenantA, Owner: OwnerBilling,
		Reference: "sub-1", CustomerID: cust.ID, Price: price, SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"}
	a, err := s.CreateSubscriptionCheckout(ctx, chk)
	if err != nil || a.Status != StatusRequiresAction || a.CustomerID != cust.ID {
		t.Fatalf("checkout %+v %v", a, err)
	}
	bad := chk
	bad.CustomerID = "simcus_missing"
	bad.IdempotencyKey = key(t, PurposeSubscription, "tenant-a", 2, "")
	if _, err := s.CreateSubscriptionCheckout(ctx, bad); !apperr.IsNotFound(err) {
		t.Fatalf("unknown customer: %v", err)
	}
	view, _ := s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if view.Kind != SimKindSubscription || view.Price == nil || view.Price.Code != "growth" || view.RedirectURL != chk.SuccessURL {
		t.Fatalf("view %+v", view)
	}
	if ts := strings.Join(h.types(), ","); ts != "checkout.completed,subscription.created,invoice.paid" {
		t.Fatalf("events %s", ts)
	}
	if h.owner[0] != OwnerBilling {
		t.Fatalf("delivered to %s", h.owner[0])
	}
	got, _ := s.Retrieve(ctx, a.ID)
	sub, err := s.RetrieveSubscription(ctx, got.SubscriptionID)
	if err != nil || sub.Status != SubscriptionActive || sub.CustomerID != cust.ID || sub.CurrentPeriodEnd == nil ||
		!sub.CurrentPeriodEnd.Equal(clk.Now().AddDate(0, 1, 0)) || sub.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	firstEnd := *sub.CurrentPeriodEnd

	// renewals on demand
	clk.Advance(31 * 24 * time.Hour)
	if r, err := s.Renew(ctx, sub.ID, RenewFailed); err != nil || r.Status != SubscriptionPastDue {
		t.Fatalf("failed renewal %+v %v", r, err)
	}
	if ev := h.got[len(h.got)-2]; ev.Type != EventInvoicePaymentFailed || ev.SubscriptionID != sub.ID {
		t.Fatalf("invoice failed event %+v", ev)
	}
	r, err := s.Renew(ctx, sub.ID, RenewPaid)
	if err != nil || r.Status != SubscriptionActive || !r.CurrentPeriodStart.Equal(firstEnd) || !r.CurrentPeriodEnd.Equal(firstEnd.AddDate(0, 1, 0)) {
		t.Fatalf("paid renewal %+v %v", r, err)
	}
	if paid := h.got[len(h.got)-2]; paid.Type != EventInvoicePaid || paid.PeriodEnd == nil || !paid.PeriodEnd.Equal(*r.CurrentPeriodEnd) || paid.Amount.Minor != 4900 {
		t.Fatalf("invoice paid event %+v", paid)
	}
	if _, err := s.Renew(ctx, sub.ID, "maybe"); err == nil {
		t.Fatal("unknown renewal outcome")
	}

	// portal (BUG-0492): a single-segment TEST page token the checkout app routes (/pay/sim/<token>, the character set
	// of apps/checkout/src/lib/route.ts), carrying the signed return URL; nothing to finish on it
	p, err := s.CustomerPortal(ctx, PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/billing?tab=plan"})
	if err != nil {
		t.Fatal(err)
	}
	pu, err := url.Parse(p.URL)
	ptok, ok := strings.CutPrefix(pu.Path, SimPagePath)
	if err != nil || !ok || pu.Host != "pay.owletly.test" || pu.RawQuery != "" || !checkoutSimRoute.MatchString(ptok) || len(ptok) > 2048 {
		t.Fatalf("portal URL %s", p.URL)
	}
	before := len(s.Deliveries())
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(ptok) },
		func() (SimSession, error) { return s.Complete(ctx, ptok, OutcomeApprove) },
	} {
		v, err := view()
		if err != nil || v.Kind != SimKindPortal || v.ID != cust.ID || v.Owner != OwnerBilling || v.TenantID != tenantA ||
			v.ReturnURL != "https://console.test/billing?tab=plan" || v.RedirectURL != v.ReturnURL || !v.Test {
			t.Fatalf("portal page %+v %v", v, err)
		}
	}
	if len(s.Deliveries()) != before {
		t.Fatal("the portal page delivered webhooks")
	}
	if _, err := s.Retrieve(ctx, ptok); !apperr.IsNotFound(err) {
		t.Fatalf("a portal token adopted as a payment: %v", err)
	}
	forged := []byte(ptok)
	if i := strings.LastIndex(ptok, ".") + 1; forged[i] == 'A' {
		forged[i] = 'B'
	} else {
		forged[i] = 'A'
	}
	if _, err := s.Session(string(forged)); !apperr.IsNotFound(err) {
		t.Fatalf("forged portal token: %v", err)
	}
	// BUG-0999: the link expires after simPortalTTL (it answered open forever): the page says expired and still leads
	// back, before and after a click, and delivers nothing
	clk.Advance(simPortalTTL - time.Second)
	if v, err := s.Session(ptok); err != nil || v.Status != "open" {
		t.Fatalf("portal page a second before its expiry %+v %v", v, err)
	}
	clk.Advance(time.Second)
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(ptok) },
		func() (SimSession, error) { return s.Complete(ctx, ptok, OutcomeApprove) },
	} {
		v, err := view()
		if err != nil || v.Kind != SimKindPortal || v.Status != StatusExpired || v.ReturnURL != "https://console.test/billing?tab=plan" ||
			v.RedirectURL != v.ReturnURL || !v.ExpiresAt.Equal(clk.Now()) {
			t.Fatalf("expired portal page %+v %v", v, err)
		}
	}
	if len(s.Deliveries()) != before {
		t.Fatal("the expired portal page delivered webhooks")
	}
	if _, err := s.CustomerPortal(ctx, PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/" + strings.Repeat("a", 2000)}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("a return URL too long for the TEST page route: %v", err)
	}
	ck := key(t, PurposeSubscription, "tenant-a", 1, "cancel")
	if c, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: sub.ID, AtPeriodEnd: true, IdempotencyKey: ck}); err != nil || !c.CancelAtPeriodEnd || c.Status != SubscriptionActive {
		t.Fatalf("cancel at period end %+v %v", c, err)
	}
	if e, _ := s.Renew(ctx, sub.ID, RenewPaid); e.Status != SubscriptionCanceled || h.last().Type != EventSubscriptionDeleted {
		t.Fatalf("renewal after cancel_at_period_end: %+v", e)
	}
	if _, err := s.Renew(ctx, sub.ID, RenewPaid); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("renew canceled: %v", err)
	}
	if len(s.Subscriptions()) != 1 || len(s.Customers()) != 1 {
		t.Fatal("inspection")
	}

	// a trial: no charge until the first renewal
	chk2 := chk
	chk2.IdempotencyKey, chk2.TrialDays = key(t, PurposeSubscription, "tenant-a", 3, ""), 14
	a2, _ := s.CreateSubscriptionCheckout(ctx, chk2)
	_, _ = s.Complete(ctx, tokenOf(t, a2), OutcomeApprove)
	g2, _ := s.Retrieve(ctx, a2.ID)
	sub2, _ := s.RetrieveSubscription(ctx, g2.SubscriptionID)
	if sub2.Status != SubscriptionTrialing || sub2.TrialEnd == nil || g2.AmountCaptured.Minor != 0 || h.last().Type != EventSubscriptionCreated {
		t.Fatalf("trial %+v %+v", sub2, g2)
	}
	if c, _ := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: sub2.ID, IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 3, "cancel")}); c.Status != SubscriptionCanceled {
		t.Fatalf("immediate cancel %+v", c)
	}
}

// BUG-0440: a cancellation scheduled at the period end is undone in place (no portal); like Stripe, a key already used
// replays and applies nothing again, so every cancel and resume needs a key of its own.
func TestSimulatorResumeSubscription(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameStripe)
	if _, ok := AsSubscriptionResumer(s); !ok {
		t.Fatal("the Stripe simulator resumes subscriptions")
	}
	if _, ok := AsSubscriptionResumer(NewSimulator(ikit.Config{Name: NameBkash, WebhookSecret: testSecret}, SimOptions{})); ok {
		t.Fatal("a provider without subscriptions has no resume")
	}
	cust, _ := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test"})
	a, err := s.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: cust.ID,
		Price:      Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	got, _ := s.Retrieve(ctx, a.ID)
	id := got.SubscriptionID
	cancel := func(n int) Subscription {
		t.Helper()
		c, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: id, AtPeriodEnd: true, IdempotencyKey: key(t, PurposeSubscription, id, n, "cancel")})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	resume := func(n int) (Subscription, error) {
		return s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: id, IdempotencyKey: key(t, PurposeSubscription, id, n, "resume")})
	}
	if c := cancel(1); !c.CancelAtPeriodEnd {
		t.Fatalf("cancel %+v", c)
	}
	events := len(h.got)
	r, err := resume(2)
	if err != nil || r.CancelAtPeriodEnd || r.Status != SubscriptionActive || len(h.got) != events+1 || h.last().Type != EventSubscriptionUpdated ||
		h.last().Subscription == nil || h.last().Subscription.CancelAtPeriodEnd {
		t.Fatalf("resume %+v %v, events %v", r, err, h.types()[events:])
	}
	// nothing scheduled: nothing changes, nothing is delivered
	if r, err := resume(3); err != nil || r.CancelAtPeriodEnd || len(h.got) != events+1 {
		t.Fatalf("resume of a running subscription %+v %v", r, err)
	}
	// the first cancellation's key replays without applying; a new key cancels again, and the resume key replays too
	if c := cancel(1); c.CancelAtPeriodEnd {
		t.Fatalf("a reused cancel key applied again %+v", c)
	}
	if c := cancel(4); !c.CancelAtPeriodEnd {
		t.Fatalf("second cancel %+v", c)
	}
	if r, _ := resume(2); !r.CancelAtPeriodEnd {
		t.Fatalf("a reused resume key applied again %+v", r)
	}
	if r, _ := resume(5); r.CancelAtPeriodEnd {
		t.Fatalf("second resume %+v", r)
	}
	// resumed: the next renewal renews instead of ending the subscription
	if rn, err := s.Renew(ctx, id, RenewPaid); err != nil || rn.Status != SubscriptionActive {
		t.Fatalf("renewal after resume %+v %v", rn, err)
	}
	// refusals: an injected failure changes nothing; a canceled or unknown subscription cannot be resumed; key and id required
	cancel(6)
	s.FailWith("subscription_resume", ErrRejected)
	if _, err := resume(7); !errors.Is(err, ErrRejected) {
		t.Fatalf("injected failure: %v", err)
	}
	s.FailWith("subscription_resume", nil)
	if sub, _ := s.RetrieveSubscription(ctx, id); !sub.CancelAtPeriodEnd {
		t.Fatal("a refused resume changed the subscription")
	}
	if _, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: id, IdempotencyKey: key(t, PurposeSubscription, id, 8, "cancel")}); err != nil {
		t.Fatal(err)
	}
	if _, err := resume(9); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("resume of a canceled subscription: %v", err)
	}
	if _, err := s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: "simsub_missing", IdempotencyKey: key(t, PurposeSubscription, id, 10, "resume")}); !apperr.IsNotFound(err) {
		t.Fatalf("unknown subscription: %v", err)
	}
	if _, err := s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: id}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("missing key: %v", err)
	}
}

func TestSimulatorConnectedAccounts(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	acc, ok := AsAccounts(s)
	if !ok {
		t.Fatal("stripe sim offers connected accounts")
	}
	a, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, "tenant-a", 1, ""), TenantID: tenantA, Country: "au", Email: "m@shop.test"})
	if err != nil || a.ChargesEnabled || a.Country != "AU" || len(a.CurrentlyDue) == 0 {
		t.Fatalf("account %+v %v", a, err)
	}
	// BUG-0999: a link past its expiry (it worked forever) finishes nothing: its page says expired and leads to the
	// refresh URL for a new link, like Stripe's
	old, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil {
		t.Fatal(err)
	}
	oldTok := old.URL[strings.Index(old.URL, SimPagePath)+len(SimPagePath):]
	clk.Advance(old.ExpiresAt.Sub(clk.Now()))
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(oldTok) },
		func() (SimSession, error) { return s.Complete(ctx, oldTok, OutcomeApprove) },
	} {
		if v, err := view(); err != nil || v.Kind != SimKindOnboarding || v.Status != StatusExpired || v.RedirectURL != "https://console.test/refresh" ||
			v.ReturnURL != v.RedirectURL {
			t.Fatalf("expired onboarding link %+v %v", v, err)
		}
	}
	if got, _ := acc.RetrieveAccount(ctx, a.ID); got.ChargesEnabled || len(h.types()) != 0 {
		t.Fatalf("an expired link onboarded the account %+v (events %v)", got, h.types())
	}
	if _, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/" + strings.Repeat("r", 2000),
		ReturnURL: "https://console.test/done"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("a refresh URL too long for the TEST page route: %v", err)
	}
	link, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil || !strings.Contains(link.URL, SimPagePath) {
		t.Fatalf("link %+v %v", link, err)
	}
	tok := link.URL[strings.Index(link.URL, SimPagePath)+len(SimPagePath):]
	if v, err := s.Session(tok); err != nil || v.Kind != SimKindOnboarding || v.Status != "pending" {
		t.Fatalf("onboarding session %+v %v", v, err)
	}
	if v, err := s.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != "enabled" {
		t.Fatalf("onboard %+v %v", v, err)
	}
	if got, _ := acc.RetrieveAccount(ctx, a.ID); !got.Ready() || !got.DetailsSubmitted {
		t.Fatalf("after onboarding %+v", got)
	}
	if v, err := s.Session(oldTok); err != nil || v.Status != "enabled" || v.RedirectURL != "" { // finished is finished, whichever link
		t.Fatalf("the expired link of an onboarded account %+v %v", v, err)
	}
	ev := h.last()
	if ev.Type != EventAccountUpdated || ev.Account != a.ID || ev.AccountState == nil || !ev.AccountState.ChargesEnabled || ev.TenantID != tenantA {
		t.Fatalf("account event %+v", ev)
	}
	if again, _ := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, "tenant-a", 1, ""), TenantID: tenantA, Country: "AU"}); again.ID != a.ID {
		t.Fatal("account creation is idempotent")
	}
}

// BUG-0493: a connected account lost at a restart (memory only) is restored from the platform's record of it: it is
// retrievable and onboardable again (account.updated for its workspace), a restore delivers nothing, and a second
// restore from a stale record never overwrites what the simulator knows.
func TestSimulatorRestoreAccount(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	if _, err := s.RetrieveAccount(ctx, "simacct_lost"); !apperr.IsNotFound(err) {
		t.Fatalf("unknown account: %v", err)
	}
	a, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_lost", Country: "au", CurrentlyDue: []string{"external_account"}})
	if err != nil || a.ID != "simacct_lost" || a.Country != "AU" || a.ChargesEnabled || a.Type != "standard" || !a.MerchantOwned() {
		t.Fatalf("restored %+v %v", a, err)
	}
	if n := len(h.types()); n != 0 {
		t.Fatalf("a restore delivered %d events", n)
	}
	if got, err := s.RetrieveAccount(ctx, a.ID); err != nil || got.ID != a.ID || len(got.CurrentlyDue) != 1 {
		t.Fatalf("retrieve restored %+v %v", got, err)
	}
	link, err := s.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil || !strings.Contains(link.URL, SimPagePath) {
		t.Fatalf("link %+v %v", link, err)
	}
	tok := link.URL[strings.Index(link.URL, SimPagePath)+len(SimPagePath):]
	if v, err := s.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != "enabled" || v.TenantID != tenantA {
		t.Fatalf("onboard restored %+v %v", v, err)
	}
	if ev := h.last(); ev.Type != EventAccountUpdated || ev.Account != a.ID || ev.TenantID != tenantA || ev.Reference != tenantA.String() ||
		ev.AccountState == nil || !ev.AccountState.Ready() {
		t.Fatalf("account event %+v", ev)
	}
	again, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: a.ID, Country: "AU", CurrentlyDue: []string{"external_account"}})
	if err != nil || !again.Ready() || len(again.CurrentlyDue) != 0 || len(s.Accounts()) != 1 {
		t.Fatalf("second restore %+v %v (accounts %d)", again, err, len(s.Accounts()))
	}
	// a refused account (not the merchant's own: D-587) comes back refused
	if r, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_refused", Type: "express"}); err != nil || r.MerchantOwned() {
		t.Fatalf("refused account restored as %+v %v", r, err)
	}
	if _, err := s.RestoreAccount(tenantA, "", Account{ID: " "}); err == nil {
		t.Fatal("an account without an id was restored")
	}
	bk, _, _ := newSim(t, NameBkash)
	if _, err := bk.RestoreAccount(tenantA, "", Account{ID: "simacct_x"}); err == nil {
		t.Fatal("the bKash simulator (no Connect) restored an account")
	}
	// with a state directory a restored account is written (the next process knows it); restoring a known account
	// again only reads
	dir := t.TempDir()
	p1 := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	defer p1.Close()
	for range 2 {
		if _, err := p1.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_kept", Country: "AU", ChargesEnabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	p2 := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	defer p2.Close()
	if got, err := p2.RetrieveAccount(ctx, "simacct_kept"); err != nil || !got.Ready() {
		t.Fatalf("restored account after a restart %+v %v", got, err)
	}
}

func TestSimulatorWebhooksAreVerified(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	h.fail = errors.New("owner down")
	a, _ := s.CreatePayment(ctx, payReq(t, "w1", 700, "USD"))
	_, _ = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	d := s.Deliveries()
	if len(d) != 1 || d[0].Status != DeliveryFailed || d[0].Attempts != 1 || d[0].Owner != OwnerPayments {
		t.Fatalf("deliveries %+v", d)
	}
	body, hdr := d[0].Body, d[0].Header
	if !strings.HasPrefix(hdr.Get(SimSignatureHeader), "t=") || hdr.Get(SimProviderHeader) != NameStripe || hdr.Get(SimEventIDHeader) != d[0].ID {
		t.Fatalf("headers %v", hdr)
	}
	// genuine
	ev, err := s.ParseWebhook(WebhookInput{Body: body, Header: hdr})
	if err != nil || ev.ID != d[0].ID {
		t.Fatalf("genuine: %v", err)
	}
	// forged body, missing signature, foreign key, another simulator instance
	forged := []byte(strings.Replace(string(body), `"minor":700`, `"minor":7`, 1))
	if _, err := s.ParseWebhook(WebhookInput{Body: forged, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("forged: %v", err)
	}
	if _, err := s.ParseWebhook(WebhookInput{Body: body, Header: http.Header{}}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("unsigned: %v", err)
	}
	stranger := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: "other-deployment"}, SimOptions{})
	if _, err := stranger.ParseWebhook(WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("other deployment's key: %v", err)
	}
	bk := NewSimulator(ikit.Config{Name: NameBkash, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	if _, err := bk.ParseWebhook(WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("parsed by the wrong simulator instance: %v", err)
	}
	if ev, err := ParseSimulatorWebhook(SimulatorWebhookKey(testSecret), WebhookInput{Body: body, Header: hdr}, clk.Now()); err != nil || ev.Provider != NameStripe {
		t.Fatalf("package-level parse %+v %v", ev, err)
	}
	// replayed after the tolerance window
	clk.Advance(6 * time.Minute)
	if _, err := s.ParseWebhook(WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("replayed: %v", err)
	}
	// redelivery re-signs with a fresh timestamp
	h.fail = nil
	if err := s.Redeliver(ctx, d[0].ID); err != nil {
		t.Fatal(err)
	}
	if d := s.Deliveries(); d[0].Status != DeliveryDelivered || d[0].Attempts != 2 || len(h.types()) != 1 {
		t.Fatalf("redelivered %+v", d[0])
	}
	if err := s.Redeliver(ctx, "simevt_missing"); !apperr.IsNotFound(err) {
		t.Fatalf("missing delivery: %v", err)
	}
	// without a deliverer, deliveries are only recorded
	s.SetDeliverer(nil)
	a2, _ := s.CreatePayment(ctx, payReq(t, "w2", 700, "USD"))
	_, _ = s.Complete(ctx, tokenOf(t, a2), OutcomeApprove)
	if d := s.Deliveries(); d[len(d)-1].Status != DeliveryRecorded {
		t.Fatalf("recorded %+v", d[len(d)-1])
	}
}

func TestSimulatorAdoptsTokensAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	s1, _, clk := newSim(t, NameStripe)
	a, _ := s1.CreatePayment(ctx, payReq(t, "r1", 2500, "USD"))
	tok := tokenOf(t, a)
	// a new process (same secret) completes the token it never saw
	h := &hook{}
	s2 := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{Deliver: h.deliver})
	h.sim = s2
	if v, err := s2.Session(tok); err != nil || v.Amount.Minor != 2500 || v.TenantID != tenantA || v.ID != a.ID {
		t.Fatalf("adopted %+v %v", v, err)
	}
	if v, err := s2.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != StatusCaptured {
		t.Fatalf("complete adopted %+v %v", v, err)
	}
	if ev := h.last(); ev.AttemptID != a.ID || ev.Reference != "r1" || ev.Owner != OwnerPayments {
		t.Fatalf("event %+v", ev)
	}
	// Retrieve also accepts the token
	if g, err := s2.Retrieve(ctx, tok); err != nil || g.ID != a.ID {
		t.Fatalf("retrieve by token %v", err)
	}
	// another simulator instance (name) never adopts it
	bk := NewSimulator(ikit.Config{Name: NameBkash, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	if _, err := bk.Session(tok); !apperr.IsNotFound(err) {
		t.Fatalf("bkash sim adopted a stripe token: %v", err)
	}
	if _, err := s2.Retrieve(ctx, "simpay_unknown"); !apperr.IsNotFound(err) {
		t.Fatal("unknown id")
	}
}

func TestSimulatorFailWith(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newSim(t, ikit.SimulatorName)
	boom := ikit.Unavailable("simulator", errors.New("down"))
	s.FailWith("create", boom)
	if _, err := s.CreatePayment(ctx, payReq(t, "f1", 100, "BDT")); !IsRetryable(err) {
		t.Fatalf("injected failure: %v", err)
	}
	s.FailWith("create", nil)
	if _, err := s.CreatePayment(ctx, payReq(t, "f1", 100, "BDT")); err != nil {
		t.Fatal(err)
	}
	if s.Mode() != ModeSimulator || s.Name() != ikit.SimulatorName || !s.Capabilities().Recurring || !s.Capabilities().AuthCapture {
		t.Fatal("generic simulator has every capability")
	}
	if _, err := AsSimulator(&bkashProvider{}); err == nil {
		t.Fatal("AsSimulator on a live adapter")
	}
}

// Regression: ResolveDispute used to mark AmountRefunded = AmountCaptured before checking the outcome, so a
// WON dispute after a partial refund came back as "captured" with everything refunded. A LOST dispute takes
// the disputed remainder and settles it as a dispute line, separate from refunds; BUG-0442: AmountRefunded keeps
// counting refunds only (Stripe's amount_refunded never includes a lost dispute).
func TestSimulatorDisputeOutcomesAndSettlementLines(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameStripe)
	pay := func(ref string) Attempt {
		a, err := s.CreatePayment(ctx, payReq(t, ref, 10000, "USD"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		return a
	}
	won, lost := pay("dw"), pay("dl")
	for _, a := range []Attempt{won, lost} {
		if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(2500, "USD"),
			IdempotencyKey: key(t, PurposeOrderPrepayment, a.Reference, 1, "refund-1")}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Dispute(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	w, _ := s.ResolveDispute(ctx, won.ID, true)
	if w.Status != StatusPartiallyRefunded || w.AmountRefunded.Minor != 2500 || h.last().Status != "won" {
		t.Fatalf("won: %+v", w)
	}
	l, _ := s.ResolveDispute(ctx, lost.ID, false)
	if l.Status != StatusRefunded || l.AmountRefunded.Minor != 2500 || l.AmountCaptured.Minor != 10000 || h.last().Status != "lost" ||
		h.last().Type != EventDisputeClosed {
		t.Fatalf("lost: %+v", l)
	}
	if r, _ := s.Retrieve(ctx, lost.ID); r.Status != StatusRefunded || r.AmountRefunded.Minor != 2500 {
		t.Fatalf("lost, pulled: %+v", r)
	}
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: lost.ID, Amount: money.New(1, "USD"),
		IdempotencyKey: key(t, PurposeOrderPrepayment, lost.Reference, 1, "refund-2")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("refund after a lost dispute: %v", err)
	}
	if _, err := s.ResolveDispute(ctx, lost.ID, true); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("resolve twice: %v", err)
	}
	sts, err := s.Payout(ctx, tenantA)
	if err != nil || len(sts) != 1 {
		t.Fatalf("payout %v %v", sts, err)
	}
	var charges, refunds, disputes int64
	for _, l := range sts[0].Lines {
		switch l.Type {
		case LineCharge:
			charges += l.Gross.Minor
		case LineRefund:
			refunds += l.Gross.Minor
		case LineDispute:
			disputes += l.Gross.Minor
		}
	}
	if charges != 20000 || refunds != -5000 || disputes != -7500 {
		t.Fatalf("lines charge %d refund %d dispute %d: %+v", charges, refunds, disputes, sts[0].Lines)
	}
	fee := int64(10000*290/10000+30) * 2
	if sts[0].Gross.Minor != 7500 || sts[0].Fees.Minor != fee || sts[0].Net.Minor != 7500-fee {
		t.Fatalf("totals %+v", sts[0])
	}
	if again, _ := s.Payout(ctx, tenantA); len(again) != 0 {
		t.Fatal("lost dispute settled twice")
	}
}
