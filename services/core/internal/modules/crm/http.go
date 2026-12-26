package crm

import (
	"context"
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

func contactCursorOf(c Contact) contactCursor { return contactCursor{CreatedAt: c.CreatedAt, ID: c.ID} }

func activityCursorOf(x Activity) activityCursor {
	return activityCursor{CreatedAt: x.CreatedAt, ID: x.ID}
}

// --- summary -------------------------------------------------------------------------

func (m *Module) summary(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.Summary)
}

// --- contacts ------------------------------------------------------------------------

func (m *Module) listContacts(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *contactCursor, n int) ([]Contact, error) {
		q := r.URL.Query()
		owner, err := httpx.QueryUUID(r, "owner_id")
		if err != nil {
			return nil, err
		}
		inclArch, err := httpx.QueryBool(r, "include_archived", false)
		if err != nil {
			return nil, err
		}
		f := contactFilter{Q: q.Get("q"), Tags: splitList(q.Get("tags")), Lifecycle: Lifecycle(q.Get("lifecycle")), Kind: Kind(q.Get("kind")),
			OwnerID: owner, Channel: strings.TrimSpace(q.Get("channel")), IncludeArchived: inclArch}
		return m.svc.ListContacts(ctx, tid, f, after, n)
	}, contactCursorOf)
}

func (m *Module) createContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateContact)
}

// upsertContact is UpsertByPhone over HTTP (imports, integrations).
func (m *Module) upsertContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusOK, func(ctx context.Context, tid uuid.UUID, in contracts.UpsertContactInput) (Contact, error) {
		if in.Source != "" && !in.Source.Valid() {
			return Contact{}, apperr.Invalid("invalid contact", apperr.Field("source", "invalid", "unknown channel"))
		}
		return m.svc.upsertByPhone(ctx, tid, in)
	})
}

func (m *Module) getContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetContact)
}

func (m *Module) updateContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateContact)
}

func (m *Module) archiveContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.ArchiveContact)
}

func (m *Module) restoreContact(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.RestoreContact)
}

func (m *Module) tagContact(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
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
	return httpx.Reply(w, c, err)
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
	return httpx.Reply(w, res, err)
}

func (m *Module) timeline(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	limit, after, err := httpx.PageAfter[timelineCursor](r)
	if err != nil {
		return err
	}
	rows, err := m.svc.Timeline(r.Context(), tid, id, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(it TimelineItem) any { return timelineCursor{At: it.At, ID: it.ID} }))
}

func (m *Module) contactOrders(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	rows, err := m.svc.ContactOrders(r.Context(), tid, id)
	return httpx.Reply(w, httpx.ListOf(rows), err)
}

func (m *Module) contactIdentities(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	c, err := m.svc.GetContact(r.Context(), tid, id)
	return httpx.Reply(w, httpx.ListOf(c.Identities), err)
}

func (m *Module) linkIdentity(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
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
	return httpx.ReplyStatus(w, http.StatusCreated, x, err)
}

func (m *Module) unlinkIdentity(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	xid, err := httpx.URLParamUUID(r, "identity_id")
	if err != nil {
		return err
	}
	return httpx.Done(w, m.svc.UnlinkIdentity(r.Context(), tid, id, xid))
}

func (m *Module) findIdentity(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, func(ctx context.Context, tid uuid.UUID) (Identity, error) {
		ch, ext, err := identityQuery(r.URL.Query().Get("channel"), r.URL.Query().Get("external_id"))
		if err != nil {
			return Identity{}, err
		}
		return m.svc.FindIdentity(ctx, tid, ch, ext)
	})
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
	return httpx.Reply(w, httpx.ListOf(rows), err)
}

// --- pipelines -----------------------------------------------------------------------

func (m *Module) listPipelines(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallList(w, r, func(ctx context.Context, tid uuid.UUID) ([]Pipeline, error) {
		incl, err := httpx.QueryBool(r, "include_archived", false)
		if err != nil {
			return nil, err
		}
		return m.svc.ListPipelines(ctx, tid, incl)
	})
}

func (m *Module) createPipeline(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreatePipeline)
}

func (m *Module) getPipeline(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetPipeline)
}

func (m *Module) updatePipeline(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdatePipeline)
}

func (m *Module) archivePipeline(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.ArchivePipeline)
}

func (m *Module) board(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (Board, error) {
		per, err := httpx.QueryInt(r, "per_stage", 50)
		if err != nil {
			return Board{}, err
		}
		return m.svc.Board(ctx, tid, id, per)
	})
}

func (m *Module) addStage(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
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
	return httpx.ReplyStatus(w, http.StatusCreated, st, err)
}

func (m *Module) reorderStages(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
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
	return httpx.Reply(w, p, err)
}

func (m *Module) updateStage(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateStage)
}

func (m *Module) deleteStage(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, func(ctx context.Context, tid, id uuid.UUID) error {
		moveTo, err := httpx.QueryUUID(r, "move_to")
		if err != nil {
			return err
		}
		return m.svc.DeleteStage(ctx, tid, id, moveTo)
	})
}

