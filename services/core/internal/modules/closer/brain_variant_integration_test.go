package closer_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/modules/closer"
)

// variantBrain is the configured brain that records the variant and mode of every reply request.
type variantBrain struct {
	brain.Client
	mu  sync.Mutex
	got []brain.ReplyRequest
	// answer, when set, rewrites the reply of a request that asked for the own model (what the brain says phrased it)
	answer func(r brain.Reply) brain.Reply
}

func (b *variantBrain) Reply(ctx context.Context, req brain.ReplyRequest) (brain.Reply, error) {
	b.mu.Lock()
	b.got = append(b.got, req)
	answer := b.answer
	b.mu.Unlock()
	r, err := b.Client.Reply(ctx, req)
	if err == nil && answer != nil && req.Variant == closer.VariantOwn {
		r = answer(r)
	}
	return r, err
}

func (b *variantBrain) take() []brain.ReplyRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.got
	b.got = nil
	return out
}

// Beta D5 M4 (D-1693): Owletly's own model answers a workspace only when an operator turned closer.llm_variant on for
// it, and only on the model path (llm_enabled); the brain's adapter gate then decides whether the own model or the base
// phrases it. Off, or in template mode, no request asks for it.
func TestReplyRequestsAskForTheOwnModelOnlyUnderTheFlag(t *testing.T) {
	h := newHarness(t)
	rec := &variantBrain{Client: h.env.Deps.Integr.Brain()}
	h.env.Deps.Integr.SetBrain(rec)
	if h.env.Deps.Flags.Enabled(h.ctx, h.env.Tenant, closer.FlagLLMVariant) {
		t.Fatal("closer.llm_variant is on by default")
	}

	check := func(user, want, wantMode string) {
		t.Helper()
		h.sandbox(t, "messenger", user, "A2 er dam koto?", map[string]any{"name": "Rahim"})
		got := rec.take()
		if len(got) == 0 {
			t.Fatal("no reply was phrased through owletly-brain")
		}
		for _, r := range got {
			if r.Variant != want || r.Mode != wantMode {
				t.Fatalf("reply request variant %q mode %q, want %q %q", r.Variant, r.Mode, want, wantMode)
			}
		}
	}
	check("psid-v1", "", "template") // the defaults: no model, no variant

	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagLLMVariant, true, "test"); err != nil {
		t.Fatal(err)
	}
	check("psid-v2", "", "template") // the flag alone: still templates (llm_enabled is off), so no model is asked

	h.setSettings(t, map[string]any{"llm_enabled": true})
	check("psid-v3", closer.VariantOwn, "auto")

	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagLLMVariant, false, "test"); err != nil {
		t.Fatal(err)
	}
	check("psid-v4", "", "auto")
}

// Review 2026-12-25: the A/B under closer.llm_variant is readable per message. A reply that asked for the own model
// carries llm_variant_own when the own model wrote it (its provider is selfhosted_own, which is Owletly's own writer)
// and llm_variant_fallback when the base model or the templates did; a workspace without the flag carries neither.
func TestRepliesRecordWhichVariantPhrasedThem(t *testing.T) {
	h := newHarness(t)
	rec := &variantBrain{Client: h.env.Deps.Integr.Brain()}
	h.env.Deps.Integr.SetBrain(rec)
	h.setSettings(t, map[string]any{"llm_enabled": true})

	flags := func(user string) closer.Message {
		t.Helper()
		return reply(t, h.sandbox(t, "messenger", user, "A2 er dam koto?", map[string]any{"name": "Rahim"}))
	}
	has := func(m closer.Message, flag string) bool { return slices.Contains(m.Flags, flag) }

	m := flags("psid-f0") // the flag off: no variant was asked for, nothing to record
	if has(m, closer.FlagVariantOwn) || has(m, closer.FlagVariantFallback) {
		t.Fatalf("a workspace without closer.llm_variant has variant flags %v", m.Flags)
	}
	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagLLMVariant, true, "test"); err != nil {
		t.Fatal(err)
	}

	// the own model phrased it
	rec.answer = func(r brain.Reply) brain.Reply {
		r.Provider, r.Variant, r.VariantFallbackReason = "selfhosted_own", closer.VariantOwn, ""
		return r
	}
	m = flags("psid-f1")
	if !has(m, closer.FlagVariantOwn) || has(m, closer.FlagVariantFallback) {
		t.Fatalf("an own-model reply has flags %v, want %s", m.Flags, closer.FlagVariantOwn)
	}
	if m.Provider == nil || *m.Provider != "selfhosted_own" {
		t.Fatalf("an own-model reply's provider is %v, want selfhosted_own", m.Provider)
	}

	// own asked for, the adapter gate closed: the base answered and the brain said why
	rec.answer = func(r brain.Reply) brain.Reply {
		r.Variant, r.VariantFallbackReason = closer.VariantBase, "own_model_gate_closed"
		return r
	}
	m = flags("psid-f2")
	if has(m, closer.FlagVariantOwn) || !has(m, closer.FlagVariantFallback) {
		t.Fatalf("a base reply to an own request has flags %v, want %s", m.Flags, closer.FlagVariantFallback)
	}

	// a brain that reports no variant at all is never counted as the own model
	rec.answer = func(r brain.Reply) brain.Reply {
		r.Variant, r.VariantFallbackReason = "", ""
		return r
	}
	if m = flags("psid-f3"); has(m, closer.FlagVariantOwn) || !has(m, closer.FlagVariantFallback) {
		t.Fatalf("an unreported variant has flags %v, want %s", m.Flags, closer.FlagVariantFallback)
	}

	// the own model's text that core's guardrail replaces is not the own model's reply any more
	rec.answer = func(r brain.Reply) brain.Reply {
		r.Text, r.Provider, r.Variant, r.VariantFallbackReason = "Ajke matro 99999 taka!", "selfhosted_own", closer.VariantOwn, ""
		return r
	}
	m = flags("psid-f4")
	if !has(m, closer.FlagGuardrailFallback) || has(m, closer.FlagVariantOwn) || !has(m, closer.FlagVariantFallback) {
		t.Fatalf("an own reply replaced by core's guardrail has flags %v", m.Flags)
	}
}

