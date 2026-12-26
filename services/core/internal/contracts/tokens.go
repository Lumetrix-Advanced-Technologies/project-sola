// Owned by module billing (ADR-0027 action tokens, founders' D-1124 of 2026-12-11). Consumers must not edit; request
// changes from the owner. Added 2026-12-11; additive. 2026-12-12 (founders' pricing fixes): the auto-reply action, the
// conversation pair (auto_reply < ai_chat, charged at the highest type used, never both), hold ids and TokenResult.Billed.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Tokens meters Owletly's own metered services in prepaid ACTION TOKENS (ADR-0027). One balance per workspace; plans add
// monthly tokens, packs add bought tokens, the free start adds a one-time grant. A token is a prepayment for Owletly's
// own services only: never money, never transferable, never redeemable for cash, never used to pay a merchant or a
// shopper (D-587). Metering records action codes, counts and opaque ids only: never message content, a phone number or
// shopper data (D-746).
//
// It is an OPTIONAL port provided by billing: resolve it lazily (ports.Get at call time) and keep working without it.
// Callers FAIL OPEN: only IsTokensExhausted(err) means "do the zero-balance fallback" (the AI hands over to quick replies
// and a person, calls go to the manual queue, template messages pause, a full Shield check falls back to the basic
// check); any other error lets the action proceed (billing queues the charge itself when it can). Order taking,
// checkout, stock sync and the basic fraud check are never metered and must never call this port.
//
// Every call is idempotent per (tenant, action, action_id): a retry returns the first result (Replayed) and never
// charges twice. action_id is an opaque id the caller owns (a conversation-window id, a call id, an assessment id).
type Tokens interface {
	// Charge meters a one-step action (an AI chat window opening, a full Shield check, an SMS batch). In enforce mode a
	// balance that cannot pay refuses with tokens_exhausted (nothing is taken) unless in.Started says the action already
	// happened: then the shortfall (at most this action's tokens) is taken from the next tokens added.
	Charge(ctx context.Context, tenantID uuid.UUID, in TokenCharge) (TokenResult, error)
	// Reserve holds the tokens of an action whose size is known only at the end or that must not run half-way (calls,
	// broadcasts, live sessions). The hold expires after in.TTL (default 6 hours, at most 48) and is then released. A
	// hold may have its own id (in.HoldID) when one action id is held more than once (a customer conversation: once per
	// turn); for a conversation action it holds only what the conversation has not paid yet (ConversationActions).
	Reserve(ctx context.Context, tenantID uuid.UUID, in TokenCharge) (TokenResult, error)
	// Settle consumes a reservation's actual size (in.Units of the action plus in.ExtraUnits of its extra, e.g. call
	// minutes after the first two); more than was held is taken too (the action already happened). Settling an
	// action that was never reserved charges it as a started action. in.HoldAction / in.HoldID name the hold it frees
	// when that is not (Action, ActionID): a turn that held an AI chat and answered with templates settles an
	// auto_reply and frees its ai_chat hold.
	Settle(ctx context.Context, tenantID uuid.UUID, in TokenSettle) (TokenResult, error)
	// Release frees a reservation without consuming it (the call was not answered, the broadcast was cancelled).
	// actionID is the hold's id (TokenCharge.HoldID when the hold had one).
	Release(ctx context.Context, tenantID uuid.UUID, action, actionID string) (TokenResult, error)
	// Balance is the workspace's balance (the UI and the low-balance job).
	Balance(ctx context.Context, tenantID uuid.UUID) (TokenBalance, error)
}

// TokenMode is one of the constants below.
type TokenMode = string

// Token modes (billing setting tokens.mode; per workspace overridable by an operator).
const (
	TokenModeOff     TokenMode = "off"     // nothing metered
	TokenModeShadow  TokenMode = "shadow"  // metered, shown and warned about, never refused (a refusal is recorded as would_refuse)
	TokenModeEnforce TokenMode = "enforce" // metered actions stop at zero as listed in the catalogue's at_zero
)

