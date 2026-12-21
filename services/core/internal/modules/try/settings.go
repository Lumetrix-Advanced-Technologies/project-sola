package try

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ViewerTheme is the look and behaviour of the customer's try-on page. The apps/checkout viewer renders it;
// the server only stores and validates it.
type ViewerTheme struct {
	BrandName       string  `json:"brand_name"`
	LogoURL         string  `json:"logo_url"`
	Primary         string  `json:"primary"` // "" = neutral ink (BUG-0624)
	Background      string  `json:"background"`
	Text            string  `json:"text"`
	CTALabel        string  `json:"cta_label"`
	CTALabelBN      string  `json:"cta_label_bn"`
	ShowPrice       bool    `json:"show_price"`
	AutoRotate      bool    `json:"auto_rotate"`
	ShadowIntensity float64 `json:"shadow_intensity"`
	Exposure        float64 `json:"exposure"`
	Environment     string  `json:"environment"`
}

// Settings are the try module settings (ops edits them globally or per tenant). Every runtime-tunable
// behaviour lives here; the manifest schema below validates writes and its own defaults.
type Settings struct {
	// MaxAssetMB is the largest asset file accepted (checked against Content-Length when probed).
	MaxAssetMB int `json:"max_asset_mb"`
	// EnabledKinds are the asset kinds that may be created and served.
	EnabledKinds []string `json:"enabled_kinds"`
	// ShareLinkTTLHours is the default lifetime of a share link; MaxShareLinkTTLHours caps a requested one.
	ShareLinkTTLHours    int `json:"share_link_ttl_hours"`
	MaxShareLinkTTLHours int `json:"max_share_link_ttl_hours"`
	// ViewerTheme styles the public page.
	ViewerTheme ViewerTheme `json:"viewer_theme"`
	// MaxAssetsPerProduct bounds the assets of one product.
	MaxAssetsPerProduct int `json:"max_assets_per_product"`
	// ProbeAssets HEAD-checks every asset URL before it goes live; off = assets are ready immediately.
	ProbeAssets         bool `json:"probe_assets"`
	ProbeTimeoutSeconds int  `json:"probe_timeout_seconds"`
	// AssetHostAllowlist restricts asset URLs to these hosts ("cdn.shop.com" or "*.shop.com"); empty = any public host.
	AssetHostAllowlist []string `json:"asset_host_allowlist"`
	// CTAEnabled shows the order button; CTALinkTTLHours is the lifetime of the cart link it issues (0 = the
	// checkout module's default); CTAPrefetch issues that link when the page loads instead of on tap.
	CTAEnabled      bool `json:"cta_enabled"`
	CTALinkTTLHours int  `json:"cta_link_ttl_hours"`
	CTAPrefetch     bool `json:"cta_prefetch"`
	// EventsPerLinkPerHour / SessionsPerLinkPerHour throttle one leaked or abused link (0 = off).
	EventsPerLinkPerHour   int `json:"events_per_link_per_hour"`
	SessionsPerLinkPerHour int `json:"sessions_per_link_per_hour"`
	// SessionWindowMinutes: an event without a session id joins the link's latest session if it is this fresh.
	SessionWindowMinutes int `json:"session_window_minutes"`
	// MaxSessionMinutes caps the recorded duration of one visit.
	MaxSessionMinutes int `json:"max_session_minutes"`
	// ExpiredLinkRetentionDays / SessionRetentionDays drive the daily clean-up.
	ExpiredLinkRetentionDays int `json:"expired_link_retention_days"`
	SessionRetentionDays     int `json:"session_retention_days"`
	// PublicBaseURL overrides OWLETLY_PUBLIC_BASE_URL for share links ("" = platform default).
	PublicBaseURL string `json:"public_base_url"`
	// LinkPathPrefix is the route of the page under the public origin: <origin><prefix>/<token>.
	LinkPathPrefix string `json:"link_path_prefix"`
}

