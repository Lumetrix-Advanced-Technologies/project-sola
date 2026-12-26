package closer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

func currentTenant(tx pgx.Tx) uuid.UUID { return db.CurrentTenant(tx) }

// outbound is one message closer wants to send.
type outbound struct {
	ConvID         uuid.UUID
	Sender         string // ai | human | system
	SenderUserID   *uuid.UUID
	Type           string
	Body           string
	QuickReplies   []contracts.QuickReply
	Attachments    []Attachment
	Template       string
	TemplateLang   string
	TemplateParams []string
	Purpose        string // transactional (default) | marketing
	ReplyTo        *uuid.UUID
	IdempotencyKey string
	Intent         string
	Language       string
	TextProvider   string // who wrote the text: owletly-brain | core-heuristic | closer | human
	Flags          []string
	CommentID      string // Private Reply to this comment instead of a thread message
	Human          bool   // a staff member typed it in the inbox (Meta's Human Agent tag; never an API key or the AI)
	OrderUpdate    bool   // an order status update generated from an order event (Meta's message-tag policy)
	// Mutate runs in the queueing transaction with the locked conversation
	// (stage/context changes commit together with the queued message).
	Mutate func(tx pgx.Tx, c *Conversation) error
}

// deliver queues, sends and records an outbound message:
//
//  1. tx1: lock the conversation, apply Mutate, insert the message as
//     "queued" (unique by idempotency key / reply-to), update timestamps.
//     A duplicate key returns the existing message (sent → done; queued or
//     failed → resent): retries never double-send a delivered message.
//  2. provider send outside any transaction (network I/O never holds locks).
//  3. tx2: record sent/failed + provider message id.
//
// Meta window rules are applied before anything is written; a refused
// message returns contracts.ErrOutsideMessagingWindow and stores nothing.
func (s *service) deliver(ctx context.Context, tenantID uuid.UUID, cfg Settings, ob outbound) (Message, error) {
	if ob.Purpose == "" {
		ob.Purpose = contracts.PurposeTransactional
	}
	if ob.Type == "" {
		ob.Type = TypeText
		if len(ob.QuickReplies) > 0 {
			ob.Type = TypeButtons
		}
	}
	var (
		msg      Message
		conv     Conversation
		existing bool
		tag      string
		mode     string
	)
	optIn := s.trainingOptIn(ctx, tenantID) // read before the transaction (beta D5; only sandbox messages use it)
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getConversation(ctx, tx, ob.ConvID, true)
		if err != nil {
			return err
		}
		if ob.IdempotencyKey != "" {
			if m, ok, err := s.st.messageByIdempotencyKey(ctx, tx, ob.IdempotencyKey); err != nil {
				return err
			} else if ok {
				msg, conv, existing = m, c, true
				return nil
			}
		}
		if ob.ReplyTo != nil {
			if m, ok, err := s.st.aiReplyFor(ctx, tx, *ob.ReplyTo); err != nil {
				return err
			} else if ok && ob.Sender == SenderAI {
				msg, conv, existing = m, c, true
				return nil
			}
		}
		now := s.now()
		switch {
		case c.Sandbox:
			mode = ModeFree
		case ob.CommentID != "":
			// a private reply opens its own thread (no 24-hour window), but only once per comment and within 7 days
			replied, commentAt, err := s.st.privateReplyState(ctx, tx, ob.CommentID)
			if err != nil {
				return err
			}
			if err := PrivateReplyRule(replied, commentAt, now); err != nil {
				return err
			}
			mode = ModeFree
		default:
			kind := OutboundAutomated
			switch {
			case ob.Human:
				kind = OutboundHuman
			case ob.OrderUpdate:
				kind = OutboundOrderUpdate
			}
			mode, tag, err = OutboundRule(c.Channel, ob.Purpose, kind, WindowOpen(c.LastInboundAt, now, cfg.MessagingWindowHours),
				ob.Template != "", c.LastInboundAt, now)
			if err != nil {
				return err
			}
		}
		if mode == ModeTemplate && ob.Template == "" {
			return contracts.ErrOutsideMessagingWindow
		}
		if ob.Mutate != nil {
			if err := ob.Mutate(tx, &c); err != nil {
				return err
			}
		}
		typ := ob.Type
		payload := map[string]any{}
		if len(ob.QuickReplies) > 0 {
			payload["quick_replies"] = ob.QuickReplies
		}
		if mode == ModeTemplate || (ob.Template != "" && ob.Body == "") {
			typ = TypeTemplate
			payload["template"] = map[string]any{"name": ob.Template, "language": ob.TemplateLang, "params": ob.TemplateParams}
		}
		if tag != "" {
			payload["tag"] = tag
		}
		if ob.CommentID != "" {
			payload["comment_id"] = ob.CommentID
		}
		if len(payload) == 0 {
			payload = nil
		}
		m := Message{ID: ids.New(), ConversationID: c.ID, Channel: c.Channel, Direction: DirOut, Sender: ob.Sender,
			SenderUserID: ob.SenderUserID, Type: typ, Body: ob.Body, Attachments: ob.Attachments, Payload: payload,
			Intent: strPtr(ob.Intent), Language: strPtr(ob.Language), Provider: strPtr(ob.TextProvider), Status: MsgQueued,
			ReplyToMessageID: ob.ReplyTo, IdempotencyKey: strPtr(ob.IdempotencyKey), Flags: ob.Flags, CreatedAt: now, UpdatedAt: now,
			trainingOptIn: optIn && c.Sandbox}
		conflict := conflictNone
		switch {
		case ob.IdempotencyKey != "":
			conflict = conflictIdempotency
		case ob.ReplyTo != nil && ob.Sender == SenderAI:
			conflict = conflictReplyTo
		}
		ok, err := s.st.insertMessage(ctx, tx, tenantID, m, conflict)
		if err != nil {
			return err
		}
		if !ok { // lost a race with a concurrent identical send
			return errDuplicateSend
		}
		c.LastMessageAt, c.LastOutboundAt = &now, &now
		if ob.Sender == SenderHuman || ob.Sender == SenderAI {
			c.UnreadCount = 0
		}
		if err := s.st.updateConversation(ctx, tx, &c); err != nil {
			return err
		}
		msg, conv = m, c
		return nil
	})
	if errors.Is(err, errDuplicateSend) {
		return s.existingMessage(ctx, tenantID, ob)
	}
	if err != nil {
		return Message{}, err
	}
	if existing {
		if msg.Status != MsgQueued && msg.Status != MsgFailed {
			return msg, nil // already delivered: idempotent
		}
		if p, ok := msg.Payload["tag"].(string); ok {
			tag = p
		}
	}
	return s.transmit(ctx, tenantID, cfg, conv, msg, ob, tag)
}

