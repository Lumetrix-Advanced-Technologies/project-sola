package countrypack

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/sola/core/internal/platform/apperr"
)

func TestForTable(t *testing.T) {
	cases := []struct {
		country, currency string
		code, cur, tz     string
		providers         []string
		methods           []string
		rail, billCur     string
	}{
		{"BD", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash"}, []string{"cod", "bkash"}, "bkash", "BDT"},
		{"bd", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash"}, []string{"cod", "bkash"}, "bkash", "BDT"},
		{"", "", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash"}, []string{"cod", "bkash"}, "bkash", "BDT"},
		{"AU", "", CodeINTL, "AUD", "Australia/Sydney", []string{"stripe"}, []string{"card"}, "stripe", "AUD"},
		{"US", "", CodeINTL, "USD", "America/New_York", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"GB", "", CodeINTL, "GBP", "Europe/London", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"DE", "", CodeINTL, "EUR", "Europe/Berlin", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		// countries without defaults: INTL with USD / UTC
		{"KE", "", CodeINTL, "USD", "UTC", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		// the tenant currency wins over the country default, never over the billing currency
		{"KE", "kes", CodeINTL, "KES", "UTC", []string{"stripe"}, []string{"card"}, "stripe", "USD"},
		{"AU", "USD", CodeINTL, "USD", "Australia/Sydney", []string{"stripe"}, []string{"card"}, "stripe", "AUD"},
		{"BD", "USD", CodeBD, "USD", "Asia/Dhaka", []string{"bkash"}, []string{"cod", "bkash"}, "bkash", "BDT"},
		// invalid currency hints are ignored
		{"BD", "TK", CodeBD, "BDT", "Asia/Dhaka", []string{"bkash"}, []string{"cod", "bkash"}, "bkash", "BDT"},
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
	au := For("AU")
	if au.OffersProvider(ProviderBkash) || au.OffersMethod(MethodCOD) || !au.OffersProvider(ProviderStripe) || !au.IsInternational() {
		t.Fatalf("INTL rules: %+v", au)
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
	all := All()
	all[0].CheckoutMethods[0] = "x"
	if For("BD").CheckoutMethods[0] != "cod" {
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
		if len(p.CheckoutPaymentProviders) == 0 || len(p.CheckoutMethods) == 0 || p.BillingRail == "" {
			t.Errorf("%s: incomplete pack %+v", p.Code, p)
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
