package payments_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A fake Stripe API (shapes of the real one: form-encoded requests, JSON objects) — no real Stripe is ever
// called; the platform runs in LIVE integrations mode against it, with test-mode keys.

type stripeCall struct {
	Method, Path, Account, IdemKey, Auth string
	Form                                 url.Values
}

type fakeStripe struct {
	mu       sync.Mutex
	acctSeq  int
	express  bool // answer account creation with a platform-liable Express account (a misconfigured platform)
	calls    []stripeCall
	accounts map[string]map[string]any
	sessions map[string]map[string]any
	charges  map[string]map[string]any // by PaymentIntent id
	seq      int
	now      func() time.Time

	// modes: the key mode (test | live) of each account created through POST /v1/accounts, which exists only there;
	// an account without one (OAuth-linked) exists in both. A request with the other mode's key gets otherMode:
	// 404 resource_missing (0), or 403 account_invalid (BUG-1005).
	modes     map[string]string
	otherMode int
}

func newFakeStripe(now func() time.Time) *fakeStripe {
	return &fakeStripe{accounts: map[string]map[string]any{}, sessions: map[string]map[string]any{}, charges: map[string]map[string]any{}, now: now,
		modes: map[string]string{}}
}

// keyMode is the Stripe mode of a request's secret key.
func keyMode(r *http.Request) string {
	if strings.HasPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "sk_live_") {
		return "live"
	}
	return "test"
}

// unknownInMode answers a request for an account the key's mode does not know (true when it answered).
func (f *fakeStripe) unknownInMode(w http.ResponseWriter, r *http.Request, id string) bool {
	if m, ok := f.modes[id]; !ok || m == keyMode(r) {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	if f.otherMode == http.StatusForbidden {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "account_invalid",
			"message": "The provided key does not have access to account '" + id + "' (or that account does not exist)."}})
		return true
	}
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing",
		"message": "No such account: '" + id + "'"}})
	return true
}

