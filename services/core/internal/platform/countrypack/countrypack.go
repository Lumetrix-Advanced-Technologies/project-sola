// Package countrypack is the registry of country packs (ADR-0019): per-market defaults that module code
// asks for instead of branching on country codes. Owned by Platform.
//
// A tenant's ISO 3166-1 alpha-2 country (platform.tenants.country, default BD) selects its pack:
//
//	pack := countrypack.ForTenant(t.Country, t.Currency)
//	if !pack.OffersProvider(name) { ... }            // rails follow the market (ADR-0021 §3)
//	provider := pack.DefaultCheckoutProvider()       // "bkash" in BD, "stripe" elsewhere
//
// Today there are two packs:
//
//   - BD: Bangladesh. BDT, Asia/Dhaka, bn-BD. Checkout: cash on delivery (default) and bKash; billing (Flow A)
//     collects by bKash in BDT. No card payments for Bangladeshi shoppers at launch (ADR-0021 §7).
//   - INTL: the international default for every other country. The tenant's currency (or the country's usual
//     currency, else USD), checkout by card through Stripe-hosted Checkout, billing through Stripe in USD
//     (AUD for Australian tenants).
//
// Everything here is pure data: no I/O, safe for concurrent use, and every accessor returns copies.
//
// # Adding a country pack
//
//  1. Write an ADR (or an ADR-0019 / ADR-0021 amendment) naming the market, its checkout methods, its payment
//     providers and its billing rail; providers must already exist as adapters of the `payment` integration
//     kind (internal/integrations/payment) or be added in the same change.
//  2. Add a pack literal in packs.go (Code = the ISO country code, e.g. "PK"), with Currency, Timezone, Locale,
//     CheckoutPaymentProviders (first = default), CheckoutMethods (first = default), BillingRail and
//     BillingCurrency, and register it in the packs map. A country without its own pack keeps resolving to
//     INTL; a country that only needs a different currency, time zone or locale under INTL goes into the
//     intlDefaults table instead.
//  3. Extend countrypack_test.go: the new row in the table test, plus provider and method expectations.
//  4. Update the country-pack table in kb (ADR-0019 consumers) and the ops runbook for provider enablement.
//
// Tenants already in that country pick the new pack up on their next lookup; nothing is stored per tenant
// except the country itself (and the currency / time zone chosen at sign-up).
package countrypack

import (
	"maps"
	"slices"
	"strings"
)

// Pack codes.
const (
	CodeBD   = "BD"   // Bangladesh
	CodeINTL = "INTL" // international default for every country without its own pack
)

// DefaultCountry is the country assumed when none is given (Bangladesh first, ADR-0019).
const DefaultCountry = "BD"

// Payment providers (adapter names of the `payment` integration kind).
const (
	ProviderBkash  = "bkash"
	ProviderStripe = "stripe"
)

// Checkout methods a shopper can choose.
const (
	MethodCOD   = "cod"   // cash on delivery (collected by the courier; no payment provider)
	MethodBkash = "bkash" // bKash wallet, merchant's own bKash merchant account
	MethodCard  = "card"  // Visa / Mastercard (and other methods) on a provider-hosted page (SAQ A)
)

// Billing rails for Flow A (merchant pays Sola).
const (
	RailBkash  = "bkash"  // BDT invoice + bKash pay link, Sola-run dunning (sola_managed)
	RailStripe = "stripe" // Stripe Billing on the team's Stripe account (provider_managed)
)

