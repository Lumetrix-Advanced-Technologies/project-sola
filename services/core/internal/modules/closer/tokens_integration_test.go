package closer_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeTokens is billing's optional contracts.Tokens: it records charges and refuses when exhausted (enforce mode at zero).
type fakeTokens struct {
	contracts.Tokens
	mu        sync.Mutex
	charges   []contracts.TokenCharge
	reserves  []contracts.TokenCharge
	settles   []contracts.TokenSettle
	releases  []string
	exhausted bool
	// exhaustedFor refuses these actions only (the balance pays an auto-reply but not an AI chat)
	exhaustedFor map[string]bool
	fail         bool
	onReserve    func() // runs while the turn waits on its hold (a person takes the thread here)
}

func (f *fakeTokens) Charge(_ context.Context, _ uuid.UUID, in contracts.TokenCharge) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.charges = append(f.charges, in)
	switch {
	case f.exhausted:
		return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}, contracts.ErrTokensExhausted(in.Action, 15, 0)
	case f.fail:
		return contracts.TokenResult{}, context.DeadlineExceeded
	}
	return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, Metered: true, Tokens: 15, Charged: 15}, nil
}

func (f *fakeTokens) Reserve(_ context.Context, _ uuid.UUID, in contracts.TokenCharge) (contracts.TokenResult, error) {
	f.mu.Lock()
	f.reserves = append(f.reserves, in)
	hook, exhausted, fail := f.onReserve, f.exhausted || f.exhaustedFor[in.Action], f.fail
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	switch {
	case exhausted:
		return contracts.TokenResult{}, contracts.ErrTokensExhausted(in.Action, 112*in.Units, 0)
	case fail:
		return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, FailOpen: true}, nil // billing failed: the action proceeds
	}
	return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, Metered: true, Held: 112 * in.Units}, nil
}

func (f *fakeTokens) Settle(_ context.Context, _ uuid.UUID, in contracts.TokenSettle) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settles = append(f.settles, in)
	return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, Metered: true, Charged: 112 * in.Units}, nil
}

func (f *fakeTokens) Release(_ context.Context, _ uuid.UUID, action, actionID string) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, actionID)
	return contracts.TokenResult{Action: action, ActionID: actionID, Metered: true}, nil
}

func (f *fakeTokens) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.charges)
}

// conversationCalls are the holds and settlements of customer conversations (auto_reply, ai_chat), in order.
func (f *fakeTokens) conversationCalls() (reserves []contracts.TokenCharge, settles []contracts.TokenSettle, releases []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reserves {
		if slices.Contains(contracts.ConversationActions, r.Action) {
			reserves = append(reserves, r)
		}
	}
	for _, s := range f.settles {
		if slices.Contains(contracts.ConversationActions, s.Action) {
			settles = append(settles, s)
		}
	}
	for _, id := range f.releases {
		if strings.HasPrefix(id, "turn:") {
			releases = append(releases, id)
		}
	}
	return reserves, settles, releases
}

// modelBrain is the configured brain with an AI model for some messages: their replies come back from a model
// ("selfhosted"), the others from the brain's templates ("template"); a request in template mode never reaches the model.
type modelBrain struct {
	brain.Client
	mu    sync.Mutex
	model func(text string) bool
	modes []string
}

func (b *modelBrain) Reply(ctx context.Context, req brain.ReplyRequest) (brain.Reply, error) {
	b.mu.Lock()
	b.modes = append(b.modes, req.Mode)
	useModel := req.Mode != "template" && b.model(req.Message)
	b.mu.Unlock()
	r, err := b.Client.Reply(ctx, req)
	r.Provider = "template"
	if useModel {
		r.Provider, r.Model = "selfhosted", "gemma-3-4b"
	}
	return r, err
}

func (b *modelBrain) lastMode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.modes) == 0 {
		return ""
	}
	return b.modes[len(b.modes)-1]
}