// --- deals ---------------------------------------------------------------------------

func (m *Module) listDeals(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *dealCursor, n int) ([]Deal, error) {
		var f dealFilter
		for name, dst := range map[string]**uuid.UUID{"pipeline_id": &f.PipelineID, "stage_id": &f.StageID, "contact_id": &f.ContactID, "owner_id": &f.OwnerID} {
			v, err := httpx.QueryUUID(r, name)
			if err != nil {
				return nil, err
			}
			*dst = v
		}
		f.Status = DealStatus(strings.TrimSpace(r.URL.Query().Get("status")))
		if f.Status != "" && !f.Status.Valid() {
			return nil, apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "open, won or lost"))
		}
		f.Q = r.URL.Query().Get("q")
		var err error
		if f.IncludeArchived, err = httpx.QueryBool(r, "include_archived", false); err != nil {
			return nil, err
		}
		return m.svc.ListDeals(ctx, tid, f, after, n)
	}, func(d Deal) dealCursor { return dealCursor{CreatedAt: d.CreatedAt, ID: d.ID} })
}

func (m *Module) createDeal(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, func(ctx context.Context, tid uuid.UUID, in DealInput) (Deal, error) {
		if in.OwnerUserID == nil {
			in.OwnerUserID = callerUser(r)
		}
		return m.svc.CreateDeal(ctx, tid, in)
	})
}

func (m *Module) getDeal(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetDeal)
}

func (m *Module) updateDeal(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateDeal)
}

func (m *Module) moveDeal(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, func(ctx context.Context, tid, id uuid.UUID, in MoveInput) (Deal, error) {
		if in.StageID == uuid.Nil {
			return Deal{}, apperr.Invalid("invalid move", apperr.Field("stage_id", "required", "stage_id is required"))
		}
		return m.svc.MoveDeal(ctx, tid, id, in)
	})
}

func (m *Module) archiveDeal(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.ArchiveDeal)
}

// --- activities ----------------------------------------------------------------------

func (m *Module) listActivities(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *activityCursor, n int) ([]Activity, error) {
		var f activityFilter
		for name, dst := range map[string]**uuid.UUID{"contact_id": &f.ContactID, "deal_id": &f.DealID, "user_id": &f.UserID} {
			v, err := httpx.QueryUUID(r, name)
			if err != nil {
				return nil, err
			}
			*dst = v
		}
		if t := strings.TrimSpace(r.URL.Query().Get("type")); t != "" {
			f.Type = ActivityType(t)
			if !f.Type.Valid() {
				return nil, apperr.Invalid("invalid filter", apperr.Field("type", "invalid", "call, note, task, meeting or message"))
			}
		}
		if v := strings.TrimSpace(r.URL.Query().Get("open")); v != "" {
			b, err := httpx.QueryBool(r, "open", false)
			if err != nil {
				return nil, err
			}
			f.Open = &b
		}
		return m.svc.ListActivities(ctx, tid, f, after, n)
	}, activityCursorOf)
}

func (m *Module) createActivity(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, func(ctx context.Context, tid uuid.UUID, in ActivityInput) (Activity, error) {
		return m.svc.CreateActivity(ctx, tid, in, callerUser(r))
	})
}

func (m *Module) getActivity(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetActivity)
}

func (m *Module) updateActivity(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateActivity)
}

func (m *Module) deleteActivity(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.DeleteActivity)
}

// myTasks refuses an API key before it reads the page parameters.
func (m *Module) myTasks(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	user := callerUser(r)
	if user == nil {
		return apperr.Forbidden("user_required", "my tasks needs a signed-in user (API keys have no tasks)")
	}
	limit, after, err := httpx.PageAfter[taskCursor](r)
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
	rows, err := m.svc.MyTasks(r.Context(), tid, *user, scope, unassigned, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Activity) any { return taskCursor{DueAt: x.DueAt, ID: x.ID} }))
}

// --- segments ------------------------------------------------------------------------

func (m *Module) listSegments(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallList(w, r, func(ctx context.Context, tid uuid.UUID) ([]Segment, error) {
		counts, err := httpx.QueryBool(r, "counts", true)
		if err != nil {
			return nil, err
		}
		return m.svc.ListSegments(ctx, tid, counts)
	})
}

func (m *Module) createSegment(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, func(ctx context.Context, tid uuid.UUID, in SegmentInput) (Segment, error) {
		return m.svc.CreateSegment(ctx, tid, in, callerUser(r))
	})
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
	return httpx.Reply(w, out, err)
}

func (m *Module) getSegment(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetSegment)
}

func (m *Module) updateSegment(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateSegment)
}

func (m *Module) deleteSegment(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.DeleteSegment)
}

func (m *Module) segmentMembers(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	limit, after, err := httpx.PageAfter[contactCursor](r)
	if err != nil {
		return err
	}
	rows, err := m.svc.SegmentMembers(r.Context(), tid, id, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(c Contact) any { return contactCursorOf(c) }))
}
