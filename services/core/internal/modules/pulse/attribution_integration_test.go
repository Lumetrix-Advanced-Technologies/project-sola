package pulse_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func (h *harness) conversationStarted(conv, contact uuid.UUID, at time.Time, adID, campaignID string, sandbox bool) {
	h.t.Helper()
	source := "organic"
	var ad, camp any
	if adID != "" {
		source, ad, camp = "ad", adID, campaignID
	}
	h.emit("closer.conversation.started", conv.String(), map[string]any{"conversation_id": conv, "contact_id": contact, "channel": "messenger",
		"source": source, "ad_id": ad, "campaign_id": camp, "sandbox": sandbox}, at)
}

func (h *harness) conversationAttributed(conv, contact uuid.UUID, at time.Time, adID, campaignID string) {
	h.t.Helper()
	h.emit("closer.conversation.attributed", conv.String(), map[string]any{"conversation_id": conv, "contact_id": contact, "channel": "messenger",
		"ad_id": adID, "campaign_id": campaignID, "source": "ad", "sandbox": false}, at)
}

// runAction invokes a manifest action as ops would.
func (h *harness) runAction(key string, input any) (any, error) {
	h.t.Helper()
	var m module.Module
	for _, mm := range h.env.Deps.Platform.Registry.Modules() {
		if mm.Manifest().ID == "pulse" {
			m = mm
		}
	}
	raw := []byte(`{}`)
	if input != nil {
		raw = mustJSON(input)
	}
	return m.(module.ActionRunner).RunAction(context.Background(), module.ActionCall{Key: key, TenantID: &h.tid, Input: raw, Confirm: true})
}

// Two touches in one conversation: last touch credits the later ad, first touch the earlier. The model is a
// setting; the rebuild action re-attributes with the model in force.
func TestLastVersusFirstTouch(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(3), "camp-1", "ad-1", 10000), row(h.day(3), "camp-2", "ad-2", 10000)})
	h.syncNow(acct)
	contact, conv := uuid.New(), uuid.New()
	h.conversationStarted(conv, contact, h.at(3, 0), "ad-1", "camp-1", false)
	h.conversationAttributed(conv, contact, h.at(3, 60), "ad-2", "camp-2")
	o := newOrder(h.at(3, 120), 100000, 0, 30000)
	o.Contact, o.Conv = &contact, conv.String()
	h.place(o)
	e := h.econ(o)
	if e.Attribution == nil || e.Attribution.Model != "last_touch" || e.Attribution.AdRef != "ad-2" || e.Attribution.CampaignName != "Campaign camp-2" {
		t.Fatalf("last touch: %+v", e.Attribution)
	}
	if e.AdCostAllocatedMinor != 10000 {
		t.Fatalf("camp-2 spend not allocated: %+v", e)
	}
	h.setSettings(map[string]any{"attribution_model": "first_touch"})
	_, err := h.runAction("pulse.rebuild_economics", nil)
	must.NoErr(t, err)
	e = h.econ(o)
	if e.Attribution == nil || e.Attribution.Model != "first_touch" || e.Attribution.AdRef != "ad-1" || e.AdCostAllocatedMinor != 10000 {
		t.Fatalf("first touch after rebuild: %+v / %+v", e.Attribution, e)
	}
	// camp-2 no longer owns the order: the move re-keyed both allocation groups
	c := h.campaigns(h.day(3), h.day(3))
	for _, row := range c.Data {
		switch row.ExternalID {
		case "camp-1":
			if row.Orders != 1 || row.UnallocatedSpendMinor != 0 {
				t.Fatalf("camp-1: %+v", row)
			}
		case "camp-2":
			if row.Orders != 0 || row.UnallocatedSpendMinor != 10000 {
				t.Fatalf("camp-2: %+v", row)
			}
		}
	}
}

// Events race: the order may arrive before the touch that earned it.
func TestTouchArrivingAfterOrder(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(2), "camp-1", "ad-1", 8000)})
	h.syncNow(acct)
	contact, conv := uuid.New(), uuid.New()
	o := newOrder(h.at(2, 60), 100000, 0, 30000)
	o.Contact, o.Conv = &contact, conv.String()
	h.place(o)
	if e := h.econ(o); e.Attribution != nil {
		t.Fatalf("organic before the touch is known: %+v", e.Attribution)
	}
	h.conversationStarted(conv, contact, h.at(2, 0), "ad-1", "camp-1", false)
	e := h.econ(o)
	if e.Attribution == nil || e.Attribution.AdRef != "ad-1" || e.AdCostAllocatedMinor != 8000 {
		t.Fatalf("late touch not applied: %+v", e)
	}
}

