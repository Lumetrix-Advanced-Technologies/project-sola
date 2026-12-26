package ops

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes is mounted at /ops/v1 behind Authenticate → RequireAuth →
// RequirePlatformAdmin → Idempotency (router). opsPrincipal then scopes the
// principal to ops permissions, and every route checks one with httpx.Require.
func (m *Module) routes(r chi.Router) {
	r.Use(m.opsPrincipal)
	h := httpx.H
	req := httpx.Require

	r.With(req(PermOverviewRead)).Get("/me", h(m.me))
	r.With(req(PermOverviewRead)).Get("/overview", h(m.getOverview))
	r.With(req(PermOverviewRead)).Get("/maintenance", h(m.getMaintenance))
	r.With(req(PermMaintenance)).Put("/maintenance", h(m.putMaintenance))

	r.With(req(PermModuleRead)).Get("/modules", h(m.listModules))
	r.With(req(PermModuleRead)).Get("/modules/{id}", h(m.getModule))
	r.With(req(PermSettingsRead)).Get("/modules/{id}/settings", h(m.getSettings))
	r.With(req(PermSettingsWrite)).Put("/modules/{id}/settings", h(m.putSettings(false)))
	r.With(req(PermSettingsWrite)).Patch("/modules/{id}/settings", h(m.putSettings(true)))
	r.With(req(PermSettingsWrite)).Delete("/modules/{id}/settings", h(m.resetSettings))
	r.With(req(PermFlagRead)).Get("/modules/{id}/flags", h(m.moduleFlags))
	r.With(req(PermModuleRead)).Get("/modules/{id}/actions", h(m.listActions))
	r.With(req(PermActionRun)).Post("/modules/{id}/actions/{key}", h(m.runAction))
	r.With(req(PermModuleRead)).Get("/modules/{id}/kill-switch", h(m.moduleKillSwitches))
	r.With(req(PermKillSwitch)).Post("/modules/{id}/kill-switch", h(m.engageKill))
	r.With(req(PermKillSwitch)).Delete("/modules/{id}/kill-switch", h(m.releaseKill))
	r.With(req(PermEventRead)).Get("/modules/{id}/events", h(m.moduleEvents))
	r.With(req(PermJobRead)).Get("/modules/{id}/jobs", h(m.moduleJobs))
	r.With(req(PermModuleRead)).Get("/modules/{id}/metrics", h(m.moduleMetrics))
	r.With(req(PermModuleRead)).Get("/kill-switches", h(m.allKillSwitches))

	r.With(req(PermFlagRead)).Get("/flags", h(m.listFlags))
	r.With(req(PermFlagWrite)).Put("/flags", h(m.putFlag))
	r.With(req(PermFlagRead)).Get("/flags/{key}", h(m.getFlag))
	r.With(req(PermFlagWrite)).Put("/flags/{key}", h(m.putFlag))
	r.With(req(PermFlagWrite)).Delete("/flags/{key}", h(m.clearFlag))

	// the de-identified training-data export (beta D5, training_export.go): run it, and its ledger (manifests only)
	r.With(req(PermTrainingExport)).Post("/training/exports", h(m.postTrainingExport))
	r.With(req(PermAuditRead)).Get("/training/exports", h(m.listTrainingExports))

	r.With(req(PermTenantRead)).Get("/tenants", h(m.listTenants))
	r.With(req(PermTenantManage)).Post("/tenants", h(m.createTenant))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}", h(m.getTenant))
	r.With(req(PermTenantManage)).Patch("/tenants/{tid}", h(m.updateTenant))
	r.With(req(PermTenantManage)).Put("/tenants/{tid}", h(m.updateTenant))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/modules", h(m.tenantModules))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/billing", h(m.tenantBilling))
	r.With(req(PermBillingRead)).Get("/billing/revenue", h(m.billingRevenue))
	r.With(req(PermBillingRead)).Get("/billing/tax-summary", h(m.billingTaxSummary))
	r.With(req(PermFlagRead)).Get("/payments/contingency", h(m.paymentsContingency))
	r.With(req(PermTenantManage)).Put("/tenants/{tid}/modules/{module}", h(m.setTenantModule))

	r.With(req(PermJobRead)).Get("/jobs", h(m.listJobs))
	r.With(req(PermJobRead)).Get("/jobs/stats", h(m.jobStats))
	r.With(req(PermJobRead)).Get("/jobs/{jid}", h(m.getJob))
	r.With(req(PermJobManage)).Post("/jobs/{jid}/retry", h(m.retryJob))
	r.With(req(PermJobManage)).Post("/jobs/{jid}/cancel", h(m.cancelJob))

	r.With(req(PermEventRead)).Get("/outbox", h(m.getOutbox))
	r.With(req(PermEventRead)).Get("/outbox/dead-letters", h(m.deadLetters))
	r.With(req(PermEventReplay)).Post("/outbox/replay", h(m.replay))
	r.With(req(PermEventRead)).Get("/events/recent", h(m.recentEvents))

	r.With(req(PermAuditRead)).Get("/audit", h(m.listAudit))

	r.With(req(PermIncidentRead)).Get("/incidents", h(m.listIncidents))
	r.With(req(PermIncidentManage)).Post("/incidents", h(m.createIncident))
	r.With(req(PermIncidentRead)).Get("/incidents/{iid}", h(m.getIncident))
	r.With(req(PermIncidentManage)).Patch("/incidents/{iid}", h(m.patchIncident))
	r.With(req(PermIncidentManage)).Delete("/incidents/{iid}", h(m.deleteIncident))
	r.With(req(PermIncidentManage)).Post("/incidents/{iid}/timeline", h(m.appendTimeline))
	r.With(req(PermIncidentManage)).Post("/incidents/{iid}/resolve", h(m.resolveIncident))

	r.With(req(PermKBRead)).Get("/kb", h(m.listKB))
	r.With(req(PermKBRead)).Get("/kb/*", h(m.readKB))

	r.With(req(PermSystemRead)).Get("/system", h(m.system))
	r.With(req(PermSystemRead)).Get("/metrics/summary", h(m.metricsSummary))
	r.With(req(PermIntegrationRead)).Get("/integrations", h(m.integrations))
	r.With(req(PermIntegrationRead)).Get("/credentials", h(m.platformCredentials))          // presence only (D-1676, CRED-2)
	r.With(req(PermIntegrationRead)).Get("/platform-credentials", h(m.platformCredentials)) // alias of /credentials (the first SDK name)

	m.eduRoutes(r)      // owlEDU authoring (edu.go)
	m.connectRoutes(r)  // owletly connect read views (connect_reads.go)
	m.feedbackRoutes(r) // the in-app feedback desk (feedback.go)
	m.privacyRoutes(r)  // the merchants' privacy requests: closures and exports (privacy.go)
	m.posRoutes(r)      // the POS day of a workspace (pos_reads.go, B5)
	m.shieldRoutes(r)   // shield's fraud-score calibration (shield_reads.go, D6)
}

