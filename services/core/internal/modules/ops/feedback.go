package ops

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The ops feedback desk (A-19 in-app feedback; phase-1 review gap, 2026-12-07: triage worked only through the generic
// notify.feedback_* actions and screenshots could not be viewed). Reports come from every workspace through the
// notify module's contracts.FeedbackDesk port; reading them is support work (ops.incident.read), triaging them
// (status, assignee, BUG-NNNN reference, note, telling the submitter) is ops.incident.manage. Listing reports,
// opening one or its screenshot is audited as a view of that workspace's data with the operator's access reason
// (?reason= or X-Ops-Reason), like every other tenant read: the list once per workspace in the page (its rows are
// the full reports), a report or screenshot per item (review 2026-12-11).
//
//	GET   /ops/v1/feedback?status=new,triaged&severity=&tenant_id=&limit=&cursor=
//	GET   /ops/v1/feedback/{fid}
//	PATCH /ops/v1/feedback/{fid}           {status?, assignee?, bug_ref?, note?, notify_submitter?}
//	GET   /ops/v1/feedback/{fid}/screenshot (the image; sandboxed, never sniffed)
func (m *Module) feedbackRoutes(r chi.Router) {
	h, req := httpx.H, httpx.Require
	r.With(req(PermIncidentRead)).Get("/feedback", h(m.listFeedback))
	r.With(req(PermIncidentRead)).Get("/feedback/{fid}", h(m.getFeedback))
	r.With(req(PermIncidentManage)).Patch("/feedback/{fid}", h(m.triageFeedback))
	r.With(req(PermIncidentRead)).Get("/feedback/{fid}/screenshot", h(m.feedbackScreenshot))
}

func (m *Module) feedbackDesk() (contracts.FeedbackDesk, error) {
	d, err := ports.Get[contracts.FeedbackDesk](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("notify_unavailable", "the feedback desk (notify module) is not available")
	}
	return d, nil
}

func (m *Module) listFeedback(w http.ResponseWriter, r *http.Request) error {
	d, err := m.feedbackDesk()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	in := contracts.FeedbackQuery{Severity: q.Get("severity"), Cursor: q.Get("cursor")}
	for _, s := range strings.Split(q.Get("status"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			in.Status = append(in.Status, s)
		}
	}
	if v := q.Get("tenant_id"); v != "" {
		tid, err := uuid.Parse(v)
		if err != nil {
			return apperr.Invalid("bad tenant_id", apperr.Field("tenant_id", "invalid", "a workspace id"))
		}
		in.TenantID = &tid
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return apperr.Invalid("bad limit", apperr.Field("limit", "out_of_range", "1-200"))
		}
		in.Limit = n
	}
	page, err := d.ListFeedback(r.Context(), in)
	if err != nil {
		return err
	}
	if page.Data == nil {
		page.Data = []contracts.FeedbackItem{}
	}
	if err := m.auditFeedbackPage(r, page.Data); err != nil {
		return err
	}
	return httpx.OK(w, page)
}

// auditFeedbackPage records the list as a view of every workspace whose reports it carries (review 2026-12-11, S4):
// the rows are the reports in full (text, submitter name and email, page, user agent), so a page is a read of each
// of those workspaces' data like the single report, with the operator's access reason. One entry per workspace and
// page (resource "notify.feedback" without an id), deduplicated in the read-audit window like every other ops read;
// the ops team's own reports (no workspace) are platform data. Nothing is served when an entry cannot be written.
func (m *Module) auditFeedbackPage(r *http.Request, items []contracts.FeedbackItem) error {
	seen := map[uuid.UUID]bool{}
	reason := readReason(r)
	for _, it := range items {
		if it.TenantID == nil || seen[*it.TenantID] {
			continue
		}
		seen[*it.TenantID] = true
		if err := m.svc.viewedTenantData(r.Context(), *it.TenantID, "notify.feedback", "", reason); err != nil {
			return err
		}
	}
	return nil
}

// feedbackItem loads one report and audits the view (its workspace, with the access reason).
func (m *Module) feedbackItem(r *http.Request, d contracts.FeedbackDesk, resource string) (contracts.FeedbackItem, error) {
	id, err := httpx.URLParamUUID(r, "fid")
	if err != nil {
		return contracts.FeedbackItem{}, err
	}
	it, err := d.GetFeedback(r.Context(), id)
	if err != nil {
		return contracts.FeedbackItem{}, err
	}
	if it.TenantID != nil {
		if err := m.svc.viewedTenantData(r.Context(), *it.TenantID, resource, id.String(), readReason(r)); err != nil {
			return contracts.FeedbackItem{}, err
		}
	}
	return it, nil
}

func (m *Module) getFeedback(w http.ResponseWriter, r *http.Request) error {
	d, err := m.feedbackDesk()
	if err != nil {
		return err
	}
	it, err := m.feedbackItem(r, d, "notify.feedback")
	if err != nil {
		return err
	}
	return httpx.OK(w, it)
}

func (m *Module) triageFeedback(w http.ResponseWriter, r *http.Request) error {
	d, err := m.feedbackDesk()
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "fid")
	if err != nil {
		return err
	}
	var in contracts.FeedbackTriage
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	it, err := d.TriageFeedback(r.Context(), id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, it)
}

func (m *Module) feedbackScreenshot(w http.ResponseWriter, r *http.Request) error {
	d, err := m.feedbackDesk()
	if err != nil {
		return err
	}
	it, err := m.feedbackItem(r, d, "notify.feedback_screenshot")
	if err != nil {
		return err
	}
	shot, err := d.FeedbackScreenshot(r.Context(), it.ID)
	if err != nil {
		return err
	}
	switch shot.ContentType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return apperr.NotFound("screenshot", it.ID)
	}
	h := w.Header()
	h.Set("Content-Type", shot.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Disposition", `inline; filename="feedback-`+it.ID.String()+`"`)
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(shot.Data)
	return err
}
