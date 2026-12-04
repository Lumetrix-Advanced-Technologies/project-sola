package countrypack

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func TestForTable(t *testing.T) {
	cases := []struct {
		country, currency string
		code, cur, tz     string
		providers         []string
		methods           []string
		rail, billCur     string
	}{
		{"BD", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash", "nagad"}, []string{"cod", "bkash", "nagad"}, "bkash", "BDT"},
		{"bd", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash", "nagad"}, []string{"cod", "bkash", "nagad"}, "bkash", "BDT"},
		{"", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash", "nagad"}, []string{"cod", "bkash", "nagad"}, "bkash", "BDT"},
		{"AU", "", CodeINTL, "AUD", "Australia/Sydney", []string{"stripe"}, []string{"card"}, "stripe", "AUD"},
		{"US", "", CodeINTL, "USD", "America/New_York", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"GB", "", CodeINTL, "GBP", "Europe/London", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"DE", "", CodeINTL, "EUR", "Europe/Berlin", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		// countries without defaults: INTL with USD / UTC
		{"KE", "", CodeINTL, "USD", "UTC", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		// the tenant currency wins over the country default, never over the billing currency
		{"KE", "kes", CodeINTL, "KES", "UTC", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"AU", "USD", CodeINTL, "USD", "Australia/Sydney", []string{"stripe"}, []string{"card"}, "stripe", "AUD"},
		{"BD", "USD", CodeBD, "USD", "Asia/Dhaka", []string{"bkash", "nagad"}, []string{"cod", "bkash", "nagad"}, "bkash", "BDT"},
		// invalid currency hints are ignored
		{"BD", "TK", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash", "nagad"}, []string{"cod", "bkash", "nagad"}, "bkash", "BDT"},
		// an unknown code still resolves (INTL); input validation is Normalize's job
		{"XX", "", CodeINTL, "USD", "UTC", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
	}
	for _, c := range cases {
		p := ForTenant(c.country, c.currency)
		name := c.country + "/" + c.currency
		if p.Code != c.code || p.Currency != c.cur || p.Timezone != c.tz || p.BillingRail != c.rail || p.BillingCurrency != c.billCur {
			t.Errorf("%s: got %+v", name, p)
		}
		if !slices.Equal(p.CheckoutPaymentProviders, c.providers) || !slices.Equal(p.CheckoutMethods, c.methods) {
			t.Errorf("%s: providers %v methods %v", name, p.CheckoutPaymentProviders, p.CheckoutMethods)
		}
		wantCountry := strings.ToUpper(c.country)
		if wantCountry == "" {
			wantCountry = DefaultCountry
		}
		if p.Country != wantCountry {
			t.Errorf("%s: country %q", name, p.Country)
		}
	}
}

// Tax is country-locked: the regime follows the country, never the currency or the rail (C-LOCK-1).
func TestTaxRegimeFollowsCountry(t *testing.T) {
	cases := []struct{ country, currency, regime string }{
		{"BD", "", "BD_VAT"}, {"BD", "USD", "BD_VAT"}, {"", "", "BD_VAT"},
		{"AU", "", "AU_GST"}, {"AU", "USD", "AU_GST"},
		{"KE", "", "UNCONFIGURED"}, {"US", "", "UNCONFIGURED"}, {"GB", "GBP", "UNCONFIGURED"}, {"NZ", "AUD", "UNCONFIGURED"},
	}
	for _, c := range cases {
		if got := ForTenant(c.country, c.currency).TaxRegime; got != c.regime {
			t.Errorf("%s/%s: %s, want %s", c.country, c.currency, got, c.regime)
		}
	}
	for _, p := range All() {
		if (p.Code == CodeBD) != (p.TaxRegime == "BD_VAT") || (p.IsInternational() && p.TaxRegime != "") {
			t.Errorf("All(): %s regime %q", p.Code, p.TaxRegime)
		}
	}
}

func TestPackRules(t *testing.T) {
	bd := For("BD")
	if bd.DefaultCheckoutMethod() != MethodCOD || bd.DefaultCheckoutProvider() != ProviderBkash {
		t.Fatalf("BD defaults: %s / %s", bd.DefaultCheckoutMethod(), bd.DefaultCheckoutProvider())
	}
	// ADR-0021 §7: no card payments for Bangladeshi shoppers at launch; no Stripe in Bangladesh
	if bd.OffersMethod(MethodCard) || bd.OffersProvider(ProviderStripe) {
		t.Fatal("BD must not offer cards or stripe")
	}
	if !bd.OffersProvider("bKash") || !bd.OffersMethod(" COD ") {
		t.Fatal("BD offers bkash and cod (case-insensitive)")
	}
	// founders' decision 2026-12-02: bKash and Nagad are both first-class Bangladesh providers, enabled by default
	if !bd.OffersProvider("Nagad") || !bd.OffersMethod("nagad") || !bd.EnabledByDefault("bkash") || !bd.EnabledByDefault(" NAGAD ") ||
		bd.EnabledByDefault("stripe") || !slices.Equal(bd.ProvidersEnabledByDefault, []string{"bkash", "nagad"}) {
		t.Fatalf("BD providers: %+v", bd)
	}
	if !slices.Equal(bd.MethodsOf("nagad"), []string{"nagad"}) || !slices.Equal(bd.MethodsOf("bkash"), []string{"bkash"}) ||
		len(bd.MethodsOf("stripe")) != 0 || bd.MethodsOf("stripe") == nil {
		t.Fatalf("BD methods of providers: %v %v %v", bd.MethodsOf("nagad"), bd.MethodsOf("bkash"), bd.MethodsOf("stripe"))
	}
	// Flow A: bKash or Nagad, both settling to patiHash (founders confirmed patiHash's Nagad merchant account,
	// 2026-12-02); Stripe gated: the dormant card contingency of the subscription side (D-586, billing's switch)
	if !slices.Equal(bd.BillingProviders, []string{"bkash", "nagad"}) || !slices.Equal(bd.BillingProvidersGated, []string{"stripe"}) || bd.BillingRail != RailBkash {
		t.Fatalf("BD billing providers %v gated %v", bd.BillingProviders, bd.BillingProvidersGated)
	}
	if !slices.Equal(BillingProvidersOf(RailBkash), []string{"bkash", "nagad"}) || !slices.Equal(BillingProvidersOf(" STRIPE "), []string{"stripe"}) ||
		len(BillingProvidersOf("paypal")) != 0 || BillingProvidersOf("paypal") == nil {
		t.Fatalf("providers of rails: %v %v %v", BillingProvidersOf(RailBkash), BillingProvidersOf("stripe"), BillingProvidersOf("paypal"))
	}
	au := For("AU")
	if au.OffersProvider(ProviderBkash) || au.OffersMethod(MethodCOD) || !au.OffersProvider(ProviderStripe) || !au.IsInternational() {
		t.Fatalf("INTL rules: %+v", au)
	}
	// Bangladeshi wallets never exist elsewhere, enabled or not
	if au.OffersProvider(ProviderNagad) || au.OffersMethod(MethodNagad) || au.EnabledByDefault(ProviderNagad) || au.EnabledByDefault(ProviderBkash) ||
		len(au.ProvidersEnabledByDefault) != 0 || len(au.MethodsOf(ProviderNagad)) != 0 || !slices.Equal(au.MethodsOf("stripe"), []string{"card"}) ||
		!slices.Equal(au.BillingProviders, []string{"stripe"}) || len(au.BillingProvidersGated) != 0 {
		t.Fatalf("INTL wallets: %+v", au)
	}
	if bd.IsInternational() || bd.Version == "" || au.Version == "" {
		t.Fatal("version / international flag")
	}
	var empty Pack
	if empty.DefaultCheckoutProvider() != "" || empty.DefaultCheckoutMethod() != "" {
		t.Fatal("empty pack defaults")
	}
}

func TestPacksAreCopies(t *testing.T) {
	p := For("BD")
	p.CheckoutPaymentProviders[0] = "stripe"
	p.CheckoutMethods = append(p.CheckoutMethods[:0], "card")
	if q := For("BD"); q.CheckoutPaymentProviders[0] != "bkash" || q.CheckoutMethods[0] != "cod" {
		t.Fatalf("caller mutated the registry: %+v", q)
	}
	p.ProvidersEnabledByDefault[1] = "stripe"
	p.BillingProviders[1] = "stripe"
	if q := For("BD"); q.ProvidersEnabledByDefault[1] != "nagad" || q.BillingProviders[1] != "nagad" {
		t.Fatalf("caller mutated the registry defaults: %+v", q)
	}
	all := All()
	all[0].CheckoutMethods[0] = "x"
	all[0].ProvidersEnabledByDefault[0] = "x"
	if For("BD").CheckoutMethods[0] != "cod" || For("BD").ProvidersEnabledByDefault[0] != "bkash" {
		t.Fatal("All() leaked registry slices")
	}
}

func TestAllAndCodes(t *testing.T) {
	if got := Codes(); !slices.Equal(got, []string{"BD", "INTL"}) {
		t.Fatalf("codes %v", got)
	}
	all := All()
	if len(all) != 2 || all[0].Code != "BD" || all[0].Country != "BD" || all[1].Code != CodeINTL || all[1].Country != "" {
		t.Fatalf("all %+v", all)
	}
}

func TestNormalizeAndValid(t *testing.T) {
	for in, want := range map[string]string{"bd": "BD", " au ": "AU", "": "BD", "US": "US", "gb": "GB"} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"XX", "UK", "BGD", "B", "12", "EU", "ZZ"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) accepted", bad)
		} else if e := apperr.From(err); e.Kind != apperr.KindInvalid || len(e.Fields) != 1 || e.Fields[0].Field != "country" {
			t.Errorf("Normalize(%q) error %+v", bad, e)
		}
	}
	if n := len(strings.Fields(iso3166)); n != 249 || len(assigned) != 249 {
		t.Fatalf("ISO 3166-1 has 249 assigned codes, table has %d (%d unique)", n, len(assigned))
	}
	if !Valid("bd") || Valid("uk") || Valid("") {
		t.Fatal("Valid")
	}
}

func TestPackDataIsWellFormed(t *testing.T) {
	check := func(name string, cur, tz, billCur string) {
		t.Helper()
		if len(cur) != 3 || strings.ToUpper(cur) != cur || len(billCur) != 3 {
			t.Errorf("%s: currency %q / billing %q", name, cur, billCur)
		}
		if _, err := time.LoadLocation(tz); err != nil {
			t.Errorf("%s: timezone %q: %v", name, tz, err)
		}
	}
	for _, p := range All() {
		check(p.Code, p.Currency, p.Timezone, p.BillingCurrency)
		if len(p.CheckoutPaymentProviders) == 0 || len(p.CheckoutMethods) == 0 || p.BillingRail == "" || len(p.BillingProviders) == 0 {
			t.Errorf("%s: incomplete pack %+v", p.Code, p)
		}
		// a provider enabled by default must be offered; every offered provider serves one of the pack's methods
		for _, n := range p.ProvidersEnabledByDefault {
			if !p.OffersProvider(n) {
				t.Errorf("%s: %s enabled by default but not offered", p.Code, n)
			}
		}
		for _, n := range p.CheckoutPaymentProviders {
			if len(p.MethodsOf(n)) == 0 {
				t.Errorf("%s: provider %s serves none of the pack's methods %v", p.Code, n, p.CheckoutMethods)
			}
		}
		for _, n := range p.BillingProvidersGated {
			if slices.Contains(p.BillingProviders, n) {
				t.Errorf("%s: %s is both a billing provider and gated", p.Code, n)
			}
		}
	}
	for cc, d := range intlDefaults {
		if !Valid(cc) {
			t.Errorf("intlDefaults has invalid country %q", cc)
		}
		if _, dedicated := packs[cc]; dedicated {
			t.Errorf("%s has a dedicated pack and INTL defaults", cc)
		}
		bc := d.billingCurrency
		if bc == "" {
			bc = intl.BillingCurrency
		}
		check(cc, d.currency, d.timezone, bc)
	}
	for cc := range packs {
		if !Valid(cc) {
			t.Errorf("dedicated pack for invalid country %q", cc)
		}
	}
}

// TestBangladeshCardContingencyIsGated: the card contingency (D-585 / D-586) is dormant data — SSLCommerz and the card
// method exist for Bangladesh only behind WithCheckoutContingency, never by default, never elsewhere.
func TestBangladeshCardContingencyIsGated(t *testing.T) {
	bd := For("BD")
	if bd.OffersProvider(ProviderSSLCommerz) || bd.OffersMethod(MethodCard) || bd.CheckoutContingency || len(bd.MethodsOf(ProviderSSLCommerz)) != 0 {
		t.Fatalf("dormant by default: %+v", bd)
	}
	if !bd.GatesProvider("SSLCommerz") || !bd.GatesMethod(MethodCard) || bd.EnabledByDefault(ProviderSSLCommerz) {
		t.Fatalf("BD gates sslcommerz and card: %+v", bd)
	}
	on := bd.WithCheckoutContingency()
	if !on.OffersProvider(ProviderSSLCommerz) || !on.OffersMethod(MethodCard) || !on.CheckoutContingency ||
		!slices.Equal(on.CheckoutPaymentProviders, []string{ProviderBkash, ProviderNagad, ProviderSSLCommerz}) ||
		!slices.Equal(on.CheckoutMethods, []string{MethodCOD, MethodBkash, MethodNagad, MethodCard}) ||
		on.DefaultCheckoutProvider() != ProviderBkash || on.DefaultCheckoutMethod() != MethodCOD ||
		!slices.Equal(on.ProvidersEnabledByDefault, bd.ProvidersEnabledByDefault) || !slices.Equal(on.MethodsOf(ProviderSSLCommerz), []string{MethodCard}) {
		t.Fatalf("contingency on: %+v", on)
	}
	if twice := on.WithCheckoutContingency(); !slices.Equal(twice.CheckoutPaymentProviders, on.CheckoutPaymentProviders) || !slices.Equal(twice.CheckoutMethods, on.CheckoutMethods) {
		t.Fatalf("idempotent: %+v", twice)
	}
	on.CheckoutPaymentProvidersGated[0] = "x"
	if !For("BD").GatesProvider(ProviderSSLCommerz) || For("BD").OffersProvider(ProviderSSLCommerz) {
		t.Fatal("WithCheckoutContingency must not touch the registry")
	}
	for _, cc := range []string{"AU", "US", "GB", "IN"} {
		p := For(cc).WithCheckoutContingency()
		if p.OffersProvider(ProviderSSLCommerz) || p.GatesProvider(ProviderSSLCommerz) || p.CheckoutContingency || len(p.CheckoutPaymentProvidersGated) != 0 {
			t.Fatalf("%s must never see sslcommerz: %+v", cc, p)
		}
	}
	if got := ContingencyProviders(); !slices.Equal(got, []string{ProviderSSLCommerz}) {
		t.Fatalf("contingency providers %v", got)
	}
	for _, p := range All() {
		for _, n := range p.CheckoutPaymentProvidersGated {
			if p.OffersProvider(n) || p.EnabledByDefault(n) || len(p.WithCheckoutContingency().MethodsOf(n)) == 0 {
				t.Errorf("%s: gated provider %s must be offered only under the contingency and serve a gated method", p.Code, n)
			}
		}
	}
}

// TestBangladeshSubscriptionCardContingencyIsGated: the subscription side of the card contingency (D-586) is dormant
// data — Stripe is gated for Bangladesh's Flow A, never one of the Bangladesh rail's providers (so it never settles a
// patiHash invoice), and no other country gates anything.
func TestBangladeshSubscriptionCardContingencyIsGated(t *testing.T) {
	bd := For("bd")
	if !slices.Equal(bd.BillingProvidersGated, []string{ProviderStripe}) || slices.Contains(bd.BillingProviders, ProviderStripe) ||
		slices.Contains(BillingProvidersOf(RailBkash), ProviderStripe) || bd.BillingRail != RailBkash || bd.BillingCurrency != "BDT" {
		t.Fatalf("BD Flow A: providers %v gated %v rail %s", bd.BillingProviders, bd.BillingProvidersGated, bd.BillingRail)
	}
	bd.BillingProvidersGated[0] = "x"
	if For("BD").BillingProvidersGated[0] != ProviderStripe {
		t.Fatal("callers must not mutate the registry")
	}
	for _, cc := range []string{"AU", "US", "GB", "IN", "NZ"} {
		if p := For(cc); len(p.BillingProvidersGated) != 0 || p.BillingRail != RailStripe {
			t.Fatalf("%s gates %v", cc, p.BillingProvidersGated)
		}
	}
}
