package payment

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The Stripe adapter is exercised only against this fake (test mode keys; nothing reaches api.stripe.com). The
// fake records every request so each test asserts method, path, form fields and headers, and answers with
// payloads shaped like Stripe's API (version 2024-06-20).

const (
	testStripeKey    = "sk_test_51OwletlyFakeKey0000"
	testStripeHook   = "whsec_test_owletly_fake_endpoint_secret"
	testStripeHook2  = "whsec_test_owletly_rotated_secret"
	testConnectAcct  = "acct_1OwletlyMerchantAU"
	checkoutPayURL   = "https://checkout.stripe.com/c/pay/cs_test_a1"
	stripeTestNowUTC = 1796090400 // 2026-12-01T10:00:00Z
)

type stripeCall struct {
	Method string
	Path   string
	Form   url.Values // POST body, or the query string for GET / DELETE
	Header http.Header
}

type stripeRoute func(c stripeCall) (int, any)

type fakeStripe struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []stripeCall
	routes map[string]stripeRoute // "POST /v1/checkout/sessions"
}

func (f *fakeStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := stripeCall{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Form: r.URL.Query()}
	if r.Method == http.MethodPost {
		raw, _ := io.ReadAll(r.Body)
		form, err := url.ParseQuery(string(raw))
		if err != nil {
			f.t.Errorf("POST %s: body is not form-encoded: %v", r.URL.Path, err)
		}
		c.Form = form
	}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	route := f.routes[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if route == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"resource_missing","message":"No such route: ` + r.URL.Path + `"}}`))
		return
	}
	status, body := route(c)
	w.WriteHeader(status)
	switch b := body.(type) {
	case string:
		_, _ = w.Write([]byte(b))
	default:
		_ = json.NewEncoder(w).Encode(b)
	}
}

func (f *fakeStripe) on(method, path string, r stripeRoute) { f.routes[method+" "+path] = r }

func (f *fakeStripe) reply(method, path string, status int, body any) {
	f.on(method, path, func(stripeCall) (int, any) { return status, body })
}

func (f *fakeStripe) all() []stripeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stripeCall(nil), f.calls...)
}

func (f *fakeStripe) last() stripeCall {
	c := f.all()
	if len(c) == 0 {
		f.t.Fatal("no Stripe call was made")
	}
	return c[len(c)-1]
}

func (f *fakeStripe) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

type stripeEnv struct {
	fake *fakeStripe
	srv  *httptest.Server
	clk  *clock.Fixed
}

func newStripeEnv(t *testing.T) *stripeEnv {
	t.Helper()
	f := &fakeStripe{t: t, routes: map[string]stripeRoute{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &stripeEnv{fake: f, srv: srv, clk: clock.NewFixed(time.Unix(stripeTestNowUTC, 0).UTC())}
}

// provider builds the adapter through its registered factory (as the Hub does in live mode).
func (e *stripeEnv) provider(t *testing.T, extra map[string]string) *stripeProvider {
	t.Helper()
	creds := map[string]string{CredSecretKey: testStripeKey, CredWebhookSecret: testStripeHook, CredBaseURL: e.srv.URL}
	for k, v := range extra {
		creds[k] = v
	}
	f, ok := Adapters.Lookup(NameStripe)
	if !ok {
		t.Fatal("stripe adapter not registered")
	}
	p, err := f(ikit.Config{Name: NameStripe, Credentials: creds, Clock: e.clk, HTTP: e.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return p.(*stripeProvider)
}

// assertHeaders checks the headers every Stripe call carries; idem = expected Idempotency-Key ("" = absent);
// account = expected Stripe-Account ("" = absent).
func assertHeaders(t *testing.T, c stripeCall, idem, account string) {
	t.Helper()
	if got := c.Header.Get("Authorization"); got != "Bearer "+testStripeKey {
		t.Errorf("%s %s: Authorization %q", c.Method, c.Path, got)
	}
	if got := c.Header.Get("Stripe-Version"); got != StripeAPIVersion {
		t.Errorf("%s %s: Stripe-Version %q", c.Method, c.Path, got)
	}
	if got := c.Header.Get("Idempotency-Key"); got != idem {
		t.Errorf("%s %s: Idempotency-Key %q, want %q", c.Method, c.Path, got, idem)
	}
	if got := c.Header.Get("Stripe-Account"); got != account {
		t.Errorf("%s %s: Stripe-Account %q, want %q", c.Method, c.Path, got, account)
	}
	if c.Method == http.MethodPost && c.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("%s %s: Content-Type %q", c.Method, c.Path, c.Header.Get("Content-Type"))
	}
}

// assertForm checks form fields (want "" = the field must be absent).
func assertForm(t *testing.T, c stripeCall, want map[string]string) {
	t.Helper()
	for k, v := range want {
		got, present := c.Form[k]
		switch {
		case v == "" && present:
			t.Errorf("%s %s: field %s must be absent, got %v", c.Method, c.Path, k, got)
		case v != "" && (len(got) != 1 || got[0] != v):
			t.Errorf("%s %s: field %s = %v, want %q", c.Method, c.Path, k, got, v)
		}
	}
}

func openSession(id string) map[string]any {
	return map[string]any{"id": id, "object": "checkout.session", "url": checkoutPayURL, "status": "open",
		"payment_status": "unpaid", "mode": "payment", "amount_total": 125000, "currency": "usd", "client_reference_id": "order-1",
		"customer": nil, "subscription": nil, "payment_intent": nil, "created": stripeTestNowUTC, "expires_at": stripeTestNowUTC + 86400,
		"livemode": false, "metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerPayments, MetaReference: "order-1"}}
}

func charge(id, pi string, captured, refunded int64, extra map[string]any) map[string]any {
	ch := map[string]any{"id": id, "object": "charge", "amount": 125000, "amount_captured": captured, "amount_refunded": refunded,
		"refunded": refunded > 0 && refunded == captured, "disputed": false, "currency": "usd", "payment_intent": pi,
		"created": stripeTestNowUTC + 60, "balance_transaction": map[string]any{"id": "txn_1", "object": "balance_transaction",
			"amount": 191250, "fee": 5577, "net": 185673, "currency": "aud", "exchange_rate": 1.53, "type": "charge",
			"reporting_category": "charge", "created": stripeTestNowUTC + 60},
		"payment_method_details": map[string]any{"type": "card", "card": map[string]any{"brand": "visa", "last4": "4242", "exp_month": 12, "exp_year": 2029}}}
	for k, v := range extra {
		ch[k] = v
	}
	return ch
}

func paymentIntent(id, status string, ch map[string]any) map[string]any {
	pi := map[string]any{"id": id, "object": "payment_intent", "status": status, "amount": 125000, "amount_received": 0,
		"amount_capturable": 0, "currency": "usd", "customer": nil, "latest_charge": nil, "created": stripeTestNowUTC,
		"livemode": false, "metadata": map[string]string{MetaReference: "order-1"}}
	if ch != nil {
		pi["latest_charge"] = ch
		pi["amount_received"] = ch["amount_captured"]
	}
	if status == "requires_capture" {
		pi["amount_capturable"] = 125000
	}
	return pi
}

func stripePayReq(t *testing.T, ref string) PaymentRequest {
	return PaymentRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, ref, 1, ""), TenantID: tenantA, Owner: OwnerPayments,
		Purpose: PurposeOrderPrepayment, Reference: ref, Amount: money.New(125000, "USD"), Description: "Order " + ref,
		Payer: Payer{Name: "Ava", Email: "ava@shop.test"}, ReturnURL: "https://shop.test/ok?cs={CHECKOUT_SESSION_ID}",
		CancelURL: "https://shop.test/cancel", Metadata: map[string]string{"order_no": "SO-1"}}
}

// --- construction ------------------------------------------------------------------------------------------

func TestStripeConstruction(t *testing.T) {
	f, _ := Adapters.Lookup(NameStripe)
	build := func(creds map[string]string) (Provider, error) {
		return f(ikit.Config{Name: NameStripe, Credentials: creds})
	}
	if _, err := build(nil); err == nil || apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := build(map[string]string{CredSecretKey: "pk_test_publishable"}); err == nil {
		t.Fatal("a publishable key must be refused")
	}
	if _, err := build(map[string]string{CredSecretKey: "sk_live_x"}); !errors.Is(err, ErrLiveGated) {
		t.Fatalf("live key without live_enabled: %v", err)
	}
	if p, err := build(map[string]string{CredSecretKey: "rk_live_x", CredLiveEnabled: "true"}); err != nil || p.Mode() != ModeLive {
		t.Fatalf("gated live: %v", err)
	}
	if _, err := build(map[string]string{CredSecretKey: "sk_test_x", CredAccountID: "cus_123"}); err == nil {
		t.Fatal("account_id must be acct_…")
	}
	p, err := build(map[string]string{CredSecretKey: "rk_test_x", CredAPIVersion: "2025-01-27.acacia"})
	if err != nil || p.Mode() != ModeTest {
		t.Fatal(err)
	}
	sp := p.(*stripeProvider)
	if sp.base != StripeAPIBase || sp.version != "2025-01-27.acacia" {
		t.Fatalf("defaults %s %s", sp.base, sp.version)
	}
	caps := p.Capabilities()
	if !caps.AuthCapture || !caps.Recurring || !caps.SignedWebhooks || !caps.Connect || !caps.HostedCheckout || !caps.ThreeDS ||
		!caps.RefundPartial || caps.ManualRefunds || !caps.Settlements || caps.ConfirmRequired || !caps.SupportsCurrency("aud") {
		t.Fatalf("capabilities %+v", caps)
	}
	if _, ok := AsAccounts(p); !ok {
		t.Fatal("stripe implements Accounts")
	}
	if s := sp.creds.String(); strings.Contains(s, "rk_test_x") {
		t.Fatalf("credentials leak: %s", s)
	}
}

// --- payments ------------------------------------------------------------------------------------------------

func TestStripeCreatePaymentCheckoutSession(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, openSession("cs_test_a1"))
	p := e.provider(t, nil)
	req := stripePayReq(t, "order-1")
	req.ExpiresAt = e.clk.Now().Add(2 * time.Hour)
	a, err := p.CreatePayment(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "cs_test_a1" || a.Status != StatusRequiresAction || a.NextAction != (NextAction{Type: NextActionRedirect, URL: checkoutPayURL}) ||
		a.Mode != ModeTest || a.Amount != money.New(125000, "USD") || a.Reference != "order-1" || a.ExpiresAt == nil || a.PaymentID != "" {
		t.Fatalf("attempt %+v", a)
	}
	c := e.fake.last()
	if c.Method != http.MethodPost || c.Path != "/v1/checkout/sessions" {
		t.Fatalf("call %s %s", c.Method, c.Path)
	}
	assertHeaders(t, c, req.IdempotencyKey, "")
	assertForm(t, c, map[string]string{
		"mode": "payment", "success_url": req.ReturnURL, "cancel_url": req.CancelURL, "client_reference_id": "order-1",
		"line_items[0][quantity]": "1", "line_items[0][price_data][currency]": "usd",
		"line_items[0][price_data][unit_amount]": "125000", "line_items[0][price_data][product_data][name]": "Order order-1",
		"customer_email": "ava@shop.test", "customer": "",
		"metadata[owletly_tenant]": tenantA.String(), "metadata[owletly_owner]": OwnerPayments, "metadata[owletly_purpose]": PurposeOrderPrepayment,
		"metadata[owletly_ref]": "order-1", "metadata[order_no]": "SO-1",
		"payment_intent_data[metadata][owletly_tenant]": tenantA.String(), "payment_intent_data[metadata][owletly_ref]": "order-1",
		"payment_intent_data[description]": "Order order-1", "payment_intent_data[capture_method]": "",
		"payment_intent_data[application_fee_amount]": "", "expires_at": "1796097600",
	})
	// card data never travels through Owletly: no card fields in the request
	for k := range c.Form {
		if strings.Contains(k, "card") || strings.Contains(k, "payment_method_data") {
			t.Fatalf("card field %s sent to Stripe", k)
		}
	}
}

func TestStripeCreatePaymentConnectAndLines(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, openSession("cs_test_c1"))
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	req := stripePayReq(t, "order-2")
	req.Amount = money.New(3500, "AUD")
	req.LineItems = []LineItem{{Name: "Tee", Quantity: 2, UnitAmount: money.New(1000, "AUD")}, {Name: "Cap", Quantity: 1, UnitAmount: money.New(1500, "AUD")}}
	req.CaptureMethod = CaptureManual
	req.CustomerID = "cus_123"
	if _, err := p.CreatePayment(ctx, req); err != nil {
		t.Fatal(err)
	}
	c := e.fake.last()
	assertHeaders(t, c, req.IdempotencyKey, testConnectAcct) // direct charge on the merchant's connected account
	assertForm(t, c, map[string]string{
		"line_items[0][quantity]": "2", "line_items[0][price_data][unit_amount]": "1000", "line_items[0][price_data][currency]": "aud",
		"line_items[0][price_data][product_data][name]": "Tee", "line_items[1][quantity]": "1", "line_items[1][price_data][unit_amount]": "1500",
		"line_items[1][price_data][product_data][name]": "Cap", "payment_intent_data[application_fee_amount]": "", // D-587
		"payment_intent_data[capture_method]": "manual", "customer": "cus_123", "customer_email": "",
	})

	// validation happens before any call
	e.fake.reset()
	bad := stripePayReq(t, "order-3")
	bad.IdempotencyKey = "not-a-key"
	if _, err := p.CreatePayment(ctx, bad); err == nil {
		t.Fatal("missing idempotency key accepted")
	}
	plat := e.provider(t, nil)
	if n := len(e.fake.all()); n != 0 {
		t.Fatalf("%d calls for invalid requests", n)
	}
	// a session without a URL is refused
	noURL := openSession("cs_test_nourl")
	noURL["url"] = nil
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, noURL)
	if _, err := plat.CreatePayment(ctx, stripePayReq(t, "order-5")); !errors.Is(err, ErrRejected) {
		t.Fatalf("no URL: %v", err)
	}
}

func TestStripeRetrieve(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil)

	paid := openSession("cs_test_paid")
	paid["status"], paid["payment_status"], paid["url"] = "complete", "paid", nil
	paid["payment_intent"] = paymentIntent("pi_1", "succeeded", charge("ch_1", "pi_1", 125000, 0, nil))
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_test_paid", 200, paid)
	a, err := p.Retrieve(ctx, "cs_test_paid")
	if err != nil {
		t.Fatal(err)
	}
	c := e.fake.last()
	assertHeaders(t, c, "", "")
	assertForm(t, c, map[string]string{"expand[]": "payment_intent.latest_charge.balance_transaction"})
	if a.ID != "cs_test_paid" || a.PaymentID != "pi_1" || a.ChargeID != "ch_1" || a.Status != StatusCaptured ||
		a.AmountCaptured.Minor != 125000 || a.NextAction.Type != NextActionNone || a.CapturedAt == nil {
		t.Fatalf("paid session %+v", a)
	}
	if a.PaymentMethod == nil || a.PaymentMethod.Brand != "visa" || a.PaymentMethod.Last4 != "4242" || a.PaymentMethod.ExpYear != 2029 {
		t.Fatalf("method %+v", a.PaymentMethod)
	}
	// fee and settlement in the settlement currency, presentment amount kept (ADR-0021 §9)
	if a.Fee == nil || *a.Fee != money.New(5577, "AUD") || a.Settlement == nil || a.Settlement.Net != money.New(185673, "AUD") ||
		a.Settlement.ExchangeRate != "1.53" || a.Amount != money.New(125000, "USD") {
		t.Fatalf("fees %+v %+v", a.Fee, a.Settlement)
	}

	cases := map[string]struct {
		session func() map[string]any
		want    string
	}{
		"open":    {func() map[string]any { return openSession("cs_x") }, StatusRequiresAction},
		"expired": {func() map[string]any { s := openSession("cs_x"); s["status"], s["url"] = "expired", nil; return s }, StatusExpired},
		"async":   {func() map[string]any { s := openSession("cs_x"); s["status"], s["url"] = "complete", nil; return s }, StatusRequiresAction},
		"no_pay": {func() map[string]any {
			s := openSession("cs_x")
			s["status"], s["payment_status"] = "complete", "no_payment_required"
			return s
		}, StatusCaptured},
		"authed": {func() map[string]any {
			s := openSession("cs_x")
			s["status"], s["payment_intent"] = "complete", paymentIntent("pi_2", "requires_capture", nil)
			return s
		}, StatusAuthorised},
		"canceled": {func() map[string]any {
			s := openSession("cs_x")
			s["payment_intent"] = paymentIntent("pi_2", "canceled", nil)
			return s
		}, StatusVoided},
		"partial": {func() map[string]any {
			s := openSession("cs_x")
			s["payment_intent"] = paymentIntent("pi_2", "succeeded", charge("ch_2", "pi_2", 125000, 5000, nil))
			return s
		}, StatusPartiallyRefunded},
		"refunded": {func() map[string]any {
			s := openSession("cs_x")
			s["payment_intent"] = paymentIntent("pi_2", "succeeded", charge("ch_2", "pi_2", 125000, 125000, nil))
			return s
		}, StatusRefunded},
		"disputed": {func() map[string]any {
			s := openSession("cs_x")
			s["payment_intent"] = paymentIntent("pi_2", "succeeded", charge("ch_2", "pi_2", 125000, 0, map[string]any{"disputed": true}))
			return s
		}, StatusDisputed},
		"failed_try": {func() map[string]any {
			s := openSession("cs_x")
			pi := paymentIntent("pi_2", "requires_payment_method", nil)
			pi["last_payment_error"] = map[string]any{"code": "card_declined", "decline_code": "insufficient_funds", "message": "Your card has insufficient funds."}
			s["payment_intent"] = pi
			return s
		}, StatusRequiresAction},
	}
	for name, c := range cases {
		e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_x", 200, c.session())
		got, err := p.Retrieve(ctx, "cs_x")
		if err != nil || got.Status != c.want {
			t.Errorf("%s: status %q (%v), want %q", name, got.Status, err, c.want)
		}
		if name == "failed_try" && got.FailureCode != "insufficient_funds" {
			t.Errorf("failed try: failure code %q", got.FailureCode)
		}
		if name == "open" && got.NextAction.URL != checkoutPayURL {
			t.Errorf("open session keeps its URL: %+v", got.NextAction)
		}
		// BUG-1006: only a session with nothing to pay says nothing was charged (payments closes over it; never over a
		// paid record that merely lacks its amount)
		if got.NothingCharged != (name == "no_pay") {
			t.Errorf("%s: nothing_charged %v", name, got.NothingCharged)
		}
	}

	// subscription-mode session: no PaymentIntent, a subscription
	sub := openSession("cs_sub")
	sub["mode"], sub["status"], sub["payment_status"], sub["subscription"], sub["customer"] = "subscription", "complete", "paid", "sub_1", "cus_1"
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_sub", 200, sub)
	if got, _ := p.Retrieve(ctx, "cs_sub"); got.Status != StatusCaptured || got.SubscriptionID != "sub_1" || got.CustomerID != "cus_1" {
		t.Errorf("subscription session %+v", got)
	}

	// a PaymentIntent by id
	e.fake.reply(http.MethodGet, "/v1/payment_intents/pi_9", 200, paymentIntent("pi_9", "requires_capture", nil))
	got, err := p.Retrieve(ctx, "pi_9")
	if err != nil || got.ID != "pi_9" || got.Status != StatusAuthorised {
		t.Fatalf("pi %+v %v", got, err)
	}
	assertForm(t, e.fake.last(), map[string]string{"expand[]": "latest_charge.balance_transaction"})

	// unknown id shapes never reach Stripe
	e.fake.reset()
	if _, err := p.Retrieve(ctx, "ch_123"); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestStripeCaptureAndVoid(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	authed := openSession("cs_auth")
	authed["status"], authed["url"], authed["payment_intent"] = "complete", nil, paymentIntent("pi_a", "requires_capture", nil)
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_auth", 200, authed)
	e.fake.on(http.MethodPost, "/v1/payment_intents/pi_a/capture", func(c stripeCall) (int, any) {
		return 200, paymentIntent("pi_a", "succeeded", charge("ch_a", "pi_a", 80000, 0, nil))
	})
	k := key(t, PurposeOrderPrepayment, "order-1", 1, "capture")
	part := money.New(80000, "USD")
	a, err := p.Capture(ctx, CaptureRequest{ID: "cs_auth", Amount: &part, IdempotencyKey: k})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "cs_auth" || a.PaymentID != "pi_a" || a.Status != StatusCaptured || a.AmountCaptured.Minor != 80000 {
		t.Fatalf("captured %+v", a)
	}
	c := e.fake.last()
	assertHeaders(t, c, k, testConnectAcct)
	assertForm(t, c, map[string]string{"amount_to_capture": "80000", "expand[]": "latest_charge.balance_transaction"})

	// capture validation and states
	if _, err := p.Capture(ctx, CaptureRequest{ID: "cs_auth", IdempotencyKey: ""}); err == nil {
		t.Fatal("capture without key")
	}
	big := money.New(125001, "USD")
	if _, err := p.Capture(ctx, CaptureRequest{ID: "cs_auth", Amount: &big, IdempotencyKey: k}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("over-capture: %v", err)
	}
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_open", 200, openSession("cs_open"))
	if _, err := p.Capture(ctx, CaptureRequest{ID: "cs_open", IdempotencyKey: k}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("capture open session: %v", err)
	}
	paid := openSession("cs_paid")
	paid["status"], paid["payment_intent"] = "complete", paymentIntent("pi_p", "succeeded", charge("ch_p", "pi_p", 125000, 0, nil))
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_paid", 200, paid)
	e.fake.reset()
	if got, err := p.Capture(ctx, CaptureRequest{ID: "cs_paid", IdempotencyKey: k}); err != nil || got.Status != StatusCaptured || len(e.fake.all()) != 1 {
		t.Fatalf("capture of a captured payment must not POST: %+v %v %d", got, err, len(e.fake.all()))
	}

	// void: an open session expires, an authorisation is canceled
	exp := openSession("cs_open")
	exp["status"], exp["url"] = "expired", nil
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions/cs_open/expire", 200, exp)
	vk := key(t, PurposeOrderPrepayment, "order-1", 1, "void")
	v, err := p.Void(ctx, VoidRequest{ID: "cs_open", IdempotencyKey: vk})
	if err != nil || v.Status != StatusExpired {
		t.Fatalf("expire %+v %v", v, err)
	}
	assertHeaders(t, e.fake.last(), vk, testConnectAcct)
	e.fake.reply(http.MethodPost, "/v1/payment_intents/pi_a/cancel", 200, paymentIntent("pi_a", "canceled", nil))
	v, err = p.Void(ctx, VoidRequest{ID: "cs_auth", Reason: "requested_by_customer", IdempotencyKey: vk})
	if err != nil || v.Status != StatusVoided || v.ID != "cs_auth" {
		t.Fatalf("cancel %+v %v", v, err)
	}
	c = e.fake.last()
	if c.Path != "/v1/payment_intents/pi_a/cancel" {
		t.Fatalf("void path %s", c.Path)
	}
	assertForm(t, c, map[string]string{"cancellation_reason": "requested_by_customer"})
	if _, err := p.Void(ctx, VoidRequest{ID: "cs_paid", IdempotencyKey: vk}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("void captured: %v", err)
	}
}

func TestStripeRefund(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	e.fake.on(http.MethodPost, "/v1/refunds", func(c stripeCall) (int, any) {
		return 200, map[string]any{"id": "re_1", "object": "refund", "amount": 5000, "currency": "usd", "status": "pending",
			"payment_intent": c.Form.Get("payment_intent"), "created": stripeTestNowUTC}
	})
	rk := key(t, PurposeOrderPrepayment, "order-1", 1, "refund-1")
	r, err := p.Refund(ctx, RefundRequest{PaymentID: "pi_1", Amount: money.New(5000, "USD"), Reason: "requested_by_customer", IdempotencyKey: rk})
	if err != nil || r.ID != "re_1" || r.Status != RefundPending || r.Amount != money.New(5000, "USD") || r.PaymentID != "pi_1" {
		t.Fatalf("refund %+v %v", r, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, rk, "")
	assertForm(t, c, map[string]string{"payment_intent": "pi_1", "amount": "5000", "reason": "requested_by_customer", "metadata[owletly_reason]": ""})

	// a free-text reason travels as metadata; a session id is resolved to its PaymentIntent first
	paid := openSession("cs_paid")
	paid["status"], paid["payment_intent"] = "complete", paymentIntent("pi_p", "succeeded", charge("ch_p", "pi_p", 125000, 0, nil))
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_paid", 200, paid)
	e.fake.reset()
	r, err = p.Refund(ctx, RefundRequest{PaymentID: "cs_paid", Amount: money.New(5000, "USD"), Reason: "wrong size", IdempotencyKey: rk})
	if err != nil || r.PaymentID != "cs_paid" {
		t.Fatalf("refund by session %+v %v", r, err)
	}
	calls := e.fake.all()
	if len(calls) != 2 || calls[0].Method != http.MethodGet || calls[1].Path != "/v1/refunds" {
		t.Fatalf("calls %+v", calls)
	}
	assertForm(t, calls[1], map[string]string{"payment_intent": "pi_p", "reason": "", "metadata[owletly_reason]": "wrong size"})

	for name, req := range map[string]RefundRequest{
		"no key":   {PaymentID: "pi_1", Amount: money.New(1, "USD")},
		"zero":     {PaymentID: "pi_1", Amount: money.New(0, "USD"), IdempotencyKey: rk},
		"currency": {PaymentID: "cs_paid", Amount: money.New(100, "EUR"), IdempotencyKey: rk},
	} {
		if _, err := p.Refund(ctx, req); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	open := openSession("cs_open")
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_open", 200, open)
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: "cs_open", Amount: money.New(1, "USD"), IdempotencyKey: rk}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("refund of an unpaid session: %v", err)
	}
	for st, want := range map[string]string{"succeeded": RefundSucceeded, "failed": RefundFailed, "canceled": RefundFailed, "requires_action": RefundPending} {
		if got := refundStatus(st); got != want {
			t.Errorf("refundStatus(%s) = %s", st, got)
		}
	}
}

func TestStripeErrorMapping(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	cases := []struct {
		status int
		body   string
		check  func(error) bool
	}{
		{402, `{"error":{"type":"card_error","code":"card_declined","decline_code":"stolen_card","message":"Your card was declined."}}`,
			func(err error) bool {
				e, _ := apperr.As(err)
				return errors.Is(err, ErrDeclined) && e != nil && e.Meta["decline_code"] == "stolen_card"
			}},
		{400, `{"error":{"type":"idempotency_error","message":"Keys for idempotent requests can only be used with the same parameters"}}`,
			func(err error) bool { return errors.Is(err, ErrIdempotencyConflict) }},
		{404, `{"error":{"type":"invalid_request_error","code":"resource_missing","message":"No such checkout.session"}}`, apperr.IsNotFound},
		{401, `{"error":{"type":"invalid_request_error","message":"Invalid API Key provided"}}`,
			func(err error) bool {
				return apperr.From(err).Code == "integration_not_configured" && !strings.Contains(err.Error(), testStripeKey)
			}},
		// a key without access to one connected account (e.g. one created in Stripe's other mode): still not_configured,
		// but its status and Stripe's code tell it from a rejected key (BUG-1005)
		{403, `{"error":{"type":"invalid_request_error","code":"account_invalid","message":"The provided key does not have access to account 'acct_T'"}}`,
			func(err error) bool {
				e := apperr.From(err)
				return e.Code == "integration_not_configured" && e.Meta["http_status"] == http.StatusForbidden && e.Meta["provider_code"] == "account_invalid"
			}},
		{429, `{"error":{"type":"rate_limit_error"}}`, IsRetryable},
		{500, `{"error":{"type":"api_error"}}`, IsRetryable},
		{409, `{"error":{"type":"idempotency_error","code":"idempotency_key_in_use"}}`, IsRetryable},
		{400, `{"error":{"type":"invalid_request_error","param":"line_items","message":"Invalid array"}}`,
			func(err error) bool { return errors.Is(err, ErrRejected) }},
		{200, `not json`, IsRetryable},
	}
	for i, c := range cases {
		e.fake.reply(http.MethodPost, "/v1/checkout/sessions", c.status, c.body)
		_, err := p.CreatePayment(ctx, stripePayReq(t, "err"))
		if err == nil || !c.check(err) {
			t.Errorf("case %d (HTTP %d): %v", i, c.status, err)
		}
	}
	// transport failure
	e.srv.Close()
	if _, err := p.CreatePayment(ctx, stripePayReq(t, "down")); !IsRetryable(err) {
		t.Fatalf("server down: %v", err)
	}
}
