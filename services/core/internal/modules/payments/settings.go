package payments

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Settings are the payments module settings (tenant layer over the global layer over the defaults). The
// providers_enabled list has NO default: left unset (no layer sets it) a workspace has its country pack's
// ProvidersEnabledByDefault enabled (Bangladesh: bKash — Nagad collects Owletly's own subscriptions only since
// 2026-12-07; elsewhere none —
// Stripe is enabled on Connect onboarding); once the merchant enables or disables a provider the list is explicit.
// The `stripe` block is what is NOT a credential of the Lumetrix Stripe account (the Stripe Connect platform for Flow
// B): the endpoint override, API version and Connect client id. It is read from the GLOBAL layer only and can never be
// written by a merchant; the account's keys come from the server environment alone (OWLETLY_STRIPE_*, D-1676).
type Settings struct {
	ProvidersEnabled    []string       `json:"providers_enabled"`
	AttemptTTLMinutes   int            `json:"attempt_ttl_minutes"`
	PlatformFeeBps      int64          `json:"platform_fee_bps"`
	StatementDescriptor string         `json:"statement_descriptor"`
	ReturnBaseURL       string         `json:"return_base_url"`
	ConnectReturnURL    string         `json:"connect_return_url"`
	Credentials         Credentials    `json:"credentials"`
	Stripe              StripePlatform `json:"stripe"`
}

// Credentials are the merchant's own provider credentials (Flow B: the merchant is the merchant of record).
type Credentials struct {
	Bkash      BkashCredentials      `json:"bkash"`
	Nagad      NagadCredentials      `json:"nagad"`      // added 2026-12-02 (first-class Bangladesh provider)
	SSLCommerz SSLCommerzCredentials `json:"sslcommerz"` // added 2026-12-03 (Bangladesh card contingency, dormant)
}

// SSLCommerz channel choices (credentials.sslcommerz.channels): which channels the hosted page shows.
const (
	// ChannelsAuto (default): cards only while Owletly's direct bKash can take payments for the workspace; every channel
	// the merchant's store has (cards and wallets) once bKash is off — the contingency keeps wallets reachable through
	// SSLCommerz's own wallet relationships (D-585). Nagad never counts: it is not a shopper rail (D-1120).
	ChannelsAuto  = "auto"
	ChannelsCards = "cards" // Visa, Mastercard and Amex only
	ChannelsAll   = "all"   // every channel the merchant's store has enabled at SSLCommerz
)

// SSLCommerzCredentials are the merchant's own SSLCommerz store (the payment adapter "sslcommerz": the Bangladesh
// card contingency of D-585 / D-586, offered only while payments.bd_card_contingency is on). The merchant signs its
// own Merchant Enrollment Form with SSLCommerz; Owletly only operates the integration with these credentials.
type SSLCommerzCredentials struct {
	StoreID     string `json:"store_id"`
	StorePasswd string `json:"store_passwd"` // secret
	Channels    string `json:"channels"`     // ChannelsAuto (default) | ChannelsCards | ChannelsAll
	BaseURL     string `json:"base_url"`     // operator-only (SSRF, BUG-0190)
	Mode        string `json:"mode"`         // test (sandbox, default) | live (gated by payments.live_mode)
}

// Complete reports whether the store credentials are present.
func (c SSLCommerzCredentials) Complete() bool {
	return strings.TrimSpace(c.StoreID) != "" && strings.TrimSpace(c.StorePasswd) != ""
}

// NagadCredentials are the merchant's Nagad check-out credentials (the payment adapter "nagad": a first-class
// Bangladesh provider since the founders' decision of 2026-12-02, enabled by default, ready once these are complete).
type NagadCredentials struct {
	MerchantID         string `json:"merchant_id"`
	MerchantNumber     string `json:"merchant_number"`
	MerchantPrivateKey string `json:"merchant_private_key"` // secret (PKCS#8, PEM or base64)
	PGPublicKey        string `json:"pg_public_key"`
	BaseURL            string `json:"base_url"` // operator-only (SSRF, BUG-0190)
	Mode               string `json:"mode"`     // test (sandbox, default) | live (gated by payments.live_mode)
}

// Complete reports whether every credential Nagad needs is present.
func (c NagadCredentials) Complete() bool {
	return strings.TrimSpace(c.MerchantID) != "" && strings.TrimSpace(c.MerchantNumber) != "" &&
		strings.TrimSpace(c.MerchantPrivateKey) != "" && strings.TrimSpace(c.PGPublicKey) != ""
}

