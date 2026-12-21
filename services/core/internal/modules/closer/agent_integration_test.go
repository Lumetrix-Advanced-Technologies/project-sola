package closer_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A customer browses, gets a QuotePrice price, picks size/colour, gives name,
// phone and address, and receives a prefilled checkout link (default settings).
func TestSandboxCheckoutLinkFlow(t *testing.T) {
	h := newHarness(t)
	const ch, user = "messenger", "psid-100"

	r := h.sandbox(t, ch, user, "Assalamu alaikum", map[string]any{"name": "Rahim"})
	greet := reply(t, r)
	if greet.Sender != closer.SenderAI || !strings.Contains(greet.Body, "৳1,850") || !strings.Contains(greet.Body, "A2") {
		t.Fatalf("greeting should carry top picks priced by QuotePrice: %q", greet.Body)
	}
	convID := r.Conversation.ID
	if r.Inbound.Intent == nil || *r.Inbound.Intent != brain.IntentGreeting || r.Inbound.Language == nil {
		t.Fatalf("inbound understanding not recorded: %+v", r.Inbound)
	}

	r = h.sandbox(t, ch, user, "A2 er dam koto?")
	if m := reply(t, r); !contains(m.Body, "৳1,850", "Fleece Hoodie") {
		t.Fatalf("price reply: %q", m.Body)
	}
	if r.Conversation.Stage != closer.StageQuoting {
		t.Fatalf("stage = %s, want quoting", r.Conversation.Stage)
	}
	if q := h.outboxEvents(t, closer.EvQuoteSent); len(q) != 1 || q[0]["quoted_minor"].(float64) != 185000 || q[0]["sandbox"] != true {
		t.Fatalf("quote event: %+v", q)
	}

	r = h.sandbox(t, ch, user, "A2 M size black 1 ta nibo")
	cart := r.Conversation.Context.Cart
	if len(cart) != 1 || cart[0].Size != "M" || cart[0].Color != "Black" || cart[0].VariantID == nil {
		t.Fatalf("cart not pinned to the M/Black variant: %+v", cart)
	}
	// crm knows the name from the channel profile: the agent does not ask for it again
	if r.Conversation.Stage != closer.StageCollecting || r.Conversation.Context.Awaiting != "phone" || r.Conversation.Context.Name != "Rahim" {
		t.Fatalf("expected to collect the phone: stage=%s ctx=%+v", r.Conversation.Stage, r.Conversation.Context)
	}
	r = h.sandbox(t, ch, user, "01711500001")
	if r.Conversation.Context.Phone != "+8801711500001" || r.Conversation.Context.Awaiting != "address" {
		t.Fatalf("phone: %+v", r.Conversation.Context)
	}
	r = h.sandbox(t, ch, user, "House 12, Road 5, Dhanmondi, Dhaka")
	m := reply(t, r)
	if r.CheckoutURL == "" || !strings.Contains(m.Body, r.CheckoutURL) || m.Type != closer.TypeLink {
		t.Fatalf("checkout link not sent: url=%q body=%q type=%s", r.CheckoutURL, m.Body, m.Type)
	}
	if r.Conversation.Stage != closer.StageCheckoutSent {
		t.Fatalf("stage = %s", r.Conversation.Stage)
	}
	if len(h.links.issued) != 1 {
		t.Fatalf("links issued: %d", len(h.links.issued))
	}
	li := h.links.issued[0]
	variant := h.cat.byCode("A2-M-BLA")
	if li.ConversationID != convID.String() || li.Purpose != contracts.LinkCheckout || len(li.Cart) != 1 || li.Cart[0].ProductID != variant.ID ||
		li.Cart[0].Qty.Whole() != 1 {
		t.Fatalf("link input: %+v", li)
	}
	// "yes" again re-sends the same link (no second link for an unchanged cart)
	r = h.sandbox(t, ch, user, "ji")
	if len(h.links.issued) != 1 {
		t.Fatalf("a second link was issued for the same cart")
	}
	// every AI turn recorded the intent and an AI turn count
	conv := h.conversation(t, convID)
	if conv.Context.AITurns < 6 || conv.Language == "" || !conv.Sandbox {
		t.Fatalf("conversation memory: turns=%d lang=%q sandbox=%v", conv.Context.AITurns, conv.Language, conv.Sandbox)
	}
	// sandbox conversations stay out of the default inbox list
	rec := h.env.Do(t, "GET", "/v1/closer/conversations", h.env.Token(t, "viewer"), nil)
	if n := len(testkit.JSON[struct{ Data []closer.Conversation }](t, rec).Data); n != 0 {
		t.Fatalf("sandbox leaked into the inbox: %d", n)
	}
	rec = h.env.Do(t, "GET", "/v1/closer/conversations?sandbox=true", h.env.Token(t, "viewer"), nil)
	if n := len(testkit.JSON[struct{ Data []closer.Conversation }](t, rec).Data); n != 1 {
		t.Fatalf("sandbox list: %d", n)
	}
}

