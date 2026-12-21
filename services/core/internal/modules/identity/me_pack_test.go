package identity_test

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// GET /v1/identity/me carries the workspace's country pack so the console shows the right payment screens
// (ADR-0021): Bangladesh = cash on delivery + bKash, billed by bKash in BDT; elsewhere = cards through Stripe.
func TestMeCarriesTheCountryPack(t *testing.T) {
	env := testkit.New(t, identity.New())
	type meView struct {
		Tenant *identity.TenantInfo `json:"tenant"`
	}
	signup := func(slug, country string) identity.PackSummary {
		t.Helper()
		body := map[string]string{"tenant_name": "Shop " + slug, "slug": slug, "email": slug + "@shop.test", "password": "long-enough-pass",
			"name": "Founder", "country": country}
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
		testkit.Status(t, rec, 201)
		tok := testkit.JSON[session](t, rec).AccessToken
		m := testkit.JSON[meView](t, env.Do(t, "GET", "/v1/identity/me", tok, nil))
		if m.Tenant == nil {
			t.Fatalf("%s: no tenant", slug)
		}
		return m.Tenant.Pack
	}
	bd := signup("bd-me", "BD")
	if bd.Code != "BD" || bd.DefaultCheckoutMethod != "cod" || !slices.Equal(bd.CheckoutMethods, []string{"cod", "bkash"}) || // Nagad: Owletly's subscriptions only (founders, 2026-12-07)
		bd.DefaultCheckoutProvider != "bkash" || !bd.CashOnDelivery || bd.CardsAtCheckout || bd.BillingRail != "bkash" ||
		bd.BillingCurrency != "BDT" || bd.Version == "" || bd.AddressModel != "bd_district" || bd.DeliveryModel != "bd_zones" {
		t.Fatalf("BD pack: %+v", bd)
	}
	au := signup("au-me", "AU")
	if au.Code != "INTL" || au.DefaultCheckoutMethod != "card" || au.DefaultCheckoutProvider != "stripe" || au.CashOnDelivery ||
		!au.CardsAtCheckout || au.BillingRail != "stripe" || au.BillingCurrency != "AUD" ||
		au.AddressModel != "international" || au.DeliveryModel != "merchant_shipping" { // BUG-0490: international checkout
		t.Fatalf("AU pack: %+v", au)
	}
}
