package pulse

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Settings is the effective pulse configuration of a tenant (manifest defaults ⊕ global ⊕ tenant).
// Money is in minor units (paisa); *_bps / *_bp are basis points (100 = 1 %).
type Settings struct {
	// Cost model (net realised profit).
	CODFeeBPS                     int64             `json:"cod_fee_bps"`                       // courier COD charge, % of cash collected
	GatewayFeeBPS                 int64             `json:"gateway_fee_bps"`                   // wallet fee on prepaid / advance money
	PackagingCostMinor            int64             `json:"packaging_cost_minor"`              // per dispatched parcel
	ShippingCostInsideDhakaMinor  int64             `json:"shipping_cost_inside_dhaka_minor"`  // forward fee assumed when the courier reported none
	ShippingCostOutsideDhakaMinor int64             `json:"shipping_cost_outside_dhaka_minor"` // …
	ReturnShippingRatioBP         int64             `json:"return_shipping_ratio_bp"`          // return fee as % of the forward fee when unreported
	ReportingCurrency             string            `json:"reporting_currency"`                // currency of ad spend in KPIs
	FXRates                       map[string]string `json:"fx_rates"`                          // {"USD": "122.50"}: ৳ per 1 unit, for ad accounts billed in USD
	// Attribution.
	AttributionWindowDays int    `json:"attribution_window_days"`
	AttributionModel      string `json:"attribution_model"` // last_touch | first_touch
	// Ads sync.
	AdsSyncIntervalMinutes int      `json:"ads_sync_interval_minutes"`
	AdsBackfillDays        int      `json:"ads_backfill_days"` // history pulled the first time an account syncs
	AdsLookbackDays        int      `json:"ads_lookback_days"` // days re-read on every sync (Meta restates recent spend)
	AdAccountIDs           []string `json:"ad_account_ids"`
	MetaAdsAccessToken     string   `json:"meta_ads_access_token"`
	// MetaAppSecret is Owletly's Meta app's (OWLETLY_META_APP_SECRET with _APP_ID; D-1676): read from the server
	// environment through the integrations hub, never from a settings layer (json "-"); it signs appsecret_proof.
	MetaAppSecret       string `json:"-"`
	MetaGraphAPIVersion string `json:"meta_graph_api_version"`
	MetaGraphAPIBase    string `json:"meta_graph_api_base"`
	// Alerts.
	AlertMinROAS         float64 `json:"alert_min_roas"`          // 0 disables
	AlertSpendSpikeRatio float64 `json:"alert_spend_spike_ratio"` // 0 disables
	AlertNegativeProfit  bool    `json:"alert_negative_profit"`
	AlertMinSpendMinor   int64   `json:"alert_min_spend_minor"`

	// loc is the zone the workspace's days are counted in (its own, BUG-1043); not a setting: loadSettings reads it
	// from the workspace profile.
	loc *time.Location
}

// Zone is the zone the workspace's business days are counted in (Asia/Dhaka when unknown).
func (c Settings) Zone() *time.Location {
	if c.loc == nil {
		return clock.Dhaka
	}
	return c.loc
}

// Setting keys that hold secrets: write-only in the API, masked in every response. (Owletly's Meta app secret is no
// setting: the settings view reports its presence from the environment, platformMetaSecretKey.)
var secretKeys = []string{"meta_ads_access_token"}

// platformMetaSecretKey names, in the settings view's secrets_set, Owletly's Meta app secret held by the server
// environment (OWLETLY_META_APP_SECRET, D-1676), so the console can say whether appsecret_proof is signed.
const platformMetaSecretKey = "meta_app_secret"

// DefaultSettings are the manifest defaults (also the zero-config behaviour of a fresh tenant).
func DefaultSettings() map[string]any {
	return map[string]any{
		"cod_fee_bps":                       100,
		"gateway_fee_bps":                   150,
		"packaging_cost_minor":              2000,
		"shipping_cost_inside_dhaka_minor":  6000,
		"shipping_cost_outside_dhaka_minor": 11000,
		"return_shipping_ratio_bp":          5000,
		"reporting_currency":                "BDT",
		"fx_rates":                          map[string]any{},
		"attribution_window_days":           7,
		"attribution_model":                 "last_touch",
		"ads_sync_interval_minutes":         60,
		"ads_backfill_days":                 60,
		"ads_lookback_days":                 3,
		"ad_account_ids":                    []any{},
		"meta_ads_access_token":             "",
		"meta_graph_api_version":            ads.DefaultGraphVersion,
		"meta_graph_api_base":               ads.DefaultGraphBase,
		"alert_min_roas":                    1.0,
		"alert_spend_spike_ratio":           2.5,
		"alert_negative_profit":             true,
		"alert_min_spend_minor":             50000,
	}
}

