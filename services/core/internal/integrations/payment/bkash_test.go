package payment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The bKash payment adapter wraps the wallet kind's tokenized-checkout client (no HTTP code of its own). These
// tests drive it against a fake bKash (v1.2.0-beta shapes) to prove the wrapper maps every call and state, and
// that an unsigned callback never moves money on its own (D-057).

type bkashCall struct {
	Path   string
	Header http.Header
	Body   map[string]string
}

type fakeBkash struct {
	mu      sync.Mutex
	calls   []bkashCall
	status  string // transactionStatus the query (and execute) report
	execute func() (int, any)
	refund  string         // refund transactionStatus
	refused map[string]any // the refund's answer instead (bKash's error codes, BUG-0505)
	create  func(body map[string]string) (int, any)
	grantSC int

	// refundLost: the refund call's answer is lost (BUG-1002): "drop" executes it, then closes the connection unanswered;
	// "502" executes it, then answers a gateway error; "garbled" executes it and answers what cannot be read; "hang"
	// executes it and never answers (the caller times out); "429" throttles it without executing it
	refundLost string
	executed   int // refunds bKash executed
}

func (f *fakeBkash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.calls = append(f.calls, bkashCall{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	f.mu.Unlock()
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	payment := func(id string) map[string]any {
		return map[string]any{"paymentID": id, "trxID": "TRX9A8B7C", "transactionStatus": f.status, "amount": "499.00", "currency": "BDT",
			"merchantInvoiceNumber": "order-1", "payerReference": "01712345678", "statusCode": "0000", "statusMessage": "Successful"}
	}
	switch r.URL.Path {
	case "/tokenized/checkout/token/grant":
		if f.grantSC != 0 {
			reply(f.grantSC, map[string]any{"statusCode": "2079", "statusMessage": "Invalid app token"})
			return
		}
		reply(200, map[string]any{"id_token": "tok-123", "expires_in": 3600, "refresh_token": "r", "statusCode": "0000"})
	case "/tokenized/checkout/create":
		if f.create != nil {
			reply(f.create(body))
			return
		}
		reply(200, map[string]any{"paymentID": "TR0011abc", "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=TR0011abc",
			"callbackURL": body["callbackURL"], "amount": body["amount"], "intent": "sale", "currency": "BDT", "transactionStatus": "Initiated",
			"merchantInvoiceNumber": body["merchantInvoiceNumber"], "statusCode": "0000", "statusMessage": "Successful"})
	case "/tokenized/checkout/execute":
		if f.execute != nil {
			reply(f.execute())
			return
		}
		reply(200, payment(body["paymentID"]))
	case "/tokenized/checkout/payment/status":
		reply(200, payment(body["paymentID"]))
	case "/tokenized/checkout/payment/refund":
		if f.refundLost == "429" {
			reply(http.StatusTooManyRequests, map[string]any{"message": "Too Many Requests"})
			return
		}
		if f.refused == nil {
			f.mu.Lock()
			f.executed++
			f.mu.Unlock()
		}
		switch f.refundLost {
		case "drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		case "502":
			reply(http.StatusBadGateway, map[string]any{"message": "Bad Gateway"})
			return
		case "garbled":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("<html>upstream</html>"))
			return
		case "hang":
			<-r.Context().Done()
			return
		}
		if f.refused != nil {
			reply(200, f.refused)
			return
		}
		reply(200, map[string]any{"originalTrxID": body["trxID"], "refundTrxID": "RFD123", "transactionStatus": f.refund, "amount": body["amount"],
			"currency": "BDT", "statusCode": "0000"})
	default:
		reply(404, map[string]any{})
	}
}

func (f *fakeBkash) refundsExecuted() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.executed
}

func (f *fakeBkash) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.Path
	}
	return out
}

func (f *fakeBkash) lastCall(path string) bkashCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Path == path {
			return f.calls[i]
		}
	}
	return bkashCall{}
}

func newBkashEnv(t *testing.T) (*fakeBkash, Provider) {
	t.Helper()
	f := &fakeBkash{status: "Initiated", refund: "Completed"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	factory, ok := Adapters.Lookup(NameBkash)
	if !ok {
		t.Fatal("bkash adapter not registered")
	}
	p, err := factory(ikit.Config{Name: NameBkash, HTTP: srv.Client(), Clock: clock.NewFixed(time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)),
		Credentials: map[string]string{CredAppKey: "app-key-1", CredAppSecret: "app-secret-1", CredUsername: "sandboxTokenizedUser02",
			CredPassword: "pw-1", CredBaseURL: srv.URL}})
	must.NoErr(t, err)
	return f, p
}