var errDuplicateSend = errors.New("closer: duplicate send")

func (s *service) existingMessage(ctx context.Context, tenantID uuid.UUID, ob outbound) (Message, error) {
	var m Message
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var ok bool
		var err error
		if ob.IdempotencyKey != "" {
			m, ok, err = s.st.messageByIdempotencyKey(ctx, tx, ob.IdempotencyKey)
		} else if ob.ReplyTo != nil {
			m, ok, err = s.st.aiReplyFor(ctx, tx, *ob.ReplyTo)
		}
		if err == nil && !ok {
			err = apperr.Conflict("duplicate_send", "message is being sent concurrently")
		}
		return err
	})
	return m, err
}

// transmit sends a queued message through the channel provider and records the outcome.
func (s *service) transmit(ctx context.Context, tenantID uuid.UUID, cfg Settings, conv Conversation, msg Message, ob outbound, tag string) (Message, error) {
	prov, provName, err := s.accountProvider(ctx, tenantID, cfg, conv.Channel, conv.AccountID, conv.Sandbox)
	var res channel.SendResult
	metered := templateAction(conv, msg, ob) // action tokens (usage.go): a WhatsApp template outside a broadcast
	if err == nil && metered != "" {
		if err = s.reserveTemplate(ctx, tenantID, metered, msg.ID); err != nil {
			metered = "" // nothing held: the message is not sent (failed with tokens_exhausted)
		}
	}
	if err == nil {
		om := channel.OutboundMessage{RecipientID: conv.ExternalThreadID, Text: msg.Body, Tag: tag}
		for _, q := range ob.QuickReplies {
			om.QuickReplies = append(om.QuickReplies, channel.QuickReply{Title: q.Title, Payload: q.Payload})
		}
		for _, a := range msg.Attachments {
			om.Attachments = append(om.Attachments, channel.Attachment{Type: a.Type, URL: a.URL, Caption: a.Caption})
		}
		if msg.Type == TypeTemplate {
			om.Text = ""
			om.TemplateName, om.TemplateLanguage, om.TemplateParams = ob.Template, ob.TemplateLang, ob.TemplateParams
			if om.TemplateLanguage == "" {
				om.TemplateLanguage = cfg.WhatsAppTemplateLanguage
			}
		}
		if conv.Channel == channel.WhatsApp && strings.HasPrefix(om.RecipientID, "+") {
			om.RecipientID = strings.TrimPrefix(om.RecipientID, "+")
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		if ob.CommentID != "" {
			res, err = prov.PrivateReply(sctx, ob.CommentID, om)
		} else {
			res, err = prov.Send(sctx, om)
		}
		cancel()
	}
	status, errText := MsgSent, ""
	if err != nil {
		status, errText = MsgFailed, truncate(err.Error(), 500)
	}
	if uerr := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		at, err := s.st.setDelivery(ctx, tx, msg.ID, status, provName, res.MessageID, errText)
		msg.UpdatedAt = at
		return err
	}); uerr != nil {
		return msg, uerr
	}
	msg.Status, msg.Error = status, strPtr(errText)
	if res.MessageID != "" {
		msg.ProviderMessageID = &res.MessageID
	}
	if metered != "" {
		s.settleTemplate(ctx, tenantID, metered, msg.ID, status == MsgSent)
	}
	inc(s.m.messages, DirOut, conv.Channel, msg.Sender)
	if err != nil {
		if apperr.HasCode(err, channel.CodeAuthFailed) && !conv.Sandbox {
			s.flagAccountAttention(ctx, tenantID, conv.Channel, conv.AccountID, err.Error())
		}
		s.d.Log.Warn("closer: send failed", "conversation_id", conv.ID, "channel", conv.Channel, "err", err)
		if errors.Is(err, ikit.ErrUnavailable) {
			return msg, err // retryable (jobs back off; the queued row is resent)
		}
		return msg, apperr.From(err)
	}
	return msg, nil
}

