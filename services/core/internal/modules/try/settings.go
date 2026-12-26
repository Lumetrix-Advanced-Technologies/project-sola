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
	BrandName string `json:"brand_name" max:"80" default:""`
	LogoURL   string `json:"logo_url" max:"500" pattern:"^(https://[^\\s]+)?$" default:"" doc:"https image URL or empty."`
	// Primary is empty by default: the page stays neutral ink on mist, never owlXR indigo; owletly's colours never reach
	// a shopper (brand §9, D-587; BUG-0624). Background and text default to the neutral mist and ink.
	Primary         string  `json:"primary" pattern:"^(#[0-9A-Fa-f]{6})?$" default:"" doc:"Accent colour, #RRGGBB, or empty for neutral ink (the default)."` // "" = neutral ink (BUG-0624)
	Background      string  `json:"background" pattern:"^#[0-9A-Fa-f]{6}$" default:"#F3F8F7"`
	Text            string  `json:"text" pattern:"^#[0-9A-Fa-f]{6}$" default:"#0E2E32"`
	CTALabel        string  `json:"cta_label" max:"40" default:"Order now" doc:"Order button label (English)."`
	CTALabelBN      string  `json:"cta_label_bn" max:"40" default:"অর্ডার করুন" doc:"Order button label (Bangla)."`
	ShowPrice       bool    `json:"show_price" default:"true" doc:"Show the live price quote on the page."`
	AutoRotate      bool    `json:"auto_rotate" default:"true" doc:"3D viewer turns slowly until touched."`
	ShadowIntensity float64 `json:"shadow_intensity" min:"0" max:"2" default:"1"`
	Exposure        float64 `json:"exposure" min:"0" max:"4" default:"1"`
	Environment     string  `json:"environment" enum:"neutral,studio,outdoor" default:"neutral" doc:"Lighting preset of the 3D viewer." ts:"'neutral' | 'outdoor' | 'studio'"`
}

// Settings are the try module settings (ops edits them globally or per tenant). Every runtime-tunable
// behaviour lives here; the field tags give the schema that validates writes and the defaults.
type Settings struct {
	// MaxAssetMB is the largest asset file accepted (checked against Content-Length when probed).
	MaxAssetMB int `json:"max_asset_mb" min:"1" max:"200" default:"20" doc:"Largest asset file accepted, in MiB. Checked against Content-Length when the URL is probed. Phones struggle with models above ~20 MiB."`
	// EnabledKinds are the asset kinds that may be created and served.
	EnabledKinds []AssetKind `json:"enabled_kinds" max:"6" unique:"true" elem.enum:"glb,usdz,image360,face_overlay,wrist_overlay,ear_overlay" default:"glb,usdz,image360,face_overlay,wrist_overlay,ear_overlay" doc:"Asset kinds that may be created and are served to customers. Turning a kind off hides existing assets of that kind."`
	// ShareLinkTTLHours is the default lifetime of a share link; MaxShareLinkTTLHours caps a requested one.
	ShareLinkTTLHours    int `json:"share_link_ttl_hours" min:"1" max:"8760" default:"168" doc:"Default lifetime of a share link, hours (168 = 7 days)."`
	MaxShareLinkTTLHours int `json:"max_share_link_ttl_hours" min:"1" max:"8760" default:"720" doc:"Longest lifetime a caller may request for a share link, hours."`
	// ViewerTheme styles the public page.
	ViewerTheme ViewerTheme `json:"viewer_theme" doc:"Look and behaviour of the customer's page."`
	// MaxAssetsPerProduct bounds the assets of one product.
	MaxAssetsPerProduct int `json:"max_assets_per_product" min:"1" max:"100" default:"12" doc:"How many assets one product may have."`
	// ProbeAssets HEAD-checks every asset URL before it goes live; off = assets are ready immediately.
	ProbeAssets         bool `json:"probe_assets" default:"true" doc:"HEAD-check each asset URL (public hosts only, https) before it goes live. Off = assets are ready immediately and never re-checked."`
	ProbeTimeoutSeconds int  `json:"probe_timeout_seconds" min:"1" max:"30" default:"8" doc:"Timeout of one URL probe, seconds."`
	// AssetHostAllowlist restricts asset URLs to these hosts ("cdn.shop.com" or "*.shop.com"); empty = any public host.
	AssetHostAllowlist []string `json:"asset_host_allowlist" max:"50" unique:"true" elem.max:"253" elem.pattern:"^(\\*\\.)?[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$" default:"" doc:"Only these hosts may serve assets (\"cdn.shop.com\" or \"*.shop.com\" for any subdomain). Empty = any public host."`
	// CTAEnabled shows the order button; CTALinkTTLHours is the lifetime of the cart link it issues (0 = the
	// checkout module's default); CTAPrefetch issues that link when the page loads instead of on tap.
	CTAEnabled      bool `json:"cta_enabled" default:"true" doc:"Show the order button (needs owlKEEPER Checkout). Off = view-only pages."`
	CTALinkTTLHours int  `json:"cta_link_ttl_hours" min:"0" max:"720" default:"24" doc:"Lifetime of the cart link behind the order button, hours. 0 = the checkout module's default."`
	CTAPrefetch     bool `json:"cta_prefetch" default:"true" doc:"Issue the cart link when the page loads, so GET experiences/{token} carries it and the button is a plain link. A page load creates at most one checkout link per share link every 10 minutes. Off = the page calls POST .../checkout when the button is tapped."`
	// EventsPerLinkPerHour / SessionsPerLinkPerHour throttle one leaked or abused link (0 = off).
	EventsPerLinkPerHour   int `json:"events_per_link_per_hour" min:"0" max:"100000" default:"600" doc:"Events one share link accepts per hour (0 = off)."`
	SessionsPerLinkPerHour int `json:"sessions_per_link_per_hour" min:"0" max:"10000" default:"120" doc:"New visits one share link records per hour (0 = off)."`
	// SessionWindowMinutes: an event without a session id joins the link's latest session if it is this fresh.
	SessionWindowMinutes int `json:"session_window_minutes" min:"1" max:"1440" default:"30" doc:"An event that names no session joins the link's latest session when it is at most this old."`
	// MaxSessionMinutes caps the recorded duration of one visit.
	MaxSessionMinutes int `json:"max_session_minutes" min:"1" max:"1440" default:"120" doc:"Longest visit duration recorded, minutes."`
	// ExpiredLinkRetentionDays / SessionRetentionDays drive the daily clean-up.
	ExpiredLinkRetentionDays int `json:"expired_link_retention_days" min:"0" max:"3650" default:"30" doc:"Expired or revoked links are deleted this many days after they stopped working."`
	SessionRetentionDays     int `json:"session_retention_days" min:"7" max:"3650" default:"365" doc:"Visit rows older than this are deleted."`
	// PublicBaseURL overrides OWLETLY_PUBLIC_BASE_URL for share links ("" = platform default).
	PublicBaseURL string `json:"public_base_url" max:"200" pattern:"^(https?://.+)?$" default:"" doc:"Origin of share links (empty = OWLETLY_PUBLIC_BASE_URL)."`
	// LinkPathPrefix is the route of the page under the public origin: <origin><prefix>/<token>.
	LinkPathPrefix string `json:"link_path_prefix" max:"40" pattern:"^(/[A-Za-z0-9_-]+)*$" default:"/try" doc:"Route of the page under the public origin: <origin><prefix>/<token>. Must match the route apps/checkout serves."`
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