func bkashPayReq(t *testing.T, ref string) PaymentRequest {
	return PaymentRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, ref, 1, ""), TenantID: tenantA, Owner: OwnerPayments,
		Purpose: PurposeOrderPrepayment, Reference: ref, Amount: money.New(49900, "BDT"), Payer: Payer{Phone: "+8801712345678"},
		ReturnURL: "https://core.test/hooks/payments/bkash/callback?attempt=" + ref}
}

func TestBkashConstruction(t *testing.T) {
	f, _ := Adapters.Lookup(NameBkash)
	full := map[string]string{CredAppKey: "k", CredAppSecret: "s", CredUsername: "u", CredPassword: "p"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range full {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	if _, err := f(ikit.Config{Name: NameBkash, Credentials: map[string]string{CredAppKey: "k"}}); apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("missing credentials: %v", err)
	}
	if p, err := f(ikit.Config{Name: NameBkash, Credentials: full}); err != nil || p.Mode() != ModeTest || p.Name() != NameBkash {
		t.Fatalf("sandbox default: %v", err)
	}
	if _, err := f(ikit.Config{Credentials: with(map[string]string{CredMode: "live"})}); !errors.Is(err, ErrLiveGated) {
		t.Fatalf("live without live_enabled: %v", err)
	}
	if p, err := f(ikit.Config{Credentials: with(map[string]string{CredMode: "live", CredLiveEnabled: "true"})}); err != nil || p.Mode() != ModeLive {
		t.Fatalf("gated live: %v", err)
	}
	if _, err := f(ikit.Config{Credentials: with(map[string]string{CredBaseURL: BkashProductionURL})}); err == nil {
		t.Fatal("the production endpoint in test mode must be refused")
	}
	if _, err := f(ikit.Config{Credentials: with(map[string]string{CredMode: "prod"})}); err == nil {
		t.Fatal("unknown mode")
	}
	caps := bkashCapabilities()
	if caps.AuthCapture || caps.Recurring || caps.SignedWebhooks || caps.Void || caps.Settlements || !caps.ConfirmRequired ||
		!caps.RefundPartial || caps.ManualRefunds || !caps.SupportsCurrency("BDT") || caps.SupportsCurrency("USD") {
		t.Fatalf("capabilities %+v", caps)
	}
}

func TestBkashPaymentFlow(t *testing.T) {
	ctx := context.Background()
	f, p := newBkashEnv(t)
	req := bkashPayReq(t, "order-1")
	a, err := p.CreatePayment(ctx, req)
	must.NoErr(t, err)
	if a.ID != "TR0011abc" || a.Status != StatusRequiresAction || a.NextAction.Type != NextActionRedirect ||
		a.NextAction.URL != "https://sandbox.payment.bkash.com/?paymentId=TR0011abc" || a.Amount != money.New(49900, "BDT") ||
		a.Mode != ModeTest || a.Reference != "order-1" || a.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("attempt %+v", a)
	}
	grant := f.lastCall("/tokenized/checkout/token/grant")
	if grant.Header.Get("username") != "sandboxTokenizedUser02" || grant.Header.Get("password") != "pw-1" ||
		grant.Body["app_key"] != "app-key-1" || grant.Body["app_secret"] != "app-secret-1" {
		t.Fatalf("grant %+v", grant)
	}
	create := f.lastCall("/tokenized/checkout/create")
	if create.Header.Get("Authorization") != "tok-123" || create.Header.Get("X-App-Key") != "app-key-1" {
		t.Fatalf("create headers %v", create.Header)
	}
	for k, v := range map[string]string{"mode": "0011", "payerReference": "01712345678", "callbackURL": req.ReturnURL, "amount": "499.00",
		"currency": "BDT", "intent": "sale", "merchantInvoiceNumber": "order-1"} {
		if create.Body[k] != v {
			t.Errorf("create %s = %q, want %q", k, create.Body[k], v)
		}
	}

	// the payer comes back to the callback with status=success: an unsigned hint, never trusted
	cb := url.Values{"paymentID": {a.ID}, "status": {"success"}, "attempt": {"order-1"}}
	hint, err := p.ParseWebhook(WebhookInput{Query: cb})
	if err != nil || hint.Verified || hint.ID != "" || hint.NextStep != NextStepCapture || hint.AttemptID != a.ID || hint.Provider != NameBkash {
		t.Fatalf("hint %+v %v", hint, err)
	}
	// execute (server side) is the authority
	f.status = "Completed"
	if _, err := p.Capture(ctx, CaptureRequest{ID: a.ID}); err == nil {
		t.Fatal("capture without an idempotency key")
	}
	part := money.New(100, "BDT")
	if _, err := p.Capture(ctx, CaptureRequest{ID: a.ID, Amount: &part, IdempotencyKey: key(t, PurposeOrderPrepayment, "order-1", 1, "execute")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("partial capture: %v", err)
	}
	c, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "order-1", 1, "execute")})
	if err != nil || c.Status != StatusCaptured || c.ChargeID != "TRX9A8B7C" || c.AmountCaptured != money.New(49900, "BDT") ||
		c.PaymentMethod == nil || c.PaymentMethod.Type != "bkash" || c.PaymentMethod.Last4 != "5678" || c.CapturedAt == nil {
		t.Fatalf("execute %+v %v", c, err)
	}
	if ex := f.lastCall("/tokenized/checkout/execute"); ex.Body["paymentID"] != a.ID || ex.Header.Get("Authorization") != "tok-123" {
		t.Fatalf("execute call %+v", ex)
	}
	if g, err := p.Retrieve(ctx, a.ID); err != nil || g.Status != StatusCaptured || g.NextAction.Type != NextActionNone {
		t.Fatalf("query %+v %v", g, err)
	}
	// the id token is cached: one grant for the whole flow
	grants := 0
	for _, path := range f.paths() {
		if path == "/tokenized/checkout/token/grant" {
			grants++
		}
	}
	if grants != 1 {
		t.Fatalf("%d token grants", grants)
	}

	// refunds: partial BDT, labelled with the payment's purpose
	rk := key(t, PurposeOrderPrepayment, "order-1", 1, "refund-1")
	r, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(10000, "BDT"), Reason: "size", IdempotencyKey: rk})
	if err != nil || r.Status != RefundSucceeded || r.ID != "RFD123" || r.Amount != money.New(10000, "BDT") {
		t.Fatalf("refund %+v %v", r, err)
	}
	rc := f.lastCall("/tokenized/checkout/payment/refund")
	for k, v := range map[string]string{"paymentID": a.ID, "trxID": "TRX9A8B7C", "amount": "100.00", "sku": PurposeOrderPrepayment, "reason": "size"} {
		if rc.Body[k] != v {
			t.Errorf("refund %s = %q, want %q", k, rc.Body[k], v)
		}
	}
	f.refund = "Failed"
	if r, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(100, "BDT"), IdempotencyKey: rk}); err != nil || r.Status != RefundFailed {
		t.Fatalf("failed refund %+v %v", r, err)
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(100, "USD"), IdempotencyKey: rk}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("USD refund: %v", err)
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(100, "BDT")}); err == nil {
		t.Fatal("refund without key")
	}
}