// With in_chat_order the agent summarises (Orders.QuoteOrder), asks for an
// explicit confirmation and creates the order itself, carrying the ad referral.
func TestInChatOrderCarriesAdAttribution(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, map[string]any{"in_chat_order": true})
	const ch, user = "messenger", "psid-200"
	ref := map[string]any{"referral": map[string]any{"ad_id": "ad-77", "campaign_id": "camp-9", "headline": "Eid Panjabi"}}

	r := h.sandbox(t, ch, user, "A6 ta nibo", ref)
	convID := r.Conversation.ID
	if r.Conversation.Source != closer.SourceAd || r.Conversation.AdReferral["ad_id"] != "ad-77" {
		t.Fatalf("ad referral not stored: %+v", r.Conversation.AdReferral)
	}
	attributed := h.outboxEvents(t, closer.EvConversationAttributed)
	if len(attributed) != 1 || attributed[0]["ad_id"] != "ad-77" || attributed[0]["campaign_id"] != "camp-9" ||
		attributed[0]["conversation_id"] != convID.String() || attributed[0]["contact_id"] == nil {
		t.Fatalf("attributed event: %+v", attributed)
	}
	if started := h.outboxEvents(t, closer.EvConversationStarted); len(started) != 1 || started[0]["source"] != "ad" {
		t.Fatalf("started event: %+v", started)
	}
	for _, step := range []string{"Karim Hossain", "01811500002", "House 3, Road 4, Mirpur 10, Dhaka"} {
		r = h.sandbox(t, ch, user, step)
	}
	m := reply(t, r)
	if r.Conversation.Stage != closer.StageAwaitingConfirmation || m.Type != closer.TypeButtons {
		t.Fatalf("expected a summary with buttons: stage=%s type=%s body=%q", r.Conversation.Stage, m.Type, m.Body)
	}
	if !strings.Contains(m.Body, "৳2,510") { // 2,450 + 60 delivery from Orders.QuoteOrder
		t.Fatalf("summary total: %q", m.Body)
	}
	if len(h.orders.creates) != 0 {
		t.Fatal("order created before the confirmation")
	}
	r = h.sandbox(t, ch, user, "Confirm ✓", map[string]any{"payload": closer.PayloadConfirmOrder})
	if len(h.orders.creates) != 1 {
		t.Fatalf("creates = %d", len(h.orders.creates))
	}
	c := h.orders.creates[0]
	if c.In.Source.ConversationID != convID.String() || c.In.Source.AdID != "ad-77" || c.Opts.CampaignID != "camp-9" ||
		c.In.Customer.Phone != "+8801811500002" || c.In.Customer.Name != "Karim Hossain" || c.In.PaymentMethod != "cod" || !c.In.Submit ||
		c.In.ShippingAddress.District != "Dhaka" || c.In.Lines[0].ProductID != h.cat.byCode("A6").ID {
		t.Fatalf("order input: %+v opts=%+v", c.In, c.Opts)
	}
	if r.OrderID == nil || r.Conversation.Stage != closer.StageOrdered || r.Conversation.OrderID == nil || *r.Conversation.OrderID != *r.OrderID {
		t.Fatalf("conversation not ordered: %+v", r.Conversation)
	}
	if m := reply(t, r); !strings.Contains(m.Body, "SO-2026-000001") {
		t.Fatalf("confirmation lacks the order number: %q", m.Body)
	}
	// a retried confirmation (same inbound) never creates a second order
	if _, err := h.action(t, closer.ActionReprocess, map[string]any{"message_id": r.Inbound.ID}); err != nil {
		t.Fatalf("reprocess: %v", err)
	}
	if len(h.orders.creates) != 1 {
		t.Fatalf("reprocess created another order: %d", len(h.orders.creates))
	}
}

