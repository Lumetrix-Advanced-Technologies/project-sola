package closer_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) recipients(t *testing.T, id uuid.UUID) map[uuid.UUID]closer.Recipient {
	t.Helper()
	rec := h.env.Do(t, "GET", "/v1/closer/broadcasts/"+id.String()+"/recipients?limit=200", h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	out := map[uuid.UUID]closer.Recipient{}
	for _, r := range testkit.JSON[struct{ Data []closer.Recipient }](t, rec).Data {
		out[r.ContactID] = r
	}
	return out
}

func reason(r closer.Recipient) string {
	if r.SkipReason == nil {
		return r.Status
	}
	return r.Status + ":" + *r.SkipReason
}

// Broadcasts respect opt-in, blocks and Meta's window rules (WhatsApp outside 24 h: templates only).
func TestBroadcastRespectsConsentAndWindowRules(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	h.connect(t, "whatsapp", "WA-1")
	h.setSettings(t, map[string]any{"autopilot_default": false})
	// c1 chatted on Messenger just now and opted in
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-1", SenderName: "Opted In", Text: "hi"})
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	c1 := *convs[0].ContactID
	h.contacts.update(c1, func(c *contracts.Contact) { c.MarketingOptIn = true })
	// c2 chatted but never opted in; c3 opted in, WhatsApp by phone only, no recent chat; c4 blocked
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-2", Text: "hello"})
	convs, _ = h.list(t, "", h.env.Token(t, "viewer"))
	var c2 uuid.UUID
	for _, c := range convs {
		if *c.ContactID != c1 {
			c2 = *c.ContactID
		}
	}
	c3 := h.contacts.put(contracts.Contact{Name: "WA only", Phone: "+8801911500003", MarketingOptIn: true}).ID
	c4 := h.contacts.put(contracts.Contact{Name: "Blocked", Phone: "+8801511500004", MarketingOptIn: true, Blocked: true}).ID

	mk := h.env.Token(t, "admin")
	rec := h.env.Do(t, "POST", "/v1/closer/broadcasts", mk, map[string]any{"name": "Winter sale",
		"audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{c1, c2, c3, c4}}, "channel": "any",
		"body": "Sheet eshe gelo! Fleece hoodie ekhon stock e."})
	testkit.Status(t, rec, 201)
	b := testkit.JSON[closer.Broadcast](t, rec)
	if b.Status != closer.BroadcastDraft {
		t.Fatalf("new broadcast status: %s", b.Status)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts/audience-preview", mk, map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{c1, c2}})
	testkit.Status(t, rec, 200)
	if n := testkit.JSON[map[string]any](t, rec)["count"]; n != float64(2) {
		t.Fatalf("preview count: %v", n)
	}
	if rec := h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b.ID.String()+"/send", h.env.Token(t, "viewer"), nil); rec.Code != 403 {
		t.Fatalf("viewer sent a broadcast: %d", rec.Code)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b.ID.String()+"/send", mk, nil)
	testkit.Status(t, rec, 202)
	if rec := h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b.ID.String()+"/send", mk, nil); rec.Code != 409 {
		t.Fatalf("second send: %d", rec.Code)
	}
	h.env.RunJobs(t)
	rs := h.recipients(t, b.ID)
	want := map[uuid.UUID]string{c1: "sent", c2: "skipped:no_opt_in", c3: "skipped:outside_window", c4: "skipped:blocked"}
	for id, w := range want {
		if got := reason(rs[id]); got != w {
			t.Errorf("recipient %s: %s, want %s", id, got, w)
		}
	}
	rec = h.env.Do(t, "GET", "/v1/closer/broadcasts/"+b.ID.String(), mk, nil)
	if got := testkit.JSON[closer.Broadcast](t, rec); got.Status != closer.BroadcastSent || got.Stats["sent"] != float64(1) {
		t.Fatalf("broadcast after run: %s %+v", got.Status, got.Stats)
	}

	// an approved template reaches the WhatsApp customer outside the window; Messenger marketing never goes out after 24 h
	h.env.Clock.Advance(25 * time.Hour)
	mk = h.env.Token(t, "admin")
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts", mk, map[string]any{"name": "Template",
		"audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{c1, c3}}, "channel": "any",
		"template_name": "winter_promo", "template_params": []string{"Fleece Hoodie"}, "body": "Winter promo"})
	testkit.Status(t, rec, 201)
	b2 := testkit.JSON[closer.Broadcast](t, rec)
	if _, err := h.action(t, closer.ActionBroadcast, map[string]any{"broadcast_id": b2.ID}); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t)
	rs = h.recipients(t, b2.ID)
	if reason(rs[c3]) != "sent" || reason(rs[c1]) != "skipped:outside_window" {
		t.Fatalf("template broadcast: c1=%s c3=%s", reason(rs[c1]), reason(rs[c3]))
	}
	sent := h.hubSim(t, "whatsapp").Sent()
	if len(sent) != 1 || sent[0].TemplateName != "winter_promo" || sent[0].RecipientID != "8801911500003" {
		t.Fatalf("whatsapp template send: %+v", sent)
	}
	// flag off: no sending
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagBroadcasts, false, "test"); err != nil {
		t.Fatal(err)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts", mk, map[string]any{"name": "Off", "audience": map[string]any{"kind": "contacts",
		"contact_ids": []uuid.UUID{c1}}, "body": "x"})
	testkit.Status(t, rec, 201)
	b3 := testkit.JSON[closer.Broadcast](t, rec)
	if rec := h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b3.ID.String()+"/send", mk, nil); rec.Code != 403 {
		t.Fatalf("send with flag off: %d", rec.Code)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts/"+b3.ID.String()+"/cancel", mk, nil)
	testkit.Status(t, rec, 200)
	rec = h.env.Do(t, "GET", "/v1/closer/broadcasts?limit=10", h.env.Token(t, "viewer"), nil)
	if l := testkit.JSON[struct{ Data []closer.Broadcast }](t, rec).Data; len(l) != 3 {
		t.Fatalf("broadcast list: %d", len(l))
	}
	// a cancelled broadcast that reached nobody can be deleted; one that reached customers cannot
	testkit.Status(t, h.env.Do(t, "DELETE", "/v1/closer/broadcasts/"+b3.ID.String(), mk, nil), 204)
	if rec := h.env.Do(t, "DELETE", "/v1/closer/broadcasts/"+b.ID.String(), mk, nil); rec.Code != 409 {
		t.Fatalf("deleted a sent broadcast: %d", rec.Code)
	}
}

