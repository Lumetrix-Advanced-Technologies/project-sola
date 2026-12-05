// Owned by module pulse; the Conversions API sender is maintained by closer (ADR-0025 §4). Consumers must not edit.

package ads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Conversions API (CAPI) server events (ADR-0025 §3-§4). Official documentation, read 2026-12-04:
//
//   - Using the API: POST /{API_VERSION}/{DATASET_ID}/events, `data` (≤ 1,000 events), test_event_code;
//     the whole request fails when an event_time is more than 7 days old.
//     https://developers.facebook.com/docs/marketing-api/conversions-api/using-the-api
//   - Server event parameters: event_name, event_time (unix seconds), event_id (deduplication), action_source
//     (website, app, email, phone_call, chat, physical_store, system_generated, business_messaging, other),
//     event_source_url (website events).
//     https://developers.facebook.com/docs/marketing-api/conversions-api/parameters/server-event
//   - Customer information: em, ph, fn, ln, ct, st, zp, country, external_id are normalised then SHA-256 hashed;
//     page_id, page_scoped_user_id, ctwa_clid, client_ip_address, client_user_agent, fbc, fbp are NOT hashed.
//     https://developers.facebook.com/docs/marketing-api/conversions-api/parameters/customer-information-parameters
//   - Business messaging: action_source business_messaging + messaging_channel messenger | whatsapp | instagram;
//     Messenger page_id + page_scoped_user_id, WhatsApp whatsapp_business_account_id + ctwa_clid, Instagram
//     instagram_business_account_id + ig_sid; events Purchase, LeadSubmitted, InitiateCheckout, ...
//     https://developers.facebook.com/docs/marketing-api/conversions-api/business-messaging
//
// owletly never sends raw PII: ValidateEvent refuses any customer-information field that is not a SHA-256 hex digest.

// Event names owletly sends.
const (
	EventPurchase         = "Purchase"
	EventInitiateCheckout = "InitiateCheckout"
	EventLeadSubmitted    = "LeadSubmitted" // business messaging lead
	EventLead             = "Lead"          // non-messaging lead
)

// Action sources (server-event parameters).
const (
	SourceBusinessMessaging = "business_messaging"
	SourceChat              = "chat"
	SourceSystemGenerated   = "system_generated"
	SourceWebsite           = "website"
)

// Messaging channels (business messaging).
const (
	ChannelMessenger = "messenger"
	ChannelWhatsApp  = "whatsapp"
	ChannelInstagram = "instagram"
)

// PartnerAgent identifies owletly as the integration partner on every request.
const PartnerAgent = "owletly"

// MaxEventsPerRequest is Meta's batch limit.
const MaxEventsPerRequest = 1000

// MaxEventAge is how old an event may be (older ones make Meta reject the whole request).
const MaxEventAge = 7 * 24 * time.Hour

var validActionSources = map[string]bool{"website": true, "app": true, "email": true, "phone_call": true, "chat": true,
	"physical_store": true, "system_generated": true, "business_messaging": true, "other": true}

// UserData is customer information. The hashed fields hold SHA-256 hex digests (use the Hash* helpers); the
// others are ids Meta asks for unhashed.
type UserData struct {
	Em         []string `json:"em,omitempty"`
	Ph         []string `json:"ph,omitempty"`
	Fn         []string `json:"fn,omitempty"`
	Ln         []string `json:"ln,omitempty"`
	Ct         []string `json:"ct,omitempty"`
	St         []string `json:"st,omitempty"`
	Zp         []string `json:"zp,omitempty"`
	Country    []string `json:"country,omitempty"`
	ExternalID []string `json:"external_id,omitempty"`

	PageID                     string `json:"page_id,omitempty"`
	PageScopedUserID           string `json:"page_scoped_user_id,omitempty"`
	CtwaClid                   string `json:"ctwa_clid,omitempty"`
	WhatsAppBusinessAccountID  string `json:"whatsapp_business_account_id,omitempty"`
	InstagramBusinessAccountID string `json:"instagram_business_account_id,omitempty"`
	IGSID                      string `json:"ig_sid,omitempty"`
}

func (u UserData) hashed() map[string][]string {
	return map[string][]string{"em": u.Em, "ph": u.Ph, "fn": u.Fn, "ln": u.Ln, "ct": u.Ct, "st": u.St, "zp": u.Zp,
		"country": u.Country, "external_id": u.ExternalID}
}

func (u UserData) empty() bool {
	for _, v := range u.hashed() {
		if len(v) > 0 {
			return false
		}
	}
	return u.PageScopedUserID == "" && u.CtwaClid == "" && u.IGSID == ""
}