// A touch older than attribution_window_days earns nothing; a closer link between order and conversation is enough
// without the order carrying a reference; a contact's touch counts when the order has no conversation.
func TestWindowAndContactFallback(t *testing.T) {
	h := newHarness(t)
	contact, oldConv, freshConv := uuid.New(), uuid.New(), uuid.New()
	h.conversationStarted(oldConv, contact, h.at(12, 0), "ad-old", "camp-old", false) // 10 days before the order: outside 7
	o := newOrder(h.at(2, 0), 100000, 0, 30000)
	o.Contact = &contact
	h.place(o)
	if e := h.econ(o); e.Attribution != nil {
		t.Fatalf("expired touch attributed: %+v", e.Attribution)
	}
	h.conversationStarted(freshConv, contact, h.at(4, 0), "ad-new", "camp-new", false) // 2 days before: inside the window
	e := h.econ(o)
	if e.Attribution == nil || e.Attribution.AdRef != "ad-new" || e.Attribution.Model != "last_touch" {
		t.Fatalf("contact fallback: %+v", e.Attribution)
	}
	// a wider window brings the old touch back as the first touch
	h.setSettings(map[string]any{"attribution_window_days": 30, "attribution_model": "first_touch"})
	_, err := h.runAction("pulse.rebuild_economics", nil)
	must.NoErr(t, err)
	if e := h.econ(o); e.Attribution == nil || e.Attribution.AdRef != "ad-old" {
		t.Fatalf("wide window first touch: %+v", e.Attribution)
	}
}

// The order's own reference (ref_code) beats every touch; sandbox conversations never count.
func TestRefCodeBeatsTouchesAndSandboxIgnored(t *testing.T) {
	h := newHarness(t)
	contact, conv, sandbox := uuid.New(), uuid.New(), uuid.New()
	h.conversationStarted(conv, contact, h.at(2, 0), "ad-touch", "camp-t", false)
	h.conversationStarted(sandbox, contact, h.at(2, 30), "ad-sandbox", "camp-s", true)
	o := newOrder(h.at(2, 60), 100000, 0, 30000)
	o.Contact, o.Conv, o.AdRef = &contact, conv.String(), "ad-ref"
	h.place(o)
	e := h.econ(o)
	if e.Attribution == nil || e.Attribution.Model != "ref_code" || e.Attribution.AdRef != "ad-ref" {
		t.Fatalf("ref code: %+v", e.Attribution)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.conversations`); n != 1 {
		t.Fatalf("sandbox conversation stored: %d conversations", n)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.touches WHERE ad_ref = 'ad-sandbox'`); n != 0 {
		t.Fatalf("sandbox touch stored")
	}
}

// closer.conversation.closed (outcome ordered) links an order that did not know its conversation.
func TestConversationClosedLinksOrder(t *testing.T) {
	h := newHarness(t)
	contact, conv := uuid.New(), uuid.New()
	h.conversationStarted(conv, contact, h.at(2, 0), "ad-1", "camp-1", false)
	o := newOrder(h.at(2, 60), 100000, 0, 30000) // no contact, no conversation on the order
	h.place(o)
	if e := h.econ(o); e.Attribution != nil {
		t.Fatalf("attributed without any link: %+v", e.Attribution)
	}
	h.emit("closer.conversation.closed", conv.String(), map[string]any{"conversation_id": conv, "contact_id": contact, "channel": "messenger",
		"outcome": "ordered", "order_id": o.ID, "sandbox": false}, h.at(2, 90))
	if e := h.econ(o); e.Attribution == nil || e.Attribution.AdRef != "ad-1" {
		t.Fatalf("closed event did not link the order: %+v", e.Attribution)
	}
}

// pulse.attribution.recorded is published once per change, not once per event.
func TestAttributionEventPublishedOncePerChange(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(2, 0), 100000, 0, 30000)
	o.AdRef = "ad-1"
	h.place(o)
	h.deliver(o, 6000)
	if n := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.attribution.recorded'`); n != 1 {
		t.Fatalf("%d attribution events for an order with 5 status events, want 1", n)
	}
}