func (s Settings) kindEnabled(kind string) bool {
	for _, k := range s.EnabledKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func (s Settings) maxAssetBytes() int64 { return int64(s.MaxAssetMB) * 1024 * 1024 }

func (s Settings) probeTimeout() time.Duration {
	return time.Duration(s.ProbeTimeoutSeconds) * time.Second
}

func (s Settings) sessionWindow() time.Duration {
	return time.Duration(s.SessionWindowMinutes) * time.Minute
}

func (s Settings) maxSessionMS() int64 { return int64(s.MaxSessionMinutes) * 60 * 1000 }

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"max_asset_mb": map[string]any{"type": "integer", "minimum": 1, "maximum": 200,
			"description": "Largest asset file accepted, in MiB. Checked against Content-Length when the URL is probed. Phones struggle with models above ~20 MiB."},
		"enabled_kinds": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 6,
			"items":       map[string]any{"type": "string", "enum": []any{KindGLB, KindUSDZ, KindImage360, KindFaceOverlay, KindWristOverlay, KindEarOverlay}},
			"description": "Asset kinds that may be created and are served to customers. Turning a kind off hides existing assets of that kind."},
		"share_link_ttl_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 8760,
			"description": "Default lifetime of a share link, hours (168 = 7 days)."},
		"max_share_link_ttl_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 8760,
			"description": "Longest lifetime a caller may request for a share link, hours."},
		"viewer_theme": map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"brand_name":       map[string]any{"type": "string", "maxLength": 80},
				"logo_url":         map[string]any{"type": "string", "pattern": "^(https://[^\\s]+)?$", "maxLength": 500, "description": "https image URL or empty."},
				"primary":          map[string]any{"type": "string", "pattern": "^(#[0-9A-Fa-f]{6})?$", "description": "Accent colour, #RRGGBB, or empty for neutral ink (the default)."},
				"background":       map[string]any{"type": "string", "pattern": colorPattern},
				"text":             map[string]any{"type": "string", "pattern": colorPattern},
				"cta_label":        map[string]any{"type": "string", "maxLength": 40, "description": "Order button label (English)."},
				"cta_label_bn":     map[string]any{"type": "string", "maxLength": 40, "description": "Order button label (Bangla)."},
				"show_price":       map[string]any{"type": "boolean", "description": "Show the live price quote on the page."},
				"auto_rotate":      map[string]any{"type": "boolean", "description": "3D viewer turns slowly until touched."},
				"shadow_intensity": map[string]any{"type": "number", "minimum": 0, "maximum": 2},
				"exposure":         map[string]any{"type": "number", "minimum": 0, "maximum": 4},
				"environment":      map[string]any{"type": "string", "enum": []any{"neutral", "studio", "outdoor"}, "description": "Lighting preset of the 3D viewer."},
			},
			"description": "Look and behaviour of the customer's page.",
		},
		"max_assets_per_product": map[string]any{"type": "integer", "minimum": 1, "maximum": 100,
			"description": "How many assets one product may have."},
		"probe_assets": map[string]any{"type": "boolean",
			"description": "HEAD-check each asset URL (public hosts only, https) before it goes live. Off = assets are ready immediately and never re-checked."},
		"probe_timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 30,
			"description": "Timeout of one URL probe, seconds."},
		"asset_host_allowlist": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 50,
			"items":       map[string]any{"type": "string", "pattern": "^(\\*\\.)?[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$", "maxLength": 253},
			"description": "Only these hosts may serve assets (\"cdn.shop.com\" or \"*.shop.com\" for any subdomain). Empty = any public host."},
		"cta_enabled": map[string]any{"type": "boolean",
			"description": "Show the order button (needs owlKEEPER Checkout). Off = view-only pages."},
		"cta_link_ttl_hours": map[string]any{"type": "integer", "minimum": 0, "maximum": 720,
			"description": "Lifetime of the cart link behind the order button, hours. 0 = the checkout module's default."},
		"cta_prefetch": map[string]any{"type": "boolean",
			"description": "Issue the cart link when the page loads, so GET experiences/{token} carries it and the button is a plain link. A page load creates at most one checkout link per share link every 10 minutes. Off = the page calls POST .../checkout when the button is tapped."},
		"events_per_link_per_hour": map[string]any{"type": "integer", "minimum": 0, "maximum": 100000,
			"description": "Events one share link accepts per hour (0 = off)."},
		"sessions_per_link_per_hour": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000,
			"description": "New visits one share link records per hour (0 = off)."},
		"session_window_minutes": map[string]any{"type": "integer", "minimum": 1, "maximum": 1440,
			"description": "An event that names no session joins the link's latest session when it is at most this old."},
		"max_session_minutes": map[string]any{"type": "integer", "minimum": 1, "maximum": 1440,
			"description": "Longest visit duration recorded, minutes."},
		"expired_link_retention_days": map[string]any{"type": "integer", "minimum": 0, "maximum": 3650,
			"description": "Expired or revoked links are deleted this many days after they stopped working."},
		"session_retention_days": map[string]any{"type": "integer", "minimum": 7, "maximum": 3650,
			"description": "Visit rows older than this are deleted."},
		"public_base_url": map[string]any{"type": "string", "pattern": "^(https?://.+)?$", "maxLength": 200,
			"description": "Origin of share links (empty = OWLETLY_PUBLIC_BASE_URL)."},
		"link_path_prefix": map[string]any{"type": "string", "pattern": "^(/[A-Za-z0-9_-]+)*$", "maxLength": 40,
			"description": "Route of the page under the public origin: <origin><prefix>/<token>. Must match the route apps/checkout serves."},
	},
}

