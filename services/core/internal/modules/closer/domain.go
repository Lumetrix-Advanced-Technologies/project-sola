package closer

import (
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// ModuleID is the closer module id.
const ModuleID = "closer"

// Permissions (manifest). viewer holds closer.read; sales holds closer.*.
const (
	PermRead               = "closer.read"
	PermConversationManage = "closer.conversation.manage"
	PermBroadcastManage    = "closer.broadcast.manage"
	PermSettingsManage     = "closer.settings.manage"
)

// Feature flags.
const (
	FlagAutopilot  = "closer.autopilot"
	FlagVoiceNotes = "closer.voice_notes"
	FlagImageMatch = "closer.image_match"
	FlagBroadcasts = "closer.broadcasts"
	// FlagTrainingOptIn opens the training-data programme for a workspace (beta D5, D-1693; off by default).
	FlagTrainingOptIn = "closer.training_opt_in"
	// FlagLLMVariant asks owletly-brain for Owletly's own model for the workspace's AI replies (beta D5 M4, D-1693; off
	// by default, operator-only): the brain uses it only while its adapter gate is open, else the base model answers.
	FlagLLMVariant = "closer.llm_variant"
)

// Reply variants sent to owletly-brain (ReplyRequest.variant).
const (
	VariantBase = "base"
	VariantOwn  = "own"
)

// Ops actions.
const (
	ActionPauseAll    = "closer.pause_autopilot_all"
	ActionResumeAll   = "closer.resume_autopilot_all"
	ActionReprocess   = "closer.reprocess_message"
	ActionBroadcast   = "closer.send_broadcast"
	ActionTestChannel = "closer.test_channel"
)

// Published events (event-catalog §3.9 plus closer.conversation.attributed — see the module doc §7).
const (
	EvConversationStarted    = "closer.conversation.started"
	EvConversationAttributed = "closer.conversation.attributed"
	EvConversationHandedOff  = "closer.conversation.handed_off"
	EvConversationClosed     = "closer.conversation.closed"
	EvQuoteSent              = "closer.quote.sent"
	EvBrainDegraded          = "closer.brain.degraded"
	EvBrainRecovered         = "closer.brain.recovered"
	EvAccountConnected       = "closer.channel_account.connected"
	EvAccountDisconnected    = "closer.channel_account.disconnected"
	EvAccountNeedsAttention  = "closer.channel_account.needs_attention"
)

// Consumed events.
const (
	EvSeasonStarting  = "stock.season.starting"
	EvOrderPending    = "sales.order.pending_verification"
	EvOrderReady      = "sales.order.ready_for_dispatch"
	EvOrderDispatched = "sales.order.dispatched"
	EvOrderDelivered  = "sales.order.delivered"
	EvOrderCancelled  = "sales.order.cancelled"
	EvOrderRefused    = "sales.order.refused"
	EvOrderReturned   = "sales.order.returned"
	EvContactMerged   = "crm.contact.merged"
	EvContactArchived = "crm.contact.archived"
	EvVoucherIssued   = "play.voucher.issued"
	JobAgentTurn      = "closer.agent_turn"
	JobBroadcastSend  = "closer.broadcast_send"
	JobRetention      = "closer.retention_purge"
	sandboxAccount    = "sandbox"
	// sandboxAPIAccount holds the sandbox chats an API key, an OAuth or MCP client or an agent drives (beta D5, CF-06):
	// apart from a person's, so a first-party sandbox chat never holds text no person typed (sandboxAccountFor).
	sandboxAPIAccount       = "sandbox-api"
	maxCandidates           = 5
	maxCartLines            = 10
	maxQuickReplies         = 500
	defaultMessagingWindowH = 24
	// MaxMessagingWindowH is Meta's customer-service window: a policy limit, never configurable upwards (2026-12-05
	// review: an operator could widen messaging_window_hours to 168 and automated messages went out untagged past it).
	MaxMessagingWindowH = 24
)

// ConversationStatus is one of the conversation statuses below.
type ConversationStatus = string

// Conversation statuses.
const (
	StatusOpen    ConversationStatus = "open"
	StatusPending ConversationStatus = "pending"
	StatusClosed  ConversationStatus = "closed"
)

// ConversationStage is one of the constants below.
type ConversationStage = string

// Conversation stages (ai.md §3.3 ∪ the module spec).
const (
	StageBrowsing             ConversationStage = "browsing"
	StageQuoting              ConversationStage = "quoting"
	StageCollecting           ConversationStage = "collecting_details"
	StageAwaitingConfirmation ConversationStage = "awaiting_confirmation"
	StageCheckoutSent         ConversationStage = "checkout_sent"
	StageOrdered              ConversationStage = "ordered"
	StageSupport              ConversationStage = "support"
	StageHandoff              ConversationStage = "handoff"
)

// Stages lists every stage.
var Stages = []string{StageBrowsing, StageQuoting, StageCollecting, StageAwaitingConfirmation, StageCheckoutSent,
	StageOrdered, StageSupport, StageHandoff}

// stageTransitions is the agent's stage machine. The model never moves a
// conversation by itself: closer moves it from validated intents and events
// (ai.md §3.3). Humans may move any conversation back to browsing (release).
var stageTransitions = map[string][]string{
	StageBrowsing:             {StageQuoting, StageCollecting, StageAwaitingConfirmation, StageCheckoutSent, StageSupport, StageHandoff, StageOrdered},
	StageQuoting:              {StageBrowsing, StageCollecting, StageAwaitingConfirmation, StageCheckoutSent, StageSupport, StageHandoff, StageOrdered},
	StageCollecting:           {StageQuoting, StageAwaitingConfirmation, StageCheckoutSent, StageBrowsing, StageSupport, StageHandoff, StageOrdered},
	StageAwaitingConfirmation: {StageCollecting, StageQuoting, StageOrdered, StageCheckoutSent, StageBrowsing, StageSupport, StageHandoff},
	StageCheckoutSent:         {StageOrdered, StageCollecting, StageQuoting, StageAwaitingConfirmation, StageBrowsing, StageSupport, StageHandoff},
	StageOrdered:              {StageSupport, StageBrowsing, StageQuoting, StageCollecting, StageHandoff, StageOrdered},
	StageSupport:              {StageBrowsing, StageQuoting, StageCollecting, StageHandoff, StageOrdered},
	StageHandoff:              {StageBrowsing, StageOrdered}, // released by an agent, or an order arrives via checkout
}

// ValidStage reports whether s is a known stage.
func ValidStage(s string) bool { _, ok := stageTransitions[s]; return ok }

// CanMoveStage reports whether the agent may move a conversation from → to (same stage is always allowed).
func CanMoveStage(from, to string) bool {
	if from == to {
		return ValidStage(to)
	}
	for _, t := range stageTransitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// MessageStatus is one of the constants below.
type MessageStatus = string

// MessageDirection is one of the message directions, senders, types and statuses below.
type MessageDirection = string

// Message directions, senders, types and statuses.
const (
	DirIn  MessageDirection = "in"
	DirOut MessageDirection = "out"

	SenderCustomer = "customer"
	SenderAI       = "ai"
	SenderHuman    = "human"
	SenderSystem   = "system"

	TypeText     = "text"
	TypeImage    = "image"
	TypeAudio    = "audio"
	TypeVideo    = "video"
	TypeFile     = "file"
	TypeSticker  = "sticker"
	TypeLocation = "location"
	TypeButtons  = "buttons"
	TypeTemplate = "template"
	TypeLink     = "link"
	TypeComment  = "comment"
	TypeSystem   = "system"

	MsgReceived  MessageStatus = "received"
	MsgQueued    MessageStatus = "queued"
	MsgSent      MessageStatus = "sent"
	MsgDelivered MessageStatus = "delivered"
	MsgRead      MessageStatus = "read"
	MsgFailed    MessageStatus = "failed"
)

// Message flags.
const (
	FlagSTTUnavailable    = "stt_unavailable"
	FlagTranscribed       = "transcribed"
	FlagImageUnmatched    = "image_unmatched"
	FlagGuardrailFallback = "guardrail_fallback"
	FlagBrainFallback     = "brain_fallback"
	FlagRateLimited       = "rate_limited"
	FlagAutopilotOff      = "autopilot_off"
	FlagOutsideHours      = "outside_business_hours"
	// Owletly's own model (closer.llm_variant, D-1693): an AI reply of a workspace that asked for it says which variant
	// phrased it, so the A/B against the base model can be read per message (ai-models.md §8.7)
	FlagVariantOwn      = "llm_variant_own"      // the own model wrote the text
	FlagVariantFallback = "llm_variant_fallback" // own was asked for; the base model or the templates wrote it
)

// HandoffReason is one of the constants below.
type HandoffReason = string

// Handoff reasons (event-catalog §3.9).
const (
	HandoffLowConfidence   HandoffReason = "low_confidence"
	HandoffCustomerRequest HandoffReason = "customer_request"
	HandoffComplaint       HandoffReason = "complaint"
	HandoffPolicy          HandoffReason = "policy"
	HandoffManual          HandoffReason = "manual" // an agent took over from the inbox
)

// ConversationSource is one of the conversation sources below.
type ConversationSource = string

// Conversation sources.
const (
	SourceOrganic   ConversationSource = "organic"
	SourceAd        ConversationSource = "ad"
	SourceLiveReply ConversationSource = "live_reply"
	SourceComment   ConversationSource = "comment"
	SourceBroadcast ConversationSource = "broadcast"
)

// Conversation is an omnichannel thread with one customer.
type Conversation struct {
	ID               uuid.UUID          `json:"id"`
	ContactID        *uuid.UUID         `json:"contact_id"`
	Channel          string             `json:"channel" ts:"CloserChannel"`
	AccountID        string             `json:"account_id"`
	ExternalThreadID string             `json:"external_thread_id"`
	Sandbox          bool               `json:"sandbox"`
	CustomerName     string             `json:"customer_name"`
	Status           ConversationStatus `json:"status"`
	AssigneeUserID   *uuid.UUID         `json:"assignee_user_id"`
	Autopilot        bool               `json:"autopilot"`
	Stage            ConversationStage  `json:"stage"`
	Context          ConvContext        `json:"context"`
	AdReferral       map[string]any     `json:"ad_referral" ts:"AdReferral | null"`
	Source           ConversationSource `json:"source"`
	Language         string             `json:"language" ts:"'' | 'banglish' | 'bn' | 'en'"`
	HandoffReason    *HandoffReason     `json:"handoff_reason"`
	HandedOffAt      *time.Time         `json:"handed_off_at"`
	Outcome          *string            `json:"outcome" ts:"'abandoned' | 'handed_off' | 'ordered' | 'resolved' | null"`
	OrderID          *uuid.UUID         `json:"order_id"`
	LastMessageAt    *time.Time         `json:"last_message_at"`
	LastInboundAt    *time.Time         `json:"last_inbound_at"`
	LastOutboundAt   *time.Time         `json:"last_outbound_at"`
	UnreadCount      int                `json:"unread_count"`
	ClosedAt         *time.Time         `json:"closed_at"`
	Version          int                `json:"version"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
	// LastMessage is a preview for inbox lists (not stored on the row).
	LastMessage *MessagePreview `json:"last_message,omitempty"`
	// WindowOpen reports Meta's 24-hour customer-service window (computed).
	WindowOpen bool `json:"window_open"`
	// BilledType is what the thread's latest metered customer conversation is billed as (founders, 2026-12-12; usage.go):
	// "auto_reply" (rules and templates, no AI model) or "ai_chat" (an AI model replied); absent when none was metered.
	// Set on the inbox list and the conversation read (computed).
	BilledType string `json:"billed_type,omitempty" ts:"'auto_reply' | 'ai_chat'"`

	// trainingOptIn: the workspace had opted in to the training-data programme as the conversation began (set by the
	// sandbox ingest; insertConversation derives the stored consent from it and the provenance, beta D5).
	trainingOptIn bool
}

// MessagePreview is the inbox list snippet.
type MessagePreview struct {
	Direction MessageDirection `json:"direction"`
	Sender    string           `json:"sender" ts:"MessageSender"`
	Type      string           `json:"type" ts:"MessageType"`
	Body      string           `json:"body"`
	CreatedAt time.Time        `json:"created_at"`
}

// ConvContext is the agent's working memory for a conversation (closer.conversations.context).
type ConvContext struct {
	Cart                []CartLine         `json:"cart,omitempty"`
	Candidates          []Candidate        `json:"candidates,omitempty"`
	FocusProductID      *uuid.UUID         `json:"focus_product_id,omitempty"`
	Name                string             `json:"name,omitempty"`
	Phone               string             `json:"phone,omitempty"` // E.164 (NormalizePhone)
	Address             *contracts.Address `json:"address,omitempty" ts:"null"`
	LastIntent          string             `json:"last_intent,omitempty" ts:"Intent | ''"`
	Awaiting            string             `json:"awaiting,omitempty"` // size|color|quantity|name|phone|address|confirmation|cancel_confirmation
	AITurns             int                `json:"ai_turns"`
	LowConfidenceStreak int                `json:"low_confidence_streak,omitempty"`
	UnknownStreak       int                `json:"unknown_streak,omitempty"`
	NegativeStreak      int                `json:"negative_streak,omitempty"`
	ImageStreak         int                `json:"image_streak,omitempty"`
	GuardrailRejections int                `json:"guardrail_rejections,omitempty"`
	PendingCancelOrder  *uuid.UUID         `json:"pending_cancel_order_id,omitempty"`
	CheckoutURL         string             `json:"checkout_url,omitempty"`
	CheckoutSentAt      *time.Time         `json:"checkout_sent_at,omitempty"`
	CheckoutCartKey     string             `json:"checkout_cart_key,omitempty" ts:"-"` // re-issue the link only when the cart changed
	OrderID             *uuid.UUID         `json:"order_id,omitempty"`
	OrderNumber         string             `json:"order_number,omitempty"`
	RecentInbound       []time.Time        `json:"recent_inbound,omitempty" ts:"-"` // per-contact AI rate limit window
}

// CartLine is one product the customer wants.
type CartLine struct {
	ProductID      uuid.UUID  `json:"product_id"`                     // what the customer named (template or standalone)
	VariantID      *uuid.UUID `json:"variant_id,omitempty" ts:"null"` // the sellable variant once size/colour are known
	SKU            string     `json:"sku"`
	Code           string     `json:"code,omitempty"`
	Name           string     `json:"name"`
	Qty            int        `json:"qty"`
	QtyGiven       bool       `json:"qty_given,omitempty"`
	Size           string     `json:"size,omitempty"`
	Color          string     `json:"color,omitempty"`
	Sizes          []string   `json:"sizes,omitempty"`  // options when the product has variants
	Colors         []string   `json:"colors,omitempty"` // options when the product has variants
	UnitPriceMinor int64      `json:"unit_price_minor,omitempty"`
	Currency       string     `json:"currency,omitempty"`
	Rule           string     `json:"rule,omitempty"`
}

// SellableID is the product to order: the variant when resolved, else the product.
func (l CartLine) SellableID() uuid.UUID {
	if l.VariantID != nil {
		return *l.VariantID
	}
	return l.ProductID
}

// NeedsSize reports whether a size must still be chosen.
func (l CartLine) NeedsSize() bool { return len(l.Sizes) > 0 && l.Size == "" }

// NeedsColor reports whether a colour must still be chosen.
func (l CartLine) NeedsColor() bool { return len(l.Colors) > 1 && l.Color == "" }

// Candidate is a product the agent showed (to resolve "eta" / "first one" later).
type Candidate struct {
	ProductID  uuid.UUID `json:"product_id"`
	SKU        string    `json:"sku"`
	Code       string    `json:"code,omitempty"`
	Name       string    `json:"name"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
}

// Message is one chat message.
type Message struct {
	ID                uuid.UUID        `json:"id"`
	ConversationID    uuid.UUID        `json:"conversation_id"`
	Channel           string           `json:"channel" ts:"CloserChannel"`
	Direction         MessageDirection `json:"direction"`
	Sender            string           `json:"sender" ts:"MessageSender"`
	SenderUserID      *uuid.UUID       `json:"sender_user_id"`
	Type              string           `json:"type" ts:"MessageType"`
	Body              string           `json:"body"`
	Attachments       []Attachment     `json:"attachments"`
	Payload           map[string]any   `json:"payload" ts:"null"`
	Intent            *string          `json:"intent" ts:"Intent | null"`
	Confidence        *float64         `json:"confidence"`
	Entities          map[string]any   `json:"entities" ts:"null"`
	Language          *string          `json:"language"`
	Provider          *string          `json:"provider"`
	ProviderMessageID *string          `json:"provider_message_id"`
	Status            MessageStatus    `json:"status"`
	Error             *string          `json:"error"`
	ReplyToMessageID  *uuid.UUID       `json:"reply_to_message_id"`
	IdempotencyKey    *string          `json:"-"`
	Flags             []string         `json:"flags" ts:"MessageFlag[]"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`

	// trainingOptIn: the workspace was opted in to the training-data programme as the message was written (insertMessage
	// consents a first-party message with it, beta D5).
	trainingOptIn bool
}

// HasFlag reports whether the message carries flag f.
func (m Message) HasFlag(f string) bool {
	for _, x := range m.Flags {
		if x == f {
			return true
		}
	}
	return false
}

// Attachment is stored message media metadata (never the bytes).
type Attachment struct {
	Type     string `json:"type"`
	URL      string `json:"url,omitempty"`
	ID       string `json:"id,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Caption  string `json:"caption,omitempty"`
}

// QuickReply is a canned answer for human agents.
type QuickReply struct {
	ID         uuid.UUID `json:"id"`
	Shortcut   string    `json:"shortcut"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	Language   string    `json:"language" ts:"'' | 'banglish' | 'bn' | 'en'"`
	Tags       []string  `json:"tags"`
	UsageCount int       `json:"usage_count"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ChannelAccount is a connected Meta page / IG account / WhatsApp number.
type ChannelAccount struct {
	ID            uuid.UUID            `json:"id"`
	Channel       string               `json:"channel" ts:"CloserChannel"`
	AccountID     string               `json:"account_id"`
	Name          string               `json:"name"`
	Status        ChannelAccountStatus `json:"status"`
	Detail        string               `json:"detail"`
	LastWebhookAt *time.Time           `json:"last_webhook_at"`
	ConnectedAt   *time.Time           `json:"connected_at"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// ChannelAccountStatus is one of the channel account statuses below.
type ChannelAccountStatus = string

// Channel account statuses.
const (
	AccountConnected      ChannelAccountStatus = "connected"
	AccountDisconnected   ChannelAccountStatus = "disconnected"
	AccountNeedsAttention ChannelAccountStatus = "needs_attention"
)

// messagingChannels are the channels closer talks on.
var messagingChannels = []string{string(contracts.ChannelMessenger), string(contracts.ChannelInstagram), string(contracts.ChannelWhatsApp)}

// ValidChannel reports whether ch is a messaging channel closer supports.
func ValidChannel(ch string) bool {
	for _, c := range messagingChannels {
		if c == ch {
			return true
		}
	}
	return false
}