// D-057: a forged "success" callback for a payment the payer never approved changes nothing: execute fails and
// the query (the authority) still says Initiated, so the attempt stays requires_action.
func TestBkashForgedCallbackIsPulledNotTrusted(t *testing.T) {
	ctx := context.Background()
	f, p := newBkashEnv(t)
	a, _ := p.CreatePayment(ctx, bkashPayReq(t, "order-9"))
	hint, err := p.ParseWebhook(WebhookInput{Query: url.Values{"paymentID": {a.ID}, "status": {"success"}}})
	if err != nil || hint.Verified {
		t.Fatalf("hint %+v %v", hint, err)
	}
	f.status = "Initiated"
	f.execute = func() (int, any) {
		return 200, map[string]any{"statusCode": "2056", "statusMessage": "Invalid Payment State"}
	}
	got, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "order-9", 1, "execute")})
	must.NoErr(t, err)
	if got.Status == StatusCaptured || got.AmountCaptured.Minor != 0 || got.Status != StatusRequiresAction {
		t.Fatalf("forged callback captured money: %+v", got)
	}
	if paths := f.paths(); paths[len(paths)-1] != "/tokenized/checkout/payment/status" {
		t.Fatalf("execute without a payment must fall back to the query: %v", paths)
	}
	// a failure/cancel callback is a hint to retrieve
	for st, code := range map[string]string{"failure": "failure", "cancel": "customer_cancelled"} {
		h, _ := p.ParseWebhook(WebhookInput{Query: url.Values{"paymentID": {a.ID}, "status": {st}}})
		if h.NextStep != NextStepRetrieve || h.FailureCode != code || h.Verified {
			t.Errorf("%s hint %+v", st, h)
		}
	}
	if _, err := p.ParseWebhook(WebhookInput{Query: url.Values{"status": {"success"}}}); err == nil {
		t.Fatal("callback without paymentID")
	}
	// JSON notifications are hints too
	for st, want := range map[string]string{"Completed": EventPaymentSucceeded, "Initiated": EventPaymentAuthorised, "Expired": EventPaymentExpired, "Failure": EventPaymentFailed} {
		body, _ := json.Marshal(map[string]string{"paymentID": a.ID, "transactionStatus": st, "trxID": "T1", "merchantInvoiceNumber": "order-9"})
		ev, err := p.ParseWebhook(WebhookInput{Body: body})
		if err != nil || ev.Verified || ev.Type != want || ev.NextStep == NextStepNone || ev.AttemptID != a.ID || ev.Reference != "order-9" {
			t.Errorf("notification %s: %+v %v", st, ev, err)
		}
	}
	if _, err := p.ParseWebhook(WebhookInput{Body: []byte("{nope")}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("garbage notification: %v", err)
	}
}