// BkashCredentials are the merchant's bKash tokenized-checkout credentials.
type BkashCredentials struct {
	AppKey    string `json:"app_key"`
	AppSecret string `json:"app_secret"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	BaseURL   string `json:"base_url"` // operator-only (SSRF, BUG-0190)
	Mode      string `json:"mode"`     // test (sandbox, default) | live (gated by payments.live_mode)
	// APIVersion is the bKash API the adapter speaks (BUG-0501): payment.BkashAPIV1 (v1.2.0-beta, "" = the default) or
	// payment.BkashAPIV2 (Auth & Capture, Void, Refund Status; written from bKash's public documentation and not yet run
	// against bKash's v2 sandbox, kb/runbooks/accounts-and-secrets.md). Operator-only: a platform setting (global layer
	// for every workspace, or a tenant override the operator sets that the merchant cannot drop: operatorPinnedCreds),
	// never the merchant's choice. It is the API of NEW payments: an attempt is always operated through the API it was
	// made on (Attempt.providerAPI, clientForAttempt).
	APIVersion string `json:"api_version"`
	// IPNTopicARN is the AWS SNS topic bKash publishes the merchant wallet's Instant Payment Notification to (bKash
	// gives it when it sets the IPN up). Only messages signed by SNS for this topic are accepted at the workspace's IPN
	// listener (hooks.go bkashIPNHook); "" = every IPN is refused. Not a secret.
	IPNTopicARN string `json:"ipn_topic_arn"`
}

// bkashAPIVersion is the effective bKash API (the default when unset).
func (c BkashCredentials) bkashAPIVersion() string {
	if v := strings.TrimSpace(c.APIVersion); v != "" {
		return v
	}
	return payment.BkashAPIV1
}

// Complete reports whether every credential bKash needs is present.
func (c BkashCredentials) Complete() bool {
	return strings.TrimSpace(c.AppKey) != "" && strings.TrimSpace(c.AppSecret) != "" &&
		strings.TrimSpace(c.Username) != "" && strings.TrimSpace(c.Password) != ""
}

// StripePlatform is the Lumetrix Stripe account as payments uses it: the keys from the server environment
// (OWLETLY_STRIPE_SECRET_KEY, _PUBLISHABLE_KEY, _CONNECT_WEBHOOK_SECRET; D-1676, read once into the integrations hub,
// never a setting, never stored: json "-") and the non-credential settings of the global layer.
type StripePlatform struct {
	SecretKey            string `json:"-"`
	PublishableKey       string `json:"-"`
	ConnectWebhookSecret string `json:"-"`
	Mode                 string `json:"-"` // follows the key: live for sk_live_ / rk_live_, else test (live still gated by payments.live_mode)
	APIVersion           string `json:"api_version"`
	BaseURL              string `json:"base_url"` // endpoint override (tests, Stripe mock); operator-only
	// ConnectClientID is the platform's Connect OAuth client id (ca_…): merchants link their existing Stripe account
	// with it (C-15 option 2, connect_link.go). Not a secret. Added 2026-12-07.
	ConnectClientID string `json:"connect_client_id"`
}

// Configured reports whether the platform Stripe account has the keys Flow B needs: the secret key (accounts, Checkout
// Sessions, refunds) and the Connect endpoint's webhook secret (without it no event of a connected account can be
// verified, so a payment would never be seen to complete). Missing names what is absent.
func (s StripePlatform) Configured() bool { return len(s.Missing()) == 0 }

// Missing lists the Flow B keys the platform Stripe account lacks, by the server environment variable that holds each
// (D-1676: OWLETLY_STRIPE_SECRET_KEY, OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET). Empty when the account is configured.
func (s StripePlatform) Missing() []string {
	var out []string
	if strings.TrimSpace(s.SecretKey) == "" {
		out = append(out, "OWLETLY_STRIPE_SECRET_KEY")
	}
	if strings.TrimSpace(s.ConnectWebhookSecret) == "" {
		out = append(out, "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET")
	}
	return out
}

// Setting keys a merchant can never change (the operator sets them in the ops console): URLs owletly-core calls or
// sends payers to (SSRF / open redirect, security.md §4, BUG-0190), the (always zero, D-587) platform fee, and the
// platform account.
var (
	operatorOnlyKeys   = []string{"return_base_url", "connect_return_url", "platform_fee_bps"}
	operatorOnlyCreds  = []string{"base_url", "api_version"} // api_version: bKash's API, a platform setting (BUG-0501)
	globalOnlySections = []string{"stripe"}
	// operatorPinnedCreds are operator-only credentials a merchant cannot even drop from its workspace's layer (null, or
	// null for the whole provider or credentials object): the operator's per-workspace value is a decision about the
	// workspace (bKash's API: a lab override, or a workspace kept on v1.2.0-beta while the platform moves; BUG-0501
	// review), not an override of a default the merchant may fall back to
	operatorPinnedCreds = []string{"api_version"}
)

// enabledProviders is the workspace's effective providers_enabled: the explicit list when a layer sets one, else the
// country pack's ProvidersEnabledByDefault (Bangladesh: bkash).
func enabledProviders(list []string, pack countrypack.Pack) []string {
	if list != nil {
		return slices.Clone(list)
	}
	out := []string{}
	for _, p := range pack.ProvidersEnabledByDefault {
		if pack.OffersProvider(p) {
			out = append(out, p)
		}
	}
	return out
}

// merchantEnabled is the merchant's own enablement: its stored list, or while unset the defaults of its pack with the
// contingency applied and WITHOUT an operator override (BUG-0481). An override changes what is offered, never what
// the merchant chose, so every write of providers_enabled starts from this list and clearing the override restores it.
func (s *service) merchantEnabled(ctx context.Context, tenantID uuid.UUID, list []string, pack countrypack.Pack) []string {
	return enabledProviders(list, s.contingencyPack(ctx, tenantID, pack))
}

// knownProviders are the payment providers Flow B can use (every provider some country pack offers, regularly or
// under a contingency).
func knownProviders() []string {
	var out []string
	for _, p := range countrypack.All() {
		for _, n := range append(slices.Clone(p.CheckoutPaymentProviders), p.CheckoutPaymentProvidersGated...) {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

func anyList(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// maxSecretLen is the longest provider secret a merchant may store (a 4096-bit RSA private key in PEM is about 3,300
// characters). The schema limit is the sealed form's (vault.SealedLen): the plaintext limit is checked before the
// value is sealed (sealLayer), so a valid key is never refused because sealing made it longer (2026-12-05 review).
const maxSecretLen = 4096

func secret(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": vault.SealedLen(maxSecretLen), "writeOnly": true, "format": "password",
		"description": desc + fmt.Sprintf(" (at most %d characters; stored sealed)", maxSecretLen)}
}

func str(maxLen int, desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": maxLen, "description": desc}
}

// descriptorPattern allows at most 12 digits, so a card number (13–19 digits) can never be stored as a
// descriptor (ADR-0021 Confirmation: settings schemas reject card-like values).
const descriptorPattern = `^[^0-9<>'"*\\]*(?:[0-9][^0-9<>'"*\\]*){0,12}$`

func settingsSchema() map[string]any {
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"providers_enabled": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 8,
				"items":       map[string]any{"type": "string", "enum": anyList(knownProviders())},
				"description": "Payment providers this workspace takes online payments with. Only providers the workspace's country pack offers can be used (Bangladesh: bkash, plus sslcommerz for cards only while the operator's card contingency switch payments.bd_card_contingency is on; elsewhere: stripe). Unset = the country pack's defaults (Bangladesh: bkash; elsewhere none until Stripe is connected). A provider also needs its credentials (or simulator mode) to be ready. Cash on delivery needs no provider. Nagad is not offered to shoppers: it collects Owletly's own subscriptions only."},
			"attempt_ttl_minutes": map[string]any{"type": "integer", "minimum": 5, "maximum": 1440,
				"description": "Minutes a shopper has to finish paying before the attempt expires (the hosted page is closed where the provider allows it)."},
			"platform_fee_bps": map[string]any{"type": "integer", "minimum": 0, "maximum": 0,
				"description": PlatformFeeRule},
			"statement_descriptor": map[string]any{"type": "string", "maxLength": 22, "pattern": descriptorPattern,
				"description": "Short merchant name shown on the hosted payment page (≤ 22 characters, at least one letter; never a card-like number)."},
			"return_base_url": map[string]any{"type": "string", "pattern": "^(|https?://[^\\s]+)$", "maxLength": 300,
				"description": "Public base URL of owletly-core: shoppers return to <base>/public/v1/payments/return/… after the provider page (also the Stripe OAuth redirect and the SSLCommerz IPN). Empty = the deployment's public API origin (OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL; localhost in development). Operator-only."},
			"connect_return_url": map[string]any{"type": "string", "pattern": "^(|https?://[^\\s]+)$", "maxLength": 500,
				"description": "Where a merchant lands after Stripe Connect onboarding (the console's payments page). Empty = <console>/payments/providers, the console being app.<domain> of OWLETLY_PUBLIC_BASE_URL (localhost:5173 in development). Operator-only."},
			"credentials": map[string]any{"type": "object", "additionalProperties": false,
				"description": "The merchant's own provider credentials (write-only; masked in every response).",
				"properties": map[string]any{
					"bkash": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
						"app_key":    secret("bKash tokenized checkout app key"),
						"app_secret": secret("bKash tokenized checkout app secret"),
						"username":   str(200, "bKash merchant API username"),
						"password":   secret("bKash merchant API password"),
						"base_url": map[string]any{"type": "string", "pattern": "^https://[^\\s]+$", "maxLength": 300,
							"description": "bKash endpoint override (operator-only; default: sandbox in test mode, production in live mode)."},
						"mode": map[string]any{"type": "string", "enum": []any{"test", "live"},
							"description": "test = bKash sandbox (default). live = real money: refused unless the payments.live_mode flag is on (ADR-0021 gate)."},
						"api_version": map[string]any{"type": "string", "enum": anyList(append([]string{""}, payment.BkashAPIVersions()...)),
							"description": "bKash tokenized checkout API (operator-only platform setting): v1.2.0-beta (default; empty = it) or v2 (Auth & Capture, Void, Refund Status). v2 was written from bKash's public documentation and has NOT been run against bKash's v2 sandbox yet: keep v1.2.0-beta until the run in kb/runbooks/accounts-and-secrets.md has passed. Set it on the global layer for every workspace, or per workspace. It applies to new payments: each payment keeps the API it was made on."},
						"ipn_topic_arn": map[string]any{"type": "string", "pattern": `^(|arn:aws(-cn)?:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256})$`, "maxLength": 400,
							"description": "AWS SNS topic of the bKash Instant Payment Notification (bKash gives it when it sets the IPN up for the merchant wallet, e.g. arn:aws:sns:ap-southeast-1:…:bpt_01…). Only messages SNS signed for this topic are accepted at the workspace's IPN listener; empty = IPN off (payments are still confirmed by the callback and the reconcile pull)."},
					}},
					"nagad": map[string]any{"type": "object", "additionalProperties": false,
						"description": "NOT USED for new payments: Nagad is not offered to shoppers since 2026-12-07 (it collects Owletly's own subscriptions only). Credentials saved before stay stored so Nagad payments and manual refunds started before can finish.",
						"properties": map[string]any{
							"merchant_id":          str(40, "Nagad merchant id"),
							"merchant_number":      str(20, "Nagad merchant wallet number"),
							"merchant_private_key": secret("Merchant RSA private key (PKCS#8, PEM or base64)"),
							"pg_public_key":        map[string]any{"type": "string", "maxLength": 4096, "description": "Nagad PG public key (X.509, PEM or base64)"},
							"base_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 300,
								"description": "Nagad endpoint override (operator-only; default: sandbox in test mode, production in live mode)."},
							"mode": map[string]any{"type": "string", "enum": []any{"test", "live"},
								"description": "test = Nagad sandbox (default). live = real money: refused unless the payments.live_mode flag is on (ADR-0021 gate)."},
						}},
					"sslcommerz": map[string]any{"type": "object", "additionalProperties": false,
						"description": "The merchant's own SSLCommerz store (Visa / Mastercard for Bangladeshi shoppers). Only while the operator has switched the Bangladesh card contingency on (payments.bd_card_contingency). Shoppers pay the merchant on SSLCommerz's hosted page and SSLCommerz settles to the merchant's own bank account under the merchant's own agreement; Owletly never holds the money and takes no cut.",
						"properties": map[string]any{
							"store_id":     map[string]any{"type": "string", "maxLength": 30, "pattern": "^[A-Za-z0-9_.\\-]*$", "description": "SSLCommerz store id"},
							"store_passwd": map[string]any{"type": "string", "maxLength": 1024, "writeOnly": true, "format": "password", "description": "SSLCommerz store password (write-only; masked in every response; stored sealed; at most 30 characters)"},
							"channels": map[string]any{"type": "string", "enum": []any{ChannelsAuto, ChannelsCards, ChannelsAll},
								"description": "auto (default) = cards only while Owletly's direct bKash can take payments, every channel of the store (cards and wallets) once it is off; cards = Visa / Mastercard / Amex only; all = every channel the store has at SSLCommerz."},
							"base_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 300,
								"description": "SSLCommerz host override (operator-only; default: sandbox.sslcommerz.com in test mode, securepay.sslcommerz.com in live mode; plain http is refused in live mode)."},
							"mode": map[string]any{"type": "string", "enum": []any{"test", "live"},
								"description": "test = SSLCommerz sandbox (default). live = real money: refused unless the payments.live_mode flag is on (ADR-0021 gate; counsel items open)."},
						}},
				}},
			"stripe": map[string]any{"type": "object", "additionalProperties": false,
				"description": "The Lumetrix Stripe account's settings that are not credentials (Stripe Connect platform for Flow B). GLOBAL layer only; never per workspace. The keys themselves (secret key, publishable key, Connect webhook secret) live in the server environment as OWLETLY_STRIPE_* (deploy/prod/.env, D-1676) and the mode follows the key; they are never settings.",
				"properties": map[string]any{
					"api_version":       map[string]any{"type": "string", "pattern": "^(|[0-9]{4}-[0-9]{2}-[0-9]{2}(\\.[a-z]+)?)$", "description": "Stripe-Version override (empty = the adapter's pinned version)"},
					"base_url":          map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 300, "description": "API endpoint override (Stripe mock servers in tests); empty = api.stripe.com"},
					"connect_client_id": map[string]any{"type": "string", "pattern": "^(|ca_[A-Za-z0-9]+)$", "maxLength": 100, "description": "Connect OAuth client id (ca_…, Stripe Dashboard → Connect → Onboarding options → OAuth): merchants link their EXISTING Stripe account with it (C-15). Register the redirect <return_base_url>/public/v1/payments/stripe/oauth there."},
				}},
		},
	}
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"attempt_ttl_minutes":  30,
		"platform_fee_bps":     0,
		"statement_descriptor": "",
		"return_base_url":      "", // derived from the deployment (publicURLs, BUG-0464)
		"connect_return_url":   "",
		"credentials":          map[string]any{},
		"stripe":               map[string]any{},
	}
}