// convTurn sends one customer message on PAGE-1 and returns the newest message of the thread (the agent's reply).
func convTurn(t *testing.T, h *harness, sender, text string) (closer.Message, uuid.UUID) {
	t.Helper()
	in := channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: sender, SenderName: "Rina", Text: text}
	if res := h.inbound(t, in); res.Stored != 1 {
		t.Fatalf("stored %+v", res)
	}
	h.env.RunJobs(t)
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	for _, c := range convs {
		if c.ExternalThreadID == sender || len(convs) == 1 {
			msgs := h.messages(t, c.ID)
			return msgs[0], c.ID
		}
	}
	t.Fatalf("no conversation for %s", sender)
	return closer.Message{}, uuid.Nil
}

// Founders' fix of 2026-12-12: a conversation answered by rules and templates only (no AI model; here the workspace has
// the LLM off) is an AUTO-REPLY: 3 tokens, never an AI chat's 15. It is held per turn (hold id "turn:<inbound>") and
// charged once per conversation ("msg:<the inbound that opened it>": 24 hours or 20 replies); the opening reply carries
// FlagAutoReply and the inbox shows billed_type auto_reply. At zero (enforce) a new conversation gets the fixed holding
// reply and a person; a billing failure lets the agent answer; the sandbox is never metered (ADR-0027 §5).
func TestTemplateConversationIsChargedAsAnAutoReplyNeverAnAIChat(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	h.connect(t, "messenger", "PAGE-1")
	first, conv := convTurn(t, h, "PSID-7", "A2 er dam koto?")
	reserves, settles, _ := tok.conversationCalls()
	inbound := h.messages(t, conv)[1]
	want := "msg:" + inbound.ID.String()
	if len(reserves) != 1 || reserves[0].Action != contracts.ActionAutoReply || reserves[0].ActionID != want ||
		reserves[0].HoldID != "turn:"+inbound.ID.String() {
		t.Fatalf("held %+v", reserves)
	}
	if len(settles) != 1 || settles[0].Action != contracts.ActionAutoReply || settles[0].ActionID != want ||
		settles[0].HoldAction != contracts.ActionAutoReply || settles[0].HoldID != reserves[0].HoldID {
		t.Fatalf("settled %+v", settles)
	}
	for _, r := range tok.reserves {
		if r.Action == contracts.ActionAIChat {
			t.Fatalf("a template conversation held an AI chat: %+v", r)
		}
	}
	if first.Sender != closer.SenderAI || !first.HasFlag(closer.FlagAutoReply) || first.HasFlag(closer.FlagAIChat) {
		t.Fatalf("the reply that opens it says auto-reply: %+v", first.Flags)
	}
	if c := h.conversation(t, conv); c.BilledType != closer.BilledAutoReply {
		t.Fatalf("the inbox labels it Auto-reply: %q", c.BilledType)
	}
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	if convs[0].BilledType != closer.BilledAutoReply {
		t.Fatalf("the inbox list labels it Auto-reply: %q", convs[0].BilledType)
	}
	// the same conversation: charged once
	h.env.Clock.Set(h.env.Clock.Now().Add(2 * time.Minute))
	second, _ := convTurn(t, h, "PSID-7", "A6 ache?")
	if r, s, _ := tok.conversationCalls(); len(r) != 1 || len(s) != 1 || second.HasFlag(closer.FlagAutoReply) {
		t.Fatalf("the same conversation is charged once: %d holds %d settles, flags %v", len(r), len(s), second.Flags)
	}
	// after 24 hours a new conversation starts
	h.env.Clock.Set(h.env.Clock.Now().Add(contracts.AIChatWindow + time.Minute))
	convTurn(t, h, "PSID-7", "A21 er dam?")
	if r, s, _ := tok.conversationCalls(); len(r) != 2 || len(s) != 2 || s[1].Action != contracts.ActionAutoReply {
		t.Fatalf("after 24 hours: %+v %+v", r, s)
	}
	// a billing failure: the agent answers (fail open)
	tok.fail = true
	h.env.Clock.Set(h.env.Clock.Now().Add(contracts.AIChatWindow + time.Minute))
	if m, _ := convTurn(t, h, "PSID-7", "A3 er dam?"); m.Sender != closer.SenderAI || m.HasFlag(closer.FlagTokensExhausted) {
		t.Fatalf("fail open %+v", m)
	}
	// no tokens left (enforce): a fixed holding reply, the thread goes to a person
	tok.fail, tok.exhausted = false, true
	h.env.Clock.Set(h.env.Clock.Now().Add(contracts.AIChatWindow + time.Minute))
	m, _ := convTurn(t, h, "PSID-7", "A8 er dam?")
	if !m.HasFlag(closer.FlagTokensExhausted) || m.HasFlag(closer.FlagAutoReply) || !(strings.Contains(m.Body, "টিম") || strings.Contains(strings.ToLower(m.Body), "team")) {
		t.Fatalf("zero balance reply %+v", m)
	}
	if c := h.conversation(t, conv); c.Stage != closer.StageHandoff || c.HandoffReason == nil {
		t.Fatalf("handed to a person: stage %s reason %v", c.Stage, c.HandoffReason)
	}
	// the merchant's sandbox is never metered
	before, _, _ := tok.conversationCalls()
	tok.exhausted = false
	h.sandbox(t, "messenger", "tester-1", "A2 er dam koto?")
	if after, _, _ := tok.conversationCalls(); len(after) != len(before) {
		t.Fatalf("sandbox metered: %d → %d", len(before), len(after))
	}
}