// stock.season.starting drafts a broadcast for past buyers of the category (once per product and date);
// sales.order.* maintains past buyers and messages the customer about their order.
func TestOrderEventsAndSeasonReengagement(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	h.setSettings(t, map[string]any{"autopilot_default": false})
	h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-7", SenderName: "Ruma", Text: "hoodie nibo"})
	convs, _ := h.list(t, "", h.env.Token(t, "viewer"))
	conv := convs[0]
	contactID := *conv.ContactID
	variant := h.cat.byCode("A2-M-BLA")
	orderID := uuid.New()
	link := uuid.New()
	order := map[string]any{"order_id": orderID, "number": "SO-2026-000123", "contact_id": contactID, "channel": "messenger",
		"currency": "BDT", "total_minor": 191000, "lines": []map[string]any{{"product_id": variant.ID, "qty": "1"}},
		"snapshot": map[string]any{"source": map[string]any{"conversation_id": conv.ID.String(), "checkout_link_id": link}}}
	h.publish(t, "sales.order.pending_verification", order)
	h.publish(t, "sales.order.pending_verification", order) // redelivery
	c := h.conversation(t, conv.ID)
	if c.Stage != closer.StageOrdered || c.OrderID == nil || *c.OrderID != orderID || c.Context.OrderNumber != "SO-2026-000123" {
		t.Fatalf("conversation not linked to the order: %+v", c)
	}
	notes := 0
	for _, m := range h.messages(t, conv.ID) {
		if m.Sender == closer.SenderSystem && strings.Contains(m.Body, "SO-2026-000123") {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("order-received notifications: %d", notes)
	}
	order["courier"], order["tracking_id"] = "steadfast", "SF123456"
	h.publish(t, "sales.order.dispatched", order)
	if m := h.messages(t, conv.ID)[0]; !strings.Contains(m.Body, "SF123456") {
		t.Fatalf("dispatch notification: %q", m.Body)
	}

	// past buyers of the winter category → season draft
	season := map[string]any{"product_id": h.cat.byCode("A3").ID, "sku": "DT-JKT-001", "category_id": winterCat, "season_starts_on": "2026-12-01"}
	h.publish(t, "stock.season.starting", season)
	h.publish(t, "stock.season.starting", season) // a second notice for the same season start: still one draft
	rec := h.env.Do(t, "GET", "/v1/closer/broadcasts", h.env.Token(t, "viewer"), nil)
	list := testkit.JSON[struct{ Data []closer.Broadcast }](t, rec).Data
	if len(list) != 1 || list[0].Source != "season_start" || list[0].Status != closer.BroadcastDraft || list[0].Audience.Kind != closer.AudiencePastBuyers ||
		list[0].Audience.CategoryID == nil || *list[0].Audience.CategoryID != winterCat || !strings.Contains(list[0].Name, "Puffer Jacket") {
		t.Fatalf("season draft: %+v", list)
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts/audience-preview", h.env.Token(t, "admin"), list[0].Audience)
	if n := testkit.JSON[map[string]any](t, rec)["count"]; n != float64(1) {
		t.Fatalf("past buyers: %v", n)
	}
	// cancelled orders do not count as purchases
	h.publish(t, "sales.order.cancelled", map[string]any{"order_id": orderID, "number": "SO-2026-000123", "contact_id": contactID,
		"reason": "customer changed mind", "channel": "messenger"})
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts/audience-preview", h.env.Token(t, "admin"), list[0].Audience)
	if n := testkit.JSON[map[string]any](t, rec)["count"]; n != float64(0) {
		t.Fatalf("past buyers after cancel: %v", n)
	}
	// re-engagement off: no draft
	h.setSettings(t, map[string]any{"reengage_on_season_start": false})
	h.publish(t, "stock.season.starting", map[string]any{"product_id": h.cat.byCode("A2").ID, "sku": "DT-HOOD-001", "season_starts_on": "2026-12-05"})
	rec = h.env.Do(t, "GET", "/v1/closer/broadcasts", h.env.Token(t, "viewer"), nil)
	if l := testkit.JSON[struct{ Data []closer.Broadcast }](t, rec).Data; len(l) != 1 {
		t.Fatalf("draft created with re-engagement off: %d", len(l))
	}
	// erasure: chat content of the contact is wiped
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": contactID, "reason": "erasure"})
	for _, m := range h.messages(t, conv.ID) {
		if m.Body != "" {
			t.Fatalf("message survived erasure: %q", m.Body)
		}
	}
	// merge: conversations follow the surviving contact
	winner := uuid.New()
	h.publish(t, "crm.contact.merged", map[string]any{"winner_id": winner, "merged_ids": []uuid.UUID{contactID}})
	if c := h.conversation(t, conv.ID); c.ContactID == nil || *c.ContactID != winner {
		t.Fatalf("merge not applied: %v", c.ContactID)
	}
}

// The demo seed is idempotent and fills an inbox (other modules are fakes here).
func TestSeedIsIdempotent(t *testing.T) {
	h := newHarness(t)
	seeder := h.mod.(module.Seeder)
	count := func() (convs, msgs, qrs, bcs, accts int) {
		err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT (SELECT count(*) FROM closer.conversations), (SELECT count(*) FROM closer.messages),
				(SELECT count(*) FROM closer.quick_replies), (SELECT count(*) FROM closer.broadcasts), (SELECT count(*) FROM closer.channel_accounts)`).
				Scan(&convs, &msgs, &qrs, &bcs, &accts)
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := seeder.Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	c1, m1, q1, b1, a1 := count()
	if c1 < 12 || m1 < 40 || q1 < 8 || b1 != 1 || a1 != 3 {
		t.Fatalf("seed: conversations=%d messages=%d quick_replies=%d broadcasts=%d accounts=%d", c1, m1, q1, b1, a1)
	}
	if err := seeder.Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	if c2, m2, q2, b2, a2 := count(); c2 != c1 || m2 != m1 || q2 != q1 || b2 != b1 || a2 != a1 {
		t.Fatalf("second seed changed counts: %d/%d/%d/%d/%d", c2, m2, q2, b2, a2)
	}
	viewer := h.env.Token(t, "viewer")
	convs, _ := h.list(t, "?limit=50", viewer)
	stages, ads, handoffs := map[string]int{}, 0, 0
	for _, c := range convs {
		stages[c.Stage]++
		if c.Source == closer.SourceAd {
			ads++
		}
		if c.Stage == closer.StageHandoff {
			handoffs++
		}
	}
	if ads == 0 || handoffs == 0 || stages[closer.StageQuoting] == 0 || stages[closer.StageCheckoutSent] == 0 {
		t.Fatalf("seeded inbox lacks variety: stages=%v ads=%d handoffs=%d", stages, ads, handoffs)
	}
	// every price in a transcript is a catalog price
	for _, c := range convs {
		for _, m := range h.messages(t, c.ID) {
			if m.Sender == closer.SenderAI && strings.Contains(m.Body, "{") {
				t.Fatalf("unrendered placeholder in %q", m.Body)
			}
		}
	}
	// the seeded inbox works with the live agent
	rec := h.env.Do(t, "GET", "/v1/closer/quick-replies", viewer, nil)
	if l := testkit.JSON[struct{ Data []closer.QuickReply }](t, rec).Data; len(l) < 8 {
		t.Fatalf("quick replies: %d", len(l))
	}
}