// Metered action codes (catalogue setting pricing.actions; kb/product/pricing-v2.json is the source of truth).
const (
	ActionAutoReply         = "auto_reply"         // one customer conversation answered by rules and templates only, no AI model
	ActionAIChat            = "ai_chat"            // one customer conversation in which an AI model wrote a reply
	ActionAIDraft           = "ai_draft"           // one AI-written draft (coming soon; template drafts are free)
	ActionConfirmationCall  = "confirmation_call"  // one answered confirmation call up to 2 minutes (reserve / settle)
	ActionCallExtraMinute   = "call_extra_minute"  // each started minute of a confirmation call after the first 2
	ActionSMS               = "sms"                // one SMS segment to a shopper
	ActionSMSBranded        = "sms_branded"        // one SMS segment under the merchant's sender name
	ActionWhatsAppUtility   = "whatsapp_utility"   // one WhatsApp utility / authentication template message
	ActionWhatsAppMarketing = "whatsapp_marketing" // one WhatsApp marketing template message (reserve / settle)
	ActionShieldFullCheck   = "shield_full_check"  // one full COD risk check (unmetered on plans with full_shield)
	ActionLiveSession       = "live_session"       // one owlLIVE session (reserve / settle; unmetered with live_unlimited)
)

// A customer conversation (the founders' unit, 2026-12-12: "one customer, up to 24 hours or 20 replies") is what the
// agent's replies are charged per: it starts with the agent's first reply after the previous one ended and ends after
// AIChatWindow or AIChatMaxReplies replies (auto-replies and AI replies alike), whichever comes first. The names keep
// "AIChat" for compatibility; they bound auto-reply conversations too.
const (
	AIChatWindow     = 24 * time.Hour
	AIChatMaxReplies = 20
)

// ConversationActions are the actions a customer conversation is charged as, lowest first: an auto-reply (rules and
// templates, no AI model: 3 tokens) and an AI chat (a model wrote at least one reply: 15 tokens). A conversation is
// charged at the HIGHEST type used in it, never both: billing charges an auto-reply conversation that later gets an AI
// reply only the difference (an upgrade: 3 + 12 = 15, never 18), and an auto-reply of a conversation already charged as an
// AI chat costs nothing. The catalogue states the pair (pricing.actions[ai_chat].supersedes = auto_reply); the action
// id is the conversation's (closer: "msg:<the inbound message that opened it>").
var ConversationActions = []string{ActionAutoReply, ActionAIChat}

// TokenCharge is one metered action.
type TokenCharge struct {
	Action   string `json:"action"`
	ActionID string `json:"action_id"`
	// Units of the action (SMS segments, messages of a broadcast); default 1.
	Units int64 `json:"units,omitempty"`
	// Started: the action already happened (metered after the fact, e.g. a delivered message): never refused; in enforce
	// mode a shortfall becomes a debt taken from the next tokens added, in shadow mode a would_refuse record.
	Started bool `json:"started,omitempty"`
	// TTL of a reservation (Reserve only; 0 = 6 hours).
	TTL time.Duration `json:"ttl,omitempty"`
	// HoldID (Reserve only): the reservation's own id when it is not ActionID. A customer conversation (ActionID) is held
	// once per turn under the turn's id ("turn:<inbound message>"), settled to the conversation (TokenSettle.HoldID) or
	// released by the hold id.
	HoldID string `json:"hold_id,omitempty"`
}

// TokenSettle settles a reservation with the action's actual size.
type TokenSettle struct {
	Action   string `json:"action"`
	ActionID string `json:"action_id"`
	// Units of the action actually used (0 = the units reserved).
	Units int64 `json:"units,omitempty"`
	// ExtraUnits of the action's extra (call_extra_minute for a confirmation call).
	ExtraUnits int64 `json:"extra_units,omitempty"`
	// HoldAction / HoldID: the reservation this settlement frees when it is not (Action, ActionID) (defaults: Action,
	// ActionID). A conversation turn holds under its own id and may settle another action of the pair than it held (it
	// held an AI chat; templates answered: an auto_reply is charged and the AI-chat hold freed).
	HoldAction string `json:"hold_action,omitempty"`
	HoldID     string `json:"hold_id,omitempty"`
}

