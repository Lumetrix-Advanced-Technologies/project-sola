package closer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

var _ contracts.UsageCounter = messengerPort{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): ai_conversations = the
// conversations the AI agent answered in [from, to) (at least one AI message; counts only, never a message).
func (p messengerPort) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	if key != contracts.LimitAIConversations {
		return 0, false, nil
	}
	var n int64
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(DISTINCT conversation_id) FROM closer.messages WHERE tenant_id = $1 AND sender = 'ai'
			AND created_at >= $2 AND created_at < $3`, tenantID, from, to).Scan(&n)
	})
	return n, err == nil, err
}

// --- action tokens (ADR-0027, founders' D-1124): the customer conversation -------------------------------------------
//
// The agent's replies are charged per CUSTOMER CONVERSATION (founders' fix of 2026-12-12: "one customer, up to 24 hours or
// 20 replies"): an AUTO-REPLY (rules and templates, no AI model: action auto_reply, 3 tokens) or an AI CHAT (an AI model
// wrote at least one reply: action ai_chat, 15 tokens). A conversation is charged at the highest type used in it, never
// both: one that began with auto-replies and later gets a model's reply is upgraded and pays only the difference (billing
// charges 15 − 3 = 12 under the same action id, so it totals 15, never 18), and a conversation answered only by templates
// never pays for an AI chat. The action id is the conversation's: "msg:<the inbound message that opened it>"; each turn
// holds its tokens under its own id ("turn:<its inbound message>") while it runs and settles them to the conversation once
// its reply is stored, as the type its reply actually was (the brain's provider: a model, or "template" / closer's and
// core's own texts). The reply that opens a conversation carries FlagAIChat or FlagAutoReply, the one that upgrades it
// FlagAIChatUpgrade; the inbox and billing history show what each conversation was billed as. Counts and ids only: never
// the message (D-746). The merchant's sandbox is never metered.
//
// At zero (enforce mode; ADR-0027 §5, "never block order taking"): a conversation already paid for keeps answering at
// its type (an order in progress completes; an auto-reply conversation stays on templates when the balance cannot pay
// the upgrade); a new conversation whose AI chat cannot be paid is answered with auto-replies if the balance pays those
// (no model is called), else gets the fixed holding reply and goes to the merchant's team (tokensHandoff). Order pages,
// checkout and the team's own replies never use tokens.

// Message flags of the metered customer conversation.
const (
	// FlagAIChat marks the reply that opened a conversation charged as an AI chat (an AI model wrote it).
	FlagAIChat = "ai_chat"
	// FlagAutoReply marks the reply that opened a conversation charged as an auto-reply (rules and templates, no model).
	FlagAutoReply = "auto_reply"
	// FlagAIChatUpgrade marks the AI-model reply that upgraded an auto-reply conversation to an AI chat (charged the
	// difference).
	FlagAIChatUpgrade = "ai_chat_upgrade"
	// FlagTokensExhausted marks the reply sent instead of the AI's when the workspace had no action tokens left.
	FlagTokensExhausted = "tokens_exhausted"
)

// Billed types of a conversation (Conversation.BilledType): the action it is charged as.
const (
	BilledAutoReply = contracts.ActionAutoReply
	BilledAIChat    = contracts.ActionAIChat
)

// aiChatHoldTTL bounds a turn's hold: a turn settles or releases it within seconds; a crashed turn's hold is freed by
// billing's sweeper (and charged if its reply was stored: the retried turn settles it).
const aiChatHoldTTL = 30 * time.Minute

// convMeter is one turn's metering of the customer conversation it belongs to.
type convMeter struct {
	id            string // the conversation's action id ("msg:<the inbound message that opened it>")
	opening       bool   // this turn opens a new conversation
	billed        string // an open conversation's type before this turn (auto_reply | ai_chat)
	metered       bool   // the opening turn is metered: its reply is charged as the type it turns out to be
	upgradable    bool   // an open auto-reply conversation whose upgrade to an AI chat is metered
	hold          string // the action this turn holds under its own id ("" = none)
	templatesOnly bool   // the balance cannot pay an AI chat: no AI model this turn (enforce)
	model         bool   // decided in send: an AI model wrote the reply
}

// conversationActionID is the action id of the customer conversation an inbound message opens.
func conversationActionID(inbound uuid.UUID) string { return "msg:" + inbound.String() }

// turnHoldID is the id a turn holds its tokens under.
func turnHoldID(inbound uuid.UUID) string { return "turn:" + inbound.String() }

// templateProviders wrote a reply without an AI model: closer's and core's own texts and the brain's templates.
var templateProviders = map[string]bool{"": true, "closer": true, "human": true, brain.ProviderHeuristic: true, "template": true,
	brain.ProviderBrain: true}

// modelWrote reports whether a reply's provider is an AI model (the brain names the backend that wrote it: selfhosted,
// gemini, openrouter …; "template" when its templates did). The brain's generic name (a reply that did not say) counts
// as a template: a conversation is never charged as an AI chat on a guess.
func modelWrote(provider string) bool { return !templateProviders[strings.TrimSpace(provider)] }

// meterConversation decides, before the model may run, what this turn may cost and holds it (billing's optional
// contracts.Tokens). It returns false only when a new conversation cannot be paid even as an auto-reply in enforce mode
// (the caller then hands the thread to a person); every other outcome, a billing failure included, lets the agent answer
// (fail open). It may restrict the turn to templates (templatesOnly).
func (t *turn) meterConversation(ctx context.Context) bool {
	if t.conv.Sandbox {
		return true
	}
	tok, err := ports.Get[contracts.Tokens](t.s.d.Ports)
	if err != nil || tok == nil {
		return true
	}
	w, open, err := t.s.openConversation(ctx, t.tid, t.conv.ID, t.now, nil)
	if err != nil {
		t.s.d.Log.Warn("closer: conversation window", "conversation_id", t.conv.ID, "err", err)
		return true
	}
	m := &t.meter
	hold := turnHoldID(t.in.ID)
	reserve := func(action string) (contracts.TokenResult, error) {
		return tok.Reserve(ctx, t.tid, contracts.TokenCharge{Action: action, ActionID: m.id, HoldID: hold, Units: 1, TTL: aiChatHoldTTL})
	}
	if open {
		m.id, m.billed = w.id, w.billed
		if w.billed == BilledAIChat || !t.cfg.LLMEnabled {
			return true // paid at the highest type, or no model may answer: nothing more to charge
		}
		// an auto-reply conversation the model may answer: hold the difference to an AI chat
		res, err := reserve(contracts.ActionAIChat)
		switch {
		case contracts.IsTokensExhausted(err):
			m.templatesOnly = true // the conversation stays an auto-reply (already paid): templates only
		case err != nil:
			t.s.d.Log.Warn("closer: hold an AI chat upgrade (the agent answers)", "conversation_id", t.conv.ID, "err", err)
		case res.Metered || res.FailOpen:
			m.upgradable, m.hold = true, contracts.ActionAIChat
		}
		return true
	}
	m.id, m.opening = conversationActionID(t.in.ID), true
	action := contracts.ActionAutoReply
	if t.cfg.LLMEnabled {
		action = contracts.ActionAIChat
	}
	res, err := reserve(action)
	if contracts.IsTokensExhausted(err) && action == contracts.ActionAIChat {
		// the balance cannot pay an AI chat: answer with auto-replies if it pays those (no model is called)
		m.templatesOnly, action = true, contracts.ActionAutoReply
		res, err = reserve(action)
	}
	switch {
	case contracts.IsTokensExhausted(err):
		return false
	case err != nil:
		t.s.d.Log.Warn("closer: hold a conversation (the agent answers)", "conversation_id", t.conv.ID, "err", err)
	case res.Metered || res.FailOpen:
		m.metered, m.hold = true, action
	}
	return true
}

// conversationFlags labels the reply about to be stored once its text is composed: the reply that opens a metered
// conversation says what it is charged as, the model's reply that upgrades an auto-reply conversation says so.
func (t *turn) conversationFlags(provider string) {
	m := &t.meter
	m.model = modelWrote(provider)
	switch {
	case m.opening && m.metered && m.model:
		t.outFlags = append(t.outFlags, FlagAIChat)
	case m.opening && m.metered:
		t.outFlags = append(t.outFlags, FlagAutoReply)
	case !m.opening && m.upgradable && m.model:
		t.outFlags = append(t.outFlags, FlagAIChatUpgrade)
	}
}

// settleConversation charges the turn once its reply is stored (replied: sent, or queued to be resent) as the type the
// reply was, and frees the turn's hold otherwise (pre-empted by a person, or nothing to charge). Best effort and
// idempotent: billing queues a failed settlement itself.
func (t *turn) settleConversation(ctx context.Context, replied bool) {
	m := t.meter
	t.meter.hold, t.meter.metered, t.meter.upgradable = "", false, false
	if m.hold == "" && !m.metered && !m.upgradable {
		return
	}
	tok, err := ports.Get[contracts.Tokens](t.s.d.Ports)
	if err != nil || tok == nil {
		return
	}
	hold := turnHoldID(t.in.ID)
	charge := ""
	switch {
	case replied && m.opening && m.metered && m.model:
		charge = contracts.ActionAIChat
	case replied && m.opening && m.metered:
		charge = contracts.ActionAutoReply
	case replied && m.upgradable && m.model:
		charge = contracts.ActionAIChat // the upgrade: billing charges only the difference
	}
	if charge != "" {
		_, err = tok.Settle(ctx, t.tid, contracts.TokenSettle{Action: charge, ActionID: m.id, Units: 1, HoldAction: firstNonEmpty(m.hold, charge), HoldID: hold})
	} else if m.hold != "" {
		_, err = tok.Release(ctx, t.tid, m.hold, hold)
	}
	if err != nil {
		t.s.d.Log.Warn("closer: settle conversation tokens", "conversation_id", t.conv.ID, "err", err)
	}
}

// settleStoredReply charges a turn that stored its reply but stopped before charging it (the retried turn finds the
// reply): what its flags say it opened or upgraded, idempotently. The turn's hold is freed whichever action it held.
func (t *turn) settleStoredReply(ctx context.Context, prior Message) {
	charge, id := "", conversationActionID(t.in.ID)
	switch {
	case prior.HasFlag(FlagAIChat):
		charge = contracts.ActionAIChat
	case prior.HasFlag(FlagAutoReply):
		charge = contracts.ActionAutoReply
	case prior.HasFlag(FlagAIChatUpgrade):
		at := prior.CreatedAt
		w, _, err := t.s.openConversation(ctx, t.tid, t.conv.ID, at, &at)
		if err != nil || w.id == "" {
			t.s.d.Log.Warn("closer: the conversation of a stored upgrade", "conversation_id", t.conv.ID, "err", err)
			return
		}
		charge, id = contracts.ActionAIChat, w.id
	default:
		return
	}
	tok, err := ports.Get[contracts.Tokens](t.s.d.Ports)
	if err != nil || tok == nil {
		return
	}
	hold := turnHoldID(t.in.ID)
	// the hold was an AI chat when a model could answer; free the other kind first (a no-op when there is none)
	held := contracts.ActionAutoReply
	if t.cfg.LLMEnabled || charge == contracts.ActionAIChat {
		held = contracts.ActionAIChat
	}
	other := contracts.ActionAIChat
	if held == contracts.ActionAIChat {
		other = contracts.ActionAutoReply
	}
	if _, err := tok.Release(ctx, t.tid, other, hold); err != nil {
		t.s.d.Log.Warn("closer: free a stored reply's hold", "conversation_id", t.conv.ID, "err", err)
	}
	if _, err := tok.Settle(ctx, t.tid, contracts.TokenSettle{Action: charge, ActionID: id, Units: 1, HoldAction: held, HoldID: hold}); err != nil {
		t.s.d.Log.Warn("closer: settle a stored reply's conversation", "conversation_id", t.conv.ID, "err", err)
	}
}

// convWindow is a conversation's latest metered customer conversation.
type convWindow struct {
	id     string    // its action id
	billed string    // auto_reply | ai_chat
	start  time.Time // its opening reply
}

// openConversation finds the thread's latest metered customer conversation (as of before, when set: the replies stored
// up to then) and reports whether it is still open at now: less than contracts.AIChatWindow since its opening reply and
// fewer than contracts.AIChatMaxReplies agent replies since.
func (s *service) openConversation(ctx context.Context, tenantID, convID uuid.UUID, now time.Time, before *time.Time) (convWindow, bool, error) {
	var w convWindow
	open := false
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var flags []string
		var replyTo *uuid.UUID
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id, created_at, reply_to_message_id, flags FROM closer.messages WHERE tenant_id = $1 AND conversation_id = $2
			AND sender = 'ai' AND flags && $3::text[] AND ($4::timestamptz IS NULL OR created_at <= $4)
			ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, convID, []string{FlagAIChat, FlagAutoReply}, before).Scan(&id, &w.start, &replyTo, &flags)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		w.id = conversationActionID(id)
		if replyTo != nil {
			w.id = conversationActionID(*replyTo)
		}
		w.billed = BilledAutoReply
		if slices.Contains(flags, FlagAIChat) {
			w.billed = BilledAIChat
		}
		var replies int
		var upgraded bool
		if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(bool_or($4 = ANY(flags)), false) FROM closer.messages
			WHERE tenant_id = $1 AND conversation_id = $2 AND sender = 'ai' AND created_at >= $3`,
			tenantID, convID, w.start, FlagAIChatUpgrade).Scan(&replies, &upgraded); err != nil {
			return err
		}
		if upgraded {
			w.billed = BilledAIChat
		}
		open = now.Before(w.start.Add(contracts.AIChatWindow)) && replies < contracts.AIChatMaxReplies
		return nil
	})
	return w, open, err
}

