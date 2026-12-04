package crm_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeOrders embeds the port so providers adding methods never break the build.
type fakeOrders struct {
	contracts.Orders
	byID map[uuid.UUID]contracts.OrderSnapshot
}

func (f fakeOrders) GetOrder(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	o, ok := f.byID[id]
	if !ok {
		return o, apperr.NotFound("order", id)
	}
	return o, nil
}

func TestOrderEventsDriveStatsLifecycleAndTimeline(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	c := createContact(t, env, owner, map[string]any{"name": "Farhana", "phone": "01711500001"})
	t0 := env.Clock.Now().Add(-48 * time.Hour)
	o1, o2, o3 := uuid.New(), uuid.New(), uuid.New()
	confirmed := t0.Add(time.Minute)

	// o1 arrives out of order: delivered before pending_verification, then a duplicate delivered
	publish(t, env, env.Tenant, "sales.order.delivered", t0.Add(3*time.Hour), orderEvent(o1, &c.ID, "SO-1", 245000,
		map[string]any{"confirmed_at": confirmed, "delivered_at": t0.Add(3 * time.Hour)}))
	publish(t, env, env.Tenant, "sales.order.pending_verification", t0.Add(time.Minute), orderEvent(o1, &c.ID, "SO-1", 245000,
		map[string]any{"confirmed_at": confirmed}))
	dup := publish(t, env, env.Tenant, "sales.order.delivered", t0.Add(3*time.Hour), orderEvent(o1, &c.ID, "SO-1", 245000,
		map[string]any{"confirmed_at": confirmed}))
	_ = dup
	got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Stats.OrdersCount != 1 || got.Stats.DeliveredCount != 1 || got.Stats.LTVMinor != 245000 || got.Lifecycle != crm.LifecycleCustomer ||
		got.Stats.LastOrderAt == nil || !got.Stats.LastOrderAt.Equal(confirmed) {
		t.Fatalf("after delivery %+v / %+v", got.Stats, got.Lifecycle)
	}
	// o2: refused, identified only by phone_hmac (no contact id)
	hmac := contracts.PhoneHMAC(env.Deps.Config.PIIPepper, "+8801711500001")
	publish(t, env, env.Tenant, "sales.order.refused", t0.Add(5*time.Hour), map[string]any{"order_id": o2, "number": "SO-2",
		"phone_hmac": hmac, "currency": "BDT", "total_minor": 180000, "confirmed_at": t0.Add(4 * time.Hour)})
	// o3: created (draft), amended, cancelled
	publish(t, env, env.Tenant, "sales.order.created", t0.Add(6*time.Hour), orderEvent(o3, &c.ID, "SO-3", 50000, nil))
	publish(t, env, env.Tenant, "sales.order.amended", t0.Add(7*time.Hour), orderEvent(o3, &c.ID, "SO-3", 50000,
		map[string]any{"total_after_minor": 70000}))
	// unknown contact → ignored, not retried
	publish(t, env, env.Tenant, "sales.order.delivered", t0, orderEvent(uuid.New(), ptr(uuid.New()), "SO-X", 1, nil))

	got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Stats.OrdersCount != 2 || got.Stats.RefusedCount != 1 || got.Stats.DeliveryRateBP == nil || *got.Stats.DeliveryRateBP != 5000 {
		t.Fatalf("after refusal %+v", got.Stats)
	}
	publish(t, env, env.Tenant, "sales.order.cancelled", t0.Add(8*time.Hour), orderEvent(o3, &c.ID, "SO-3", 70000,
		map[string]any{"confirmed_at": t0.Add(6 * time.Hour)}))
	got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Stats.OrdersCount != 3 || got.Stats.CancelledCount != 1 || got.Stats.LTVMinor != 245000 {
		t.Fatalf("after cancel %+v", got.Stats)
	}
	orders := call[struct {
		Data []crm.OrderSummary `json:"data"`
	}](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/orders", owner, nil, 200)
	if len(orders.Data) != 3 {
		t.Fatalf("orders %+v", orders.Data)
	}
	for _, o := range orders.Data {
		if o.OrderID == o3 && o.TotalMinor != 70000 {
			t.Fatalf("amended total not applied: %+v", o)
		}
	}
	// exactly one lifecycle change announced; timeline has the order facts
	upd := outbox(t, env, env.Tenant, crm.EventContactUpdated)
	if len(upd) != 1 || slices.Index(toStrings(upd[0]["changed_fields"]), "lifecycle") < 0 {
		t.Fatalf("lifecycle events %+v", upd)
	}
	tl := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/timeline?limit=200", owner, nil, 200)
	kinds := map[string]int{}
	for _, it := range tl.Data {
		kinds[it.Type]++
	}
	if kinds["order.delivered"] != 1 || kinds["order.placed"] != 1 || kinds["order.refused"] != 1 || kinds["order.cancelled"] != 1 ||
		kinds["lifecycle.changed"] != 1 {
		t.Fatalf("timeline kinds %v", kinds)
	}
	// recompute action is stable
	mod, _ := env.Deps.Platform.Registry.Get(crm.ModuleID)
	res, err := env.Deps.Platform.Registry.Invoke(ctx, moduleCall(crm.ActionRecomputeStats, env.Tenant, ""), nil)
	if err != nil || res.(map[string]any)["contacts_updated"] != 0 {
		t.Fatalf("recompute %+v %v", res, err)
	}
	_ = mod
	// a merged duplicate's later order events land on the winner
	d := createContact(t, env, owner, map[string]any{"name": "Farhana 2"})
	call[crm.MergeResult](t, env, "POST", "/v1/crm/contacts/merge", owner, map[string]any{"primary_id": c.ID, "duplicate_ids": []uuid.UUID{d.ID}}, 200)
	publish(t, env, env.Tenant, "sales.order.delivered", t0.Add(9*time.Hour), orderEvent(uuid.New(), &d.ID, "SO-4", 100000,
		map[string]any{"confirmed_at": t0.Add(8 * time.Hour)}))
	got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Stats.DeliveredCount != 2 || got.Stats.LTVMinor != 345000 {
		t.Fatalf("winner stats %+v", got.Stats)
	}
}

func TestAssessmentTagsHighRiskContacts(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	c := createContact(t, env, owner, map[string]any{"name": "Sabbir", "phone": "01911500006", "tags": []string{"panjabi"}})
	o1 := uuid.New()
	now := env.Clock.Now()
	publish(t, env, env.Tenant, "sales.order.pending_verification", now.Add(-time.Hour), orderEvent(o1, &c.ID, "SO-1", 240000, nil))

	publish(t, env, env.Tenant, "shield.assessment.completed", now.Add(-50*time.Minute), map[string]any{"assessment_id": uuid.New(),
		"order_id": o1, "score": 82, "decision": "advance_fee", "decision_basis": "score"})
	got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if !slices.Contains(got.Tags, crm.TagRiskHigh) || got.Risk == nil || got.Risk.Score != 82 || got.Risk.Decision != "advance_fee" {
		t.Fatalf("risk %+v tags %v", got.Risk, got.Tags)
	}
	// an older assessment delivered late does not override
	publish(t, env, env.Tenant, "shield.assessment.completed", now.Add(-2*time.Hour), map[string]any{"assessment_id": uuid.New(),
		"order_id": o1, "score": 10, "decision": "auto_approve"})
	if got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200); got.Risk.Score != 82 ||
		!slices.Contains(got.Tags, crm.TagRiskHigh) {
		t.Fatalf("stale assessment applied: %+v", got.Risk)
	}
	// a newer low score clears the tag (latest assessment wins)
	publish(t, env, env.Tenant, "shield.assessment.completed", now.Add(-10*time.Minute), map[string]any{"assessment_id": uuid.New(),
		"order_id": o1, "score": 25, "decision": "auto_approve"})
	if got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200); got.Risk.Score != 25 ||
		slices.Contains(got.Tags, crm.TagRiskHigh) || !slices.Contains(got.Tags, "panjabi") {
		t.Fatalf("low score: %+v %v", got.Risk, got.Tags)
	}
	// order unknown to crm → resolved through the Orders port
	o2 := uuid.New()
	ports.Replace[contracts.Orders](env.Deps.Ports, fakeOrders{byID: map[uuid.UUID]contracts.OrderSnapshot{o2: {ID: o2, ContactID: &c.ID}}})
	publish(t, env, env.Tenant, "shield.assessment.completed", now, map[string]any{"assessment_id": uuid.New(), "order_id": o2, "score": 91,
		"decision": "advance_fee"})
	if got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200); got.Risk.Score != 91 ||
		!slices.Contains(got.Tags, crm.TagRiskHigh) {
		t.Fatalf("via orders port: %+v", got.Risk)
	}
	// risk tagging can be switched off
	setSettings(t, env, map[string]any{"risk_tagging": false})
	publish(t, env, env.Tenant, "shield.assessment.completed", now.Add(time.Minute), map[string]any{"assessment_id": uuid.New(), "order_id": o1,
		"score": 5, "decision": "auto_approve"})
	if got = call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200); got.Risk.Score != 5 ||
		!slices.Contains(got.Tags, crm.TagRiskHigh) {
		t.Fatalf("tagging off must leave tags alone: %+v %v", got.Risk, got.Tags)
	}
}