// With the LLM on, a conversation is an AI CHAT as soon as an AI model writes one of its replies, and only then: the turn
// holds an AI chat (15) under its own id; a reply the brain's templates wrote is settled as an auto-reply (3) and frees
// the hold; a later model reply in the same conversation upgrades it (billing charges only the difference, 12) and
// carries FlagAIChatUpgrade; a conversation already billed as an AI chat holds nothing more. When the balance cannot pay
// an AI chat (enforce) the turn is answered by templates as an auto-reply and the model is never asked.
func TestModelReplyMakesTheConversationAnAIChatOnlyThen(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	b := &modelBrain{Client: h.env.Deps.Integr.Brain(), model: func(text string) bool { return strings.Contains(text, "?") }}
	h.env.Deps.Integr.SetBrain(b)
	h.connect(t, "messenger", "PAGE-1")
	h.setSettings(t, map[string]any{"llm_enabled": true})

	// 1. a greeting the brain answers with a template: an auto-reply, the AI-chat hold freed by the settlement
	first, conv := convTurn(t, h, "PSID-8", "assalamu alaikum")
	reserves, settles, _ := tok.conversationCalls()
	opening := h.messages(t, conv)[1]
	id, hold1 := "msg:"+opening.ID.String(), "turn:"+opening.ID.String()
	if len(reserves) != 1 || reserves[0].Action != contracts.ActionAIChat || reserves[0].ActionID != id || reserves[0].HoldID != hold1 {
		t.Fatalf("the turn holds an AI chat: %+v", reserves)
	}
	if len(settles) != 1 || settles[0].Action != contracts.ActionAutoReply || settles[0].ActionID != id ||
		settles[0].HoldAction != contracts.ActionAIChat || settles[0].HoldID != hold1 {
		t.Fatalf("templates answered: charged as an auto-reply, the AI-chat hold freed: %+v", settles)
	}
	if !first.HasFlag(closer.FlagAutoReply) || first.HasFlag(closer.FlagAIChat) {
		t.Fatalf("opening reply %+v", first.Flags)
	}

	// 2. a question the model answers in the same conversation: the upgrade
	h.env.Clock.Set(h.env.Clock.Now().Add(time.Minute))
	second, _ := convTurn(t, h, "PSID-8", "A2 er dam koto?")
	reserves, settles, _ = tok.conversationCalls()
	msgs := h.messages(t, conv)
	hold2 := "turn:" + msgs[1].ID.String()
	if len(reserves) != 2 || reserves[1].Action != contracts.ActionAIChat || reserves[1].ActionID != id || reserves[1].HoldID != hold2 {
		t.Fatalf("the upgrade is held under the turn, charged to the conversation: %+v", reserves)
	}
	if len(settles) != 2 || settles[1].Action != contracts.ActionAIChat || settles[1].ActionID != id || settles[1].HoldID != hold2 {
		t.Fatalf("the upgrade is settled to the same conversation: %+v", settles)
	}
	if !second.HasFlag(closer.FlagAIChatUpgrade) || second.HasFlag(closer.FlagAIChat) {
		t.Fatalf("the upgrading reply %+v", second.Flags)
	}
	if c := h.conversation(t, conv); c.BilledType != closer.BilledAIChat {
		t.Fatalf("billed type after the upgrade %q", c.BilledType)
	}

	// 3. more questions in the conversation: already an AI chat, nothing more is held or charged
	h.env.Clock.Set(h.env.Clock.Now().Add(time.Minute))
	third, _ := convTurn(t, h, "PSID-8", "A6 ache?")
	if r, s, _ := tok.conversationCalls(); len(r) != 2 || len(s) != 2 || len(third.Flags) > 0 && (third.HasFlag(closer.FlagAIChat) || third.HasFlag(closer.FlagAIChatUpgrade)) {
		t.Fatalf("an AI chat is charged once: %d holds %d settles; flags %v", len(r), len(s), third.Flags)
	}

	// 4. a new conversation the model answers from the start: an AI chat
	h.env.Clock.Set(h.env.Clock.Now().Add(contracts.AIChatWindow + time.Minute))
	fourth, _ := convTurn(t, h, "PSID-8", "A21 er dam?")
	_, settles, _ = tok.conversationCalls()
	if last := settles[len(settles)-1]; last.Action != contracts.ActionAIChat || last.HoldAction != contracts.ActionAIChat || !fourth.HasFlag(closer.FlagAIChat) {
		t.Fatalf("a model's conversation %+v flags %v", last, fourth.Flags)
	}

	// 5. the balance pays an auto-reply but not an AI chat (enforce): templates answer, the model is never asked
	tok.exhaustedFor = map[string]bool{contracts.ActionAIChat: true}
	h.env.Clock.Set(h.env.Clock.Now().Add(contracts.AIChatWindow + time.Minute))
	fifth, _ := convTurn(t, h, "PSID-8", "A3 er dam koto?")
	reserves, settles, _ = tok.conversationCalls()
	if n := len(reserves); reserves[n-2].Action != contracts.ActionAIChat || reserves[n-1].Action != contracts.ActionAutoReply {
		t.Fatalf("an AI chat refused, an auto-reply held: %+v", reserves)
	}
	if last := settles[len(settles)-1]; last.Action != contracts.ActionAutoReply || last.HoldAction != contracts.ActionAutoReply {
		t.Fatalf("charged as an auto-reply: %+v", last)
	}
	if b.lastMode() != "template" || !fifth.HasFlag(closer.FlagAutoReply) || fifth.HasFlag(closer.FlagTokensExhausted) || fifth.Sender != closer.SenderAI {
		t.Fatalf("templates answer at a low balance: mode %q flags %v", b.lastMode(), fifth.Flags)
	}
	// … and an open auto-reply conversation whose upgrade cannot be paid stays on templates (free: already paid)
	h.env.Clock.Set(h.env.Clock.Now().Add(time.Minute))
	sixth, _ := convTurn(t, h, "PSID-8", "A8 ache?")
	if _, s, _ := tok.conversationCalls(); len(s) != len(settles) || b.lastMode() != "template" || sixth.HasFlag(closer.FlagAIChatUpgrade) {
		t.Fatalf("a refused upgrade: settles %d → %d, mode %q, flags %v", len(settles), len(s), b.lastMode(), sixth.Flags)
	}
	if c := h.conversation(t, conv); c.BilledType != closer.BilledAutoReply {
		t.Fatalf("billed type %q", c.BilledType)
	}
}