// billedTypes maps conversations to what their latest metered customer conversation is billed as (auto_reply | ai_chat;
// absent when none was metered): the latest reply that opened or upgraded one says.
func (store) billedTypes(ctx context.Context, tx pgx.Tx, convIDs []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(convIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (conversation_id) conversation_id, flags FROM closer.messages
		WHERE conversation_id = ANY($1) AND sender = 'ai' AND flags && $2::text[]
		ORDER BY conversation_id, created_at DESC, id DESC`, convIDs, []string{FlagAIChat, FlagAutoReply, FlagAIChatUpgrade})
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var flags []string
		if err := rows.Scan(&id, &flags); err != nil {
			return nil, err
		}
		out[id] = BilledAutoReply
		if slices.Contains(flags, FlagAIChat) || slices.Contains(flags, FlagAIChatUpgrade) {
			out[id] = BilledAIChat
		}
	}
	return out, rows.Err()
}

// tokensHandoff is the zero-balance turn (ADR-0027 §5): the AI stops; a fixed holding reply tells the customer a person
// will answer, and the thread is handed to the team (whose quick replies are one click away for them). No model is called
// and no quick reply is chosen automatically.
func (t *turn) tokensHandoff() {
	t.lang = ReplyLanguage(t.conv.Language, t.conv.Language, t.cfg.ReplyLanguages, t.cfg.DefaultLanguage)
	t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "tokens_exhausted"})
	t.intent = "" // compose sends closerText as is (no model)
	t.closerText = phrase(t.lang, "ধন্যবাদ! আমাদের টিমের একজন শিগগিরই আপনাকে উত্তর দেবেন।",
		"Dhonnobad! Amader team-er ekjon shiggiri apnake uttor deben.", "Thank you! A member of our team will reply to you shortly.")
	t.outFlags = append(t.outFlags, FlagTokensExhausted)
}

// --- action tokens: WhatsApp promotions (broadcasts) --------------------------------------------------------------------

// broadcastMetered reports whether a broadcast may send WhatsApp marketing templates (action whatsapp_marketing; replies
// and Messenger / Instagram broadcasts are not metered).
func broadcastMetered(b Broadcast) bool {
	return b.TemplateName != "" && b.Channel != string(contracts.ChannelMessenger) && b.Channel != string(contracts.ChannelInstagram)
}

// broadcastActionID is a broadcast's metered action id.
func broadcastActionID(id uuid.UUID) string { return "broadcast:" + id.String() }

// reserveBroadcast holds a broadcast's tokens before its first message (one per recipient), so a broadcast is never
// half-sent for want of tokens. It returns the zero-balance refusal (enforce mode); any other failure lets it send (fail
// open: its settlement charges what it sent).
func (s *service) reserveBroadcast(ctx context.Context, tid uuid.UUID, b Broadcast, recipients int) error {
	if !broadcastMetered(b) || recipients <= 0 {
		return nil
	}
	tok, err := ports.Get[contracts.Tokens](s.d.Ports)
	if err != nil || tok == nil {
		return nil
	}
	_, err = tok.Reserve(ctx, tid, contracts.TokenCharge{Action: contracts.ActionWhatsAppMarketing, ActionID: broadcastActionID(b.ID),
		Units: int64(recipients), TTL: 24 * time.Hour})
	if contracts.IsTokensExhausted(err) {
		return err
	}
	if err != nil {
		s.d.Log.Warn("closer: reserve broadcast tokens (it sends)", "broadcast_id", b.ID, "err", err)
	}
	return nil
}

// settleBroadcast charges the WhatsApp templates a finished or cancelled broadcast delivered (the rest of its hold is
// freed); best effort (billing queues a failed settlement itself).
func (s *service) settleBroadcast(ctx context.Context, tid uuid.UUID, b Broadcast) {
	if !broadcastMetered(b) {
		return
	}
	tok, err := ports.Get[contracts.Tokens](s.d.Ports)
	if err != nil || tok == nil {
		return
	}
	var sent int64
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM closer.broadcast_recipients r JOIN closer.messages m ON m.tenant_id = r.tenant_id AND m.id = r.message_id
			WHERE r.tenant_id = $1 AND r.broadcast_id = $2 AND r.status = 'sent' AND m.channel = $3 AND m.type = $4`,
			tid, b.ID, string(contracts.ChannelWhatsApp), TypeTemplate).Scan(&sent)
	}); err != nil {
		s.d.Log.Warn("closer: count broadcast templates", "broadcast_id", b.ID, "err", err)
		return
	}
	if sent == 0 {
		_, err = tok.Release(ctx, tid, contracts.ActionWhatsAppMarketing, broadcastActionID(b.ID))
	} else {
		_, err = tok.Settle(ctx, tid, contracts.TokenSettle{Action: contracts.ActionWhatsAppMarketing, ActionID: broadcastActionID(b.ID), Units: sent})
	}
	if err != nil {
		s.d.Log.Warn("closer: settle broadcast tokens", "broadcast_id", b.ID, "err", err)
	}
}

