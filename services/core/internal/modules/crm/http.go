package crm

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes mounts /v1/crm. Every route requires a permission declared in the
// manifest; the tenant always comes from the credential.
func (m *Module) routes(r chi.Router) {
	r.Use(httpx.RequireTenant)
	read := httpx.Require(PermRead)
	contact := httpx.Require(PermContactManage)
	deal := httpx.Require(PermDealManage)
	activity := httpx.Require(PermActivityManage)
	segment := httpx.Require(PermSegmentManage)

	r.With(read).Get("/summary", httpx.H(m.summary))

	// contacts
	r.With(read).Get("/contacts", httpx.H(m.listContacts))
	r.With(contact).Post("/contacts", httpx.H(m.createContact))
	r.With(contact).Post("/contacts/upsert", httpx.H(m.upsertContact))
	r.With(contact).Post("/contacts/merge", httpx.H(m.mergeContacts))
	r.With(read).Get("/contacts/{id}", httpx.H(m.getContact))
	r.With(contact).Patch("/contacts/{id}", httpx.H(m.updateContact))
	r.With(contact).Delete("/contacts/{id}", httpx.H(m.archiveContact))
	r.With(contact).Post("/contacts/{id}/restore", httpx.H(m.restoreContact))
	r.With(contact).Post("/contacts/{id}/erase", httpx.H(m.eraseContact)) // a shopper's erasure request (erase.go)
	r.With(contact).Post("/contacts/{id}/tags", httpx.H(m.tagContact))
	r.With(read).Get("/contacts/{id}/timeline", httpx.H(m.timeline))
	r.With(read).Get("/contacts/{id}/orders", httpx.H(m.contactOrders))
	r.With(read).Get("/contacts/{id}/identities", httpx.H(m.contactIdentities))
	r.With(contact).Post("/contacts/{id}/identities", httpx.H(m.linkIdentity))
	r.With(contact).Delete("/contacts/{id}/identities/{identity_id}", httpx.H(m.unlinkIdentity))
	r.With(read).Get("/identities", httpx.H(m.findIdentity))
	r.With(read).Get("/tags", httpx.H(m.tags))

	// pipelines and stages
	r.With(read).Get("/pipelines", httpx.H(m.listPipelines))
	r.With(deal).Post("/pipelines", httpx.H(m.createPipeline))
	r.With(read).Get("/pipelines/{id}", httpx.H(m.getPipeline))
	r.With(deal).Patch("/pipelines/{id}", httpx.H(m.updatePipeline))
	r.With(deal).Delete("/pipelines/{id}", httpx.H(m.archivePipeline))
	r.With(read).Get("/pipelines/{id}/board", httpx.H(m.board))
	r.With(deal).Post("/pipelines/{id}/stages", httpx.H(m.addStage))
	r.With(deal).Put("/pipelines/{id}/stages/order", httpx.H(m.reorderStages))
	r.With(deal).Patch("/stages/{id}", httpx.H(m.updateStage))
	r.With(deal).Delete("/stages/{id}", httpx.H(m.deleteStage))

	// deals
	r.With(read).Get("/deals", httpx.H(m.listDeals))
	r.With(deal).Post("/deals", httpx.H(m.createDeal))
	r.With(read).Get("/deals/{id}", httpx.H(m.getDeal))
	r.With(deal).Patch("/deals/{id}", httpx.H(m.updateDeal))
	r.With(deal).Post("/deals/{id}/move", httpx.H(m.moveDeal))
	r.With(deal).Delete("/deals/{id}", httpx.H(m.archiveDeal))

	// activities and tasks
	r.With(read).Get("/activities", httpx.H(m.listActivities))
	r.With(activity).Post("/activities", httpx.H(m.createActivity))
	r.With(read).Get("/activities/{id}", httpx.H(m.getActivity))
	r.With(activity).Patch("/activities/{id}", httpx.H(m.updateActivity))
	r.With(activity).Delete("/activities/{id}", httpx.H(m.deleteActivity))
	r.With(read).Get("/tasks/mine", httpx.H(m.myTasks))

	// segments
	r.With(read).Get("/segments", httpx.H(m.listSegments))
	r.With(segment).Post("/segments", httpx.H(m.createSegment))
	r.With(read).Post("/segments/preview", httpx.H(m.previewSegment))
	r.With(read).Get("/segments/{id}", httpx.H(m.getSegment))
	r.With(segment).Patch("/segments/{id}", httpx.H(m.updateSegment))
	r.With(segment).Delete("/segments/{id}", httpx.H(m.deleteSegment))
	r.With(read).Get("/segments/{id}/members", httpx.H(m.segmentMembers))
}

// --- helpers -------------------------------------------------------------------------