// A person takes the thread while the AI is thinking (review 2026-12-11, S4): the AI's reply is dropped and so is its
// charge (the turn's hold is released, nothing settled); when autopilot resumes, the next customer message opens the
// conversation and it is charged once. BUG: the chat was charged before the reply, so a pre-empted turn paid for an AI
// chat that never answered, and the next turn paid again.
func TestConversationPreemptedByAPersonIsNotCharged(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	h.connect(t, "messenger", "PAGE-1")
	var conv uuid.UUID
	tok.onReserve = func() { // the merchant takes the thread while the model is thinking
		convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
		conv = convs[0].ID
		testkit.Status(t, h.env.Do(t, "POST", "/v1/closer/conversations/"+conv.String()+"/takeover", h.env.Token(t, "sales"), nil), 200)
	}
	in := channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-9", SenderName: "Mita", Text: "A2 er dam koto?"}
	h.inbound(t, in)
	h.env.RunJobs(t)
	reserves, settles, releases := tok.conversationCalls()
	if len(reserves) != 1 || len(settles) != 0 || len(releases) != 1 || releases[0] != reserves[0].HoldID {
		t.Fatalf("pre-empted: held %+v settled %+v released %v", reserves, settles, releases)
	}
	for _, m := range h.messages(t, conv) {
		if m.Sender == closer.SenderAI {
			t.Fatalf("an AI reply was stored: %+v", m)
		}
	}
	// autopilot resumes: the next message opens the conversation, charged once
	tok.mu.Lock()
	tok.onReserve = nil
	tok.mu.Unlock()
	testkit.Status(t, h.env.Do(t, "POST", "/v1/closer/conversations/"+conv.String()+"/autopilot", h.env.Token(t, "sales"), map[string]any{"enabled": true}), 200)
	h.env.Clock.Set(h.env.Clock.Now().Add(time.Minute))
	in.Text = "A6 ache?"
	h.inbound(t, in)
	h.env.RunJobs(t)
	reserves, settles, _ = tok.conversationCalls()
	msgs := h.messages(t, conv)
	if len(reserves) != 2 || len(settles) != 1 || msgs[0].Sender != closer.SenderAI || !msgs[0].HasFlag(closer.FlagAutoReply) {
		t.Fatalf("after resuming: held %d settled %d, last %+v", len(reserves), len(settles), msgs[0])
	}
}