func intProp(min, max int64, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func secretProp(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 4096, "writeOnly": true, "format": "password", "description": desc}
}

// settingsSchema is the JSON Schema of the settings (draft 2020-12). Defaults satisfy it (module_test.go).
func settingsSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"cod_fee_bps":                       intProp(0, 1000, "Courier cash-on-delivery charge as basis points of the cash collected (100 = 1 %). Used until a courier settlement reports the real fee."),
			"gateway_fee_bps":                   intProp(0, 1000, "Wallet fee (bKash / Nagad) on prepaid and advance-fee money, basis points (150 = 1.5 %)."),
			"packaging_cost_minor":              intProp(0, 10_000_000, "Packaging cost per dispatched parcel, paisa (2000 = ৳20)."),
			"shipping_cost_inside_dhaka_minor":  intProp(0, 10_000_000, "Forward courier fee assumed for parcels inside Dhaka when the courier reported none, paisa."),
			"shipping_cost_outside_dhaka_minor": intProp(0, 10_000_000, "Forward courier fee assumed for parcels outside Dhaka when the courier reported none, paisa."),
			"return_shipping_ratio_bp":          intProp(0, 30000, "Return courier fee as basis points of the forward fee when the courier reported none (5000 = 50 %)."),
			"reporting_currency": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$",
				"description": "Currency of the KPIs. Ad accounts billed in another currency are converted with fx_rates."},
			"fx_rates": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
				"additionalProperties": map[string]any{"type": "string", "pattern": `^[0-9]{1,9}(\.[0-9]{1,8})?$`},
				"description":          `Price of one unit of a foreign currency in the reporting currency, e.g. {"USD": "122.50"}. Required for ad accounts billed in that currency.`},
			"attribution_window_days": intProp(1, 90, "How far before an order an ad touch still earns the order (touch-based attribution; orders that carry an ad reference are always attributed)."),
			"attribution_model": map[string]any{"type": "string", "enum": []any{"last_touch", "first_touch"},
				"description": "Which touch inside the window earns an order that carries no explicit ad reference."},
			"ads_sync_interval_minutes": intProp(5, 1440, "Minutes between two scheduled Meta spend syncs of a workspace (each sync reads every connected ad account)."),
			"ads_backfill_days":         intProp(1, 365, "History pulled the first time an ad account syncs."),
			"ads_lookback_days":         intProp(1, 30, "Days re-read on every sync because Meta restates recent spend."),
			"ad_account_ids": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 20, "items": map[string]any{"type": "string", "pattern": `^[A-Za-z0-9_\-]{3,64}$`},
				"description": "Meta ad accounts to sync (act_123456789). Accounts connected through the API are added here automatically."},
			"meta_ads_access_token":  secretProp("Meta Marketing API access token (system-user token with ads_read), issued under Owletly's Meta app (OWLETLY_META_APP_ID; its secret, OWLETLY_META_APP_SECRET, signs appsecret_proof and is never a setting, D-1676). Write-only; masked in responses."),
			"meta_graph_api_version": map[string]any{"type": "string", "pattern": `^v[0-9]{1,2}\.[0-9]{1,2}$`, "x-check": metaapi.CheckMarketing, "description": "Meta Marketing API version of ads insights and campaigns, e.g. v26.0 (Marketing versions live about 12 months: move it once a year). A version Owletly does not know, or one Meta has retired, is refused (meta.md §2)."},
			"meta_graph_api_base": map[string]any{"type": "string", "maxLength": 200,
				"pattern":     `^(https://[^/\s]+|http://(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?)(/[^\s]*)?$`,
				"description": "Graph API base URL (https; loopback http for local mocks). Operator-only: a workspace cannot change it."},
			"alert_min_roas": map[string]any{"type": "number", "minimum": 0, "maximum": 100, "description": "Raise pulse.alert.raised when a campaign's 7-day ROAS (attributed revenue ÷ spend) falls below this. 0 disables."},
			"alert_spend_spike_ratio": map[string]any{"type": "number", "minimum": 0, "maximum": 100,
				"description": "Raise an alert when a campaign spends this many times its previous 7-day daily average in one day. 0 disables."},
			"alert_negative_profit": map[string]any{"type": "boolean", "description": "Raise an alert when yesterday's net realised profit is negative."},
			"alert_min_spend_minor": intProp(0, 1_000_000_000, "Ignore campaigns that spent less than this (paisa) over the last 7 days (ROAS alert) or, for the spike alert, less than a seventh of it yesterday."),
		},
	}
}

