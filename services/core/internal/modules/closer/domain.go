package closer

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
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

// ---------------------------------------------------------------------------------------------
// Messaging window rules (Meta policy, security.md §9: modelled as settings)
// ---------------------------------------------------------------------------------------------

// WindowOpen reports whether the customer-service window is open: the customer wrote within hours.
func WindowOpen(lastInbound *time.Time, now time.Time, hours int) bool {
	if lastInbound == nil {
		return false
	}
	if hours <= 0 || hours > MaxMessagingWindowH { // Meta's 24 hours is the ceiling, whatever a setting says
		hours = defaultMessagingWindowH
	}
	return now.Sub(*lastInbound) < time.Duration(hours)*time.Hour
}

// Delivery modes decided by OutboundRule.
const (
	ModeFree     = "free"     // inside the window: any message
	ModeTag      = "tag"      // Messenger/IG outside the window with a message tag (transactional only)
	ModeTemplate = "template" // WhatsApp outside the window: approved template only
)

// Meta's message-tag policy (Messenger Platform "Send a message" and policy overview, read 2026-12-04):
//   - HUMAN_AGENT: a person (never a bot or an automation) answering the customer's message, within 7 days of it;
//     the only tag the Instagram Messaging API supports;
//   - POST_PURCHASE_UPDATE (with CONFIRMED_EVENT_UPDATE and ACCOUNT_UPDATE): "Effective April 27th, 2026, all API
//     requests containing the Message Tags CONFIRMED_EVENT_UPDATE, ACCOUNT_UPDATE, and POST_PURCHASE_UPDATE will
//     receive error code 100." Its replacement, Messenger utility messages, is not available in Bangladesh.
const (
	HumanAgentWindow = 7 * 24 * time.Hour
	TagHumanAgent    = "HUMAN_AGENT"
	TagPostPurchase  = "POST_PURCHASE_UPDATE"
)

// PostPurchaseTagRetiredAt is when Meta stopped accepting POST_PURCHASE_UPDATE (error code 100 afterwards).
var PostPurchaseTagRetiredAt = time.Date(2026, 4, 27, 0, 0, 0, 0, time.UTC)

// Who wrote an outbound message, for OutboundRule.
type OutboundKind int

const (
	// OutboundAutomated: the AI agent, a system notice, an API key or another module (never HUMAN_AGENT).
	OutboundAutomated OutboundKind = iota
	// OutboundHuman: a staff member typed it in the inbox (HUMAN_AGENT within 7 days of the customer's message).
	OutboundHuman
	// OutboundOrderUpdate: an order status update generated from an order event of the customer's own purchase.
	OutboundOrderUpdate
)

// OutboundRule decides how a message may be sent (Meta policy):
//   - inside the 24-hour window anything may be sent;
//   - WhatsApp outside the window: approved templates only;
//   - Messenger / Instagram outside the window, never marketing:
//   - a staff member's reply within 7 days of the customer's last message: HUMAN_AGENT;
//   - an order update from an order event, on Messenger, before Meta retired the tag: POST_PURCHASE_UPDATE;
//   - anything else is refused (outside_messaging_window) with what the owner can do instead.
func OutboundRule(channel, purpose string, kind OutboundKind, windowOpen, hasTemplate bool, lastInbound *time.Time, now time.Time) (mode, tag string, err error) {
	if windowOpen {
		return ModeFree, "", nil
	}
	switch channel {
	case string(contracts.ChannelWhatsApp):
		if hasTemplate {
			return ModeTemplate, "", nil
		}
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"WhatsApp allows only approved templates more than 24 hours after the customer's last message; set a template or wait for the customer to write")
	}
	name := channelName(channel)
	if purpose == contracts.PurposeMarketing {
		if hasTemplate {
			return "", "", contracts.ErrOutsideMessagingWindow.WithMessage("%s has no marketing templates outside the 24-hour window", name)
		}
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage("%s allows no marketing messages more than 24 hours after the customer's last message", name)
	}
	inHumanWindow := lastInbound != nil && now.Sub(*lastInbound) < HumanAgentWindow
	switch {
	case kind == OutboundHuman && inHumanWindow:
		return ModeTag, TagHumanAgent, nil
	case kind == OutboundHuman:
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"Meta allows a person's reply on %s only within 7 days of the customer's last message (Human Agent). Ask the customer to message the page again", name)
	case kind == OutboundOrderUpdate && channel == string(contracts.ChannelMessenger) && now.Before(PostPurchaseTagRetiredAt):
		return ModeTag, TagPostPurchase, nil
	case kind == OutboundOrderUpdate:
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"Order updates on %s go out only within 24 hours of the customer's last message (Meta retired the POST_PURCHASE_UPDATE tag on 27 April 2026). The order page and SMS still reach the customer", name)
	}
	return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
		"More than 24 hours after the customer's last message, %s accepts only a person's reply (within 7 days). Automated messages wait until the customer writes again", name)
}

