package e2e

import (
	"net/http"
	"testing"
	"time"
)

// Scenario 6 — operator control and tenant RBAC.
//
// As the platform operator (ops@owletly.local): engage a tenant-scoped kill switch on a module of the second
// workspace (signed up by this run, so no real merchant is disturbed) → that workspace's API for the module
// answers 503 module_killed while the demo tenant's is untouched → release → 200. Change a module setting
// through /ops/v1 with schema-invalid values → 422 with per-field errors; a valid change is effective at once
// in the module's behaviour (the delivery charge the public checkout page shows). Inside the demo tenant: the
// accountant cannot move orders (403) and a viewer API key reads but cannot write; merchants cannot reach
// /ops/v1.
func TestOperatorControl(t *testing.T) {
	e := E2E(t)
	b := e.TenantB(t)

	t.Run("kill_switch", func(t *testing.T) {
		const mod = "try"
		b.Owner.Get(t, "/v1/try/meta").Expect(t, 200)
		k := e.Ops.Post(t, "/ops/v1/modules/"+mod+"/kill-switch", map[string]any{"reason": "e2e kill-switch drill " + e.RunID,
			"tenant_id": b.ID}).Expect(t, 200, 201)
		Eq(t, k, "kill switch scope", k.J.Get("scope").Str(), "tenant")
		incident := k.J.Get("incident_id").Str()
		released := false
		t.Cleanup(func() {
			if !released {
				e.Ops.call(http.MethodDelete, "/ops/v1/modules/"+mod+"/kill-switch?tenant_id="+b.ID+"&reason=e2e-cleanup", nil, nil)
			}
			if incident != "" && k.J.Get("incident_created").Bool() { // the drill's auto-opened draft incident
				e.Ops.call(http.MethodDelete, "/ops/v1/incidents/"+incident, nil, nil)
			}
		})
		ks := e.Ops.Get(t, "/ops/v1/kill-switches").Expect(t, 200)
		_, listed := ks.J.Get("data").Find(func(x J) bool { return x.Get("module_id").Str() == mod && x.Get("tenant_id").Str() == b.ID })
		Soft(t, ks, listed, "engaged switch not listed by GET /ops/v1/kill-switches")

		e.Eventually(t, "the kill switch to take effect", func() (*Res, bool) {
			r := b.Owner.Get(t, "/v1/try/meta")
			return r, r.Status == 503 && r.J.Get("code").Str() == "module_killed"
		})
		b.Owner.Get(t, "/v1/try/assets").Problem(t, 503, "module_killed")
		e.Owner.Get(t, "/v1/try/meta").Expect(t, 200) // tenant-scoped: the demo tenant is not affected
		b.Owner.Get(t, "/v1/stock/warehouses").Expect(t, 200)

		rel := e.Ops.Delete(t, "/ops/v1/modules/"+mod+"/kill-switch?tenant_id="+b.ID+"&reason=e2e+drill+over").Expect(t, 200)
		released = true
		Eq(t, rel, "released", rel.J.Get("released").Bool(), true)
		e.Eventually(t, "the module to answer again after release", func() (*Res, bool) {
			r := b.Owner.Get(t, "/v1/try/meta")
			return r, r.Status == 200
		})
	})

	t.Run("kill_switch_pauses_consumers", func(t *testing.T) {
		// A switch on shield for the workspace must also pause shield's event consumers there: the order waits in
		// pending_verification (no assessment) and is assessed once the switch is released (kill-switch.md §2).
		p := b.product(t, e)
		k := e.Ops.Post(t, "/ops/v1/modules/shield/kill-switch", map[string]any{"reason": "e2e consumer-pause drill " + e.RunID,
			"tenant_id": b.ID}).Expect(t, 200, 201)
		incident := k.J.Get("incident_id").Str()
		released := false
		t.Cleanup(func() {
			if !released {
				e.Ops.call(http.MethodDelete, "/ops/v1/modules/shield/kill-switch?tenant_id="+b.ID+"&reason=e2e-cleanup", nil, nil)
			}
			if incident != "" && k.J.Get("incident_created").Bool() {
				e.Ops.call(http.MethodDelete, "/ops/v1/incidents/"+incident, nil, nil)
			}
		})
		e.Eventually(t, "the shield kill switch to take effect", func() (*Res, bool) {
			r := b.Owner.Get(t, "/v1/shield/stats")
			return r, r.Status == 503
		})
		tok := LinkToken(b.Owner.Post(t, "/v1/checkout/links", map[string]any{"cart": []map[string]any{{"product_id": p, "qty": "1"}},
			"channel": "messenger"}).Expect(t, 201).J.Get("url").Str())
		sub := e.Submit(t, tok, SubmitBody(NewCustomer("Paused "+e.RunID, 2), []Line{{p, 1}}, "cod", ""))
		o := b.Owner.Get(t, "/v1/sales/orders/by-number/"+sub.J.Get("order_number").Str()).Expect(t, 200)
		oid := o.J.Get("id").Str()
		deadline := time.Now().Add(4 * time.Second) // shield's consumer would assess within milliseconds
		for time.Now().Before(deadline) {
			o = b.Owner.Get(t, "/v1/sales/orders/"+oid).Expect(t, 200)
			Check(t, o, o.J.Get("status").Str() == "pending_verification" && o.J.Get("risk_decision").Str() == "",
				"shield assessed/approved an order of a workspace where shield is killed")
			time.Sleep(500 * time.Millisecond)
		}
		e.Ops.Delete(t, "/ops/v1/modules/shield/kill-switch?tenant_id="+b.ID+"&reason=e2e+drill+over").Expect(t, 200)
		released = true
		e.EventuallyWithin(t, 60*time.Second, "the paused assessment to run after release", func() (*Res, bool) {
			r := b.Owner.Get(t, "/v1/sales/orders/"+oid)
			return r, r.J.Get("risk_decision").Str() != "" && r.J.Get("status").Str() != "pending_verification"
		})
	})

	t.Run("settings_via_ops", func(t *testing.T) {
		p := b.product(t, e)
		tok := LinkToken(b.Owner.Post(t, "/v1/checkout/links", map[string]any{"cart": []map[string]any{{"product_id": p, "qty": "1"}},
			"channel": "messenger"}).Expect(t, 201).J.Get("url").Str())
		page := e.Public.Get(t, "/public/v1/checkout/links/"+tok).Expect(t, 200)
		before := page.J.Get("delivery.outside_dhaka_minor").Int()
		want := before + 2500

		path := "/ops/v1/modules/sales/settings?tenant_id=" + b.ID
		bad := e.Ops.Patch(t, path, map[string]any{"values": map[string]any{"delivery_charge_outside_dhaka_minor": -5,
			"order_prefix": "bad prefix"}, "reason": "e2e invalid"}).Problem(t, 422, "settings_invalid")
		fields := map[string]bool{}
		for _, fe := range bad.J.Get("errors").Arr() {
			fields[fe.Get("field").Str()] = fe.Get("code").Str() != ""
		}
		Check(t, bad, fields["delivery_charge_outside_dhaka_minor"] && fields["order_prefix"], "422 without per-field errors for both invalid values")
		unknown := e.Ops.Patch(t, path, map[string]any{"values": map[string]any{"no_such_setting": 1}, "reason": "e2e invalid"})
		Check(t, unknown, unknown.Status == 422 || unknown.Status == 400, "an unknown setting key was accepted (%d)", unknown.Status)
		page = e.Public.Get(t, "/public/v1/checkout/links/"+tok).Expect(t, 200)
		Eq(t, page, "a rejected change has no effect", page.J.Get("delivery.outside_dhaka_minor").Int(), before)

		ok := e.OpsTenantSettings(t, "sales", b.ID, map[string]any{"delivery_charge_outside_dhaka_minor": want})
		Eq(t, ok, "effective value after the change", ok.J.Get("effective.delivery_charge_outside_dhaka_minor").Int(), want)
		page = e.Public.Get(t, "/public/v1/checkout/links/"+tok).Expect(t, 200)
		Eq(t, page, "checkout shows the new outside-Dhaka delivery charge at once", page.J.Get("delivery.outside_dhaka_minor").Int(), want)
		q := e.Public.Post(t, "/public/v1/checkout/links/"+tok+"/quote", SubmitBody(Customer{Name: "Out of Dhaka", Phone: Phone(2),
			Line1: "Village Road 3", Area: "Kotwali", District: "Chattogram"}, []Line{{p, 1}}, "cod", "")).Expect(t, 200)
		Eq(t, q, "quoted delivery for Chattogram", q.J.Get("totals.delivery_minor").Int(), want)
		audit := e.Ops.Get(t, "/ops/v1/audit?tenant_id="+b.ID+"&limit=20").Expect(t, 200)
		Soft(t, audit, len(audit.J.Get("data").Arr()) > 0, "the settings change left no audit entry")
	})

	t.Run("rbac", func(t *testing.T) {
		// an order of the demo tenant to try to move
		orders := e.Owner.Get(t, "/v1/sales/orders?status=dispatched&limit=1").Expect(t, 200)
		target := orders.J.Get("data.0.id").Str()
		if target == "" {
			target = e.Owner.Get(t, "/v1/sales/orders?limit=1").Expect(t, 200).J.Get("data.0.id").Str()
		}
		Check(t, orders, target != "", "the demo tenant has no orders to test RBAC with")

		// accountant: reads sales, books; may not move orders
		e.Accountant.Get(t, "/v1/sales/orders/"+target).Expect(t, 200)
		e.Accountant.Get(t, "/v1/books/reports/trial-balance").Expect(t, 200)
		e.Accountant.Post(t, "/v1/sales/orders/"+target+"/transition", map[string]any{"to": "delivered", "reason": "e2e rbac"}).Expect(t, 403)
		e.Accountant.Post(t, "/v1/sales/orders/"+target+"/cancel", map[string]any{"reason": "e2e rbac"}).Expect(t, 403)

		// viewer: an API key with the viewer role
		key := e.Owner.Post(t, "/v1/identity/api-keys", map[string]any{"name": "e2e viewer " + e.RunID, "roles": []string{"viewer"}}).Expect(t, 201)
		keyID, secret := key.J.Get("api_key.id").Str(), key.J.Get("secret").Str()
		Check(t, key, secret != "", "API key secret not returned")
		t.Cleanup(func() { e.Owner.call(http.MethodDelete, "/v1/identity/api-keys/"+keyID, nil, nil) })
		viewer := e.As("viewer-key", secret)
		viewer.Get(t, "/v1/sales/orders?limit=1").Expect(t, 200)
		viewer.Get(t, "/v1/crm/contacts?limit=1").Expect(t, 200)
		viewer.Get(t, "/v1/stock/products?limit=1").Expect(t, 200)
		viewer.Post(t, "/v1/crm/contacts", map[string]any{"name": "Viewer Write", "phone": Phone(2)}).Expect(t, 403)
		viewer.Post(t, "/v1/sales/orders/"+target+"/transition", map[string]any{"to": "delivered", "reason": "e2e"}).Expect(t, 403)
		viewer.Post(t, "/v1/stock/products", map[string]any{"sku": "E2E-VIEWER", "name": "x", "list_price_minor": 100}).Expect(t, 403)
		viewer.Put(t, "/v1/shield/settings", map[string]any{"new_customer_policy": "advance"}).Expect(t, 403)
		viewer.Get(t, "/ops/v1/modules").Expect(t, 401, 403)

		// merchants never reach the operator plane
		e.Owner.Get(t, "/ops/v1/modules").Expect(t, 401, 403)
		e.Owner.Post(t, "/ops/v1/modules/try/kill-switch", map[string]any{"reason": "nope"}).Expect(t, 401, 403)

		// revoking the key locks it out immediately
		e.Owner.Delete(t, "/v1/identity/api-keys/"+keyID).OK(t)
		e.Eventually(t, "the revoked key to be refused", func() (*Res, bool) {
			r := viewer.Get(t, "/v1/sales/orders?limit=1")
			return r, r.Status == 401
		})
	})
}

