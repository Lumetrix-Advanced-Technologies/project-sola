package ops_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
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

	page := decode[contracts.FeedbackPage](t, h.do(t, "GET", "/ops/v1/feedback?status=new,triaged&severity=high&tenant_id="+tid.String()+"&limit=20",
		h.admin, nil, http.StatusOK))
	if len(page.Data) != 1 || len(desk.query.Status) != 2 || desk.query.Severity != "high" || desk.query.TenantID == nil || desk.query.Limit != 20 {
		t.Fatalf("list %+v %+v", page, desk.query)
	}
	h.do(t, "GET", "/ops/v1/feedback?limit=500", h.admin, nil, http.StatusBadRequest)
	h.do(t, "GET", "/ops/v1/feedback?tenant_id=nope", h.admin, nil, http.StatusBadRequest)
	if len(h.auditRows(t, "ops.tenant_data.viewed")) != 0 {
		t.Fatal("the list is not a workspace read")
	}
	it := decode[contracts.FeedbackItem](t, h.do(t, "GET", "/ops/v1/feedback/"+id.String()+"?reason=BUG+triage", h.admin, nil, http.StatusOK))
	if it.Text != "the checkout button does nothing" {
		t.Fatalf("item %+v", it)
	}
	rows := h.auditRows(t, "ops.tenant_data.viewed")
	if len(rows) != 1 || rows[0].TenantID == nil || *rows[0].TenantID != tid || !strings.Contains(string(rows[0].After), "BUG triage") {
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