// Pack is one market's defaults. JSON is snake_case for ops display and API payloads.
type Pack struct {
	// Code is the pack code: an ISO country code for a dedicated pack ("BD") or "INTL".
	Code string `json:"code"`
	// Country is the ISO 3166-1 alpha-2 country this pack was resolved for (e.g. "AU" under INTL).
	Country string `json:"country"`
	Name    string `json:"name"`
	Version string `json:"version"`

	// Currency is the tenant's operating currency (ISO 4217): the tenant's own currency when known,
	// otherwise the country's usual currency, otherwise the pack default.
	Currency string `json:"currency"`
	Timezone string `json:"timezone"` // IANA time zone
	Locale   string `json:"locale"`   // BCP 47

	// CheckoutPaymentProviders are the payment-kind adapters a tenant may enable for Flow B (shopper pays the
	// merchant), default first. A tenant can only enable providers its pack offers (ADR-0021 §3).
	CheckoutPaymentProviders []string `json:"checkout_payment_providers"`
	// CheckoutMethods are the methods offered at checkout, default first (BD: cash on delivery).
	CheckoutMethods []string `json:"checkout_methods"`

	// BillingRail is how Sola collects its subscription from tenants of this pack (Flow A).
	BillingRail string `json:"billing_rail"`
	// BillingCurrency is the currency Sola bills tenants of this pack in.
	BillingCurrency string `json:"billing_currency"`
}

// DefaultCheckoutProvider is the payment provider used when a caller does not name one ("" if none).
func (p Pack) DefaultCheckoutProvider() string {
	if len(p.CheckoutPaymentProviders) == 0 {
		return ""
	}
	return p.CheckoutPaymentProviders[0]
}

// DefaultCheckoutMethod is the method pre-selected at checkout (BD: cod).
func (p Pack) DefaultCheckoutMethod() string {
	if len(p.CheckoutMethods) == 0 {
		return ""
	}
	return p.CheckoutMethods[0]
}

// OffersProvider reports whether tenants of this pack may enable payment provider name (case-insensitive).
func (p Pack) OffersProvider(name string) bool {
	return slices.Contains(p.CheckoutPaymentProviders, strings.ToLower(strings.TrimSpace(name)))
}

// OffersMethod reports whether checkout method m is offered.
func (p Pack) OffersMethod(m string) bool {
	return slices.Contains(p.CheckoutMethods, strings.ToLower(strings.TrimSpace(m)))
}

// IsInternational reports whether this is the international default pack.
func (p Pack) IsInternational() bool { return p.Code == CodeINTL }

func (p Pack) clone() Pack {
	p.CheckoutPaymentProviders = slices.Clone(p.CheckoutPaymentProviders)
	p.CheckoutMethods = slices.Clone(p.CheckoutMethods)
	return p
}

// For returns the pack for an ISO country (case-insensitive; "" = DefaultCountry), with the country's usual
// currency, time zone and locale. Unknown or invalid codes resolve to INTL with USD / UTC / en defaults;
// validate user input with Normalize first.
func For(country string) Pack { return ForTenant(country, "") }

// ForTenant is For with the tenant's own currency (platform.tenants.currency) taking precedence over the
// country default ("" keeps the default). BillingCurrency is never affected by the tenant currency.
func ForTenant(country, currency string) Pack {
	cc := strings.ToUpper(strings.TrimSpace(country))
	if cc == "" {
		cc = DefaultCountry
	}
	var p Pack
	if dedicated, ok := packs[cc]; ok {
		p = dedicated.clone()
	} else {
		p = intl.clone()
		if d, ok := intlDefaults[cc]; ok {
			p.Currency, p.Timezone, p.Locale = d.currency, d.timezone, d.locale
			if d.billingCurrency != "" {
				p.BillingCurrency = d.billingCurrency
			}
		}
	}
	p.Country = cc
	if c := strings.ToUpper(strings.TrimSpace(currency)); len(c) == 3 {
		p.Currency = c
	}
	return p
}

// All returns the pack definitions (dedicated packs, then INTL) for ops display. Country is empty on INTL.
func All() []Pack {
	out := make([]Pack, 0, len(packs)+1)
	for _, code := range slices.Sorted(maps.Keys(packs)) {
		p := packs[code].clone()
		p.Country = code
		out = append(out, p)
	}
	return append(out, intl.clone())
}

// Codes returns every pack code (dedicated packs sorted, then INTL).
func Codes() []string {
	return append(slices.Sorted(maps.Keys(packs)), CodeINTL)
}