var hasLetter = regexp.MustCompile(`[A-Za-z]`)

// PlatformFeeRule is why platform_fee_bps is capped at 0 (founders' rule D-587, 2026-12-03). The ops console shows it
// as the setting's description; the settings store's JSON Schema (maximum 0) refuses any other value on every write
// path, and validate repeats the rule with this message.
const PlatformFeeRule = "Must be 0 (D-587): Owletly takes no cut of buyer payments. Shoppers pay the business owner's own provider " +
	"account directly; Owletly's only revenue is business owners' subscriptions. Kept for compatibility; no application fee is ever sent."

// validate checks what JSON Schema cannot express.
func (s Settings) validate() error {
	var fes []apperr.FieldError
	if s.PlatformFeeBps != 0 {
		fes = append(fes, apperr.Field("platform_fee_bps", "d587_no_platform_fee", PlatformFeeRule))
	}
	if p := s.Credentials.SSLCommerz.StorePasswd; !isSealed(p) && len(p) > 30 { // the schema allows the sealed form
		fes = append(fes, apperr.Field("credentials.sslcommerz.store_passwd", "too_long", "at most 30 characters"))
	}
	if d := strings.TrimSpace(s.StatementDescriptor); d != "" {
		if len(d) < 5 || !hasLetter.MatchString(d) {
			fes = append(fes, apperr.Field("statement_descriptor", "invalid", "5–22 characters with at least one letter"))
		}
		if containsCardNumber(d) {
			fes = append(fes, apperr.Field("statement_descriptor", "card_data", "must not contain a card-like number"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid payments settings", fes...)
	}
	return nil
}

// settings loads the tenant's effective settings; the stripe block always comes from the global layer.
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	s.openCredentials(tenantID, &cfg)
	platform, err := s.platformStripe(ctx)
	if err != nil {
		return Settings{}, err
	}
	cfg.Stripe = platform
	if cfg.AttemptTTLMinutes <= 0 {
		cfg.AttemptTTLMinutes = 30
	}
	cfg.ReturnBaseURL, cfg.ConnectReturnURL = s.publicURLs(cfg.ReturnBaseURL, cfg.ConnectReturnURL)
	return cfg, nil
}

// publicURLs resolves the operator-only URLs: an operator's value wins; unset, they come from the deployment
// (BUG-0464: the localhost defaults sent shoppers and merchants of a production deployment to a dev port). Shoppers
// return to owletly-core's public API origin (config APIBaseURL: OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL
// in prod, localhost:<port> in dev and test); merchants land on the console's payments page (config ConsoleBaseURL).
func (s *service) publicURLs(returnBase, connectReturn string) (string, string) {
	returnBase = strings.TrimRight(strings.TrimSpace(returnBase), "/")
	if returnBase == "" {
		returnBase = strings.TrimRight(s.d.Config.APIBaseURL(), "/")
	}
	if connectReturn = strings.TrimSpace(connectReturn); connectReturn == "" {
		connectReturn = s.d.Config.ConsoleBaseURL() + "/payments/providers"
	}
	return returnBase, connectReturn
}

// unreachableURLs names the resolved operator-only URLs that point at this machine on a production deployment
// (config UnreachableURL): an operator's value left from development, which would send shoppers and merchants to a dev
// port (BUG-0464). Health reports them.
func (s *service) unreachableURLs(cfg Settings) []string {
	out := []string{}
	for _, u := range [][2]string{{"return_base_url", cfg.ReturnBaseURL}, {"connect_return_url", cfg.ConnectReturnURL}} {
		if s.d.Config.UnreachableURL(u[1]) {
			out = append(out, u[0])
		}
	}
	return out
}

// platformStripe reads the platform Stripe account: its non-credential settings from defaults ⊕ GLOBAL only (a tenant
// override of the platform account is ignored by design) and its keys from the server environment through the
// integrations hub (the one source since D-1676; a stored key was cleared by migration 0012).
func (s *service) platformStripe(ctx context.Context) (StripePlatform, error) {
	var g struct {
		Stripe StripePlatform `json:"stripe"`
	}
	if err := s.d.Settings.Decode(ctx, uuid.Nil, ModuleID, &g); err != nil {
		return StripePlatform{}, err
	}
	var pc config.PlatformCredentials
	if s.d.Integr != nil {
		pc = s.d.Integr.Platform()
	}
	applyPlatformStripe(&g.Stripe, pc)
	return g.Stripe, nil
}

// applyPlatformStripe fills the Lumetrix Stripe account's keys from the server environment (OWLETLY_STRIPE_SECRET_KEY,
// _PUBLISHABLE_KEY, _CONNECT_WEBHOOK_SECRET; D-1676, read once into the integrations hub). The mode follows the key
// (sk_live_ → live, else test), so no stored value can disagree with the key in use; the live gate (payments.live_mode)
// still applies. OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET is optional in the environment (billing's Flow A needs no
// Connect endpoint): with the secret key alone Flow B stays unavailable, and Missing / health name the variable to set.
// Nothing configured leaves the keys empty: the simulator in simulator mode, platform_not_configured in live mode.
func applyPlatformStripe(p *StripePlatform, pc config.PlatformCredentials) {
	p.SecretKey, p.PublishableKey, p.ConnectWebhookSecret, p.Mode = "", "", "", "test"
	if !pc.Configured(config.ProviderStripe) {
		return
	}
	p.SecretKey, p.PublishableKey, p.ConnectWebhookSecret, p.Mode = pc.Stripe.SecretKey, pc.Stripe.PublishableKey, pc.Stripe.ConnectWebhookSecret, pc.Stripe.Mode()
}

// --- tenant settings view and writes ---------------------------------------------------------------------------

// SettingsView is what a merchant sees: secrets masked, the platform account reduced to presence.
type SettingsView struct {
	// ProvidersEnabled is the merchant's own choice: the stored list, or the pack's defaults while unset. An operator
	// override does not change it (a withheld provider listed here is not usable until the override goes; BUG-0481),
	// so a settings form round trip never writes the override into it.
	ProvidersEnabled []string `json:"providers_enabled"`
	// ProvidersEnabledDefault: no layer sets providers_enabled, so the country pack's defaults apply (2026-12-02).
	ProvidersEnabledDefault bool              `json:"providers_enabled_default"`
	AttemptTTLMinutes       int               `json:"attempt_ttl_minutes"`
	PlatformFeeBps          int64             `json:"platform_fee_bps"`
	StatementDescriptor     string            `json:"statement_descriptor"`
	ReturnBaseURL           string            `json:"return_base_url"`
	ConnectReturnURL        string            `json:"connect_return_url"`
	Credentials             map[string]any    `json:"credentials"`
	Platform                PlatformView      `json:"platform"`
	OperatorOnly            []string          `json:"operator_only"`
	Pack                    PackProvidersView `json:"pack"` // after the operator's override, when one is in force
	// Override is the operator's provider override of this workspace (inactive: none, the pack decides). Added
	// 2026-12-18 (BUG-0481).
	Override ProviderOverrideView `json:"override"`
}

// PlatformView says whether the team's platform Stripe account is configured (never its keys).
type PlatformView struct {
	StripeConfigured     bool   `json:"stripe_configured"`
	StripeMode           string `json:"stripe_mode"`
	StripePublishableKey string `json:"stripe_publishable_key,omitempty"`
	// StripeMissing names the server environment variables the platform Stripe account still lacks (D-1676), so an
	// operator reading a workspace's view sees why Connect onboarding is not available; empty when configured.
	StripeMissing []string `json:"stripe_missing,omitempty"`
}

// PackProvidersView is the tenant's country pack as far as payments is concerned.
type PackProvidersView struct {
	Code            string   `json:"code"`
	Country         string   `json:"country"`
	Providers       []string `json:"providers"`
	DefaultProvider string   `json:"default_provider"`
	Methods         []string `json:"methods"`
	// EnabledByDefault are the providers enabled while providers_enabled is unset (2026-12-02).
	EnabledByDefault []string `json:"enabled_by_default"`
	// Gated are the pack's contingency providers (Bangladesh: sslcommerz) and Contingency whether the operator switch
	// payments.bd_card_contingency has them offered now (then they are also in Providers). Added 2026-12-03.
	Gated       []string `json:"gated"`
	Contingency bool     `json:"contingency"`
}

// maskSecret hides a secret; only long secrets (≥ 16 characters) keep their last 4 as a hint.
func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	r := []rune(v)
	if len(r) < 16 {
		return strings.Repeat("•", 8)
	}
	return strings.Repeat("•", 8) + string(r[len(r)-4:])
}

func (s *service) settingsView(ctx context.Context, tenantID uuid.UUID) (SettingsView, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return SettingsView{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return SettingsView{}, err
	}
	b := cfg.Credentials.Bkash
	bk := map[string]any{"app_key": maskSecret(b.AppKey), "app_secret": maskSecret(b.AppSecret), "username": b.Username,
		"password": maskSecret(b.Password), "base_url": b.BaseURL, "mode": orDefault(b.Mode, "test"), "complete": b.Complete(),
		// BUG-0501: the bKash API in use (a platform setting) and whether it has been run against bKash's sandbox; the IPN
		// topic and the listener URL to give bKash when it sets the IPN up
		"api_version": b.bkashAPIVersion(), "api_validated": payment.BkashAPIValidated(b.bkashAPIVersion()),
		"ipn_topic_arn": b.IPNTopicARN, "ipn_url": bkashIPNURL(cfg.ReturnBaseURL, tenantID),
		// whether bKash's subscription confirmation came and was confirmed (ipn.go ipnState; review of BUG-0501)
		"ipn_subscription": s.ipnState(ctx, tenantID, b.IPNTopicARN)}
	n := cfg.Credentials.Nagad
	ng := map[string]any{"merchant_id": n.MerchantID, "merchant_number": n.MerchantNumber, "merchant_private_key": maskSecret(n.MerchantPrivateKey),
		"pg_public_key": maskSecret(n.PGPublicKey), "base_url": n.BaseURL, "mode": orDefault(n.Mode, "test"), "complete": n.Complete()}
	creds := map[string]any{"bkash": bk, "nagad": ng}
	base := s.contingencyPack(ctx, tenantID, prof.Pack)
	ov, overridden, err := s.storedOverride(ctx, tenantID)
	if err != nil {
		return SettingsView{}, err
	}
	pack := base
	if overridden {
		pack = base.WithProviderOverride(ov.Providers)
	}
	if pack.OffersProvider(countrypack.ProviderSSLCommerz) || pack.GatesProvider(countrypack.ProviderSSLCommerz) {
		sc := cfg.Credentials.SSLCommerz
		creds["sslcommerz"] = map[string]any{"store_id": sc.StoreID, "store_passwd": maskSecret(sc.StorePasswd), "channels": orDefault(sc.Channels, ChannelsAuto),
			"base_url": sc.BaseURL, "mode": orDefault(sc.Mode, "test"), "complete": sc.Complete(), "available": pack.OffersProvider(countrypack.ProviderSSLCommerz)}
	}
	v := SettingsView{ProvidersEnabled: enabledProviders(cfg.ProvidersEnabled, base), ProvidersEnabledDefault: cfg.ProvidersEnabled == nil,
		AttemptTTLMinutes: cfg.AttemptTTLMinutes, PlatformFeeBps: cfg.PlatformFeeBps,
		StatementDescriptor: cfg.StatementDescriptor, ReturnBaseURL: cfg.ReturnBaseURL, ConnectReturnURL: cfg.ConnectReturnURL,
		Credentials: creds,
		Platform:    PlatformView{StripeConfigured: cfg.Stripe.Configured(), StripeMode: cfg.Stripe.Mode, StripePublishableKey: cfg.Stripe.PublishableKey, StripeMissing: cfg.Stripe.Missing()},
		OperatorOnly: []string{"return_base_url", "connect_return_url", "platform_fee_bps", "credentials.bkash.base_url", "credentials.bkash.api_version",
			"credentials.nagad.base_url", "credentials.sslcommerz.base_url", "stripe"},
		Pack: PackProvidersView{Code: pack.Code, Country: pack.Country, Providers: pack.CheckoutPaymentProviders,
			DefaultProvider: pack.DefaultCheckoutProvider(), Methods: pack.CheckoutMethods, EnabledByDefault: pack.ProvidersEnabledByDefault,
			Gated: pack.CheckoutPaymentProvidersGated, Contingency: pack.CheckoutContingency},
		Override: overrideView(overrideState(base, ov, overridden))}
	return v, nil
}

// checkMerchantPatch rejects merchant writes of operator-only and global-only keys. Sending the current value
// back unchanged (a settings form round-trip) and null (drop a tenant override) are allowed for operator-only
// keys; the platform account can never be written per workspace.
func checkMerchantPatch(patch, current map[string]any) error {
	deny := func(key string) error {
		return apperr.Forbidden("setting_operator_only", key+" can only be changed by the platform operator")
	}
	same := func(a, b any) bool { // never compare arbitrary JSON with == (maps panic)
		switch av := a.(type) {
		case string:
			bv, ok := b.(string)
			return ok && av == bv
		case float64:
			switch bv := b.(type) {
			case float64:
				return av == bv
			case int:
				return av == float64(bv)
			case int64:
				return av == float64(bv)
			case json.Number:
				f, err := bv.Float64()
				return err == nil && f == av
			}
		}
		return false
	}
	for _, k := range globalOnlySections {
		if _, ok := patch[k]; ok {
			return apperr.Forbidden("setting_global_only", k+" is the platform account and can only be set by the platform operator (global layer)")
		}
	}
	for _, k := range operatorOnlyKeys {
		if v, ok := patch[k]; ok && v != nil && !same(v, current[k]) {
			return deny(k)
		}
	}
	creds, _ := patch["credentials"].(map[string]any)
	curCreds, _ := current["credentials"].(map[string]any)
	for prov, kv := range creds {
		m, _ := kv.(map[string]any)
		curProv, _ := curCreds[prov].(map[string]any)
		for _, k := range operatorOnlyCreds {
			if v, ok := m[k]; ok && v != nil && !same(v, curProv[k]) {
				return deny("credentials." + prov + "." + k)
			}
		}
	}
	return nil
}

// checkPinnedCreds refuses a merchant patch that would remove an operatorPinnedCreds value the operator set on the
// workspace's own layer (BUG-0501 review): checkMerchantPatch lets null through for operator-only keys, and the merge
// then deletes the tenant layer's key, which for bKash's API moved the workspace to whatever the global layer says.
func checkPinnedCreds(patch, layer map[string]any) error {
	raw, ok := patch["credentials"]
	if !ok {
		return nil
	}
	creds, _ := raw.(map[string]any) // nil: the whole credentials object is dropped
	stored, _ := layer["credentials"].(map[string]any)
	for prov, sv := range stored {
		cur, _ := sv.(map[string]any)
		for _, k := range operatorPinnedCreds {
			if v, has := cur[k]; !has || v == nil || v == "" {
				continue
			}
			drop := raw == nil
			if pv, inPatch := creds[prov]; inPatch {
				m, isMap := pv.(map[string]any)
				x, named := m[k]
				drop = pv == nil || (isMap && named && x == nil)
			}
			if drop {
				return apperr.Forbidden("setting_operator_only", "credentials."+prov+"."+k+" can only be changed by the platform operator")
			}
		}
	}
	return nil
}

// UpdateSettings merges a merchant's partial update into the tenant layer (masked secrets sent back keep the
// stored value; null removes a tenant override), validated against the schema, the rules above and the
// tenant's country pack.
func (s *service) UpdateSettings(ctx context.Context, tenantID uuid.UUID, patch map[string]any, actor string) (SettingsView, error) {
	if patch == nil {
		return SettingsView{}, apperr.Invalid("settings must be a JSON object")
	}
	if containsCardInJSON(patch) {
		return SettingsView{}, apperr.Invalid("invalid payments settings", apperr.Field("settings", "card_data", "settings must not contain card-like numbers"))
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return SettingsView{}, err
	}
	current, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
	if err != nil {
		return SettingsView{}, err
	}
	// the URLs a merchant is shown are the resolved ones (publicURLs): sent back unchanged they are no change, and are
	// not written, so the tenant layer never pins a URL the deployment derives (BUG-0464)
	rb, _ := current["return_base_url"].(string)
	cr, _ := current["connect_return_url"].(string)
	current["return_base_url"], current["connect_return_url"] = s.publicURLs(rb, cr)
	if err := checkMerchantPatch(patch, current); err != nil {
		return SettingsView{}, err
	}
	if err := checkPinnedCreds(patch, layer); err != nil {
		return SettingsView{}, err
	}
	for _, k := range []string{"return_base_url", "connect_return_url"} {
		if patch[k] != nil { // equal to the effective value (checked above); null still removes a tenant override
			delete(patch, k)
		}
	}
	// an operator-only credential sent back unchanged is no change: it is not written, so a form round trip never pins
	// today's effective value (bKash's API from the global layer, say) into the workspace's own layer (BUG-0501 review)
	if creds, ok := patch["credentials"].(map[string]any); ok {
		for _, kv := range creds {
			if m, ok := kv.(map[string]any); ok {
				for _, k := range operatorOnlyCreds {
					if m[k] != nil {
						delete(m, k)
					}
				}
			}
		}
	}
	// masked placeholders keep the stored secret of this layer (or drop the key so the lower layer shows)
	if creds, ok := patch["credentials"].(map[string]any); ok {
		old, _ := layer["credentials"].(map[string]any)
		for prov, kv := range creds {
			m2, ok := kv.(map[string]any)
			if !ok {
				continue
			}
			oldProv, _ := old[prov].(map[string]any)
			for k, v := range m2 {
				if sv, ok := v.(string); ok && strings.HasPrefix(sv, "•") {
					if ov, ok := oldProv[k]; ok {
						m2[k] = ov
					} else {
						delete(m2, k)
					}
				}
			}
		}
	}
	next := settings.DeepMerge(layer, patch)
	// the effective document after the write: defaults ⊕ global ⊕ next
	eff, err := s.d.Settings.Effective(ctx, uuid.Nil, ModuleID)
	if err != nil {
		return SettingsView{}, err
	}
	var cfg Settings
	b, _ := json.Marshal(settings.DeepMerge(eff, next))
	if err := json.Unmarshal(b, &cfg); err != nil {
		return SettingsView{}, apperr.Invalid("invalid settings: " + err.Error())
	}
	if err := cfg.validate(); err != nil {
		return SettingsView{}, err
	}
	_, touchedList := patch["providers_enabled"]
	setsStore := writesCredentials(patch, s.openedCopy(tenantID, layer), countrypack.ProviderSSLCommerz)
	if touchedList || setsStore {
		prof, err := s.profile(ctx, tenantID)
		if err != nil {
			return SettingsView{}, err
		}
		pack, err := s.effectivePack(ctx, tenantID, prof.Pack)
		if err != nil {
			return SettingsView{}, err
		}
		if touchedList {
			// a provider the merchant has enabled already (its stored list, or the pack's defaults while unset:
			// merchantEnabled, which the settings view shows) may stay (a form round trip) while its contingency is off
			// or an operator override withholds it (BUG-0481): it is not usable then, and is again once the switch or
			// override changes
			var stored []string
			if l, ok := current["providers_enabled"].([]any); ok {
				stored = make([]string, 0, len(l))
				for _, v := range l {
					if n, ok := v.(string); ok {
						stored = append(stored, n)
					}
				}
			}
			had := s.merchantEnabled(ctx, tenantID, stored, prof.Pack)
			for _, p := range cfg.ProvidersEnabled {
				if !pack.OffersProvider(p) && !((pack.GatesProvider(p) || pack.WithholdsProvider(p)) && slices.Contains(had, p)) {
					return SettingsView{}, providerUnavailable(p, pack)
				}
			}
		}
		// a dormant contingency provider cannot be set up before the operator switches the contingency on (clearing
		// its credentials stays possible)
		if setsStore && !pack.OffersProvider(countrypack.ProviderSSLCommerz) {
			return SettingsView{}, providerUnavailable(countrypack.ProviderSSLCommerz, pack)
		}
	}
	// secrets are stored sealed (the write-only API is unchanged)
	if _, err := sealLayer(s.d.Vault, tenantID, next); err != nil {
		return SettingsView{}, err
	}
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, actor); err != nil {
		return SettingsView{}, err
	}
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, "payments.settings.updated", "payments.settings", tenantID.String(), nil,
		map[string]any{"keys": keys})); err != nil {
		return SettingsView{}, err
	}
	if err := s.syncLocalAccounts(ctx, tenantID); err != nil {
		s.d.Log.Warn("payments: provider account sync after settings change failed", "tenant_id", tenantID, "code", apperr.From(err).Code)
	}
	s.confirmHeldIPN(ctx, tenantID) // a bKash IPN confirmation that came before its topic was saved (ipn.go)
	return s.settingsView(ctx, tenantID)
}