// channelName is how a channel is named in owner-facing messages.
func channelName(ch string) string {
	switch ch {
	case string(contracts.ChannelMessenger):
		return "Messenger"
	case string(contracts.ChannelInstagram):
		return "Instagram"
	case string(contracts.ChannelWhatsApp):
		return "WhatsApp"
	}
	return ch
}

// Private Replies (Messenger Platform, "Private Replies", read 2026-12-04): only one message can be sent to the
// person who commented, within 7 days of the comment.
const (
	PrivateReplyWindow      = 7 * 24 * time.Hour
	CodePrivateReplyUsed    = "private_reply_used"
	CodePrivateReplyExpired = "private_reply_window_closed"
)

// PrivateReplyRule refuses a second private reply to a comment and one sent more than 7 days after the comment
// (commentAt nil: the comment was not received through closer, only the one-reply rule applies).
func PrivateReplyRule(alreadyReplied bool, commentAt *time.Time, now time.Time) error {
	if alreadyReplied {
		return apperr.Unprocessable(CodePrivateReplyUsed, "Meta allows one private reply per comment; continue in the conversation once the customer answers")
	}
	if commentAt != nil && now.Sub(*commentAt) > PrivateReplyWindow {
		return apperr.Unprocessable(CodePrivateReplyExpired, "private replies must be sent within 7 days of the comment")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Missing details, handoff triggers, language
// ---------------------------------------------------------------------------------------------

// MissingFields lists what the agent must still ask, in asking order. Size and
// colour come first (per cart line), then quantity (only when askQty), then
// the customer's name, phone and address (only when needContact: in-chat
// orders or "collect before link").
func MissingFields(c ConvContext, askQty, needContact bool) []string {
	var out []string
	add := func(f string) {
		for _, x := range out {
			if x == f {
				return
			}
		}
		out = append(out, f)
	}
	for _, l := range c.Cart {
		if l.NeedsSize() {
			add("size")
		}
		if l.NeedsColor() {
			add("color")
		}
		if askQty && !l.QtyGiven {
			add("quantity")
		}
	}
	if needContact {
		if strings.TrimSpace(c.Name) == "" {
			add("name")
		}
		if c.Phone == "" {
			add("phone")
		}
		if c.Address == nil || strings.TrimSpace(c.Address.Line1) == "" || strings.TrimSpace(c.Address.District) == "" {
			add("address")
		}
	}
	return out
}

// HandoffDecision is the outcome of the pre-reply handoff checks.
type HandoffDecision struct {
	Handoff bool
	Reason  string
	Detail  string
}

// handoffCheck applies the handoff triggers (ai.md §4.4 and the module spec):
// explicit keywords, human_handoff / complaint intents, low confidence N times
// in a row, negative sentiment twice, unknown twice, the AI-turn budget.
// It also updates the streak counters in c.
func handoffCheck(c *ConvContext, u brain.Understanding, text string, cfg Settings) HandoffDecision {
	lower := strings.ToLower(text)
	for _, k := range cfg.HandoffKeywords {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" && containsKeyword(lower, k) {
			return HandoffDecision{true, HandoffCustomerRequest, "keyword:" + k}
		}
	}
	switch u.Intent {
	case brain.IntentHumanHandoff:
		return HandoffDecision{true, HandoffCustomerRequest, "intent"}
	case brain.IntentComplaint:
		if u.Confidence >= cfg.MinConfidence {
			return HandoffDecision{true, HandoffComplaint, "intent"}
		}
	}
	if u.Sentiment.Label == "negative" {
		c.NegativeStreak++
	} else {
		c.NegativeStreak = 0
	}
	if c.NegativeStreak >= 2 {
		return HandoffDecision{true, HandoffComplaint, "negative_sentiment"}
	}
	if u.Confidence < cfg.MinConfidence {
		c.LowConfidenceStreak++
	} else {
		c.LowConfidenceStreak = 0
	}
	if u.Intent == brain.IntentUnknown {
		c.UnknownStreak++
	} else {
		c.UnknownStreak = 0
	}
	if cfg.LowConfidenceHandoffAfter > 0 && c.LowConfidenceStreak >= cfg.LowConfidenceHandoffAfter {
		return HandoffDecision{true, HandoffLowConfidence, "low_confidence"}
	}
	if c.UnknownStreak >= 2 {
		return HandoffDecision{true, HandoffLowConfidence, "unknown_twice"}
	}
	if cfg.MaxAITurnsBeforeHandoff > 0 && c.AITurns >= cfg.MaxAITurnsBeforeHandoff {
		return HandoffDecision{true, HandoffPolicy, "max_ai_turns"}
	}
	if c.GuardrailRejections >= 2 {
		return HandoffDecision{true, HandoffPolicy, "guardrail_rejections"}
	}
	return HandoffDecision{}
}

// containsKeyword matches k as a whole word for Latin text, as a substring for Bengali script.
func containsKeyword(lower, k string) bool {
	if !isLatin(k) {
		return strings.Contains(lower, k)
	}
	idx := 0
	for {
		i := strings.Index(lower[idx:], k)
		if i < 0 {
			return false
		}
		start, end := idx+i, idx+i+len(k)
		before := start == 0 || !isWordByte(lower[start-1])
		after := end == len(lower) || !isWordByte(lower[end])
		if before && after {
			return true
		}
		idx = start + 1
	}
}

func isWordByte(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' }

func isLatin(s string) bool {
	for _, r := range s {
		if r >= 128 {
			return false
		}
	}
	return true
}

// ReplyLanguage chooses the reply language: the customer's detected language
// when the tenant replies in it ("mixed" reads Bengali script), else the
// conversation's language, else the tenant default.
func ReplyLanguage(detected, conversation string, allowed []string, fallback string) string {
	ok := func(l string) bool {
		for _, a := range allowed {
			if a == l {
				return true
			}
		}
		return len(allowed) == 0 && (l == brain.LangBengali || l == brain.LangEnglish || l == brain.LangBanglish)
	}
	if detected == brain.LangMixed {
		detected = brain.LangBengali
	}
	// brand guidelines §10.2: Banglish in → Bengali script out when the merchant does not reply in Banglish
	if !ok(brain.LangBanglish) && ok(brain.LangBengali) {
		if detected == brain.LangBanglish {
			detected = brain.LangBengali
		}
		if conversation == brain.LangBanglish {
			conversation = brain.LangBengali
		}
	}
	for _, l := range []string{detected, conversation, fallback} {
		if l != "" && ok(l) {
			return l
		}
	}
	if len(allowed) > 0 {
		return allowed[0]
	}
	return brain.LangBanglish
}

// CaptureName returns a plausible customer name from a reply to "what is your
// name?" (1–5 words of letters, no digits), or "".
func CaptureName(text string) string {
	t := strings.TrimSpace(text)
	for _, p := range []string{"amar nam", "amar naam", "my name is", "name:", "naam:", "nam:", "আমার নাম", "i am", "ami"} {
		if strings.HasPrefix(strings.ToLower(t), p) {
			t = strings.TrimSpace(t[len(p):])
			break
		}
	}
	t = strings.Trim(t, " .,!।:-")
	words := strings.Fields(t)
	if len(words) == 0 || len(words) > 5 || len([]rune(t)) > 60 {
		return ""
	}
	for _, r := range t {
		if unicode.IsDigit(r) {
			return ""
		}
		if !(unicode.IsLetter(r) || unicode.IsSpace(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || r == '.' || r == '\'' || r == '-') {
			return ""
		}
	}
	return t
}

// BuildAddress turns captured text + district into a courier address.
func BuildAddress(text, district string) *contracts.Address {
	text = strings.TrimSpace(text)
	if text == "" && district == "" {
		return nil
	}
	return &contracts.Address{Line1: text, District: district, Country: "BD"}
}

// matchVariant selects the variants matching size/colour (case-insensitive;
// empty = any). It returns every match so callers can ask when ambiguous.
func matchVariant(variants []contracts.Product, size, color string) []contracts.Product {
	var out []contracts.Product
	for _, v := range variants {
		vs, vc := strings.TrimSpace(v.Attributes["size"]), strings.TrimSpace(v.Attributes["color"])
		if vc == "" {
			vc = strings.TrimSpace(v.Attributes["colour"])
		}
		if size != "" && !strings.EqualFold(vs, size) {
			continue
		}
		if color != "" && !strings.EqualFold(vc, color) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// variantOptions lists the distinct sizes and colours of variants (input order).
func variantOptions(variants []contracts.Product) (sizes, colors []string) {
	seenS, seenC := map[string]bool{}, map[string]bool{}
	for _, v := range variants {
		if s := strings.TrimSpace(v.Attributes["size"]); s != "" && !seenS[strings.ToUpper(s)] {
			seenS[strings.ToUpper(s)] = true
			sizes = append(sizes, s)
		}
		c := strings.TrimSpace(v.Attributes["color"])
		if c == "" {
			c = strings.TrimSpace(v.Attributes["colour"])
		}
		if c != "" && !seenC[strings.ToLower(c)] {
			seenC[strings.ToLower(c)] = true
			colors = append(colors, c)
		}
	}
	sortSizes(sizes)
	return sizes, colors
}

var sizeRank = map[string]int{"XXS": 1, "XS": 2, "S": 3, "M": 4, "L": 5, "XL": 6, "XXL": 7, "2XL": 7, "XXXL": 8, "3XL": 8, "4XL": 9, "FREE": 10}

// sortSizes orders sizes as customers expect: XS < S < M < L < XL < XXL, numeric
// sizes ascending (38, 40, 42), anything else after them in input order.
func sortSizes(sizes []string) {
	key := func(s string) (int, float64) {
		u := strings.ToUpper(strings.TrimSpace(s))
		if r, ok := sizeRank[u]; ok {
			return 0, float64(r)
		}
		var f float64
		if _, err := fmt.Sscanf(u, "%g", &f); err == nil {
			return 1, f
		}
		return 2, 0
	}
	sort.SliceStable(sizes, func(i, j int) bool {
		gi, vi := key(sizes[i])
		gj, vj := key(sizes[j])
		if gi != gj {
			return gi < gj
		}
		return vi < vj
	})
}

// recentInboundWithin trims the per-contact inbound timestamps to the last
// minute and reports whether a new one stays within limit per minute.
func recentInboundWithin(c *ConvContext, now time.Time, limit int) bool {
	cut := now.Add(-time.Minute)
	kept := c.RecentInbound[:0]
	for _, t := range c.RecentInbound {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	c.RecentInbound = append(kept, now)
	return limit <= 0 || len(c.RecentInbound) <= limit
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
