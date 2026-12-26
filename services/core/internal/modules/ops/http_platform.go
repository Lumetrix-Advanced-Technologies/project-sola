package ops

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// --- jobs --------------------------------------------------------------------

func (m *Module) listJobs(w http.ResponseWriter, r *http.Request) error {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	before, err := decodeIDCursor(cur)
	if err != nil {
		return err
	}
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	status := strings.TrimSpace(q.Get("status"))
	if !validJobStatus(status) {
		return errJobStatus()
	}
	list, next, err := m.svc.jobPage(r.Context(), jobs.Filter{Status: status, Kind: strings.TrimSpace(q.Get("kind")), TenantID: tid,
		Before: before}, limit)
	if err != nil {
		return err
	}
	// job payloads are tenant data (security.md §2.2, D-226)
	return httpx.Reply(w, httpx.Page[jobs.Job]{Data: list, NextCursor: next}, m.viewed(r, tid, "platform.jobs", ""))
}

func (m *Module) jobStats(w http.ResponseWriter, r *http.Request) error {
	st, err := m.deps.Jobs.Stats(r.Context())
	return httpx.Reply(w, st, err)
}

func (m *Module) getJob(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "jid")
	if err != nil {
		return err
	}
	j, err := m.deps.Jobs.Get(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.Reply(w, j, m.viewed(r, j.TenantID, "platform.job", id.String())) // one tenant's job payload
}

type reasonBody struct {
	Reason string `json:"reason"`
}

// optionalBody decodes a JSON body when one was sent.
func optionalBody(r *http.Request, dst any) error {
	if r.ContentLength == 0 && r.Header.Get("Content-Type") == "" {
		return nil
	}
	if r.ContentLength == 0 {
		return nil
	}
	return httpx.Decode(r, dst)
}

func (m *Module) retryJob(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "jid")
	if err != nil {
		return err
	}
	var in reasonBody
	if err := optionalBody(r, &in); err != nil {
		return err
	}
	j, err := m.svc.retryJob(r.Context(), id, in.Reason)
	return httpx.Reply(w, j, err)
}

func (m *Module) cancelJob(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "jid")
	if err != nil {
		return err
	}
	var in reasonBody
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	j, err := m.svc.cancelJob(r.Context(), id, in.Reason)
	return httpx.Reply(w, j, err)
}

// --- outbox & events ---------------------------------------------------------

func (m *Module) getOutbox(w http.ResponseWriter, r *http.Request) error {
	v, err := m.svc.outbox(r.Context())
	return httpx.Reply(w, v, err)
}

func (m *Module) deadLetters(w http.ResponseWriter, r *http.Request) error {
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 200 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "1..200"))
	}
	dl, err := m.deps.Platform.Relay.DeadLetters(r.Context(), strings.TrimSpace(r.URL.Query().Get("consumer")), limit)
	return httpx.Reply(w, httpx.Page[events.DeadLetter]{Data: dl}, err)
}

func (m *Module) replay(w http.ResponseWriter, r *http.Request) error {
	var in ReplayInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.replay(r.Context(), in)
	return httpx.Reply(w, res, err)
}

func (m *Module) recentEvents(w http.ResponseWriter, r *http.Request) error {
	limit, after, err := keyset(r)
	if err != nil {
		return err
	}
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	since, err := querySince(r, m.svc.now().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	pending, err := httpx.QueryBool(r, "pending", false)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	var rows []EventRecord
	err = m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error {
		var err error
		rows, err = m.svc.st.listEvents(r.Context(), tx, eventFilter{Source: strings.TrimSpace(q.Get("source")),
			TypePrefix: strings.TrimSpace(q.Get("type")), TenantID: tid, Since: since, Pending: pending, After: after, Limit: limit + 1})
		return err
	})
	if err != nil {
		return err
	}
	return httpx.ReplyPage(w, rows, limit, m.viewed(r, tid, "platform.outbox", ""), func(e EventRecord) tenantCursor {
		return tenantCursor{At: e.CreatedAt, ID: e.ID}
	})
}