// opsPrincipal scopes the (already platform-admin) principal to ops
// permissions: every ops permission, or only ops.*.read for operators listed
// in read_only_operators. Tenant roles are dropped inside /ops/v1 so a
// support session's "owner" role cannot widen an operator's ops rights.
func (m *Module) opsPrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := httpx.PrincipalFrom(r.Context())
		if !ok || !p.PlatformAdmin || p.IsAPIKey() {
			httpx.Problem(w, r, apperr.Forbidden("platform_admin_required", "platform administrators only"))
			return
		}
		p.Roles = nil
		st, err := m.svc.loadSettings(r.Context())
		switch {
		case err != nil:
			// Who is read-only is unknown: fail closed to read permissions.
			httpx.Log(r.Context()).Error("ops: settings unavailable; operator limited to read permissions", "err", err)
			p.Permissions = m.readPerms
		case readOnlyOperator(st, p.Email, p.UserID):
			p.Permissions = m.readPerms
		default:
			p.Permissions = m.allPerms
		}
		next.ServeHTTP(w, r.WithContext(httpx.WithPrincipal(r.Context(), p)))
	})
}

// --- helpers ---------------------------------------------------------------

func readReason(r *http.Request) string {
	if v := strings.TrimSpace(r.URL.Query().Get("reason")); v != "" {
		return v
	}
	return strings.TrimSpace(r.Header.Get("X-Ops-Reason"))
}