// Why an action was not metered (TokenResult.Reason when Metered is false).
const (
	TokenReasonModeOff        = "mode_off"         // tokens.mode is off
	TokenReasonUnmetered      = "unmetered_action" // an operator stopped metering this action (kill list or flag)
	TokenReasonIncluded       = "included"         // the workspace's plan includes it (e.g. full_shield, live_unlimited)
	TokenReasonComingSoon     = "coming_soon"      // the action is not sold yet
	TokenReasonFailOpen       = "fail_open"        // billing failed: the action proceeds, the charge is queued
	TokenReasonMeteringPaused = "metering_paused"  // the metering kill switch is off for this workspace or globally
)

// TokenResult is the outcome of a metered call.
type TokenResult struct {
	Mode     string `json:"mode"`
	Action   string `json:"action"`
	ActionID string `json:"action_id"`
	// Metered is false when nothing was counted (Reason says why).
	Metered bool   `json:"metered"`
	Reason  string `json:"reason,omitempty"`
	// Tokens is what the action costs; Charged what was taken from buckets; Held what a reservation holds; Debt the
	// shortfall of a started action taken from the next tokens added.
	Tokens  int64 `json:"tokens"`
	Charged int64 `json:"charged"`
	Held    int64 `json:"held"`
	Debt    int64 `json:"debt"`
	// WouldRefuse: in shadow mode, enforce would have refused this action.
	WouldRefuse bool `json:"would_refuse"`
	// Replayed: a repeat of an action already metered (idempotent).
	Replayed bool `json:"replayed"`
	// FailOpen: billing failed; the action proceeds and the charge is queued (bounded by a daily cap).
	FailOpen bool `json:"fail_open"`
	// Available is the balance left after the call.
	Available int64 `json:"available"`
	// Billed: for a conversation action (ConversationActions), what the conversation (the action id) is billed as after
	// the call: auto_reply or ai_chat (the highest type charged for it); empty when nothing is charged for it yet.
	Billed string `json:"billed,omitempty"`
}

// TokenBalance is a workspace's balance.
type TokenBalance struct {
	Mode TokenMode `json:"mode"`
	// Available = tokens left in open buckets − tokens held by reservations − debt (never below zero).
	Available int64 `json:"available"`
	Left      int64 `json:"left"` // tokens left in open buckets
	Held      int64 `json:"held"` // held by open reservations
	Debt      int64 `json:"debt"` // the shortfall of started actions, taken from the next tokens added
	// Allowance is this period's plan tokens plus pack tokens still valid (the base of the low-balance threshold).
	Allowance int64 `json:"allowance"`
	// LowAt is the low-balance threshold (max(low_percent of Allowance, low_floor_tokens)); Low and Empty its states.
	LowAt int64 `json:"low_at"`
	Low   bool  `json:"low"`
	Empty bool  `json:"empty"`
}

// ErrCodeTokensExhausted is the problem code of a refusal for want of tokens (enforce mode only).
const ErrCodeTokensExhausted = "tokens_exhausted"

// ErrTokensExhausted builds the refusal (422 tokens_exhausted).
func ErrTokensExhausted(action string, need, available int64) error {
	return apperr.Unprocessable(ErrCodeTokensExhausted, "the workspace has no action tokens left for "+action+"; buy a token pack or a plan in Billing").
		WithMeta("action", action).WithMeta("tokens", need).WithMeta("available", available)
}

// IsTokensExhausted reports whether err is the zero-balance refusal (the caller then runs its at_zero fallback).
func IsTokensExhausted(err error) bool { return apperr.HasCode(err, ErrCodeTokensExhausted) }
