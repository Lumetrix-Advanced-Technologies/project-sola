package e2e

import (
	"strings"
	"testing"
)

// --- helpers of the card contingency scenario ------------------------------------------------------------------

// verifyContingencySwitchesDeclared: every switch of the contingency is a manifest flag of its module, visible in ops
// with its documented default (the contingencies OFF, the kill flags ON).
func (e *Env) verifyContingencySwitchesDeclared(t *testing.T) {
	t.Helper()
	want := map[string]bool{"payments.bd_card_contingency": false, "billing.bd_card_contingency": false, "payments.provider.sslcommerz.enabled": true,
		"payments.provider.bkash.enabled": true, "billing.provider.bkash.enabled": true,
		"billing.provider.nagad.enabled": true, "payments.live_mode": false, "billing.live_mode": false, "billing.suspend_on_nonpayment": true}
	for key, def := range want {
		module := key[:strings.Index(key, ".")]
		r := e.Ops.Get(t, "/ops/v1/modules/"+module+"/flags").Expect(t, 200)
		f, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("key").Str() == key })
		Check(t, r, ok, "flag %s is not declared by module %s", key, module)
		Eq(t, r, key+" default", f.Get("default").Bool(), def)
		Check(t, r, f.Get("description").Str() != "", "flag %s has no description for operators", key)
	}
}

// verifyDormantShopperSide: a Bangladeshi workspace with the contingency off sees bKash as before (never Nagad: Owletly's
// subscription rail only since 2026-12-07), SSLCommerz listed as unavailable (contingency_off) — and cannot set it up.
func (e *Env) verifyDormantShopperSide(t *testing.T, c *Client, who string) {
	t.Helper()
	provs, pr := e.Providers(t, c)
	for _, name := range []string{"bkash"} {
		p := provs[name]
		Check(t, pr, p.Get("available").Bool() && p.Get("enabled").Bool() && p.Get("ready").Bool() && !p.Get("killed").Bool(),
			"%s: %s is not available, enabled and ready: %s", who, name, p)
	}
	_, nagad := provs["nagad"]
	Check(t, pr, !nagad, "%s: Nagad is listed as a shopper rail", who)
	sc, ok := provs["sslcommerz"]
	Check(t, pr, ok, "%s: SSLCommerz is not listed (a Bangladeshi workspace sees it, dormant)", who)
	Check(t, pr, !sc.Get("available").Bool() && !sc.Get("enabled").Bool() && sc.Get("reason").Str() == "contingency_off",
		"%s: SSLCommerz must be dormant (unavailable, contingency_off): %s", who, sc)
	Eq(t, pr, who+": SSLCommerz methods", sc.Get("methods").String(), `["card"]`)
	en := c.Post(t, "/v1/payments/providers/sslcommerz/enable", nil).Problem(t, 422, "provider_unavailable")
	Eq(t, en, who+": refusal reason", en.J.Get("reason").Str(), "contingency_off")
	c.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "dormant01", "store_passwd": "dormant-secret"}}}).Problem(t, 422, "provider_unavailable")
}

// verifyDormantCheckout: the demo store's checkout page offers no card and refuses one.
func (e *Env) verifyDormantCheckout(t *testing.T) {
	t.Helper()
	p := e.NewProduct(t, ProductSpec{Label: "Dormant", ListPrice: 120000, Cost: 50000, Qty: 2})
	token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	Eq(t, page, "the demo checkout's methods", strings.Join(optionMethods(page), ","), "cod,online:bkash")
	_, card := page.J.Get("payment.options").Find(func(o J) bool {
		return o.Get("channel").Str() == "card" || o.Get("provider").Str() == "sslcommerz"
	})
	Check(t, page, !card, "a dormant contingency offers a card at checkout")
	r := e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Dormant "+e.RunID, 3), []Line{{p.ID, 1}}, "online:sslcommerz", "")).Expect(t, 400)
	_, field := r.J.Get("errors").Find(func(f J) bool { return f.Get("field").Str() == "payment_method" })
	Check(t, r, field, "a card payment while dormant must be refused on payment_method")
}

// verifyNoCardSubscription: a Bangladeshi workspace with the subscription switch off sees no card anywhere in billing.
func (e *Env) verifyNoCardSubscription(t *testing.T, c *Client, who string) {
	t.Helper()
	s := e.Subscription(t, c)
	Check(t, s, !s.J.Get("card_contingency").Exists(), "%s sees the card contingency while it is off: %s", who, s.J.Get("card_contingency"))
	Eq(t, s, who+": rail", s.J.Get("rail").Str(), "bkash")
	var pays []string
	for _, p := range s.J.Get("pay_providers").Arr() {
		pays = append(pays, p.Get("name").Str())
	}
	Eq(t, s, who+": Owletly invoices are paid by bKash or Nagad", strings.Join(pays, ","), "bkash,nagad")
	plans := c.Get(t, "/v1/billing/plans").Expect(t, 200)
	for _, p := range plans.J.Get("data").Arr() {
		Check(t, plans, !p.Get("card").Exists(), "%s: plan %s carries a card price while the contingency is off", who, p.Get("code").Str())
	}
}

