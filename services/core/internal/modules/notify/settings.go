package notify

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings are the notify module settings (ops edits them globally; the per-workspace layer may change only the
// quiet-hour defaults, the alert threshold and the SMS daily cap). Transport credentials are NOT settings: they come
// from the server's environment (messaging.Config, kb/runbooks/email-and-sms.md §6).
type Settings struct {
	Email struct {
		FromName        string `json:"from_name" max:"80" default:"Owletly" doc:"Display name of the sender."`
		FromAddress     string `json:"from_address" max:"254" pattern:"^[^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+$" default:"no-reply@owletly.com" doc:"From address (a mailbox on our mail server; never a person's own)."`
		ReplyTo         string `json:"reply_to" max:"254" pattern:"^([^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+)?$" default:"support@owletly.com" doc:"Where replies go (support@)."`
		BounceAddress   string `json:"bounce_address" max:"254" pattern:"^([^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+)?$" default:"" doc:"Envelope sender for a relay that allows address extensions: each message is then sent as <local>+<message id>@. Empty (the default) = the From address itself, as the own mail server's sender-spoof protection requires (core's login may send only as no-reply@); bounces then return to no-reply@ and are matched by the original Message-ID."`
		SecurityAddress string `json:"security_address" max:"254" pattern:"^[^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+$" default:"security@owletly.com" doc:"Shown in two-step and password notices for \"this was not me\" reports."`
	} `json:"email" global:"true" doc:"Sender identity of every email (aligned with the DKIM domain of the mail server: owletly.com)."`
	ConsoleURL string `json:"console_url" max:"200" pattern:"^(https?://[^\\s]+)?$" global:"true" default:"" doc:"Origin of the merchant console used in links (empty = derived from OWLETLY_PUBLIC_BASE_URL: pay.<domain> → app.<domain>)."`
	OpsURL     string `json:"ops_url" max:"200" pattern:"^(https?://[^\\s]+)?$" global:"true" default:"" doc:"Origin of the ops console used in team mail (empty = derived: ops.<domain>)."`
	// SMSRoutes lists the SMS providers to try, in order, per destination country ("BD", "AU", "default").
	SMSRoutes map[string][]string `json:"sms_routes" global:"true" doc:"SMS providers to try in order, per destination: BD, AU or default. Only providers configured on the server are used; the simulator is used when none is. android is the alpha-only phone gateway (refused in live mode)."`
	Limits    struct {
		EmailPerRecipientPerHour int `json:"email_per_recipient_per_hour" min:"1" max:"1000" global:"true" default:"30" doc:"Emails one address may receive per hour."`
		SMSPerRecipientPerHour   int `json:"sms_per_recipient_per_hour" min:"1" max:"100" global:"true" default:"5" doc:"SMS one number may receive per hour."`
		SMSPerTenantPerDay       int `json:"sms_per_tenant_per_day" min:"0" max:"10000" default:"50" doc:"SMS one workspace may cause per day (cost guard)."`
		EmailGlobalPerMinute     int `json:"email_global_per_minute" min:"1" max:"10000" global:"true" default:"30" doc:"Emails the whole server sends per minute (IP warm-up: raise slowly)."`
		SMSGlobalPerMinute       int `json:"sms_global_per_minute" min:"1" max:"10000" global:"true" default:"20" doc:"SMS the whole server sends per minute."`
		PhoneCodesPerHour        int `json:"phone_codes_per_hour" min:"1" max:"20" global:"true" default:"3" doc:"Verification codes one member may request per hour."`
	} `json:"limits" doc:"Rate limits. A message over a limit waits (it is never dropped); a burst of alerts is also de-duplicated per event."`
	QuietHours struct {
		Start string `json:"start" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" default:"22:00" doc:"HH:MM"`
		End   string `json:"end" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" default:"09:00" doc:"HH:MM"`
	} `json:"quiet_hours" doc:"Default quiet hours in the workspace's time zone (members may change theirs): SMS (and, if a member asks, alert emails) wait until the end. Account messages are never held."`
	SyncFailureAlertAfter    int  `json:"sync_failure_alert_after" min:"1" max:"100" default:"3" doc:"Alert owners when a connection's sync has failed this many times in a row (once per connection per day)."`
	DeliverInvitations       bool `json:"deliver_invitations" global:"true" default:"true" doc:"Email new accounts' one-time passwords (identity's invitations). Off: identity shows the password to the operator once, as before (A-27)."`
	InvitationTimeoutSeconds int  `json:"invitation_timeout_seconds" min:"3" max:"60" global:"true" default:"15" doc:"How long identity waits for the mail server to accept an invitation before showing the password instead."`
	MaxAttempts              int  `json:"max_attempts" min:"1" max:"20" global:"true" default:"8" doc:"Delivery attempts before a message is marked failed (exponential backoff up to an hour)."`
	Feedback                 struct {
		ForwardTo        string `json:"forward_to" max:"254" pattern:"^([^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+)?$" default:"support@owletly.com" doc:"Team address every report is copied to (empty = no copy)."`
		DigestTo         string `json:"digest_to" max:"254" pattern:"^([^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+)?$" default:"support@owletly.com" doc:"Address of the daily digest of open reports (empty = no digest)."`
		DigestHourDhaka  int    `json:"digest_hour_dhaka" min:"0" max:"23" default:"10" doc:"Hour (Dhaka time) the digest goes out; on-call runs 10:00-22:00 (A-20)."`
		MaxScreenshotKB  int    `json:"max_screenshot_kb" min:"64" max:"8192" default:"2048" doc:"Largest screenshot accepted, KiB."`
		PerUserPerHour   int    `json:"per_user_per_hour" min:"1" max:"200" default:"20" doc:"Reports one person may send per hour."`
		ForwardChat      bool   `json:"forward_chat" default:"true" doc:"Also post each report to the team chat (Telegram / Slack, when the server configures one)."`
		ScreenshotWindow int    `json:"screenshot_window_minutes" min:"1" max:"1440" default:"60" doc:"How long after sending a report its author may attach the screenshot."`
		// automatic triage (D-1127, triage.go)
		OncallTo                   string                  `json:"oncall_to" max:"254" pattern:"^([^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+)?$" default:"" doc:"The on-call alert address: high-severity clusters are escalated here at once (a team's own oncall_to wins; empty = forward_to)."`
		OncallPhones               []string                `json:"oncall_phones" max:"4" unique:"true" elem.pattern:"^\\+?[0-9 -]{8,20}$" default:"" doc:"On-call phones texted for critical escalations only (a blocker, or a security or data-loss report), any hour; high ones go by email and chat."`
		Teams                      map[string]FeedbackTeam `json:"teams" default:""`
		Routing                    map[string]string       `json:"routing" default:"" doc:"Send an area to another team than its product's (area → team)."`
		ClusterSimilarityPercent   int                     `json:"cluster_similarity_percent" min:"20" max:"95" default:"45" doc:"How similar (local text similarity, %) a report must be to join a cluster of the same area and kind."`
		DuplicateSimilarityPercent int                     `json:"duplicate_similarity_percent" min:"50" max:"100" default:"85" doc:"Above this similarity (%) a report is a duplicate of an earlier one."`
		CrossAreaSimilarityPercent int                     `json:"cross_area_similarity_percent" min:"30" max:"100" default:"70" doc:"Similarity (%) a report needs to join a cluster of another area."`
		ClusterWindowDays          int                     `json:"cluster_window_days" min:"1" max:"365" default:"30" doc:"Reports join open clusters seen within this many days."`
		WidespreadReporters        int                     `json:"widespread_reporters" min:"2" max:"100" default:"3" doc:"A problem reported by this many different testers is at least high severity."`
	} `json:"feedback" global:"true" doc:"In-app feedback (A-19): where reports go and the daily digest for the person sorting them."`
	Retention struct {
		MessagesDays    int `json:"messages_days" min:"7" max:"3650" default:"180" doc:"Delivery records older than this are deleted."`
		FeedbackDays    int `json:"feedback_days" min:"30" max:"3650" default:"365" doc:"Closed reports older than this are deleted."`
		ScreenshotsDays int `json:"screenshots_days" min:"7" max:"3650" default:"90" doc:"Screenshots older than this are deleted (the report stays)."`
	} `json:"retention" global:"true"`
}

func str(desc string, extra map[string]any) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

var providerEnum = []any{"simulator", "sslwireless", "alphasms", "twilio", "android"}

// settingsSpec is the manifest's settings: Settings, with the SMS routes per destination, the feedback teams and the
// areas a report can be routed from.
func settingsSpec() module.SettingsSpec {
	route := map[string]any{"type": "array", "maxItems": 5, "uniqueItems": true, "items": map[string]any{"type": "string", "enum": providerEnum}}
	return module.SettingsOf[Settings](
		settings.Merge("sms_routes", map[string]any{"additionalProperties": false,
			"properties": map[string]any{"BD": route, "AU": route, "default": route}}),
		settings.Default("sms_routes", map[string]any{"BD": []any{"sslwireless", "alphasms", "android"}, "AU": []any{"twilio"},
			"default": []any{"twilio"}}),
		settings.Node("feedback.teams", feedbackTeamsSchema()),
		settings.Merge("feedback.routing", map[string]any{"propertyNames": map[string]any{"enum": areaEnum()},
			"additionalProperties": map[string]any{"type": "string", "enum": teamEnum()}}))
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
