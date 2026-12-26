package closer

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// =================================================================================================
// reply: brain phrasing → guardrail → deliver (state changes commit with the queued reply)
// =================================================================================================

func (t *turn) persona(ctx context.Context) map[string]any {
	shop := t.s.tenantName(ctx, t.tid)
	p := map[string]any{"name": personaName(t.cfg.PersonaName, shop)}
	if shop != "" {
		p["shop_name"] = shop
	}
	if t.cfg.LLMModel != "" {
		p["model_preference"] = t.cfg.LLMModel
	}
	return p
}

func (t *turn) compose(ctx context.Context) (text, provider string) {
	if t.intent == "" {
		return t.closerText, "closer"
	}
	// WorkspaceID keys owletly-brain's per-workspace daily LLM budget (review 2026-12-11: without it every
	// workspace shared one "unknown workspace" budget, and one busy shop sent every other shop to templates)
	mode := t.cfg.ReplyMode()
	if t.meter.templatesOnly { // the balance cannot pay an AI chat (enforce): auto-replies only, no model is called
		mode = "template"
	}
	req := brain.ReplyRequest{Intent: t.intent, Language: t.lang, Facts: t.facts, Persona: t.persona(ctx), Message: t.text,
		Mode: mode, WorkspaceID: t.tid.String()}
	// Owletly's own model (beta D5 M4, D-1693): an operator's per-workspace A/B; the brain's adapter gate decides
	if mode != "template" && t.s.d.Flags.Enabled(ctx, t.tid, FlagLLMVariant) {
		req.Variant = VariantOwn
	}
	var r brain.Reply
	var err error
	if t.s.d.Integr != nil {
		r, err = t.s.d.Integr.Brain().Reply(ctx, req)
	}
	if t.s.d.Integr == nil || err != nil || strings.TrimSpace(r.Text) == "" {
		r, _ = brain.NewHeuristic().Reply(ctx, req)
	}
	if r.Provider == brain.ProviderHeuristic {
		inc(t.s.m.brainFalls, "reply")
	}
	var outcome variantOutcome
	if req.Variant == VariantOwn {
		outcome = variantOf(r)
	}
	if v := CheckReply(r.Text, t.facts); len(v) > 0 {
		t.s.d.Log.Warn("closer: guardrail replaced a reply", "conversation_id", t.conv.ID, "violations", v)
		for _, x := range v {
			reason := x
			if i := strings.IndexByte(x, ':'); i > 0 {
				reason = x[:i]
			}
			inc(t.s.m.guardrail, reason)
		}
		t.outFlags = append(t.outFlags, FlagGuardrailFallback)
		t.conv.Context.GuardrailRejections++
		r, _ = brain.NewHeuristic().Reply(ctx, req)
		if outcome.variant == VariantOwn { // the own model's text did not reach the customer
			outcome = variantOutcome{VariantBase, "core_guardrail"}
		}
	}
	if req.Variant == VariantOwn {
		t.recordVariant(outcome)
	}
	text = strings.TrimSpace(r.Text)
	if t.closerText != "" {
		text = strings.TrimSpace(t.closerText + " " + text)
	}
	return text, r.Provider
}

// variantOutcome is which variant phrased a reply that asked for Owletly's own model (closer.llm_variant), and why
// not the own model when it did not.
type variantOutcome struct{ variant, reason string }

// variantTemplatePath is the brain's reason for a reply its routing sent to the template before any model was asked
// (template mode, a fast-path intent, a register the model does not phrase): the same text under either variant.
const variantTemplatePath = "template_path"

// variantOf reads owletly-brain's reply. Own only when the brain says the own model wrote the text; otherwise base,
// with the brain's reason (own_model_not_served, own_model_gate_closed, own_model_failed, template_path),
// brain_unavailable when core's local heuristic answered, or unreported for a brain that predates variants. compose
// turns an own outcome into core_guardrail when core's guardrail replaces the text.
func variantOf(r brain.Reply) variantOutcome {
	switch {
	case r.Provider == brain.ProviderHeuristic && r.VariantFallbackReason == "":
		return variantOutcome{VariantBase, "brain_unavailable"}
	case r.VariantFallbackReason != "":
		return variantOutcome{VariantBase, r.VariantFallbackReason}
	case r.Variant != VariantOwn:
		return variantOutcome{VariantBase, "unreported"}
	}
	return variantOutcome{VariantOwn, "none"}
}