// CustomData is the event's value (Value is a decimal in major units, rendered from integer minor units).
type CustomData struct {
	Currency    string      `json:"currency,omitempty"`
	Value       json.Number `json:"value,omitempty"`
	OrderID     string      `json:"order_id,omitempty"`
	ContentIDs  []string    `json:"content_ids,omitempty"`
	ContentType string      `json:"content_type,omitempty"`
	NumItems    int64       `json:"num_items,omitempty"`
}

// Value renders minor units as the decimal CAPI expects (1850.00 for 185000 paisa).
func Value(a money.Amount) json.Number {
	exp := money.Exponent(a.Currency)
	minor := a.Minor
	neg := minor < 0
	if neg {
		minor = -minor
	}
	s := fmt.Sprint(minor)
	if exp > 0 {
		for len(s) <= exp {
			s = "0" + s
		}
		s = s[:len(s)-exp] + "." + s[len(s)-exp:]
	}
	if neg {
		s = "-" + s
	}
	return json.Number(s)
}

// ServerEvent is one Conversions API event.
type ServerEvent struct {
	EventName        string      `json:"event_name"`
	EventTime        int64       `json:"event_time"`
	EventID          string      `json:"event_id"`
	ActionSource     string      `json:"action_source"`
	MessagingChannel string      `json:"messaging_channel,omitempty"`
	EventSourceURL   string      `json:"event_source_url,omitempty"`
	UserData         UserData    `json:"user_data"`
	CustomData       *CustomData `json:"custom_data,omitempty"`
}

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IsHashed reports whether v is a lowercase SHA-256 hex digest.
func IsHashed(v string) bool { return sha256HexRe.MatchString(v) }

// ValidateEvent checks one event against Meta's rules and owletly's no-raw-PII rule.
func ValidateEvent(e ServerEvent, now time.Time) error {
	switch {
	case strings.TrimSpace(e.EventName) == "":
		return errors.New("event_name is required")
	case strings.TrimSpace(e.EventID) == "" || len(e.EventID) > 200:
		return errors.New("event_id is required for deduplication")
	case !validActionSources[e.ActionSource]:
		return fmt.Errorf("action_source %q is not a documented value", e.ActionSource)
	case e.EventTime <= 0:
		return errors.New("event_time is required")
	}
	t := time.Unix(e.EventTime, 0)
	if now.Sub(t) > MaxEventAge {
		return errors.New("event_time is more than 7 days old")
	}
	if t.Sub(now) > 5*time.Minute {
		return errors.New("event_time is in the future")
	}
	for k, vs := range e.UserData.hashed() {
		for _, v := range vs {
			if !IsHashed(v) {
				return fmt.Errorf("user_data.%s must be a SHA-256 hex digest (owletly never sends raw customer data)", k)
			}
		}
	}
	if e.UserData.empty() {
		return errors.New("user_data has no customer information")
	}
	if e.ActionSource == SourceBusinessMessaging {
		u := e.UserData
		switch e.MessagingChannel {
		case ChannelMessenger:
			if u.PageID == "" || u.PageScopedUserID == "" {
				return errors.New("messenger events need page_id and page_scoped_user_id")
			}
		case ChannelWhatsApp:
			if u.WhatsAppBusinessAccountID == "" || u.CtwaClid == "" {
				return errors.New("whatsapp events need whatsapp_business_account_id and ctwa_clid")
			}
		case ChannelInstagram:
			if u.InstagramBusinessAccountID == "" || u.IGSID == "" {
				return errors.New("instagram events need instagram_business_account_id and ig_sid")
			}
		default:
			return errors.New("business_messaging events need messaging_channel")
		}
	}
	if e.ActionSource == SourceWebsite && e.EventSourceURL == "" {
		return errors.New("website events need event_source_url")
	}
	if e.CustomData != nil && e.CustomData.Value != "" && len(e.CustomData.Currency) != 3 {
		return errors.New("custom_data.currency must be an ISO 4217 code")
	}
	return nil
}

// --- normalisation and hashing (customer-information parameters) --------------------------------------------------

// Hash is lowercase hex SHA-256 of an already normalised value ("" stays "").
func Hash(normalised string) string {
	if normalised == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalised))
	return hex.EncodeToString(sum[:])
}

// NormalizeEmail trims and lowercases ("" when it is not an address).
func NormalizeEmail(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexByte(s, '@'); i <= 0 || i == len(s)-1 || strings.ContainsAny(s, " \t") {
		return ""
	}
	return s
}