// --- action tokens: WhatsApp template messages outside a broadcast ------------------------------------------------------

// templateAction is the metered action of a message closer is about to send ("" = not metered): a WhatsApp template
// outside a broadcast (an order update, a person's template outside the 24-hour window, a template another module sends
// through the Messenger port) is whatsapp_utility, or whatsapp_marketing when its purpose is marketing. Replies inside
// the window, Messenger and Instagram, broadcasts (they hold their own tokens: reserveBroadcast) and the merchant's
// sandbox are not metered.
func templateAction(conv Conversation, msg Message, ob outbound) string {
	if msg.Type != TypeTemplate || conv.Channel != string(contracts.ChannelWhatsApp) || conv.Sandbox || ob.TextProvider == "broadcast" {
		return ""
	}
	if ob.Purpose == contracts.PurposeMarketing {
		return contracts.ActionWhatsAppMarketing
	}
	return contracts.ActionWhatsAppUtility
}

// templateActionID is a template message's metered action id (the message: a resend of the same message is the same
// action).
func templateActionID(msgID uuid.UUID) string { return "msg:" + msgID.String() }

// reserveTemplate holds a template message's tokens before it goes out. It returns the zero-balance refusal (enforce
// mode: template messages pause, replies inside the window continue); any other failure lets it go (fail open).
func (s *service) reserveTemplate(ctx context.Context, tid uuid.UUID, action string, msgID uuid.UUID) error {
	tok, err := ports.Get[contracts.Tokens](s.d.Ports)
	if err != nil || tok == nil {
		return nil
	}
	_, err = tok.Reserve(ctx, tid, contracts.TokenCharge{Action: action, ActionID: templateActionID(msgID), Units: 1, TTL: time.Hour})
	if contracts.IsTokensExhausted(err) {
		return err
	}
	if err != nil {
		s.d.Log.Warn("closer: reserve template tokens (it sends)", "message_id", msgID, "err", err)
	}
	return nil
}

// settleTemplate charges a template message the provider accepted, or frees the hold of one it refused (best effort;
// billing queues a failed settlement itself).
func (s *service) settleTemplate(ctx context.Context, tid uuid.UUID, action string, msgID uuid.UUID, sent bool) {
	tok, err := ports.Get[contracts.Tokens](s.d.Ports)
	if err != nil || tok == nil {
		return
	}
	if sent {
		_, err = tok.Settle(ctx, tid, contracts.TokenSettle{Action: action, ActionID: templateActionID(msgID), Units: 1})
	} else {
		_, err = tok.Release(ctx, tid, action, templateActionID(msgID))
	}
	if err != nil {
		s.d.Log.Warn("closer: settle template tokens", "message_id", msgID, "err", err)
	}
}

// setBilledTypes fills Conversation.BilledType (one query for a page of conversations).
func (st store) setBilledTypes(ctx context.Context, tx pgx.Tx, cs []Conversation) error {
	ids := make([]uuid.UUID, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	billed, err := st.billedTypes(ctx, tx, ids)
	if err != nil {
		return err
	}
	for i := range cs {
		cs[i].BilledType = billed[cs[i].ID]
	}
	return nil
}
