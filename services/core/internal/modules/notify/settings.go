package notify

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// Settings are the notify module settings (ops edits them globally; the per-workspace layer may change only the
// quiet-hour defaults, the alert threshold and the SMS daily cap). Transport credentials are NOT settings: they come
// from the server's environment (messaging.Config, kb/runbooks/email-and-sms.md §6).
type Settings struct {
	Email struct {
		FromName        string `json:"from_name"`
		FromAddress     string `json:"from_address"`
		ReplyTo         string `json:"reply_to"`
		BounceAddress   string `json:"bounce_address"`
		SecurityAddress string `json:"security_address"`
	} `json:"email"`
	ConsoleURL string `json:"console_url"`
	OpsURL     string `json:"ops_url"`
	// SMSRoutes lists the SMS providers to try, in order, per destination country ("BD", "AU", "default").
	SMSRoutes map[string][]string `json:"sms_routes"`
	Limits    struct {
		EmailPerRecipientPerHour int `json:"email_per_recipient_per_hour"`
		SMSPerRecipientPerHour   int `json:"sms_per_recipient_per_hour"`
		SMSPerTenantPerDay       int `json:"sms_per_tenant_per_day"`
		EmailGlobalPerMinute     int `json:"email_global_per_minute"`
		SMSGlobalPerMinute       int `json:"sms_global_per_minute"`
		PhoneCodesPerHour        int `json:"phone_codes_per_hour"`
	} `json:"limits"`
	QuietHours struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"quiet_hours"`
	SyncFailureAlertAfter    int  `json:"sync_failure_alert_after"`
	DeliverInvitations       bool `json:"deliver_invitations"`
	InvitationTimeoutSeconds int  `json:"invitation_timeout_seconds"`
	MaxAttempts              int  `json:"max_attempts"`
	Feedback                 struct {
		ForwardTo        string `json:"forward_to"`
		DigestTo         string `json:"digest_to"`
		DigestHourDhaka  int    `json:"digest_hour_dhaka"`
		MaxScreenshotKB  int    `json:"max_screenshot_kb"`
		PerUserPerHour   int    `json:"per_user_per_hour"`
		ForwardChat      bool   `json:"forward_chat"`
		ScreenshotWindow int    `json:"screenshot_window_minutes"`
		// automatic triage (D-1127, triage.go)
		OncallTo                   string                  `json:"oncall_to"`
		OncallPhones               []string                `json:"oncall_phones"`
		Teams                      map[string]FeedbackTeam `json:"teams"`
		Routing                    map[string]string       `json:"routing"`
		ClusterSimilarityPercent   int                     `json:"cluster_similarity_percent"`
		DuplicateSimilarityPercent int                     `json:"duplicate_similarity_percent"`
		CrossAreaSimilarityPercent int                     `json:"cross_area_similarity_percent"`
		ClusterWindowDays          int                     `json:"cluster_window_days"`
		WidespreadReporters        int                     `json:"widespread_reporters"`
	} `json:"feedback"`
	Retention struct {
		MessagesDays    int `json:"messages_days"`
		FeedbackDays    int `json:"feedback_days"`
		ScreenshotsDays int `json:"screenshots_days"`
	} `json:"retention"`
}

func str(desc string, extra map[string]any) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func integer(desc string, min, max int, extra ...map[string]any) map[string]any {
	m := map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
	for _, e := range extra {
		for k, v := range e {
			m[k] = v
		}
	}
	return m
}

var globalOnly = map[string]any{"x-global-only": true}

const (
	emailPattern = `^[^@\s<>]+@[^@\s<>]+\.[^@\s<>]+$`
	hhmmPattern  = `^([01][0-9]|2[0-3]):[0-5][0-9]$`
	urlPattern   = `^(https?://[^\s]+)?$`
)

var providerEnum = []any{"simulator", "sslwireless", "alphasms", "twilio", "android"}

var settingsSchema = map[string]any{
	"type": "object", "additionalProperties": false,
	"properties": map[string]any{
		"email": map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
			"description": "Sender identity of every email (aligned with the DKIM domain of the mail server: owletly.com).",
			"properties": map[string]any{
				"from_name":        str("Display name of the sender.", map[string]any{"maxLength": 80}),
				"from_address":     str("From address (a mailbox on our mail server; never a person's own).", map[string]any{"pattern": emailPattern, "maxLength": 254}),
				"reply_to":         str("Where replies go (support@).", map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254}),
				"bounce_address":   str("Envelope sender for a relay that allows address extensions: each message is then sent as <local>+<message id>@. Empty (the default) = the From address itself, as the own mail server's sender-spoof protection requires (core's login may send only as no-reply@); bounces then return to no-reply@ and are matched by the original Message-ID.", map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254}),
				"security_address": str("Shown in two-step and password notices for \"this was not me\" reports.", map[string]any{"pattern": emailPattern, "maxLength": 254}),
			}},
		"console_url": str("Origin of the merchant console used in links (empty = derived from OWLETLY_PUBLIC_BASE_URL: pay.<domain> → app.<domain>).", map[string]any{"pattern": urlPattern, "maxLength": 200, "x-global-only": true}),
		"ops_url":     str("Origin of the ops console used in team mail (empty = derived: ops.<domain>).", map[string]any{"pattern": urlPattern, "maxLength": 200, "x-global-only": true}),
		"sms_routes": map[string]any{"type": "object", "x-global-only": true,
			"description":          "SMS providers to try in order, per destination: BD, AU or default. Only providers configured on the server are used; the simulator is used when none is. android is the alpha-only phone gateway (refused in live mode).",
			"additionalProperties": false,
			"properties": map[string]any{
				"BD":      map[string]any{"type": "array", "maxItems": 5, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": providerEnum}},
				"AU":      map[string]any{"type": "array", "maxItems": 5, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": providerEnum}},
				"default": map[string]any{"type": "array", "maxItems": 5, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": providerEnum}},
			}},
		"limits": map[string]any{"type": "object", "additionalProperties": false,
			"description": "Rate limits. A message over a limit waits (it is never dropped); a burst of alerts is also de-duplicated per event.",
			"properties": map[string]any{
				"email_per_recipient_per_hour": integer("Emails one address may receive per hour.", 1, 1000, globalOnly),
				"sms_per_recipient_per_hour":   integer("SMS one number may receive per hour.", 1, 100, globalOnly),
				"sms_per_tenant_per_day":       integer("SMS one workspace may cause per day (cost guard).", 0, 10000),
				"email_global_per_minute":      integer("Emails the whole server sends per minute (IP warm-up: raise slowly).", 1, 10000, globalOnly),
				"sms_global_per_minute":        integer("SMS the whole server sends per minute.", 1, 10000, globalOnly),
				"phone_codes_per_hour":         integer("Verification codes one member may request per hour.", 1, 20, globalOnly),
			}},
		"quiet_hours": map[string]any{"type": "object", "additionalProperties": false,
			"description": "Default quiet hours in the workspace's time zone (members may change theirs): SMS (and, if a member asks, alert emails) wait until the end. Account messages are never held.",
			"properties": map[string]any{
				"start": str("HH:MM", map[string]any{"pattern": hhmmPattern}),
				"end":   str("HH:MM", map[string]any{"pattern": hhmmPattern}),
			}},
		"sync_failure_alert_after":   integer("Alert owners when a connection's sync has failed this many times in a row (once per connection per day).", 1, 100),
		"deliver_invitations":        map[string]any{"type": "boolean", "x-global-only": true, "description": "Email new accounts' one-time passwords (identity's invitations). Off: identity shows the password to the operator once, as before (A-27)."},
		"invitation_timeout_seconds": integer("How long identity waits for the mail server to accept an invitation before showing the password instead.", 3, 60, globalOnly),
		"max_attempts":               integer("Delivery attempts before a message is marked failed (exponential backoff up to an hour).", 1, 20, globalOnly),
		"feedback": map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
			"description": "In-app feedback (A-19): where reports go and the daily digest for the person sorting them.",
			"properties": map[string]any{
				"forward_to":                str("Team address every report is copied to (empty = no copy).", map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254}),
				"digest_to":                 str("Address of the daily digest of open reports (empty = no digest).", map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254}),
				"digest_hour_dhaka":         integer("Hour (Dhaka time) the digest goes out; on-call runs 10:00-22:00 (A-20).", 0, 23),
				"max_screenshot_kb":         integer("Largest screenshot accepted, KiB.", 64, 8192),
				"per_user_per_hour":         integer("Reports one person may send per hour.", 1, 200),
				"forward_chat":              map[string]any{"type": "boolean", "description": "Also post each report to the team chat (Telegram / Slack, when the server configures one)."},
				"screenshot_window_minutes": integer("How long after sending a report its author may attach the screenshot.", 1, 1440),
				// automatic triage (D-1127: no named sorter)
				"oncall_to": str("The on-call alert address: high-severity clusters are escalated here at once (a team's own oncall_to wins; empty = forward_to).",
					map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254}),
				"oncall_phones": map[string]any{"type": "array", "maxItems": 4, "uniqueItems": true,
					"description": "On-call phones texted for critical escalations only (a blocker, or a security or data-loss report), any hour; high ones go by email and chat.",
					"items":       map[string]any{"type": "string", "pattern": `^\+?[0-9 -]{8,20}$`}},
				"teams": feedbackTeamsSchema(),
				"routing": map[string]any{"type": "object", "description": "Send an area to another team than its product's (area → team).",
					"propertyNames": map[string]any{"enum": areaEnum()}, "additionalProperties": map[string]any{"type": "string", "enum": teamEnum()}},
				"cluster_similarity_percent":    integer("How similar (local text similarity, %) a report must be to join a cluster of the same area and kind.", 20, 95),
				"duplicate_similarity_percent":  integer("Above this similarity (%) a report is a duplicate of an earlier one.", 50, 100),
				"cross_area_similarity_percent": integer("Similarity (%) a report needs to join a cluster of another area.", 30, 100),
				"cluster_window_days":           integer("Reports join open clusters seen within this many days.", 1, 365),
				"widespread_reporters":          integer("A problem reported by this many different testers is at least high severity.", 2, 100),
			}},
		"retention": map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
			"properties": map[string]any{
				"messages_days":    integer("Delivery records older than this are deleted.", 7, 3650),
				"feedback_days":    integer("Closed reports older than this are deleted.", 30, 3650),
				"screenshots_days": integer("Screenshots older than this are deleted (the report stays).", 7, 3650),
			}},
	},
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"email": map[string]any{"from_name": "Owletly", "from_address": "no-reply@owletly.com", "reply_to": "support@owletly.com",
			"bounce_address": "", "security_address": "security@owletly.com"},
		"console_url": "",
		"ops_url":     "",
		"sms_routes":  map[string]any{"BD": []any{"sslwireless", "alphasms", "android"}, "AU": []any{"twilio"}, "default": []any{"twilio"}},
		"limits": map[string]any{"email_per_recipient_per_hour": 30, "sms_per_recipient_per_hour": 5, "sms_per_tenant_per_day": 50,
			"email_global_per_minute": 30, "sms_global_per_minute": 20, "phone_codes_per_hour": 3},
		"quiet_hours":                map[string]any{"start": "22:00", "end": "09:00"},
		"sync_failure_alert_after":   3,
		"deliver_invitations":        true,
		"invitation_timeout_seconds": 15,
		"max_attempts":               8,
		"feedback": map[string]any{"forward_to": "support@owletly.com", "digest_to": "support@owletly.com", "digest_hour_dhaka": 10,
			"max_screenshot_kb": 2048, "per_user_per_hour": 20, "forward_chat": true, "screenshot_window_minutes": 60,
			"oncall_to": "", "oncall_phones": []any{}, "teams": map[string]any{}, "routing": map[string]any{},
			"cluster_similarity_percent": 45, "duplicate_similarity_percent": 85, "cross_area_similarity_percent": 70,
			"cluster_window_days": 30, "widespread_reporters": 3},
		"retention": map[string]any{"messages_days": 180, "feedback_days": 365, "screenshots_days": 90},
	}
}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) Settings {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		s.d.Log.Warn("notify: settings unreadable; using defaults", "err", err)
		_ = decodeDefaults(&cfg)
	}
	return cfg
}