// SendInput is a human reply from the inbox.
type SendInput struct {
	Text           string                 `json:"text"`
	QuickReplyID   *uuid.UUID             `json:"quick_reply_id"`
	Buttons        []contracts.QuickReply `json:"buttons"`
	Attachments    []Attachment           `json:"attachments"`
	TemplateName   string                 `json:"template_name"`
	TemplateLang   string                 `json:"template_language"`
	TemplateParams []string               `json:"template_params"`
	KeepAutopilot  bool                   `json:"keep_autopilot"`
	IdempotencyKey string                 `json:"idempotency_key"`
}

// SendHuman sends an agent's reply. A human reply turns the AI off for the
// conversation (the agent took over) unless keep_autopilot is set.
func (s *service) SendHuman(ctx context.Context, tenantID, convID uuid.UUID, userID *uuid.UUID, in SendInput) (Message, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Message{}, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.QuickReplyID != nil {
		var q QuickReply
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			if q, err = s.st.getQuickReply(ctx, tx, *in.QuickReplyID); err != nil {
				return err
			}
			return s.st.useQuickReply(ctx, tx, q.ID)
		}); err != nil {
			return Message{}, err
		}
		if in.Text == "" {
			in.Text = q.Body
		}
	}
	var fes []apperr.FieldError
	if in.Text == "" && in.TemplateName == "" && len(in.Attachments) == 0 {
		fes = append(fes, apperr.Field("text", "required", "text, a quick reply, attachments or a template is required"))
	}
	if len([]rune(in.Text)) > 4000 {
		fes = append(fes, apperr.Field("text", "too_long", "at most 4000 characters"))
	}
	if len(in.Buttons) > 10 {
		fes = append(fes, apperr.Field("buttons", "too_many", "at most 10 buttons"))
	}
	for _, a := range in.Attachments {
		if !strings.HasPrefix(a.URL, "https://") {
			fes = append(fes, apperr.Field("attachments", "invalid", "attachment urls must be https"))
			break
		}
	}
	if len(fes) > 0 {
		return Message{}, apperr.Invalid("invalid message", fes...)
	}
	typ := TypeText
	switch {
	case len(in.Buttons) > 0:
		typ = TypeButtons
	case len(in.Attachments) > 0:
		typ = in.Attachments[0].Type
		if typ == "" {
			typ = TypeFile
		}
	case strings.Contains(in.Text, "https://"):
		typ = TypeLink
	}
	key := ""
	if in.IdempotencyKey != "" {
		key = "human:" + convID.String() + ":" + in.IdempotencyKey
	}
	return s.deliver(ctx, tenantID, cfg, outbound{ConvID: convID, Sender: SenderHuman, SenderUserID: userID, Type: typ, Body: in.Text,
		QuickReplies: in.Buttons, Attachments: in.Attachments, Template: in.TemplateName, TemplateLang: in.TemplateLang,
		// an API key (an automation or an AI assistant over MCP) is not a person: no Human Agent tag outside 24 hours
		TemplateParams: in.TemplateParams, Human: userID != nil, TextProvider: "human", IdempotencyKey: key,
		Mutate: func(tx pgx.Tx, c *Conversation) error {
			if !in.KeepAutopilot {
				c.Autopilot = false
			}
			if c.Status == StatusClosed {
				c.Status, c.ClosedAt = StatusOpen, nil
			}
			return nil
		}})
}
