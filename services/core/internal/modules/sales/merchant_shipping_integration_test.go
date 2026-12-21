package sales_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// with returns a copy of body with extra keys set.
func with(body map[string]any, extra map[string]any) map[string]any {
	out := make(map[string]any, len(body)+len(extra))
	for k, v := range body {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// auOrder is an Australian order body: an international address (no district) and no phone unless given.
func auOrder(phone string, lines ...map[string]any) map[string]any {
	b := orderBody(lines...)
	b["customer"] = map[string]any{"name": "Olivia Brown", "phone": phone}
	b["shipping_address"] = map[string]any{"line1": "1 George Street", "line2": "Level 3", "city": "Sydney", "region": "NSW", "post_code": "2000"}
	b["channel"] = "web"
	return b
}

// BUG-0490 (founders' default of 2026-12-18): an Australian workspace charges its own shipping — set by the merchant,
// a flat rate per order, free over a threshold, pickup — never Bangladesh's inside / outside Dhaka zones; its orders
// take an international address (a city, not a district; the workspace's country when none is named) and are confirmed
// without a phone, or with an Australian one. A Bangladeshi workspace keeps its operator-set zones.
func TestMerchantShippingOutsideBangladesh(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 50)

	// the merchant's shipping settings: editable, free shipping until set, its own country only
	rec := h.do(t, "GET", "/settings/shipping", "viewer", nil)
	testkit.Status(t, rec, 200)
	got := testkit.JSON[sales.ShippingSettings](t, rec)
	if got.Model != "merchant_shipping" || !got.Editable || got.Country != "AU" || got.Currency != "AUD" || got.FlatRateMinor != 0 ||
		strings.Join(got.ShipToCountries, ",") != "AU" {
		t.Fatalf("AU shipping settings = %+v", got)
	}
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "warehouse", map[string]any{"pickup_enabled": true}), 403)
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"delivery_charge_inside_dhaka_minor": 1}), 403)
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"ship_to_countries": []any{"XX"}}), 400)
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"shipping_flat_rate_minor": -5}), 400)
	rec = h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"shipping_flat_rate_minor": 995, "free_delivery_over_minor": 20000,
		"pickup_enabled": true, "pickup_instructions": " Shop 3, 10 King St — weekdays 9–5 ", "ship_to_countries": []any{"nz", "AU", "NZ"}})
	testkit.Status(t, rec, 200)
	got = testkit.JSON[sales.ShippingSettings](t, rec)
	if got.FlatRateMinor != 995 || got.FreeOverMinor != 20000 || !got.PickupEnabled || got.PickupInstructions != "Shop 3, 10 King St — weekdays 9–5" ||
		strings.Join(got.ShipToCountries, ",") != "AU,NZ" {
		t.Fatalf("saved shipping settings = %+v", got)
	}

	// checkout reads the policy through contracts.Shipping
	pol, err := ports.MustGet[contracts.Shipping](h.env.Deps.Ports).ShippingPolicy(ctx, h.env.Tenant)
	if err != nil || pol.Model != "merchant_shipping" || pol.FlatRate != money.New(995, "AUD") || pol.FreeOver != money.New(20000, "AUD") ||
		!pol.Pickup || pol.PickupInstructions == "" || strings.Join(pol.ShipTo, ",") != "AU,NZ" {
		t.Fatalf("policy = %+v %v", pol, err)
	}

	// a shipped order: the flat rate; confirmed (left draft) without a phone; the country is the workspace's
	o := h.create(t, with(auOrder("", ln(tee.ID, "1")), map[string]any{"submit": true}))
	if o.Status == contracts.StatusDraft || o.DeliveryZone != sales.ZoneShipping || o.DeliveryChargeMinor != 995 ||
		o.TotalMinor != 5495 || o.Currency != "AUD" || o.Customer.Phone != "" {
		t.Fatalf("AU shipped order: %s zone %s delivery %d total %d %s phone %q", o.Status, o.DeliveryZone, o.DeliveryChargeMinor, o.TotalMinor, o.Currency, o.Customer.Phone)
	}
	if a := o.ShippingAddress; a.Country != "AU" || a.City != "Sydney" || a.Region != "NSW" || a.Line2 != "Level 3" || a.District != "" {
		t.Fatalf("AU address = %+v", a)
	}
	// free over the threshold; an Australian phone in its national form is stored in E.164
	o = h.create(t, with(auOrder("0412 345 678", ln(tee.ID, "5")), map[string]any{"submit": true}))
	if o.DeliveryChargeMinor != 0 || o.TotalMinor != 22500 || o.Customer.Phone != "+61412345678" {
		t.Fatalf("AU order over the threshold: delivery %d total %d phone %q", o.DeliveryChargeMinor, o.TotalMinor, o.Customer.Phone)
	}
	// a Bangladeshi mobile is not an Australian number; an address without a city cannot be confirmed
	testkit.Status(t, h.do(t, "POST", "/orders", "sales", auOrder("01712345678", ln(tee.ID, "1"))), 400)
	noCity := with(auOrder("", ln(tee.ID, "1")), map[string]any{"submit": true,
		"shipping_address": map[string]any{"line1": "1 George Street", "post_code": "2000"}})
	rec = h.do(t, "POST", "/orders", "sales", noCity)
	testkit.Status(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "shipping_address.city") {
		t.Fatalf("no city: %s", rec.Body)
	}

	// pickup: no charge and no address needed; the snapshot says so; switching to shipping prices the flat rate again
	pick := with(auOrder("", ln(tee.ID, "1")), map[string]any{"submit": true, "delivery_method": "pickup"})
	delete(pick, "shipping_address")
	o = h.create(t, pick)
	if o.DeliveryZone != sales.ZonePickup || o.DeliveryChargeMinor != 0 || o.TotalMinor != 4500 || o.Status == contracts.StatusDraft {
		t.Fatalf("pickup order: zone %s delivery %d total %d %s", o.DeliveryZone, o.DeliveryChargeMinor, o.TotalMinor, o.Status)
	}
	snap, err := ports.MustGet[contracts.Orders](h.env.Deps.Ports).GetOrder(ctx, h.env.Tenant, o.ID)
	if err != nil || snap.DeliveryMethod != contracts.DeliveryPickup {
		t.Fatalf("pickup snapshot = %q %v", snap.DeliveryMethod, err)
	}
	rec = h.do(t, "PATCH", "/orders/"+o.ID.String(), "sales", map[string]any{"delivery_method": "ship"})
	testkit.Status(t, rec, 400) // a confirmed order shipped again needs an address
	rec = h.do(t, "PATCH", "/orders/"+o.ID.String(), "sales", map[string]any{"delivery_method": "ship",
		"shipping_address": map[string]any{"line1": "5 Pitt Street", "city": "Sydney", "region": "NSW", "post_code": "2000"}})
	testkit.Status(t, rec, 200)
	if o = testkit.JSON[sales.Order](t, rec); o.DeliveryZone != sales.ZoneShipping || o.DeliveryChargeMinor != 995 || o.TotalMinor != 5495 {
		t.Fatalf("pickup → ship: zone %s delivery %d total %d", o.DeliveryZone, o.DeliveryChargeMinor, o.TotalMinor)
	}
	// the port takes the delivery method too; pickup switched off is refused
	q, err := ports.MustGet[contracts.Orders](h.env.Deps.Ports).QuoteOrder(ctx, h.env.Tenant, contracts.CreateOrderInput{Channel: contracts.ChannelWeb,
		Lines: []contracts.OrderLineInput{{ProductID: tee.ID, Qty: qty.Int(2)}}, DeliveryMethod: contracts.DeliveryPickup}, contracts.CreateOrderOptions{})
	if err != nil || q.Totals.Delivery.Minor != 0 || q.DeliveryMethod != contracts.DeliveryPickup {
		t.Fatalf("pickup quote = %+v %v", q.Totals, err)
	}
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"pickup_enabled": false, "free_delivery_over_minor": 0}), 200)
	testkit.Status(t, h.do(t, "POST", "/quote", "sales", with(auOrder("", ln(tee.ID, "1")), map[string]any{"delivery_method": "pickup"})), 422)

	// the console's meta names the model
	rec = h.do(t, "GET", "/meta", "viewer", nil)
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[sales.Meta](t, rec).Settings; m.AddressModel != "international" || m.DeliveryModel != "merchant_shipping" || m.ShippingFlatRateMinor != 995 ||
		len(m.AddressCountries) != 2 || m.AddressCountries[0].Country != "AU" || len(m.AddressCountries[0].Regions) != 8 || m.AddressCountries[1].Country != "NZ" {
		t.Fatalf("AU meta = %+v", m)
	}
	// the dashboard's delivery note is the merchant's shipping, not Bangladesh's Dhaka charges (BUG-0490 review)
	if dc := deliveryChargeJSON(t, h); dc["model"] != "merchant_shipping" || dc["currency"] != "AUD" || dc["shipping_flat_rate_minor"] != 995.0 ||
		dc["free_delivery_over_minor"] != 0.0 || dc["pickup_enabled"] != false || dc["inside_dhaka_minor"] != nil || dc["outside_dhaka_minor"] != nil {
		t.Fatalf("AU stats delivery_charge = %v", dc)
	}

	// Bangladesh is unchanged: the zones are the Owletly team's, there is no pickup, a phone is required to confirm
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
	rec = h.do(t, "GET", "/settings/shipping", "viewer", nil)
	testkit.Status(t, rec, 200)
	if got = testkit.JSON[sales.ShippingSettings](t, rec); got.Model != "bd_zones" || got.Editable || got.FlatRateMinor != 0 || got.InsideDhakaMinor != 7000 {
		t.Fatalf("BD shipping settings = %+v", got)
	}
	rec = h.do(t, "GET", "/meta", "viewer", nil)
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[sales.Meta](t, rec).Settings; m.AddressModel != "bd_district" || m.DeliveryModel != "bd_zones" || len(m.AddressCountries) != 0 {
		t.Fatalf("BD meta = %+v", m)
	}
	if dc := deliveryChargeJSON(t, h); dc["model"] != "bd_zones" || dc["currency"] != "BDT" || dc["inside_dhaka_minor"] != 7000.0 ||
		dc["outside_dhaka_minor"] != 13000.0 || dc["shipping_flat_rate_minor"] != nil || dc["pickup_enabled"] != nil {
		t.Fatalf("BD stats delivery_charge = %v", dc)
	}
	rec = h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"shipping_flat_rate_minor": 100})
	testkit.Status(t, rec, 422)
	if c := testkit.ProblemCode(rec); c != "shipping_operator_set" {
		t.Fatalf("BD shipping update: %s", rec.Body)
	}
	testkit.Status(t, h.do(t, "POST", "/quote", "sales", with(orderBody(ln(h.panjabi.ID, "1")), map[string]any{"delivery_method": "pickup"})), 422)
	bd := h.create(t, with(orderBody(ln(h.panjabi.ID, "1")), map[string]any{"submit": true}))
	if bd.DeliveryZone != sales.ZoneInsideDhaka || bd.DeliveryChargeMinor != 7000 {
		t.Fatalf("BD order: zone %s delivery %d", bd.DeliveryZone, bd.DeliveryChargeMinor)
	}
	noPhone := with(orderBody(ln(h.panjabi.ID, "1")), map[string]any{"submit": true, "customer": map[string]any{"name": "Nusrat Jahan"}})
	testkit.Status(t, h.do(t, "POST", "/orders", "sales", noPhone), 400)
}

