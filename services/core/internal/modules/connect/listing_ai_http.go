package connect

import (
	"net/http"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// --- HTTP -----------------------------------------------------------------------------------------------------------------

func (m *Module) listListingDrafts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	cid, err := httpx.QueryUUID(r, "connection_id")
	if err != nil {
		return err
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "", draftDraft, draftApproved, draftPublished, draftRejected, draftSuperseded:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "draft, approved, published, rejected or superseded"))
	}
	v, err := m.svc.ListDrafts(r.Context(), tid, pid, cid, status)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v, "enabled": m.d.Flags.Enabled(r.Context(), tid, FlagListingAI)})
}

func (m *Module) generateListingDrafts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in GenerateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	actor := audit.ActorFrom(r.Context()).String()
	if generateAsJob(len(uniqueIDs(in.ProductIDs)), in.Async, m.svc.writerUsesLLM(r.Context())) { // listing_jobs.go
		job, err := m.svc.StartListingJob(r.Context(), tid, in, actor)
		if err != nil {
			return err
		}
		return httpx.JSON(w, http.StatusAccepted, map[string]any{"data": []ListingDraft{}, "job": job})
	}
	v, err := m.svc.GenerateDrafts(r.Context(), tid, in, actor)
	if err != nil {
		return err
	}
	return httpx.Created(w, map[string]any{"data": v})
}

func (m *Module) getListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.GetDraft(r.Context(), tid, id)
	return httpx.Reply(w, v, err)
}

func (m *Module) patchListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in DraftPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.EditDraft(r.Context(), tid, id, in, audit.ActorFrom(r.Context()).String(), signedInPerson(r.Context()))
	return httpx.Reply(w, v, err)
}

func (m *Module) setDraftStatus(to string) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := tenant(r)
		if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		v, err := m.svc.SetDraftStatus(r.Context(), tid, id, to, audit.ActorFrom(r.Context()).String())
		return httpx.Reply(w, v, err)
	}
}

func (m *Module) approveListingDraft(w http.ResponseWriter, r *http.Request) error {
	return m.setDraftStatus(draftApproved)(w, r)
}

func (m *Module) rejectListingDraft(w http.ResponseWriter, r *http.Request) error {
	return m.setDraftStatus(draftRejected)(w, r)
}

func (m *Module) publishListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.PublishDraft(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	return httpx.Reply(w, v, err)
}
