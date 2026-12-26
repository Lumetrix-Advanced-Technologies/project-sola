package closer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// TurnResult is the outcome of one agent turn (also the sandbox response).
type TurnResult struct {
	Conversation  Conversation         `json:"conversation"`
	Inbound       Message              `json:"inbound"`
	Replies       []Message            `json:"replies"`
	Understanding *brain.Understanding `json:"understanding,omitempty" ts:"Understanding"`
	Skipped       string               `json:"skipped,omitempty"`
	HandoffReason HandoffReason        `json:"handoff_reason,omitempty"`
	OrderID       *uuid.UUID           `json:"order_id,omitempty"`
	CheckoutURL   string               `json:"checkout_url,omitempty"`
}

var (
	errKilled    = errors.New("closer: module killed for this tenant (D-059); turn deferred")
	errBusy      = apperr.Conflict("turn_in_progress", "another agent turn is running for this conversation")
	errPreempted = errors.New("closer: conversation taken over while the agent was thinking")
)

// Quick-reply payloads the agent offers.
const (
	PayloadConfirmOrder  = "CONFIRM_ORDER"
	PayloadChangeOrder   = "CHANGE_ORDER"
	PayloadConfirmCancel = "CONFIRM_CANCEL"
	PayloadKeepOrder     = "KEEP_ORDER"
	closerCancelReason   = "customer cancelled in chat (owlKEEPER)"
	turnLease            = 90 * time.Second
)

// runAgentJob is the closer.agent_turn job handler.
func (s *service) runAgentJob(ctx context.Context, j jobs.Job) error {
	var p struct {
		ConversationID uuid.UUID `json:"conversation_id"`
		MessageID      uuid.UUID `json:"message_id"`
		Force          bool      `json:"force"`
	}
	if err := j.Decode(&p); err != nil || j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("closer: bad agent_turn payload: %v", err))
	}
	if s.killed(ctx, *j.TenantID) {
		return jobs.RetryAfter(errKilled, 5*time.Minute)
	}
	_, err := s.RunTurn(ctx, *j.TenantID, p.ConversationID, p.MessageID, p.Force)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errBusy):
		return jobs.RetryAfter(err, 2*time.Second)
	case apperr.IsNotFound(err), apperr.HasCode(err, CodePrivateReplyUsed), apperr.HasCode(err, CodePrivateReplyExpired),
		apperr.HasCode(err, "outside_messaging_window"):
		return jobs.Permanent(err) // Meta's messaging policy refuses it: a retry cannot succeed
	}
	return err
}

// turn carries one agent turn's working state.
type turn struct {
	s        *service
	tid      uuid.UUID
	cfg      Settings
	conv     Conversation
	in       Message
	state    AgentState
	text     string
	u        brain.Understanding
	lang     string
	now      time.Time
	captured bool
	// what THIS message supplied (capture): the provide_phone / provide_address replies acknowledge the detail
	// ("we've noted your number"), so they may only be used when it was actually taken.
	gotPhone, gotAddress bool

	// decided reply
	intent     string
	facts      map[string]any
	closerText string
	extra      string
	quick      []contracts.QuickReply
	stageTo    string
	handoff    *HandoffDecision
	orderID    *uuid.UUID
	checkout   string
	inFlags    []string
	outFlags   []string
	meter      convMeter // the customer conversation this turn is charged to and its hold (usage.go)
	events     []pendingEvent
	linkIssued string // cart key of a checkout link issued in this turn (Conversions API InitiateCheckout)
}

type pendingEvent struct {
	typ, subject string
	data         any
}

