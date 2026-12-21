package e2e

import (
	"strings"
	"testing"
)

// TestPaymentsInternational: rails follow the workspace's country pack (ADR-0019 / ADR-0021). A workspace signed
// up in Australia gets the international rail — Stripe Connect, cards on a Stripe-hosted page (SAQ A), no cash on
// delivery, no bKash — while the Bangladeshi demo workspace can never enable Stripe.
func TestPaymentsInternational(t *testing.T) {
	e := E2E(t)
	w := e.NewWorkspace(t, "AU", "AU Shop")

	me := w.Owner.Get(t, "/v1/identity/me").Expect(t, 200)
	Eq(t, me, "workspace country", me.J.Get("tenant.country").Str(), "AU")
	Eq(t, me, "workspace currency", me.J.Get("tenant.currency").Str(), "AUD")
	Eq(t, me, "country pack", me.J.Get("tenant.pack.code").Str(), "INTL")
	Eq(t, me, "pack checkout providers", me.J.Get("tenant.pack.checkout_payment_providers").String(), `["stripe"]`)
	Check(t, me, !me.J.Get("tenant.pack.cash_on_delivery").Bool(), "the international pack offers no cash on delivery")

	// --- rails: stripe only ---------------------------------------------------------------------------------
	provs, pr := e.Providers(t, w.Owner)
	var available []string
	for name, p := range provs {
		if p.Get("available").Bool() {
			available = append(available, name)
		}
	}
	Eq(t, pr, "providers available to an AU workspace", strings.Join(available, ","), "stripe")
	Eq(t, pr, "bKash outside Bangladesh", provs["bkash"].Get("reason").Str(), "not_in_country_pack")
	Check(t, pr, provs["stripe"].Get("default").Bool(), "stripe is the INTL pack's default rail")
	en := w.Owner.Post(t, "/v1/payments/providers/bkash/enable", nil).Problem(t, 422, "provider_unavailable")
	Eq(t, en, "refusal reason", en.J.Get("reason").Str(), "not_in_country_pack")
	// ... and the Bangladeshi workspace cannot take Stripe
	bd := e.Owner.Post(t, "/v1/payments/providers/stripe/enable", nil).Problem(t, 422, "provider_unavailable")
	Eq(t, bd, "BD refusal reason", bd.J.Get("reason").Str(), "not_in_country_pack")
	bdp, bdr := e.Providers(t, e.Owner)
	Check(t, bdr, !bdp["stripe"].Get("enabled").Bool() && bdp["bkash"].Get("enabled").Bool(), "the demo workspace's rails changed")

	// --- Stripe Connect onboarding (Stripe-hosted; the simulator's TEST page here) ---------------------------
	ena := w.Owner.Post(t, "/v1/payments/providers/stripe/enable", nil).Expect(t, 200)
	s, _ := ena.J.Get("data").Find(func(p J) bool { return p.Get("name").Str() == "stripe" })
	Check(t, ena, s.Get("enabled").Bool(), "stripe not enabled")
	con := w.Owner.Post(t, "/v1/payments/providers/stripe/connect", nil).Expect(t, 200)
	Check(t, con, strings.HasPrefix(con.J.Get("account.external_account_id").Str(), "sim"), "connected account id %q", con.J.Get("account.external_account_id").Str())
	Check(t, con, !con.J.Get("account.charges_enabled").Bool(), "a fresh connected account cannot take charges before onboarding")
	onb := SimToken(t, con, con.J.Get("onboarding_url").Str())
	Eq(t, e.SimPage(t, onb), "onboarding page kind", e.SimPage(t, onb).J.Get("kind").Str(), "onboarding")
	e.SimComplete(t, onb, "approve")
	st := e.Eventually(t, "the connected account to take charges", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/payments/providers/stripe/status")
		return r, r.Status == 200 && r.J.Get("charges_enabled").Bool() && r.J.Get("status").Str() == "active"
	})
	Eq(t, st, "connected account country", st.J.Get("country").Str(), "AU")
	provs, pr = e.Providers(t, w.Owner)
	Check(t, pr, provs["stripe"].Get("ready").Bool() && provs["stripe"].Get("enabled").Bool(), "stripe not ready after onboarding")

	// --- card checkout -----------------------------------------------------------------------------------
	pid := w.Product(t, e, 4500, 2000, 3, "") // no currency: stock prices it in the workspace's AUD (BUG-0490; was D-491's workaround)
	prod := w.Owner.Get(t, "/v1/stock/products/"+pid).Expect(t, 200)
	Eq(t, prod, "product currency defaults to the workspace's", prod.J.Get("currency").Str(), "AUD")
	token := w.Link(t, pid, 2)
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	opts := page.J.Get("payment.options").Arr()
	Check(t, page, len(opts) == 1, "an AU store offers exactly one way to pay (card), got %s", page.J.Get("payment.options"))
	Eq(t, page, "the card option", opts[0].Get("method").Str(), "online:stripe")
	Eq(t, page, "card channel", opts[0].Get("channel").Str(), "card")
	Eq(t, page, "default payment", page.J.Get("payment.default").Str(), "online:stripe")
	Eq(t, page, "checkout currency follows the workspace", page.J.Get("totals.currency").Str(), "AUD")

	// international checkout (BUG-0490): no Bangladeshi districts or Dhaka zones; an Australian address, no phone
	Check(t, page, page.J.Get("address_form.model").Str() == "international" && !page.J.Get("districts").Exists() && !page.J.Get("delivery").Exists(),
		"an AU page asks for an international address: %s / %s", page.J.Get("address_form"), page.J.Get("delivery"))
	Eq(t, page, "shipping (free until the merchant sets a rate)", page.J.Get("shipping.ship_minor").Int(), int64(0))
	cust := SydneyCustomer("Olivia " + e.RunID)
	sub := e.OnlineSubmit(t, token, SubmitBody(cust, []Line{{pid, 2}}, "online:stripe", ""))
	total := sub.J.Get("totals.total_minor").Int()
	Eq(t, sub, "order currency", sub.J.Get("totals.currency").Str(), "AUD")
	Eq(t, sub, "payment currency", sub.J.Get("next_action.currency").Str(), "AUD")
	oid := w.Owner.Get(t, "/v1/sales/orders/by-number/"+sub.J.Get("order_number").Str()).Expect(t, 200).J.Get("id").Str()
	atts := e.OrderAttempts(t, w.Owner, oid)
	Check(t, sub, len(atts) == 1, "want one attempt, got %d", len(atts))
	aid := atts[0].Get("id").Str()
	a := e.Attempt(t, w.Owner, aid)
	Eq(t, a, "card attempt provider", a.J.Get("provider").Str(), "stripe")
	Eq(t, a, "card attempt amount", a.J.Get("amount.minor").Int(), total)

	sim := SimToken(t, sub, sub.J.Get("next_action.payment_url").Str())
	sp := e.SimPage(t, sim)
	Check(t, sp, strings.Contains(sp.J.Get("methods").String(), "card"), "the hosted page is a card page: %s", sp.J.Get("methods"))
	done := e.SimComplete(t, sim, "approve")
	Eq(t, done, "Stripe captures on approval", done.J.Get("status").Str(), "captured")
	a = e.WaitAttempt(t, w.Owner, aid, "captured")
	Eq(t, a, "captured", a.J.Get("amount_captured.minor").Int(), total)
	pm := a.J.Get("payment_method")
	Eq(t, a, "payment method type", pm.Get("type").Str(), "card")
	Check(t, a, len(pm.Get("last4").Str()) == 4 && pm.Get("brand").Str() != "", "card shown only as brand + last four: %s", pm)
	for _, k := range pm.Keys() {
		Check(t, a, k == "type" || k == "brand" || k == "last4" || k == "exp_month" || k == "exp_year", "card field %q stored (SAQ A: brand, last4, expiry only)", k)
	}
	o := e.Eventually(t, "the AU order to be confirmed as paid", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/sales/orders/"+oid)
		st := r.J.Get("status").Str()
		return r, r.Status == 200 && st != "draft" && st != "pending_verification"
	})
	Check(t, o, o.J.Get("status").Str() == "ready_for_dispatch" || o.J.Get("status").Str() == "dispatched", "AU order status %s", o.J.Get("status").Str())
	Eq(t, o, "AU order paid", o.J.Get("paid_minor").Int(), total)
	Eq(t, o, "AU order payment provider", o.J.Get("payment_provider").Str(), "stripe")

	// books (the AU workspace's own ledger): Dr card processor clearing / Cr customer advances, in AUD
	bp := e.Eventually(t, "the AU workspace's books to record the card payment", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/books/payments?order_id="+oid)
		return r, r.Status == 200 && len(r.J.Get("data").Arr()) == 1 && r.J.Get("data.0.state").Str() == "posted"
	})
	p := bp.J.Get("data.0")
	Eq(t, bp, "card payment method", p.Get("method").Str(), "card")
	Eq(t, bp, "card payment amount", p.Get("amount_minor").Int(), total)
	Eq(t, bp, "card payment currency", p.Get("currency").Str(), "AUD")
	ent := w.Owner.Get(t, "/v1/books/entries/"+p.Get("entry_id").Str()).Expect(t, 200)
	var dr, cr int64
	byCode := map[string]int64{}
	for _, l := range ent.J.Get("lines").Arr() {
		dr, cr = dr+l.Get("debit_minor").Int(), cr+l.Get("credit_minor").Int()
		byCode[l.Get("account_code").Str()] += l.Get("debit_minor").Int() - l.Get("credit_minor").Int()
	}
	Eq(t, ent, "card capture entry balances", dr, cr)
	Eq(t, ent, "Dr card processor clearing (1156)", byCode["1156"], total)
	Eq(t, ent, "Cr customer advances (2310)", -byCode["2310"], total)
	tb := w.Owner.Get(t, "/v1/books/reports/trial-balance").Expect(t, 200)
	Check(t, tb, tb.J.Get("balanced").Bool(), "the AU workspace's trial balance is not balanced")
}