func encodeTenantCursor(at time.Time, id uuid.UUID) string {
	return httpx.EncodeCursor(tenantCursor{At: at, ID: id})
}

func encodeIDCursor(id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id.String()))
}

func decodeIDCursor(s string) (uuid.UUID, error) {
	if s == "" {
		return uuid.Nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return uuid.Nil, apperr.BadRequest("invalid_cursor", "cursor is malformed")
	}
	id, err := uuid.Parse(string(b))
	if err != nil {
		return uuid.Nil, apperr.BadRequest("invalid_cursor", "cursor is malformed")
	}
	return id, nil
}

// keyset reads ?limit= & ?cursor= for (time, id) keysets.
// tenantKeyset is keyset, then the ?tenant_id= filter.
func tenantKeyset(r *http.Request) (limit int, after *tenantCursor, tid *uuid.UUID, err error) {
	if limit, after, err = keyset(r); err == nil {
		tid, err = httpx.QueryUUID(r, "tenant_id")
	}
	return limit, after, tid, err
}

// jobPage reads a list of jobs' page (newest first: the cursor is the last id shown), then its ?tenant_id= filter.
func jobPage(r *http.Request) (limit int, before uuid.UUID, tid *uuid.UUID, err error) {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return 0, uuid.Nil, nil, err
	}
	if before, err = decodeIDCursor(cur); err == nil {
		tid, err = httpx.QueryUUID(r, "tenant_id")
	}
	return limit, before, tid, err
}

func keyset(r *http.Request) (int, *tenantCursor, error) {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return 0, nil, err
	}
	var c tenantCursor
	ok, err := httpx.DecodeCursor(cur, &c)
	if err != nil || !ok {
		return limit, nil, err
	}
	return limit, &c, nil
}

func querySince(r *http.Request, def time.Time) (time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get("since"))
	if v == "" {
		return def, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, apperr.Invalid("invalid since", apperr.Field("since", "invalid_time", "RFC 3339, e.g. 2026-11-21T00:00:00+06:00"))
	}
	return t, nil
}

func moduleParam(r *http.Request) string { return chi.URLParam(r, "id") }

// viewed records an operator's read of one workspace's data (tid nil: a read across the workspaces, not recorded).
func (m *Module) viewed(r *http.Request, tid *uuid.UUID, resource, resourceID string) error {
	if tid == nil {
		return nil
	}
	return m.svc.viewedTenantData(r.Context(), *tid, resource, resourceID, readReason(r))
}

// --- me / overview / maintenance --------------------------------------------

func (m *Module) me(w http.ResponseWriter, r *http.Request) error {
	p := httpx.MustPrincipal(r.Context())
	st := m.svc.settings(r.Context())
	return httpx.OK(w, map[string]any{"user_id": p.UserID, "name": p.Name, "email": p.Email, "actor": audit.ActorFrom(r.Context()),
		"read_only": readOnlyOperator(st, p.Email, p.UserID), "permissions": p.Permissions.Keys()})
}

func (m *Module) getOverview(w http.ResponseWriter, r *http.Request) error {
	fresh, err := httpx.QueryBool(r, "fresh", false)
	if err != nil {
		return err
	}
	ov, err := m.svc.getOverview(r.Context(), fresh)
	return httpx.Reply(w, ov, err)
}

func (m *Module) getMaintenance(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, m.svc.maintenanceView(m.svc.settings(r.Context())))
}

func (m *Module) putMaintenance(w http.ResponseWriter, r *http.Request) error {
	var in MaintenanceInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.setMaintenance(r.Context(), in)
	return httpx.Reply(w, v, err)
}

// --- modules -----------------------------------------------------------------