// A WhatsApp template broadcast holds one promotion per recipient before it starts (never half-sent), settles the
// templates it delivered and frees the rest; at zero (enforce) it does not start; a plain-text broadcast is not metered.
func TestWhatsAppBroadcastReservesAndSettlesTokens(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	h.connect(t, "whatsapp", "WA-1")
	c1 := h.contacts.put(contracts.Contact{Name: "WA one", Phone: "+8801911500011", MarketingOptIn: true}).ID
	c2 := h.contacts.put(contracts.Contact{Name: "WA two", Phone: "+8801911500012", MarketingOptIn: true}).ID
	c3 := h.contacts.put(contracts.Contact{Name: "No opt-in", Phone: "+8801911500013"}).ID
	mk := h.env.Token(t, "admin")
	send := func(body map[string]any) closer.Broadcast {
		t.Helper()
		rec := h.env.Do(t, "POST", "/v1/closer/broadcasts", mk, body)
		testkit.Status(t, rec, 201)
		b := testkit.JSON[closer.Broadcast](t, rec)
		testkit.Status(t, h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b.ID.String()+"/send", mk, nil), 202)
		h.env.RunJobs(t)
		rec = h.env.Do(t, "GET", "/v1/closer/broadcasts/"+b.ID.String(), mk, nil)
		return testkit.JSON[closer.Broadcast](t, rec)
	}
	promo := map[string]any{"name": "Promo", "audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{c1, c2, c3}},
		"channel": "whatsapp", "template_name": "winter_promo", "template_params": []string{"Fleece Hoodie"}, "body": "Winter promo"}
	b := send(promo)
	if b.Status != closer.BroadcastSent {
		t.Fatalf("broadcast %s %+v", b.Status, b.Stats)
	}
	if len(tok.reserves) != 1 || tok.reserves[0].Action != contracts.ActionWhatsAppMarketing || tok.reserves[0].Units != 3 ||
		tok.reserves[0].ActionID != "broadcast:"+b.ID.String() {
		t.Fatalf("reserve %+v", tok.reserves)
	}
	if len(tok.settles) != 1 || tok.settles[0].Units != 2 {
		t.Fatalf("settle the two templates delivered: %+v", tok.settles)
	}
	// plain text broadcasts (no template) are not metered
	plain := send(map[string]any{"name": "Text", "audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{c1}}, "channel": "whatsapp",
		"body": "hello"})
	if len(tok.reserves) != 1 || plain.Status != closer.BroadcastSent {
		t.Fatalf("plain broadcast metered: %+v", tok.reserves)
	}
	// no tokens left: the promotion does not start (and reaches nobody)
	tok.exhausted = true
	before := len(h.hubSim(t, "whatsapp").Sent())
	failed := send(promo)
	raw, _ := json.Marshal(failed.Stats)
	if failed.Status != closer.BroadcastFailed || !strings.Contains(string(raw), contracts.ErrCodeTokensExhausted) ||
		len(h.hubSim(t, "whatsapp").Sent()) != before {
		t.Fatalf("at zero %s %s", failed.Status, raw)
	}
}