// providerSnapshot is one read of GET /v1/payments/providers.
type providerSnapshot struct {
	res    *Res
	byName map[string]J
}

// waitProviders polls the workspace's providers until pred holds (flags are cached per process; other processes
// converge within the cache TTL).
func (e *Env) waitProviders(t *testing.T, c *Client, what string, pred func(map[string]J) bool) providerSnapshot {
	t.Helper()
	var snap providerSnapshot
	e.Eventually(t, what, func() (*Res, bool) {
		r := c.Get(t, "/v1/payments/providers")
		m := map[string]J{}
		for _, p := range r.J.Get("data").Arr() {
			m[p.Get("name").Str()] = p
		}
		snap = providerSnapshot{res: r, byName: m}
		return r, r.Status == 200 && pred(m)
	})
	return snap
}

// shopLegalName is the pilot workspace's legal name on its shopper pages (BUG-0600); shopIdentityNumber the trade
// licence shield's seller disclosure shows next to the owner's name (one number for every shopper page).
const (
	shopLegalName      = "E2E BD Card Ltd"
	shopIdentityNumber = "TRAD/DNCC/0001/2026"
)

// completeShopSite gives a workspace every item of checkout's shop setup checklist (BUG-0600): its details, shield's
// business identity number (one number for every shopper page) and the four policies, each reviewed by the merchant.
func (e *Env) completeShopSite(t *testing.T, c *Client) {
	t.Helper()
	v := c.Get(t, "/v1/checkout/shop").Expect(t, 200)
	Check(t, v, !v.J.Get("complete").Bool() && v.J.Get("card_needs_complete").Bool(), "a fresh workspace's shop checklist: %s", v.J.Get("checklist"))
	c.Put(t, "/v1/checkout/shop/details", map[string]any{"legal_name": shopLegalName, "address": "House 12, Road 5, Dhanmondi, Dhaka 1205",
		"phone": "+880 1712-345678", "email": "shop@bdcard.e2e.owletly.test"}).Expect(t, 200)
	c.Put(t, "/v1/shield/settings", map[string]any{"merchant_identity_type": "trade_licence", "merchant_identity_number": shopIdentityNumber}).Expect(t, 200)
	c.Put(t, "/v1/checkout/shop/policies/terms", map[string]any{"body": "Terms with [[a blank]] left in them.", "reviewed": true}).Problem(t, 422, "template_blanks_left")
	c.Put(t, "/v1/checkout/shop/policies/terms", map[string]any{"body": "Terms with [[a blank whose brackets were cut.", "reviewed": true}).Problem(t, 422, "template_blanks_left")
	for _, k := range []string{"terms", "refund", "privacy", "delivery"} {
		c.Put(t, "/v1/checkout/shop/policies/"+k, map[string]any{"body": shopLegalName + " " + k + " policy: questions are answered within 72 hours.",
			"reviewed": true}).Expect(t, 200)
	}
	v = c.Get(t, "/v1/checkout/shop").Expect(t, 200)
	Check(t, v, v.J.Get("complete").Bool(), "the shop checklist after filling it: %s", v.J.Get("checklist"))
}

// consented ticks the consent box (accept_terms) in a submit or consent body, agreeing to the policy versions the page
// shows (accepted_policies: a page opened before the shop changed one is refused with 409 policies_changed).
func consented(page *Res, b map[string]any) map[string]any {
	var shown []map[string]any
	for _, p := range page.J.Get("site.policies").Arr() {
		for _, k := range page.J.Get("site.consent_policies").Arr() {
			if k.Str() == p.Get("kind").Str() {
				shown = append(shown, map[string]any{"kind": p.Get("kind").Str(), "version": p.Get("version").Int()})
			}
		}
	}
	b["accept_terms"], b["accepted_policies"] = true, shown
	return b
}

// optionMethods lists a checkout page's payment methods in order.
func optionMethods(page *Res) []string {
	var out []string
	for _, o := range page.J.Get("payment.options").Arr() {
		out = append(out, o.Get("method").Str())
	}
	return out
}

// entryByCode reads a journal entry of the workspace c belongs to and nets its lines per account code (debit − credit).
func entryByCode(t *testing.T, c *Client, id string) (*Res, map[string]int64) {
	t.Helper()
	r := c.Get(t, "/v1/books/entries/"+id).Expect(t, 200)
	var dr, cr int64
	out := map[string]int64{}
	for _, l := range r.J.Get("lines").Arr() {
		d, k := l.Get("debit_minor").Int(), l.Get("credit_minor").Int()
		dr, cr = dr+d, cr+k
		out[l.Get("account_code").Str()] += d - k
	}
	Check(t, r, dr == cr && dr > 0, "journal entry %s does not balance: %d / %d", id, dr, cr)
	return r, out
}

// trialNet is an account's closing balance (debit − credit) in a trial balance.
func trialNet(tb *Res, code string) int64 {
	for _, row := range tb.J.Get("rows").Arr() {
		if row.Get("code").Str() == code {
			return row.Get("closing_debit_minor").Int() - row.Get("closing_credit_minor").Int()
		}
	}
	return 0
}
