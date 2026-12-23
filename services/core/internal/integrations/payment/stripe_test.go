package payment

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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
	f, ok := Lookup(NameStripe)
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
	f, _ := Lookup(NameStripe)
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

// --- Flow A: Stripe Billing ------------------------------------------------------------------------------------

func stripeSub(status string, cancelAtEnd bool) map[string]any {
	return map[string]any{"id": "sub_1", "object": "subscription", "customer": "cus_1", "status": status,
		"current_period_start": stripeTestNowUTC, "current_period_end": stripeTestNowUTC + 30*86400, "trial_end": nil,
		"cancel_at_period_end": cancelAtEnd, "canceled_at": nil, "latest_invoice": "in_1",
		"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling, "owletly_plan": "growth"},
		"items": map[string]any{"data": []any{map[string]any{"price": map[string]any{"id": "price_1", "unit_amount": 4900,
			"currency": "aud", "nickname": "Owletly Growth", "lookup_key": "growth_monthly", "recurring": map[string]any{"interval": "month", "interval_count": 1},
			"metadata": map[string]string{"owletly_plan": "growth"}}}}}}
}

func TestStripeBillingCalls(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil) // the team's platform account: no Stripe-Account

	e.fake.reply(http.MethodPost, "/v1/customers", 200, map[string]any{"id": "cus_1", "object": "customer", "name": "Dhaka Threads",
		"email": "owner@shop.test", "created": stripeTestNowUTC})
	ck := key(t, PurposeCustomer, "tenant-a", 1, "")
	cust, err := p.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: ck, TenantID: tenantA, Reference: "tenant-a", Name: "Dhaka Threads",
		Email: "owner@shop.test", Phone: "+61400000000", InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if err != nil || cust.ID != "cus_1" || cust.Email != "owner@shop.test" {
		t.Fatalf("customer %+v %v", cust, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, ck, "")
	// the seller's legal line goes on every invoice Stripe issues to this customer (beta E15)
	assertForm(t, c, map[string]string{"name": "Dhaka Threads", "email": "owner@shop.test", "phone": "+61400000000",
		"invoice_settings[footer]": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901.",
		"metadata[owletly_tenant]": tenantA.String(), "metadata[owletly_owner]": OwnerBilling, "metadata[owletly_ref]": "tenant-a"})

	// the ABN recorded later in ops: the customer's footer is replaced in place, no idempotency key (the update is
	// idempotent by content) and the reply's footer is read back
	e.fake.reply(http.MethodPost, "/v1/customers/cus_1", 200, map[string]any{"id": "cus_1", "object": "customer", "name": "Dhaka Threads",
		"email": "owner@shop.test", "created": stripeTestNowUTC, "invoice_settings": map[string]any{"footer": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."}})
	upd, err := p.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: "cus_1", InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if err != nil || upd.ID != "cus_1" || upd.InvoiceFooter != "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901." {
		t.Fatalf("update customer %+v %v", upd, err)
	}
	c = e.fake.last()
	if c.Path != "/v1/customers/cus_1" || c.Header.Get("Idempotency-Key") != "" {
		t.Fatalf("update customer call %s idempotency %q", c.Path, c.Header.Get("Idempotency-Key"))
	}
	assertForm(t, c, map[string]string{"invoice_settings[footer]": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if _, err := p.UpdateCustomer(ctx, UpdateCustomerRequest{InvoiceFooter: "x"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("update without a customer id: %v", err)
	}

	sess := openSession("cs_sub")
	sess["mode"], sess["customer"], sess["url"] = "subscription", "cus_1", "https://checkout.stripe.com/c/pay/cs_sub"
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, sess)
	sk := key(t, PurposeSubscription, "tenant-a", 1, "")
	chk := SubscriptionCheckoutRequest{IdempotencyKey: sk, TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: "cus_1",
		Price: Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth}, TrialDays: 14,
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"}
	a, err := p.CreateSubscriptionCheckout(ctx, chk)
	if err != nil || a.NextAction.URL != "https://checkout.stripe.com/c/pay/cs_sub" || a.CustomerID != "cus_1" {
		t.Fatalf("subscription checkout %+v %v", a, err)
	}
	c = e.fake.last()
	assertHeaders(t, c, sk, "")
	assertForm(t, c, map[string]string{"mode": "subscription", "customer": "cus_1", "success_url": chk.SuccessURL, "cancel_url": chk.CancelURL,
		"client_reference_id": "sub-1", "line_items[0][quantity]": "1", "line_items[0][price_data][currency]": "aud",
		"line_items[0][price_data][unit_amount]": "4900", "line_items[0][price_data][recurring][interval]": "month",
		"line_items[0][price_data][recurring][interval_count]": "1", "line_items[0][price_data][product_data][name]": "Owletly Growth",
		"line_items[0][price_data][product_data][metadata][owletly_plan]": "growth", "line_items[0][price]": "",
		"subscription_data[trial_period_days]": "14", "subscription_data[metadata][owletly_tenant]": tenantA.String(),
		"subscription_data[metadata][owletly_plan]": "growth", "metadata[owletly_owner]": OwnerBilling, "metadata[owletly_purpose]": PurposeSubscription})
	// a dashboard price id instead of inline price_data
	chk.Price.ProviderPriceID, chk.TrialDays = "price_growth", 0
	if _, err := p.CreateSubscriptionCheckout(ctx, chk); err != nil {
		t.Fatal(err)
	}
	assertForm(t, e.fake.last(), map[string]string{"line_items[0][price]": "price_growth", "line_items[0][price_data][currency]": "",
		"subscription_data[trial_period_days]": ""})
	bad := chk
	bad.CustomerID = ""
	if _, err := p.CreateSubscriptionCheckout(ctx, bad); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("no customer: %v", err)
	}

	e.fake.reply(http.MethodGet, "/v1/subscriptions/sub_1", 200, stripeSub("past_due", false))
	sub, err := p.RetrieveSubscription(ctx, "sub_1")
	if err != nil || sub.Status != SubscriptionPastDue || sub.CustomerID != "cus_1" || sub.LatestInvoiceID != "in_1" || sub.Price == nil ||
		sub.Price.Code != "growth" || sub.Price.Amount != money.New(4900, "AUD") || sub.Price.Interval != IntervalMonth ||
		sub.CurrentPeriodEnd == nil || sub.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	assertHeaders(t, e.fake.last(), "", "")

	e.fake.reply(http.MethodPost, "/v1/subscriptions/sub_1", 200, stripeSub("active", true))
	xk := key(t, PurposeSubscription, "tenant-a", 1, "cancel")
	got, err := p.CancelSubscription(ctx, CancelSubscriptionRequest{ID: "sub_1", AtPeriodEnd: true, IdempotencyKey: xk})
	if err != nil || !got.CancelAtPeriodEnd || got.Status != SubscriptionActive {
		t.Fatalf("cancel at period end %+v %v", got, err)
	}
	assertHeaders(t, e.fake.last(), xk, "")
	assertForm(t, e.fake.last(), map[string]string{"cancel_at_period_end": "true"})
	e.fake.reply(http.MethodDelete, "/v1/subscriptions/sub_1", 200, stripeSub("canceled", false))
	if got, err := p.CancelSubscription(ctx, CancelSubscriptionRequest{ID: "sub_1", IdempotencyKey: xk}); err != nil || got.Status != SubscriptionCanceled {
		t.Fatalf("cancel now %+v %v", got, err)
	}
	if c := e.fake.last(); c.Method != http.MethodDelete || c.Path != "/v1/subscriptions/sub_1" {
		t.Fatalf("cancel now call %s %s", c.Method, c.Path)
	}
	e.fake.reset()
	if _, err := p.RetrieveSubscription(ctx, "in_1"); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatal("non-subscription ids never reach Stripe")
	}

	e.fake.reply(http.MethodPost, "/v1/billing_portal/sessions", 200, map[string]any{"id": "bps_1", "url": "https://billing.stripe.com/p/session/test_1"})
	ps, err := p.CustomerPortal(ctx, PortalRequest{CustomerID: "cus_1", ReturnURL: "https://console.test/billing"})
	if err != nil || ps.URL != "https://billing.stripe.com/p/session/test_1" {
		t.Fatalf("portal %+v %v", ps, err)
	}
	assertForm(t, e.fake.last(), map[string]string{"customer": "cus_1", "return_url": "https://console.test/billing"})
	if _, err := p.CustomerPortal(ctx, PortalRequest{ReturnURL: "https://console.test"}); err == nil {
		t.Fatal("portal without customer")
	}

	for st, want := range map[string]string{"trialing": SubscriptionTrialing, "unpaid": SubscriptionUnpaid, "incomplete_expired": SubscriptionCanceled,
		"incomplete": SubscriptionIncomplete, "paused": SubscriptionIncomplete} {
		if got := subStatus(st); got != want {
			t.Errorf("subStatus(%s) = %s", st, got)
		}
	}
}

// --- Flow B onboarding: Stripe Connect ------------------------------------------------------------------------

func TestStripeConnectCalls(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	// even when a connected account is configured, onboarding calls run on the platform account
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	acc, ok := AsAccounts(p)
	if !ok {
		t.Fatal("Accounts")
	}
	acct := map[string]any{"id": "acct_new", "object": "account", "type": "standard", "country": "AU", "email": "m@shop.test", "default_currency": "aud",
		"charges_enabled": false, "payouts_enabled": false, "details_submitted": false,
		"requirements": map[string]any{"currently_due": []string{"external_account", "business_profile.url"}},
		"controller":   standardController()}
	e.fake.reply(http.MethodPost, "/v1/accounts", 200, acct)
	ak := key(t, PurposeAccount, "tenant-a", 1, "")
	a, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: ak, TenantID: tenantA, Reference: "tenant-a", Country: "au",
		Email: "m@shop.test", BusinessName: "Sydney Threads"})
	if err != nil || a.ID != "acct_new" || a.Ready() || a.DefaultCurrency != "AUD" || len(a.CurrentlyDue) != 2 || !a.MerchantOwned() ||
		a.Type != "standard" || a.Controller == nil || *a.Controller != MerchantOwnedController {
		t.Fatalf("account %+v %v", a, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, ak, "")
	// the merchant's OWN full Stripe account (D-587, BUG-0565): the Standard controller properties, never type=express
	assertForm(t, c, map[string]string{"type": "", "country": "AU", "email": "m@shop.test", "business_profile[name]": "Sydney Threads",
		"controller[losses][payments]": "stripe", "controller[fees][payer]": "account", "controller[requirement_collection]": "stripe",
		"controller[stripe_dashboard][type]":     "full",
		"capabilities[card_payments][requested]": "true", "capabilities[transfers][requested]": "true",
		"metadata[owletly_tenant]": tenantA.String(), "metadata[owletly_purpose]": PurposeAccount})
	for k := range c.Form {
		if strings.Contains(k, "application_fee") || strings.Contains(k, "tos_acceptance") || strings.HasPrefix(k, "type") {
			t.Fatalf("platform-side field %s sent on account creation", k)
		}
	}
	if _, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: ak, Country: "Australia"}); err == nil {
		t.Fatal("country must be alpha-2")
	}

	e.fake.reply(http.MethodPost, "/v1/account_links", 200, map[string]any{"object": "account_link",
		"url": "https://connect.stripe.com/setup/e/acct_new/abc", "expires_at": stripeTestNowUTC + 300})
	link, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: "acct_new", RefreshURL: "https://console.test/payments/refresh",
		ReturnURL: "https://console.test/payments/done"})
	if err != nil || !strings.HasPrefix(link.URL, "https://connect.stripe.com/") || link.ExpiresAt.Unix() != stripeTestNowUTC+300 {
		t.Fatalf("link %+v %v", link, err)
	}
	c = e.fake.last()
	assertHeaders(t, c, "", "")
	assertForm(t, c, map[string]string{"account": "acct_new", "type": "account_onboarding",
		"refresh_url": "https://console.test/payments/refresh", "return_url": "https://console.test/payments/done"})

	acct["charges_enabled"], acct["payouts_enabled"], acct["details_submitted"] = true, true, true
	acct["requirements"] = map[string]any{"currently_due": []string{}}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, acct)
	got, err := acc.RetrieveAccount(ctx, "acct_new")
	if err != nil || !got.Ready() || !got.DetailsSubmitted || !got.PayoutsEnabled {
		t.Fatalf("retrieve %+v %v", got, err)
	}
	assertHeaders(t, e.fake.last(), "", "")
	// a legacy Express account (the platform carries its losses) is never Ready, even with charges enabled; an
	// account connected by OAuth reports only type=standard and controller.type=account — merchant-owned
	express := map[string]any{}
	for k, v := range acct {
		express[k] = v
	}
	express["type"], express["controller"] = "express", map[string]any{"type": "application", "is_controller": true,
		"losses": map[string]any{"payments": "application"}, "fees": map[string]any{"payer": "application_express"},
		"requirement_collection": "stripe", "stripe_dashboard": map[string]any{"type": "express"}}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || got.Ready() || got.MerchantOwned() || !got.ChargesEnabled ||
		got.Controller == nil || got.Controller.LossesPayments != "application" {
		t.Fatalf("express account %+v %v", got, err)
	}
	express["type"], express["controller"] = "standard", map[string]any{"type": "account", "is_controller": false}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || !got.Ready() || got.Controller != nil {
		t.Fatalf("oauth standard account %+v %v", got, err)
	}
	// nothing reported at all: unknown configuration, refused (fail closed)
	delete(express, "type")
	delete(express, "controller")
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || got.Ready() {
		t.Fatalf("unknown configuration %+v %v", got, err)
	}
	e.fake.reset()
	if _, err := acc.RetrieveAccount(ctx, "cus_1"); !apperr.IsNotFound(err) {
		t.Fatal("bad account id")
	}
	if _, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: "x"}); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatal("bad link account id")
	}
}