// NormalizePhone keeps digits only, drops leading zeros and makes sure a country code is present: numbers given
// with + or 00 keep theirs; a national number gets defaultCC (Bangladesh: "880"; 01711… → 8801711…).
func NormalizePhone(s, defaultCC string) string {
	s = strings.TrimSpace(s)
	international := strings.HasPrefix(s, "+") || strings.HasPrefix(s, "00")
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := strings.TrimLeft(b.String(), "0")
	if d == "" {
		return ""
	}
	if !international && defaultCC != "" && !strings.HasPrefix(d, defaultCC) {
		d = defaultCC + d
	}
	if len(d) < 8 || len(d) > 15 {
		return ""
	}
	return d
}

// normalizeLetters lowercases and keeps letters and digits only (UTF-8; no punctuation, no spaces).
func normalizeLetters(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NormalizeName is fn / ln: lowercase, no punctuation.
func NormalizeName(s string) string { return normalizeLetters(s) }

// NormalizeCity is ct: lowercase, no punctuation, no spaces.
func NormalizeCity(s string) string { return normalizeLetters(s) }

// NormalizeZip is zp: lowercase, no spaces, no dash.
func NormalizeZip(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s)))
}

// NormalizeCountry is country: lowercase ISO 3166-1 alpha-2 ("" otherwise).
func NormalizeCountry(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 2 || s[0] < 'a' || s[0] > 'z' || s[1] < 'a' || s[1] > 'z' {
		return ""
	}
	return s
}

// SplitName splits a full name into first and last name (the last word is the last name).
func SplitName(full string) (first, last string) {
	f := strings.Fields(full)
	switch len(f) {
	case 0:
		return "", ""
	case 1:
		return f[0], ""
	}
	return strings.Join(f[:len(f)-1], " "), f[len(f)-1]
}

// Hashed returns a one-element slice with the hash of a normalised value (nil when empty).
func Hashed(normalised string) []string {
	if normalised == "" {
		return nil
	}
	return []string{Hash(normalised)}
}

// --- sending ------------------------------------------------------------------------------------------------------

// EventsResult is Meta's acknowledgement.
type EventsResult struct {
	EventsReceived int      `json:"events_received"`
	Messages       []string `json:"messages,omitempty"`
	FBTraceID      string   `json:"fbtrace_id,omitempty"`
}

// EventSender is implemented by the live Meta adapter and the simulator (type-assert an ads.Provider).
type EventSender interface {
	SendEvents(ctx context.Context, datasetID string, events []ServerEvent, testEventCode string) (EventsResult, error)
}

var datasetRe = regexp.MustCompile(`^[0-9]{5,32}$`)

// ValidDatasetID reports whether id looks like a dataset (pixel) id.
func ValidDatasetID(id string) bool { return datasetRe.MatchString(strings.TrimSpace(id)) }

func validateBatch(datasetID string, events []ServerEvent, now time.Time) error {
	if !ValidDatasetID(datasetID) {
		return apperr.Invalid("invalid dataset", apperr.Field("dataset_id", "invalid", "a numeric Conversions API dataset id"))
	}
	if len(events) == 0 || len(events) > MaxEventsPerRequest {
		return apperr.Invalid("invalid batch", apperr.Field("data", "invalid", "1 to 1000 events per request"))
	}
	for i, e := range events {
		if err := ValidateEvent(e, now); err != nil {
			return apperr.Invalid("invalid event", apperr.Field(fmt.Sprintf("data[%d]", i), "invalid", err.Error()))
		}
	}
	return nil
}

// SendEvents implements EventSender for the live Meta adapter (token in the Authorization header,
// appsecret_proof with the app secret, partner_agent=owletly).
func (m *meta) SendEvents(ctx context.Context, datasetID string, events []ServerEvent, testEventCode string) (EventsResult, error) {
	if err := validateBatch(datasetID, events, m.clk.Now()); err != nil {
		return EventsResult{}, err
	}
	body := map[string]any{"data": events, "partner_agent": PartnerAgent}
	if tc := strings.TrimSpace(testEventCode); tc != "" {
		body["test_event_code"] = tc
	}
	b, err := json.Marshal(body)
	if err != nil {
		return EventsResult{}, err
	}
	q := url.Values{}
	if p := m.proof(); p != "" {
		q.Set("appsecret_proof", p)
	}
	u := m.base + "/" + m.version + "/" + url.PathEscape(strings.TrimSpace(datasetID)) + "/events"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return EventsResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return EventsResult{}, ikit.Unavailable(MetaName, redactURLError(err))
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return EventsResult{}, ikit.Unavailable(MetaName, err)
	}
	if resp.StatusCode >= 300 {
		return EventsResult{}, mapGraphError(resp.StatusCode, rb)
	}
	var out EventsResult
	if err := json.Unmarshal(rb, &out); err != nil {
		return EventsResult{}, ikit.Unavailable(MetaName, fmt.Errorf("unexpected response: %w", err))
	}
	return out, nil
}

var _ EventSender = (*meta)(nil)