func (m *Module) listModules(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.moduleSummaries(r.Context(), "")
	return httpx.Reply(w, httpx.Page[ModuleSummary]{Data: out}, err)
}

func (m *Module) getModule(w http.ResponseWriter, r *http.Request) error {
	d, err := m.svc.moduleDetail(r.Context(), moduleParam(r))
	return httpx.Reply(w, d, err)
}

func (m *Module) getSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	v, err := m.svc.getSettings(r.Context(), moduleParam(r), tid)
	if err != nil {
		return err
	}
	return httpx.Reply(w, v, m.viewed(r, tid, "platform.module_settings", moduleParam(r)))
}

func (m *Module) putSettings(merge bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := httpx.QueryUUID(r, "tenant_id")
		if err != nil {
			return err
		}
		var in PutSettingsInput
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
		v, err := m.svc.putSettings(r.Context(), moduleParam(r), tid, in, merge)
		return httpx.Reply(w, v, err)
	}
}

func (m *Module) resetSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	v, err := m.svc.resetSettings(r.Context(), moduleParam(r), tid, readReason(r))
	return httpx.Reply(w, v, err)
}

func (m *Module) moduleFlags(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.listFlags(r.Context(), moduleParam(r), tid)
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) listActions(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.listActions(r.Context(), moduleParam(r))
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) runAction(w http.ResponseWriter, r *http.Request) error {
	var in RunActionInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.runAction(r.Context(), moduleParam(r), chi.URLParam(r, "key"), in)
	if err != nil {
		return err
	}
	if carriesSecret(res.Result) {
		httpx.NoReplay(w, r) // e.g. identity's password reset: the temporary password is shown once
	}
	return httpx.OK(w, res)
}

// carriesSecret reports whether an action's result holds a value shown once (never kept for an idempotent replay),
// at any depth: ops.create_tester_workspace returns the owner's one-time password as owner.temporary_password
// (BUG-0844).
func carriesSecret(v any) bool {
	b, err := json.Marshal(v) // maps may hold structs (OwnerResult): look at the JSON every result is sent as
	if err != nil {
		return false
	}
	var doc any
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	return holdsSecret(doc, 0)
}

// secretKeys are the result fields that hold a value shown once.
var secretKeys = map[string]bool{"temporary_password": true, "secret": true, "access_token": true}

func holdsSecret(v any, depth int) bool {
	if depth > 8 {
		return false
	}
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok && s != "" && secretKeys[k] {
				return true
			}
			if holdsSecret(e, depth+1) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if holdsSecret(e, depth+1) {
				return true
			}
		}
	}
	return false
}

func (m *Module) moduleKillSwitches(w http.ResponseWriter, r *http.Request) error {
	if _, err := m.svc.manifest(moduleParam(r)); err != nil {
		return err
	}
	out, err := m.svc.killSwitches(r.Context(), moduleParam(r))
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) allKillSwitches(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.killSwitches(r.Context(), "")
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) engageKill(w http.ResponseWriter, r *http.Request) error {
	var in KillSwitchInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, created, err := m.svc.engageKill(r.Context(), moduleParam(r), in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, httpx.CreatedUnless(!created), v)
}

func (m *Module) releaseKill(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	res, err := m.svc.releaseKill(r.Context(), moduleParam(r), tid, readReason(r))
	return httpx.Reply(w, res, err)
}