const colorPattern = "^#[0-9A-Fa-f]{6}$"

func settingsDefaults() map[string]any {
	return map[string]any{
		"max_asset_mb":             20,
		"enabled_kinds":            []any{KindGLB, KindUSDZ, KindImage360, KindFaceOverlay, KindWristOverlay, KindEarOverlay},
		"share_link_ttl_hours":     168,
		"max_share_link_ttl_hours": 720,
		"viewer_theme": map[string]any{
			// primary: none, the page stays neutral ink on mist, never owlXR indigo: owletly's colours never reach a
			// shopper (brand §9, D-587; BUG-0624). background and text are the neutral mist and ink.
			"brand_name": "", "logo_url": "", "primary": "", "background": "#F3F8F7", "text": "#0E2E32",
			"cta_label": "Order now", "cta_label_bn": "অর্ডার করুন", "show_price": true, "auto_rotate": true,
			"shadow_intensity": 1.0, "exposure": 1.0, "environment": "neutral",
		},
		"max_assets_per_product":      12,
		"probe_assets":                true,
		"probe_timeout_seconds":       8,
		"asset_host_allowlist":        []any{},
		"cta_enabled":                 true,
		"cta_link_ttl_hours":          24,
		"cta_prefetch":                true,
		"events_per_link_per_hour":    600,
		"sessions_per_link_per_hour":  120,
		"session_window_minutes":      30,
		"max_session_minutes":         120,
		"expired_link_retention_days": 30,
		"session_retention_days":      365,
		"public_base_url":             "",
		"link_path_prefix":            "/try",
	}
}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	return cfg, nil
}

// baseURL is the public origin of share links: the tenant setting, else the platform default.
func (s *service) baseURL(cfg Settings) string {
	b := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if b == "" {
		b = strings.TrimRight(strings.TrimSpace(s.d.Config.PublicBaseURL), "/")
	}
	return b
}

// linkURL renders the public URL of a token.
func (s *service) linkURL(cfg Settings, token string) string {
	return s.baseURL(cfg) + cfg.LinkPathPrefix + "/" + token
}