// Keyword / intent handoffs move the conversation to a human and silence the AI.
func TestHandoffStopsTheAgent(t *testing.T) {
	h := newHarness(t)
	r := h.sandbox(t, "whatsapp", "8801711500009", "ami manush er sathe kotha bolte chai")
	if r.HandoffReason != closer.HandoffCustomerRequest || r.Conversation.Stage != closer.StageHandoff || r.Conversation.Autopilot {
		t.Fatalf("handoff: reason=%q stage=%s autopilot=%v", r.HandoffReason, r.Conversation.Stage, r.Conversation.Autopilot)
	}
	ev := h.outboxEvents(t, closer.EvConversationHandedOff)
	if len(ev) != 1 || ev[0]["reason"] != closer.HandoffCustomerRequest {
		t.Fatalf("handed_off event: %+v", ev)
	}
	r = h.sandbox(t, "whatsapp", "8801711500009", "A2 koto?")
	if r.Skipped != "autopilot_off" || len(r.Replies) != 0 {
		t.Fatalf("AI answered a handed-off conversation: %+v", r)
	}
	if !r.Inbound.HasFlag(closer.FlagAutopilotOff) {
		t.Fatalf("inbound not flagged: %v", r.Inbound.Flags)
	}
	// an agent turns autopilot back on: the agent answers again
	rec := h.env.Do(t, "POST", "/v1/closer/conversations/"+r.Conversation.ID.String()+"/autopilot", h.env.Token(t, "sales"),
		map[string]any{"enabled": true})
	testkit.Status(t, rec, 200)
	if c := testkit.JSON[closer.Conversation](t, rec); c.Stage != closer.StageBrowsing || !c.Autopilot {
		t.Fatalf("release: %+v", c)
	}
	if m := reply(t, h.sandbox(t, "whatsapp", "8801711500009", "A2 koto?")); !strings.Contains(m.Body, "৳1,850") {
		t.Fatalf("after release: %q", m.Body)
	}

	// a complaint hands off with reason complaint; low confidence twice too
	r = h.sandbox(t, "instagram", "ig-1", "product ta kharap, chera. ki business koren")
	if r.HandoffReason != closer.HandoffComplaint {
		t.Fatalf("complaint: %q", r.HandoffReason)
	}
	h.sandbox(t, "instagram", "ig-2", "xqzv blorp")
	r = h.sandbox(t, "instagram", "ig-2", "plim plam")
	if r.HandoffReason != closer.HandoffLowConfidence {
		t.Fatalf("low confidence twice: %q (intent %v)", r.HandoffReason, r.Understanding)
	}
	// AI turn budget
	h.setSettings(t, map[string]any{"max_ai_turns_before_handoff": 2})
	h.sandbox(t, "messenger", "budget", "A2 koto?")
	h.sandbox(t, "messenger", "budget", "A6 koto?")
	if r := h.sandbox(t, "messenger", "budget", "A21 koto?"); r.HandoffReason != closer.HandoffPolicy {
		t.Fatalf("turn budget: %q", r.HandoffReason)
	}
}

// Voice notes without speech-to-text get a polite ask-to-type; images without a matcher ask for the code, then hand off.
func TestVoiceAndImageFallbacks(t *testing.T) {
	h := newHarness(t)
	audio := map[string]any{"text": "", "attachments": []any{map[string]any{"type": "audio", "url": "https://cdn.test/v.ogg"}}}
	r := h.sandbox(t, "whatsapp", "8801911500003", "", audio)
	m := reply(t, r)
	// default reply languages are bn + en (brand guidelines §10.2): the ask-to-type comes in Bengali script
	if !r.Inbound.HasFlag(closer.FlagSTTUnavailable) || !(strings.Contains(strings.ToLower(m.Body), "voice") || strings.Contains(m.Body, "ভয়েস")) {
		t.Fatalf("voice fallback: flags=%v body=%q", r.Inbound.Flags, m.Body)
	}
	// with speech-to-text configured the voice note is transcribed and answered like text
	h.env.Deps.Integr.SetBrain(sttBrain{Client: h.env.Deps.Integr.Brain(), text: "A6 er dam koto?"})
	r = h.sandbox(t, "whatsapp", "8801911500004", "", audio)
	if m := reply(t, r); !r.Inbound.HasFlag(closer.FlagTranscribed) || r.Inbound.Body != "A6 er dam koto?" || !strings.Contains(m.Body, "৳2,450") {
		t.Fatalf("transcribed voice: flags=%v body=%q reply=%q", r.Inbound.Flags, r.Inbound.Body, m.Body)
	}
	// the flag switches transcription off (polite ask-to-type again)
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagVoiceNotes, false, "test"); err != nil {
		t.Fatal(err)
	}
	if r := h.sandbox(t, "whatsapp", "8801911500004", "", audio); !r.Inbound.HasFlag(closer.FlagSTTUnavailable) {
		t.Fatalf("voice flag off: %v", r.Inbound.Flags)
	}
	img := map[string]any{"attachments": []any{map[string]any{"type": "image", "url": "https://cdn.test/p.jpg"}}}
	r = h.sandbox(t, "messenger", "img-user", "", img)
	if !r.Inbound.HasFlag(closer.FlagImageUnmatched) || r.Conversation.Stage == closer.StageHandoff || len(r.Replies) != 1 {
		t.Fatalf("first image: %+v", r)
	}
	r = h.sandbox(t, "messenger", "img-user", "", img)
	if r.Conversation.Stage != closer.StageHandoff {
		t.Fatalf("second unmatched image should hand off: %s", r.Conversation.Stage)
	}
	// a caption is answered as text
	r = h.sandbox(t, "messenger", "img-user-2", "A6 er dam?", img)
	if m := reply(t, r); !strings.Contains(m.Body, "৳2,450") {
		t.Fatalf("caption: %q", m.Body)
	}
}