// product creates (once) a stocked product in the second workspace and returns its id. Its id is kept as soon as
// the product exists, so a scenario that fails before the receipt leaves the next one to receive the stock instead of
// creating the same SKU again (409 sku_taken, BUG-0965).
func (b *TenantB) product(t *testing.T, e *Env) string {
	t.Helper()
	e.mu.Lock()
	id, stocked := b.productID, b.productStocked
	e.mu.Unlock()
	if stocked {
		return id
	}
	wh := e.DefaultWarehouse(t, b.Owner) // provisioned asynchronously after the sign-up
	if id == "" {
		r := b.Owner.Post(t, "/v1/stock/products", map[string]any{"sku": "E2E-B-" + e.RunID, "name": "E2E workspace product " + e.RunID,
			"list_price_minor": 99000, "cost_minor": 50000}).Expect(t, 201)
		id = r.J.Get("id").Str()
		e.mu.Lock()
		b.productID = id
		e.mu.Unlock()
	}
	b.Owner.Post(t, "/v1/stock/moves", map[string]any{"kind": "receipt", "lines": []map[string]any{{"product_id": id, "qty": "5",
		"warehouse_id": wh, "unit_cost_minor": 50000}}}).Expect(t, 201)
	e.mu.Lock()
	b.productStocked = true
	e.mu.Unlock()
	return id
}