// deliveryChargeJSON is GET /stats' delivery_charge as sent (absent keys stay absent).
func deliveryChargeJSON(t *testing.T, h *harness) map[string]any {
	t.Helper()
	rec := h.do(t, "GET", "/stats", "viewer", nil)
	testkit.Status(t, rec, 200)
	dc, _ := testkit.JSON[map[string]any](t, rec)["delivery_charge"].(map[string]any)
	return dc
}

// BUG-0490 (review): while the workspace's profile cannot be read, nothing about delivery is guessed. The shipping
// settings and the policy checkout reads answered with Bangladesh's model (bd_zones, not editable, ships to BD only):
// an Australian merchant's form was hidden, its update refused as 422 shipping_operator_set, and checkout offered its
// shoppers Bangladesh as the only country. They now answer 503 workspace_unavailable; the dashboard and meta still
// answer but name no model.
func TestShippingIsNotGuessedWithoutTheWorkspace(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	testkit.Status(t, h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"shipping_flat_rate_minor": 995}), 200)

	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{err: apperr.Unavailable("down", "identity down")})
	for _, rec := range []*httptest.ResponseRecorder{
		h.do(t, "GET", "/settings/shipping", "viewer", nil),
		h.do(t, "PUT", "/settings/shipping", "sales", map[string]any{"shipping_flat_rate_minor": 500}),
	} {
		if rec.Code != 503 || testkit.ProblemCode(rec) != "workspace_unavailable" {
			t.Fatalf("shipping settings without the workspace: %d %s", rec.Code, rec.Body)
		}
	}
	pol, err := ports.MustGet[contracts.Shipping](h.env.Deps.Ports).ShippingPolicy(ctx, h.env.Tenant)
	if ae, ok := apperr.As(err); !ok || ae.Code != "workspace_unavailable" {
		t.Fatalf("policy without the workspace = %+v %v", pol, err)
	}
	if dc := deliveryChargeJSON(t, h); dc["model"] != "" || len(dc) != 2 { // model and currency, both empty
		t.Fatalf("stats delivery_charge without the workspace = %v", dc)
	}
	rec := h.do(t, "GET", "/meta", "viewer", nil)
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[sales.Meta](t, rec).Settings; m.AddressModel != "" || m.DeliveryModel != "" || len(m.ShipToCountries) != 0 || len(m.AddressCountries) != 0 {
		t.Fatalf("meta without the workspace = %+v", m)
	}

	// back: the merchant's shipping is still there, untouched by the refused update
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	rec = h.do(t, "GET", "/settings/shipping", "viewer", nil)
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[sales.ShippingSettings](t, rec); got.Model != "merchant_shipping" || got.FlatRateMinor != 995 {
		t.Fatalf("shipping settings after identity is back = %+v", got)
	}
}

