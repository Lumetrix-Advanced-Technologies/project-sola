package closer_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// apiKeyAuthn answers an API-key principal for the test key and defers everything else to the JWT fallback.
type apiKeyAuthn struct {
	inner httpx.Authenticator
	tid   uuid.UUID
	keyID uuid.UUID
	perms rbac.Set
	roles []string // default sales
}

const testAPIKey = "owletly_sk_policytest"

func (a apiKeyAuthn) Authenticate(ctx context.Context, cred string) (httpx.Principal, error) {
	if cred == testAPIKey {
		id := a.keyID
		roles := a.roles
		if roles == nil {
			roles = []string{"sales"}
		}
		return httpx.Principal{TenantID: a.tid, Roles: roles, APIKeyID: &id, Name: "assistant", Permissions: a.perms}, nil
	}
	return a.inner.Authenticate(ctx, cred)
}

// Meta's message-tag policy in the delivery path (Messenger Platform policy, read 2026-12-04): inside 24 hours
// anything; 24 hours - 7 days only a person's reply (HUMAN_AGENT); never an API key, the AI or another module's
// notice; order updates outside 24 hours are refused since Meta retired POST_PURCHASE_UPDATE (27 April 2026) and are
// not retried; WhatsApp outside 24 hours only approved templates.
func TestMessagingPolicyOutsideTheWindow(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	h.connect(t, "whatsapp", "WA-1")
	h.setSettings(t, map[string]any{"autopilot_default": false})
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-P", SenderName: "Nadia", Text: "hoodie ache?"})
	h.inbound(t, channel.Inbound{Channel: "whatsapp", AccountID: "WA-1", SenderID: "8801711000111", SenderName: "Karim", Text: "salam"})
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	var ms, wa closer.Conversation
	for _, c := range convs {
		switch c.Channel {
		case "messenger":
			ms = c
		case "whatsapp":
			wa = c
		}
	}
	if ms.ID == uuid.Nil || wa.ID == uuid.Nil {
		t.Fatalf("conversations: %+v", convs)
	}
	// an API key (an automation, an AI assistant over MCP) is never a person
	tid := h.env.Tenant
	h.env.Handler = app.NewHandler(h.env.Deps, nil)
	ports.Replace[httpx.Authenticator](h.env.Deps.Ports, apiKeyAuthn{inner: app.Authenticator(h.env.Deps), tid: tid, keyID: ids.New(),
		perms: rbac.Build(h.env.Deps.Platform.Registry.PermissionKeys()).ForRoles([]string{"sales"})})
	h.env.Handler = app.NewHandler(h.env.Deps, nil)
	sentBefore := len(h.hubSim(t, "messenger").Sent())

	// inside 24 hours an API key may answer (standard messaging, no tag)
	rec := h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/messages", testAPIKey, map[string]any{"text": "Ji ache"})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Payload["tag"] != nil {
		t.Fatalf("a reply inside the window carries a tag: %+v", m.Payload)
	}

	// 3 days later: a person gets HUMAN_AGENT, the API key is refused, an order update is refused (not retried)
	h.env.Clock.Advance(3 * 24 * time.Hour)
	agent := ids.New()
	sales := h.env.TokenFor(t, tid, agent, "sales")
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/messages", testAPIKey, map[string]any{"text": "still there?"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "outside_messaging_window" || !strings.Contains(rec.Body.String(), "Automated messages wait") {
		t.Fatalf("API key outside 24 h: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/messages", sales, map[string]any{"text": "Sorry for the delay!"})
	testkit.Status(t, rec, 201)
	if m := testkit.JSON[closer.Message](t, rec); m.Payload["tag"] != closer.TagHumanAgent {
		t.Fatalf("person within 7 days: %+v", m.Payload)
	}
	if sent := h.hubSim(t, "messenger").Sent(); sent[len(sent)-1].Tag != closer.TagHumanAgent {
		t.Fatalf("the Send API call did not carry HUMAN_AGENT: %+v", sent[len(sent)-1])
	}
	order := map[string]any{"order_id": uuid.New(), "number": "SO-2026-000901", "contact_id": *ms.ContactID, "channel": "messenger",
		"currency": "BDT", "total_minor": 191000, "courier": "steadfast", "tracking_id": "SF900",
		"snapshot": map[string]any{"source": map[string]any{"conversation_id": ms.ID.String()}}}
	before := len(h.messages(t, ms.ID))
	h.publish(t, "sales.order.dispatched", order) // a permanent refusal: handled, no retry, nothing stored
	if n := len(h.messages(t, ms.ID)); n != before {
		t.Fatalf("an order update was stored outside the window: %d → %d", before, n)
	}
	for _, s := range h.hubSim(t, "messenger").Sent() {
		if s.Tag == channel.TagPostPurchaseUpdate || strings.Contains(s.Text, "SF900") {
			t.Fatalf("a retired POST_PURCHASE_UPDATE or an order update left owletly: %+v", s)
		}
	}
	// another module's notice through the Messenger port: automated, refused
	port, err := ports.Get[contracts.Messenger](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := port.SendToContact(h.ctx, tid, *ms.ContactID, "", contracts.Message{Text: "Your parcel is near", IdempotencyKey: "shield:x"}); !apperr.HasCode(err, "outside_messaging_window") {
		t.Fatalf("automated port notice outside 24 h: %v", err)
	}

	// 8 days after the customer's message even a person is refused, with what to do instead
	h.env.Clock.Advance(5 * 24 * time.Hour)
	sales = h.env.TokenFor(t, tid, agent, "sales")
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+ms.ID.String()+"/messages", sales, map[string]any{"text": "Hello again"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "outside_messaging_window" || !strings.Contains(rec.Body.String(), "7 days") {
		t.Fatalf("person after 7 days: %d %s", rec.Code, rec.Body.String())
	}
	// WhatsApp outside 24 hours: approved templates only, for a person too
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", sales, map[string]any{"text": "still there?"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "template") {
		t.Fatalf("whatsapp free text outside 24 h: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+wa.ID.String()+"/messages", sales,
		map[string]any{"template_name": "order_followup", "template_params": []string{"Karim"}})
	testkit.Status(t, rec, 201)
	if got := len(h.hubSim(t, "messenger").Sent()) - sentBefore; got != 2 { // the API key's in-window reply + HUMAN_AGENT
		t.Fatalf("messenger sends: %d", got)
	}
	// once the customer writes again the window is open: the next order update goes out, untagged
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-P", Text: "kobe pabo?"})
	h.publish(t, "sales.order.delivered", order)
	sent := h.hubSim(t, "messenger").Sent()
	if last := sent[len(sent)-1]; !strings.Contains(last.Text, "SO-2026-000901") || last.Tag != "" {
		t.Fatalf("order update inside the window: %+v", last)
	}
}