func TestConversationQuoteAndTenantEvents(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	c := createContact(t, env, owner, map[string]any{"name": "Mehjabin", "phone": "01611500021"})
	agent := uuid.New()

	// default: timeline only
	publish(t, env, env.Tenant, "closer.conversation.started", time.Time{}, map[string]any{"conversation_id": "conv-1", "contact_id": c.ID,
		"channel": "whatsapp", "source": "ad"})
	if deals := call[page[crm.Deal]](t, env, "GET", "/v1/crm/deals?contact_id="+c.ID.String(), owner, nil, 200); len(deals.Data) != 0 {
		t.Fatal("deal created without the setting")
	}
	// with the setting a deal is opened once per conversation
	setSettings(t, env, map[string]any{"auto_create_deal_from_conversation": true})
	for range 2 {
		publish(t, env, env.Tenant, "closer.conversation.started", time.Time{}, map[string]any{"conversation_id": "conv-2", "contact_id": c.ID,
			"channel": "whatsapp", "source": "ad", "campaign_id": "ctwa-1"})
	}
	deals := call[page[crm.Deal]](t, env, "GET", "/v1/crm/deals?contact_id="+c.ID.String(), owner, nil, 200)
	if len(deals.Data) != 1 || deals.Data[0].Source.Kind != "ad" || deals.Data[0].Source.ConversationID != "conv-2" ||
		deals.Data[0].StageName != "New" {
		t.Fatalf("auto deal %+v", deals.Data)
	}
	// automation flag off → no deal
	setFlag(t, env, crm.FlagDealAutomation, false)
	publish(t, env, env.Tenant, "closer.conversation.started", time.Time{}, map[string]any{"conversation_id": "conv-3", "contact_id": c.ID})
	if deals = call[page[crm.Deal]](t, env, "GET", "/v1/crm/deals?contact_id="+c.ID.String(), owner, nil, 200); len(deals.Data) != 1 {
		t.Fatal("flag off still created a deal")
	}
	setFlag(t, env, crm.FlagDealAutomation, true)

	// hand-off → task for the assigned agent
	publish(t, env, env.Tenant, "closer.conversation.handed_off", time.Time{}, map[string]any{"conversation_id": "conv-2", "contact_id": c.ID,
		"channel": "whatsapp", "reason": "customer_request", "assigned_user_id": agent})
	tasks := call[page[crm.Activity]](t, env, "GET", "/v1/crm/tasks/mine", env.TokenFor(t, env.Tenant, agent, "sales"), nil, 200)
	if len(tasks.Data) != 1 || tasks.Data[0].Type != crm.ActivityTask || tasks.Data[0].ContactID == nil || *tasks.Data[0].ContactID != c.ID {
		t.Fatalf("hand-off task %+v", tasks.Data)
	}

	// quotes land on the timeline
	publish(t, env, env.Tenant, "sales.quote.sent", time.Time{}, map[string]any{"quote_id": uuid.New(), "contact_id": c.ID, "total_minor": 3600000,
		"currency": "BDT", "valid_until": "2026-12-01"})
	tl := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/timeline", owner, nil, 200)
	kinds := map[string]bool{}
	for _, it := range tl.Data {
		kinds[it.Type] = true
	}
	for _, k := range []string{"conversation.started", "conversation.handed_off", "quote.sent", "deal.created"} {
		if !kinds[k] {
			t.Errorf("timeline lacks %s: %v", k, kinds)
		}
	}

	// tenant provisioning creates the default pipeline (idempotent)
	other := testkit.NewTenant(t, env.DB)
	for range 2 {
		publish(t, env, other, "identity.tenant.created", time.Time{}, map[string]any{"tenant_id": other, "slug": "x"})
	}
	ps := call[struct {
		Data []crm.Pipeline `json:"data"`
	}](t, env, "GET", "/v1/crm/pipelines", env.TokenFor(t, other, uuid.New(), "owner"), nil, 200)
	if len(ps.Data) != 1 || len(ps.Data[0].Stages) != 6 || !ps.Data[0].IsDefault {
		t.Fatalf("provisioned %+v", ps.Data)
	}
}

