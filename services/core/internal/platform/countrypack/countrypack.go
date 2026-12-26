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
//   - BD: Bangladesh. BDT, Asia/Dhaka, bn-BD. Checkout: cash on delivery (default) and bKash — the Flow B provider,
//     available and enabled by default, ready once the merchant's own credentials are saved (or in simulator mode).
//     Nagad is NOT offered to shoppers (founders, 2026-12-07: "Nagad only for our subscriptions"); billing (Flow A)
//     collects in BDT by bKash or Nagad, the merchant's choice at pay time, into the team's bKash and Nagad merchant
//     accounts. No card payments for Bangladeshi shoppers at launch (ADR-0021 §7) — except
//     the DORMANT card contingency (D-585 / D-586, founders 2026-12-03): SSLCommerz on the merchant's own store and the
//     "card" method are GATED (CheckoutPaymentProvidersGated / CheckoutMethodsGated); they exist for a Bangladeshi
//     workspace only once the caller applies WithCheckoutContingency, which payments does only while its operator
//     switch payments.bd_card_contingency is on. Its subscription side gates stripe for Flow A
//     (BillingProvidersGated): billing offers it only while billing.bd_card_contingency is on.
//   - INTL: the international default for every other country. The tenant's currency (or the country's usual
//     currency, else USD), checkout by card through Stripe-hosted Checkout, billing through Stripe in USD
//     (AUD for Australian tenants). No provider is enabled by default (Stripe is enabled on Connect onboarding).
//
// An operator can narrow one workspace's checkout providers within its pack, never widen them (ADR-0021 §3 "ops can
// override per tenant", founders' default of 2026-12-18, BUG-0481): payments stores the override with its reason and
// applies WithProviderOverride after the contingency; the withheld providers are reported by WithholdsProvider.
//
// The address and delivery model follow the pack (BUG-0490, founders' default of 2026-12-18): BD asks for one of the
// 64 districts and prices the inside / outside Dhaka courier zones; INTL asks for an international address (country,
// two lines, city, state / region, postcode, optional phone; internal/platform/addressform) and prices the merchant's
// own shipping (flat rate per order, free-over threshold, pickup).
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

	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Pack codes.
const (
	CodeBD   = "BD"   // Bangladesh
	CodeINTL = "INTL" // international default for every country without its own pack
)

// DefaultCountry is the country assumed when none is given (Bangladesh first, ADR-0019).
const DefaultCountry = "BD"

// Provider is one of the payment providers (adapter names of the `payment` integration kind) below.
type Provider = string

// Payment providers (adapter names of the `payment` integration kind).
const (
	ProviderBkash  Provider = "bkash"
	ProviderStripe Provider = "stripe"
	// ProviderNagad is the Nagad wallet. Since 2026-12-07 (founders: "Nagad only for our subscriptions") it collects
	// Owletly's OWN subscription invoices only (Flow A, BillingProviders of the BD pack, the team's Nagad merchant
	// account); no pack offers it to shoppers (Flow B: checkout, shield's advance fee). It was a first-class Flow B
	// provider from 2026-12-02 to 2026-12-07. Nagad has no refund API: refunds of Owletly invoices are made in the
	// Nagad merchant panel and recorded in billing.
	ProviderNagad Provider = "nagad"
	// ProviderSSLCommerz is SSLCommerz, a Bangladeshi card gateway, on the MERCHANT's own store (the merchant's own
	// agreement with SSLCommerz; Owletly never holds the money). The Bangladesh card contingency of D-585 / D-586
	// (founders 2026-12-03): a GATED provider of the BD pack, offered only while the contingency switch is on. Added
	// 2026-12-03.
	ProviderSSLCommerz Provider = "sslcommerz"
)

// Checkout methods a shopper can choose.
const (
	MethodCOD   = "cod"   // cash on delivery (collected by the courier; no payment provider)
	MethodBkash = "bkash" // bKash wallet, merchant's own bKash merchant account
	MethodCard  = "card"  // Visa / Mastercard (and other methods) on a provider-hosted page (SAQ A)
	MethodNagad = "nagad" // Nagad wallet: no longer a checkout method (founders, 2026-12-07; it was one from 2026-12-02)
)

