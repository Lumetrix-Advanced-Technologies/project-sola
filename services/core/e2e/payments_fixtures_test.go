package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Helpers of the payments scenarios (ADR-0021): online prepayment through the payments module (Flow B), platform
// billing (Flow A), the payment simulators' TEST page API and their signed webhooks. The stack runs with
// OWLETLY_INTEGRATIONS_MODE=simulator: every provider is the payment kind's simulator and no money moves.

// ---------------------------------------------------------------------------------------------------------
// Simulator TEST page (what apps/checkout's /pay/sim/:token page calls) and simulator webhooks
// ---------------------------------------------------------------------------------------------------------

// SimToken extracts the simulator session token from a hosted-page URL (…/pay/sim/<token>).
func SimToken(t *testing.T, r *Res, pageURL string) string {
	t.Helper()
	i := strings.Index(pageURL, "/pay/sim/")
	Check(t, r, i >= 0, "not a simulator TEST page URL (is the stack in simulator mode?): %q", pageURL)
	tok := pageURL[i+len("/pay/sim/"):]
	if j := strings.IndexAny(tok, "?#"); j >= 0 {
		tok = tok[:j]
	}
	return tok
}

// SimPage reads a simulator session as the TEST page does.
func (e *Env) SimPage(t *testing.T, token string) *Res {
	t.Helper()
	r := e.Public.Get(t, "/public/v1/payments/sim/"+token).Expect(t, 200)
	Check(t, r, r.J.Get("test").Bool(), "the simulator page must say TEST (no money moves)")
	return r
}

// SimComplete presses a TEST page button (approve | decline | cancel); the simulator then delivers its webhooks
// to the owning module synchronously.
func (e *Env) SimComplete(t *testing.T, token, outcome string) *Res {
	t.Helper()
	return e.Public.Post(t, "/public/v1/payments/sim/"+token+"/complete", map[string]any{"outcome": outcome}).Expect(t, 200)
}

// simWebhookKey is the payment simulators' webhook signing key, derived from the link secret exactly as
// payment.SimulatorWebhookKey derives it (dev stacks only: the suite plays the simulator, like SignedHook plays
// the courier).
func (e *Env) simWebhookKey() string {
	m := hmac.New(sha256.New, []byte(e.Cfg.HookSecret))
	m.Write([]byte("owletly/payment-simulator/webhook/v1"))
	return hex.EncodeToString(m.Sum(nil))
}

// signTimestamped is the Stripe-style scheme "t=<unix>,v1=<hex HMAC-SHA256(key, "<t>.<body>")>".
func signTimestamped(key string, at time.Time, body []byte) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

// SimEvent is a simulator webhook body (the fields of payment.Event the receivers read).
type SimEvent struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	ProviderType string         `json:"provider_type"`
	Provider     string         `json:"provider"`
	Mode         string         `json:"mode"`
	CreatedAt    time.Time      `json:"created_at"`
	TenantID     string         `json:"tenant_id"`
	Owner        string         `json:"owner,omitempty"`
	Reference    string         `json:"reference,omitempty"`
	AttemptID    string         `json:"attempt_id,omitempty"`
	PaymentID    string         `json:"payment_id,omitempty"`
	Status       string         `json:"status,omitempty"`
	Amount       map[string]any `json:"amount,omitempty"`
}

// SimHook delivers a simulator webhook to /hooks/<owner>/simulator signed with key (e.simWebhookKey() for a
// genuine delivery, anything else for a forged one).
func (e *Env) SimHook(t *testing.T, owner, key string, ev SimEvent) *Res {
	t.Helper()
	raw, err := json.Marshal(ev)
	must.NoErr(t, err)
	return e.Public.Do(t, http.MethodPost, "/hooks/"+owner+"/simulator", raw,
		Header("X-Owletly-Signature", signTimestamped(key, time.Now(), raw)), Header("X-Owletly-Simulator", ev.Provider),
		Header("X-Owletly-Event-Id", ev.ID))
}

// ---------------------------------------------------------------------------------------------------------
// Payments (Flow B)
// ---------------------------------------------------------------------------------------------------------

// Attempt reads a payment attempt with its refunds and webhook trail.
func (e *Env) Attempt(t *testing.T, c *Client, id string) *Res {
	t.Helper()
	return c.Get(t, "/v1/payments/attempts/"+id).Expect(t, 200)
}

// WaitAttempt waits until the attempt is in one of statuses.
func (e *Env) WaitAttempt(t *testing.T, c *Client, id string, statuses ...string) *Res {
	t.Helper()
	return e.Eventually(t, fmt.Sprintf("payment attempt %s to reach %v", id, statuses), func() (*Res, bool) {
		r := c.Get(t, "/v1/payments/attempts/"+id)
		for _, s := range statuses {
			if r.Status == 200 && r.J.Get("status").Str() == s {
				return r, true
			}
		}
		return r, false
	})
}