// --- settlements ------------------------------------------------------------------------------------------------

func TestStripeSettlements(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	e.fake.reply(http.MethodGet, "/v1/payouts", 200, map[string]any{"object": "list", "has_more": false, "data": []any{
		map[string]any{"id": "po_1", "object": "payout", "amount": 9000, "currency": "aud", "status": "paid",
			"arrival_date": stripeTestNowUTC + 2*86400, "created": stripeTestNowUTC}}})
	page := 0
	e.fake.on(http.MethodGet, "/v1/balance_transactions", func(c stripeCall) (int, any) {
		page++
		if page == 1 {
			if c.Form.Get("starting_after") != "" {
				t.Errorf("first page with starting_after")
			}
			return 200, map[string]any{"object": "list", "has_more": true, "data": []any{
				map[string]any{"id": "txn_c1", "amount": 10000, "fee": 320, "net": 9680, "currency": "aud", "type": "charge", "reporting_category": "charge",
					"source": map[string]any{"id": "ch_1", "object": "charge", "payment_intent": "pi_1"}},
				map[string]any{"id": "txn_r1", "amount": -500, "fee": 0, "net": -500, "currency": "aud", "type": "refund", "reporting_category": "refund",
					"source": map[string]any{"id": "re_1", "object": "refund", "payment_intent": "pi_1"}},
			}}
		}
		if c.Form.Get("starting_after") != "txn_r1" {
			t.Errorf("second page starting_after %q", c.Form.Get("starting_after"))
		}
		return 200, map[string]any{"object": "list", "has_more": false, "data": []any{
			map[string]any{"id": "txn_d1", "amount": -150, "fee": 0, "net": -150, "currency": "aud", "type": "adjustment", "reporting_category": "dispute",
				"source": map[string]any{"id": "du_1", "object": "dispute", "payment_intent": "pi_2"}},
			map[string]any{"id": "txn_f1", "amount": -30, "fee": 0, "net": -30, "currency": "aud", "type": "stripe_fee", "reporting_category": "fee", "source": nil},
			map[string]any{"id": "txn_po", "amount": -9000, "fee": 0, "net": -9000, "currency": "aud", "type": "payout", "source": "po_1"},
		}}
	})
	from, to := e.clk.Now().Add(-7*24*time.Hour), e.clk.Now()
	sts, err := p.ListSettlements(ctx, SettlementQuery{From: from, To: to})
	if err != nil || len(sts) != 1 {
		t.Fatalf("settlements %v %v", sts, err)
	}
	st := sts[0]
	if st.ID != "po_1" || st.Status != "paid" || st.Net != money.New(9000, "AUD") || st.Gross != money.New(9320, "AUD") ||
		st.Fees != money.New(320, "AUD") || len(st.Lines) != 4 || st.ArrivalDate.Unix() != stripeTestNowUTC+2*86400 {
		t.Fatalf("settlement %+v", st)
	}
	wantTypes := []string{LineCharge, LineRefund, LineDispute, LineFee}
	for i, l := range st.Lines {
		if l.Type != wantTypes[i] {
			t.Errorf("line %d type %s, want %s", i, l.Type, wantTypes[i])
		}
	}
	if st.Lines[0].PaymentID != "pi_1" || st.Lines[0].SourceID != "ch_1" || st.Lines[0].Fee.Minor != 320 || st.Lines[2].PaymentID != "pi_2" {
		t.Fatalf("lines %+v", st.Lines)
	}
	calls := e.fake.all()
	if len(calls) != 3 {
		t.Fatalf("calls %d", len(calls))
	}
	assertHeaders(t, calls[0], "", testConnectAcct)
	assertForm(t, calls[0], map[string]string{"limit": "100", "created[gte]": "1795485600", "created[lte]": "1796090400"})
	assertForm(t, calls[1], map[string]string{"payout": "po_1", "limit": "100", "expand[]": "data.source"})
}

