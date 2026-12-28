package closer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// BusinessHours is when the merchant's team answers handed-off chats. The AI
// answers around the clock; outside these hours a handoff reply says when the
// team will be back (facts.support_hours) and the message is flagged.
type BusinessHours struct {
	Enabled  bool     `json:"enabled" default:"true"`
	Timezone string   `json:"timezone" max:"64" default:"Asia/Dhaka"`
	Days     []string `json:"days" unique:"true" elem.enum:"sat,sun,mon,tue,wed,thu,fri" default:"sat,sun,mon,tue,wed,thu"` // sat sun mon tue wed thu fri
	Open     string   `json:"open" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" default:"10:00"`                               // HH:MM
	Close    string   `json:"close" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" default:"20:00"`                              // HH:MM (exclusive)
}

var weekdayKeys = map[time.Weekday]string{time.Saturday: "sat", time.Sunday: "sun", time.Monday: "mon", time.Tuesday: "tue",
	time.Wednesday: "wed", time.Thursday: "thu", time.Friday: "fri"}

func hhmm(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || h < 0 || h > 24 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// IsOpen reports whether now is inside business hours (always true when disabled or misconfigured).
func (b BusinessHours) IsOpen(now time.Time) bool {
	if !b.Enabled {
		return true
	}
	loc, err := time.LoadLocation(b.Timezone)
	if err != nil || b.Timezone == "" {
		loc, _ = time.LoadLocation("Asia/Dhaka")
		if loc == nil {
			loc = time.UTC
		}
	}
	t := now.In(loc)
	day := weekdayKeys[t.Weekday()]
	found := false
	for _, d := range b.Days {
		if strings.EqualFold(d, day) {
			found = true
		}
	}
	if !found {
		return false
	}
	open, ok1 := hhmm(b.Open)
	closeAt, ok2 := hhmm(b.Close)
	if !ok1 || !ok2 {
		return true
	}
	mins := t.Hour()*60 + t.Minute()
	if closeAt <= open { // overnight window, e.g. 18:00–02:00
		return mins >= open || mins < closeAt
	}
	return mins >= open && mins < closeAt
}

// Describe renders the hours for customers ("10:00–20:00, Sat–Thu").
func (b BusinessHours) Describe() string {
	if !b.Enabled {
		return ""
	}
	days := make([]string, 0, len(b.Days))
	for _, d := range b.Days {
		if d != "" {
			days = append(days, strings.ToUpper(d[:1])+d[1:])
		}
	}
	s := b.Open + "–" + b.Close
	if len(days) > 0 && len(days) < 7 {
		s += ", " + days[0] + "–" + days[len(days)-1]
	}
	return s
}

// Settings is the effective closer configuration of a tenant.
type Settings struct {
	AutopilotDefault bool `json:"autopilot_default" default:"true" doc:"New conversations start with the AI agent answering (autopilot). Agents can toggle it per conversation."`
	// PersonaName is empty by default: "<shop name> assistant" (personaName).
	PersonaName string `json:"persona_name" min:"0" max:"40" default:"" doc:"The agent's name in replies (e.g. Nodi). Empty (default) = \"<your shop name> assistant\": the agent always speaks for your shop, never as Owletly (D-587)."`
	LLMModel    string `json:"llm_model" max:"80" default:"" doc:"Optional model preference forwarded to owletly-brain as a hint. Empty = the model owletly-brain is configured with (OWLETLY_BRAIN_LLM_MODEL; owletly-core never names a model, D-062)."`
	LLMEnabled  bool   `json:"llm_enabled" default:"false" doc:"Allow customer text to reach the external LLM through owletly-brain (D-058, needs accepted data-processing terms). Off: deterministic templates only."`
	// ReplyLanguages: brand guidelines §10.2, Banglish in → Bengali script out unless the merchant adds "banglish".
	ReplyLanguages            []string      `json:"reply_languages" min:"1" unique:"true" elem.enum:"bn,en,banglish" default:"bn,en" doc:"Languages the agent replies in; others fall back to default_language. Default bn + en: Banglish messages are answered in Bengali script (brand guidelines §10.2); add banglish to answer in Banglish."`
	DefaultLanguage           string        `json:"default_language" enum:"bn,en,banglish" default:"bn" doc:"Reply language when the customer's language is unknown or not allowed."`
	InChatOrder               bool          `json:"in_chat_order" default:"false" doc:"When every detail is known, create and confirm the order inside the chat (after an explicit 'yes') instead of sending a checkout link."`
	CollectDetailsBeforeLink  bool          `json:"collect_details_before_link" default:"true" doc:"Ask for name, phone and address in chat before sending the checkout link (prefills the page). Off: send the link as soon as the items are clear."`
	AskQuantity               bool          `json:"ask_quantity" default:"false" doc:"Ask how many pieces when the customer did not say (off: assume 1)."`
	HandoffKeywords           []string      `json:"handoff_keywords" max:"50" elem.min:"1" elem.max:"40" default:"human,agent,manager,manush,মানুষ,অভিযোগ,complain" doc:"Words that hand the chat to a human immediately (whole-word match; Bengali by substring)."`
	MaxAITurnsBeforeHandoff   int           `json:"max_ai_turns_before_handoff" min:"0" max:"200" default:"12" doc:"Hand off after this many AI replies in one conversation (0 = never)."`
	MinConfidence             float64       `json:"min_confidence" min:"0" max:"1" default:"0.45" doc:"Understanding below this confidence counts as low confidence."`
	LowConfidenceHandoffAfter int           `json:"low_confidence_handoff_after" min:"0" max:"10" default:"2" doc:"Hand off after this many low-confidence messages in a row (0 = never)."`
	BusinessHours             BusinessHours `json:"business_hours" doc:"When the team answers handed-off chats."`
	// MetaAppSecret and MetaVerifyToken are Owletly's Meta app's (OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN;
	// D-1676): read from the server environment through the integrations hub, never from a settings layer (json "-").
	MetaAppSecret            string `json:"-"`
	MetaVerifyToken          string `json:"-"`
	MetaPageAccessToken      string `json:"meta_page_access_token" max:"4096" secret:"true" default:"" doc:"Page access token for the Messenger Send API, Instagram Messaging and Private Replies."`
	WhatsAppPhoneNumberID    string `json:"whatsapp_phone_number_id" max:"64" default:"" doc:"WhatsApp Cloud API phone number id (sender)."`
	WhatsAppAccessToken      string `json:"whatsapp_access_token" max:"4096" secret:"true" default:"" doc:"WhatsApp Cloud API access token (system user token)."`
	WhatsAppTemplateLanguage string `json:"whatsapp_template_language" max:"16" default:"en" doc:"Language code of approved WhatsApp templates (e.g. bn, en, en_US)."`
	GraphAPIVersion          string `json:"graph_api_version" pattern:"^v[0-9]{1,2}\\.[0-9]{1,2}$" doc:"Meta Graph API version of messaging and onboarding (Send API, webhook subscriptions, token checks, WhatsApp registration, the Facebook Login dialog). A version Owletly does not know, or one Meta has retired, is refused (meta.md §2)."`
	MarketingAPIVersion      string `json:"marketing_api_version" pattern:"^v[0-9]{1,2}\\.[0-9]{1,2}$" doc:"Meta Marketing API version of the Conversions API. Marketing versions live about 12 months (Graph about 2 years): move it once a year. A version Owletly does not know, or one Meta has retired, is refused (meta.md §2)."`
	GraphAPIBaseURL          string `json:"graph_api_base_url" max:"200" pattern:"^(https://[^\\s?#]+|http://(localhost|127\\.0\\.0\\.1)(:[0-9]{1,5})?)$" doc:"Meta Graph API base URL (https; http only for a loopback mock in development)."`
	ReengageOnSeasonStart    bool   `json:"reengage_on_season_start" default:"true" doc:"When a seasonal product's season is about to start (stock.season.starting), draft a broadcast to past buyers of its category."`
	SeasonBroadcastTemplate  string `json:"season_broadcast_template" max:"120" default:"" doc:"Approved WhatsApp template for season re-engagement drafts (needed to reach WhatsApp customers outside the 24-hour window)."`
	NotifyOrderUpdates       bool   `json:"notify_order_updates" default:"true" doc:"Message customers when their order is received, dispatched, delivered or cancelled."`
	OrderUpdateTemplate      string `json:"order_update_template" max:"120" default:"" doc:"Approved WhatsApp template for order updates outside the 24-hour window (one body parameter: the text)."`
	DeliverVouchers          bool   `json:"deliver_vouchers" default:"true" doc:"Send owlKEEPER Play voucher codes to the winner in chat (play.voucher.issued)."`
	CommentPrivateReply      bool   `json:"comment_private_reply" default:"true" doc:"Answer new comments on posts with a private message (Meta Private Replies)."`
	CheckoutLinkTTLHours     int    `json:"checkout_link_ttl_hours" min:"0" max:"720" default:"0" doc:"Lifetime of checkout links the agent sends (0 = the checkout module's default)."`
	MessagingWindowHours     int    `json:"messaging_window_hours" min:"1" default:"24" doc:"Meta customer-service window in hours: at most 24 (Meta policy; a shorter window only makes Owletly stricter)."`
	MaxInboundPerMinute      int    `json:"max_inbound_per_minute" min:"0" max:"600" default:"20" doc:"Per-conversation AI rate limit: messages beyond this per minute are stored but not answered by the AI (0 = no limit)."`
	PicksCount               int    `json:"picks_count" min:"0" max:"5" default:"3" doc:"Top / seasonal picks shown with a greeting (0 = none)."`
	DeliveryETA              string `json:"delivery_eta" max:"120" default:"" doc:"Delivery time the agent may quote (e.g. '1-2 days inside Dhaka, 3-5 days outside'). Empty = never stated."`
	BroadcastBatchSize       int    `json:"broadcast_batch_size" min:"1" max:"1000" default:"50" doc:"Messages sent per broadcast job run (the job re-queues itself until done)."`
	MessageRetentionDays     int    `json:"message_retention_days" min:"30" max:"3650" default:"730" doc:"Delete messages of conversations inactive for longer than this (security.md §6.3)."`
	// One-click Meta connect (ADR-0025 §4) and the Conversions API.
	MetaAppID              string `json:"meta_app_id" pattern:"^([0-9]{5,32})?$" default:"" doc:"Development fallback for Owletly's Meta app id (operator, global) while OWLETLY_META_APP_ID is not set; the app secret is never a setting (OWLETLY_META_APP_SECRET, D-1676)."`
	MetaLoginConfigID      string `json:"meta_login_config_id" pattern:"^([0-9]{5,32})?$" default:"" doc:"Facebook Login for Business configuration id for Pages + Instagram (permissions in kb/architecture/integrations/meta.md, App Review checklist)."`
	WhatsAppSignupConfigID string `json:"whatsapp_signup_config_id" pattern:"^([0-9]{5,32})?$" default:"" doc:"WhatsApp Embedded Signup v4 configuration id (Tech Provider). Development fallback: the configuration ids set in connect (connect.set_app_extras for meta_catalog) win when set."`
	MetaPublicBaseURL      string `json:"meta_public_base_url" max:"200" pattern:"^(https?://[^\\s?#]+)?$" default:"" doc:"Public origin serving /public/v1 of owletly-core (the simulator's TEST consent page, the data deletion status page). Empty = connect's callback_base_url, else owletly-core's public API origin (OWLETLY_PUBLIC_API_URL)."`
	MetaCheckIntervalHours int    `json:"meta_check_interval_hours" min:"1" max:"168" default:"6" doc:"How often connected Meta assets are checked (token validity and expiry, webhook subscription, WhatsApp registration); missing subscriptions are repaired."`
	CAPIMode               string `json:"capi_mode" enum:"off,meta_sources,all_orders" default:"meta_sources" doc:"Conversions API consent: off; meta_sources (default) = only orders and leads that came from a Meta ad, post or conversation; all_orders = every Owletly order except marketplace imports (another platform's buyers are never shared with Meta)."`
	CAPIPurchaseOn         string `json:"capi_purchase_on" enum:"placed,confirmed" default:"confirmed" doc:"When an order counts as a Purchase: placed (pending verification) or confirmed (ready for dispatch: verified, advance paid; default)."`
	CAPIDatasetID          string `json:"capi_dataset_id" pattern:"^([0-9]{5,32})?$" default:"" doc:"Dataset (pixel) id for orders that did not come from a conversation (ad or post links). Empty = the connected page's dataset."`
	CAPITestEventCode      string `json:"capi_test_event_code" max:"40" default:"" doc:"Conversions API test_event_code (Events Manager → Test events). Use in development only; events with it do not count."`
	CAPIDefaultCountryCode string `json:"capi_default_country_code" pattern:"^[0-9]{1,3}$" default:"880" doc:"Country calling code added to national phone numbers before hashing (880 = Bangladesh)."`
	// MetaAppSource says where the Meta app came from (not a setting): the server environment, or closer's own
	// meta_app_id setting (a development fallback for the public id alone; it has no secret).
	MetaAppSource string `json:"-"`
}

// ReplyMode is the owletly-brain reply mode: templates only unless the tenant enabled the LLM (D-058).
func (s Settings) ReplyMode() string {
	if s.LLMEnabled {
		return "auto"
	}
	return "template"
}

// MetaCredentials are the Graph credentials for channel ch (live adapters).
func (s Settings) MetaCredentials(ch string) map[string]string {
	c := map[string]string{channel.CredGraphVersion: s.GraphAPIVersion, channel.CredGraphBase: s.GraphAPIBaseURL}
	if s.MetaAppSecret != "" {
		c[channel.CredAppSecret] = s.MetaAppSecret
	}
	switch ch {
	case channel.WhatsApp:
		c[channel.CredAccessToken] = s.WhatsAppAccessToken
		c[channel.CredPhoneNumberID] = s.WhatsAppPhoneNumberID
	default:
		c[channel.CredAccessToken] = s.MetaPageAccessToken
	}
	return c
}

// settingsSpec is the manifest's settings: Settings, with the Meta API pins and checks of the integrations and the
// messaging window's cap (Meta policy).
func settingsSpec() module.SettingsSpec {
	return module.SettingsOf[Settings](
		settings.Merge("graph_api_version", map[string]any{"x-check": metaapi.CheckGraph}),
		settings.Default("graph_api_version", channel.DefaultGraphVersion),
		settings.Merge("marketing_api_version", map[string]any{"x-check": metaapi.CheckMarketing}),
		settings.Default("marketing_api_version", metaapi.MarketingPin),
		settings.Default("graph_api_base_url", channel.DefaultGraphBase),
		settings.Merge("messaging_window_hours", map[string]any{"maximum": MaxMessagingWindowH}))
}

// settings decodes the tenant's effective settings (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	if cfg.MessagingWindowHours <= 0 || cfg.MessagingWindowHours > MaxMessagingWindowH { // a layer stored before the cap
		cfg.MessagingWindowHours = defaultMessagingWindowH
	}
	if cfg.GraphAPIVersion == "" {
		cfg.GraphAPIVersion = channel.DefaultGraphVersion
	}
	if cfg.MarketingAPIVersion == "" {
		cfg.MarketingAPIVersion = metaapi.MarketingPin
	}
	if cfg.GraphAPIBaseURL == "" {
		cfg.GraphAPIBaseURL = channel.DefaultGraphBase
	}
	if cfg.BroadcastBatchSize <= 0 {
		cfg.BroadcastBatchSize = 50
	}
	if cfg.MetaCheckIntervalHours <= 0 {
		cfg.MetaCheckIntervalHours = 6
	}
	if cfg.CAPIMode == "" {
		cfg.CAPIMode = CAPIModeMetaSources
	}
	if cfg.CAPIPurchaseOn == "" {
		cfg.CAPIPurchaseOn = "confirmed"
	}
	if cfg.CAPIDefaultCountryCode == "" {
		cfg.CAPIDefaultCountryCode = "880"
	}
	if err := s.overlayMetaApp(ctx, &cfg); err != nil {
		return cfg, err
	}
	if s.d != nil && s.d.Integr != nil {
		applyPlatformMeta(&cfg, s.d.Integr.Platform())
	}
	return cfg, nil
}