// --- audit -------------------------------------------------------------------

func (m *Module) listAudit(w http.ResponseWriter, r *http.Request) error {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := auditFilter(q, tid, limit, cur)
	if f.ActorType != "" && !slices.Contains(audit.ActorTypes, f.ActorType) {
		return apperr.Invalid("invalid actor_type", apperr.Field("actor_type", "invalid", "one of "+strings.Join(audit.ActorTypes, ", ")))
	}
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		if f.From, err = time.Parse(time.RFC3339, v); err != nil {
			return apperr.Invalid("invalid from", apperr.Field("from", "invalid_time", "RFC 3339"))
		}
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		if f.To, err = time.Parse(time.RFC3339, v); err != nil {
			return apperr.Invalid("invalid to", apperr.Field("to", "invalid_time", "RFC 3339"))
		}
	}
	recs, next, err := m.deps.Audit.Query(r.Context(), f)
	if err != nil {
		return err
	}
	return httpx.Reply(w, httpx.Page[audit.Record]{Data: recs, NextCursor: next}, m.viewed(r, tid, "platform.audit_log", ""))
}

func auditFilter(q map[string][]string, tid *uuid.UUID, limit int, cur string) audit.Filter {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
		return ""
	}
	// actor_type: user, api_key, agent (the autopilot, ADR-0030), system or platform_admin
	f := audit.Filter{TenantID: tid, ActorType: get("actor_type"), ActorID: get("actor"), Resource: get("resource"),
		ResourceID: get("resource_id"), Limit: limit, Cursor: cur}
	switch {
	case get("action") != "":
		f.ActionPrefix = get("action")
	case get("module") != "":
		f.ActionPrefix = get("module") + "."
	}
	return f
}

// --- incidents ---------------------------------------------------------------

func (m *Module) listIncidents(w http.ResponseWriter, r *http.Request) error {
	limit, after, err := keyset(r)
	if err != nil {
		return err
	}
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := incidentFilter{Status: strings.ToLower(strings.TrimSpace(q.Get("status"))), ModuleID: strings.TrimSpace(q.Get("module")),
		Severity: strings.ToLower(strings.TrimSpace(q.Get("severity"))), TenantID: tid, After: after, Limit: limit + 1}
	if v := strings.TrimSpace(q.Get("draft")); v != "" {
		b, err := httpx.QueryBool(r, "draft", false)
		if err != nil {
			return err
		}
		f.Draft = &b
	}
	rows, err := m.svc.listIncidents(r.Context(), f)
	return httpx.ReplyPage(w, rows, limit, err, func(i Incident) any { return tenantCursor{At: i.OpenedAt, ID: i.ID} })
}

func (m *Module) createIncident(w http.ResponseWriter, r *http.Request) error {
	var in IncidentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.createIncident(r.Context(), in)
	return httpx.ReplyStatus(w, http.StatusCreated, out, err)
}

func (m *Module) getIncident(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.getIncident(r.Context(), chi.URLParam(r, "iid"))
	return httpx.Reply(w, out, err)
}

func (m *Module) patchIncident(w http.ResponseWriter, r *http.Request) error {
	var in IncidentPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.patchIncident(r.Context(), chi.URLParam(r, "iid"), in)
	return httpx.Reply(w, out, err)
}

func (m *Module) deleteIncident(w http.ResponseWriter, r *http.Request) error {
	return httpx.Done(w, m.svc.deleteIncident(r.Context(), chi.URLParam(r, "iid")))
}

func (m *Module) appendTimeline(w http.ResponseWriter, r *http.Request) error {
	var in TimelineInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.appendTimeline(r.Context(), chi.URLParam(r, "iid"), in)
	return httpx.ReplyStatus(w, http.StatusCreated, out, err)
}