// callerUser returns the caller's user id (nil for API keys).
func callerUser(r *http.Request) *uuid.UUID {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok || p.UserID == uuid.Nil {
		return nil
	}
	id := p.UserID
	return &id
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func pathID(r *http.Request) (uuid.UUID, error) { return httpx.URLParamUUID(r, "id") }

// --- summary -------------------------------------------------------------------------

func (m *Module) summary(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	out, err := m.svc.Summary(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// --- contacts ------------------------------------------------------------------------

func (m *Module) listContacts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after contactCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	owner, err := httpx.QueryUUID(r, "owner_id")
	if err != nil {
		return err
	}
	inclArch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	f := contactFilter{Q: q.Get("q"), Tags: splitList(q.Get("tags")), Lifecycle: Lifecycle(q.Get("lifecycle")), Kind: Kind(q.Get("kind")),
		OwnerID: owner, Channel: strings.TrimSpace(q.Get("channel")), IncludeArchived: inclArch}
	var ap *contactCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.ListContacts(r.Context(), tid, f, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(c Contact) any { return contactCursor{CreatedAt: c.CreatedAt, ID: c.ID} }))
}

func (m *Module) createContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ContactInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.CreateContact(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, c)
}

// upsertContact is UpsertByPhone over HTTP (imports, integrations).
func (m *Module) upsertContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in contracts.UpsertContactInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Source != "" && !in.Source.Valid() {
		return apperr.Invalid("invalid contact", apperr.Field("source", "invalid", "unknown channel"))
	}
	c, err := m.svc.upsertByPhone(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) getContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	c, err := m.svc.GetContact(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) updateContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in ContactPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.UpdateContact(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) archiveContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := m.svc.ArchiveContact(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) restoreContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	c, err := m.svc.RestoreContact(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) tagContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.UpdateTags(r.Context(), tid, id, in.Add, in.Remove, true)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) mergeContacts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		PrimaryID    uuid.UUID   `json:"primary_id"`
		DuplicateIDs []uuid.UUID `json:"duplicate_ids"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.PrimaryID == uuid.Nil {
		return apperr.Invalid("invalid merge", apperr.Field("primary_id", "required", "primary_id is required"))
	}
	res, err := m.svc.Merge(r.Context(), tid, in.PrimaryID, in.DuplicateIDs, "manual")
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) timeline(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after timelineCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var ap *timelineCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.Timeline(r.Context(), tid, id, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(it TimelineItem) any { return timelineCursor{At: it.At, ID: it.ID} }))
}

func (m *Module) contactOrders(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	rows, err := m.svc.ContactOrders(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": rows})
}

func (m *Module) contactIdentities(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	c, err := m.svc.GetContact(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": c.Identities})
}

func (m *Module) linkIdentity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Channel    contracts.Channel `json:"channel"`
		ExternalID string            `json:"external_id"`
		AccountID  string            `json:"account_id"`
		Move       bool              `json:"move"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	x, err := m.svc.LinkIdentity(r.Context(), tid, id, in.Channel, in.ExternalID, in.AccountID, in.Move)
	if err != nil {
		return err
	}
	return httpx.Created(w, x)
}

func (m *Module) unlinkIdentity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	xid, err := httpx.URLParamUUID(r, "identity_id")
	if err != nil {
		return err
	}
	if err := m.svc.UnlinkIdentity(r.Context(), tid, id, xid); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) findIdentity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	ch, ext, err := identityQuery(r.URL.Query().Get("channel"), r.URL.Query().Get("external_id"))
	if err != nil {
		return err
	}
	x, err := m.svc.FindIdentity(r.Context(), tid, ch, ext)
	if err != nil {
		return err
	}
	return httpx.OK(w, x)
}

func (m *Module) tags(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 100)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 500 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "between 1 and 500"))
	}
	rows, err := m.svc.Tags(r.Context(), tid, limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": rows})
}

// --- pipelines -----------------------------------------------------------------------

func (m *Module) listPipelines(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	incl, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	ps, err := m.svc.ListPipelines(r.Context(), tid, incl)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": ps})
}

func (m *Module) createPipeline(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PipelineInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.CreatePipeline(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

func (m *Module) getPipeline(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.GetPipeline(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) updatePipeline(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in PipelinePatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.UpdatePipeline(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) archivePipeline(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := m.svc.ArchivePipeline(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) board(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	per, err := httpx.QueryInt(r, "per_stage", 50)
	if err != nil {
		return err
	}
	b, err := m.svc.Board(r.Context(), tid, id, per)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) addStage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		StageInput
		Position *int `json:"position"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	st, err := m.svc.AddStage(r.Context(), tid, id, in.StageInput, in.Position)
	if err != nil {
		return err
	}
	return httpx.Created(w, st)
}

func (m *Module) reorderStages(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		StageIDs []uuid.UUID `json:"stage_ids"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.ReorderStages(r.Context(), tid, id, in.StageIDs)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) updateStage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in StagePatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	st, err := m.svc.UpdateStage(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) deleteStage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	moveTo, err := httpx.QueryUUID(r, "move_to")
	if err != nil {
		return err
	}
	if err := m.svc.DeleteStage(r.Context(), tid, id, moveTo); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// --- deals ---------------------------------------------------------------------------

func (m *Module) listDeals(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after dealCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var f dealFilter
	for name, dst := range map[string]**uuid.UUID{"pipeline_id": &f.PipelineID, "stage_id": &f.StageID, "contact_id": &f.ContactID, "owner_id": &f.OwnerID} {
		v, err := httpx.QueryUUID(r, name)
		if err != nil {
			return err
		}
		*dst = v
	}
	f.Status = DealStatus(strings.TrimSpace(r.URL.Query().Get("status")))
	if f.Status != "" && !f.Status.Valid() {
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "open, won or lost"))
	}
	f.Q = r.URL.Query().Get("q")
	if f.IncludeArchived, err = httpx.QueryBool(r, "include_archived", false); err != nil {
		return err
	}
	var ap *dealCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.ListDeals(r.Context(), tid, f, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(d Deal) any { return dealCursor{CreatedAt: d.CreatedAt, ID: d.ID} }))
}

func (m *Module) createDeal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in DealInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.OwnerUserID == nil {
		in.OwnerUserID = callerUser(r)
	}
	d, err := m.svc.CreateDeal(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, d)
}