// SetProviderEnabled enables or disables one provider for the tenant (tenant layer providers_enabled),
// validated against the country pack. It starts from the effective list (the pack's defaults while unset), so
// disabling Nagad in Bangladesh leaves bKash enabled; a call that changes nothing writes nothing.
func (s *service) SetProviderEnabled(ctx context.Context, tenantID uuid.UUID, name string, enable bool, actor string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(knownProviders(), name) {
		return apperr.NotFound("payment provider", name)
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return err
	}
	pack, err := s.effectivePack(ctx, tenantID, prof.Pack)
	if err != nil {
		return err
	}
	if enable && !pack.OffersProvider(name) { // also a provider withheld by an operator override (operator_override)
		return providerUnavailable(name, pack)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	// the merchant's own choice starts from the pack WITHOUT the operator override (merchantEnabled): from the narrowed
	// pack, an enable under an override would write its defaults without the withheld provider, and clearing the
	// override would not give that provider back (BUG-0481)
	list := s.merchantEnabled(ctx, tenantID, cfg.ProvidersEnabled, prof.Pack)
	has := slices.Contains(list, name)
	switch {
	case enable && !has:
		list = append(list, name)
	case !enable && has:
		list = slices.DeleteFunc(list, func(p string) bool { return p == name })
	default:
		return s.syncLocalAccounts(ctx, tenantID) // nothing to change
	}
	slices.Sort(list)
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	layer["providers_enabled"] = anyList(list)
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, layer, actor); err != nil {
		return err
	}
	verb := "payments.provider.enabled"
	if !enable {
		verb = "payments.provider.disabled"
	}
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, verb, "payments.provider", name, nil,
		map[string]any{"provider": name, "providers_enabled": list})); err != nil {
		return err
	}
	return s.syncLocalAccounts(ctx, tenantID)
}