// BillingRail is one of the billing rails for Flow A (merchant pays Owletly) below.
type BillingRail = string

// Billing rails for Flow A (merchant pays Owletly).
const (
	RailBkash  BillingRail = "bkash"  // BDT invoice + bKash pay link, Owletly-run dunning (owletly_managed)
	RailStripe BillingRail = "stripe" // Stripe Billing on the team's Stripe account (provider_managed)
)

// Address models: the address a shopper gives at checkout (and sales validates on an order). Added 2026-12-18
// (BUG-0490, founders' default for international checkout).
const (
	// AddressBDDistrict: Bangladesh — street / area / thana, one of the 64 districts (required), a Bangladeshi
	// mobile number (required: couriers call before delivery).
	AddressBDDistrict = "bd_district"
	// AddressInternational: every other country — country, two address lines, city, state / region, postcode, and an
	// optional phone; validated per country where the platform knows the rules (internal/platform/addressform).
	AddressInternational = "international"
)

// DeliveryModel is one of the constants below.
type DeliveryModel = string

// Delivery models: how an order's delivery charge is priced (sales). Added 2026-12-18 (BUG-0490).
const (
	// DeliveryBDZones: the inside / outside Dhaka courier zones (sales' delivery_charge_*_dhaka_minor settings,
	// operator-set).
	DeliveryBDZones DeliveryModel = "bd_zones"
	// DeliveryMerchantShipping: shipping the merchant defines (sales' shipping settings, merchant-set): a flat rate per
	// order, an optional free-over threshold (free_delivery_over_minor), optional pickup, to the countries it ships to.
	DeliveryMerchantShipping DeliveryModel = "merchant_shipping"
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
	// CheckoutPaymentProvidersGated are providers of a dormant contingency (BD: sslcommerz, D-585 / D-586): NOT
	// offered (OffersProvider false) until the caller applies WithCheckoutContingency, which payments does only while
	// its operator switch payments.bd_card_contingency is on for the workspace. Never enabled by default and never
	// the default provider. Empty elsewhere (no other country sees them). Added 2026-12-03.
	CheckoutPaymentProvidersGated []string `json:"checkout_payment_providers_gated"`
	// CheckoutMethodsGated are checkout methods that exist only under the same contingency (BD: card), served by a
	// gated provider. Added 2026-12-03.
	CheckoutMethodsGated []string `json:"checkout_methods_gated"`
	// CheckoutContingency reports that WithCheckoutContingency was applied: the gated providers and methods are
	// offered (appended after the regular ones). Added 2026-12-03.
	CheckoutContingency bool `json:"checkout_contingency"`
	// CheckoutPaymentProvidersWithheld are providers this pack offers that an operator's per-workspace override takes
	// away (WithProviderOverride; payments applies the override after the contingency, ADR-0021 §3, BUG-0481): they are
	// no longer offered (OffersProvider false) and WithholdsProvider reports them. Empty without an override. Added
	// 2026-12-18.
	CheckoutPaymentProvidersWithheld []string `json:"checkout_payment_providers_withheld,omitempty"`
	// ProviderOverride reports that WithProviderOverride was applied (an operator override is in force, even one that
	// withholds nothing). Added 2026-12-18.
	ProviderOverride bool `json:"provider_override,omitempty"`
	// ProvidersEnabledByDefault are the CheckoutPaymentProviders a workspace of this pack has enabled until its
	// merchant chooses otherwise (payments' providers_enabled setting left unset): BD = bKash (Nagad was one from
	// 2026-12-02 until founders made it subscriptions-only on 2026-12-07). Enabled is not ready: a provider still needs the merchant's credentials (or simulator
	// mode). INTL = none (Stripe is enabled when the merchant connects its own Stripe account). Added 2026-12-02.
	ProvidersEnabledByDefault []string `json:"providers_enabled_by_default"`

	// BillingRail is how Owletly collects its subscription from tenants of this pack (Flow A).
	BillingRail string `json:"billing_rail"`
	// BillingCurrency is the currency Owletly bills tenants of this pack in.
	BillingCurrency string `json:"billing_currency"`
	// BillingProviders are the payment-kind adapters that collect Owletly's own invoices on BillingRail (Flow A, the
	// team's own merchant accounts), default first; each provider IS a settlement account of the one holder, Lumetrix
	// (D-1675, ADR-0028): BD = bKash and Nagad (the payer chooses at pay time), INTL = Stripe.
	BillingProviders []string `json:"billing_providers"`
	// BillingProvidersGated are Flow A adapters of a DORMANT contingency for this pack: never offered while it is off,
	// never the default and never one of BillingRail's providers (BillingProvidersOf ignores them). BD = stripe: the
	// subscription side of the Bangladesh card contingency (D-585 / D-586, founders 2026-12-03) — while billing's
	// operator switch billing.bd_card_contingency is on, a Bangladeshi workspace may move its subscription to the card
	// rail (Stripe Billing on the team's Stripe account, issuer and holder Lumetrix; billing's contingency.go).
	// Empty elsewhere. Added 2026-12-02 (repurposed 2026-12-03: it listed providers awaiting a merchant account).
	BillingProvidersGated []string `json:"billing_providers_gated"`

	// TaxRegime is the country-locked indirect-tax regime of the pack's country (internal/platform/taxpack):
	// BD_VAT for Bangladesh, AU_GST for Australia (an INTL country with its own regime), UNCONFIGURED for every
	// other country. It follows the country only, never the currency or the billing rail. Empty on the INTL
	// definition listed by All (it varies by country). Added 2026-12-02 (tax per market).
	TaxRegime string `json:"tax_regime"`

	// AddressModel is the checkout address of this market (AddressBDDistrict, AddressInternational) and
	// DeliveryModel how its orders are charged for delivery (DeliveryBDZones, DeliveryMerchantShipping). Bangladesh
	// keeps its district list and courier zones; every INTL country gets the international address and merchant-defined
	// shipping (founders' default of 2026-12-18 for BUG-0490 under D-1097: built, on for every non-BD pack). Added
	// 2026-12-18.
	AddressModel  string `json:"address_model"`
	DeliveryModel string `json:"delivery_model"`
}