func (m *Module) getDeal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	d, err := m.svc.GetDeal(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

func (m *Module) updateDeal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in DealPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	d, err := m.svc.UpdateDeal(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

func (m *Module) moveDeal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in MoveInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.StageID == uuid.Nil {
		return apperr.Invalid("invalid move", apperr.Field("stage_id", "required", "stage_id is required"))
	}
	d, err := m.svc.MoveDeal(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

func (m *Module) archiveDeal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := m.svc.ArchiveDeal(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// --- activities ----------------------------------------------------------------------

func (m *Module) listActivities(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after activityCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var f activityFilter
	for name, dst := range map[string]**uuid.UUID{"contact_id": &f.ContactID, "deal_id": &f.DealID, "user_id": &f.UserID} {
		v, err := httpx.QueryUUID(r, name)
		if err != nil {
			return err
		}
		*dst = v
	}
	if t := strings.TrimSpace(r.URL.Query().Get("type")); t != "" {
		f.Type = ActivityType(t)
		if !f.Type.Valid() {
			return apperr.Invalid("invalid filter", apperr.Field("type", "invalid", "call, note, task, meeting or message"))
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("open")); v != "" {
		b, err := httpx.QueryBool(r, "open", false)
		if err != nil {
			return err
		}
		f.Open = &b
	}
	var ap *activityCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.ListActivities(r.Context(), tid, f, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Activity) any { return activityCursor{CreatedAt: x.CreatedAt, ID: x.ID} }))
}

func (m *Module) createActivity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ActivityInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	x, err := m.svc.CreateActivity(r.Context(), tid, in, callerUser(r))
	if err != nil {
		return err
	}
	return httpx.Created(w, x)
}

func (m *Module) getActivity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	x, err := m.svc.GetActivity(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, x)
}

func (m *Module) updateActivity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in ActivityPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	x, err := m.svc.UpdateActivity(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, x)
}

func (m *Module) deleteActivity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteActivity(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) myTasks(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	user := callerUser(r)
	if user == nil {
		return apperr.Forbidden("user_required", "my tasks needs a signed-in user (API keys have no tasks)")
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after taskCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	scope := TaskScope(strings.TrimSpace(r.URL.Query().Get("scope")))
	if scope == "" {
		scope = TasksOpen
	}
	if !scope.Valid() {
		return apperr.Invalid("invalid scope", apperr.Field("scope", "invalid", "open, overdue, today, upcoming, done or all"))
	}
	unassigned, err := httpx.QueryBool(r, "include_unassigned", false)
	if err != nil {
		return err
	}
	var ap *taskCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.MyTasks(r.Context(), tid, *user, scope, unassigned, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Activity) any { return taskCursor{DueAt: x.DueAt, ID: x.ID} }))
}

// --- segments ------------------------------------------------------------------------

func (m *Module) listSegments(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	counts, err := httpx.QueryBool(r, "counts", true)
	if err != nil {
		return err
	}
	rows, err := m.svc.ListSegments(r.Context(), tid, counts)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": rows})
}

func (m *Module) createSegment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in SegmentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.CreateSegment(r.Context(), tid, in, callerUser(r))
	if err != nil {
		return err
	}
	return httpx.Created(w, s)
}

func (m *Module) previewSegment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		Rules SegmentRules `json:"rules"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.PreviewSegment(r.Context(), tid, in.Rules)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) getSegment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	s, err := m.svc.GetSegment(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, s)
}

func (m *Module) updateSegment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in SegmentPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.UpdateSegment(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, s)
}

func (m *Module) deleteSegment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteSegment(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) segmentMembers(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after contactCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var ap *contactCursor
	if has {
		ap = &after
	}
	rows, err := m.svc.SegmentMembers(r.Context(), tid, id, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(c Contact) any { return contactCursor{CreatedAt: c.CreatedAt, ID: c.ID} }))
}