// RunTurn runs the agent for one inbound message. force re-answers a message
// that already has an AI reply (ops action closer.reprocess_message).
func (s *service) RunTurn(ctx context.Context, tenantID, convID, msgID uuid.UUID, force bool) (TurnResult, error) {
	start := time.Now()
	res := TurnResult{Replies: []Message{}}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return res, err
	}
	now := s.now()
	claimed := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		claimed, err = s.st.claimTurn(ctx, tx, convID, now, now.Add(turnLease))
		return err
	})
	if err != nil {
		return res, err
	}
	if !claimed {
		return res, errBusy
	}
	defer func() {
		if rerr := s.d.DB.InTenantTx(context.WithoutCancel(ctx), tenantID, func(tx pgx.Tx) error {
			return s.st.releaseTurn(context.WithoutCancel(ctx), tx, convID)
		}); rerr != nil {
			s.d.Log.Warn("closer: release turn lease", "conversation_id", convID, "err", rerr)
		}
	}()

	t := &turn{s: s, tid: tenantID, cfg: cfg, now: now, facts: map[string]any{}}
	var prior *Message
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if t.conv, err = s.st.getConversation(ctx, tx, convID, false); err != nil {
			return err
		}
		if t.in, err = s.st.getMessage(ctx, tx, msgID); err != nil {
			return err
		}
		if t.in.ConversationID != convID {
			return apperr.NotFound("message", msgID)
		}
		if t.state, err = s.st.agentState(ctx, tx, false); err != nil {
			return err
		}
		if force {
			return s.st.detachAIReply(ctx, tx, msgID)
		}
		if m, ok, err := s.st.aiReplyFor(ctx, tx, msgID); err != nil {
			return err
		} else if ok {
			prior = &m
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Conversation, res.Inbound = t.conv, t.in
	if t.in.Direction != DirIn {
		res.Skipped = "not_inbound"
		return res, nil
	}
	if prior != nil {
		// a turn that stored its reply but stopped before charging it: charge it now (idempotent)
		t.settleStoredReply(ctx, *prior)
		res.Replies = append(res.Replies, *prior)
		res.Skipped = "already_answered"
		if prior.Status == MsgQueued || prior.Status == MsgFailed { // crashed between queue and send: resend
			m, err := s.transmit(ctx, tenantID, cfg, t.conv, *prior, outbound{Sender: SenderAI}, "")
			res.Replies[0] = m
			return res, err
		}
		return res, nil
	}
	if skip := t.gate(ctx); skip != "" {
		res.Skipped = skip
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if err := s.st.addFlags(ctx, tx, t.in.ID, t.inFlags...); err != nil {
				return err
			}
			return s.st.saveContext(ctx, tx, t.conv.ID, t.conv.Context)
		})
		for _, f := range t.inFlags { // the response shows what was stored
			if !res.Inbound.HasFlag(f) {
				res.Inbound.Flags = append(res.Inbound.Flags, f)
			}
		}
		s.observe(start, "skipped:"+skip, t.u.Intent)
		return res, err
	}

	if t.meterConversation(ctx) { // action tokens (usage.go, ADR-0027): at zero in enforce mode the AI hands over
		t.decide(ctx)
	} else {
		t.tokensHandoff()
	}
	reply, err := t.send(ctx)
	// the conversation is charged once the reply is stored (sent, or queued to be resent) as the type the reply was (an
	// AI model's or templates'); a pre-empted turn stored none and its hold is freed
	t.settleConversation(ctx, reply.ID != uuid.Nil && !errors.Is(err, errPreempted))
	if errors.Is(err, errPreempted) {
		res.Skipped = "preempted"
		s.observe(start, "preempted", t.u.Intent)
		return res, nil
	}
	if reply.ID != uuid.Nil {
		res.Replies = append(res.Replies, reply)
	}
	if t.u.Intent != "" {
		u := t.u
		res.Understanding = &u
	}
	if t.handoff != nil {
		res.HandoffReason = t.handoff.Reason
	}
	res.OrderID, res.CheckoutURL = t.orderID, t.checkout
	if c, gerr := s.GetConversation(ctx, tenantID, convID); gerr == nil {
		res.Conversation = c
	}
	_ = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if m, gerr := s.st.getMessage(ctx, tx, msgID); gerr == nil {
			res.Inbound = m
		}
		return nil
	})
	s.trackBrain(ctx, t)
	outcome := "replied"
	switch {
	case err != nil:
		outcome = "send_failed"
	case t.handoff != nil:
		outcome = "handoff"
	}
	s.observe(start, outcome, t.u.Intent)
	return res, err
}

func (s *service) observe(start time.Time, outcome, intent string) {
	if intent == "" {
		intent = "none"
	}
	inc(s.m.turns, intent, outcome)
	if s.m.turnTime != nil {
		o := outcome
		if i := strings.IndexByte(o, ':'); i > 0 {
			o = o[:i]
		}
		s.m.turnTime.WithLabelValues(o).Observe(time.Since(start).Seconds())
	}
}

// gate decides whether the AI may answer at all ("" = yes).
func (t *turn) gate(ctx context.Context) string {
	c := t.conv
	switch {
	case c.Stage == StageHandoff || !c.Autopilot:
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_off"
	case t.state.AutopilotPaused:
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_paused"
	case !t.s.d.Flags.Enabled(ctx, t.tid, FlagAutopilot):
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_flag_off"
	case t.in.Type == TypeComment && !t.cfg.CommentPrivateReply:
		return "comment_replies_off"
	}
	if !c.Sandbox && !recentInboundWithin(&t.conv.Context, t.now, t.cfg.MaxInboundPerMinute) {
		t.inFlags = append(t.inFlags, FlagRateLimited)
		return "rate_limited"
	}
	return ""
}