func TestBkashStatesErrorsAndUnsupported(t *testing.T) {
	ctx := context.Background()
	f, p := newBkashEnv(t)
	for st, want := range map[string]string{"Completed": StatusCaptured, "Initiated": StatusRequiresAction, "Expired": StatusExpired,
		"Cancelled": StatusFailed, "Failure": StatusFailed, "Refunded": StatusRefunded} {
		f.status = st
		g, err := p.Retrieve(ctx, "TR0011abc")
		if err != nil || g.Status != want {
			t.Errorf("query %s → %s (%v), want %s", st, g.Status, err, want)
		}
		if st == "Cancelled" && g.FailureCode != "customer_cancelled" {
			t.Errorf("cancelled failure code %q", g.FailureCode)
		}
	}

	// validation before any call
	n := len(f.paths())
	usd := bkashPayReq(t, "u1")
	usd.Amount = money.New(100, "USD")
	if _, err := p.CreatePayment(ctx, usd); !errors.Is(err, ErrCurrencyUnsupported) {
		t.Fatalf("USD: %v", err)
	}
	manual := bkashPayReq(t, "u3")
	manual.CaptureMethod = CaptureManual
	if _, err := p.CreatePayment(ctx, manual); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("manual capture: %v", err)
	}
	if len(f.paths()) != n {
		t.Fatal("invalid requests reached bKash")
	}

	// provider rejections and outages
	f.create = func(map[string]string) (int, any) {
		return 200, map[string]any{"statusCode": "2001", "statusMessage": "Invalid App Key"}
	}
	if _, err := p.CreatePayment(ctx, bkashPayReq(t, "e1")); !errors.Is(err, ErrRejected) {
		t.Fatalf("rejected: %v", err)
	}
	f.create = func(map[string]string) (int, any) { return 503, map[string]any{} }
	if _, err := p.CreatePayment(ctx, bkashPayReq(t, "e2")); !IsRetryable(err) {
		t.Fatalf("outage: %v", err)
	}
	f.create = func(body map[string]string) (int, any) {
		return 200, map[string]any{"paymentID": "TR1", "statusCode": "0000", "transactionStatus": "Initiated"} // no bkashURL
	}
	if _, err := p.CreatePayment(ctx, bkashPayReq(t, "e3")); !errors.Is(err, ErrRejected) {
		t.Fatalf("no URL: %v", err)
	}

	// what bKash tokenized checkout does not offer
	k := key(t, PurposeOrderPrepayment, "x", 1, "")
	for name, err := range map[string]error{
		"void":         func() error { _, e := p.Void(ctx, VoidRequest{ID: "TR1", IdempotencyKey: k}); return e }(),
		"settlements":  func() error { _, e := p.ListSettlements(ctx, SettlementQuery{}); return e }(),
		"customer":     func() error { _, e := p.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: k}); return e }(),
		"subscription": func() error { _, e := p.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{}); return e }(),
		"retrieve sub": func() error { _, e := p.RetrieveSubscription(ctx, "x"); return e }(),
		"cancel sub":   func() error { _, e := p.CancelSubscription(ctx, CancelSubscriptionRequest{}); return e }(),
		"portal":       func() error { _, e := p.CustomerPortal(ctx, PortalRequest{}); return e }(),
	} {
		if !errors.Is(err, ErrNotSupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, ok := AsAccounts(p); ok {
		t.Fatal("bkash has no connected accounts")
	}
}

// BUG-0505: bKash's refund refusals reach payments with their own codes (payments records the code as the refund's
// failure_code and returns it): past the 60-day window and a too-low collection balance are distinct, final states,
// never retried by themselves; another code is a rejection.
func TestBkashRefundRefusalsKeepTheirCode(t *testing.T) {
	ctx := context.Background()
	f, p := newBkashEnv(t)
	rk := key(t, PurposeOrderPrepayment, "order-1", 1, "refund-1")
	for code, want := range map[string]string{"2071": "refund_window_closed", "2023": "insufficient_provider_balance", "2029": "payment_rejected"} {
		f.refused = map[string]any{"statusCode": code, "statusMessage": "refused " + code}
		_, err := p.Refund(ctx, RefundRequest{PaymentID: "TR0011abc", Amount: money.New(10000, "BDT"), IdempotencyKey: rk})
		if !apperr.HasCode(err, want) || IsRetryable(err) || apperr.From(err).Kind != apperr.KindUnprocessable {
			t.Errorf("bKash %s: %v, want %s", code, err, want)
		}
	}
}

func TestBkashCredentialsRejected(t *testing.T) {
	f, p := newBkashEnv(t)
	f.grantSC = http.StatusUnauthorized
	_, err := p.CreatePayment(context.Background(), bkashPayReq(t, "c1"))
	if apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("rejected credentials: %v", err)
	}
}