func (f *fakeStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	if r.Method == http.MethodGet {
		form = r.URL.Query()
	}
	f.calls = append(f.calls, stripeCall{Method: r.Method, Path: r.URL.Path, Account: r.Header.Get("Stripe-Account"),
		IdemKey: r.Header.Get("Idempotency-Key"), Auth: r.Header.Get("Authorization"), Form: form})
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	now := f.now().Unix()
	p := r.URL.Path
	switch {
	case r.Method == http.MethodPost && p == "/v1/accounts":
		f.acctSeq++
		id := "acct_test" + strconv.Itoa(f.acctSeq)
		// Stripe renders the controller it applied; type is derived (standard when the values match Standard)
		typ, ctl := "none", map[string]any{"type": "application", "is_controller": true,
			"losses": map[string]any{"payments": form.Get("controller[losses][payments]")}, "fees": map[string]any{"payer": form.Get("controller[fees][payer]")},
			"requirement_collection": form.Get("controller[requirement_collection]"),
			"stripe_dashboard":       map[string]any{"type": form.Get("controller[stripe_dashboard][type]")}}
		if form.Get("controller[losses][payments]") == "stripe" && form.Get("controller[fees][payer]") == "account" &&
			form.Get("controller[requirement_collection]") == "stripe" && form.Get("controller[stripe_dashboard][type]") == "full" {
			typ = "standard"
		}
		if form.Get("type") == "express" || f.express {
			typ, ctl = "express", expressController()
		}
		f.accounts[id] = map[string]any{"id": id, "object": "account", "type": typ, "controller": ctl, "country": form.Get("country"), "email": form.Get("email"),
			"default_currency": "aud", "charges_enabled": false, "payouts_enabled": false, "details_submitted": false,
			"requirements": map[string]any{"currently_due": []string{"external_account"}}}
		f.modes[id] = keyMode(r)
		reply(200, f.accounts[id])
	case r.Method == http.MethodPost && p == "/oauth/token": // Connect OAuth: link an existing account (C-15)
		user, _, _ := r.BasicAuth()
		switch code := form.Get("code"); {
		case user != "sk_test_platform_0123456789abcdef" || form.Get("grant_type") != "authorization_code":
			reply(401, map[string]any{"error": "invalid_client"})
		case code == "ac_standard" || code == "ac_express":
			f.acctSeq++
			id := "acct_linked" + strconv.Itoa(f.acctSeq)
			typ, ctl := "standard", map[string]any{"type": "account", "is_controller": false}
			if code == "ac_express" {
				typ, ctl = "express", expressController()
			}
			f.accounts[id] = map[string]any{"id": id, "object": "account", "type": typ, "controller": ctl, "country": "AU", "default_currency": "aud",
				"charges_enabled": true, "payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}}}
			reply(200, map[string]any{"stripe_user_id": id, "livemode": false, "scope": "read_write", "token_type": "bearer",
				"access_token": "sk_test_deprecated_never_stored", "refresh_token": "rt_never_stored"})
		default:
			reply(400, map[string]any{"error": "invalid_grant", "error_description": "this authorization code has already been used"})
		}
	case r.Method == http.MethodPost && p == "/v1/account_links":
		if f.unknownInMode(w, r, form.Get("account")) {
			return
		}
		reply(200, map[string]any{"object": "account_link", "url": "https://connect.stripe.test/setup/" + form.Get("account"), "expires_at": now + 300})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/accounts/"):
		if f.unknownInMode(w, r, strings.TrimPrefix(p, "/v1/accounts/")) {
			return
		}
		a, ok := f.accounts[strings.TrimPrefix(p, "/v1/accounts/")]
		if !ok {
			reply(404, map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing", "message": "no such account"}})
			return
		}
		reply(200, a)
	case r.Method == http.MethodPost && p == "/v1/checkout/sessions":
		f.seq++
		id := fmt.Sprintf("cs_test_%d", f.seq)
		unit, _ := strconv.ParseInt(form.Get("line_items[0][price_data][unit_amount]"), 10, 64)
		qty, _ := strconv.ParseInt(form.Get("line_items[0][quantity]"), 10, 64)
		meta := map[string]string{}
		for k, v := range form {
			if strings.HasPrefix(k, "metadata[") {
				meta[strings.TrimSuffix(strings.TrimPrefix(k, "metadata["), "]")] = v[0]
			}
		}
		exp, _ := strconv.ParseInt(form.Get("expires_at"), 10, 64)
		f.sessions[id] = map[string]any{"id": id, "object": "checkout.session", "url": "https://checkout.stripe.test/c/pay/" + id,
			"status": "open", "payment_status": "unpaid", "mode": "payment", "amount_total": unit * qty,
			"currency": form.Get("line_items[0][price_data][currency]"), "client_reference_id": form.Get("client_reference_id"),
			"customer": nil, "subscription": nil, "payment_intent": nil, "metadata": meta, "created": now, "expires_at": exp, "livemode": false}
		reply(200, f.sessions[id])
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/checkout/sessions/"):
		cs, ok := f.sessions[strings.TrimPrefix(p, "/v1/checkout/sessions/")]
		if !ok {
			reply(404, map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing"}})
			return
		}
		reply(200, f.expanded(cs))
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/expire"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/checkout/sessions/"), "/expire")
		cs := f.sessions[id]
		if cs["status"] == "complete" {
			reply(400, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "session is complete"}})
			return
		}
		cs["status"] = "expired"
		reply(200, cs)
	case r.Method == http.MethodPost && p == "/v1/refunds":
		pi := form.Get("payment_intent")
		amt, _ := strconv.ParseInt(form.Get("amount"), 10, 64)
		ch := f.charges[pi]
		ch["amount_refunded"] = ch["amount_refunded"].(int64) + amt
		ch["refunded"] = ch["amount_refunded"].(int64) == ch["amount_captured"].(int64)
		f.seq++
		reply(200, map[string]any{"id": fmt.Sprintf("re_test_%d", f.seq), "object": "refund", "amount": amt, "currency": ch["currency"],
			"status": "succeeded", "payment_intent": pi, "charge": ch["id"], "created": now})
	case r.Method == http.MethodGet && p == "/v1/payouts":
		reply(200, map[string]any{"object": "list", "has_more": false, "data": []any{}})
	default:
		reply(404, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "unhandled " + r.Method + " " + p}})
	}
}

// expanded renders a session with its PaymentIntent → latest charge → balance transaction (the adapter's expand).
func (f *fakeStripe) expanded(cs map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cs {
		out[k] = v
	}
	if pi, _ := cs["payment_intent"].(string); pi != "" {
		ch := f.charges[pi]
		out["payment_intent"] = map[string]any{"id": pi, "object": "payment_intent", "status": "succeeded", "amount": cs["amount_total"],
			"amount_received": ch["amount_captured"], "amount_capturable": 0, "currency": cs["currency"], "latest_charge": ch,
			"created": cs["created"], "livemode": false, "metadata": cs["metadata"]}
	}
	return out
}