// A WhatsApp template outside a broadcast (here a person's template outside the 24-hour window) holds one
// whatsapp_utility before it goes out and settles it once the provider accepts it; at zero (enforce) it is not sent
// (422 tokens_exhausted); a reply inside the window is never metered (ADR-0027 §2, §5).
func TestWhatsAppTemplateMessagesAreMetered(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	h.connect(t, "whatsapp", "WA-1")
	h.setSettings(t, map[string]any{"autopilot_default": false}) // keep the AI out of the way
	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-1", SenderID: "8801811500002", SenderName: "Karim", Text: "hello"})
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	path := "/v1/closer/conversations/" + convs[0].ID.String() + "/messages"
	testkit.Status(t, h.env.Do(t, "POST", path, h.env.Token(t, "sales"), map[string]any{"text": "hi, how can we help?"}), 201)
	if len(tok.reserves)+len(tok.settles)+len(tok.charges) != 0 {
		t.Fatalf("a reply inside the window was metered: %+v %+v", tok.reserves, tok.settles)
	}
	h.env.Clock.Advance(25 * time.Hour)
	tmpl := map[string]any{"template_name": "order_followup", "template_params": []string{"Karim"}}
	rec := h.env.Do(t, "POST", path, h.env.Token(t, "sales"), tmpl)
	testkit.Status(t, rec, 201)
	m := testkit.JSON[closer.Message](t, rec)
	want := "msg:" + m.ID.String()
	if len(tok.reserves) != 1 || tok.reserves[0].Action != contracts.ActionWhatsAppUtility || tok.reserves[0].ActionID != want || tok.reserves[0].Units != 1 {
		t.Fatalf("reserve %+v", tok.reserves)
	}
	if len(tok.settles) != 1 || tok.settles[0].ActionID != want || tok.settles[0].Units != 1 || len(tok.releases) != 0 {
		t.Fatalf("settle %+v releases %v", tok.settles, tok.releases)
	}
	// no tokens left (enforce): the template pauses and nothing reaches WhatsApp
	tok.exhausted = true
	before := len(h.hubSim(t, "whatsapp").Sent())
	rec = h.env.Do(t, "POST", path, h.env.Token(t, "sales"), tmpl)
	if rec.Code != 422 || testkit.ProblemCode(rec) != contracts.ErrCodeTokensExhausted {
		t.Fatalf("at zero: %d %s", rec.Code, rec.Body.String())
	}
	if len(h.hubSim(t, "whatsapp").Sent()) != before || len(tok.settles) != 1 {
		t.Fatalf("a template went out at zero: sent %d→%d settles %d", before, len(h.hubSim(t, "whatsapp").Sent()), len(tok.settles))
	}
}