// BUG-1002: bKash's refund call takes no idempotency key and allows up to 10 partial refunds per payment. A refund call
// whose answer was lost after it reached bKash (a dropped connection, a gateway error, an unreadable answer, a timeout)
// used to come back as a retryable outage, so payments left it pending and its reconcile job sent it again: a second
// refund. Now it is a pending refund with FailureCode RefundOutcomeUnknown and no error, which payments hands to the
// merchant instead of re-sending it. A call that never reached bKash (the connection refused, a throttle) stays
// retryable: nothing was executed.
func TestBkashRefundAnswerLostIsHandedOver(t *testing.T) {
	rk := key(t, PurposeOrderPrepayment, "order-1", 1, "refund-1")
	req := RefundRequest{PaymentID: "TR0011abc", Amount: money.New(10000, "BDT"), Reason: "size exchange", IdempotencyKey: rk}
	for _, lost := range []string{"drop", "502", "garbled", "hang"} {
		t.Run(lost, func(t *testing.T) {
			f, p := newBkashEnv(t)
			f.status, f.refundLost = "Completed", lost
			ctx := context.Background()
			if lost == "hang" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			}
			r, err := p.Refund(ctx, req)
			if err != nil || r.Status != RefundPending || r.FailureCode != RefundOutcomeUnknown || r.ID != "" || r.PaymentID != "TR0011abc" ||
				r.Amount != money.New(10000, "BDT") {
				t.Fatalf("a refund whose answer was lost: %+v %v", r, err)
			}
			if n := f.refundsExecuted(); n != 1 {
				t.Fatalf("bKash executed %d refunds", n)
			}
		})
	}
	// not sent, or refused before it was processed: a plain outage, safe to send again
	t.Run("throttled", func(t *testing.T) {
		f, p := newBkashEnv(t)
		f.status, f.refundLost = "Completed", "429"
		if _, err := p.Refund(context.Background(), req); !IsRetryable(err) || f.refundsExecuted() != 0 {
			t.Fatalf("a throttled refund: %v (executed %d)", err, f.refundsExecuted())
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		f, _ := newBkashEnv(t)
		f.status = "Completed"
		srv := httptest.NewServer(f)
		t.Cleanup(srv.Close)
		closed := httptest.NewServer(http.NotFoundHandler())
		gone := closed.Listener.Addr().String()
		closed.Close() // nothing listens there any more: the refund call is refused before anything is sent
		// the payment query and the token grant reach the fake; the refund call goes to the closed address
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/tokenized/checkout/payment/refund" {
				r = r.Clone(r.Context())
				r.URL.Host = gone
			}
			return http.DefaultTransport.RoundTrip(r)
		})
		factory, _ := Adapters.Lookup(NameBkash)
		p, err := factory(ikit.Config{Name: NameBkash, HTTP: &http.Client{Transport: rt}, Clock: clock.NewFixed(time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)),
			Credentials: map[string]string{CredAppKey: "app-key-refused", CredAppSecret: "app-secret-1", CredUsername: "sandboxTokenizedUser02",
				CredPassword: "pw-1", CredBaseURL: srv.URL}})
		must.NoErr(t, err)
		if _, err := p.Refund(context.Background(), req); !IsRetryable(err) || f.refundsExecuted() != 0 {
			t.Fatalf("a refund call that was refused: %v (executed %d)", err, f.refundsExecuted())
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
