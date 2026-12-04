// Package channel is the messaging-channel integration kind (contract §8):
// Facebook Messenger, Instagram DMs/comments and the official WhatsApp
// Business Cloud API (ADR-0013: official Meta APIs only).
//
// Owned by module closer. Consumers must not edit; request changes from the owner.
// Live adapters (messenger, instagram, whatsapp) are added as new files that
// call Register in init(); they can reuse ParseMetaWebhook / VerifyMetaSignature.
package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Channel names (match contracts.Channel values).
const (
	Messenger = "messenger"
	Instagram = "instagram"
	WhatsApp  = "whatsapp"
)

// Inbound kinds.
const (
	KindMessage  = "message"
	KindComment  = "comment"
	KindPostback = "postback"
	KindDelivery = "delivery"
	KindRead     = "read"
	KindFailed   = "failed"   // WhatsApp status "failed" for one of our outbound messages
	KindReferral = "referral" // Messenger "referral" event without a message (m.me link / ad click before typing)
)

// Attachment is media attached to a message.
type Attachment struct {
	Type     string `json:"type"`                // image | audio | video | file | sticker | location
	URL      string `json:"url,omitempty"`       // Messenger/IG CDN url (short-lived)
	ID       string `json:"id,omitempty"`        // WhatsApp media id (fetch with the access token)
	MimeType string `json:"mime_type,omitempty"` // e.g. audio/ogg; codecs=opus
	Caption  string `json:"caption,omitempty"`
	Voice    bool   `json:"voice,omitempty"` // WhatsApp voice note (PTT)
}

// Referral is ad / link attribution carried by the first message of a
// thread: Messenger ad referrals (source "ADS", ad_id) and WhatsApp
// click-to-WhatsApp ads (referral.source_type "ad", source_id = ad id).
type Referral struct {
	Source     string `json:"source,omitempty"`      // ADS | SHORTLINK | CUSTOMER_CHAT_PLUGIN | ad | post ...
	Type       string `json:"type,omitempty"`        // OPEN_THREAD | source_type
	AdID       string `json:"ad_id,omitempty"`       // Meta ad id
	CampaignID string `json:"campaign_id,omitempty"` // from ref / ads context when present
	Ref        string `json:"ref,omitempty"`         // m.me ?ref= parameter
	Headline   string `json:"headline,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
	CtwaClid   string `json:"ctwa_clid,omitempty"` // WhatsApp click id
	PostID     string `json:"post_id,omitempty"`
}

// IsAd reports whether the referral came from an ad.
func (r *Referral) IsAd() bool {
	if r == nil {
		return false
	}
	return r.AdID != "" || strings.EqualFold(r.Source, "ADS") || strings.EqualFold(r.Source, "ad") ||
		strings.EqualFold(r.Type, "ad")
}

// Inbound is one normalised inbound webhook item.
type Inbound struct {
	Kind        string       `json:"kind"`
	Channel     string       `json:"channel"`
	AccountID   string       `json:"account_id"` // page id / IG account id / WA phone number id
	SenderID    string       `json:"sender_id"`  // PSID / IGSID / WA phone (E.164 without +)
	SenderName  string       `json:"sender_name,omitempty"`
	MessageID   string       `json:"message_id,omitempty"`
	Text        string       `json:"text,omitempty"`
	Payload     string       `json:"payload,omitempty"` // postback / quick reply payload
	Attachments []Attachment `json:"attachments,omitempty"`
	CommentID   string       `json:"comment_id,omitempty"`
	PostID      string       `json:"post_id,omitempty"` // or live video id
	Field       string       `json:"field,omitempty"`   // change field for comments: feed | comments | live_comments
	Referral    *Referral    `json:"referral,omitempty"`
	// Status updates (KindDelivery / KindRead / KindFailed): the provider ids
	// they acknowledge (WhatsApp: one id; Messenger delivery: mids) and the
	// watermark (Messenger: everything sent before it).
	StatusIDs []string        `json:"status_ids,omitempty"`
	Watermark time.Time       `json:"watermark,omitempty"`
	Error     string          `json:"error,omitempty"` // WhatsApp failed status reason
	Timestamp time.Time       `json:"timestamp"`
	Raw       json.RawMessage `json:"raw,omitempty"`
}

// QuickReply is a tappable reply option.
type QuickReply struct {
	Title   string `json:"title"`
	Payload string `json:"payload"`
}

// OutboundMessage is a message to send.
type OutboundMessage struct {
	RecipientID  string       `json:"recipient_id"`
	Text         string       `json:"text,omitempty"`
	QuickReplies []QuickReply `json:"quick_replies,omitempty"` // Messenger/IG quick replies; WhatsApp reply buttons (max 3)
	Attachments  []Attachment `json:"attachments,omitempty"`
	// TemplateName/TemplateParams send an approved WhatsApp template (required
	// outside the 24h customer-service window).
	TemplateName     string   `json:"template_name,omitempty"`
	TemplateLanguage string   `json:"template_language,omitempty"` // WhatsApp template language code (default "en")
	TemplateParams   []string `json:"template_params,omitempty"`
	Tag              string   `json:"tag,omitempty"` // Messenger message tag outside 24h window (e.g. POST_PURCHASE_UPDATE)
}

// Messenger message tags (Messenger Platform policy): the only way to send
// outside the 24-hour window on Messenger/Instagram.
const (
	TagPostPurchaseUpdate = "POST_PURCHASE_UPDATE"
	TagAccountUpdate      = "ACCOUNT_UPDATE"
	TagHumanAgent         = "HUMAN_AGENT" // 7-day window for human replies
)

// Media is downloaded attachment content (voice notes for speech-to-text).
type Media struct {
	Data        []byte `json:"-"`
	ContentType string `json:"content_type"`
}

// MaxMediaBytes caps downloaded media (voice notes are small; WhatsApp allows 16 MB audio).
const MaxMediaBytes = 16 << 20

// MediaFetcher is implemented by adapters that can download inbound media
// (WhatsApp media ids need the access token; Messenger/IG URLs are direct).
type MediaFetcher interface {
	FetchMedia(ctx context.Context, a Attachment) (Media, error)
}

// Checker is implemented by adapters that can validate their credentials
// without messaging anyone (ops action closer.test_channel).
type Checker interface {
	Check(ctx context.Context) (map[string]any, error)
}

// SendResult is the provider's acknowledgement.
type SendResult struct {
	MessageID   string    `json:"message_id"`
	RecipientID string    `json:"recipient_id"`
	SentAt      time.Time `json:"sent_at"`
}

// Provider is implemented by every channel adapter.
type Provider interface {
	Name() string // messenger | instagram | whatsapp
	// VerifySignature checks X-Hub-Signature-256 (HMAC-SHA256 with the app secret).
	VerifySignature(body []byte, h http.Header, appSecret string) error
	ParseWebhook(body []byte) ([]Inbound, error)
	Send(ctx context.Context, msg OutboundMessage) (SendResult, error)
	// PrivateReply answers a public comment privately (Messenger/Instagram).
	PrivateReply(ctx context.Context, commentID string, msg OutboundMessage) (SendResult, error)
}

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds a live adapter factory.
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters.
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg), nil })
}
