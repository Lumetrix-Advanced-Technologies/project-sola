package crm_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type pipelines struct {
	Data []crm.Pipeline `json:"data"`
}

func stageByName(t *testing.T, p crm.Pipeline, name string) crm.Stage {
	t.Helper()
	for _, s := range p.Stages {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("stage %s not in %s", name, p.Name)
	return crm.Stage{}
}

func TestPipelinesDealsAndKanban(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	c := createContact(t, env, owner, map[string]any{"name": "Rangdhonu Boutique", "kind": "company"})

	ps := call[pipelines](t, env, "GET", "/v1/crm/pipelines", owner, nil, 200) // lazily provisioned
	if len(ps.Data) != 1 || !ps.Data[0].IsDefault || ps.Data[0].Name != "Sales Pipeline" {
		t.Fatalf("default pipeline %+v", ps.Data)
	}
	p := ps.Data[0]
	names := []string{}
	for _, s := range p.Stages {
		names = append(names, s.Name)
	}
	if !slices.Equal(names, []string{"New", "Qualified", "Quoted", "Negotiation", "Won", "Lost"}) {
		t.Fatalf("stages %v", names)
	}

	d := call[crm.Deal](t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": c.ID, "title": "Eid restock — 300 pcs",
		"value_minor": 36000000, "expected_close": "2026-12-01", "source": map[string]any{"kind": "referral"}}, 201)
	if d.StageName != "New" || d.Status != crm.DealOpen || d.Currency != "BDT" || d.OwnerUserID == nil || d.Contact == nil ||
		d.Contact.Name != "Rangdhonu Boutique" || *d.ExpectedClose != "2026-12-01" {
		t.Fatalf("deal %+v", d)
	}
	problem(t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": c.ID, "title": "", "value_minor": -1}, 400, "validation_failed")
	problem(t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": uuid.New(), "title": "x"}, 400, "validation_failed")

	qualified, won, lost := stageByName(t, p, "Qualified"), stageByName(t, p, "Won"), stageByName(t, p, "Lost")
	d = call[crm.Deal](t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": qualified.ID, "version": d.Version}, 200)
	if d.StageName != "Qualified" || d.Probability != 30 || d.Version != 2 {
		t.Fatalf("moved %+v", d)
	}
	problem(t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": won.ID, "version": 1}, 409, "version_conflict")
	d = call[crm.Deal](t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": won.ID}, 200)
	if d.Status != crm.DealWon || d.ClosedAt == nil {
		t.Fatalf("won %+v", d)
	}
	// reopening clears closed_at
	d = call[crm.Deal](t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": qualified.ID}, 200)
	if d.Status != crm.DealOpen || d.ClosedAt != nil {
		t.Fatalf("reopened %+v", d)
	}
	setSettings(t, env, map[string]any{"require_lost_reason": true})
	problem(t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": lost.ID}, 422, "lost_reason_required")
	d = call[crm.Deal](t, env, "POST", "/v1/crm/deals/"+d.ID.String()+"/move", owner, map[string]any{"stage_id": lost.ID, "lost_reason": "Price too high"}, 200)
	if d.Status != crm.DealLost || d.LostReason != "Price too high" {
		t.Fatalf("lost %+v", d)
	}
	stage := outbox(t, env, env.Tenant, crm.EventDealStageChanged)
	if len(stage) != 4 || len(outbox(t, env, env.Tenant, crm.EventDealWon)) != 1 || len(outbox(t, env, env.Tenant, crm.EventDealLost)) != 1 ||
		len(outbox(t, env, env.Tenant, crm.EventDealCreated)) != 1 {
		t.Fatalf("deal events: %d stage changes", len(stage))
	}
	if stage[0]["from_stage"] == nil || stage[0]["value_minor"] != float64(36000000) || stage[0]["currency"] != "BDT" {
		t.Fatalf("stage_changed payload %+v", stage[0])
	}

	// PATCH
	d = call[crm.Deal](t, env, "PATCH", "/v1/crm/deals/"+d.ID.String(), owner, map[string]any{"title": "Eid restock", "value_minor": 30000000,
		"expected_close": nil}, 200)
	if d.Title != "Eid restock" || d.ExpectedClose != nil {
		t.Fatalf("patched %+v", d)
	}

	// kanban: two open deals in New, one in Quoted
	for i, st := range []string{"New", "New", "Quoted"} {
		call[crm.Deal](t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": c.ID, "title": fmt.Sprintf("Deal %d", i),
			"value_minor": 1000000, "stage_id": stageByName(t, p, st).ID}, 201)
	}
	b := call[crm.Board](t, env, "GET", "/v1/crm/pipelines/"+p.ID.String()+"/board?per_stage=1", owner, nil, 200)
	if len(b.Columns) != 6 || b.Columns[0].Count != 2 || len(b.Columns[0].Deals) != 1 || !b.Columns[0].Truncated ||
		b.Columns[0].ValueMinor != 2000000 || b.Columns[0].WeightedValueMinor != 200000 || b.Columns[2].WeightedValueMinor != 500000 {
		t.Fatalf("board %+v", b.Columns[0])
	}
	sum := call[crm.Summary](t, env, "GET", "/v1/crm/summary", owner, nil, 200)
	if sum.OpenDeals != 3 || sum.PipelineValueMinor != 3000000 || sum.Contacts != 1 {
		t.Fatalf("summary %+v", sum)
	}
	list := call[page[crm.Deal]](t, env, "GET", "/v1/crm/deals?status=open&q=deal", owner, nil, 200)
	if len(list.Data) != 3 {
		t.Fatalf("deal search %d", len(list.Data))
	}

	// stages: add at position, rename, reorder, guarded flag change, delete with move_to
	ns := call[crm.Stage](t, env, "POST", "/v1/crm/pipelines/"+p.ID.String()+"/stages", owner, map[string]any{"name": "Sample sent",
		"probability": 40, "position": 2}, 201)
	p = call[crm.Pipeline](t, env, "GET", "/v1/crm/pipelines/"+p.ID.String(), owner, nil, 200)
	if p.Stages[2].ID != ns.ID || len(p.Stages) != 7 {
		t.Fatalf("insert at position: %+v", p.Stages)
	}
	problem(t, env, "POST", "/v1/crm/pipelines/"+p.ID.String()+"/stages", owner, map[string]any{"name": "sample SENT"}, 409, "stage_exists")
	newStage := stageByName(t, p, "New")
	problem(t, env, "PATCH", "/v1/crm/stages/"+newStage.ID.String(), owner, map[string]any{"is_won": true}, 409, "stage_has_deals")
	call[crm.Stage](t, env, "PATCH", "/v1/crm/stages/"+ns.ID.String(), owner, map[string]any{"name": "Samples sent", "probability": 45}, 200)
	order := []uuid.UUID{}
	for i := len(p.Stages) - 1; i >= 0; i-- {
		order = append(order, p.Stages[i].ID)
	}
	p = call[crm.Pipeline](t, env, "PUT", "/v1/crm/pipelines/"+p.ID.String()+"/stages/order", owner, map[string]any{"stage_ids": order}, 200)
	if p.Stages[0].Name != "Lost" {
		t.Fatalf("reorder %v", p.Stages[0].Name)
	}
	problem(t, env, "DELETE", "/v1/crm/stages/"+newStage.ID.String(), owner, nil, 409, "stage_has_deals")
	problem(t, env, "DELETE", "/v1/crm/stages/"+newStage.ID.String()+"?move_to="+won.ID.String(), owner, nil, 422, "invalid_move_target")
	call[any](t, env, "DELETE", "/v1/crm/stages/"+newStage.ID.String()+"?move_to="+ns.ID.String(), owner, nil, 204)
	if l := call[page[crm.Deal]](t, env, "GET", "/v1/crm/deals?stage_id="+ns.ID.String(), owner, nil, 200); len(l.Data) != 2 {
		t.Fatalf("deals moved with the stage: %d", len(l.Data))
	}

	// pipelines: create, duplicate name, archive guards
	wp := call[crm.Pipeline](t, env, "POST", "/v1/crm/pipelines", owner, map[string]any{"name": "Wholesale",
		"stages": []map[string]any{{"name": "Lead", "probability": 10}, {"name": "Signed", "probability": 100, "is_won": true}}}, 201)
	problem(t, env, "POST", "/v1/crm/pipelines", owner, map[string]any{"name": "wholesale"}, 409, "pipeline_exists")
	problem(t, env, "POST", "/v1/crm/pipelines", owner, map[string]any{"name": "Bad", "stages": []map[string]any{{"name": "Done", "is_won": true}}}, 400, "validation_failed")
	problem(t, env, "DELETE", "/v1/crm/pipelines/"+p.ID.String(), owner, nil, 409, "pipeline_has_open_deals")
	call[any](t, env, "DELETE", "/v1/crm/pipelines/"+wp.ID.String(), owner, nil, 204)
	if l := call[pipelines](t, env, "GET", "/v1/crm/pipelines", owner, nil, 200); len(l.Data) != 1 {
		t.Fatalf("archived pipeline listed: %d", len(l.Data))
	}
	// default_pipeline setting by name
	call[crm.Pipeline](t, env, "POST", "/v1/crm/pipelines", owner, map[string]any{"name": "Corporate"}, 201)
	setSettings(t, env, map[string]any{"default_pipeline": "corporate"})
	nd := call[crm.Deal](t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": c.ID, "title": "Gift hampers"}, 201)
	cp := call[pipelines](t, env, "GET", "/v1/crm/pipelines", owner, nil, 200)
	for _, x := range cp.Data {
		if x.IsDefault && (x.Name != "Corporate" || x.ID != nd.PipelineID) {
			t.Fatalf("default pipeline %s, deal in %s", x.Name, nd.PipelineID)
		}
	}
	// RBAC: viewer can see the board but not move deals
	viewer := env.Token(t, "viewer")
	call[crm.Board](t, env, "GET", "/v1/crm/pipelines/"+p.ID.String()+"/board", viewer, nil, 200)
	problem(t, env, "POST", "/v1/crm/deals/"+nd.ID.String()+"/move", viewer, map[string]any{"stage_id": won.ID}, 403, "permission_denied")
	call[any](t, env, "DELETE", "/v1/crm/deals/"+nd.ID.String(), owner, nil, 204)
	problem(t, env, "POST", "/v1/crm/deals/"+nd.ID.String()+"/move", owner, map[string]any{"stage_id": won.ID}, 422, "deal_archived")
}

func TestActivitiesTasksAndStaleDeals(t *testing.T) {
	env := newEnv(t)
	me := uuid.New()
	tok := env.TokenFor(t, env.Tenant, me, "sales")
	c := createContact(t, env, tok, map[string]any{"name": "Tanvir Ahmed", "phone": "01711500004"})
	d := call[crm.Deal](t, env, "POST", "/v1/crm/deals", tok, map[string]any{"contact_id": c.ID, "title": "Gift hampers", "value_minor": 12000000}, 201)
	if d.OwnerUserID == nil || *d.OwnerUserID != me {
		t.Fatal("deal owner defaults to the caller")
	}
	now := env.Clock.Now()
	overdue := now.Add(-2 * time.Hour)
	later := now.Add(72 * time.Hour)
	note := call[crm.Activity](t, env, "POST", "/v1/crm/activities", tok, map[string]any{"type": "call", "subject": "Discussed budget",
		"deal_id": d.ID}, 201)
	if !note.Done || note.ContactID == nil || *note.ContactID != c.ID || note.UserID == nil || *note.UserID != me {
		t.Fatalf("call %+v", note)
	}
	t1 := call[crm.Activity](t, env, "POST", "/v1/crm/activities", tok, map[string]any{"type": "task", "subject": "Send revised quote",
		"deal_id": d.ID, "due_at": overdue}, 201)
	if t1.Done || !t1.Overdue {
		t.Fatalf("overdue task %+v", t1)
	}
	call[crm.Activity](t, env, "POST", "/v1/crm/activities", tok, map[string]any{"type": "task", "subject": "Courier pickup", "contact_id": c.ID,
		"due_at": later}, 201)
	call[crm.Activity](t, env, "POST", "/v1/crm/activities", tok, map[string]any{"type": "task", "subject": "Someone else's", "contact_id": c.ID,
		"user_id": uuid.New()}, 201)
	call[crm.Activity](t, env, "POST", "/v1/crm/activities", env.Token(t), map[string]any{"type": "task", "subject": "Team queue",
		"contact_id": c.ID, "user_id": nil}, 201)
	problem(t, env, "POST", "/v1/crm/activities", tok, map[string]any{"type": "task", "subject": "x"}, 400, "validation_failed")
	// the custom ActivityInput unmarshaller keeps strict decoding
	problem(t, env, "POST", "/v1/crm/activities", tok, map[string]any{"subject": "x", "contact_id": c.ID, "assignee": me}, 400, "validation_failed")
	other := createContact(t, env, tok, map[string]any{"name": "Other"})
	problem(t, env, "POST", "/v1/crm/activities", tok, map[string]any{"subject": "x", "contact_id": other.ID, "deal_id": d.ID}, 400, "validation_failed")

	mine := func(q string) []crm.Activity {
		t.Helper()
		return call[page[crm.Activity]](t, env, "GET", "/v1/crm/tasks/mine"+q, tok, nil, 200).Data
	}
	// JWTs live 12 h: mint a fresh one after moving the fixed clock forward
	refresh := func() { tok = env.TokenFor(t, env.Tenant, me, "sales") }
	if got := mine(""); len(got) != 2 || got[0].ID != t1.ID {
		t.Fatalf("my open tasks %+v", got)
	}
	if got := mine("?scope=overdue"); len(got) != 1 {
		t.Fatalf("overdue %d", len(got))
	}
	if got := mine("?scope=upcoming"); len(got) != 1 || got[0].Subject != "Courier pickup" {
		t.Fatalf("upcoming %+v", got)
	}
	if got := mine("?include_unassigned=true"); len(got) != 3 {
		t.Fatalf("with team queue %d", len(got))
	}
	if got := mine("?limit=1"); len(got) != 1 {
		t.Fatal("limit")
	}
	problem(t, env, "GET", "/v1/crm/tasks/mine?scope=later", tok, nil, 400, "validation_failed")

	done := call[crm.Activity](t, env, "PATCH", "/v1/crm/activities/"+t1.ID.String(), tok, map[string]any{"done": true}, 200)
	if !done.Done || done.DoneAt == nil || done.Overdue {
		t.Fatalf("done %+v", done)
	}
	if got := mine("?scope=done"); len(got) != 1 {
		t.Fatalf("done scope %d", len(got))
	}
	acts := call[page[crm.Activity]](t, env, "GET", "/v1/crm/activities?deal_id="+d.ID.String(), tok, nil, 200)
	if len(acts.Data) != 2 {
		t.Fatalf("deal activities %d", len(acts.Data))
	}
	tl := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/timeline?limit=3", tok, nil, 200)
	if len(tl.Data) != 3 || tl.NextCursor == nil {
		t.Fatalf("timeline page %+v", tl)
	}
	tl2 := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+c.ID.String()+"/timeline?limit=50&cursor="+*tl.NextCursor, tok, nil, 200)
	if len(tl2.Data) == 0 || slices.ContainsFunc(tl2.Data, func(it crm.TimelineItem) bool { return it.ID == tl.Data[0].ID }) {
		t.Fatalf("timeline page 2 %+v", tl2.Data)
	}
	call[any](t, env, "DELETE", "/v1/crm/activities/"+note.ID.String(), tok, nil, 204)
	problem(t, env, "GET", "/v1/crm/activities/"+note.ID.String(), tok, nil, 404, "not_found")
	// API keys have no "my tasks": see TestMyTasksNeedsAUser (testkit cannot mint API-key principals)

	// stale deal: no touch for stale_deal_days → one follow-up task for the owner
	env.Clock.Advance(13 * 24 * time.Hour)
	env.RunJobs(t)
	refresh()
	if got := mine(""); len(got) != 1 { // only "Courier pickup"
		t.Fatalf("no follow-up before the threshold: %d", len(got))
	}
	env.Clock.Advance(2 * 24 * time.Hour)
	env.RunJobs(t)
	env.RunJobs(t)
	refresh()
	stale := 0
	for _, x := range mine("") {
		if x.DealID != nil && *x.DealID == d.ID {
			stale++
		}
	}
	if stale != 1 {
		t.Fatalf("stale follow-up tasks = %d", stale)
	}
	if g := call[crm.Deal](t, env, "GET", "/v1/crm/deals/"+d.ID.String(), tok, nil, 200); !g.IsStale {
		t.Fatal("deal should be flagged stale")
	}
}

func TestSegmentsCompileAgainstPostgres(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	mk := func(name, district string, tags []string, optIn bool, lifecycle string) crm.Contact {
		return createContact(t, env, owner, map[string]any{"name": name, "tags": tags, "marketing_opt_in": optIn, "lifecycle": lifecycle,
			"addresses": []map[string]any{{"line1": "x", "district": district}}})
	}
	a := mk("Winter VIP Dhaka", "Dhaka", []string{"winter", "vip"}, true, "customer")
	b := mk("Winter Sylhet", "Sylhet", []string{"winter"}, false, "customer")
	mk("Blocked winter", "Dhaka", []string{"winter"}, true, "blocked")
	mk("Lead Dhaka", "dhaka", nil, true, "lead")
	// order facts for LTV / recency
	now := env.Clock.Now()
	publish(t, env, env.Tenant, "sales.order.delivered", now.Add(-120*24*time.Hour), orderEvent(uuid.New(), &a.ID, "SO-1", 2500000,
		map[string]any{"confirmed_at": now.Add(-120 * 24 * time.Hour)}))
	publish(t, env, env.Tenant, "sales.order.delivered", now.Add(-5*24*time.Hour), orderEvent(uuid.New(), &b.ID, "SO-2", 300000,
		map[string]any{"confirmed_at": now.Add(-5 * 24 * time.Hour)}))

	preview := func(rules map[string]any) crm.SegmentPreview {
		t.Helper()
		return call[crm.SegmentPreview](t, env, "POST", "/v1/crm/segments/preview", owner, map[string]any{"rules": rules}, 200)
	}
	cases := []struct {
		rules map[string]any
		want  int
	}{
		{map[string]any{}, 3}, // blocked excluded by default
		{map[string]any{"tags_any": []string{"winter"}}, 2},
		{map[string]any{"tags_any": []string{"winter"}, "opt_in_only": true}, 1},
		{map[string]any{"tags_all": []string{"winter", "vip"}}, 1},
		{map[string]any{"tags_none": []string{"vip"}}, 2},
		{map[string]any{"districts": []string{"DHAKA"}}, 2},
		{map[string]any{"lifecycle": []string{"blocked"}}, 1},
		{map[string]any{"min_ltv_minor": 2000000}, 1},
		{map[string]any{"last_order_before_days": 90, "min_orders": 1}, 1},
		{map[string]any{"last_order_after_days": 30}, 1},
		{map[string]any{"last_order_before": time.Now().AddDate(0, 0, 2).Format("2006-01-02")}, 2},
		{map[string]any{"districts": []string{"Dhaka'); DELETE FROM crm.contacts; --"}}, 0},
		{map[string]any{"tags_any": []string{"x) OR (1=1"}}, 0}, // valid tag "x)-or-(1=1": bound as a parameter
	}
	for i, c := range cases {
		if got := preview(c.rules); got.Count != c.want || len(got.Sample) != c.want {
			t.Errorf("#%d %v → %d (sample %d), want %d", i, c.rules, got.Count, len(got.Sample), c.want)
		}
	}
	var n int
	_ = env.DB.InTenantReadTx(ctx, env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM crm.contacts`).Scan(&n)
	})
	if n != 4 {
		t.Fatalf("injection attempt changed data: %d contacts", n)
	}
	problem(t, env, "POST", "/v1/crm/segments/preview", owner, map[string]any{"rules": map[string]any{"lifecycle": []string{"vip"}}}, 400, "validation_failed")
	// quotes can never be part of a tag: rejected before any SQL is built
	problem(t, env, "POST", "/v1/crm/segments/preview", owner, map[string]any{"rules": map[string]any{"tags_any": []string{"x' OR '1'='1"}}}, 400, "validation_failed")

	seg := call[crm.Segment](t, env, "POST", "/v1/crm/segments", owner, map[string]any{"name": "Winter buyers",
		"rules": map[string]any{"tags_any": []string{"Winter"}}}, 201)
	if seg.Count == nil || *seg.Count != 2 || seg.Rules.TagsAny[0] != "winter" {
		t.Fatalf("segment %+v", seg)
	}
	problem(t, env, "POST", "/v1/crm/segments", owner, map[string]any{"name": "winter BUYERS"}, 409, "segment_exists")
	mem := call[page[crm.Contact]](t, env, "GET", "/v1/crm/segments/"+seg.ID.String()+"/members?limit=1", owner, nil, 200)
	if len(mem.Data) != 1 || mem.NextCursor == nil {
		t.Fatalf("members %+v", mem)
	}
	// the Contacts port's optional segment capabilities (closer: segment broadcast audiences; play: campaign
	// eligibility) answer like the API (UI review 2026-12-01: closer returned segment_unavailable)
	cp, err := ports.Get[contracts.Contacts](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	sm, ok := cp.(interface {
		SegmentMembers(context.Context, uuid.UUID, uuid.UUID, int) ([]uuid.UUID, error)
		InSegment(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (bool, error)
	})
	if !ok {
		t.Fatal("crm's Contacts port lacks SegmentMembers / InSegment")
	}
	ids, err := sm.SegmentMembers(ctx, env.Tenant, seg.ID, 100)
	if err != nil || len(ids) != 2 {
		t.Fatalf("port segment members %v %v", ids, err)
	}
	if in, err := sm.InSegment(ctx, env.Tenant, ids[0], seg.ID); err != nil || !in {
		t.Fatalf("member not in segment: %v %v", in, err)
	}
	if in, _ := sm.InSegment(ctx, env.Tenant, uuid.New(), seg.ID); in {
		t.Fatal("an unknown contact is in the segment")
	}
	seg = call[crm.Segment](t, env, "PATCH", "/v1/crm/segments/"+seg.ID.String(), owner, map[string]any{"rules": map[string]any{
		"tags_any": []string{"winter"}, "districts": []string{"sylhet"}}}, 200)
	if *seg.Count != 1 {
		t.Fatalf("patched count %d", *seg.Count)
	}
	list := call[struct {
		Data []crm.Segment `json:"data"`
	}](t, env, "GET", "/v1/crm/segments", env.Token(t, "viewer"), nil, 200)
	if len(list.Data) != 1 || list.Data[0].Count == nil {
		t.Fatalf("list %+v", list)
	}
	problem(t, env, "POST", "/v1/crm/segments", env.Token(t, "viewer"), map[string]any{"name": "x"}, 403, "permission_denied")
	setFlag(t, env, crm.FlagSegments, false)
	problem(t, env, "GET", "/v1/crm/segments", owner, nil, 403, "feature_disabled")
	setFlag(t, env, crm.FlagSegments, true)
	call[any](t, env, "DELETE", "/v1/crm/segments/"+seg.ID.String(), owner, nil, 204)
	problem(t, env, "GET", "/v1/crm/segments/"+seg.ID.String(), owner, nil, 404, "not_found")
}

func TestSeedIsRichAndIdempotent(t *testing.T) {
	env := newEnv(t)
	mod, _ := env.Deps.Platform.Registry.Get(crm.ModuleID)
	seeder := mod.(module.Seeder)
	counts := func() [6]int {
		var c [6]int
		_ = env.DB.InTenantReadTx(ctx, env.Tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM crm.contacts), (SELECT count(*) FROM crm.deals),
				(SELECT count(*) FROM crm.activities), (SELECT count(*) FROM crm.segments), (SELECT count(*) FROM crm.channel_identities),
				(SELECT count(*) FROM crm.timeline_events)`).Scan(&c[0], &c[1], &c[2], &c[3], &c[4], &c[5])
		})
		return c
	}
	if err := seeder.Seed(ctx, env.Deps, env.Tenant); err != nil {
		t.Fatal(err)
	}
	first := counts()
	if first[0] != 40 || first[1] != 12 || first[2] != 25 || first[3] != 3 || first[4] < 40 {
		t.Fatalf("seed counts %v", first)
	}
	if err := seeder.Seed(ctx, env.Deps, env.Tenant); err != nil {
		t.Fatal(err)
	}
	if again := counts(); again != first {
		t.Fatalf("second seed changed data: %v → %v", first, again)
	}
	owner := env.Token(t)
	segs := call[struct {
		Data []crm.Segment `json:"data"`
	}](t, env, "GET", "/v1/crm/segments", owner, nil, 200)
	for _, s := range segs.Data {
		if s.Count == nil || *s.Count == 0 {
			t.Errorf("segment %q is empty", s.Name)
		}
	}
	// deterministic coordination keys
	port := contactsPort(t, env)
	c, err := port.FindByPhone(ctx, env.Tenant, crm.SeedPhone(1))
	if err != nil || c.Name != "Farhana Akter" || c.ID != uuid.NewSHA1(crm.SeedNamespace, []byte(env.Tenant.String()+":contact:01")) {
		t.Fatalf("seed contact 1 %+v %v", c, err)
	}
	vip := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if vip.Lifecycle != crm.LifecycleCustomer || vip.Stats.DeliveredCount != 8 || vip.Stats.LTVMinor != 3605000 || len(vip.Identities) != 2 {
		t.Fatalf("loyal customer %+v", vip.Stats)
	}
	refuser, _ := port.FindByPhone(ctx, env.Tenant, crm.SeedPhone(10))
	if !slices.Contains(refuser.Tags, crm.TagRiskHigh) || refuser.Lifecycle != "lead" {
		t.Fatalf("refuser %+v", refuser)
	}
	b := call[pipelines](t, env, "GET", "/v1/crm/pipelines", owner, nil, 200)
	board := call[crm.Board](t, env, "GET", "/v1/crm/pipelines/"+b.Data[0].ID.String()+"/board", owner, nil, 200)
	total := 0
	for _, col := range board.Columns {
		total += col.Count
	}
	if total != 12 {
		t.Fatalf("board deals %d", total)
	}
	// stale seeded deal gets its follow-up task from the job
	env.RunJobs(t)
	tasks := call[page[crm.Activity]](t, env, "GET", "/v1/crm/tasks/mine?include_unassigned=true&limit=200", owner, nil, 200)
	if len(tasks.Data) < 10 {
		t.Fatalf("seeded open tasks %d", len(tasks.Data))
	}
	other := testkit.NewTenant(t, env.DB)
	if err := seeder.Seed(ctx, env.Deps, other); err != nil {
		t.Fatalf("seed a second tenant: %v", err)
	}
}