// OrderAttempts lists the payment attempts of a sales order (oldest first).
func (e *Env) OrderAttempts(t *testing.T, c *Client, orderID string) []J {
	t.Helper()
	r := c.Get(t, "/v1/payments/attempts?ref_type=sales.order&ref_id="+orderID).Expect(t, 200)
	out := r.J.Get("data").Arr()
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Providers lists the tenant's payment providers keyed by name.
func (e *Env) Providers(t *testing.T, c *Client) (map[string]J, *Res) {
	t.Helper()
	r := c.Get(t, "/v1/payments/providers").Expect(t, 200)
	out := map[string]J{}
	for _, p := range r.J.Get("data").Arr() {
		out[p.Get("name").Str()] = p
	}
	return out, r
}

// OnlineStatus reads a pay-first order's public status page (GET /public/v1/checkout/orders/{token}/status).
func (e *Env) OnlineStatus(t *testing.T, statusToken string) *Res {
	t.Helper()
	return e.Public.Get(t, "/public/v1/checkout/orders/"+statusToken+"/status").Expect(t, 200)
}

// WaitOnlineState waits until the public status of a pay-first order shows the online payment in state.
func (e *Env) WaitOnlineState(t *testing.T, statusToken, state string) *Res {
	t.Helper()
	return e.Eventually(t, "the order page to show the online payment "+state, func() (*Res, bool) {
		r := e.Public.Get(t, "/public/v1/checkout/orders/"+statusToken+"/status")
		return r, r.Status == 200 && r.J.Get("payment.state").Str() == state
	})
}

// OnlineSubmit submits a cart link with an online payment method ("online:<provider>") and checks the answer: a
// draft order waiting for the payment, with a hosted payment page for the order total.
func (e *Env) OnlineSubmit(t *testing.T, token string, body map[string]any, opts ...Opt) *Res {
	t.Helper()
	r := e.Submit(t, token, body, opts...)
	Eq(t, r, "pay-first order status", r.J.Get("status").Str(), "draft")
	Eq(t, r, "pay-first stage", r.J.Get("stage").Str(), "awaiting_payment")
	Eq(t, r, "next action", r.J.Get("next_action.type").Str(), "pay_online")
	Check(t, r, r.J.Get("next_action.payment_url").Str() != "", "pay_online without a payment_url")
	Eq(t, r, "amount to pay == order total", r.J.Get("next_action.amount_minor").Int(), r.J.Get("totals.total_minor").Int())
	Eq(t, r, "online payment state", r.J.Get("payment.state").Str(), "awaiting_payment")
	return r
}

// BooksPayments lists the books payments of an order.
func (e *Env) BooksPayments(t *testing.T, c *Client, orderID string) *Res {
	t.Helper()
	return c.Get(t, "/v1/books/payments?order_id="+orderID).Expect(t, 200)
}

// ---------------------------------------------------------------------------------------------------------
// Operator levers (restored when the test ends)
// ---------------------------------------------------------------------------------------------------------

// OpsAction runs a manifest action through /ops/v1 and expects 200; tenantID "" runs a global action.
func (e *Env) OpsAction(t *testing.T, module, key, tenantID string, input map[string]any) *Res {
	t.Helper()
	body := map[string]any{"reason": "e2e " + e.RunID, "confirm": true}
	if input != nil {
		body["input"] = input
	}
	if tenantID != "" {
		body["tenant_id"] = tenantID
	}
	return e.Ops.Post(t, "/ops/v1/modules/"+module+"/actions/"+key, body).Expect(t, 200)
}

// OpsTenantFlag sets a flag for one tenant through /ops/v1 and puts the previous tenant override back (or clears
// it) when the test ends — also when it fails. The previous override is read from the module's flags in the
// tenant's scope (GET /ops/v1/flags/{key} is the global view: it never shows a tenant override, so a flag the seed
// turned on for the demo tenant — shield.auto_dispatch — used to be cleared instead of restored).
func (e *Env) OpsTenantFlag(t *testing.T, key, tenantID string, value bool) (restore func()) {
	t.Helper()
	module := key[:strings.Index(key, ".")]
	before := e.Ops.Get(t, "/ops/v1/modules/"+module+"/flags?tenant_id="+tenantID).Expect(t, 200)
	cur, ok := before.J.Get("data").Find(func(f J) bool { return f.Get("key").Str() == key })
	Check(t, before, ok, "flag %s is not declared by module %s", key, module)
	prev := cur.Get("tenant").Raw() // nil = no tenant override
	var once sync.Once
	restore = func() {
		once.Do(func() {
			r := e.Ops.call(http.MethodPut, "/ops/v1/flags/"+key, map[string]any{"value": prev, "tenant_id": tenantID,
				"reason": "e2e restore " + e.RunID}, nil)
			if r.Status != 200 {
				t.Errorf("restore flag %s: %s", key, r.Dump())
			}
		})
	}
	t.Cleanup(restore)
	r := e.Ops.Put(t, "/ops/v1/flags/"+key, map[string]any{"value": value, "tenant_id": tenantID, "reason": "e2e " + e.RunID}).Expect(t, 200)
	Check(t, r, r.J.Get("effective").Bool() == value || r.J.Get("tenant").Bool() == value, "flag %s not set to %v for the tenant", key, value)
	return restore
}

// ---------------------------------------------------------------------------------------------------------
// Fresh workspaces (public sign-up, one per scenario that changes tenant-wide state)
// ---------------------------------------------------------------------------------------------------------

// Workspace is a tenant signed up through the public form for one scenario.
type Workspace struct {
	ID      string
	Slug    string
	Country string
	Email   string
	Owner   *Client
	Signup  *Res
	whID    string
}

// NewWorkspace signs up a fresh workspace in country (ISO 3166-1 alpha-2; its country pack selects the payment
// rails) through POST /public/v1/identity/auth/signup (e.SignUp: the operator creates it where sign-up is closed).
func (e *Env) NewWorkspace(t *testing.T, country, label string) *Workspace {
	t.Helper()
	slug := strings.ToLower(strings.ReplaceAll(e.Uniq("e2e-"+strings.ToLower(country)), "_", "-"))
	r := e.SignUp(t, map[string]any{
		"tenant_name": "E2E " + label + " " + e.RunID, "slug": slug, "email": slug + "@e2e.owletly.test",
		"password": "e2e-only-" + slug, "name": "E2E Owner " + e.RunID, "country": country,
	})
	w := &Workspace{ID: r.J.Get("tenant.id").Str(), Slug: slug, Country: country, Email: slug + "@e2e.owletly.test",
		Owner: e.As("ws-"+strings.ToLower(country)+"-owner", r.J.Get("access_token").Str()), Signup: r}
	Check(t, r, w.ID != "" && w.ID != e.TenantID && w.Owner.Token != "", "sign-up did not return a new tenant and token")
	return w
}

// Product creates a stocked product in the workspace (currency: the workspace's, or "" for the stock default).
func (w *Workspace) Product(t *testing.T, e *Env, price, cost int64, qty int, currency string) string {
	t.Helper()
	if w.whID == "" {
		w.whID = e.DefaultWarehouse(t, w.Owner) // provisioned asynchronously after the sign-up (BUG-0965)
	}
	body := map[string]any{"sku": "E2E-" + strings.ToUpper(e.Uniq("W")), "name": "E2E item " + e.RunID, "list_price_minor": price,
		"cost_minor": cost}
	if currency != "" {
		body["currency"] = currency
	}
	r := w.Owner.Post(t, "/v1/stock/products", body).Expect(t, 201)
	id := r.J.Get("id").Str()
	w.Owner.Post(t, "/v1/stock/moves", map[string]any{"kind": "receipt", "lines": []map[string]any{{"product_id": id,
		"qty": strconv.Itoa(qty), "warehouse_id": w.whID, "unit_cost_minor": cost}}}).Expect(t, 201)
	return id
}

// Link creates a staff checkout link in the workspace and returns its token.
func (w *Workspace) Link(t *testing.T, productID string, qty int) string {
	t.Helper()
	r := w.Owner.Post(t, "/v1/checkout/links", map[string]any{"cart": []map[string]any{{"product_id": productID, "qty": strconv.Itoa(qty)}},
		"channel": "messenger"}).Expect(t, 201)
	return LinkToken(r.J.Get("url").Str())
}

// ---------------------------------------------------------------------------------------------------------
// Billing (Flow A)
// ---------------------------------------------------------------------------------------------------------

// Subscription reads a workspace's subscription summary (GET /v1/billing/subscription).
func (e *Env) Subscription(t *testing.T, c *Client) *Res {
	t.Helper()
	return c.Get(t, "/v1/billing/subscription").Expect(t, 200)
}

// WaitSubscription waits until the subscription satisfies pred.
func (e *Env) WaitSubscription(t *testing.T, c *Client, what string, pred func(J) bool) *Res {
	t.Helper()
	return e.Eventually(t, "subscription: "+what, func() (*Res, bool) {
		r := c.Get(t, "/v1/billing/subscription")
		return r, r.Status == 200 && pred(r.J)
	})
}

// RunDunning runs billing's sweep for ONE workspace as of a (dev) time through the ops action.
func (e *Env) RunDunning(t *testing.T, tenantID string, asOf time.Time) *Res {
	t.Helper()
	return e.OpsAction(t, "billing", "billing.run_dunning", "", map[string]any{"tenant_id": tenantID, "as_of": asOf.UTC().Format(time.RFC3339)})
}

// PayLink follows a billing pay link (GET /public/v1/billing/pay/{token} → 303 to the provider page) and returns
// the simulator token of the page it lands on.
func (e *Env) PayLink(t *testing.T, payURL string) string {
	t.Helper()
	u, err := url.Parse(payURL)
	if err != nil {
		t.Fatalf("pay url %q: %v", payURL, err)
	}
	r := e.Public.Get(t, u.RequestURI()).Expect(t, 303)
	loc := r.Header.Get("Location")
	return SimToken(t, r, loc)
}
