package payments

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/countrypack"
	"github.com/patihash/sola/core/internal/platform/settings"
)

// Settings are the payments module settings (tenant layer over the global layer over the defaults). The
// providers_enabled list has NO default: left unset (no layer sets it) a workspace has its country pack's
// ProvidersEnabledByDefault enabled (Bangladesh: bKash and Nagad, founders' decision 2026-12-02; elsewhere none —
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
	Bkash BkashCredentials `json:"bkash"`
	Nagad NagadCredentials `json:"nagad"` // added 2026-12-02 (first-class Bangladesh provider)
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
}

// Configured reports whether the platform Stripe account has the keys Flow B needs.
func (s StripePlatform) Configured() bool {
	return strings.TrimSpace(s.SecretKey) != "" && strings.TrimSpace(s.ConnectWebhookSecret) != ""
}

// Setting keys a merchant can never change (the operator sets them in the ops console): URLs sola-core calls or
// sends payers to (SSRF / open redirect, security.md §4, BUG-0190), Sola's own fee, and the platform account.
var (
	operatorOnlyKeys   = []string{"return_base_url", "connect_return_url", "platform_fee_bps"}
	operatorOnlyCreds  = []string{"base_url"}
	globalOnlySections = []string{"stripe"}
)

// enabledProviders is the workspace's effective providers_enabled: the explicit list when a layer sets one, else the
// country pack's ProvidersEnabledByDefault (Bangladesh: bkash, nagad).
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

// knownProviders are the payment providers Flow B can use (every provider some country pack offers).
func knownProviders() []string {
	var out []string
	for _, p := range countrypack.All() {
		for _, n := range p.CheckoutPaymentProviders {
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

func secret(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 4096, "writeOnly": true, "format": "password", "description": desc}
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
				"description": "Payment providers this workspace takes online payments with. Only providers the workspace's country pack offers can be used (Bangladesh: bkash and nagad; elsewhere: stripe). Unset = the country pack's defaults (Bangladesh: bkash and nagad both enabled; elsewhere none until Stripe is connected). A provider also needs its credentials (or simulator mode) to be ready. Cash on delivery needs no provider."},
			"attempt_ttl_minutes": map[string]any{"type": "integer", "minimum": 5, "maximum": 1440,
				"description": "Minutes a shopper has to finish paying before the attempt expires (the hosted page is closed where the provider allows it)."},
			"platform_fee_bps": map[string]any{"type": "integer", "minimum": 0, "maximum": 1000,
				"description": "Sola's application fee on Stripe Connect direct charges, in basis points (100 = 1 %). Operator-only. 0 = none."},
			"statement_descriptor": map[string]any{"type": "string", "maxLength": 22, "pattern": descriptorPattern,
				"description": "Short merchant name shown on the hosted payment page (≤ 22 characters, at least one letter; never a card-like number)."},
			"return_base_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 300,
				"description": "Public base URL of sola-core: shoppers return to <base>/public/v1/payments/return/… after the provider page. Operator-only."},
			"connect_return_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s]+$", "maxLength": 500,
				"description": "Where a merchant lands after Stripe Connect onboarding (the console's payments page). Operator-only."},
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
						"description": "The merchant's own Nagad merchant account (check-out API). Nagad is a first-class Bangladesh provider (enabled by default); it is ready once these are complete. Refunds of Nagad payments are made in the Nagad merchant panel and recorded in Sola (no refund API).",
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
				}},
		},
	}
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"attempt_ttl_minutes":  30,
		"platform_fee_bps":     0,
		"statement_descriptor": "",
		"return_base_url":      "http://localhost:8080",
		"connect_return_url":   "http://localhost:5173/payments/providers",
		"credentials":          map[string]any{},
		"stripe":               map[string]any{"mode": "test"},
	}
}

var hasLetter = regexp.MustCompile(`[A-Za-z]`)

// validate checks what JSON Schema cannot express.
func (s Settings) validate() error {
	var fes []apperr.FieldError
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
	platform, err := s.platformStripe(ctx)
	if err != nil {
		return Settings{}, err
	}
	cfg.Stripe = platform
	if cfg.AttemptTTLMinutes <= 0 {
		cfg.AttemptTTLMinutes = 30
	}
	cfg.ReturnBaseURL = strings.TrimRight(strings.TrimSpace(cfg.ReturnBaseURL), "/")
	return cfg, nil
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
	v := SettingsView{ProvidersEnabled: enabledProviders(cfg.ProvidersEnabled, prof.Pack), ProvidersEnabledDefault: cfg.ProvidersEnabled == nil,
		AttemptTTLMinutes: cfg.AttemptTTLMinutes, PlatformFeeBps: cfg.PlatformFeeBps,
		StatementDescriptor: cfg.StatementDescriptor, ReturnBaseURL: cfg.ReturnBaseURL, ConnectReturnURL: cfg.ConnectReturnURL,
		Credentials:  map[string]any{"bkash": bk, "nagad": ng},
		Platform:     PlatformView{StripeConfigured: cfg.Stripe.Configured(), StripeMode: cfg.Stripe.Mode, StripePublishableKey: cfg.Stripe.PublishableKey},
		OperatorOnly: []string{"return_base_url", "connect_return_url", "platform_fee_bps", "credentials.bkash.base_url", "credentials.nagad.base_url", "stripe"},
		Pack: PackProvidersView{Code: prof.Pack.Code, Country: prof.Pack.Country, Providers: prof.Pack.CheckoutPaymentProviders,
			DefaultProvider: prof.Pack.DefaultCheckoutProvider(), Methods: prof.Pack.CheckoutMethods, EnabledByDefault: prof.Pack.ProvidersEnabledByDefault}}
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
	if err := checkMerchantPatch(patch, current); err != nil {
		return SettingsView{}, err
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
	if _, touched := patch["providers_enabled"]; touched {
		prof, err := s.profile(ctx, tenantID)
		if err != nil {
			return SettingsView{}, err
		}
		for _, p := range cfg.ProvidersEnabled {
			if !prof.Pack.OffersProvider(p) {
				return SettingsView{}, providerUnavailable(p, prof.Pack)
			}
		}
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
	if enable && !prof.Pack.OffersProvider(name) {
		return providerUnavailable(name, prof.Pack)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	list := enabledProviders(cfg.ProvidersEnabled, prof.Pack)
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
	return apperr.From(errProviderUnavailable).WithMessage("payment provider %s is not offered in %s (country pack %s offers: %s)",
		name, orDefault(pack.Country, pack.Code), pack.Code, strings.Join(pack.CheckoutPaymentProviders, ", ")).
		WithMeta("provider", name).WithMeta("reason", reasonNotInPack)
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
