package notify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// ModuleID is the module id (URLs /v1/notify, /hooks/notify, /public/v1/notify; schema notify; events notify.*).
const ModuleID = "notify"

// Channels.
const (
	ChannelEmail = "email"
	ChannelSMS   = "sms"
)

// NotifyCategory is one of the constants below.
type NotifyCategory = string

// Categories: what a message is about. account is mandatory (invitations, password and two-step notices, phone
// codes, test messages); the others follow each person's preferences.
const (
	CatAccount                 = "account"
	CatAlerts   NotifyCategory = "alerts"   // connect oversell, failed syncs, broken connections, disabled webhooks, shield refunds owed, generic alerts
	CatBilling  NotifyCategory = "billing"  // invoices, overdue and suspension reminders, failed payments
	CatPrivacy  NotifyCategory = "privacy"  // privacy request confirmations
	CatFeedback NotifyCategory = "feedback" // updates on a person's own feedback
	CatTeam                    = "team"     // the Owletly team's own mail (feedback copies, the daily digest): never to customers
)

// Message statuses.
const (
	StatusQueued     = "queued"     // waiting for the delivery job (also held for quiet hours: not_before)
	StatusSending    = "sending"    // a delivery attempt is running
	StatusSent       = "sent"       // the transport accepted it (our mail server, the SMS route)
	StatusDelivered  = "delivered"  // a delivery receipt confirmed it (SMS)
	StatusFailed     = "failed"     // permanently refused or out of attempts
	StatusSuppressed = "suppressed" // the address is on the suppression list
	StatusSkipped    = "skipped"    // the channel is off, the person opted out, or no transport exists
	StatusSimulated  = "simulated"  // the simulator transport took it: nothing left the server
	StatusBounced    = "bounced"    // a bounce report came back after it was sent
	StatusComplained = "complained" // the recipient reported it as spam
)

// Feedback statuses, kinds, severities and apps.
var (
	FeedbackStatuses   = []string{"new", "triaged", "in_progress", "fixed", "released", "resolved", "wont_fix", "duplicate"}
	FeedbackKinds      = []string{"bug", "idea", "question", "praise", "other"}
	FeedbackSeverities = []string{"low", "normal", "high", "blocker"}
	FeedbackApps       = []string{"console", "ops", "checkout", "api"}
)

