package ops_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// fakePrivacy is identity's privacy requests as ops sees them (contracts.PrivacyOps).
type fakePrivacy struct {
	closures  []contracts.WorkspaceClosureView
	exports   []contracts.WorkspaceExportView
	query     contracts.ClosureQuery
	limit     int
	cancelled struct {
		id         uuid.UUID
		by, reason string
	}
}

func (f *fakePrivacy) ListWorkspaceClosures(_ context.Context, q contracts.ClosureQuery) ([]contracts.WorkspaceClosureView, error) {
	f.query = q
	return f.closures, nil
}
func (f *fakePrivacy) ListWorkspaceExports(_ context.Context, limit int) ([]contracts.WorkspaceExportView, error) {
	f.limit = limit
	return f.exports, nil
}
func (f *fakePrivacy) CancelWorkspaceClosure(_ context.Context, id uuid.UUID, by, reason string) (contracts.WorkspaceClosureView, error) {
	for i, c := range f.closures {
		if c.WorkspaceID != id {
			continue
		}
		if c.Status != contracts.ClosureScheduled && c.Status != contracts.ClosurePendingConfirmation {
			return c, apperr.Conflict("closure_not_cancellable", "started")
		}
		f.cancelled.id, f.cancelled.by, f.cancelled.reason = id, by, reason
		f.closures[i].Status, f.closures[i].CancelledBy, f.closures[i].CancelReason = contracts.ClosureCancelled, "operator:"+by, reason
		return f.closures[i], nil
	}
	return contracts.WorkspaceClosureView{}, apperr.NotFound("closure", id)
}

// The ops Privacy page (E7): closures and exports from identity's port, filters passed through, a cancel that names
// the operator and the ticket, and the refusals identity gives.
func TestOpsPrivacyRequests(t *testing.T) {
	h := newHarness(t)
	h.do(t, "GET", "/ops/v1/privacy/closures", h.admin, nil, http.StatusServiceUnavailable)
	scheduled, done := uuid.New(), uuid.New()
	when := time.Date(2027, 1, 22, 9, 0, 0, 0, time.UTC)
	fake := &fakePrivacy{
		closures: []contracts.WorkspaceClosureView{
			{WorkspaceID: scheduled, Slug: "shop-a", Status: contracts.ClosureScheduled, ScheduledFor: &when, Kept: []string{}},
			{WorkspaceID: done, Slug: "shop-b", Status: contracts.ClosureDone, RowsDeleted: 1200, Kept: []string{"billing.invoices"}},
		},
		exports: []contracts.WorkspaceExportView{{ID: uuid.New(), WorkspaceID: scheduled, Status: contracts.ExportReady, SizeBytes: 2048, Modules: []string{"identity"}}},
	}
	ports.Replace[contracts.PrivacyOps](h.Deps.Ports, contracts.PrivacyOps(fake))

	list := decode[struct {
		Data []contracts.WorkspaceClosureView `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/privacy/closures?status=scheduled,purging&limit=20", h.admin, nil, http.StatusOK))
	if len(list.Data) != 2 || len(fake.query.Status) != 2 || fake.query.Status[1] != "purging" || fake.query.Limit != 20 {
		t.Fatalf("closures %+v query %+v", list, fake.query)
	}
	h.do(t, "GET", "/ops/v1/privacy/closures?limit=0", h.admin, nil, http.StatusBadRequest)
	exports := decode[struct {
		Data []contracts.WorkspaceExportView `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/privacy/exports?limit=5", h.admin, nil, http.StatusOK))
	if len(exports.Data) != 1 || fake.limit != 5 || exports.Data[0].Status != "ready" {
		t.Fatalf("exports %+v limit %d", exports, fake.limit)
	}

	// the cancel: a reason is required, the operator is named, identity's refusals pass through
	h.do(t, "POST", "/ops/v1/privacy/closures/"+scheduled.String()+"/cancel", h.admin, map[string]any{"reason": "  "}, http.StatusBadRequest)
	h.do(t, "POST", "/ops/v1/privacy/closures/not-a-uuid/cancel", h.admin, map[string]any{"reason": "PRIV-9"}, http.StatusBadRequest)
	out := decode[contracts.WorkspaceClosureView](t, h.do(t, "POST", "/ops/v1/privacy/closures/"+scheduled.String()+"/cancel", h.admin,
		map[string]any{"reason": "PRIV-9: the owner wrote to privacy@"}, http.StatusOK))
	// the fake identity gives the operator no email: the id names them
	if out.Status != "cancelled" || fake.cancelled.id != scheduled || fake.cancelled.by != h.adminID.String() || fake.cancelled.reason != "PRIV-9: the owner wrote to privacy@" {
		t.Fatalf("cancel %+v %+v", out, fake.cancelled)
	}
	rec := h.do(t, "POST", "/ops/v1/privacy/closures/"+done.String()+"/cancel", h.admin, map[string]any{"reason": "PRIV-10"}, http.StatusConflict)
	if asProblem(t, rec).Code != "closure_not_cancellable" {
		t.Fatalf("code %s", asProblem(t, rec).Code)
	}
	h.do(t, "POST", "/ops/v1/privacy/closures/"+uuid.New().String()+"/cancel", h.admin, map[string]any{"reason": "PRIV-11"}, http.StatusNotFound)
	// a tenant owner is not an operator
	h.do(t, "GET", "/ops/v1/privacy/closures", h.Token(t, "owner"), nil, http.StatusForbidden)
}
