package closer_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

const appSecret = "app-secret-1"

// connect connects a channel account (route claim) under Owletly's Meta app (the environment's secret and the verify
// token recorded with the route).
func (h *harness) connect(t *testing.T, ch, account string) {
	t.Helper()
	h.setMetaApp(t, "1234567890", appSecret, "vt-tenant")
	rec := h.env.Do(t, "POST", "/v1/closer/channel-accounts", h.env.Token(t, "admin"), map[string]any{"channel": ch, "account_id": account, "name": "Shop " + ch})
	testkit.Status(t, rec, 201)
}

func postHook(t *testing.T, h *harness, path string, body []byte, hdr http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	for k, v := range hdr {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

// inbound posts a signed webhook for one customer message and returns the hook result.
func (h *harness) inbound(t *testing.T, in channel.Inbound) closer.HookResult {
	t.Helper()
	if in.Kind == "" {
		in.Kind = channel.KindMessage
	}
	if in.MessageID == "" {
		in.MessageID = "mid." + ids.New().String()
	}
	in.Timestamp = h.env.Clock.Now()
	body, hdr := channel.NewSimulator(ikit.Config{Name: in.Channel, Clock: h.env.Clock}).InboundWebhook(in, appSecret)
	path := "/hooks/closer/meta"
	if in.Channel == channel.WhatsApp {
		path = "/hooks/closer/whatsapp"
	}
	rec := postHook(t, h, path, body, hdr)
	testkit.Status(t, rec, 200)
	return testkit.JSON[closer.HookResult](t, rec)
}

func (h *harness) hubSim(t *testing.T, ch string) *channel.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Channel(ch, nil)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := channel.AsSimulator(p)
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

func (h *harness) list(t *testing.T, query string, token string) ([]closer.Conversation, *string) {
	t.Helper()
	rec := h.env.Do(t, "GET", "/v1/closer/conversations"+query, token, nil)
	testkit.Status(t, rec, 200)
	p := testkit.JSON[struct {
		Data       []closer.Conversation `json:"data"`
		NextCursor *string               `json:"next_cursor"`
	}](t, rec)
	return p.Data, p.NextCursor
}

func TestMetaWebhookVerifySignatureDedupeAndAgentJob(t *testing.T) {
	h := newHarness(t)
	// subscription handshake: Owletly's token (OWLETLY_META_VERIFY_TOKEN) and the token recorded with a route at connect time
	h.setMetaApp(t, "1234567890", appSecret, "vt-global")
	rec := h.env.Do(t, "GET", "/hooks/closer/meta?hub.mode=subscribe&hub.verify_token=vt-global&hub.challenge=8812", "", nil)
	testkit.Status(t, rec, 200)
	if rec.Body.String() != "8812" {
		t.Fatalf("challenge echo: %q", rec.Body.String())
	}
	if rec := h.env.Do(t, "GET", "/hooks/closer/meta?hub.mode=subscribe&hub.verify_token=nope&hub.challenge=1", "", nil); rec.Code != 403 {
		t.Fatalf("wrong verify token: %d", rec.Code)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/channel-accounts", h.env.Token(t, "viewer"), map[string]any{"channel": "messenger", "account_id": "P"}); rec.Code != 403 {
		t.Fatalf("viewer connected an account: %d", rec.Code)
	}
	h.connect(t, "messenger", "PAGE-1")
	if rec := h.env.Do(t, "GET", "/hooks/closer/whatsapp?hub.mode=subscribe&hub.verify_token=vt-tenant&hub.challenge=77", "", nil); rec.Code != 200 {
		t.Fatalf("tenant verify token: %d", rec.Code)
	}

	in := channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-9", SenderName: "Nadia", MessageID: "mid.1",
		Text: "A2 er dam koto?", Referral: &channel.Referral{AdID: "ad-1", Source: "ADS", Type: "OPEN_THREAD"}}
	if res := h.inbound(t, in); res.Stored != 1 {
		t.Fatalf("stored: %+v", res)
	}
	if res := h.inbound(t, in); res.Duplicates != 1 || res.Stored != 0 {
		t.Fatalf("duplicate delivery: %+v", res)
	}
	// tampered body with the original signature
	body, hdr := channel.NewSimulator(ikit.Config{Name: "messenger"}).InboundWebhook(in, appSecret)
	if rec := postHook(t, h, "/hooks/closer/meta", bytes.Replace(body, []byte("A2"), []byte("A6"), 1), hdr); rec.Code != 401 {
		t.Fatalf("tampered body: %d", rec.Code)
	}
	hdr.Del(channel.MetaSignatureHeader)
	if rec := postHook(t, h, "/hooks/closer/meta", body, hdr); rec.Code != 401 {
		t.Fatalf("unsigned body: %d", rec.Code)
	}
	// an account nobody connected is acknowledged and dropped
	other := in
	other.AccountID, other.MessageID = "PAGE-X", "mid.x"
	if res := h.inbound(t, other); res.Status != "ignored" {
		t.Fatalf("unknown account: %+v", res)
	}
	// the WhatsApp endpoint refuses page objects
	if rec := postHook(t, h, "/hooks/closer/whatsapp", body, http.Header{channel.MetaSignatureHeader: {channel.SignMeta(body, appSecret)}}); rec.Code != 400 {
		t.Fatalf("page object on whatsapp endpoint: %d", rec.Code)
	}

	// the webhook stored the message but did no agent work
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	if len(convs) != 1 || convs[0].Source != closer.SourceAd || convs[0].UnreadCount != 1 || convs[0].LastMessage == nil {
		t.Fatalf("inbox after webhook: %+v", convs)
	}
	conv := convs[0]
	if msgs := h.messages(t, conv.ID); len(msgs) != 1 {
		t.Fatalf("the webhook must not answer synchronously: %d messages", len(msgs))
	}
	if n := h.env.RunJobs(t); n == 0 {
		t.Fatal("no agent job queued")
	}
	msgs := h.messages(t, conv.ID)
	if len(msgs) != 2 || msgs[0].Direction != closer.DirOut || msgs[0].Status != closer.MsgSent || msgs[0].ProviderMessageID == nil {
		t.Fatalf("agent reply: %+v", msgs)
	}
	sent := h.hubSim(t, "messenger").Sent()
	if len(sent) != 1 || sent[0].RecipientID != "PSID-9" || !strings.Contains(sent[0].Text, "৳1,850") {
		t.Fatalf("simulator sends: %+v", sent)
	}
	// delivery and read receipts advance the outbound status (never backwards)
	mid := *msgs[0].ProviderMessageID
	ts := h.env.Clock.Now().Add(time.Minute).UnixMilli()
	for _, receipt := range []map[string]any{
		{"read": map[string]any{"watermark": ts}},
		{"delivery": map[string]any{"mids": []string{mid}, "watermark": ts}},
	} {
		ev := map[string]any{"sender": map[string]any{"id": "PSID-9"}, "recipient": map[string]any{"id": "PAGE-1"}, "timestamp": ts}
		for k, v := range receipt {
			ev[k] = v
		}
		b, _ := json.Marshal(map[string]any{"object": "page", "entry": []any{map[string]any{"id": "PAGE-1", "time": ts, "messaging": []any{ev}}}})
		rec := postHook(t, h, "/hooks/closer/meta", b, http.Header{channel.MetaSignatureHeader: {channel.SignMeta(b, appSecret)}})
		testkit.Status(t, rec, 200)
	}
	if m := h.messages(t, conv.ID)[0]; m.Status != closer.MsgRead {
		t.Fatalf("status after read+late delivery = %s, want read", m.Status)
	}
	// RLS: another workspace sees nothing of it
	otherTenant := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, otherTenant, ids.New(), "owner")
	if l, _ := h.list(t, "", tok); len(l) != 0 {
		t.Fatalf("tenant leak: %d", len(l))
	}
	if rec := h.env.Do(t, "GET", "/v1/closer/conversations/"+conv.ID.String(), tok, nil); rec.Code != 404 {
		t.Fatalf("cross-tenant get: %d", rec.Code)
	}
	// another workspace cannot claim the same page
	rec = h.env.Do(t, "POST", "/v1/closer/channel-accounts", tok, map[string]any{"channel": "messenger", "account_id": "PAGE-1"})
	if rec.Code != 409 {
		t.Fatalf("page claimed twice: %d", rec.Code)
	}
}