// --- webhooks ---------------------------------------------------------------------------------------------------

func stripeEvent(t *testing.T, id, typ, account string, obj any) []byte {
	t.Helper()
	ev := map[string]any{"id": id, "object": "event", "api_version": StripeAPIVersion, "type": typ, "created": stripeTestNowUTC,
		"livemode": false, "data": map[string]any{"object": obj}}
	if account != "" {
		ev["account"] = account
	}
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func signed(secret string, at time.Time, body []byte) WebhookInput {
	h := http.Header{}
	h.Set(StripeSignatureHeader, SignTimestamped(secret, at, body))
	return WebhookInput{Body: body, Header: h}
}

func TestStripeWebhookSignature(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredWebhookSecret: testStripeHook + ", " + testStripeHook2})
	now := e.clk.Now()
	body := stripeEvent(t, "evt_1", "payment_intent.succeeded", "", paymentIntent("pi_1", "succeeded", nil))

	ev, err := p.ParseWebhook(signed(testStripeHook, now.Add(-10*time.Second), body))
	if err != nil || !ev.Verified || ev.ID != "evt_1" || ev.Type != EventPaymentSucceeded || ev.Mode != ModeTest {
		t.Fatalf("genuine %+v %v", ev, err)
	}
	// the rotated secret verifies too
	if _, err := p.ParseWebhook(signed(testStripeHook2, now, body)); err != nil {
		t.Fatalf("rotated secret: %v", err)
	}
	// several v1 values in one header (Stripe sends one per active secret): any match verifies
	multi := signed("whsec_unknown", now, body)
	multi.Header.Set(StripeSignatureHeader, multi.Header.Get(StripeSignatureHeader)+","+strings.SplitN(SignTimestamped(testStripeHook, now, body), ",", 2)[1])
	if _, err := p.ParseWebhook(multi); err != nil {
		t.Fatalf("multiple v1: %v", err)
	}

	forgedBody := []byte(strings.Replace(string(body), `"amount":125000`, `"amount":1`, 1))
	garbage := []byte(`{this is not json`)
	cases := map[string]struct {
		in   WebhookInput
		want error
	}{
		"forged body":      {WebhookInput{Body: forgedBody, Header: signed(testStripeHook, now, body).Header}, ErrInvalidSignature},
		"forged signature": {signed("whsec_attacker", now, body), ErrInvalidSignature},
		"unsigned":         {WebhookInput{Body: body, Header: http.Header{}}, ErrInvalidSignature},
		// verify BEFORE parse: an unparseable forged body is a signature failure, not a parse error
		"garbage forged": {WebhookInput{Body: garbage, Header: signed(testStripeHook, now, body).Header}, ErrInvalidSignature},
		"expired":        {signed(testStripeHook, now.Add(-301*time.Second), body), ErrSignatureExpired},
		"future":         {signed(testStripeHook, now.Add(10*time.Minute), body), ErrSignatureExpired},
	}
	for name, c := range cases {
		if _, err := p.ParseWebhook(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// a genuine delivery replayed later than the tolerance is refused; inside the window it verifies again and
	// carries the same event id, which the owner dedupes under a unique constraint
	in := signed(testStripeHook, now, body)
	again, err := p.ParseWebhook(in)
	if err != nil || again.ID != ev.ID {
		t.Fatalf("replay inside the window: %v", err)
	}
	e.clk.Advance(DefaultTolerance + time.Second)
	if _, err := p.ParseWebhook(in); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("replayed late: %v", err)
	}
	// genuine but malformed payloads are 400s after verification
	bad := []byte(`{"id":"","type":"x"}`)
	if _, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), bad)); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("malformed verified event: %v", err)
	}
	// no webhook secret configured: refuse everything
	none := e.provider(t, map[string]string{CredWebhookSecret: " "})
	if _, err := none.ParseWebhook(signed(testStripeHook, e.clk.Now(), body)); apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("no secret: %v", err)
	}
}

