package countrypack

import (
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// version is bumped whenever pack data changes (ops shows it next to each pack).
const version = "2026.12.18.1"

// packs holds the dedicated country packs, keyed by ISO 3166-1 alpha-2 code.
var packs = map[string]Pack{
	CodeBD: {
		Code:     CodeBD,
		Name:     "Bangladesh",
		Version:  version,
		Currency: "BDT",
		Timezone: "Asia/Dhaka",
		Locale:   "bn-BD",
		// Flow B: the merchant's own bKash merchant account (bKash is the default provider); cash on delivery stays the
		// default method and there are no card payments for Bangladeshi shoppers at launch (ADR-0021 §7). Nagad is NOT
		// a shopper rail: founders, 2026-12-07 — "Nagad only for our subscriptions" (it collects Owletly's own
		// invoices, BillingProviders below; superseding the 2026-12-02 "first-class next to bKash" for checkout).
		CheckoutPaymentProviders:  []string{ProviderBkash},
		CheckoutMethods:           []string{MethodCOD, MethodBkash},
		ProvidersEnabledByDefault: []string{ProviderBkash},
		// The card contingency (D-585 / D-586, founders 2026-12-03), DORMANT: Visa / Mastercard through SSLCommerz on
		// the merchant's own store, offered only while payments' operator switch payments.bd_card_contingency is on
		// (WithCheckoutContingency). Stripe cannot onboard Bangladesh-registered merchants, hence a local gateway.
		CheckoutPaymentProvidersGated: []string{ProviderSSLCommerz},
		CheckoutMethodsGated:          []string{MethodCard},
		// Flow A: a BDT invoice the merchant pays by bKash or Nagad (its choice at pay time) into the team's bKash or
		// Nagad merchant account (ADR-0021 §6; the team's Nagad merchant account, founders 2026-12-02). Nagad is
		// Owletly's own subscription rail only (founders, 2026-12-07). The rail id stays "bkash" (the Bangladesh rail: issuer, invoice sequence, tax); the
		// provider that collected an invoice is its settlement account. Each provider is ready only once its platform
		// credentials are configured in billing's global settings (or in simulator mode); kill flags
		// billing.provider.<name>.enabled.
		BillingRail:      RailBkash,
		BillingCurrency:  "BDT",
		BillingProviders: []string{ProviderBkash, ProviderNagad},
		// The subscription side of the card contingency (D-585 / D-586, founders 2026-12-03), DORMANT: Bangladeshi
		// merchants may pay Owletly by Visa / Mastercard through Stripe Billing on the team's Stripe account (held by
		// Lumetrix) only while billing's operator switch billing.bd_card_contingency is on. Stripe is not a provider of
		// the Bangladesh rail: the subscription MOVES to the card rail (issuer and holder Lumetrix, USD) — see billing's
		// contingency.go.
		BillingProvidersGated: []string{ProviderStripe},
		// Checkout asks for one of the 64 districts and a Bangladeshi mobile; delivery is priced by the inside / outside
		// Dhaka courier zones (unchanged by BUG-0490).
		AddressModel:  AddressBDDistrict,
		DeliveryModel: DeliveryBDZones,
	},
}

// intl is the international default pack (every country without a dedicated pack).
var intl = Pack{
	Code:     CodeINTL,
	Name:     "International",
	Version:  version,
	Currency: "USD",
	Timezone: "UTC",
	Locale:   "en",
	// Flow B: Stripe Connect (the merchant's own connected account), Stripe-hosted Checkout only (SAQ A).
	CheckoutPaymentProviders:      []string{ProviderStripe},
	CheckoutMethods:               []string{MethodCard},
	CheckoutPaymentProvidersGated: []string{}, // no contingency outside Bangladesh: INTL never sees sslcommerz
	CheckoutMethodsGated:          []string{},
	ProvidersEnabledByDefault:     []string{}, // Stripe is enabled when the merchant connects its Stripe account
	// Flow A: Stripe Billing on the team's Stripe account.
	BillingRail:           RailStripe,
	BillingCurrency:       "USD",
	BillingProviders:      []string{ProviderStripe},
	BillingProvidersGated: []string{},
	// International checkout (founders' default of 2026-12-18, BUG-0490): an international address validated per
	// country where the platform knows the rules, and the merchant's own shipping instead of Bangladesh's courier zones.
	AddressModel:  AddressInternational,
	DeliveryModel: DeliveryMerchantShipping,
}

// countryDefaults are a country's usual currency, time zone and locale under INTL. Countries not listed get the
// INTL defaults (USD, UTC, en); the merchant can change currency and time zone afterwards (identity company).
type countryDefaults struct {
	currency, timezone, locale string
	billingCurrency            string // "" = the INTL billing currency (USD)
}

var intlDefaults = map[string]countryDefaults{
	"AU": {"AUD", "Australia/Sydney", "en-AU", "AUD"}, // the team's Stripe account is Australian: bill AU tenants in AUD
	"NZ": {"NZD", "Pacific/Auckland", "en-NZ", ""},
	"US": {"USD", "America/New_York", "en-US", ""},
	"CA": {"CAD", "America/Toronto", "en-CA", ""},
	"GB": {"GBP", "Europe/London", "en-GB", ""},
	"IE": {"EUR", "Europe/Dublin", "en-IE", ""},
	"DE": {"EUR", "Europe/Berlin", "de-DE", ""},
	"FR": {"EUR", "Europe/Paris", "fr-FR", ""},
	"NL": {"EUR", "Europe/Amsterdam", "nl-NL", ""},
	"ES": {"EUR", "Europe/Madrid", "es-ES", ""},
	"IT": {"EUR", "Europe/Rome", "it-IT", ""},
	"SG": {"SGD", "Asia/Singapore", "en-SG", ""},
	"MY": {"MYR", "Asia/Kuala_Lumpur", "en-MY", ""},
	"TH": {"THB", "Asia/Bangkok", "th-TH", ""},
	"HK": {"HKD", "Asia/Hong_Kong", "en-HK", ""},
	"JP": {"JPY", "Asia/Tokyo", "ja-JP", ""},
	"IN": {"INR", "Asia/Kolkata", "en-IN", ""},
	"AE": {"AED", "Asia/Dubai", "en-AE", ""},
}

// iso3166 lists every officially assigned ISO 3166-1 alpha-2 code (249).
const iso3166 = "" +
	"AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ " +
	"BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ " +
	"CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ " +
	"DE DJ DK DM DO DZ " +
	"EC EE EG EH ER ES ET " +
	"FI FJ FK FM FO FR " +
	"GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY " +
	"HK HM HN HR HT HU " +
	"ID IE IL IM IN IO IQ IR IS IT " +
	"JE JM JO JP " +
	"KE KG KH KI KM KN KP KR KW KY KZ " +
	"LA LB LC LI LK LR LS LT LU LV LY " +
	"MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ " +
	"NA NC NE NF NG NI NL NO NP NR NU NZ " +
	"OM " +
	"PA PE PF PG PH PK PL PM PN PR PS PT PW PY " +
	"QA " +
	"RE RO RS RU RW " +
	"SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ " +
	"TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ " +
	"UA UG UM US UY UZ " +
	"VA VC VE VG VI VN VU " +
	"WF WS " +
	"YE YT " +
	"ZA ZM ZW"

var assigned = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range strings.Fields(iso3166) {
		m[c] = true
	}
	return m
}()

// Valid reports whether country is an officially assigned ISO 3166-1 alpha-2 code (case-insensitive).
func Valid(country string) bool { return assigned[strings.ToUpper(strings.TrimSpace(country))] }

// Normalize upper-cases and validates a country code from user input; "" becomes DefaultCountry. The error is
// a 400 validation_failed on field "country".
func Normalize(country string) (string, error) {
	cc := strings.ToUpper(strings.TrimSpace(country))
	if cc == "" {
		return DefaultCountry, nil
	}
	if !assigned[cc] {
		return "", apperr.Invalid("invalid country", apperr.Field("country", "invalid_country",
			"ISO 3166-1 alpha-2 country code, e.g. BD, AU, US"))
	}
	return cc, nil
}
