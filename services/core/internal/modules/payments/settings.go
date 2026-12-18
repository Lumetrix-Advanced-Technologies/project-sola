package payments

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Settings are the payments module settings (tenant layer over the global layer over the defaults). The
// providers_enabled list has NO default: left unset (no layer sets it) a workspace has its country pack's
// ProvidersEnabledByDefault enabled (Bangladesh: bKash — Nagad collects Owletly's own subscriptions only since
// 2026-12-07; elsewhere none —
// Stripe is enabled on Connect onboarding); once the merchant enables or disables a provider the list is explicit.
// The `stripe` block is the team's PLATFORM Stripe account (held by Lumetrix; Stripe Connect platform for Flow B):
// it is read from the GLOBAL layer only and can never be written by a merchant.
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
	// ChannelsAuto (default): cards only while Owletly's direct bKash or Nagad can take payments for the workspace;
	// every channel the merchant's store has (cards and wallets) once both direct wallets are off — the contingency
	// keeps wallets reachable through SSLCommerz's own wallet relationships (D-585).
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
}

// Complete reports whether every credential bKash needs is present.
func (c BkashCredentials) Complete() bool {
	return strings.TrimSpace(c.AppKey) != "" && strings.TrimSpace(c.AppSecret) != "" &&
		strings.TrimSpace(c.Username) != "" && strings.TrimSpace(c.Password) != ""
}

// StripePlatform is the team's platform Stripe account (global layer only).
type StripePlatform struct {
	SecretKey            string `json:"secret_key"`
	PublishableKey       string `json:"publishable_key"`
	ConnectWebhookSecret string `json:"connect_webhook_secret"`
	APIVersion           string `json:"api_version"`
	Mode                 string `json:"mode"`     // test | live (live refused unless flag payments.live_mode)
	BaseURL              string `json:"base_url"` // endpoint override (tests, Stripe mock); operator-only
	// ConnectClientID is the platform's Connect OAuth client id (ca_…): merchants link their existing Stripe account
	// with it (C-15 option 2, connect_link.go). Not a secret. Added 2026-12-07.
	ConnectClientID string `json:"connect_client_id"`
}

// Configured reports whether the platform Stripe account has the keys Flow B needs.
func (s StripePlatform) Configured() bool {
	return strings.TrimSpace(s.SecretKey) != "" && strings.TrimSpace(s.ConnectWebhookSecret) != ""
}