// BUG-0490 (resumed review): an Australian workspace's phones are read the way its orders store them (E.164 in
// Australia). Searching the order list by the number as staff type it ("0412 345 678") found nothing, because the
// search read it as a Bangladeshi mobile only; a channel order's Australian phone was dropped on import as "foreign",
// and an import naming no country was filed as Bangladeshi. Bangladesh is unchanged.
func TestInternationalPhonesAreSearchedAndImported(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 20)

	o := h.create(t, auOrder("0412 345 678", ln(tee.ID, "1")))
	for _, q := range []string{"0412%20345%20678", "%2B61412345678", "0412-345-678"} {
		page := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders?q="+q, "viewer", nil))
		if len(page.Data) != 1 || page.Data[0].ID != o.ID {
			t.Fatalf("search %q: %d orders", q, len(page.Data))
		}
	}

	in := contracts.ImportOrderInput{
		Source: contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "shopify", ExternalOrderID: "SH-1", ExternalNumber: "#1001",
			PlatformCollected: true, FulfilledByChannel: true},
		Customer:        contracts.Customer{Name: "Olivia Brown", Phone: "0413 222 333"},
		ShippingAddress: contracts.Address{Line1: "5 Pitt Street", City: "Sydney", Region: "NSW", PostCode: "2000"},
		Lines:           []contracts.ImportLine{{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(4500, "AUD")}},
		Currency:        "AUD", DeliveryFee: money.New(995, "AUD"),
	}
	res, err := ports.MustGet[contracts.Orders](h.env.Deps.Ports).ImportOrder(ctx, h.env.Tenant, in)
	if err != nil || res.Order.Customer.Phone != "+61413222333" || res.Order.ShippingAddress.Country != "AU" || res.Order.ShippingAddress.City != "Sydney" {
		t.Fatalf("AU import: customer %+v address %+v %v", res.Order.Customer, res.Order.ShippingAddress, err)
	}

	// Bangladesh: a national Bangladeshi mobile is found as before; an Australian number is not a Bangladeshi one
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
	bd := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if page := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders?q=01711000101", "viewer", nil)); len(page.Data) != 1 || page.Data[0].ID != bd.ID {
		t.Fatalf("BD search: %d orders", len(page.Data))
	}
	in.Source.ExternalOrderID, in.Currency, in.DeliveryFee = "SH-2", "BDT", money.BDT(6000)
	in.Lines = []contracts.ImportLine{{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}}
	res, err = ports.MustGet[contracts.Orders](h.env.Deps.Ports).ImportOrder(ctx, h.env.Tenant, in)
	if err != nil || res.Order.Customer.Phone != "" || res.Order.ShippingAddress.Country != "BD" {
		t.Fatalf("BD import of a foreign phone: customer %+v address %+v %v", res.Order.Customer, res.Order.ShippingAddress, err)
	}
}