func providerUnavailable(name string, pack countrypack.Pack) error {
	if pack.WithholdsProvider(name) { // BUG-0481
		return apperr.From(errProviderUnavailable).WithMessage("payment provider %s is not offered to this workspace: Owletly's operations team has limited its payment providers (see Payments → Providers)",
			name).WithMeta("provider", name).WithMeta("reason", reasonOverride)
	}
	if pack.GatesProvider(name) && !pack.OffersProvider(name) {
		return apperr.From(errProviderUnavailable).WithMessage("payment provider %s is part of the %s card contingency, which the platform operator has not switched on",
			name, orDefault(pack.Country, pack.Code)).WithMeta("provider", name).WithMeta("reason", reasonContingency)
	}
	return apperr.From(errProviderUnavailable).WithMessage("payment provider %s is not offered in %s (country pack %s offers: %s)",
		name, orDefault(pack.Country, pack.Code), pack.Code, strings.Join(pack.CheckoutPaymentProviders, ", ")).
		WithMeta("provider", name).WithMeta("reason", reasonNotInPack)
}

// storeCredentialKeys are the credential keys that connect a merchant's store (the rest — mode, channels — only tune
// it): a patch writing one of them sets the provider up.
var storeCredentialKeys = map[string][]string{countrypack.ProviderSSLCommerz: {"store_id", "store_passwd"}}

// writesCredentials reports whether a settings patch sets (not only clears or round-trips) store credentials of
// provider: a non-empty value that is neither a masked placeholder nor the value the workspace already stores.
func writesCredentials(patch, stored map[string]any, provider string) bool {
	creds, _ := patch["credentials"].(map[string]any)
	m, ok := creds[provider].(map[string]any)
	if !ok {
		return false
	}
	oldCreds, _ := stored["credentials"].(map[string]any)
	old, _ := oldCreds[provider].(map[string]any)
	for _, k := range storeCredentialKeys[provider] {
		v, ok := m[k].(string)
		if !ok || strings.TrimSpace(v) == "" || strings.HasPrefix(v, "•") || isSealed(v) { // sealed = the stored value, restored
			continue
		}
		if ov, ok := old[k].(string); ok && ov == v {
			continue
		}
		return true
	}
	return false
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