func TestWhatsAppClickToWhatsAppAttribution(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "whatsapp", "WA-PNID-1")
	res := h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-PNID-1", SenderID: "8801711500021", SenderName: "Mehjabin",
		Text: "জার্সি হিজাব আছে? A6", Referral: &channel.Referral{AdID: "ad-ctwa-5", CtwaClid: "clid-1", Headline: "Hijab week", SourceURL: "https://fb.me/x"}})
	if res.Stored != 1 {
		t.Fatalf("stored: %+v", res)
	}
	ev := h.outboxEvents(t, closer.EvConversationAttributed)
	if len(ev) != 1 || ev[0]["ad_id"] != "ad-ctwa-5" || ev[0]["channel"] != "whatsapp" || ev[0]["sandbox"] != false {
		t.Fatalf("attributed: %+v", ev)
	}
	convs, _ := h.list(t, "?channel=whatsapp", h.env.Token(t, "viewer"))
	if len(convs) != 1 || convs[0].AdReferral["ctwa_clid"] != "clid-1" || !convs[0].WindowOpen {
		t.Fatalf("conversation: %+v", convs)
	}
	h.env.RunJobs(t)
	sent := h.hubSim(t, "whatsapp").Sent()
	if len(sent) != 1 || sent[0].RecipientID != "8801711500021" || !strings.Contains(sent[0].Text, "২,৪৫০") && !strings.Contains(sent[0].Text, "2,450") {
		t.Fatalf("whatsapp reply: %+v", sent)
	}
}

