package play

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings are the play module settings (ops edits them globally or per tenant). Every runtime-tunable
// behaviour lives here; the field tags give the schema that validates writes and the defaults.
type Settings struct {
	// DefaultVoucherValidityDays is how long a voucher lives when its prize sets no validity_days.
	DefaultVoucherValidityDays int `json:"default_voucher_validity_days" min:"1" max:"365" default:"14" doc:"Voucher lifetime in days when the prize does not set its own validity_days."`
	// VoucherCodeLength is the number of characters of new voucher codes.
	VoucherCodeLength int `json:"voucher_code_length" default:"8" doc:"Characters in a new voucher code (unambiguous alphabet, 30 symbols). 8 symbols ≈ 39 bits."`
	// MaxDailyBudgetMinor caps the expected cost of prizes awarded per day of the workspace's zone (Asia/Dhaka in
	// Bangladesh; BUG-1043) across all campaigns (0 = no cap).
	MaxDailyBudgetMinor int64 `json:"max_daily_budget_minor" min:"0" default:"0" doc:"Cap on the expected cost of prizes awarded per day (the workspace's time zone) across all campaigns, minor units. 0 = no cap."`
	// AllowAnonymousPlay lets shareable (contact-less) links be issued and played.
	AllowAnonymousPlay bool `json:"allow_anonymous_play" default:"false" doc:"Allow shareable play links that are not bound to a customer (vouchers then are bearer vouchers)."`
	// LinkTTLHours is the default lifetime of an issued play link.
	LinkTTLHours int `json:"link_ttl_hours" min:"1" max:"720" default:"72" doc:"Default lifetime of an issued play link, hours."`
	// MaxPlaysPerDevicePerDay stops one browser/IP from farming many links (0 = off).
	MaxPlaysPerDevicePerDay int `json:"max_plays_per_device_per_day" min:"0" max:"1000" default:"20" doc:"Plays one device (IP + user agent fingerprint) may make per 24 h across all links. 0 = off."`
	// MaxPlayAttemptsPerLinkPerHour throttles hammering of one link (0 = off).
	MaxPlayAttemptsPerLinkPerHour int `json:"max_play_attempts_per_link_per_hour" min:"0" max:"10000" default:"30" doc:"Play attempts one link accepts per hour (throttle against hammering). 0 = off."`
	// AssumedOrderValueMinor prices percent_off prizes for budget accounting.
	AssumedOrderValueMinor int64 `json:"assumed_order_value_minor" min:"0" default:"250000" doc:"Typical order value used to cost percent_off prizes in budget accounting, minor units."`
	// AssumedDeliveryCostMinor prices free_delivery prizes for budget accounting.
	AssumedDeliveryCostMinor int64 `json:"assumed_delivery_cost_minor" min:"0" default:"12000" doc:"Typical delivery cost used to cost free_delivery prizes in budget accounting, minor units."`
	// PublicBaseURL overrides OWLETLY_PUBLIC_BASE_URL for play links ("" = platform default).
	PublicBaseURL string `json:"public_base_url" max:"200" pattern:"^(https?://.+)?$" default:"" doc:"Origin for play links (empty = OWLETLY_PUBLIC_BASE_URL)."`
	// LinkPathPrefix is the route of the game page under the public origin: <origin><prefix>/<token>.
	LinkPathPrefix string `json:"link_path_prefix" max:"40" pattern:"^(/[A-Za-z0-9_-]+)*$" default:"/play" doc:"Route of the game page under the public origin: <origin><prefix>/<token>. Must match the route apps/checkout serves."`

	// loc is the workspace's zone (not a setting): set by settings() when MaxDailyBudgetMinor applies.
	loc *time.Location
}

func (s Settings) costModel() CostModel {
	return CostModel{AssumedOrderMinor: s.AssumedOrderValueMinor, AssumedDeliveryMinor: s.AssumedDeliveryCostMinor}
}

func (s Settings) linkTTL() time.Duration { return time.Duration(s.LinkTTLHours) * time.Hour }

// settingsSpec is the manifest's settings: Settings, with the code lengths a voucher code may have (domain.go).
func settingsSpec() module.SettingsSpec {
	return module.SettingsOf[Settings](settings.Merge("voucher_code_length", map[string]any{"minimum": minCodeLen, "maximum": maxCodeLen}))
}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	if cfg.MaxDailyBudgetMinor > 0 { // the only per-day rule: the zone is read only when it applies
		cfg.loc = s.dayZone(ctx, tenantID)
	}
	return cfg, nil
}

// dayZone is the workspace's zone (tenant.timezone, D-024; BUG-1043): the day the daily prize budget counts. Asia/Dhaka
// while the profile cannot be read (logged).
func (s *service) dayZone(ctx context.Context, tenantID uuid.UUID) *time.Location {
	_, loc, err := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if err != nil && ports.Has[contracts.Workspace](s.d.Ports) {
		s.d.Log.Warn("play: workspace time zone unavailable; daily budget on Dhaka days", "tenant_id", tenantID, "err", err)
	}
	return loc
}

// dayStart is 00:00 of today in the workspace's zone (Asia/Dhaka when it was not read): the daily budget's day.
func (c Settings) dayStart(now time.Time) time.Time {
	loc := c.loc
	if loc == nil {
		loc = clock.Dhaka
	}
	return clock.StartOfDayIn(now, loc)
}

// baseURL is the public origin of play links: the tenant setting, else the platform default.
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
