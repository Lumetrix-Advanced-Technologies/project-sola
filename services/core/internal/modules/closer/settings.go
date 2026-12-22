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
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// BusinessHours is when the merchant's team answers handed-off chats. The AI
// answers around the clock; outside these hours a handoff reply says when the
// team will be back (facts.support_hours) and the message is flagged.
type BusinessHours struct {
	Enabled  bool     `json:"enabled"`
	Timezone string   `json:"timezone"`
	Days     []string `json:"days"`  // sat sun mon tue wed thu fri
	Open     string   `json:"open"`  // HH:MM
	Close    string   `json:"close"` // HH:MM (exclusive)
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
	AutopilotDefault          bool          `json:"autopilot_default"`
	PersonaName               string        `json:"persona_name"`
	LLMModel                  string        `json:"llm_model"`
	LLMEnabled                bool          `json:"llm_enabled"`
	ReplyLanguages            []string      `json:"reply_languages"`
	DefaultLanguage           string        `json:"default_language"`
	InChatOrder               bool          `json:"in_chat_order"`
	CollectDetailsBeforeLink  bool          `json:"collect_details_before_link"`
	AskQuantity               bool          `json:"ask_quantity"`
	HandoffKeywords           []string      `json:"handoff_keywords"`
	MaxAITurnsBeforeHandoff   int           `json:"max_ai_turns_before_handoff"`
	MinConfidence             float64       `json:"min_confidence"`
	LowConfidenceHandoffAfter int           `json:"low_confidence_handoff_after"`
	BusinessHours             BusinessHours `json:"business_hours"`
	// MetaAppSecret and MetaVerifyToken are Owletly's Meta app's (OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN;
	// D-1676): read from the server environment through the integrations hub, never from a settings layer (json "-").
	MetaAppSecret            string `json:"-"`
	MetaVerifyToken          string `json:"-"`
	MetaPageAccessToken      string `json:"meta_page_access_token"`
	WhatsAppPhoneNumberID    string `json:"whatsapp_phone_number_id"`
	WhatsAppAccessToken      string `json:"whatsapp_access_token"`
	WhatsAppTemplateLanguage string `json:"whatsapp_template_language"`
	GraphAPIVersion          string `json:"graph_api_version"`
	MarketingAPIVersion      string `json:"marketing_api_version"`
	GraphAPIBaseURL          string `json:"graph_api_base_url"`
	ReengageOnSeasonStart    bool   `json:"reengage_on_season_start"`
	SeasonBroadcastTemplate  string `json:"season_broadcast_template"`
	NotifyOrderUpdates       bool   `json:"notify_order_updates"`
	OrderUpdateTemplate      string `json:"order_update_template"`
	DeliverVouchers          bool   `json:"deliver_vouchers"`
	CommentPrivateReply      bool   `json:"comment_private_reply"`
	CheckoutLinkTTLHours     int    `json:"checkout_link_ttl_hours"`
	MessagingWindowHours     int    `json:"messaging_window_hours"`
	MaxInboundPerMinute      int    `json:"max_inbound_per_minute"`
	PicksCount               int    `json:"picks_count"`
	DeliveryETA              string `json:"delivery_eta"`
	BroadcastBatchSize       int    `json:"broadcast_batch_size"`
	MessageRetentionDays     int    `json:"message_retention_days"`
	// One-click Meta connect (ADR-0025 §4) and the Conversions API.
	MetaAppID              string `json:"meta_app_id"`
	MetaLoginConfigID      string `json:"meta_login_config_id"`
	WhatsAppSignupConfigID string `json:"whatsapp_signup_config_id"`
	MetaPublicBaseURL      string `json:"meta_public_base_url"`
	MetaCheckIntervalHours int    `json:"meta_check_interval_hours"`
	CAPIMode               string `json:"capi_mode"`
	CAPIPurchaseOn         string `json:"capi_purchase_on"`
	CAPIDatasetID          string `json:"capi_dataset_id"`
	CAPITestEventCode      string `json:"capi_test_event_code"`
	CAPIDefaultCountryCode string `json:"capi_default_country_code"`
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

func boolP(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func intP(min, max int64, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func numP(min, max float64, desc string) map[string]any {
	return map[string]any{"type": "number", "minimum": min, "maximum": max, "description": desc}
}

func strP(max int, desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": max, "description": desc}
}

func secretP(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 4096, "writeOnly": true, "format": "password", "description": desc}
}

var languageEnum = []any{"bn", "en", "banglish"}

var hhmmPattern = "^([01][0-9]|2[0-3]):[0-5][0-9]$"

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"autopilot_default": boolP("New conversations start with the AI agent answering (autopilot). Agents can toggle it per conversation."),
		"persona_name": map[string]any{"type": "string", "minLength": 0, "maxLength": 40, "description": "The agent's name in replies (e.g. Nodi). " +
			"Empty (default) = \"<your shop name> assistant\": the agent always speaks for your shop, never as Owletly (D-587)."},
		"llm_model": strP(80, "Optional model preference forwarded to owletly-brain as a hint. Empty = the model owletly-brain is configured with "+
			"(OWLETLY_BRAIN_LLM_MODEL; owletly-core never names a model, D-062)."),
		"llm_enabled": boolP("Allow customer text to reach the external LLM through owletly-brain (D-058, needs accepted data-processing terms). " +
			"Off: deterministic templates only."),
		"reply_languages":              map[string]any{"type": "array", "minItems": 1, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": languageEnum}, "description": "Languages the agent replies in; others fall back to default_language. Default bn + en: Banglish messages are answered in Bengali script (brand guidelines §10.2); add banglish to answer in Banglish."},
		"default_language":             map[string]any{"type": "string", "enum": languageEnum, "description": "Reply language when the customer's language is unknown or not allowed."},
		"in_chat_order":                boolP("When every detail is known, create and confirm the order inside the chat (after an explicit 'yes') instead of sending a checkout link."),
		"collect_details_before_link":  boolP("Ask for name, phone and address in chat before sending the checkout link (prefills the page). Off: send the link as soon as the items are clear."),
		"ask_quantity":                 boolP("Ask how many pieces when the customer did not say (off: assume 1)."),
		"handoff_keywords":             map[string]any{"type": "array", "maxItems": 50, "items": map[string]any{"type": "string", "minLength": 1, "maxLength": 40}, "description": "Words that hand the chat to a human immediately (whole-word match; Bengali by substring)."},
		"max_ai_turns_before_handoff":  intP(0, 200, "Hand off after this many AI replies in one conversation (0 = never)."),
		"min_confidence":               numP(0, 1, "Understanding below this confidence counts as low confidence."),
		"low_confidence_handoff_after": intP(0, 10, "Hand off after this many low-confidence messages in a row (0 = never)."),
		"business_hours": map[string]any{"type": "object", "additionalProperties": false, "description": "When the team answers handed-off chats.",
			"properties": map[string]any{
				"enabled":  map[string]any{"type": "boolean"},
				"timezone": map[string]any{"type": "string", "maxLength": 64},
				"days":     map[string]any{"type": "array", "uniqueItems": true, "items": map[string]any{"type": "string", "enum": []any{"sat", "sun", "mon", "tue", "wed", "thu", "fri"}}},
				"open":     map[string]any{"type": "string", "pattern": hhmmPattern},
				"close":    map[string]any{"type": "string", "pattern": hhmmPattern},
			}},
		"meta_page_access_token":     secretP("Page access token for the Messenger Send API, Instagram Messaging and Private Replies."),
		"whatsapp_phone_number_id":   strP(64, "WhatsApp Cloud API phone number id (sender)."),
		"whatsapp_access_token":      secretP("WhatsApp Cloud API access token (system user token)."),
		"whatsapp_template_language": strP(16, "Language code of approved WhatsApp templates (e.g. bn, en, en_US)."),
		"graph_api_version":          map[string]any{"type": "string", "pattern": "^v[0-9]{1,2}\\.[0-9]{1,2}$", "x-check": metaapi.CheckGraph, "description": "Meta Graph API version of messaging and onboarding (Send API, webhook subscriptions, token checks, WhatsApp registration, the Facebook Login dialog). A version Owletly does not know, or one Meta has retired, is refused (meta.md §2)."},
		"marketing_api_version":      map[string]any{"type": "string", "pattern": "^v[0-9]{1,2}\\.[0-9]{1,2}$", "x-check": metaapi.CheckMarketing, "description": "Meta Marketing API version of the Conversions API. Marketing versions live about 12 months (Graph about 2 years): move it once a year. A version Owletly does not know, or one Meta has retired, is refused (meta.md §2)."},
		"graph_api_base_url":         map[string]any{"type": "string", "pattern": "^(https://[^\\s?#]+|http://(localhost|127\\.0\\.0\\.1)(:[0-9]{1,5})?)$", "maxLength": 200, "description": "Meta Graph API base URL (https; http only for a loopback mock in development)."},
		"reengage_on_season_start":   boolP("When a seasonal product's season is about to start (stock.season.starting), draft a broadcast to past buyers of its category."),
		"season_broadcast_template":  strP(120, "Approved WhatsApp template for season re-engagement drafts (needed to reach WhatsApp customers outside the 24-hour window)."),
		"notify_order_updates":       boolP("Message customers when their order is received, dispatched, delivered or cancelled."),
		"order_update_template":      strP(120, "Approved WhatsApp template for order updates outside the 24-hour window (one body parameter: the text)."),
		"deliver_vouchers":           boolP("Send owlKEEPER Play voucher codes to the winner in chat (play.voucher.issued)."),
		"comment_private_reply":      boolP("Answer new comments on posts with a private message (Meta Private Replies)."),
		"checkout_link_ttl_hours":    intP(0, 720, "Lifetime of checkout links the agent sends (0 = the checkout module's default)."),
		"messaging_window_hours":     intP(1, MaxMessagingWindowH, "Meta customer-service window in hours: at most 24 (Meta policy; a shorter window only makes Owletly stricter)."),
		"max_inbound_per_minute":     intP(0, 600, "Per-conversation AI rate limit: messages beyond this per minute are stored but not answered by the AI (0 = no limit)."),
		"picks_count":                intP(0, 5, "Top / seasonal picks shown with a greeting (0 = none)."),
		"delivery_eta":               strP(120, "Delivery time the agent may quote (e.g. '1-2 days inside Dhaka, 3-5 days outside'). Empty = never stated."),
		"broadcast_batch_size":       intP(1, 1000, "Messages sent per broadcast job run (the job re-queues itself until done)."),
		"message_retention_days":     intP(30, 3650, "Delete messages of conversations inactive for longer than this (security.md §6.3)."),
		// one-click Meta connect (ADR-0025 §4): Owletly's Meta app. Its id, secret and verify token live in the server
		// environment (OWLETLY_META_*, D-1676); the public configuration ids are kept in connect (connect.set_app_extras
		// for meta_catalog) and win over these development fallbacks (overlayMetaApp).
		"meta_app_id":               map[string]any{"type": "string", "pattern": "^([0-9]{5,32})?$", "description": "Development fallback for Owletly's Meta app id (operator, global) while OWLETLY_META_APP_ID is not set; the app secret is never a setting (OWLETLY_META_APP_SECRET, D-1676)."},
		"meta_login_config_id":      map[string]any{"type": "string", "pattern": "^([0-9]{5,32})?$", "description": "Facebook Login for Business configuration id for Pages + Instagram (permissions in kb/architecture/integrations/meta.md, App Review checklist)."},
		"whatsapp_signup_config_id": map[string]any{"type": "string", "pattern": "^([0-9]{5,32})?$", "description": "WhatsApp Embedded Signup v4 configuration id (Tech Provider). Development fallback: the configuration ids set in connect (connect.set_app_extras for meta_catalog) win when set."},
		"meta_public_base_url":      map[string]any{"type": "string", "pattern": "^(https?://[^\\s?#]+)?$", "maxLength": 200, "description": "Public origin serving /public/v1 of owletly-core (the simulator's TEST consent page). Empty = a relative path on the console's origin."},
		"meta_check_interval_hours": intP(1, 168, "How often connected Meta assets are checked (token validity and expiry, webhook subscription, WhatsApp registration); missing subscriptions are repaired."),
		"capi_mode": map[string]any{"type": "string", "enum": []any{"off", "meta_sources", "all_orders"}, "description": "Conversions API consent: off; meta_sources (default) = only orders and leads that came from a Meta ad, post or conversation; " +
			"all_orders = every Owletly order except marketplace imports (another platform's buyers are never shared with Meta)."},
		"capi_purchase_on":          map[string]any{"type": "string", "enum": []any{"placed", "confirmed"}, "description": "When an order counts as a Purchase: placed (pending verification) or confirmed (ready for dispatch: verified, advance paid; default)."},
		"capi_dataset_id":           map[string]any{"type": "string", "pattern": "^([0-9]{5,32})?$", "description": "Dataset (pixel) id for orders that did not come from a conversation (ad or post links). Empty = the connected page's dataset."},
		"capi_test_event_code":      strP(40, "Conversions API test_event_code (Events Manager → Test events). Use in development only; events with it do not count."),
		"capi_default_country_code": map[string]any{"type": "string", "pattern": "^[0-9]{1,3}$", "description": "Country calling code added to national phone numbers before hashing (880 = Bangladesh)."},
	},
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"autopilot_default": true,
		"persona_name":      "", // empty: "<shop name> assistant" (personaName)
		"llm_model":         "",
		"llm_enabled":       false,
		// brand guidelines §10.2: Banglish in → Bengali script out unless the merchant adds "banglish"
		"reply_languages":              []any{"bn", "en"},
		"default_language":             "bn",
		"in_chat_order":                false,
		"collect_details_before_link":  true,
		"ask_quantity":                 false,
		"handoff_keywords":             []any{"human", "agent", "manager", "manush", "মানুষ", "অভিযোগ", "complain"},
		"max_ai_turns_before_handoff":  12,
		"min_confidence":               0.45,
		"low_confidence_handoff_after": 2,
		"business_hours": map[string]any{"enabled": true, "timezone": "Asia/Dhaka",
			"days": []any{"sat", "sun", "mon", "tue", "wed", "thu"}, "open": "10:00", "close": "20:00"},
		"meta_page_access_token":     "",
		"whatsapp_phone_number_id":   "",
		"whatsapp_access_token":      "",
		"whatsapp_template_language": "en",
		"graph_api_version":          channel.DefaultGraphVersion,
		"marketing_api_version":      metaapi.MarketingPin,
		"graph_api_base_url":         channel.DefaultGraphBase,
		"reengage_on_season_start":   true,
		"season_broadcast_template":  "",
		"notify_order_updates":       true,
		"order_update_template":      "",
		"deliver_vouchers":           true,
		"comment_private_reply":      true,
		"checkout_link_ttl_hours":    0,
		"messaging_window_hours":     24,
		"max_inbound_per_minute":     20,
		"picks_count":                3,
		"delivery_eta":               "",
		"broadcast_batch_size":       50,
		"message_retention_days":     730,
		"meta_app_id":                "",
		"meta_login_config_id":       "",
		"whatsapp_signup_config_id":  "",
		"meta_public_base_url":       "",
		"meta_check_interval_hours":  6,
		"capi_mode":                  "meta_sources",
		"capi_purchase_on":           "confirmed",
		"capi_dataset_id":            "",
		"capi_test_event_code":       "",
		"capi_default_country_code":  "880",
	}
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