func ptr[T any](v T) *T { return &v }

func toStrings(v any) []string {
	var out []string
	if xs, ok := v.([]any); ok {
		for _, x := range xs {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Regression (UI review 2026-12-01): crm ignored sales returns, so a refund left the lifetime value and the
// timeline unchanged. A refunded return now comes off the LTV (once, whatever the replays) and every return
// state lands on the timeline; the timeline titles use merchant words.
func TestReturnsReduceLTVAndReachTheTimeline(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	c := createContact(t, env, owner, map[string]any{"name": "Shirin", "phone": "01711500077", "source_channel": "messenger"})
	t0 := env.Clock.Now().Add(-48 * time.Hour)
	o := uuid.New()
	publish(t, env, env.Tenant, "sales.order.delivered", t0, orderEvent(o, &c.ID, "SO-65", 663000, map[string]any{"confirmed_at": t0}))
	ret := uuid.New()
	payload := map[string]any{"return_id": ret, "number": "RET-2026-000005", "order_id": o, "order_number": "SO-65", "refund_minor": 185000,
		"currency": "BDT", "contact_id": c.ID, "reason": "size too small"}
	publish(t, env, env.Tenant, "sales.return.requested", t0.Add(time.Hour), payload)
	publish(t, env, env.Tenant, "sales.return.refunded", t0.Add(2*time.Hour), payload)
	publish(t, env, env.Tenant, "sales.return.refunded", t0.Add(2*time.Hour), payload) // replayed with a new event id
	got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Stats.LTVMinor != 663000-185000 {
		t.Fatalf("ltv after refund = %d", got.Stats.LTVMinor)
	}
	tl := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/timeline?limit=50", owner, nil, 200)
	kinds := map[string]string{}
	for _, e := range tl.Data {
		kinds[e.Type] = e.Title
		if strings.Contains(e.Title, "(channel)") || strings.Contains(e.Title, "(manual)") {
			t.Fatalf("internal word in timeline title: %q", e.Title)
		}
	}
	if kinds["return.requested"] == "" || !strings.Contains(kinds["return.refunded"], "৳1,850.00") {
		t.Fatalf("timeline = %+v", tl.Data)
	}
}