func (m *Module) resolveIncident(w http.ResponseWriter, r *http.Request) error {
	var in ResolveInput
	if err := optionalBody(r, &in); err != nil {
		return err
	}
	out, err := m.svc.resolveIncident(r.Context(), chi.URLParam(r, "iid"), in)
	return httpx.Reply(w, out, err)
}

// --- knowledge base -----------------------------------------------------------

func (m *Module) listKB(w http.ResponseWriter, r *http.Request) error {
	st := m.svc.settings(r.Context())
	entries, docs, err := m.svc.kb.index(m.svc.now(), time.Duration(st.KBIndexTTLSeconds)*time.Second, st.KBMaxFiles, int64(st.KBMaxFileBytes))
	if err != nil {
		m.svc.kbRequests.WithLabelValues("unavailable").Inc()
		return err
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		if len(q) > 200 {
			return apperr.Invalid("query too long", apperr.Field("q", "too_long", "at most 200 characters"))
		}
		limit, err := httpx.QueryInt(r, "limit", 20)
		if err != nil {
			return err
		}
		if limit < 1 || limit > 100 {
			return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "1..100"))
		}
		m.svc.kbRequests.WithLabelValues("search").Inc()
		return httpx.OK(w, map[string]any{"query": q, "data": searchKB(entries, docs, q, limit)})
	}
	m.svc.kbRequests.WithLabelValues("tree").Inc()
	if entries == nil {
		entries = []KBEntry{}
	}
	return httpx.OK(w, map[string]any{"data": entries})
}

func (m *Module) readKB(w http.ResponseWriter, r *http.Request) error {
	clean, err := kbCleanPath(chi.URLParam(r, "*"))
	if err != nil {
		m.svc.kbRequests.WithLabelValues("rejected").Inc()
		return err
	}
	st := m.svc.settings(r.Context())
	b, info, err := m.svc.kb.read(clean, int64(st.KBMaxFileBytes))
	if err != nil {
		m.svc.kbRequests.WithLabelValues("not_found").Inc()
		return err
	}
	m.svc.kbRequests.WithLabelValues("served").Inc()
	mt, _ := kbMediaType(clean)
	mod := info.ModTime().UTC()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("Last-Modified", mod.Format(http.TimeFormat))
	if !strings.HasSuffix(strings.ToLower(clean), kbMarkdownExt) {
		w.Header().Set("Content-Type", mt)
		w.WriteHeader(http.StatusOK)
		_, err := w.Write(b)
		return err
	}
	if raw, _ := httpx.QueryBool(r, "raw", false); raw {
		w.Header().Set("Content-Type", mt)
		w.WriteHeader(http.StatusOK)
		_, err := w.Write(b)
		return err
	}
	name := clean[strings.LastIndexByte(clean, '/')+1:]
	return httpx.OK(w, KBDocument{Path: clean, Title: markdownTitle(b, name), Markdown: string(b), Size: info.Size(), UpdatedAt: &mod})
}

// --- system & integrations ----------------------------------------------------

func (m *Module) system(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, m.svc.system(r.Context()))
}

func (m *Module) metricsSummary(w http.ResponseWriter, r *http.Request) error {
	var prefixes []string
	for _, p := range r.URL.Query()["prefix"] {
		if p = strings.TrimSpace(p); p != "" {
			prefixes = append(prefixes, p)
		}
	}
	out, err := m.svc.metricsSummary(prefixes)
	return httpx.Reply(w, out, err)
}

func (m *Module) integrations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	if r.URL.Query().Get("limit") == "" {
		limit = 20
	}
	var after *tenantCursor
	var c tenantCursor
	if ok, err := httpx.DecodeCursor(cur, &c); err != nil {
		return err
	} else if ok {
		after = &c
	}
	v, err := m.svc.integrationsView(r.Context(), tid, after, limit, readReason(r))
	return httpx.Reply(w, v, err)
}