// Setting keys a merchant can never change (the operator sets them in the ops console): URLs owletly-core calls or
// sends payers to (SSRF / open redirect, security.md §4, BUG-0190), the (always zero, D-587) platform fee, and the
// platform account.
var (
	operatorOnlyKeys   = []string{"return_base_url", "connect_return_url", "platform_fee_bps"}
	operatorOnlyCreds  = []string{"base_url"}
	globalOnlySections = []string{"stripe"}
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
				"description": "The team's platform Stripe account (Stripe Connect platform for Flow B). GLOBAL layer only; never per workspace.",
				"properties": map[string]any{
					"secret_key":             secret("Platform secret or restricted key (sk_test_… / rk_test_…; live keys need the payments.live_mode flag)"),
					"publishable_key":        map[string]any{"type": "string", "pattern": "^(|pk_(test|live)_[A-Za-z0-9]+)$", "maxLength": 300, "description": "Platform publishable key (pk_…)"},
					"connect_webhook_secret": secret("Signing secret (whsec_…) of the Connect webhook endpoint POST /hooks/payments/stripe; comma-separated during rotation"),
					"api_version":            map[string]any{"type": "string", "pattern": "^(|[0-9]{4}-[0-9]{2}-[0-9]{2}(\\.[a-z]+)?)$", "description": "Stripe-Version override (empty = the adapter's pinned version)"},
					"mode":                   map[string]any{"type": "string", "enum": []any{"test", "live"}, "description": "test | live (live refused unless the payments.live_mode flag is on)"},
					"base_url":               map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 300, "description": "API endpoint override (Stripe mock servers in tests); empty = api.stripe.com"},
					"connect_client_id":      map[string]any{"type": "string", "pattern": "^(|ca_[A-Za-z0-9]+)$", "maxLength": 100, "description": "Connect OAuth client id (ca_…, Stripe Dashboard → Connect → Onboarding options → OAuth): merchants link their EXISTING Stripe account with it (C-15). Register the redirect <return_base_url>/public/v1/payments/stripe/oauth there."},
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
		"stripe":               map[string]any{"mode": "test"},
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

// platformStripe reads the platform Stripe account from defaults ⊕ GLOBAL only (a tenant override of the
// platform account is ignored by design).
func (s *service) platformStripe(ctx context.Context) (StripePlatform, error) {
	var g struct {
		Stripe StripePlatform `json:"stripe"`
	}
	if err := s.d.Settings.Decode(ctx, uuid.Nil, ModuleID, &g); err != nil {
		return StripePlatform{}, err
	}
	s.openStripe(&g.Stripe)
	g.Stripe.Mode = strings.ToLower(strings.TrimSpace(g.Stripe.Mode))
	if g.Stripe.Mode == "" {
		g.Stripe.Mode = "test"
	}
	return g.Stripe, nil
}

// --- tenant settings view and writes ---------------------------------------------------------------------------

// SettingsView is what a merchant sees: secrets masked, the platform account reduced to presence.
type SettingsView struct {
	ProvidersEnabled []string `json:"providers_enabled"` // effective (the pack's defaults while unset)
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
	Pack                    PackProvidersView `json:"pack"`
}

// PlatformView says whether the team's platform Stripe account is configured (never its keys).
type PlatformView struct {
	StripeConfigured     bool   `json:"stripe_configured"`
	StripeMode           string `json:"stripe_mode"`
	StripePublishableKey string `json:"stripe_publishable_key,omitempty"`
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
		"password": maskSecret(b.Password), "base_url": b.BaseURL, "mode": orDefault(b.Mode, "test"), "complete": b.Complete()}
	n := cfg.Credentials.Nagad
	ng := map[string]any{"merchant_id": n.MerchantID, "merchant_number": n.MerchantNumber, "merchant_private_key": maskSecret(n.MerchantPrivateKey),
		"pg_public_key": maskSecret(n.PGPublicKey), "base_url": n.BaseURL, "mode": orDefault(n.Mode, "test"), "complete": n.Complete()}
	creds := map[string]any{"bkash": bk, "nagad": ng}
	pack := s.effectivePack(ctx, tenantID, prof.Pack)
	if pack.OffersProvider(countrypack.ProviderSSLCommerz) || pack.GatesProvider(countrypack.ProviderSSLCommerz) {
		sc := cfg.Credentials.SSLCommerz
		creds["sslcommerz"] = map[string]any{"store_id": sc.StoreID, "store_passwd": maskSecret(sc.StorePasswd), "channels": orDefault(sc.Channels, ChannelsAuto),
			"base_url": sc.BaseURL, "mode": orDefault(sc.Mode, "test"), "complete": sc.Complete(), "available": pack.OffersProvider(countrypack.ProviderSSLCommerz)}
	}
	v := SettingsView{ProvidersEnabled: enabledProviders(cfg.ProvidersEnabled, pack), ProvidersEnabledDefault: cfg.ProvidersEnabled == nil,
		AttemptTTLMinutes: cfg.AttemptTTLMinutes, PlatformFeeBps: cfg.PlatformFeeBps,
		StatementDescriptor: cfg.StatementDescriptor, ReturnBaseURL: cfg.ReturnBaseURL, ConnectReturnURL: cfg.ConnectReturnURL,
		Credentials: creds,
		Platform:    PlatformView{StripeConfigured: cfg.Stripe.Configured(), StripeMode: cfg.Stripe.Mode, StripePublishableKey: cfg.Stripe.PublishableKey},
		OperatorOnly: []string{"return_base_url", "connect_return_url", "platform_fee_bps", "credentials.bkash.base_url", "credentials.nagad.base_url",
			"credentials.sslcommerz.base_url", "stripe"},
		Pack: PackProvidersView{Code: pack.Code, Country: pack.Country, Providers: pack.CheckoutPaymentProviders,
			DefaultProvider: pack.DefaultCheckoutProvider(), Methods: pack.CheckoutMethods, EnabledByDefault: pack.ProvidersEnabledByDefault,
			Gated: pack.CheckoutPaymentProvidersGated, Contingency: pack.CheckoutContingency}}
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
	for _, k := range []string{"return_base_url", "connect_return_url"} {
		if patch[k] != nil { // equal to the effective value (checked above); null still removes a tenant override
			delete(patch, k)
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
		pack := s.effectivePack(ctx, tenantID, prof.Pack)
		if touchedList {
			had, _ := current["providers_enabled"].([]any) // a provider already enabled may stay (a form round trip)
			for _, p := range cfg.ProvidersEnabled {
				if !pack.OffersProvider(p) && !(pack.GatesProvider(p) && slices.Contains(had, any(p))) {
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
	pack := s.effectivePack(ctx, tenantID, prof.Pack)
	if enable && !pack.OffersProvider(name) {
		return providerUnavailable(name, pack)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	list := enabledProviders(cfg.ProvidersEnabled, pack)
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