func TestInboxOperations(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	h.connect(t, "whatsapp", "WA-1")
	h.setSettings(t, map[string]any{"autopilot_default": false}) // keep the AI out of the way
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-1", SenderName: "Rahim", Text: "fleece hoodie ache?"})
	h.env.Clock.Advance(time.Minute)
	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-1", SenderID: "8801811500002", SenderName: "Karim", Text: "hello"})
	h.env.Clock.Advance(time.Minute)
	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-1", SenderID: "8801811500002", Text: "price?"})

	viewer := h.env.Token(t, "viewer")
	all, _ := h.list(t, "", viewer)
	if len(all) != 2 || all[0].Channel != "whatsapp" || all[0].UnreadCount != 2 || all[0].LastMessage.Body != "price?" {
		t.Fatalf("inbox order / preview: %+v", all)
	}
	if l, _ := h.list(t, "?channel=messenger", viewer); len(l) != 1 {
		t.Fatalf("channel filter: %d", len(l))
	}
	if l, _ := h.list(t, "?q=hoodie", viewer); len(l) != 1 || l[0].Channel != "messenger" {
		t.Fatalf("search: %+v", l)
	}
	if rec := h.env.Do(t, "GET", "/v1/closer/conversations?status=bogus", viewer, nil); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("bad filter: %d", rec.Code)
	}
	page1, next := h.list(t, "?limit=1", viewer)
	if len(page1) != 1 || next == nil {
		t.Fatalf("page 1: %d next=%v", len(page1), next)
	}
	page2, next2 := h.list(t, "?limit=1&cursor="+*next, viewer)
	if len(page2) != 1 || page2[0].ID == page1[0].ID || next2 != nil {
		t.Fatalf("page 2: %+v next=%v", page2, next2)
	}
	wa := all[0]
	// messages are newest first with a cursor
	rec := h.env.Do(t, "GET", "/v1/closer/conversations/"+wa.ID.String()+"/messages?limit=1", viewer, nil)
	testkit.Status(t, rec, 200)
	mp := testkit.JSON[struct {
		Data       []closer.Message `json:"data"`
		NextCursor *string          `json:"next_cursor"`
	}](t, rec)
	if len(mp.Data) != 1 || mp.Data[0].Body != "price?" || mp.NextCursor == nil {
		t.Fatalf("messages page: %+v", mp)
	}

	// a human reply (inside the window), as a known user
	agent := ids.New()
	sales := h.env.TokenFor(t, h.env.Tenant, agent, "sales")
	if rec := h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", viewer, map[string]any{"text": "x"}); rec.Code != 403 {
		t.Fatalf("viewer replied: %d", rec.Code)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", sales, map[string]any{"text": "Ji, ache! ৳1,850"})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Sender != closer.SenderHuman || m.SenderUserID == nil || *m.SenderUserID != agent || m.Status != closer.MsgSent {
		t.Fatalf("human message: %+v", m)
	}
	if c := h.conversation(t, wa.ID); c.UnreadCount != 0 || c.Autopilot {
		t.Fatalf("after human reply: unread=%d autopilot=%v", c.UnreadCount, c.Autopilot)
	}
	// assignment and filters
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/assign", sales, map[string]any{"me": true})
	testkit.Status(t, rec, 200)
	if l, _ := h.list(t, "?assignee=me", sales); len(l) != 1 || l[0].ID != wa.ID {
		t.Fatalf("assignee=me: %+v", l)
	}
	if l, _ := h.list(t, "?assignee=none", sales); len(l) != 1 || l[0].ID == wa.ID {
		t.Fatalf("assignee=none: %+v", l)
	}
	// outside the 24-hour window WhatsApp needs a template; Messenger uses the HUMAN_AGENT tag
	h.env.Clock.Advance(25 * time.Hour)
	sales, viewer = h.env.TokenFor(t, h.env.Tenant, agent, "sales"), h.env.Token(t, "viewer") // tokens live 12 h
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", sales, map[string]any{"text": "still there?"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "outside_messaging_window" {
		t.Fatalf("whatsapp outside window: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", sales,
		map[string]any{"template_name": "order_followup", "template_params": []string{"Karim"}})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Type != closer.TypeTemplate {
		t.Fatalf("template type: %s", m.Type)
	}
	if s := h.hubSim(t, "whatsapp").Sent(); s[len(s)-1].TemplateName != "order_followup" {
		t.Fatalf("template not sent: %+v", s[len(s)-1])
	}
	ms := all[1]
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/messages", sales, map[string]any{"text": "Sorry for the delay!"})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Payload["tag"] != "HUMAN_AGENT" {
		t.Fatalf("messenger tag: %+v", m.Payload)
	}
	// take over, close with an outcome, reopen, status pending
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/takeover", sales, nil)
	testkit.Status(t, rec, 200)
	if c := testkit.JSON[closer.Conversation](t, rec); c.Stage != closer.StageHandoff || c.AssigneeUserID == nil {
		t.Fatalf("takeover: %+v", c)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/close", sales, map[string]any{"outcome": "resolved"})
	testkit.Status(t, rec, 200)
	if c := testkit.JSON[closer.Conversation](t, rec); c.Status != closer.StatusClosed || c.Outcome == nil || *c.Outcome != "resolved" {
		t.Fatalf("close: %+v", c)
	}
	if ev := h.outboxEvents(t, closer.EvConversationClosed); len(ev) != 1 || ev[0]["outcome"] != "resolved" {
		t.Fatalf("closed event: %+v", ev)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/close", sales, map[string]any{"outcome": "won"}); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("bad outcome: %d", rec.Code)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/reopen", sales, nil)
	testkit.Status(t, rec, 200)
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/status", sales, map[string]any{"status": "pending"})
	testkit.Status(t, rec, 200)
	if l, _ := h.list(t, "?status=pending", viewer); len(l) != 1 {
		t.Fatalf("pending filter: %d", len(l))
	}
	// a new customer message reopens it and counts as unread
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-1", Text: "ok thanks"})
	if c := h.conversation(t, ms.ID); c.Status != closer.StatusOpen || c.UnreadCount != 1 {
		t.Fatalf("reopen by customer: %+v", c)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/read", sales, nil)
	testkit.Status(t, rec, 200)
	if l, _ := h.list(t, "?unread=true", viewer); len(l) != 0 {
		t.Fatalf("unread after read: %d", len(l))
	}
	// overview counters
	rec = h.env.Do(t, "GET", "/v1/closer/overview", viewer, nil)
	testkit.Status(t, rec, 200)
	if ov := testkit.JSON[closer.Overview](t, rec); len(ov.Accounts) != 2 || ov.Counts["handoff"] != 1 {
		t.Fatalf("overview: %+v", ov)
	}
	if rec := h.env.Do(t, "GET", "/v1/closer/meta", viewer, nil); rec.Code != 200 {
		t.Fatalf("meta: %d", rec.Code)
	}
}

func TestQuickReplies(t *testing.T) {
	h := newHarness(t)
	sales := h.env.Token(t, "sales")
	rec := h.env.Do(t, "POST", "/v1/closer/quick-replies", sales, map[string]any{"shortcut": "/Greet", "title": "Greeting", "body": "Assalamu alaikum! Kivabe help korte pari?", "language": "banglish", "tags": []string{"hello"}})
	testkit.Status(t, rec, 201)
	q := testkit.JSON[closer.QuickReply](t, rec)
	if q.Shortcut != "greet" {
		t.Fatalf("shortcut normalised: %q", q.Shortcut)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/quick-replies", sales, map[string]any{"shortcut": "greet", "title": "x", "body": "y"}); rec.Code != 409 {
		t.Fatalf("duplicate shortcut: %d", rec.Code)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/quick-replies", sales, map[string]any{"shortcut": "bad shortcut!", "title": "x", "body": "y"}); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("invalid shortcut: %d", rec.Code)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/quick-replies", h.env.Token(t, "viewer"), map[string]any{"shortcut": "v", "title": "x", "body": "y"}); rec.Code != 403 {
		t.Fatalf("viewer created a quick reply: %d", rec.Code)
	}
	rec = h.env.Do(t, "PATCH", "/v1/closer/quick-replies/"+q.ID.String(), sales, map[string]any{"title": "Salam"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[closer.QuickReply](t, rec); got.Title != "Salam" || got.Body != q.Body {
		t.Fatalf("patch: %+v", got)
	}
	rec = h.env.Do(t, "GET", "/v1/closer/quick-replies?q=gre", h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	if l := testkit.JSON[struct{ Data []closer.QuickReply }](t, rec).Data; len(l) != 1 {
		t.Fatalf("search: %+v", l)
	}
	// use it in a reply
	r := h.sandbox(t, "messenger", "qr-user", "hi")
	h.setSettings(t, map[string]any{"autopilot_default": true})
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+r.Conversation.ID.String()+"/messages", sales, map[string]any{"quick_reply_id": q.ID, "keep_autopilot": true})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Body != q.Body {
		t.Fatalf("quick reply body: %q", m.Body)
	}
	if c := h.conversation(t, r.Conversation.ID); !c.Autopilot {
		t.Fatal("keep_autopilot ignored")
	}
	rec = h.env.Do(t, "GET", "/v1/closer/quick-replies", sales, nil)
	if l := testkit.JSON[struct{ Data []closer.QuickReply }](t, rec).Data; len(l) != 1 || l[0].UsageCount != 1 {
		t.Fatalf("usage count: %+v", l)
	}
	testkit.Status(t, h.env.Do(t, "DELETE", "/v1/closer/quick-replies/"+q.ID.String(), sales, nil), 204)
	if rec := h.env.Do(t, "DELETE", "/v1/closer/quick-replies/"+q.ID.String(), sales, nil); rec.Code != 404 {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}

func TestMessengerPort(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	h.setSettings(t, map[string]any{"autopilot_default": false})
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-5", SenderName: "Sumaiya", Text: "hi"})
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	contactID := *convs[0].ContactID
	port, err := ports.Get[contracts.Messenger](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	msg := contracts.Message{Text: "Your order SO-2026-000007 is on its way", Link: "https://track.test/x", IdempotencyKey: "shield:notify:1"}
	a, err := port.SendToContact(h.ctx, h.env.Tenant, contactID, "", msg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := port.SendToContact(h.ctx, h.env.Tenant, contactID, "", msg)
	if err != nil || b.MessageID != a.MessageID || a.ConversationID != convs[0].ID.String() || a.Channel != contracts.ChannelMessenger {
		t.Fatalf("idempotent send: %+v vs %+v (%v)", a, b, err)
	}
	if n := len(h.hubSim(t, "messenger").Sent()); n != 1 {
		t.Fatalf("sent %d times", n)
	}
	_, err = port.SendToContact(h.ctx, h.env.Tenant, contactID, "", contracts.Message{Text: "50% off!", Purpose: contracts.PurposeMarketing})
	if !errorsIsCode(err, "no_marketing_consent") {
		t.Fatalf("marketing without consent: %v", err)
	}
	lonely := h.contacts.put(contracts.Contact{Name: "No channel"})
	if _, err := port.SendToContact(h.ctx, h.env.Tenant, lonely.ID, "", contracts.Message{Text: "hi"}); !errorsIsCode(err, "no_channel_identity") {
		t.Fatalf("no identity: %v", err)
	}
	// Private Replies to a comment
	sm, err := port.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelMessenger, "c-123", &contactID, contracts.Message{Text: "Inbox e details pathalam!", IdempotencyKey: "live:c-123"})
	if err != nil {
		t.Fatal(err)
	}
	sent := h.hubSim(t, "messenger").Sent()
	if last := sent[len(sent)-1]; last.CommentID != "c-123" || sm.ConversationID == "" {
		t.Fatalf("private reply: %+v", last)
	}
	if _, err := port.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelWhatsApp, "c-1", nil, contracts.Message{Text: "x"}); err == nil {
		t.Fatal("private reply on whatsapp accepted")
	}
}

func errorsIsCode(err error, code string) bool { return err != nil && apperr.HasCode(err, code) }

// D-059: while closer is killed for a workspace its webhooks still verify and persist; the agent waits for the release.
func TestKilledModuleStillPersistsWebhooks(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	tid := h.env.Tenant
	if _, err := h.env.Deps.Platform.Tenancy.Kill(h.ctx, "closer", &tid, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	if res := h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-K", Text: "A2 koto?"}); res.Stored != 1 {
		t.Fatalf("killed module dropped a webhook: %+v", res)
	}
	if rec := h.env.Do(t, "GET", "/v1/closer/conversations", h.env.Token(t, "viewer"), nil); rec.Code != 503 {
		t.Fatalf("API of a killed module: %d", rec.Code)
	}
	h.env.RunJobs(t)
	if n := len(h.hubSim(t, "messenger").Sent()); n != 0 {
		t.Fatalf("the agent answered while killed: %d", n)
	}
	if _, err := h.env.Deps.Platform.Tenancy.Revive(h.ctx, "closer", &tid); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(6 * time.Minute)
	h.env.RunJobs(t)
	if sent := h.hubSim(t, "messenger").Sent(); len(sent) != 1 || !strings.Contains(sent[0].Text, "৳1,850") {
		t.Fatalf("after release: %+v", sent)
	}
}

// TestInboxPhotoProxy (BUG-1044): a WhatsApp photo carries a media id and no URL, so the inbox showed only a "Photo"
// chip. GET /v1/closer/messages/{id}/attachments/{n} serves it from the conversation's channel provider, in the
// workspace only, as a sniffed raster image; it fetches a WhatsApp media id or a URL on Meta's media CDN and nothing
// else, so a photo on any other host (a merchant's own) is never fetched by the server.
func TestInboxPhotoProxy(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "whatsapp", "WA-PNID-7")
	h.connect(t, "messenger", "PAGE-7")
	png := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{7}, 64)...)
	wa, fb := h.hubSim(t, channel.WhatsApp), h.hubSim(t, channel.Messenger)
	wa.SetMedia("wa-media-1", channel.Media{Data: png, ContentType: "image/jpeg"}) // the provider's word is not trusted
	wa.SetMedia("wa-voice-1", channel.Media{Data: png, ContentType: "audio/ogg"})
	const cdn, own = "https://scontent.xx.fbcdn.net/v/t1.15752-9/photo.jpg", "https://shop.example/photos/hoodie.jpg"
	fb.SetMedia(cdn, channel.Media{Data: png, ContentType: "image/png"})
	fb.SetMedia(own, channel.Media{Data: png, ContentType: "image/png"}) // served by the simulator only if asked: it must not be

	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-PNID-7", SenderID: "8801711500071", SenderName: "Rina",
		Attachments: []channel.Attachment{{Type: "image", ID: "wa-media-1", MimeType: "image/jpeg"}}})
	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-PNID-7", SenderID: "8801711500071", SenderName: "Rina",
		Attachments: []channel.Attachment{{Type: "audio", ID: "wa-voice-1", MimeType: "audio/ogg", Voice: true}}})
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-7", SenderID: "PSID-71", SenderName: "Tania",
		Attachments: []channel.Attachment{{Type: "image", URL: cdn}, {Type: "image", URL: own}, {Type: "image", URL: "https://scontent.xx.fbcdn.net/v/expired.jpg"}}})

	viewer := h.env.Token(t, "viewer")
	inbound := func(ch string) []closer.Message {
		convs, _ := h.list(t, "?channel="+ch, viewer)
		if len(convs) != 1 {
			t.Fatalf("%s conversations: %+v", ch, convs)
		}
		var out []closer.Message
		for _, m := range h.messages(t, convs[0].ID) {
			if m.Direction == closer.DirIn && len(m.Attachments) > 0 {
				out = append([]closer.Message{m}, out...) // oldest first
			}
		}
		return out
	}
	waMsgs, fbMsgs := inbound("whatsapp"), inbound("messenger")
	if len(waMsgs) != 2 || waMsgs[0].Attachments[0].ID != "wa-media-1" || waMsgs[0].Attachments[0].URL != "" || len(fbMsgs) != 1 || len(fbMsgs[0].Attachments) != 3 {
		t.Fatalf("stored attachments: %+v %+v", waMsgs, fbMsgs)
	}
	get := func(id uuid.UUID, n, token string) *httptest.ResponseRecorder {
		return h.env.Do(t, "GET", "/v1/closer/messages/"+id.String()+"/attachments/"+n, token, nil)
	}

	// the WhatsApp photo, by its media id: the bytes, typed from the bytes, private and never sniffed
	rec := get(waMsgs[0].ID, "0", viewer)
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), png) || rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("Cache-Control") != "private, max-age=300" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("whatsapp photo: %d %v %q", rec.Code, rec.Header(), rec.Body.Bytes())
	}
	// a Messenger photo on Meta's CDN goes through as well
	if rec := get(fbMsgs[0].ID, "0", viewer); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Fatalf("messenger cdn photo: %d %s", rec.Code, rec.Body)
	}
	// another host is never fetched (no SSRF): the inbox keeps its link
	if rec := get(fbMsgs[0].ID, "1", viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "media_unavailable" {
		t.Fatalf("photo on another host: %d %s", rec.Code, rec.Body)
	}
	// bytes that are not a photo (the simulator's stand-in audio) are not served as one
	if rec := get(fbMsgs[0].ID, "2", viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "media_unavailable" {
		t.Fatalf("not an image: %d %s", rec.Code, rec.Body)
	}
	// only photos: a voice note is not served
	if rec := get(waMsgs[1].ID, "0", viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "media_unavailable" {
		t.Fatalf("voice note: %d %s", rec.Code, rec.Body)
	}
	// no such attachment, a bad index, no such message
	for _, c := range []struct {
		id uuid.UUID
		n  string
	}{{waMsgs[0].ID, "1"}, {waMsgs[0].ID, "-1"}, {waMsgs[0].ID, "x"}, {ids.New(), "0"}} {
		if rec := get(c.id, c.n, viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "not_found" {
			t.Fatalf("attachment %s/%s: %d %s", c.id, c.n, rec.Code, rec.Body)
		}
	}
	// another workspace sees nothing; no token, no photo
	other := testkit.NewTenant(t, h.env.DB)
	if rec := get(waMsgs[0].ID, "0", h.env.TokenFor(t, other, ids.New(), "owner")); rec.Code != 404 {
		t.Fatalf("another workspace's photo: %d %s", rec.Code, rec.Body)
	}
	if rec := get(waMsgs[0].ID, "0", ""); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}

	// the provider: unreachable is 503 (try again), gone (an expired media id) is media_unavailable
	wa.FailWith("fetch_media", ikit.Unavailable("whatsapp", errors.New("timeout")))
	if rec := get(waMsgs[0].ID, "0", viewer); rec.Code != 503 || testkit.ProblemCode(rec) != "channel_unavailable" {
		t.Fatalf("provider down: %d %s", rec.Code, rec.Body)
	}
	wa.FailWith("fetch_media", apperr.Unprocessable(channel.CodeRejected, "whatsapp: media not found"))
	if rec := get(waMsgs[0].ID, "0", viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "media_unavailable" {
		t.Fatalf("expired media: %d %s", rec.Code, rec.Body)
	}
	wa.FailWith("fetch_media", nil)

	// a photo the merchant sent from the shop's own host is not fetched either
	conv, _ := h.list(t, "?channel=messenger", viewer)
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+conv[0].ID.String()+"/messages", h.env.Token(t, "sales"),
		map[string]any{"text": "This one?", "attachments": []map[string]any{{"type": "image", "url": own}}})
	testkit.Status(t, rec, 201)
	if rec := get(testkit.JSON[closer.Message](t, rec).ID, "0", viewer); rec.Code != 404 || testkit.ProblemCode(rec) != "media_unavailable" {
		t.Fatalf("merchant's own photo: %d %s", rec.Code, rec.Body)
	}
}