// pay completes a session at the fake (the shopper paid on Stripe's page).
func (f *fakeStripe) pay(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	cs := f.sessions[id]
	pi := "pi_" + strings.TrimPrefix(id, "cs_")
	amt := cs["amount_total"].(int64)
	cs["status"], cs["payment_status"], cs["payment_intent"] = "complete", "paid", pi
	f.charges[pi] = map[string]any{"id": "ch_" + strings.TrimPrefix(id, "cs_"), "object": "charge", "amount": amt, "amount_captured": amt,
		"amount_refunded": int64(0), "refunded": false, "disputed": false, "currency": cs["currency"], "payment_intent": pi,
		"created": f.now().Unix(), "balance_transaction": map[string]any{"id": "txn_" + id, "object": "balance_transaction",
			"amount": amt, "fee": 175, "net": amt - 175, "currency": cs["currency"], "exchange_rate": nil, "type": "charge",
			"reporting_category": "charge", "created": f.now().Unix()},
		"payment_method_details": map[string]any{"type": "card", "card": map[string]any{"brand": "visa", "last4": "4242", "exp_month": 12, "exp_year": 2030}}}
	return f.expanded(cs)
}

func standardController() map[string]any {
	return map[string]any{"type": "application", "is_controller": true, "losses": map[string]any{"payments": "stripe"},
		"fees": map[string]any{"payer": "account"}, "requirement_collection": "stripe", "stripe_dashboard": map[string]any{"type": "full"}}
}

func expressController() map[string]any {
	return map[string]any{"type": "application", "is_controller": true, "losses": map[string]any{"payments": "application"},
		"fees": map[string]any{"payer": "application_express"}, "requirement_collection": "stripe", "stripe_dashboard": map[string]any{"type": "express"}}
}

// noApplicationFee fails the test when any request to the fake carried a platform fee or moved money to another
// account (D-587: Owletly takes no cut and routes no money).
func (f *fakeStripe) noApplicationFee(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		for k := range c.Form {
			if strings.Contains(k, "application_fee") || strings.Contains(k, "transfer_data") || strings.Contains(k, "on_behalf_of") {
				t.Errorf("%s %s sent %s (D-587)", c.Method, c.Path, k)
			}
		}
	}
}

func (f *fakeStripe) find(method, path string) []stripeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []stripeCall
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

const whsec = "whsec_test_connect_secret_0123456789"

func newLiveHarness(t *testing.T) (*harness, *fakeStripe) {
	t.Helper()
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database)
	clk := testkit.Clock(d)
	d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, WebhookSecret: d.Config.LinkSecret, Clock: clk, Log: d.Log})
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: clk, Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	h := wire(t, env, mod)
	fake := newFakeStripe(clk.Now)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	h.setGlobal(t, map[string]any{"stripe": map[string]any{"secret_key": "sk_test_platform_0123456789abcdef", "connect_webhook_secret": whsec,
		"base_url": srv.URL, "mode": "test", "publishable_key": "pk_test_abc"}})
	return h, fake
}

func stripeEvent(t *testing.T, id, typ, account string, obj any, created time.Time) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"id": id, "object": "event", "type": typ, "created": created.Unix(), "livemode": false,
		"account": account, "api_version": payment.StripeAPIVersion, "data": map[string]any{"object": obj}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (h *harness) postStripe(t *testing.T, body []byte, sig string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(t, "POST", "/hooks/payments/stripe", "", body, payment.StripeSignatureHeader, sig)
}