// consoleURL is the merchant console's origin: the setting, else derived from the public base URL
// (https://pay.<domain> → https://app.<domain>), else the dev console.
func (s *service) consoleURL(cfg Settings) string {
	if u := strings.TrimRight(cfg.ConsoleURL, "/"); u != "" {
		return u
	}
	return deriveHost(s.d.Config.PublicBaseURL, "app", "http://localhost:5173")
}

// opsURL is the ops console's origin.
func (s *service) opsURL(cfg Settings) string {
	if u := strings.TrimRight(cfg.OpsURL, "/"); u != "" {
		return u
	}
	return deriveHost(s.d.Config.PublicBaseURL, "ops", "http://localhost:5174")
}

// deriveHost swaps the first label of base's host ("pay") for label; local or unparsable bases give fallback.
func deriveHost(base, label, fallback string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fallback
	}
	host := u.Hostname()
	if host == "localhost" || host == "127.0.0.1" || !strings.Contains(host, ".") {
		return fallback
	}
	parts := strings.SplitN(host, ".", 2)
	if parts[0] == "pay" || parts[0] == "api" || parts[0] == "app" || parts[0] == "ops" {
		host = label + "." + parts[1]
	} else {
		host = label + "." + host
	}
	if p := u.Port(); p != "" {
		host += ":" + p
	}
	return u.Scheme + "://" + host
}