func (m *Module) moduleEvents(w http.ResponseWriter, r *http.Request) error {
	id := moduleParam(r)
	if _, err := m.svc.manifest(id); err != nil {
		return err
	}
	limit, after, tid, err := tenantKeyset(r)
	if err != nil {
		return err
	}
	since, err := querySince(r, m.svc.now().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	var rows []EventRecord
	switch kind {
	case "", "published":
		err = m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error {
			var err error
			rows, err = m.svc.st.listEvents(r.Context(), tx, eventFilter{Source: id, TypePrefix: strings.TrimSpace(q.Get("type")),
				TenantID: tid, Since: since, After: after, Limit: limit + 1})
			return err
		})
	case "consumed":
		err = m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error {
			var err error
			rows, err = m.svc.st.consumedEvents(r.Context(), tx, id, strings.TrimSpace(q.Get("type")), tid, since, after, limit+1)
			return err
		})
	default:
		return apperr.Invalid("invalid kind", apperr.Field("kind", "invalid", "published|consumed"))
	}
	if err != nil {
		return err
	}
	return httpx.ReplyPage(w, rows, limit, m.viewed(r, tid, "platform.outbox", id), func(e EventRecord) tenantCursor {
		if e.ConsumedAt != nil {
			return tenantCursor{At: *e.ConsumedAt, ID: e.ID}
		}
		return tenantCursor{At: e.CreatedAt, ID: e.ID}
	})
}

func (m *Module) moduleJobs(w http.ResponseWriter, r *http.Request) error {
	limit, before, tid, err := jobPage(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	out, err := m.svc.moduleJobs(r.Context(), moduleParam(r), strings.TrimSpace(q.Get("status")), strings.TrimSpace(q.Get("kind")), tid, before, limit)
	if err != nil {
		return err
	}
	return httpx.Reply(w, out, m.viewed(r, tid, "platform.jobs", moduleParam(r)))
}

func (m *Module) moduleMetrics(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.moduleMetrics(r.Context(), moduleParam(r))
	return httpx.Reply(w, out, err)
}

// --- flags -------------------------------------------------------------------

func (m *Module) listFlags(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.listFlags(r.Context(), strings.TrimSpace(r.URL.Query().Get("module")), tid)
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) getFlag(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.getFlag(r.Context(), chi.URLParam(r, "key"))
	return httpx.Reply(w, out, err)
}

func (m *Module) putFlag(w http.ResponseWriter, r *http.Request) error {
	var in PutFlagInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if k := chi.URLParam(r, "key"); k != "" {
		if in.Key != "" && in.Key != k {
			return apperr.Invalid("key mismatch", apperr.Field("key", "mismatch", "body key differs from the URL"))
		}
		in.Key = k
	}
	if in.Key == "" {
		return apperr.Invalid("key required", apperr.Field("key", "required", "the flag key"))
	}
	out, err := m.svc.putFlag(r.Context(), in)
	return httpx.Reply(w, out, err)
}

func (m *Module) clearFlag(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.putFlag(r.Context(), PutFlagInput{Key: chi.URLParam(r, "key"), TenantID: tid, Reason: readReason(r)})
	return httpx.Reply(w, out, err)
}

// --- tenants -----------------------------------------------------------------

func tenantID(r *http.Request) (uuid.UUID, error) { return httpx.URLParamUUID(r, "tid") }

func (m *Module) listTenants(w http.ResponseWriter, r *http.Request) error {
	limit, after, err := keyset(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	rows, err := m.svc.listTenants(r.Context(), q.Get("q"), q.Get("status"), after, limit+1)
	return httpx.ReplyPage(w, rows, limit, err, func(t TenantRow) any { return tenantCursor{At: t.CreatedAt, ID: t.ID} })
}

func (m *Module) createTenant(w http.ResponseWriter, r *http.Request) error {
	var in CreateTenantInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.createTenant(r.Context(), in)
	if err != nil {
		return err
	}
	if out.Owner != nil && out.Owner.TemporaryPassword != "" {
		httpx.NoReplay(w, r) // shown once
	}
	return httpx.Created(w, out)
}

func (m *Module) getTenant(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.getTenant(r.Context(), id, readReason(r))
	return httpx.Reply(w, out, err)
}

func (m *Module) updateTenant(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	var in TenantPatchInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.updateTenant(r.Context(), id, in)
	return httpx.Reply(w, out, err)
}

func (m *Module) tenantModules(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.tenantModulesView(r.Context(), id)
	return httpx.Reply(w, httpx.ListOf(out), err)
}

func (m *Module) setTenantModule(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	var in SetModuleInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.setTenantModule(r.Context(), id, chi.URLParam(r, "module"), in)
	return httpx.Reply(w, out, err)
}