func TestStripeWebhookEventMapping(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	meta := map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerPayments, MetaReference: "order-1"}
	paidSession := openSession("cs_1")
	paidSession["status"], paidSession["payment_status"], paidSession["payment_intent"], paidSession["url"] = "complete", "paid", "pi_1", nil
	failedPI := paymentIntent("pi_1", "requires_payment_method", nil)
	failedPI["last_payment_error"] = map[string]any{"code": "card_declined", "decline_code": "do_not_honor"}
	failedPI["metadata"] = meta
	succeededPI := paymentIntent("pi_1", "succeeded", nil)
	succeededPI["amount_received"], succeededPI["latest_charge"], succeededPI["metadata"] = 125000, "ch_1", meta
	refunded := charge("ch_1", "pi_1", 125000, 5000, map[string]any{"metadata": meta, "balance_transaction": "txn_1"})
	dispute := map[string]any{"id": "du_1", "object": "dispute", "amount": 125000, "currency": "usd", "charge": "ch_1", "payment_intent": "pi_1",
		"status": "needs_response", "reason": "fraudulent", "metadata": map[string]string{}}
	closed := map[string]any{}
	for k, v := range dispute {
		closed[k] = v
	}
	closed["status"] = "lost"
	invoice := map[string]any{"id": "in_1", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "paid",
		"amount_paid": 4900, "amount_due": 4900, "currency": "aud", "billing_reason": "subscription_cycle", "metadata": map[string]string{},
		"subscription_details": map[string]any{"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling}},
		"lines":                map[string]any{"data": []any{map[string]any{"period": map[string]any{"start": stripeTestNowUTC, "end": stripeTestNowUTC + 30*86400}}}}}
	failedInv := map[string]any{}
	for k, v := range invoice {
		failedInv[k] = v
	}
	failedInv["status"], failedInv["amount_paid"] = "open", 0
	actionInv := map[string]any{}
	for k, v := range failedInv {
		actionInv[k] = v
	}
	actionInv["payment_intent"], actionInv["hosted_invoice_url"] = "pi_inv_1", "https://invoice.stripe.com/i/acct_platform/test_in_1"
	acct := map[string]any{"id": testConnectAcct, "object": "account", "charges_enabled": true, "details_submitted": true, "payouts_enabled": true,
		"country": "AU", "default_currency": "aud", "type": "standard", "controller": standardController()}
	payout := map[string]any{"id": "po_1", "object": "payout", "amount": 9000, "currency": "aud", "status": "paid", "metadata": map[string]string{}}

	type want struct {
		typ, status, attempt, payment, charge, sub, invoice, account, owner, ref string
		amount                                                                   int64
		failure                                                                  string
	}
	cases := []struct {
		typ     string
		account string
		obj     any
		w       want
	}{
		{"checkout.session.completed", testConnectAcct, paidSession, want{typ: EventCheckoutCompleted, status: StatusCaptured, attempt: "cs_1", payment: "pi_1",
			account: testConnectAcct, owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"checkout.session.expired", "", openSession("cs_2"), want{typ: EventPaymentExpired, status: StatusExpired, attempt: "cs_2", owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"checkout.session.async_payment_failed", "", openSession("cs_3"), want{typ: EventPaymentFailed, status: StatusFailed, attempt: "cs_3", owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"payment_intent.succeeded", testConnectAcct, succeededPI, want{typ: EventPaymentSucceeded, status: StatusCaptured, payment: "pi_1", charge: "ch_1",
			account: testConnectAcct, owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"payment_intent.payment_failed", "", failedPI, want{typ: EventPaymentFailed, status: StatusFailed, payment: "pi_1", owner: OwnerPayments, ref: "order-1",
			amount: 125000, failure: "do_not_honor"}},
		{"charge.refunded", "", refunded, want{typ: EventPaymentRefunded, status: StatusPartiallyRefunded, payment: "pi_1", charge: "ch_1", owner: OwnerPayments,
			ref: "order-1", amount: 5000}},
		{"charge.dispute.created", testConnectAcct, dispute, want{typ: EventDisputeOpened, status: "needs_response", payment: "pi_1", charge: "ch_1",
			account: testConnectAcct, amount: 125000}},
		{"charge.dispute.closed", "", closed, want{typ: EventDisputeClosed, status: "lost", payment: "pi_1", charge: "ch_1", amount: 125000}},
		{"account.updated", testConnectAcct, acct, want{typ: EventAccountUpdated, status: "enabled", account: testConnectAcct}},
		{"invoice.paid", "", invoice, want{typ: EventInvoicePaid, status: "paid", sub: "sub_1", invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"invoice.payment_failed", "", failedInv, want{typ: EventInvoicePaymentFailed, status: "open", sub: "sub_1", invoice: "in_1", owner: OwnerBilling,
			amount: 4900, failure: "payment_failed"}},
		{"invoice.payment_action_required", "", actionInv, want{typ: EventInvoiceActionRequired, status: "open", sub: "sub_1", invoice: "in_1",
			payment: "pi_inv_1", owner: OwnerBilling, amount: 4900, failure: "authentication_required"}},
		{"customer.subscription.created", "", stripeSub("trialing", false), want{typ: EventSubscriptionCreated, status: SubscriptionTrialing, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"customer.subscription.updated", "", stripeSub("past_due", false), want{typ: EventSubscriptionUpdated, status: SubscriptionPastDue, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"customer.subscription.deleted", "", stripeSub("canceled", false), want{typ: EventSubscriptionDeleted, status: SubscriptionCanceled, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"payout.paid", testConnectAcct, payout, want{typ: EventPayoutPaid, status: "paid", account: testConnectAcct, amount: 9000}},
		{"customer.created", "", map[string]any{"id": "cus_9", "object": "customer"}, want{typ: EventIgnored}},
	}
	for i, c := range cases {
		id := "evt_" + strings.ReplaceAll(c.typ, ".", "_")
		ev, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, id, c.typ, c.account, c.obj)))
		if err != nil {
			t.Errorf("%s: %v", c.typ, err)
			continue
		}
		var amt int64
		if ev.Amount != nil {
			amt = ev.Amount.Minor
		}
		got := want{typ: ev.Type, status: ev.Status, attempt: ev.AttemptID, payment: ev.PaymentID, charge: ev.ChargeID, sub: ev.SubscriptionID,
			invoice: ev.InvoiceID, account: ev.Account, owner: ev.Owner, ref: ev.Reference, amount: amt, failure: ev.FailureCode}
		if got != c.w {
			t.Errorf("case %d %s:\n got  %+v\n want %+v", i, c.typ, got, c.w)
		}
		if ev.ID != id || ev.ProviderType != c.typ || !ev.Verified || ev.Provider != NameStripe {
			t.Errorf("%s: envelope %+v", c.typ, ev)
		}
		if c.w.owner != "" && ev.TenantID != tenantA {
			t.Errorf("%s: tenant hint %s", c.typ, ev.TenantID)
		}
	}
	// typed extras
	ev, _ := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_inv", "invoice.paid", "", invoice)))
	if ev.PeriodEnd == nil || ev.PeriodEnd.Unix() != stripeTestNowUTC+30*86400 || ev.Amount.Currency != "AUD" {
		t.Fatalf("invoice period %+v", ev)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_act", "invoice.payment_action_required", "", actionInv)))
	if ev.HostedURL != "https://invoice.stripe.com/i/acct_platform/test_in_1" || ev.PeriodEnd == nil {
		t.Fatalf("action required %+v", ev)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_sub", "customer.subscription.updated", "", stripeSub("active", true))))
	if ev.Subscription == nil || !ev.Subscription.CancelAtPeriodEnd || ev.Subscription.Price.Code != "growth" {
		t.Fatalf("subscription payload %+v", ev.Subscription)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_acct", "account.updated", testConnectAcct, acct)))
	if ev.AccountState == nil || !ev.AccountState.Ready() {
		t.Fatalf("account state %+v", ev.AccountState)
	}
	full := charge("ch_1", "pi_1", 125000, 125000, map[string]any{"balance_transaction": "txn_1"})
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_full", "charge.refunded", "", full)))
	if ev.Status != StatusRefunded || ev.Amount.Minor != 125000 {
		t.Fatalf("full refund %+v", ev)
	}
	// a type with a malformed object is a 400 after verification
	if _, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_bad", "payment_intent.succeeded", "", "not-an-object"))); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("malformed object: %v", err)
	}
}

// BUG-0474: an invoice names the plans of the prices it charges (owletly_plan metadata, else lookup key), the
// subscription's own period lines first; a credit for unused time is on the price switched away from and names none.
func TestStripeInvoicePriceCodes(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	growth := map[string]any{"id": "price_growth", "unit_amount": 4900, "currency": "aud", "lookup_key": "growth"}
	scale := map[string]any{"id": "price_scale", "unit_amount": 9900, "currency": "aud", "lookup_key": "scale_monthly",
		"metadata": map[string]string{"owletly_plan": "scale"}}
	addon := map[string]any{"id": "price_addon", "unit_amount": 500, "currency": "aud", "lookup_key": "addon_pack"}
	inline := map[string]any{"id": "price_inline", "unit_amount": 4900, "currency": "aud"} // price_data: no code
	line := func(typ string, proration bool, amount int, price any) any {
		return map[string]any{"type": typ, "proration": proration, "amount": amount, "price": price,
			"period": map[string]any{"start": stripeTestNowUTC, "end": stripeTestNowUTC + 30*86400}}
	}
	cases := []struct {
		name  string
		lines []any
		want  []string
	}{
		{"renewal", []any{line("subscription", false, 9900, scale)}, []string{"scale"}},
		{"switched at once: credit on the old price, charge on the new", []any{line("invoiceitem", true, -2450, growth),
			line("invoiceitem", true, 4950, scale)}, []string{"scale"}},
		{"renewal with pending prorations and an add-on", []any{line("invoiceitem", true, -2450, growth), line("invoiceitem", false, 500, addon),
			line("invoiceitem", true, 4950, scale), line("subscription", false, 9900, scale)}, []string{"scale", "addon_pack"}},
		{"trial: a zero line still names its price", []any{line("subscription", false, 0, growth)}, []string{"growth"}},
		{"inline price and a line without a price", []any{line("subscription", false, 4900, inline), line("invoiceitem", false, 100, nil)}, nil},
	}
	for _, c := range cases {
		inv := map[string]any{"id": "in_1", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "paid",
			"amount_paid": 4900, "currency": "aud", "lines": map[string]any{"data": c.lines},
			"subscription_details": map[string]any{"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling, "owletly_plan": "growth"}}}
		ev, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_inv", "invoice.paid", "", inv)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Equal(ev.PriceCodes, c.want) || ev.Metadata["owletly_plan"] != "growth" {
			t.Errorf("%s: price codes %v, want %v (metadata %v)", c.name, ev.PriceCodes, c.want, ev.Metadata)
		}
	}
}
