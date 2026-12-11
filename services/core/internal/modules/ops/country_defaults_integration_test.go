package ops_test

import (
	"net/http"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/ops"
)

// A workspace an operator creates for a country takes that country's currency, time zone and locale, as public
// sign-up does (countrypack). Before 2026-12-07 an operator's AU workspace (the Alpha page and `owletly workspace
// create --country AU`, where sign-up is closed) was created in BDT on Asia/Dhaka (found by the E2E suite on a copy
// of the production stack).
func TestOperatorWorkspaceTakesTheCountrysDefaults(t *testing.T) {
	h := newHarness(t)
	au := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{
		"slug": "sydney-shop", "name": "Sydney Shop", "country": "AU"}, http.StatusCreated))
	if au.Tenant.Country != "AU" || au.Tenant.Currency != "AUD" || au.Tenant.Timezone != "Australia/Sydney" || au.Tenant.Locale != "en-AU" {
		t.Fatalf("AU workspace = %s %s %s %s", au.Tenant.Country, au.Tenant.Currency, au.Tenant.Timezone, au.Tenant.Locale)
	}
	// what the operator gives wins over the country's defaults
	usd := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{
		"slug": "sydney-usd", "name": "Sydney USD", "country": "AU", "currency": "USD", "timezone": "Australia/Perth"}, http.StatusCreated))
	if usd.Tenant.Currency != "USD" || usd.Tenant.Timezone != "Australia/Perth" || usd.Tenant.Locale != "en-AU" {
		t.Fatalf("explicit values = %s %s %s", usd.Tenant.Currency, usd.Tenant.Timezone, usd.Tenant.Locale)
	}
	// no country: Bangladesh, as before
	bd := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "dhaka-shop", "name": "Dhaka Shop"}, http.StatusCreated))
	if bd.Tenant.Country != "BD" || bd.Tenant.Currency != "BDT" || bd.Tenant.Timezone != "Asia/Dhaka" {
		t.Fatalf("default workspace = %s %s %s", bd.Tenant.Country, bd.Tenant.Currency, bd.Tenant.Timezone)
	}
}