// UsesDistricts reports whether checkout asks for one of Bangladesh's districts (AddressBDDistrict) and requires a
// Bangladeshi mobile number; false for the international address (country, city, region, postcode, optional phone).
func (p Pack) UsesDistricts() bool { return p.AddressModel != AddressInternational }

// MerchantShipping reports whether delivery is the merchant's own shipping (flat rate, free-over threshold, pickup)
// instead of Bangladesh's courier zones.
func (p Pack) MerchantShipping() bool { return p.DeliveryModel == DeliveryMerchantShipping }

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
var providerMethods = map[string]string{ProviderBkash: MethodBkash, ProviderNagad: MethodNagad, ProviderStripe: MethodCard,
	ProviderSSLCommerz: MethodCard}

// GatesProvider reports whether provider name belongs to this pack's dormant contingency (offered only once
// WithCheckoutContingency is applied).
func (p Pack) GatesProvider(name string) bool {
	return slices.Contains(p.CheckoutPaymentProvidersGated, strings.ToLower(strings.TrimSpace(name)))
}

// GatesMethod reports whether checkout method m belongs to this pack's dormant contingency.
func (p Pack) GatesMethod(m string) bool {
	return slices.Contains(p.CheckoutMethodsGated, strings.ToLower(strings.TrimSpace(m)))
}