// Order status, cancellation before dispatch (with confirmation) and after dispatch (handoff).
func TestOrderStatusAndCancel(t *testing.T) {
	h := newHarness(t)
	r := h.sandbox(t, "messenger", "psid-300", "hello")
	contactID := *r.Conversation.ContactID
	o := h.orders.put(contracts.OrderSnapshot{Number: "SO-2026-000042", Status: contracts.StatusPendingVerification, ContactID: &contactID,
		Currency: "BDT", PaymentMethod: "cod", Totals: contracts.OrderTotals{Total: moneyBDT(250000)}})

	m := reply(t, h.sandbox(t, "messenger", "psid-300", "amar parcel kothay? kobe pabo"))
	if !strings.Contains(m.Body, "SO-2026-000042") {
		t.Fatalf("status reply: %q", m.Body)
	}
	r = h.sandbox(t, "messenger", "psid-300", "order ta cancel koren")
	if r.Conversation.Context.Awaiting != "cancel_confirmation" || len(reply(t, r).Body) == 0 {
		t.Fatalf("cancel must be confirmed first: %+v", r.Conversation.Context)
	}
	if got, _ := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID); got.Status != contracts.StatusPendingVerification {
		t.Fatal("cancelled without confirmation")
	}
	h.sandbox(t, "messenger", "psid-300", "Yes, cancel", map[string]any{"payload": closer.PayloadConfirmCancel})
	if got, _ := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID); got.Status != contracts.StatusCancelled {
		t.Fatalf("order not cancelled: %s", got.Status)
	}
	// someone else's order number is never disclosed
	other := uuid.New()
	h.orders.put(contracts.OrderSnapshot{Number: "SO-2026-000099", Status: contracts.StatusDispatched, ContactID: &other, Currency: "BDT"})
	if m := reply(t, h.sandbox(t, "messenger", "psid-300", "SO-2026-000099 order kothay?")); strings.Contains(m.Body, "SO-2026-000099") {
		t.Fatalf("leaked another customer's order: %q", m.Body)
	}
	// after dispatch a cancellation is a human matter
	h.orders.put(contracts.OrderSnapshot{Number: "SO-2026-000050", Status: contracts.StatusDispatched, ContactID: &contactID, Currency: "BDT",
		Totals: contracts.OrderTotals{Total: moneyBDT(100000)}})
	r = h.sandbox(t, "messenger", "psid-300", "order ta cancel koren")
	if r.Conversation.Stage != closer.StageHandoff {
		t.Fatalf("cancel after dispatch should hand off: %s", r.Conversation.Stage)
	}
}

