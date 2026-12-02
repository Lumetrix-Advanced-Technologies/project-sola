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
//   - BD: Bangladesh. BDT, Asia/Dhaka, bn-BD. Checkout: cash on delivery (default), bKash and Nagad — both wallets
//     are first-class Flow B providers, available AND enabled by default (founders' decision 2026-12-02), each ready
//     once the merchant's own credentials are saved (or in simulator mode); billing (Flow A) collects in BDT by bKash
//     or Nagad, the merchant's choice at pay time, into the team's bKash and Nagad merchant accounts — both held by
//     patiHash (founders, 2026-12-02). No card payments for Bangladeshi shoppers at launch (ADR-0021 §7).
//   - INTL: the international default for every other country. The tenant's currency (or the country's usual
//     currency, else USD), checkout by card through Stripe-hosted Checkout, billing through Stripe in USD
//     (AUD for Australian tenants). No provider is enabled by default (Stripe is enabled on Connect onboarding).
//
// Tax follows the country, not the pack: Pack.TaxRegime names the country's regime in internal/platform/taxpack
// (BD_VAT, AU_GST, or UNCONFIGURED: no tax computed, never another country's regime).
//
// Everything here is pure data: no I/O, safe for concurrent use, and every accessor returns copies.
//
// # Adding a country pack
//
//  1. Write an ADR (or an ADR-0019 / ADR-0021 amendment) naming the market, its checkout methods, its payment
//     providers and its billing rail; providers must already exist as adapters of the `payment` integration
//     kind (internal/integrations/payment) or be added in the same change.
//  2. Add a pack literal in packs.go (Code = the ISO country code, e.g. "PK"), with Currency, Timezone, Locale,
//     CheckoutPaymentProviders (first = default), CheckoutMethods (first = default), ProvidersEnabledByDefault,
//     BillingRail, BillingCurrency, BillingProviders (and BillingProvidersGated), and register it in the packs map. A country without its own pack keeps resolving to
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

	"github.com/patihash/sola/core/internal/platform/taxpack"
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
	// ProviderNagad is the Nagad wallet (the merchant's own Nagad merchant account). Founders' decision of
	// 2026-12-02: bKash and Nagad are BOTH first-class Bangladesh providers for Flow B (checkout pay-first, shield's
	// advance fee), available and enabled by default. Nagad has no refund API: refunds are made in the Nagad
	// merchant panel and recorded in Sola (payments' manual refunds).
	ProviderNagad = "nagad"
)

// Checkout methods a shopper can choose.
const (
	MethodCOD   = "cod"   // cash on delivery (collected by the courier; no payment provider)
	MethodBkash = "bkash" // bKash wallet, merchant's own bKash merchant account
	MethodCard  = "card"  // Visa / Mastercard (and other methods) on a provider-hosted page (SAQ A)
	MethodNagad = "nagad" // Nagad wallet, merchant's own Nagad merchant account (served by ProviderNagad; 2026-12-02)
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
	// ProvidersEnabledByDefault are the CheckoutPaymentProviders a workspace of this pack has enabled until its
	// merchant chooses otherwise (payments' providers_enabled setting left unset): BD = bKash and Nagad (founders'
	// decision 2026-12-02). Enabled is not ready: a provider still needs the merchant's credentials (or simulator
	// mode). INTL = none (Stripe is enabled when the merchant connects its own Stripe account). Added 2026-12-02.
	ProvidersEnabledByDefault []string `json:"providers_enabled_by_default"`

	// BillingRail is how Sola collects its subscription from tenants of this pack (Flow A).
	BillingRail string `json:"billing_rail"`
	// BillingCurrency is the currency Sola bills tenants of this pack in.
	BillingCurrency string `json:"billing_currency"`
	// BillingProviders are the payment-kind adapters that collect Sola's own invoices on BillingRail (Flow A, the
	// team's own merchant accounts), default first; each provider IS a settlement account of the rail's holder:
	// BD = bKash and Nagad (both held by patiHash; the payer chooses at pay time), INTL = Stripe (held by Lumetrix).
	BillingProviders []string `json:"billing_providers"`
	// BillingProvidersGated are adapters that MAY collect Flow A on this pack's rail only once the founders confirm
	// the team holds a merchant account with them (listed for ops, never offered to a payer). Empty everywhere since
	// the founders confirmed patiHash's Nagad merchant account (2026-12-02); kept for the next provider. Added
	// 2026-12-02.
	BillingProvidersGated []string `json:"billing_providers_gated"`

	// TaxRegime is the country-locked indirect-tax regime of the pack's country (internal/platform/taxpack):
	// BD_VAT for Bangladesh, AU_GST for Australia (an INTL country with its own regime), UNCONFIGURED for every
	// other country. It follows the country only, never the currency or the billing rail. Empty on the INTL
	// definition listed by All (it varies by country). Added 2026-12-02 (tax per market).
	TaxRegime string `json:"tax_regime"`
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

// EnabledByDefault reports whether provider name is enabled for a workspace of this pack that has not chosen its
// providers itself (case-insensitive).
func (p Pack) EnabledByDefault(name string) bool {
	return slices.Contains(p.ProvidersEnabledByDefault, strings.ToLower(strings.TrimSpace(name)))
}

// MethodsOf returns the checkout methods of this pack that provider name serves (the method of the same name for a
// wallet, card for Stripe), in CheckoutMethods order; empty when the pack does not offer the provider.
func (p Pack) MethodsOf(name string) []string {
	n := strings.ToLower(strings.TrimSpace(name))
	if !p.OffersProvider(n) {
		return []string{}
	}
	out := []string{}
	for _, m := range p.CheckoutMethods {
		if providerMethods[n] == m {
			out = append(out, m)
		}
	}
	return out
}

// providerMethods is the checkout method each payment provider serves.
var providerMethods = map[string]string{ProviderBkash: MethodBkash, ProviderNagad: MethodNagad, ProviderStripe: MethodCard}

// BillingProvidersOf returns the Flow A providers (settlement accounts) of a billing rail across every pack, in
// pack order (the dedicated packs first, then INTL), without duplicates: RailBkash → bkash, nagad; RailStripe →
// stripe. Empty for an unknown rail.
func BillingProvidersOf(rail string) []string {
	r := strings.ToLower(strings.TrimSpace(rail))
	out := []string{}
	for _, p := range All() {
		if p.BillingRail != r {
			continue
		}
		for _, n := range p.BillingProviders {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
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
	p.ProvidersEnabledByDefault = slices.Clone(p.ProvidersEnabledByDefault)
	p.BillingProviders = slices.Clone(p.BillingProviders)
	p.BillingProvidersGated = slices.Clone(p.BillingProvidersGated)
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
	p.TaxRegime = taxpack.CodeFor(cc)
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
		p.TaxRegime = taxpack.CodeFor(code)
		out = append(out, p)
	}
	return append(out, intl.clone())
}

// Codes returns every pack code (dedicated packs sorted, then INTL).
func Codes() []string {
	return append(slices.Sorted(maps.Keys(packs)), CodeINTL)
}
