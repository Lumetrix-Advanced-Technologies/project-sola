package e2e

import (
	"strings"
	"testing"
)

// TestPaymentsOps: the operator's view and levers of payments and billing (ADR-0021 §10, ADR-0014): the billing
// panel (overview counts and MRR, a workspace's subscription), the payment providers of a workspace with masked
// credential presence, module health — and the per-provider kill flag: new payments stop with 503
// provider_disabled while a payment already started still completes through its webhook.
func TestPaymentsOps(t *testing.T) {
	e := E2E(t)

	t.Run("billing_panel", func(t *testing.T) {
		ov := e.Ops.Get(t, "/ops/v1/overview").Expect(t, 200)
		b := ov.J.Get("billing")
		Check(t, ov, b.Exists(), "the ops overview has no billing block")
		var subs int64
		for _, k := range b.Get("subscriptions").Keys() {
			subs += b.Get("subscriptions." + k).Int()
		}
		Check(t, ov, subs > 0 && b.Get("subscriptions.active").Int() > 0, "billing overview counts: %s", b.Get("subscriptions"))
		Check(t, ov, b.Get("mrr_minor.BDT").Int() > 0, "no BDT MRR although the demo workspace pays a plan: %s", b.Get("mrr_minor"))
		tb := e.Ops.Get(t, "/ops/v1/tenants/"+e.TenantID+"/billing?reason=e2e+billing+panel").Expect(t, 200)
		s := tb.J.Get("subscription")
		Eq(t, tb, "demo rail", s.Get("rail").Str(), "bkash")
		Eq(t, tb, "demo billing currency", s.Get("currency").Str(), "BDT")
		Check(t, tb, s.Get("plan").Str() != "" && s.Get("status").Str() != "", "subscription without plan/status: %s", s)
		Check(t, tb, len(tb.J.Get("entitlements.modules").Arr()) > 0, "no entitlements")
		Check(t, tb, strings.Contains(s.Get("legal_issuer").Str(), "Owletly team"), "legal issuer %q", s.Get("legal_issuer").Str())
		// the merchant's own view agrees with the operator's
		mine := e.Subscription(t, e.Owner)
		Eq(t, mine, "plan (merchant vs ops)", mine.J.Get("plan").Str(), s.Get("plan").Str())
		Eq(t, mine, "status (merchant vs ops)", mine.J.Get("status").Str(), s.Get("status").Str())
		acts := e.Ops.Get(t, "/ops/v1/modules/billing/actions").Expect(t, 200)
		_, ok := acts.J.Get("data").Find(func(a J) bool { return a.Get("key").Str() == "billing.run_dunning" })
		if !ok {
			_, ok = acts.J.Find(func(a J) bool { return a.Get("key").Str() == "billing.run_dunning" })
		}
		Check(t, acts, ok, "billing.run_dunning not listed")
	})

	t.Run("providers_and_health", func(t *testing.T) {
		in := e.Ops.Get(t, "/ops/v1/integrations?tenant_id="+e.TenantID+"&reason=e2e+payments+ops").Expect(t, 200)
		Check(t, in, in.J.Get("simulated").Bool(), "the stack must run the payment simulators")
		bk, ok := in.J.Get("payment_providers").Find(func(p J) bool { return p.Get("name").Str() == "bkash" })
		Check(t, in, ok, "no bkash in the workspace's payment providers")
		Check(t, in, bk.Get("available").Bool() && bk.Get("enabled").Bool() && bk.Get("ready").Bool(), "demo bkash state: %s", bk)
		seen := map[string]bool{}
		for _, c := range bk.Get("credentials").Arr() {
			path := c.Get("path").Str()
			Check(t, in, !seen[path], "credential %s listed twice (billing's platform account mixed into the merchant's)", path)
			seen[path] = true
			Check(t, in, !c.Get("configured").Bool() || strings.Contains(c.Get("masked").Str(), "•"), "credential %s not masked", path)
		}
		st, _ := in.J.Get("payment_providers").Find(func(p J) bool { return p.Get("name").Str() == "stripe" })
		Eq(t, in, "stripe for a BD workspace", st.Get("reason").Str(), "not_in_country_pack")
		m := e.Ops.Get(t, "/ops/v1/modules/payments").Expect(t, 200)
		Eq(t, m, "payments integrations mode", m.J.Get("health.details.integrations_mode").Str(), "simulator")
		Check(t, m, !m.J.Get("health.details.live_mode_allowed").Bool(), "live payments must stay gated (payments.live_mode off)")
		bm := e.Ops.Get(t, "/ops/v1/modules/billing").Expect(t, 200)
		Check(t, bm, bm.J.Get("health.status").Str() != "down", "billing health: %s", bm.J.Get("health"))
	})

	t.Run("provider_kill_flag", func(t *testing.T) {
		p := e.NewProduct(t, ProductSpec{Label: "Kameez", ListPrice: 160000, Cost: 60000, Qty: 6})
		// a payment started before the switch ...
		pending := e.OnlineSubmit(t, e.StaffLink(t, []Line{{p.ID, 1}}, ""), SubmitBody(NewCustomer("Pending "+e.RunID, 3), []Line{{p.ID, 1}}, "online:bkash", ""))
		poid := e.OrderByNumber(t, pending.J.Get("order_number").Str()).J.Get("id").Str()
		paid := e.OrderAttempts(t, e.Owner, poid)[0].Get("id").Str()
		// ... and an order paid on delivery, for which the merchant will try to open a payment link
		cod := e.Submit(t, e.StaffLink(t, []Line{{p.ID, 1}}, ""), SubmitBody(NewCustomer("Link "+e.RunID, 3), []Line{{p.ID, 1}}, "cod", ""))
		coid := e.OrderByNumber(t, cod.J.Get("order_number").Str()).J.Get("id").Str()

		restore := e.OpsTenantFlag(t, "payments.provider.bkash.enabled", e.TenantID, false)
		// flags are cached per process (other processes converge within the TTL): wait for the switch to be seen
		e.Eventually(t, "bkash to be reported killed", func() (*Res, bool) {
			provs, pr := e.Providers(t, e.Owner)
			return pr, provs["bkash"].Get("killed").Bool()
		})
		provs, pr := e.Providers(t, e.Owner)
		Check(t, pr, provs["bkash"].Get("killed").Bool(), "bkash not reported killed")
		Eq(t, pr, "killed provider reason", provs["bkash"].Get("reason").Str(), "provider_killed")
		// new payments stop: the merchant's payment link answers 503 provider_disabled ...
		link := e.Owner.Post(t, "/v1/payments/attempts", map[string]any{"ref_id": coid, "provider": "bkash", "return_url": "https://shop.e2e.owletly.test/thanks"}).Problem(t, 503, "provider_disabled")
		Check(t, link, link.J.Get("reason").Str() != "", "provider_disabled without a reason")
		// ... and checkout stops offering bKash: cash on delivery remains
		token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
		page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		_, offered := page.J.Get("payment.options").Find(func(o J) bool { return o.Get("method").Str() == "online:bkash" })
		Check(t, page, !offered, "checkout offers bKash while the provider is killed")
		_, codOK := page.J.Get("payment.options").Find(func(o J) bool { return o.Get("method").Str() == "cod" })
		Check(t, page, codOK, "cash on delivery must stay available")
		refused := e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Killed "+e.RunID, 3),
			[]Line{{p.ID, 1}}, "online:bkash", ""))
		refused.Expect(t, 400)
		_, field := refused.J.Get("errors").Find(func(f J) bool {
			return f.Get("field").Str() == "payment_method" && f.Get("code").Str() == "not_available"
		})
		Check(t, refused, field, "a killed provider's method must be refused as payment_method not_available")
		// the payment started before the switch still completes through its (verified) webhook
		e.SimComplete(t, SimToken(t, pending, pending.J.Get("next_action.payment_url").Str()), "approve")
		e.WaitAttempt(t, e.Owner, paid, "captured")
		o := e.WaitOrderStatus(t, poid, "ready_for_dispatch", "dispatched")
		Eq(t, o, "the pending payment completed", o.J.Get("paid_minor").Int(), pending.J.Get("totals.total_minor").Int())

		restore()
		provs, pr = e.Providers(t, e.Owner)
		Check(t, pr, !provs["bkash"].Get("killed").Bool() && provs["bkash"].Get("ready").Bool(), "bkash not back after the flag was restored")
		ok := e.Owner.Post(t, "/v1/payments/attempts", map[string]any{"ref_id": coid, "provider": "bkash", "return_url": "https://shop.e2e.owletly.test/thanks"}).Expect(t, 201, 200)
		Eq(t, ok, "payment link after the release", ok.J.Get("status").Str(), "requires_action")
		e.Owner.Post(t, "/v1/payments/attempts/"+ok.J.Get("id").Str()+"/cancel", nil).OK(t)
	})
}
