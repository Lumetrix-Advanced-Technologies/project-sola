// Owned by module closer. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Message purposes (consent and 24h-window rules differ).
const (
	PurposeTransactional = "transactional" // order updates, links, OTP-like confirmations
	PurposeMarketing     = "marketing"     // broadcasts, re-engagement (requires opt-in)
)

// QuickReply is a tappable reply option.
type QuickReply struct {
	Title   string `json:"title"`
	Payload string `json:"payload"`
}

// Message is what another module wants to tell a customer. Closer renders
// it for the channel (plain text, or an approved template outside the 24h
// window) and records it in the conversation.
type Message struct {
	Text           string            `json:"text"`
	Link           string            `json:"link,omitempty"`
	QuickReplies   []QuickReply      `json:"quick_replies,omitempty"`
	Template       string            `json:"template,omitempty"` // approved template key
	TemplateParams map[string]string `json:"template_params,omitempty"`
	Purpose        string            `json:"purpose"`         // transactional (default) | marketing
	IdempotencyKey string            `json:"idempotency_key"` // same key → sent once
}

// SentMessage acknowledges a send.
type SentMessage struct {
	MessageID      string    `json:"message_id"`
	ConversationID string    `json:"conversation_id"`
	Channel        Channel   `json:"channel"`
	SentAt         time.Time `json:"sent_at"`
}

// Messenger send failures (added by closer; additive). Callers usually log and
// carry on (another flow, e.g. an SMS or the voice call, reaches the customer).
var (
	// ErrNoChannelIdentity: the contact has no messaging identity on the channel (never wrote to the page).
	ErrNoChannelIdentity = apperr.Unprocessable("no_channel_identity", "the contact cannot be reached on this channel")
	// ErrOutsideMessagingWindow: Meta's 24-hour customer-service window is closed and no approved template / tag applies.
	ErrOutsideMessagingWindow = apperr.Unprocessable("outside_messaging_window", "outside the 24-hour messaging window; an approved template is required")
	// ErrNoMarketingConsent: marketing messages need the contact's opt-in.
	ErrNoMarketingConsent = apperr.Unprocessable("no_marketing_consent", "the contact has not opted in to marketing messages")
)

// Messenger is provided by closer.
type Messenger interface {
	// SendToContact messages a contact on channel ("" = the contact's most recent channel).
	// The same IdempotencyKey sends once (a retry returns the first SentMessage).
	SendToContact(ctx context.Context, tenantID, contactID uuid.UUID, channel Channel, msg Message) (SentMessage, error)

	// Added by closer (additive; fakes should embed Messenger).

	// ReplyToComment answers a public Facebook / Instagram comment privately
	// (Meta Private Replies: once per comment, within 7 days) and records the
	// reply in the commenter's conversation. contactID may be nil.
	ReplyToComment(ctx context.Context, tenantID uuid.UUID, channel Channel, commentID string, contactID *uuid.UUID, msg Message) (SentMessage, error)
}