// WithCheckoutContingency returns the pack with its gated providers and methods offered, appended after the regular
// ones (the defaults never change; nothing is enabled by default). A pack without a contingency is returned
// unchanged. Callers apply it only while the contingency switch is on (payments: flag payments.bd_card_contingency).
func (p Pack) WithCheckoutContingency() Pack {
	p = p.clone()
	if len(p.CheckoutPaymentProvidersGated) == 0 && len(p.CheckoutMethodsGated) == 0 {
		return p
	}
	for _, n := range p.CheckoutPaymentProvidersGated {
		if !slices.Contains(p.CheckoutPaymentProviders, n) {
			p.CheckoutPaymentProviders = append(p.CheckoutPaymentProviders, n)
		}
	}
	for _, m := range p.CheckoutMethodsGated {
		if !slices.Contains(p.CheckoutMethods, m) {
			p.CheckoutMethods = append(p.CheckoutMethods, m)
		}
	}
	p.CheckoutContingency = true
	return p
}

// WithProviderOverride returns the pack narrowed to an operator's per-workspace override of its checkout payment
// providers (ADR-0021 §3 "ops can override per tenant", founders' default of 2026-12-18, BUG-0481): keep names the
// providers the workspace may use. Only providers this pack offers can stay, in the pack's order (so the default is
// the pack's first one kept); the pack's other offered providers are withheld (CheckoutPaymentProvidersWithheld). A
// name the pack does not offer is ignored: an override can never add a provider the country's pack does not offer
// (Stripe or cards for a Bangladeshi workspace outside the contingency, bKash elsewhere). Checkout methods served only
// by withheld providers go too (cash on delivery always stays), and so do withheld providers enabled by default.
// Callers apply it after WithCheckoutContingency (payments: while an override is stored for the workspace).
func (p Pack) WithProviderOverride(keep []string) Pack {
	p = p.clone()
	kept := make([]string, 0, len(p.CheckoutPaymentProviders))
	for _, n := range p.CheckoutPaymentProviders {
		if slices.ContainsFunc(keep, func(k string) bool { return strings.EqualFold(strings.TrimSpace(k), n) }) {
			kept = append(kept, n)
		} else if !slices.Contains(p.CheckoutPaymentProvidersWithheld, n) {
			p.CheckoutPaymentProvidersWithheld = append(p.CheckoutPaymentProvidersWithheld, n)
		}
	}
	serves := func(list []string, m string) bool {
		return slices.ContainsFunc(list, func(n string) bool { return providerMethods[n] == m })
	}
	methods := make([]string, 0, len(p.CheckoutMethods))
	for _, m := range p.CheckoutMethods {
		if serves(kept, m) || !serves(p.CheckoutPaymentProvidersWithheld, m) {
			methods = append(methods, m)
		}
	}
	p.CheckoutPaymentProviders, p.CheckoutMethods = kept, methods
	p.ProvidersEnabledByDefault = slices.DeleteFunc(p.ProvidersEnabledByDefault, func(n string) bool { return !slices.Contains(kept, n) })
	p.ProviderOverride = true
	return p
}

// WithholdsProvider reports whether an operator override (WithProviderOverride) takes provider name away from this
// workspace although its pack offers it (case-insensitive).
func (p Pack) WithholdsProvider(name string) bool {
	return slices.Contains(p.CheckoutPaymentProvidersWithheld, strings.ToLower(strings.TrimSpace(name)))
}

// ContingencyProviders are the providers that some pack offers only under a contingency and no pack offers
// regularly (sslcommerz): a workspace whose pack does not gate them never sees them at all.
func ContingencyProviders() []string {
	regular := map[string]bool{}
	for _, p := range All() {
		for _, n := range p.CheckoutPaymentProviders {
			regular[n] = true
		}
	}
	out := []string{}
	for _, p := range All() {
		for _, n := range p.CheckoutPaymentProvidersGated {
			if !regular[n] && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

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
	p.CheckoutPaymentProvidersGated = slices.Clone(p.CheckoutPaymentProvidersGated)
	p.CheckoutMethodsGated = slices.Clone(p.CheckoutMethodsGated)
	p.CheckoutPaymentProvidersWithheld = slices.Clone(p.CheckoutPaymentProvidersWithheld)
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
