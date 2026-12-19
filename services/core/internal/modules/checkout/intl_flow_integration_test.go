package checkout_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0490 (review): the international checkout through the REAL modules (identity, books, stock, crm, sales,
// checkout), where the module tests use fake orders and a fake shipping policy. An Australian workspace signs up (its
// country pack: international address, merchant shipping, AUD), the merchant sets its own shipping, and a shopper's
// page, quote and submit go through sales' real pricing: no Bangladeshi district anywhere, the flat rate in AUD (free
// over the threshold, nothing for pickup), an Australian address without a phone, and countries not shipped to refused.
func TestInternationalCheckoutThroughTheRealModules(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), checkout.New())
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Harbour Tees Pty Ltd",
		"slug": "harbour-tees", "email": "owner@harbourtees.test", "password": "long-enough-pass", "name": "Owner", "country": "AU"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	tid, owner := sess.Tenant.ID, sess.AccessToken
	call := func(method, path, token string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := env.Do(t, method, path, token, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec
	}

	// a stocked product (in the workspace's currency: AUD) and the merchant's own shipping
	if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	prod := testkit.JSON[struct {
		ID       uuid.UUID `json:"id"`
		Currency string    `json:"currency"`
	}](t, call("POST", "/v1/stock/products", owner, map[string]any{"sku": "HT-TEE-1", "name": "Merino Tee", "list_price_minor": 4500,
		"cost_minor": 2000}, 201))
	warehouses := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, call("GET", "/v1/stock/warehouses", owner, nil, 200))
	call("POST", "/v1/stock/moves", owner, map[string]any{"kind": "receipt", "ref": "RCPT-HT-1", "lines": []map[string]any{{"product_id": prod.ID,
		"qty": 20, "warehouse_id": warehouses.Data[0].ID, "unit_cost_minor": 2000}}}, 201)
	ship := testkit.JSON[sales.ShippingSettings](t, call("PUT", "/v1/sales/settings/shipping", owner, map[string]any{
		"shipping_flat_rate_minor": 995, "free_delivery_over_minor": 20000, "pickup_enabled": true, "pickup_instructions": "Shop 3, 10 King St",
		"ship_to_countries": []any{"NZ"}}, 200))
	if ship.Model != "merchant_shipping" || ship.Currency != "AUD" || strings.Join(ship.ShipToCountries, ",") != "AU,NZ" {
		t.Fatalf("shipping settings = %+v", ship)
	}
	// the sales dashboard names that shipping, not the Dhaka charges
	dc := testkit.JSON[map[string]any](t, call("GET", "/v1/sales/stats", owner, nil, 200))["delivery_charge"].(map[string]any)
	if dc["model"] != "merchant_shipping" || dc["currency"] != "AUD" || dc["shipping_flat_rate_minor"] != 995.0 || dc["inside_dhaka_minor"] != nil {
		t.Fatalf("stats delivery_charge = %v", dc)
	}

	issue := func(n int64) string {
		t.Helper()
		_, tok, err := ports.MustGet[contracts.Links](env.Deps.Ports).IssueOrderLink(ctx, tid, contracts.LinkInput{Purpose: contracts.LinkCheckout,
			Channel: contracts.ChannelMessenger, Cart: []contracts.CartLine{{ProductID: prod.ID, Qty: qty.Int(n)}}})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	orders := ports.MustGet[contracts.Orders](env.Deps.Ports)
	orderOf := func(res checkout.SubmitResult) contracts.OrderSnapshot {
		t.Helper()
		var id uuid.UUID
		if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT id FROM sales.orders WHERE number = $1`, res.OrderNumber).Scan(&id)
		}); err != nil {
			t.Fatalf("order %s: %v", res.OrderNumber, err)
		}
		o, err := orders.GetOrder(ctx, tid, id)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}

	// the page: an international address form with Australia's rules, the merchant's shipping, no districts
	tok := issue(1)
	page := testkit.JSON[checkout.PublicLink](t, call("GET", "/public/v1/checkout/links/"+tok, "", nil, 200))
	f := page.AddressForm
	if len(page.Districts) != 0 || page.Delivery != nil || f == nil || f.Model != "international" || f.Country != "AU" || f.PhoneRequired ||
		len(f.Countries) != 2 || f.Countries[0].Country != "AU" || len(f.Countries[0].Regions) != 8 || f.Countries[1].Country != "NZ" {
		t.Fatalf("AU page: %d districts, delivery %+v, form %+v", len(page.Districts), page.Delivery, f)
	}
	if sh := page.Shipping; sh == nil || sh.Currency != "AUD" || sh.ShipMinor != 995 || sh.FreeOverMinor != 20000 || !sh.Pickup ||
		sh.PickupInstructions != "Shop 3, 10 King St" {
		t.Fatalf("AU page shipping = %+v", page.Shipping)
	}
	// the quote prices the flat rate before any address, nothing for pickup
	q := testkit.JSON[checkout.PublicQuote](t, call("POST", "/public/v1/checkout/links/"+tok+"/quote", "", map[string]any{}, 200))
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 995 || q.Totals.TotalMinor != 4500+995 || q.Totals.Currency != "AUD" {
		t.Fatalf("ship quote = %+v", q)
	}
	q = testkit.JSON[checkout.PublicQuote](t, call("POST", "/public/v1/checkout/links/"+tok+"/quote", "", map[string]any{"delivery_method": "pickup"}, 200))
	if q.Totals.DeliveryMinor != 0 || q.DeliveryMethod != "pickup" {
		t.Fatalf("pickup quote = %+v", q)
	}

	// a country not shipped to is refused; an Australian address without a phone places a shipped AUD order
	addr := map[string]any{"line1": "1 George Street", "line2": "Level 3", "city": "Sydney", "region": "nsw", "post_code": "2000"}
	us := map[string]any{"line1": "1 Main St", "city": "Springfield", "post_code": "12345", "country": "US"}
	rec := env.Do(t, "POST", "/public/v1/checkout/links/"+tok+"/submit", "", map[string]any{"name": "Olivia Brown", "payment_method": "cod", "address": us})
	if rec.Code != 400 || fieldCodes(rec)["address.country"] != "not_shipped" {
		t.Fatalf("US address: %d %s", rec.Code, rec.Body.String())
	}
	res := testkit.JSON[checkout.SubmitResult](t, call("POST", "/public/v1/checkout/links/"+tok+"/submit", "",
		map[string]any{"name": "Olivia Brown", "payment_method": "cod", "address": addr}, 201))
	o := orderOf(res)
	if o.Currency != "AUD" || o.Totals.Delivery.Minor != 995 || o.Totals.Total.Minor != 5495 || o.DeliveryMethod != contracts.DeliveryShip ||
		o.Customer.Phone != "" {
		t.Fatalf("AU order: %s delivery %d total %d method %s phone %q", o.Currency, o.Totals.Delivery.Minor, o.Totals.Total.Minor, o.DeliveryMethod, o.Customer.Phone)
	}
	if a := o.ShippingAddress; a.Country != "AU" || a.City != "Sydney" || a.Region != "NSW" || a.PostCode != "2000" || a.Line2 != "Level 3" || a.District != "" {
		t.Fatalf("AU order address = %+v", a)
	}

	// free over the threshold; pickup is free and needs no address; a national phone is stored in E.164
	o = orderOf(testkit.JSON[checkout.SubmitResult](t, call("POST", "/public/v1/checkout/links/"+issue(5)+"/submit", "",
		map[string]any{"name": "Jack Wilson", "payment_method": "cod", "address": addr, "phone": "0412 345 678"}, 201)))
	if o.Totals.Delivery.Minor != 0 || o.Totals.Total.Minor != 22500 || o.Customer.Phone != "+61412345678" {
		t.Fatalf("AU order over the threshold: delivery %d total %d phone %q", o.Totals.Delivery.Minor, o.Totals.Total.Minor, o.Customer.Phone)
	}
	o = orderOf(testkit.JSON[checkout.SubmitResult](t, call("POST", "/public/v1/checkout/links/"+issue(1)+"/submit", "",
		map[string]any{"name": "Mia Chen", "payment_method": "cod", "delivery_method": "pickup"}, 201)))
	if o.DeliveryMethod != contracts.DeliveryPickup || o.Totals.Delivery.Minor != 0 || !o.ShippingAddress.IsZero() {
		t.Fatalf("AU pickup order: method %s delivery %d address %+v", o.DeliveryMethod, o.Totals.Delivery.Minor, o.ShippingAddress)
	}
}