func TestStripeConnectCheckoutAndWebhooks(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	now := h.env.Clock.Now()

	// simulator surfaces do not exist in live mode
	testkit.Status(t, h.do(t, "GET", "/public/v1/payments/sim/sim_abc.def", "", nil), 404)
	testkit.Status(t, h.do(t, "POST", "/public/v1/payments/sim/sim_abc.def/complete", "", map[string]string{"outcome": "approve"}), 404)
	testkit.Status(t, h.do(t, "POST", "/hooks/payments/simulator", "", `{}`), 404)

	// enabled but not onboarded: not ready
	h.enable(t, au, "stripe")
	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil))
	if st := providerOf(t, list.Data, "stripe"); st.Ready || st.Reason != contracts.PaymentReasonOnboardingIncomplete || st.Mode != "test" || list.Simulated {
		t.Fatalf("before connect %+v", st)
	}
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", "")); !strings.Contains(fmt.Sprint(err), "not set up") {
		t.Fatalf("not ready: %v", err)
	}

	// connect: the merchant's OWN full Stripe account (Standard controller properties, never Express: D-587,
	// BUG-0565) created with the PLATFORM key (no Stripe-Account header), hosted onboarding link
	rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
	testkit.Status(t, rec, 200)
	res := testkit.JSON[payments.ConnectResult](t, rec)
	if res.Account.ExternalAccountID != "acct_test1" || res.Account.Status != "pending" || !strings.HasPrefix(res.OnboardingURL, "https://connect.stripe.test/") || !res.Test {
		t.Fatalf("connect %+v", res)
	}
	if r := res.Relationship; r.AccountHolder != "merchant" || r.Seller != "merchant" || r.OwletlyTakesCut || r.Dashboard != "stripe_full" ||
		r.DashboardURL != payments.StripeDashboardURL || !strings.Contains(r.Notice, "your own full Stripe account") || !strings.Contains(r.Notice, "you are the seller") ||
		res.Replaced != "" {
		t.Fatalf("relationship %+v", res)
	}
	c := fake.find("POST", "/v1/accounts")[0]
	if c.Account != "" || c.Form.Has("type") || c.Form.Get("controller[losses][payments]") != "stripe" || c.Form.Get("controller[fees][payer]") != "account" ||
		c.Form.Get("controller[requirement_collection]") != "stripe" || c.Form.Get("controller[stripe_dashboard][type]") != "full" ||
		c.Form.Get("capabilities[card_payments][requested]") != "true" ||
		c.Form.Get("country") != "AU" || c.IdemKey != "owletly:"+au.String()+":account:"+au.String()+":1" ||
		c.Auth != "Bearer sk_test_platform_0123456789abcdef" {
		t.Fatalf("create account call %+v", c)
	}
	if l := fake.find("POST", "/v1/account_links"); len(l) != 1 || l[0].Form.Get("type") != "account_onboarding" || l[0].Form.Get("account") != "acct_test1" || l[0].Account != "" {
		t.Fatalf("account link %+v", l)
	}
	// connecting again reuses the account
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	if n := len(fake.find("POST", "/v1/accounts")); n != 1 {
		t.Fatalf("accounts created %d", n)
	}

	// account.updated: verified BEFORE parse; forged / expired signatures change nothing
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body := stripeEvent(t, "evt_acct_1", "account.updated", "acct_test1", acct, now)
	problem(t, h.postStripe(t, body, payment.SignTimestamped("whsec_wrong", now, body)), 401, "webhook_signature_invalid")
	problem(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now.Add(-10*time.Minute), body)), 401, "webhook_signature_expired")
	problem(t, h.postStripe(t, body, ""), 401, "webhook_signature_invalid")
	tampered := []byte(strings.Replace(string(body), `"charges_enabled":true`, `"charges_enabled":false`, 1))
	problem(t, h.postStripe(t, tampered, payment.SignTimestamped(whsec, now, body)), 401, "webhook_signature_invalid")
	if st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe"); st.Ready {
		t.Fatal("forged webhook changed state")
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.webhook_events`); n != 0 {
		t.Fatalf("rejected webhooks persisted: %d", n)
	}
	rec = h.postStripe(t, body, payment.SignTimestamped(whsec, now, body))
	testkit.Status(t, rec, 200)
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil))
	if st := providerOf(t, list.Data, "stripe"); !st.Ready || st.Account == nil || st.Account.Status != "active" || st.Account.ConnectedAt == nil {
		t.Fatalf("after account.updated %+v", st)
	}
	if evs := h.events(t, au, contracts.EventProviderConnected); len(evs) != 1 || evs[0]["external_account_id"] != "acct_test1" {
		t.Fatalf("connected events %+v", evs)
	}
	// an event for an account no workspace owns is acknowledged and dropped
	other := stripeEvent(t, "evt_other", "account.updated", "acct_unknown", acct, now)
	rec = h.postStripe(t, other, payment.SignTimestamped(whsec, now, other))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("unknown account %d %s", rec.Code, rec.Body.String())
	}

	// card checkout: a Stripe-hosted Checkout Session as a DIRECT charge on the merchant's own account, NO fee (D-587)
	req := h.request(5000, "AUD", "")
	a, err := h.port.CreatePayment(h.ctx, au, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != contracts.PaymentRequiresAction || a.Mode != "test" || !strings.HasPrefix(a.NextAction.URL, "https://checkout.stripe.test/") {
		t.Fatalf("stripe attempt %+v", a)
	}
	cs := fake.find("POST", "/v1/checkout/sessions")[0]
	exp, _ := strconv.ParseInt(cs.Form.Get("expires_at"), 10, 64)
	if cs.Account != "acct_test1" || cs.IdemKey != fmt.Sprintf("owletly:%s:order_prepayment:%s:1", au, req.RefID) ||
		cs.Form.Has("payment_intent_data[application_fee_amount]") || cs.Form.Get("mode") != "payment" ||
		!strings.Contains(cs.Form.Get("success_url"), "/public/v1/payments/return/") || !strings.HasSuffix(cs.Form.Get("cancel_url"), "?cancelled=1") ||
		cs.Form.Get("client_reference_id") != a.ID.String() || exp < now.Add(30*time.Minute).Unix() || cs.Form.Get("customer_email") != "r@shop.test" {
		t.Fatalf("checkout session call %+v", cs)
	}
	for k := range cs.Form { // SAQ A: Owletly never sends card data
		if strings.Contains(k, "card") || strings.Contains(k, "number") || strings.Contains(k, "cvc") {
			t.Fatalf("card field %q sent to Stripe", k)
		}
	}

	// checkout.session.completed → pull the session (expanded) → captured with the fee; replays are processed once
	paid := fake.pay("cs_test_1")
	body = stripeEvent(t, "evt_cs_1", "checkout.session.completed", "acct_test1", paid, now)
	for i := 0; i < 3; i++ {
		testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now.Add(time.Duration(i)*time.Second), body)), 200)
	}
	got, _ := h.port.GetAttempt(h.ctx, au, a.ID)
	if got.Status != contracts.PaymentCaptured || got.AmountCaptured.Minor != 5000 || got.Fee == nil || got.Fee.Minor != 175 || got.Net.Minor != 4825 {
		t.Fatalf("captured %+v", got)
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events %d (duplicates processed?)", n)
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.webhook_events WHERE event_id = 'evt_cs_1'`); n != 1 {
		t.Fatalf("webhook rows %d", n)
	}
	gets := fake.find("GET", "/v1/checkout/sessions/cs_test_1")
	if len(gets) != 1 || gets[0].Account != "acct_test1" {
		t.Fatalf("pulls %+v", gets)
	}
	d := h.attempt(t, au, a.ID)
	if d.PaymentMethod == nil || d.PaymentMethod.Brand != "visa" || d.PaymentMethod.Last4 != "4242" || d.ApplicationFee.Minor != 0 {
		t.Fatalf("detail %+v", d.Attempt)
	}
	// the shopper's return redirect shows the pulled state
	_, q := redirectQuery(t, h.do(t, "GET", payments.ReturnPathForTest(h.env.Deps.Config.LinkSecret, au, a.ID), "", nil))
	if q.Get("status") != contracts.PaymentCaptured {
		t.Fatalf("return %v", q)
	}

	// refund through Stripe (direct charge: on the connected account, idempotent key per refund)
	rec = h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/refund", tok, map[string]any{"amount": money.New(1000, "AUD"), "reason": "requested_by_customer"})
	testkit.Status(t, rec, 201)
	rc := fake.find("POST", "/v1/refunds")[0]
	if rc.Account != "acct_test1" || rc.Form.Get("payment_intent") != "pi_test_1" || rc.Form.Get("amount") != "1000" ||
		rc.IdemKey != fmt.Sprintf("owletly:%s:order_prepayment:%s:1:refund-1", au, req.RefID) {
		t.Fatalf("refund call %+v", rc)
	}

	// dispute opened / lost (verified events only)
	dp := map[string]any{"id": "dp_1", "object": "dispute", "amount": 4000, "currency": "aud", "charge": "ch_test_1", "payment_intent": "pi_test_1",
		"status": "needs_response", "reason": "fraudulent"}
	body = stripeEvent(t, "evt_dp_1", "charge.dispute.created", "acct_test1", dp, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentDisputed {
		t.Fatalf("disputed %+v", got)
	}
	if _, err := h.port.Refund(h.ctx, au, a.ID, money.New(1, "AUD"), ""); err == nil {
		t.Fatal("refund of a disputed payment")
	}
	dp["status"] = "lost"
	body = stripeEvent(t, "evt_dp_2", "charge.dispute.closed", "acct_test1", dp, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	d = h.attempt(t, au, a.ID)
	if d.Status != contracts.PaymentRefunded || d.AmountDisputeLost.Minor != 4000 || d.AmountRefunded.Minor != 1000 || len(d.Disputes) != 1 || d.Disputes[0].Status != "lost" {
		t.Fatalf("dispute lost %+v %+v", d.Attempt, d.Disputes)
	}
	opened, closed := h.events(t, au, contracts.EventDisputeOpened), h.events(t, au, contracts.EventDisputeClosed)
	if len(opened) != 1 || len(closed) != 1 || closed[0]["outcome"] != "lost" {
		t.Fatalf("dispute events %+v %+v", opened, closed)
	}

	// an event naming another workspace's attempt through metadata is never trusted: routing is by account only
	cs2 := map[string]any{"id": "cs_test_1", "object": "checkout.session", "metadata": map[string]string{"owletly_tenant": uuid.NewString()}}
	body = stripeEvent(t, "evt_spoof", "checkout.session.completed", "acct_unknown", cs2, now)
	rec = h.postStripe(t, body, payment.SignTimestamped(whsec, now, body))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("spoofed routing %d %s", rec.Code, rec.Body.String())
	}

	// platform Stripe keys never appear in a merchant response
	rec = h.do(t, "GET", "/v1/payments/settings", tok, nil)
	testkit.Status(t, rec, 200)
	if strings.Contains(rec.Body.String(), "sk_test_platform") || strings.Contains(rec.Body.String(), whsec) || !strings.Contains(rec.Body.String(), `"stripe_configured":true`) {
		t.Fatalf("settings leak %s", rec.Body.String())
	}

	// live keys are gated by payments.live_mode
	h.setGlobal(t, map[string]any{"stripe": map[string]any{"secret_key": "sk_live_platform_0123456789abcdef", "connect_webhook_secret": whsec,
		"base_url": fake.baseURLForTest(t, h), "mode": "live"}})
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil))
	if st := providerOf(t, list.Data, "stripe"); st.Ready || st.Reason != contracts.PaymentReasonLiveGated || st.Mode != "live" || st.Test {
		t.Fatalf("live gate %+v", st)
	}
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", "")); err == nil {
		t.Fatal("live payment without the live flag")
	}
	h.setFlag(t, nil, "payments.live_mode", true)
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil))
	if st := providerOf(t, list.Data, "stripe"); !st.Ready {
		t.Fatalf("live allowed %+v", st)
	}
	// across the whole flow — account, link, checkout, pull, refund — no request carried a fee (D-587)
	fake.noApplicationFee(t)
}