// recordVariant puts the outcome on the message, so the A/B reads per message next to its provider, and counts it in
// closer_llm_variant_replies_total{variant,reason}. A template-path reply is left out of both (review 2026-12-25): no
// model was asked, so it says nothing about the own model and counting it as a fallback inflated the adapter's failures.
func (t *turn) recordVariant(o variantOutcome) {
	if o.reason == variantTemplatePath {
		return
	}
	if o.variant == VariantOwn {
		t.outFlags = append(t.outFlags, FlagVariantOwn)
	} else {
		t.outFlags = append(t.outFlags, FlagVariantFallback)
	}
	inc(t.s.m.variants, o.variant, o.reason)
}

func (t *turn) send(ctx context.Context) (Message, error) {
	text, provider := t.compose(ctx)
	t.conversationFlags(provider) // what the customer conversation is charged as (usage.go)
	if t.extra != "" {
		text = strings.TrimSpace(text + "\n" + t.extra)
	}
	c := &t.conv.Context
	c.AITurns++
	if t.u.Intent != "" {
		c.LastIntent = t.u.Intent
	}
	if text == "" {
		text = phrase(t.lang, "ধন্যবাদ!", "Dhonnobad!", "Thank you!")
	}
	typ := TypeText
	switch {
	case len(t.quick) > 0:
		typ = TypeButtons
	case t.checkout != "":
		typ = TypeLink
	}
	commentID := ""
	if t.in.Type == TypeComment {
		commentID, _ = t.in.Payload["comment_id"].(string)
	}
	replyTo := t.in.ID
	ob := outbound{ConvID: t.conv.ID, Sender: SenderAI, Type: typ, Body: text, QuickReplies: t.quick, ReplyTo: &replyTo,
		Intent: t.intent, Language: t.lang, TextProvider: provider, Flags: t.outFlags, CommentID: commentID,
		Mutate: func(tx pgx.Tx, cur *Conversation) error {
			if t.handoff == nil && (!cur.Autopilot || cur.Stage == StageHandoff) {
				return errPreempted
			}
			cur.Context = t.conv.Context
			cur.Language = t.conv.Language
			if cur.ContactID == nil {
				cur.ContactID = t.conv.ContactID
			}
			if t.stageTo != "" && t.stageTo != StageHandoff && CanMoveStage(cur.Stage, t.stageTo) {
				cur.Stage = t.stageTo
			}
			if t.orderID != nil {
				cur.OrderID = t.orderID
			}
			if t.handoff != nil {
				if err := t.s.handoffTx(ctx, tx, cur, t.handoff.Reason, t.handoff.Detail); err != nil {
					return err
				}
			}
			for _, e := range t.events {
				if err := t.s.publish(ctx, tx, t.tid, e.typ, e.subject, e.data); err != nil {
					return err
				}
			}
			if t.linkIssued != "" {
				if err := t.s.checkoutCAPI(ctx, tx, t.tid, t.cfg, *cur, t.linkIssued, t.checkoutValue()); err != nil {
					return err
				}
			}
			t.in.Flags = append(t.in.Flags, t.inFlags...)
			return t.s.st.setUnderstanding(ctx, tx, t.in)
		}}
	m, err := t.s.deliver(ctx, t.tid, t.cfg, ob)
	if errors.Is(err, errPreempted) {
		// still record what we understood
		_ = t.s.d.DB.InTenantTx(ctx, t.tid, func(tx pgx.Tx) error {
			t.in.Flags = append(t.in.Flags, t.inFlags...)
			return t.s.st.setUnderstanding(ctx, tx, t.in)
		})
	}
	return m, err
}

// trackBrain publishes closer.brain.degraded / recovered when owletly-brain (configured) stops / starts answering.
func (s *service) trackBrain(ctx context.Context, t *turn) {
	if s.d.Config.BrainURL == "" || t.u.Provider == "" {
		return
	}
	degraded := t.u.Provider == brain.ProviderHeuristic
	if degraded == t.state.BrainDegraded {
		return
	}
	err := s.d.DB.InTenantTx(ctx, t.tid, func(tx pgx.Tx) error {
		st, err := s.st.agentState(ctx, tx, true)
		if err != nil || st.BrainDegraded == degraded {
			return err
		}
		now := s.now()
		st.BrainDegraded = degraded
		typ := EvBrainRecovered
		if degraded {
			st.BrainDegradedAt, typ = &now, EvBrainDegraded
		} else {
			st.BrainDegradedAt = nil
		}
		if err := s.st.saveAgentState(ctx, tx, t.tid, ids.New(), st); err != nil {
			return err
		}
		return s.publish(ctx, tx, t.tid, typ, t.tid.String(), map[string]any{"reason": "brain_down", "fallback": "deterministic"})
	})
	if err != nil {
		s.d.Log.Warn("closer: brain state", "err", err)
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