// Review 2026-12-25: closer_llm_variant_replies_total{variant,reason} carries the outcome of each reply that asked for
// the own model, and a reply the brain's routing sent to the template before any model was asked (template_path: a
// greeting, a phone or an address, confirm, cancel, order status) is no part of the A/B: neither flagged nor counted,
// so it never reads as the adapter failing. A template text that core's guardrail replaces stays out of it too.
func TestTheVariantMetricCountsOnlyRepliesAModelWasAskedFor(t *testing.T) {
	h := newHarness(t)
	rec := &variantBrain{Client: h.env.Deps.Integr.Brain()}
	h.env.Deps.Integr.SetBrain(rec)
	h.setSettings(t, map[string]any{"llm_enabled": true})
	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagLLMVariant, true, "test"); err != nil {
		t.Fatal(err)
	}
	counts := func() map[string]float64 {
		t.Helper()
		samples, err := h.env.Deps.Metrics.Summary("closer_llm_variant_replies_total")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, s := range samples {
			out[s.Labels["variant"]+"/"+s.Labels["reason"]] += s.Value
		}
		return out
	}
	send := func(user string, answer func(r brain.Reply) brain.Reply) (closer.Message, map[string]float64) {
		t.Helper()
		rec.answer = answer
		before := counts()
		m := reply(t, h.sandbox(t, "messenger", user, "A2 er dam koto?", map[string]any{"name": "Rahim"}))
		after, delta := counts(), map[string]float64{}
		for k, v := range after {
			if d := v - before[k]; d != 0 {
				delta[k] = d
			}
		}
		return m, delta
	}
	has := func(m closer.Message, flag string) bool { return slices.Contains(m.Flags, flag) }
	one := func(delta map[string]float64, key string) {
		t.Helper()
		if len(delta) != 1 || delta[key] != 1 {
			t.Fatalf("closer_llm_variant_replies_total moved by %v, want %s +1", delta, key)
		}
	}

	m, d := send("psid-m1", func(r brain.Reply) brain.Reply {
		r.Provider, r.Variant, r.VariantFallbackReason = "selfhosted_own", closer.VariantOwn, ""
		return r
	})
	one(d, "own/none")
	m, d = send("psid-m2", func(r brain.Reply) brain.Reply {
		r.Provider, r.Variant, r.VariantFallbackReason = "template", closer.VariantBase, "own_model_failed"
		return r
	})
	one(d, "base/own_model_failed")
	if !has(m, closer.FlagVariantFallback) {
		t.Fatalf("an own-model failure has flags %v, want %s", m.Flags, closer.FlagVariantFallback)
	}
	_, d = send("psid-m3", func(r brain.Reply) brain.Reply {
		r.Variant, r.VariantFallbackReason = closer.VariantBase, "own_model_gate_closed"
		return r
	})
	one(d, "base/own_model_gate_closed")
	_, d = send("psid-m4", func(r brain.Reply) brain.Reply {
		r.Text, r.Provider, r.Variant, r.VariantFallbackReason = "Ajke matro 99999 taka!", "selfhosted_own", closer.VariantOwn, ""
		return r
	})
	one(d, "base/core_guardrail")

	// the template path: no flag, no count
	m, d = send("psid-m5", func(r brain.Reply) brain.Reply {
		r.Provider, r.Variant, r.VariantFallbackReason = "template", closer.VariantBase, "template_path"
		return r
	})
	if len(d) != 0 || has(m, closer.FlagVariantOwn) || has(m, closer.FlagVariantFallback) {
		t.Fatalf("a template-path reply moved the metric by %v and has flags %v", d, m.Flags)
	}
	m, d = send("psid-m6", func(r brain.Reply) brain.Reply {
		r.Text, r.Provider, r.Variant, r.VariantFallbackReason = "Ajke matro 99999 taka!", "template", closer.VariantBase, "template_path"
		return r
	})
	if len(d) != 0 || !has(m, closer.FlagGuardrailFallback) || has(m, closer.FlagVariantFallback) {
		t.Fatalf("a template-path reply core's guardrail replaced moved the metric by %v and has flags %v", d, m.Flags)
	}
}