func oneOf(v string, set []string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// Message is one email or SMS (notify.messages).
type Message struct {
	ID              uuid.UUID  `json:"id"`
	TenantID        *uuid.UUID `json:"tenant_id,omitempty"`
	Channel         string     `json:"channel"`
	Template        string     `json:"template"`
	Category        string     `json:"category"`
	Locale          string     `json:"locale"`
	Recipient       string     `json:"recipient"`
	RecipientUserID *uuid.UUID `json:"recipient_user_id,omitempty"`
	Subject         string     `json:"subject,omitempty"`
	BodyText        string     `json:"body_text,omitempty"`
	BodyHTML        string     `json:"-"`
	Status          string     `json:"status"`
	StatusReason    string     `json:"status_reason,omitempty"`
	Provider        string     `json:"provider,omitempty"`
	ProviderRef     string     `json:"-"`
	Segments        int        `json:"segments,omitempty"`
	Attempts        int        `json:"attempts"`
	DedupeKey       string     `json:"-"`
	NotBefore       *time.Time `json:"not_before,omitempty"`
	SourceEvent     string     `json:"source_event,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	SentAt          *time.Time `json:"sent_at,omitempty"`
	DeliveredAt     *time.Time `json:"delivered_at,omitempty"`
	recipientHash   string
	// links are the template's Links values (notify.messages.links): never listed, put into the body when it is sent
	// (sendable) and dropped once the message is final.
	links map[string]string
}

// sendable is m as it leaves: its Links values in place of the stored copy's placeholders.
func (m Message) sendable() Message {
	if len(m.links) == 0 {
		return m
	}
	r := rendered{Subject: m.Subject, Text: m.BodyText, HTML: m.BodyHTML, SMS: m.BodyText}.withLinks(m.links)
	m.Subject, m.BodyText, m.BodyHTML = r.Subject, r.Text, r.HTML
	return m
}

// final reports a status the delivery job never touches again.
func final(status string) bool {
	switch status {
	case StatusQueued, StatusSending:
		return false
	}
	return true
}

// Preferences are one member's notification choices in one workspace (notify.preferences). A member without a row
// gets the defaults: every email category on, SMS off, quiet hours on with the workspace's defaults.
type Preferences struct {
	Email struct {
		Alerts   bool `json:"alerts"`
		Billing  bool `json:"billing"`
		Privacy  bool `json:"privacy"`
		Feedback bool `json:"feedback"`
	} `json:"email"`
	SMS struct {
		Alerts  bool `json:"alerts"`
		Billing bool `json:"billing"`
	} `json:"sms"`
	SMSPhone           string     `json:"sms_phone"`
	SMSPhoneVerifiedAt *time.Time `json:"sms_phone_verified_at,omitempty"`
	PendingPhone       string     `json:"pending_phone,omitempty"`
	QuietHours         struct {
		Enabled bool   `json:"enabled"`
		Start   string `json:"start"` // HH:MM in the workspace's time zone ("" = the workspace default)
		End     string `json:"end"`
		Email   bool   `json:"email"` // also hold alert and billing emails (SMS is always held)
	} `json:"quiet_hours"`
	UrgentBypass bool       `json:"urgent_bypass"`            // oversell alerts break through quiet hours
	Locale       string     `json:"locale" ts:"NotifyLocale"` // "" = the workspace's language
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`

	pendingCodeHash  string
	pendingExpiresAt *time.Time
	pendingAttempts  int
}

// DefaultPreferences are a member's preferences before they change anything.
func DefaultPreferences() Preferences {
	var p Preferences
	p.Email.Alerts, p.Email.Billing, p.Email.Privacy, p.Email.Feedback = true, true, true, true
	p.QuietHours.Enabled = true
	p.UrgentBypass = true
	return p
}

// wants reports whether the member accepts category on channel. account and team are mandatory (team mail never
// goes to members). SMS needs a verified phone.
func (p Preferences) wants(channel, category string) bool {
	switch channel {
	case ChannelEmail:
		switch category {
		case CatAccount, CatTeam:
			return true
		case CatAlerts:
			return p.Email.Alerts
		case CatBilling:
			return p.Email.Billing
		case CatPrivacy:
			return p.Email.Privacy
		case CatFeedback:
			return p.Email.Feedback
		}
	case ChannelSMS:
		if p.SMSPhone == "" || p.SMSPhoneVerifiedAt == nil {
			return false
		}
		switch category {
		case CatAlerts:
			return p.SMS.Alerts
		case CatBilling:
			return p.SMS.Billing
		}
	}
	return false
}

// optOutable reports whether a category may be turned off (and so carries an unsubscribe link).
func optOutable(category string) bool {
	switch category {
	case CatAlerts, CatBilling, CatPrivacy, CatFeedback:
		return true
	}
	return false
}

// --- quiet hours -------------------------------------------------------------------------------------------------

// parseHHMM parses "22:00" into minutes after midnight (clock.ParseHHMM: the helper moved to platform/clock so the
// autopilot's owner policies apply the same rule).
func parseHHMM(s string) (int, bool) { return clock.ParseHHMM(s) }

// quietUntil returns the end of the quiet window that contains now (in loc), or ok=false when now is outside it
// (clock.QuietUntil). The window may wrap past midnight (22:00-09:00). start == end means no quiet hours.
func quietUntil(now time.Time, loc *time.Location, start, end string) (time.Time, bool) {
	return clock.QuietUntil(now, loc, start, end)
}

// --- addresses ---------------------------------------------------------------------------------------------------

// normEmail lower-cases and validates an address ("" when invalid).
func normEmail(s string) string {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil || strings.ContainsAny(a.Address, " \r\n<>") {
		return ""
	}
	return strings.ToLower(a.Address)
}

// normPhone returns an E.164 number: Bangladeshi numbers through contracts.NormalizePhone (any local spelling),
// other countries only as "+<country><number>" with 8 to 15 digits.
func normPhone(s string) (string, error) {
	if p, err := contracts.NormalizePhone(s); err == nil {
		return p, nil
	}
	t := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', '(', ')':
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if !strings.HasPrefix(t, "+") || len(t) < 9 || len(t) > 16 || t[1] == '0' {
		return "", contracts.ErrInvalidPhone
	}
	for _, r := range t[1:] {
		if r < '0' || r > '9' {
			return "", contracts.ErrInvalidPhone
		}
	}
	return t, nil
}

// countryOfPhone returns "BD" for +880 numbers, "AU" for +61, else "default" (the sms_routes key).
func countryOfPhone(e164 string) string {
	switch {
	case strings.HasPrefix(e164, "+880"):
		return "BD"
	case strings.HasPrefix(e164, "+61"):
		return "AU"
	}
	return "default"
}

// addressHash is HMAC-SHA256(pepper, channel ":" address): suppressions match on it without storing addresses.
func addressHash(pepper []byte, channel, addr string) string {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte(channel + ":" + strings.ToLower(strings.TrimSpace(addr))))
	return hex.EncodeToString(m.Sum(nil))
}

// localeFor picks bn or en: the person's choice, else the workspace's language.
func localeFor(pref, workspace string) string {
	for _, l := range []string{pref, workspace} {
		l = strings.ToLower(l)
		switch {
		case strings.HasPrefix(l, "bn"):
			return "bn"
		case strings.HasPrefix(l, "en"):
			return "en"
		}
	}
	return "en"
}

// formatMinor renders an amount in minor units: "BDT 1,500.00".
func formatMinor(minor int64, currency string) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole := strconv.FormatInt(minor/100, 10)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	s := fmt.Sprintf("%s %s.%02d", strings.ToUpper(currency), b.String(), minor%100)
	if neg {
		s = "-" + s
	}
	return strings.TrimSpace(s)
}

// excerpt shortens text for subjects and chat lines.
func excerpt(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
