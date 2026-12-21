package e2e

import (
	"strings"
	"testing"
	"time"
)

// Platform billing (ADR-0021 Flow A): a merchant pays Owletly for its subscription on the rail of its country pack.
// Each scenario signs up its own workspace — dunning ends in a suspension, which must never touch the demo tenant —
// and moves only that workspace through time (billing.run_dunning {tenant_id, as_of}).

// TestBillingBkash: a Bangladeshi workspace buys a plan with bKash (invoice → TEST page → active); its renewal goes
// unpaid → past_due → grace → suspended through the tenant_suspended path (the API answers 403) → the owner pays
// the stable pay link from the notice → the workspace is reactivated at once.
func TestBillingBkash(t *testing.T) {
	e := E2E(t)
	w := e.NewWorkspace(t, "BD", "BD Billing")

	s := e.Subscription(t, w.Owner)
	Eq(t, s, "new workspace status", s.J.Get("status").Str(), "trialing")
	Eq(t, s, "BD rail", s.J.Get("rail").Str(), "bkash")
	Eq(t, s, "BD collection", s.J.Get("collection").Str(), "owletly_managed")
	Eq(t, s, "BD billing currency", s.J.Get("currency").Str(), "BDT")
	Check(t, s, strings.Contains(s.J.Get("legal_issuer").Str(), "Owletly team"), "legal issuer %q should present the one Owletly team", s.J.Get("legal_issuer").Str())
	plans := w.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
	closer, ok := plans.J.Get("data").Find(func(p J) bool { return p.Get("code").Str() == "closer" })
	Check(t, plans, ok, "no closer plan in the catalog")
	price := closer.Get("amount.minor").Int()
	Eq(t, plans, "plans are priced in the workspace's billing currency", closer.Get("amount.currency").Str(), "BDT")
	Check(t, plans, price > 0, "closer plan without a price")

	// --- buy a plan: an invoice with a bKash pay page ------------------------------------------------------
	co := w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer"}).Expect(t, 200)
	Eq(t, co, "checkout next action", co.J.Get("next_action.type").Str(), "redirect")
	inv := co.J.Get("subscription.open_invoice")
	Eq(t, co, "invoice kind", inv.Get("kind").Str(), "subscribe")
	Eq(t, co, "invoice status", inv.Get("status").Str(), "open")
	Eq(t, co, "invoice amount", inv.Get("amount_minor").Int(), price)
	Check(t, co, strings.HasPrefix(inv.Get("number").Str(), "OWL-BD-"), "BD invoice number %q", inv.Get("number").Str())
	Check(t, co, inv.Get("pay_url").Str() != "", "open invoice without a pay link")
	sim := SimToken(t, co, co.J.Get("next_action.url").Str())
	sp := e.SimPage(t, sim)
	Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), "bkash")
	Eq(t, sp, "TEST page owner", sp.J.Get("owner").Str(), "billing")
	Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), price)
	e.SimComplete(t, sim, "approve")
	s = e.WaitSubscription(t, w.Owner, "active on closer after the bKash payment", func(j J) bool {
		return j.Get("status").Str() == "active" && j.Get("plan").Str() == "closer"
	})
	Check(t, s, !s.J.Get("open_invoice").Exists(), "the paid invoice is still open")
	paid := w.Owner.Get(t, "/v1/billing/invoices/"+inv.Get("id").Str()).Expect(t, 200)
	Eq(t, paid, "invoice paid", paid.J.Get("status").Str(), "paid")
	ob := e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
	Eq(t, ob, "ops: plan", ob.J.Get("subscription.plan").Str(), "closer")
	Check(t, ob, ob.J.Get("in_good_standing").Bool(), "ops: a paid-up workspace is in good standing")
	periodEnd, err := time.Parse(time.RFC3339Nano, s.J.Get("current_period_end").Str())
	Check(t, s, err == nil && periodEnd.After(time.Now().Add(27*24*time.Hour)), "period end %q", s.J.Get("current_period_end").Str())

	// --- the renewal goes unpaid -------------------------------------------------------------------------
	at := func(d time.Duration) time.Time { return periodEnd.Add(d + time.Minute) }
	rep := e.RunDunning(t, w.ID, at(0))
	Eq(t, rep, "the scoped sweep processes one workspace", rep.J.Get("result.tenants").Int(), 1)
	s = e.Subscription(t, w.Owner)
	Eq(t, s, "day 0: still active", s.J.Get("status").Str(), "active")
	renewal := s.J.Get("open_invoice")
	Eq(t, s, "renewal invoice", renewal.Get("kind").Str(), "renewal")
	Eq(t, s, "renewal amount", renewal.Get("amount_minor").Int(), price)
	payURL := renewal.Get("pay_url").Str()
	Check(t, s, payURL != "", "renewal invoice without a pay link")
	Eq(t, s, "banner on the due date", s.J.Get("banner.state").Str(), "invoice_due")

	e.RunDunning(t, w.ID, at(24*time.Hour))
	s = e.Subscription(t, w.Owner)
	Eq(t, s, "day 1", s.J.Get("status").Str(), "past_due")
	e.RunDunning(t, w.ID, at(7*24*time.Hour))
	s = e.Subscription(t, w.Owner)
	Eq(t, s, "day 7: final notice", s.J.Get("status").Str(), "grace")
	Eq(t, s, "grace banner", s.J.Get("banner.state").Str(), "grace")
	Eq(t, s, "the banner carries the pay link", s.J.Get("banner.pay_url").Str(), payURL)
	ob = e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
	Check(t, ob, !ob.J.Get("in_good_standing").Bool(), "ops: a workspace in grace is not in good standing")

	e.RunDunning(t, w.ID, at(14*24*time.Hour))
	e.Eventually(t, "the suspended workspace's API to answer 403 tenant_suspended", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/billing/subscription")
		return r, r.Status == 403 && r.J.Get("code").Str() == "tenant_suspended"
	})
	w.Owner.Get(t, "/v1/sales/orders").Problem(t, 403, "tenant_suspended")
	ten := e.Ops.Get(t, "/ops/v1/tenants/"+w.ID).Expect(t, 200)
	Eq(t, ten, "platform tenant status", ten.J.Get("status").Str(), "suspended")
	ob = e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
	Eq(t, ob, "ops: subscription status", ob.J.Get("subscription.status").Str(), "suspended")
	// BUG-0453: ops lists the workspace's invoices from billing, newest first, with the ids billing's actions take
	Eq(t, ob, "ops: the latest invoice is the unpaid renewal", ob.J.Get("invoices.0.id").Str(), renewal.Get("id").Str())
	Eq(t, ob, "ops: the unpaid renewal is open", ob.J.Get("invoices.0.status").Str(), "open")
	_, purchased := ob.J.Get("invoices").Find(func(r J) bool {
		return r.Get("id").Str() == inv.Get("id").Str() && r.Get("status").Str() == "paid" && r.Get("paid_at").Exists()
	})
	Check(t, ob, purchased, "ops: the paid purchase invoice is not listed")
	// BUG-0438: the owner's sign-in is refused without a session but says where to pay (the notice's link)
	li := e.Public.Post(t, "/public/v1/identity/auth/login", map[string]any{"email": w.Email, "password": "e2e-only-" + w.Slug}).Problem(t, 403, "tenant_suspended")
	Check(t, li, li.J.Get("access_token").Str() == "", "a suspended workspace's owner got a session")
	Eq(t, li, "the refused sign-in names the workspace", li.J.Get("workspace").Str(), w.Slug)
	Eq(t, li, "the refused sign-in carries the pay link", li.J.Get("pay_url").Str(), payURL)
	Eq(t, li, "the refused sign-in pays by pay link", li.J.Get("pay_via").Str(), "pay_link")
	Eq(t, li, "the refused sign-in names the invoice", li.J.Get("invoice_number").Str(), renewal.Get("number").Str())

	// --- the owner pays the link from the notice (it works while suspended) → reactivated ---------------------
	tok := e.PayLink(t, payURL)
	e.SimComplete(t, tok, "approve")
	e.Eventually(t, "the workspace to be reactivated by the payment", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/billing/subscription")
		return r, r.Status == 200 && r.J.Get("status").Str() == "active"
	})
	w.Owner.Get(t, "/v1/sales/orders").Expect(t, 200)
	ten = e.Ops.Get(t, "/ops/v1/tenants/"+w.ID).Expect(t, 200)
	Eq(t, ten, "platform tenant status after the payment", ten.J.Get("status").Str(), "active")
	ri := w.Owner.Get(t, "/v1/billing/invoices/"+renewal.Get("id").Str()).Expect(t, 200)
	Eq(t, ri, "renewal invoice paid", ri.J.Get("status").Str(), "paid")
	dun := w.Owner.Get(t, "/v1/billing/dunning").Expect(t, 200)
	kinds := map[string]bool{}
	for _, d := range dun.J.Get("data").Arr() {
		kinds[d.Get("kind").Str()] = true
	}
	Check(t, dun, kinds["past_due"] && kinds["grace"] && kinds["suspended"], "dunning record lacks past_due/grace/suspended: %v", kinds)
	// paying twice is not possible: the link now says the invoice is closed
	again := e.Public.Get(t, e.Path(t, payURL)).Expect(t, 303)
	Check(t, again, !strings.Contains(again.Header.Get("Location"), "/pay/sim/"), "a paid invoice's link opened a new payment: %s", again.Header.Get("Location"))
}