// applyPlatformMeta fills Owletly's Meta app from the server environment (OWLETLY_META_APP_ID and _APP_SECRET, both
// required, and _VERIFY_TOKEN; D-1676, read once into the integrations hub): the one place a platform credential
// lives, and it holds the whole app, so app_source platform_env never mixes sources. The secret and verify token
// come from nowhere else (a settings layer cannot carry them: json "-"); without the environment they stay empty and
// the simulator's public secret applies in simulator mode (webhookSecret), nothing in live mode.
func applyPlatformMeta(cfg *Settings, pc config.PlatformCredentials) {
	cfg.MetaAppSecret, cfg.MetaVerifyToken = "", ""
	if !pc.Configured(config.ProviderMeta) {
		return
	}
	cfg.MetaAppID, cfg.MetaAppSecret, cfg.MetaVerifyToken, cfg.MetaAppSource = pc.Meta.AppID, pc.Meta.AppSecret, pc.Meta.VerifyToken, metaAppFromEnv
}

// overlayMetaApp applies the public configuration of Owletly's one Meta app as connect keeps it (connect.set_app_extras
// for meta_catalog: Facebook Login for Business config_id, whatsapp_config_id; the app id itself is the environment's
// through connect's port). closer's own meta_app_id / meta_login_config_id / whatsapp_signup_config_id settings are
// the development fallback, used only while connect configures nothing (or is not installed). The secret and verify
// token never come from here: applyPlatformMeta reads them from the hub.
func (s *service) overlayMetaApp(ctx context.Context, cfg *Settings) error {
	if strings.TrimSpace(cfg.MetaAppID) != "" {
		cfg.MetaAppSource = metaAppFromSettings
	}
	p, err := ports.Get[contracts.MetaApp](s.d.Ports)
	if err != nil {
		return nil
	}
	app, ok, err := p.MetaAppConfig(ctx)
	if err != nil {
		return err
	}
	if !ok || app.AppID == "" {
		return nil
	}
	cfg.MetaAppID, cfg.MetaAppSource = app.AppID, metaAppFromEnv
	if app.LoginConfigID != "" {
		cfg.MetaLoginConfigID = app.LoginConfigID
	}
	if app.WhatsAppConfigID != "" {
		cfg.WhatsAppSignupConfigID = app.WhatsAppConfigID
	}
	return nil
}

// Where the Meta app came from (Settings.MetaAppSource).
const (
	metaAppFromSettings = "closer_settings" // the development fallback for the public app id alone
	metaAppFromEnv      = "platform_env"    // OWLETLY_META_* (D-1676)
)
