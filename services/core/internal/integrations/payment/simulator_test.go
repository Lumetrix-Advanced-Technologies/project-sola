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
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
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
	must.NoErr(t, err)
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
	if _, err := ParseSimToken(testSecret, tamper.Symbol(tok)); !apperr.IsNotFound(err) {
		t.Fatal("tampered token accepted")
	}
	aliases := tamper.Aliases(tok) // the same bytes spelled otherwise: a token has one spelling (BUG-1554)
	if len(aliases) == 0 {
		t.Fatalf("no alias of %q", tok)
	}
	for _, alias := range aliases {
		if _, err := ParseSimToken(testSecret, alias); !apperr.IsNotFound(err) {
			t.Fatalf("alias %q accepted: %v", alias, err)
		}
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
	must.NoErr(t, err)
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
	_, err = s.Capture(ctx, CaptureRequest{ID: a.ID, Amount: &part, IdempotencyKey: key(t, PurposeOrderPrepayment, "b1", 1, "x")})
	must.NoErr(t, err, "capture of a captured payment is idempotent even with an amount")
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
	must.NoErr(t, err)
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
	must.NoErr(t, s.Redeliver(ctx, d[0].ID))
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
	_, err := s.CreatePayment(ctx, payReq(t, "f1", 100, "BDT"))
	must.NoErr(t, err)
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
		must.NoErr(t, err)
		if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		return a
	}
	won, lost := pay("dw"), pay("dl")
	for _, a := range []Attempt{won, lost} {
		_, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(2500, "USD"),
			IdempotencyKey: key(t, PurposeOrderPrepayment, a.Reference, 1, "refund-1")})
		must.NoErr(t, err)
		_, err = s.Dispute(ctx, a.ID)
		must.NoErr(t, err)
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