// BUG-0442: Stripe's amount_refunded never includes a lost dispute, so after a partial chargeback a refund made in the
// Stripe dashboard is still recorded by a pull (it used to be offset by the lost amount and missed).
func TestStripeRefundAfterPartialLostDispute(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	now := h.env.Clock.Now()
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body := stripeEvent(t, "evt_acct_1", "account.updated", "acct_test1", acct, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	a, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	body = stripeEvent(t, "evt_cs_1", "checkout.session.completed", "acct_test1", fake.pay("cs_test_1"), now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)

	// a chargeback of 2000 of the 5000, lost
	dp := map[string]any{"id": "dp_1", "object": "dispute", "amount": 2000, "currency": "aud", "charge": "ch_test_1", "payment_intent": "pi_test_1",
		"status": "needs_response", "reason": "fraudulent"}
	body = stripeEvent(t, "evt_dp_1", "charge.dispute.created", "acct_test1", dp, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	dp["status"] = "lost"
	body = stripeEvent(t, "evt_dp_2", "charge.dispute.closed", "acct_test1", dp, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	if d := h.attempt(t, au, a.ID); d.AmountDisputeLost.Minor != 2000 || d.AmountRefunded.Minor != 0 || d.Status != contracts.PaymentCaptured {
		t.Fatalf("after the loss %+v", d.Attempt)
	}

	// the merchant refunds 1000 in the Stripe dashboard: the charge says amount_refunded 1000 (and stays disputed)
	fake.mu.Lock()
	fake.charges["pi_test_1"]["amount_refunded"], fake.charges["pi_test_1"]["disputed"] = int64(1000), true
	fake.mu.Unlock()
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 200)
	d := h.attempt(t, au, a.ID)
	if d.Status != contracts.PaymentPartiallyRefunded || d.AmountRefunded.Minor != 1000 || d.AmountDisputeLost.Minor != 2000 ||
		d.AmountRefundable.Minor != 2000 || len(d.Refunds) != 1 || d.Refunds[0].Amount.Minor != 1000 {
		t.Fatalf("dashboard refund after a lost dispute %+v refunds %+v", d.Attempt, d.Refunds)
	}
	if evs := h.events(t, au, contracts.EventPaymentRefunded); len(evs) != 1 {
		t.Fatalf("refund events %d", len(evs))
	}
	// pulled again: nothing more
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 200)
	if d := h.attempt(t, au, a.ID); d.AmountRefunded.Minor != 1000 || len(d.Refunds) != 1 {
		t.Fatalf("second pull %+v", d.Attempt)
	}
}

// BUG-0473: a Checkout Session that completes with nothing paid (payment_status no_payment_required, amount_total 0,
// no PaymentIntent) is no capture: a pull answers amount_mismatch, the webhook is recorded as failed, and the attempt
// stays open with nothing captured (it used to be recorded as a capture of the full attempt amount).
func TestStripePaidSessionWithoutAmountIsNotACapture(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	now := h.env.Clock.Now()
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body := stripeEvent(t, "evt_acct_1", "account.updated", "acct_test1", acct, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	a, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	ref := h.attempt(t, au, a.ID).ProviderRef
	fake.mu.Lock()
	cs := fake.sessions[ref]
	cs["status"], cs["payment_status"], cs["amount_total"] = "complete", "no_payment_required", int64(0)
	free := fake.expanded(cs)
	fake.mu.Unlock()

	problem(t, h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/sync", tok, nil), 422, "amount_mismatch")
	body = stripeEvent(t, "evt_cs_free", "checkout.session.completed", "acct_test1", free, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	got, err := h.port.GetAttempt(h.ctx, au, a.ID)
	if err != nil || got.Status != contracts.PaymentRequiresAction || got.AmountCaptured.Minor != 0 {
		t.Fatalf("a session with nothing paid recorded as %+v %v", got, err)
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 0 {
		t.Fatalf("captured events %d", n)
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.webhook_events WHERE event_id = 'evt_cs_free' AND status = 'failed' AND error = 'amount_mismatch'`); n != 1 {
		t.Fatalf("webhook row of the free session: %d", n)
	}
}

// baseURLForTest returns the fake's URL as stored in the global settings.
func (f *fakeStripe) baseURLForTest(t *testing.T, h *harness) string {
	t.Helper()
	g, err := h.env.Deps.Settings.Get(h.ctx, nil, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	return g["stripe"].(map[string]any)["base_url"].(string)
}

func TestStripePlatformNotConfigured(t *testing.T) {
	h, _ := newLiveHarness(t)
	h.setGlobal(t, map[string]any{"stripe": map[string]any{"mode": "test"}})
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, au), nil))
	if st := providerOf(t, list.Data, "stripe"); st.Ready || st.Reason != "platform_not_configured" {
		t.Fatalf("unconfigured %+v", st)
	}
	problem(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", h.owner(t, au), nil), 503, "platform_not_configured")
	problem(t, h.do(t, "POST", "/hooks/payments/stripe", "", `{"id":"evt"}`, payment.StripeSignatureHeader, "t=1,v1=00"), 503, "platform_not_configured")

	// bKash in live mode needs the merchant's own credentials
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if bk := providerOf(t, list.Data, "bkash"); bk.Ready || bk.Reason != contracts.PaymentReasonCredentialsMissing || bk.Mode != "test" {
		t.Fatalf("bkash without credentials %+v", bk)
	}
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_key": "app-key-0123456789", "app_secret": "app-secret-0123456789", "username": "merchant", "password": "pass-0123456789"}}}), 200)
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if bk := providerOf(t, list.Data, "bkash"); !bk.Ready || bk.Reason != "" {
		t.Fatalf("bkash with credentials %+v", bk)
	}
	// live bKash is gated
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"bkash": map[string]any{"mode": "live"}}}), 200)
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if bk := providerOf(t, list.Data, "bkash"); bk.Ready || bk.Reason != contracts.PaymentReasonLiveGated {
		t.Fatalf("bkash live %+v", bk)
	}
}
