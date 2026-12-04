package e2e

import (
	"net/url"
	"strings"
	"testing"
)

// Scenario 7 — multi-tenant isolation.
//
// A second workspace signs up through the public sign-up form. Through every list endpoint of every module it
// sees nothing of Dhaka Threads (not one id of the demo tenant's own lists), its searches for the demo
// tenant's products, customers and order numbers find nothing, direct reads of the demo tenant's records by id
// are 404, and it cannot build a checkout link on the demo tenant's product.
func TestTenantIsolation(t *testing.T) {
	e := E2E(t)
	b := e.TenantB(t)
	Eq(t, b.Signup, "sign-up role", b.Signup.J.Get("roles.0").Str(), "owner")
	me := b.Owner.Get(t, "/v1/identity/me").Expect(t, 200)
	Check(t, me, !strings.Contains(me.J.String(), e.TenantID), "the new workspace's /me mentions the demo tenant")
	b.product(t, e) // the workspace has data of its own, so "empty" is not the only thing proven

	lists := []string{
		"/v1/sales/orders", "/v1/sales/returns", "/v1/crm/contacts", "/v1/crm/deals", "/v1/crm/activities", "/v1/crm/segments",
		"/v1/stock/products", "/v1/stock/reservations", "/v1/stock/operations", "/v1/stock/price-events", "/v1/stock/purchase-orders",
		"/v1/books/invoices", "/v1/books/payments", "/v1/books/entries", "/v1/checkout/links", "/v1/closer/conversations",
		"/v1/closer/conversations?sandbox=true", "/v1/live/sessions", "/v1/live/claims", "/v1/play/campaigns", "/v1/play/vouchers",
		"/v1/play/plays", "/v1/shield/assessments", "/v1/shield/shipments", "/v1/shield/voice-calls", "/v1/shield/advance-payments",
		"/v1/pulse/orders", "/v1/try/assets", "/v1/identity/users", "/v1/identity/api-keys",
		"/v1/payments/attempts", "/v1/payments/webhook-events", "/v1/payments/settlements", "/v1/payments/disputes",
		"/v1/billing/invoices", "/v1/billing/notifications",
	}
	for _, path := range lists {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		demo := e.Owner.Get(t, path+sep+"limit=100")
		if demo.Status != 200 {
			t.Errorf("demo tenant list %s: %d\n%s", path, demo.Status, demo.Dump())
			continue
		}
		demoIDs := map[string]bool{}
		for _, x := range demo.J.Get("data").Arr() {
			for _, k := range []string{"id", "order_id", "user_id"} {
				if v := x.Get(k).Str(); v != "" {
					demoIDs[v] = true
				}
			}
		}
		mine := b.Owner.Get(t, path+sep+"limit=200")
		if mine.Status != 200 {
			t.Errorf("new workspace list %s: %d\n%s", path, mine.Status, mine.Dump())
			continue
		}
		for _, x := range mine.J.Get("data").Arr() {
			for _, k := range []string{"id", "order_id", "user_id", "contact_id", "product_id"} {
				if v := x.Get(k).Str(); v != "" && demoIDs[v] {
					t.Errorf("TENANT LEAK: %s of the new workspace lists %s %s of Dhaka Threads\n%s", path, k, v, mine.Dump())
				}
			}
			if tid := x.Get("tenant_id").Str(); tid != "" && tid != b.ID {
				t.Errorf("TENANT LEAK: %s returns a row of tenant %s\n%s", path, tid, mine.Dump())
			}
		}
		if strings.Contains(string(mine.Body), e.TenantID) {
			t.Errorf("TENANT LEAK: %s of the new workspace mentions the demo tenant id\n%s", path, mine.Dump())
		}
	}

	// Searches for the demo tenant's own data find nothing.
	order := e.Owner.Get(t, "/v1/sales/orders?limit=1").Expect(t, 200).J.Get("data.0")
	contact := e.Owner.Get(t, "/v1/crm/contacts?limit=1").Expect(t, 200).J.Get("data.0")
	product := e.Owner.Get(t, "/v1/stock/products?limit=1").Expect(t, 200).J.Get("data.0")
	Check(t, nil, order.Exists() && contact.Exists() && product.Exists(), "the demo tenant has no data to compare with (make seed)")
	for _, path := range []string{
		"/v1/sales/orders?q=" + url.QueryEscape(order.Get("number").Str()),
		"/v1/crm/contacts?q=" + url.QueryEscape(contact.Get("name").Str()),
		"/v1/stock/products?q=" + url.QueryEscape(product.Get("name").Str()),
		"/v1/stock/search?q=" + url.QueryEscape(product.Get("name").Str()),
	} {
		r := b.Owner.Get(t, path).Expect(t, 200)
		for _, x := range append(r.J.Get("data").Arr(), r.J.Get("results").Arr()...) {
			if id := x.Get("id").Str(); id == order.Get("id").Str() || id == contact.Get("id").Str() || id == product.Get("id").Str() ||
				x.Get("product_id").Str() == product.Get("id").Str() {
				t.Errorf("TENANT LEAK: search %s found the demo tenant's record %s\n%s", path, id, r.Dump())
			}
		}
	}
	if c := product.Get("codes.0").Str(); c != "" {
		r := b.Owner.Get(t, "/v1/stock/lookup?code="+url.QueryEscape(c))
		Check(t, r, r.Status == 404 || !strings.Contains(string(r.Body), product.Get("id").Str()), "TENANT LEAK: code lookup %s found the demo tenant's product", c)
	}

	// Direct reads by id are not found.
	for _, path := range []string{
		"/v1/sales/orders/" + order.Get("id").Str(),
		"/v1/sales/orders/by-number/" + url.PathEscape(order.Get("number").Str()),
		"/v1/crm/contacts/" + contact.Get("id").Str(),
		"/v1/crm/contacts/" + contact.Get("id").Str() + "/timeline",
		"/v1/stock/products/" + product.Get("id").Str(),
		"/v1/stock/products/" + product.Get("id").Str() + "/quote",
		"/v1/pulse/orders/" + order.Get("id").Str() + "/economics",
	} {
		r := b.Owner.Get(t, path)
		Check(t, r, r.Status == 404, "TENANT LEAK: %s of the demo tenant answers %d to the new workspace", path, r.Status)
	}
	// online payments (ADR-0021): a demo attempt is invisible and cannot be refunded or synced; no payment link on a
	// demo order
	if att := e.Owner.Get(t, "/v1/payments/attempts?limit=1").Expect(t, 200).J.Get("data.0"); att.Exists() {
		aid := att.Get("id").Str()
		Check(t, nil, b.Owner.Get(t, "/v1/payments/attempts/"+aid).Status == 404, "TENANT LEAK: the demo tenant's payment attempt is readable")
		rf := b.Owner.Post(t, "/v1/payments/attempts/"+aid+"/refund", map[string]any{"reason": "cross-tenant"})
		Check(t, rf, rf.Status == 404, "TENANT LEAK: a refund on the demo tenant's payment answered %d", rf.Status)
		sy := b.Owner.Post(t, "/v1/payments/attempts/"+aid+"/sync", nil)
		Check(t, sy, sy.Status == 404, "TENANT LEAK: a sync of the demo tenant's payment answered %d", sy.Status)
	}
	pl := b.Owner.Post(t, "/v1/payments/attempts", map[string]any{"ref_id": order.Get("id").Str(), "return_url": "https://shop.e2e.owletly.test/x"})
	Check(t, pl, pl.Status >= 400 && pl.Status < 500, "TENANT LEAK: a payment link was opened on the demo tenant's order (%d)", pl.Status)
	sv := b.Owner.Get(t, "/v1/shield/orders/"+order.Get("id").Str())
	Check(t, sv, sv.Status == 404 || !sv.J.Get("assessment.id").Exists(), "TENANT LEAK: shield shows the demo tenant's assessment")

	// Writes cannot reach across either.
	link := b.Owner.Post(t, "/v1/checkout/links", map[string]any{"cart": []map[string]any{{"product_id": product.Get("id").Str(), "qty": "1"}}})
	Check(t, link, link.Status >= 400 && link.Status < 500, "TENANT LEAK: a checkout link was created on the demo tenant's product (%d)", link.Status)
	ct := b.Owner.Patch(t, "/v1/crm/contacts/"+contact.Get("id").Str(), map[string]any{"name": "hijacked"})
	Check(t, ct, ct.Status == 404, "TENANT LEAK: the new workspace could edit a demo contact (%d)", ct.Status)
	still := e.Owner.Get(t, "/v1/crm/contacts/"+contact.Get("id").Str()).Expect(t, 200)
	Eq(t, still, "demo contact name unchanged", still.J.Get("name").Str(), contact.Get("name").Str())
}
