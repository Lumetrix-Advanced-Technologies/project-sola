package billing

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0474: a plan switched in the Stripe customer portal changes the price charged, while the subscription's
// owletly_plan metadata, and the subscription_details.metadata every invoice carries, keep naming the old plan. The
// subscription mirror and the mirrored invoices (their plan, line and events) follow the price, in whichever order
// the events arrive.
func TestPortalPlanSwitchFollowsThePriceCharged(t *testing.T) {
	h := newHarness(t)
	fs := newFakeStripe(t)
	au := h.tenant("AU", "AUD")
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		if name != payment.NameStripe {
			return hub(name, creds)
		}
		f, _ := payment.Lookup(payment.NameStripe)
		return f(ikit.Config{Name: name, Credentials: creds, Clock: h.env.Clock, HTTP: fs.srv.Client()})
	}
	h.setSettings(map[string]any{"stripe": map[string]any{"secret_key": "sk_test_billing", "webhook_secret": whsec, "base_url": fs.srv.URL}})
	now := h.env.Clock.Now()
	periodEnd := now.AddDate(0, 1, 0)
	routing := map[string]any{"owletly_tenant": au.String(), "owletly_owner": "billing", "owletly_purpose": "subscription"}
	meta := map[string]any{"owletly_plan": "growth"}
	for k, v := range routing {
		meta[k] = v
	}
	monthly := map[string]any{"interval": "month", "interval_count": 1}
	// Owletly's own checkout: an inline price (no code), the plan in the subscription metadata
	growth := map[string]any{"id": "price_inline_growth", "unit_amount": 5900, "currency": "aud", "recurring": monthly}
	// the portal's catalogue price for Scale names its plan by lookup key
	scale := map[string]any{"id": "price_scale_monthly", "unit_amount": 14900, "currency": "aud", "lookup_key": "scale", "recurring": monthly}
	fs.sub = map[string]any{"id": "sub_TEST1", "object": "subscription", "customer": "cus_TEST1", "status": "active",
		"current_period_start": now.Unix(), "current_period_end": periodEnd.Unix(), "cancel_at_period_end": false,
		"metadata": meta, "items": map[string]any{"data": []any{map[string]any{"price": growth}}}}
	post := func(id, typ string, obj map[string]any) {
		t.Helper()
		body := stripeEvent(id, typ, now, obj, nil)
		testkit.Status(t, h.postStripe(body, payment.SignTimestamped(whsec, now, body)), 200)
	}
	line := func(typ string, proration bool, amount int, price map[string]any) any {
		return map[string]any{"type": typ, "proration": proration, "amount": amount, "price": price,
			"period": map[string]any{"start": now.Unix(), "end": periodEnd.Unix()}}
	}
	invoice := func(id string, amount int, md map[string]any, lines ...any) map[string]any {
		return map[string]any{"id": id, "object": "invoice", "customer": "cus_TEST1", "subscription": "sub_TEST1", "status": "paid",
			"amount_due": amount, "amount_paid": amount, "currency": "aud", "billing_reason": "subscription_update",
			"subscription_details": map[string]any{"metadata": md}, "lines": map[string]any{"data": lines}}
	}
	mirrored := func(providerID string) Invoice {
		t.Helper()
		for _, inv := range h.invoices(au) {
			if inv.ProviderInvoiceID == providerID {
				return inv
			}
		}
		t.Fatalf("%s not mirrored: %+v", providerID, h.invoices(au))
		return Invoice{}
	}
	scalePlan, ok := h.cfg().plan("scale")
	if !ok {
		t.Fatal("no scale plan")
	}
	isScale := func(what string, inv Invoice, amount int64) {
		t.Helper()
		if inv.PlanCode != "scale" || inv.AmountMinor != amount || len(inv.Lines) != 1 ||
			!strings.HasPrefix(inv.Lines[0].Description, scalePlan.Name+" (") {
			t.Fatalf("%s: plan %q, amount %d, lines %+v", what, inv.PlanCode, inv.AmountMinor, inv.Lines)
		}
	}

	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}), 200)
	post("evt_sub_created", "customer.subscription.created", fs.sub)
	if s := h.sub(au); s.PlanCode != "growth" || s.ProviderSubscriptionID != "sub_TEST1" {
		t.Fatalf("mirrored %+v", s)
	}

	// the portal switches to Scale at once (always_invoice); the metadata stays growth. The proration invoice arrives
	// BEFORE the subscription event: it credits unused Growth and charges Scale, so it is a Scale invoice
	fs.setSub(func(s map[string]any) { s["items"] = map[string]any{"data": []any{map[string]any{"price": scale}}} })
	post("evt_inv_switch", "invoice.paid", invoice("in_SWITCH", 9000, meta,
		line("invoiceitem", true, -5900, growth), line("invoiceitem", true, 14900, scale)))
	isScale("proration invoice", mirrored("in_SWITCH"), 9000)
	if s := h.sub(au); s.PlanCode != "growth" {
		t.Fatalf("the subscription event has not arrived yet: %+v", s)
	}
	// the subscription event: the workspace moves to Scale at Scale's price
	post("evt_sub_switched", "customer.subscription.updated", fs.sub)
	if s := h.sub(au); s.PlanCode != "scale" || s.AmountMinor != 14900 || h.tenantRow(au).Plan != "scale" {
		t.Fatalf("after the portal switch %+v", s)
	}
	// the renewal: still the stale metadata, the Scale price charged
	post("evt_inv_renew", "invoice.paid", invoice("in_RENEW", 14900, meta, line("subscription", false, 14900, scale)))
	isScale("renewal", mirrored("in_RENEW"), 14900)
	// an invoice naming no plan at all (a price without a code, no owletly_plan): the workspace's plan
	post("evt_inv_plain", "invoice.paid", invoice("in_PLAIN", 14900, routing, line("subscription", false, 14900, growth)))
	isScale("invoice naming no plan", mirrored("in_PLAIN"), 14900)

	for _, typ := range []string{EventInvoiceIssued, EventInvoicePaid} {
		ps := h.eventPayloads(au, typ)
		if len(ps) != 3 {
			t.Fatalf("%s: %d events %v", typ, len(ps), ps)
		}
		for _, p := range ps {
			if p["plan"] != "scale" || p["kind"] != KindProvider {
				t.Fatalf("%s payload %v", typ, p)
			}
			noPII(t, typ, p)
		}
	}
}
