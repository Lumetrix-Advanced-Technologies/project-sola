package ops_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeDesk is the notify module's feedback desk as ops sees it (contracts.FeedbackDesk).
type fakeDesk struct {
	items  map[uuid.UUID]contracts.FeedbackItem
	query  contracts.FeedbackQuery
	triage contracts.FeedbackTriage
}

func (f *fakeDesk) ListFeedback(_ context.Context, q contracts.FeedbackQuery) (contracts.FeedbackPage, error) {
	f.query = q
	var out []contracts.FeedbackItem
	for _, it := range f.items {
		out = append(out, it)
	}
	return contracts.FeedbackPage{Data: out}, nil
}

func (f *fakeDesk) GetFeedback(_ context.Context, id uuid.UUID) (contracts.FeedbackItem, error) {
	it, ok := f.items[id]
	if !ok {
		return it, apperr.NotFound("feedback", id)
	}
	return it, nil
}

func (f *fakeDesk) TriageFeedback(_ context.Context, id uuid.UUID, t contracts.FeedbackTriage) (contracts.FeedbackItem, error) {
	f.triage = t
	it := f.items[id]
	if t.Status != nil {
		it.Status = *t.Status
	}
	return it, nil
}

func (f *fakeDesk) FeedbackScreenshot(_ context.Context, id uuid.UUID) (contracts.FeedbackScreenshot, error) {
	if !f.items[id].HasScreenshot {
		return contracts.FeedbackScreenshot{}, apperr.NotFound("screenshot", id)
	}
	return contracts.FeedbackScreenshot{ContentType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nfake")}, nil
}

// Phase-1 review gap (2026-12-07): ops had no feedback API; triage ran through generic actions and screenshots could
// not be seen. Reads are audited per workspace with the access reason; triage needs ops.incident.manage.
func TestOpsFeedbackDesk(t *testing.T) {
	h := newHarness(t)
	tid := testkit.NewTenant(t, h.DB)
	asProblem(t, h.do(t, "GET", "/ops/v1/feedback", h.admin, nil, http.StatusServiceUnavailable))
	id := uuid.New()
	desk := &fakeDesk{items: map[uuid.UUID]contracts.FeedbackItem{id: {ID: id, TenantID: &tid, Kind: "bug", Severity: "high",
		Text: "the checkout button does nothing", Status: "new", HasScreenshot: true}}}
	ports.Replace[contracts.FeedbackDesk](h.Deps.Ports, contracts.FeedbackDesk(desk))

	page := decode[contracts.FeedbackPage](t, h.do(t, "GET", "/ops/v1/feedback?status=new,triaged&severity=high&tenant_id="+tid.String()+"&limit=20&reason=daily+sort",
		h.admin, nil, http.StatusOK))
	if len(page.Data) != 1 || len(desk.query.Status) != 2 || desk.query.Severity != "high" || desk.query.TenantID == nil || desk.query.Limit != 20 {
		t.Fatalf("list %+v %+v", page, desk.query)
	}
	h.do(t, "GET", "/ops/v1/feedback?limit=500", h.admin, nil, http.StatusBadRequest)
	h.do(t, "GET", "/ops/v1/feedback?tenant_id=nope", h.admin, nil, http.StatusBadRequest)
	// Review 2026-12-11 (S4): the list returns every report in full (text, submitter name and email, page, user
	// agent), so it is a read of each listed workspace's data like the single report: one audited view per workspace
	// in the page, with the operator's access reason. It was not audited at all, so the per-report audit was moot.
	viewed := func() (list, item []audit.Record) {
		for _, r := range h.auditRows(t, "ops.tenant_data.viewed") {
			switch {
			case r.Resource == "notify.feedback" && r.ResourceID == "":
				list = append(list, r)
			case r.Resource == "notify.feedback":
				item = append(item, r)
			}
		}
		return list, item
	}
	if list, _ := viewed(); len(list) != 1 || list[0].TenantID == nil || *list[0].TenantID != tid || !strings.Contains(string(list[0].After), "daily sort") {
		t.Fatalf("the list of a workspace's reports was not audited as a view of it: %+v", list)
	}
	// a page spanning workspaces audits each of them once (the ops team's own reports belong to no workspace)
	other, opsOwn := testkit.NewTenant(t, h.DB), uuid.New()
	desk.items[uuid.New()] = contracts.FeedbackItem{TenantID: &other, Kind: "idea", Severity: "low", Text: "dark mode", Status: "new"}
	desk.items[uuid.New()] = contracts.FeedbackItem{TenantID: &other, Kind: "bug", Severity: "normal", Text: "typo", Status: "new"}
	desk.items[opsOwn] = contracts.FeedbackItem{ID: opsOwn, Kind: "bug", Severity: "low", Text: "ops typo", Status: "new"}
	if page := decode[contracts.FeedbackPage](t, h.do(t, "GET", "/ops/v1/feedback", h.admin, nil, http.StatusOK)); len(page.Data) != 4 {
		t.Fatalf("list %+v", page)
	}
	list, _ := viewed()
	per := map[uuid.UUID]int{}
	for _, r := range list {
		if r.TenantID == nil {
			t.Fatalf("a view audited without a workspace %+v", r)
		}
		per[*r.TenantID]++
	}
	if len(list) != 2 || per[tid] != 1 || per[other] != 1 { // tid's second view falls in the read-audit window
		t.Fatalf("list audit per workspace %v", per)
	}
	it := decode[contracts.FeedbackItem](t, h.do(t, "GET", "/ops/v1/feedback/"+id.String()+"?reason=BUG+triage", h.admin, nil, http.StatusOK))
	if it.Text != "the checkout button does nothing" {
		t.Fatalf("item %+v", it)
	}
	_, rows := viewed()
	if len(rows) != 1 || rows[0].TenantID == nil || *rows[0].TenantID != tid || rows[0].ResourceID != id.String() ||
		!strings.Contains(string(rows[0].After), "BUG triage") {
		t.Fatalf("view audit %+v", rows)
	}
	h.do(t, "GET", "/ops/v1/feedback/"+uuid.NewString(), h.admin, nil, http.StatusNotFound)
	rec := h.do(t, "GET", "/ops/v1/feedback/"+id.String()+"/screenshot", h.admin, nil, http.StatusOK)
	if rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("screenshot headers %v", rec.Header())
	}
	out := decode[contracts.FeedbackItem](t, h.do(t, "PATCH", "/ops/v1/feedback/"+id.String(), h.admin,
		map[string]any{"status": "triaged", "bug_ref": "BUG-0700", "notify_submitter": true}, http.StatusOK))
	if out.Status != "triaged" || desk.triage.BugRef == nil || *desk.triage.BugRef != "BUG-0700" || !desk.triage.NotifySubmitter {
		t.Fatalf("triage %+v %+v", out, desk.triage)
	}
	// a workspace member never reaches the desk
	h.do(t, "GET", "/ops/v1/feedback", "", nil, http.StatusUnauthorized)
}