// Ops actions: pause / resume the agent for the whole workspace, test a channel.
func TestAgentSwitchboardActions(t *testing.T) {
	h := newHarness(t)
	if _, err := h.action(t, closer.ActionPauseAll, map[string]any{"reason": "price incident"}); err != nil {
		t.Fatal(err)
	}
	r := h.sandbox(t, "messenger", "p1", "A2 koto?")
	if r.Skipped != "autopilot_paused" {
		t.Fatalf("paused agent answered: %+v", r.Skipped)
	}
	rec := h.env.Do(t, "GET", "/v1/closer/overview", h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	if ov := testkit.JSON[closer.Overview](t, rec); !ov.Agent.AutopilotPaused || ov.Agent.PausedReason != "price incident" {
		t.Fatalf("overview: %+v", ov.Agent)
	}
	if _, err := h.action(t, closer.ActionResumeAll, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	// the stored message can be answered now
	res, err := h.action(t, closer.ActionReprocess, map[string]any{"message_id": r.Inbound.ID})
	if err != nil {
		t.Fatal(err)
	}
	if tr := res.(closer.TurnResult); len(tr.Replies) != 1 || !strings.Contains(tr.Replies[0].Body, "৳1,850") {
		t.Fatalf("reprocess: %+v", tr)
	}
	// the flag switches the agent off too
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagAutopilot, false, "test"); err != nil {
		t.Fatal(err)
	}
	if r := h.sandbox(t, "messenger", "p2", "hi"); r.Skipped != "autopilot_flag_off" {
		t.Fatalf("flag off: %q", r.Skipped)
	}
	out, err := h.action(t, closer.ActionTestChannel, map[string]any{"channel": "whatsapp", "recipient_id": "8801711500001"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != true || m["sent_message_id"] == "" {
		t.Fatalf("test_channel: %+v", m)
	}
	if _, err := h.action(t, "closer.nope", map[string]any{}); err == nil {
		t.Fatal("unknown action accepted")
	}
	hc := h.mod.(module.HealthChecker).Health(h.ctx)
	if hc.Status == module.HealthDown || hc.Details["ports"] == nil {
		t.Fatalf("health: %+v", hc)
	}
}

// sttBrain is the configured brain with a speech-to-text backend.
type sttBrain struct {
	brain.Client
	text string
}

func (b sttBrain) Transcribe(_ context.Context, req brain.TranscribeRequest) (brain.Transcript, error) {
	if len(req.Audio) == 0 {
		return brain.Transcript{}, brain.ErrSTTUnavailable
	}
	return brain.Transcript{Text: b.text, Language: "banglish", Provider: "test"}, nil
}

// Regression (E2E suite): a phone number that is not a valid BD mobile must not be acknowledged as noted while
// the agent keeps waiting for the phone; the customer is asked for the number again.
func TestInvalidPhoneIsNotAcknowledged(t *testing.T) {
	h := newHarness(t)
	const ch, user = "messenger", "psid-bad-phone"
	h.sandbox(t, ch, user, "A2 er dam koto?", map[string]any{"name": "Rahim"})
	h.sandbox(t, ch, user, "A2 M size black 1 ta nibo")
	// owletly-brain classifies "amar number <digits>" as provide_phone even when the digits are no BD mobile
	// (the local heuristic would not); script that understanding.
	h.env.Deps.Integr.SetBrain(scriptedBrain{Client: h.env.Deps.Integr.Brain(), text: "amar number 0171150000",
		u: brain.Understanding{Language: "banglish", Intent: brain.IntentProvidePhone, Confidence: 0.95}})
	r := h.sandbox(t, ch, user, "amar number 0171150000") // 10 digits
	m := reply(t, r)
	if r.Conversation.Context.Phone != "" || r.Conversation.Context.Awaiting != "phone" {
		t.Fatalf("an invalid number was taken: %+v", r.Conversation.Context)
	}
	low := strings.ToLower(m.Body)
	if strings.Contains(m.Body, "নম্বর নোট") || strings.Contains(m.Body, "নোট করে নিয়েছি") || strings.Contains(low, "noted your number") ||
		strings.Contains(low, "note kore nilam") {
		t.Fatalf("the agent claims it noted an invalid number: %q", m.Body)
	}
	if !strings.Contains(m.Body, "নম্বর") && !strings.Contains(low, "number") {
		t.Fatalf("the agent does not ask for the number again: %q", m.Body)
	}
	r = h.sandbox(t, ch, user, "01711500001")
	if r.Conversation.Context.Phone != "+8801711500001" || r.Conversation.Context.Awaiting != "address" {
		t.Fatalf("valid phone after an invalid one: %+v", r.Conversation.Context)
	}
	// Regression (E2E suite): the turn's reply carried updated_at 0001-01-01 (never set on the returned message).
	if m := reply(t, r); m.UpdatedAt.IsZero() || m.UpdatedAt.Before(m.CreatedAt) {
		t.Fatalf("reply updated_at = %s (created %s)", m.UpdatedAt, m.CreatedAt)
	}
}

// scriptedBrain answers one text with a fixed understanding and delegates everything else.
type scriptedBrain struct {
	brain.Client
	text string
	u    brain.Understanding
}

func (b scriptedBrain) Understand(ctx context.Context, req brain.UnderstandRequest) (brain.Understanding, error) {
	if strings.TrimSpace(req.Text) == b.text {
		return b.u, nil
	}
	return b.Client.Understand(ctx, req)
}