var (
	adAccountSimRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{3,64}$`)
	currencyRe     = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Validate checks cross-field rules the JSON Schema cannot express.
func (c Settings) Validate() error {
	var fes []apperr.FieldError
	bad := func(field, msg string) { fes = append(fes, apperr.Field(field, "invalid", msg)) }
	if c.AttributionModel != ModelLastTouch && c.AttributionModel != ModelFirstTouch {
		bad("attribution_model", "must be last_touch or first_touch")
	}
	if !currencyRe.MatchString(c.ReportingCurrency) {
		bad("reporting_currency", "must be an ISO 4217 code")
	}
	if c.AdsLookbackDays > c.AdsBackfillDays {
		bad("ads_lookback_days", "must not exceed ads_backfill_days")
	}
	if c.MetaGraphAPIBase != "" && !ads.ValidGraphBase(c.MetaGraphAPIBase) {
		bad("meta_graph_api_base", "must be an https URL")
	}
	for i, id := range c.AdAccountIDs {
		if !adAccountSimRe.MatchString(strings.TrimSpace(id)) {
			bad(fmt.Sprintf("ad_account_ids[%d]", i), "use letters, digits, '_' or '-' (live Meta ids look like act_123456789)")
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid pulse settings", fes...)
	}
	return nil
}

// AttributionWindow is the touch window as a duration.
func (c Settings) AttributionWindow() time.Duration {
	return time.Duration(c.AttributionWindowDays) * 24 * time.Hour
}

// loadSettings decodes and validates the tenant's effective settings.
func loadSettings(ctx context.Context, d *module.Deps, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	cfg.ReportingCurrency = strings.ToUpper(strings.TrimSpace(cfg.ReportingCurrency))
	if cur := workspaceReportingCurrency(ctx, d, tenantID); cur != "" {
		cfg.ReportingCurrency = cur
	}
	loc, err := workspaceDayZone(ctx, d, tenantID)
	if err != nil {
		return Settings{}, err
	}
	cfg.loc = loc
	for i, id := range cfg.AdAccountIDs {
		cfg.AdAccountIDs[i] = strings.TrimSpace(id)
	}
	// The one rule the JSON Schema cannot express: an operator editing the two keys independently in the ops console
	// must not stop every pulse handler of the workspace, so the lookback is clamped instead of rejected. (The tenant
	// API still refuses the combination: PUT /settings validates before it stores.)
	if cfg.AdsLookbackDays > cfg.AdsBackfillDays {
		cfg.AdsLookbackDays = cfg.AdsBackfillDays
	}
	var pc config.PlatformCredentials
	if d.Integr != nil {
		pc = d.Integr.Platform()
	}
	applyPlatformMeta(&cfg, pc)
	if err := cfg.Validate(); err != nil {
		return Settings{}, apperr.Unprocessable("invalid_settings", fmt.Sprintf("pulse settings are invalid for this workspace: %v", apperr.From(err).Fields))
	}
	return cfg, nil
}

// The reporting currency follows the workspace (its country pack, through contracts.Workspace) unless an operator
// set reporting_currency for the workspace or platform-wide: an Australian workspace's AUD orders are reported in
// AUD instead of failing every order projection with fx_rate_missing (no AUD→BDT rate). The workspace profile
// (currency and time zone) is cached per process for workspaceCurrencyTTL (both change only through ops, rarely).
const workspaceCurrencyTTL = 10 * time.Minute

type cachedWorkspace struct {
	cur string
	tz  string // the profile's IANA zone ("" = none named)
	at  time.Time
}

var workspaceProfiles sync.Map // tenant id → cachedWorkspace

// workspaceFacts reads the workspace's currency and zone through contracts.Workspace (cached). ok is false when no
// module provides the port; err when the profile cannot be read (never cached).
func workspaceFacts(ctx context.Context, d *module.Deps, tenantID uuid.UUID) (w cachedWorkspace, ok bool, err error) {
	if tenantID == uuid.Nil || d.Ports == nil {
		return cachedWorkspace{}, false, nil
	}
	now := d.Clock.Now()
	if c, hit := workspaceProfiles.Load(tenantID); hit && now.Sub(c.(cachedWorkspace).at) < workspaceCurrencyTTL {
		return c.(cachedWorkspace), true, nil
	}
	ws, err := ports.Get[contracts.Workspace](d.Ports)
	if err != nil {
		return cachedWorkspace{}, false, nil
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		return cachedWorkspace{}, true, err
	}
	w = cachedWorkspace{cur: strings.ToUpper(strings.TrimSpace(p.Currency)), tz: strings.TrimSpace(p.Timezone), at: now}
	if !currencyCodeRe.MatchString(w.cur) {
		w.cur = ""
	}
	workspaceProfiles.Store(tenantID, w)
	return w, true, nil
}

func workspaceReportingCurrency(ctx context.Context, d *module.Deps, tenantID uuid.UUID) string {
	if tenantID == uuid.Nil || d.Ports == nil {
		return ""
	}
	for _, layer := range []*uuid.UUID{&tenantID, nil} {
		l, err := d.Settings.Get(ctx, layer, ModuleID)
		if err != nil {
			return ""
		}
		if v, ok := l["reporting_currency"].(string); ok && strings.TrimSpace(v) != "" {
			return "" // the operator's choice
		}
	}
	w, _, err := workspaceFacts(ctx, d, tenantID)
	if err != nil {
		return "" // identity unreachable: the configured default
	}
	return w.cur
}

// workspaceDayZone is the zone pulse counts the workspace's days in (D-024, BUG-1043): tenant.timezone, Asia/Dhaka
// when no module provides the workspace port or the profile names none. A profile that cannot be read is an error
// (the event is retried): guessing Dhaka would file a Sydney order under the wrong day. A zone the tz database does
// not know counts Dhaka days (ops validates the zone when it is set; logged).
func workspaceDayZone(ctx context.Context, d *module.Deps, tenantID uuid.UUID) (*time.Location, error) {
	w, ok, err := workspaceFacts(ctx, d, tenantID)
	if err != nil {
		return nil, apperr.Unavailable("workspace_unavailable", "the workspace's time zone cannot be read; try again shortly")
	}
	if !ok {
		return clock.Dhaka, nil
	}
	loc, err := clock.LoadZone(w.tz)
	if err != nil {
		if d.Log != nil {
			d.Log.Warn("pulse: workspace time zone unknown; counting Dhaka days", "tenant_id", tenantID, "timezone", w.tz, "err", err)
		}
		return clock.Dhaka, nil
	}
	return loc, nil
}

// forgetWorkspace drops the cached profile of a tenant (the rezone job reads the zone fresh).
func forgetWorkspace(tenantID uuid.UUID) { workspaceProfiles.Delete(tenantID) }

var currencyCodeRe = regexp.MustCompile(`^[A-Z]{3}$`)

// applyPlatformMeta fills Owletly's Meta app secret from the server environment (OWLETLY_META_APP_SECRET with _APP_ID,
// D-1676, read once into the integrations hub): every Marketing API call then carries appsecret_proof of the one
// platform app the workspaces' ads tokens are issued under. The ads access token stays the workspace's own. Nothing
// configured leaves the secret empty (no appsecret_proof); a settings layer cannot carry one (json "-"; migration 0006
// cleared the old ones).
func applyPlatformMeta(cfg *Settings, pc config.PlatformCredentials) {
	cfg.MetaAppSecret = ""
	if pc.Configured(config.ProviderMeta) {
		cfg.MetaAppSecret = pc.Meta.AppSecret
	}
}

// adCredentials are the adapter credentials built from the settings.
func (c Settings) adCredentials() map[string]string {
	creds := map[string]string{ads.CredAccessToken: c.MetaAdsAccessToken}
	if c.MetaAppSecret != "" {
		creds[ads.CredAppSecret] = c.MetaAppSecret
	}
	if c.MetaGraphAPIVersion != "" {
		creds[ads.CredGraphVersion] = c.MetaGraphAPIVersion
	}
	if c.MetaGraphAPIBase != "" {
		creds[ads.CredGraphBase] = c.MetaGraphAPIBase
	}
	return creds
}

// maskSecret hides all but the last 4 characters of a secret.
func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return strings.Repeat("•", len(v))
	}
	return strings.Repeat("•", 8) + v[len(v)-4:]
}

// maskSettings returns a copy of an effective settings map with secrets masked.
func maskSettings(eff map[string]any) map[string]any {
	out := make(map[string]any, len(eff))
	for k, v := range eff {
		out[k] = v
	}
	for _, k := range secretKeys {
		if s, ok := out[k].(string); ok {
			out[k] = maskSecret(s)
		}
	}
	return out
}