// TestBillingStripe: an Australian workspace pays by card through Stripe Billing on the team's Stripe account
// (simulator): the subscription is mirrored from verified webhooks, then cancelled at the period end.
func TestBillingStripe(t *testing.T) {
	e := E2E(t)
	w := e.NewWorkspace(t, "AU", "AU Billing")
	s := e.Subscription(t, w.Owner)
	Eq(t, s, "INTL rail", s.J.Get("rail").Str(), "stripe")
	Eq(t, s, "INTL collection", s.J.Get("collection").Str(), "provider_managed")
	Eq(t, s, "AU billing currency", s.J.Get("currency").Str(), "AUD")
	Check(t, s, strings.Contains(s.J.Get("legal_issuer").Str(), "Owletly team"), "legal issuer %q", s.J.Get("legal_issuer").Str())
	Eq(t, s, "provider mode badge", s.J.Get("provider_mode").Str(), "simulator")
	w.Owner.Post(t, "/v1/billing/portal", nil).Expect(t, 422)

	// the trial is over (an operator ends it: the free plan now), then the owner buys a plan by card
	e.OpsAction(t, "billing", "billing.set_plan", w.ID, map[string]any{"plan_code": "free", "reason": "e2e: trial over"})
	s = e.WaitSubscription(t, w.Owner, "the free plan after the trial", func(j J) bool { return j.Get("plan").Str() == "free" && j.Get("status").Str() == "active" })
	plans := w.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
	closer, _ := plans.J.Get("data").Find(func(p J) bool { return p.Get("code").Str() == "closer" })
	Eq(t, plans, "AUD plan price", closer.Get("amount.currency").Str(), "AUD")
	co := w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer"}).Expect(t, 200)
	Eq(t, co, "Stripe Checkout redirect", co.J.Get("next_action.type").Str(), "redirect")
	sim := SimToken(t, co, co.J.Get("next_action.url").Str())
	sp := e.SimPage(t, sim)
	Eq(t, sp, "subscription page", sp.J.Get("kind").Str(), "subscription")
	Eq(t, sp, "card price", sp.J.Get("price.amount.minor").Int(), closer.Get("amount.minor").Int())
	Eq(t, sp, "card price currency", sp.J.Get("price.amount.currency").Str(), "AUD")
	Eq(t, sp, "no trial left", sp.J.Get("trial_days").Int(), 0)
	done := e.SimComplete(t, sim, "approve")
	// the payer's redirect is never trusted: the state comes from the verified subscription webhooks
	s = e.WaitSubscription(t, w.Owner, "active on closer, mirrored from Stripe", func(j J) bool {
		return j.Get("status").Str() == "active" && j.Get("plan").Str() == "closer"
	})
	Eq(t, s, "card amount", s.J.Get("amount.minor").Int(), closer.Get("amount.minor").Int())
	Check(t, s, s.J.Get("portal_available").Bool(), "a Stripe-managed subscription offers the customer portal")
	if ret := done.J.Get("redirect_url").Str(); ret != "" {
		back := e.Public.Get(t, e.Path(t, ret)).Expect(t, 303)
		Check(t, back, strings.Contains(back.Header.Get("Location"), "result="), "billing return redirect %q", back.Header.Get("Location"))
	}
	pt := w.Owner.Post(t, "/v1/billing/portal", nil).Expect(t, 200)
	Check(t, pt, pt.J.Get("next_action.type").Str() == "redirect" && pt.J.Get("next_action.url").Str() != "", "portal without a redirect")
	ob := e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
	Eq(t, ob, "ops: collection", ob.J.Get("subscription.collection").Str(), "provider_managed")
	Check(t, ob, ob.J.Get("in_good_standing").Bool(), "ops: a paying card subscription is in good standing")

	// cancel at the period end: still active (and paid) until then
	c := w.Owner.Post(t, "/v1/billing/subscription/cancel", nil).Expect(t, 200)
	Check(t, c, c.J.Get("scheduled").Bool(), "cancellation should be scheduled for the period end")
	s = e.WaitSubscription(t, w.Owner, "cancel_at_period_end", func(j J) bool { return j.Get("cancel_at_period_end").Bool() })
	Eq(t, s, "still active until the period end", s.J.Get("status").Str(), "active")
	Eq(t, s, "plan kept until the period end", s.J.Get("plan").Str(), "closer")
	w.Owner.Post(t, "/v1/billing/subscription/cancel", nil).Expect(t, 200) // idempotent
	ob = e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
	Check(t, ob, ob.J.Get("subscription.cancel_at_period_end").Bool(), "ops does not show the scheduled cancellation")
}
