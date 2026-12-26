package ops

import (
	"encoding/base64"
	"encoding/json"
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
	if err != nil {
		return err
	}
	return httpx.OK(w, ov)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// --- modules -----------------------------------------------------------------

func (m *Module) listModules(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.moduleSummaries(r.Context(), "")
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[ModuleSummary]{Data: out})
}

func (m *Module) getModule(w http.ResponseWriter, r *http.Request) error {
	d, err := m.svc.moduleDetail(r.Context(), moduleParam(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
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
	if tid != nil {
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.module_settings", moduleParam(r), readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, v)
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
		if err != nil {
			return err
		}
		return httpx.OK(w, v)
	}
}

func (m *Module) resetSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	v, err := m.svc.resetSettings(r.Context(), moduleParam(r), tid, readReason(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) moduleFlags(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.listFlags(r.Context(), moduleParam(r), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) listActions(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.listActions(r.Context(), moduleParam(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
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
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) allKillSwitches(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.killSwitches(r.Context(), "")
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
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
	if created {
		return httpx.Created(w, v)
	}
	return httpx.OK(w, v)
}

func (m *Module) releaseKill(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	res, err := m.svc.releaseKill(r.Context(), moduleParam(r), tid, readReason(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) moduleEvents(w http.ResponseWriter, r *http.Request) error {
	id := moduleParam(r)
	if _, err := m.svc.manifest(id); err != nil {
		return err
	}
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
	if tid != nil {
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.outbox", id, readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(e EventRecord) any {
		if e.ConsumedAt != nil {
			return tenantCursor{At: *e.ConsumedAt, ID: e.ID}
		}
		return tenantCursor{At: e.CreatedAt, ID: e.ID}
	}))
}

func (m *Module) moduleJobs(w http.ResponseWriter, r *http.Request) error {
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
	out, err := m.svc.moduleJobs(r.Context(), moduleParam(r), strings.TrimSpace(q.Get("status")), strings.TrimSpace(q.Get("kind")), tid, before, limit)
	if err != nil {
		return err
	}
	if tid != nil {
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.jobs", moduleParam(r), readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, out)
}

func (m *Module) moduleMetrics(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.moduleMetrics(r.Context(), moduleParam(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// --- flags -------------------------------------------------------------------

func (m *Module) listFlags(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.listFlags(r.Context(), strings.TrimSpace(r.URL.Query().Get("module")), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) getFlag(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.getFlag(r.Context(), chi.URLParam(r, "key"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) clearFlag(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.putFlag(r.Context(), PutFlagInput{Key: chi.URLParam(r, "key"), TenantID: tid, Reason: readReason(r)})
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(t TenantRow) any { return tenantCursor{At: t.CreatedAt, ID: t.ID} }))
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
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) tenantModules(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.tenantModulesView(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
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
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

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
	if tid != nil { // job payloads are tenant data (security.md §2.2, D-226)
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.jobs", "", readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, httpx.Page[jobs.Job]{Data: list, NextCursor: next})
}

func (m *Module) jobStats(w http.ResponseWriter, r *http.Request) error {
	st, err := m.deps.Jobs.Stats(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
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
	if j.TenantID != nil { // one tenant's job payload
		if err := m.svc.viewedTenantData(r.Context(), *j.TenantID, "platform.job", id.String(), readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, j)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, j)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, j)
}

// --- outbox & events ---------------------------------------------------------

func (m *Module) getOutbox(w http.ResponseWriter, r *http.Request) error {
	v, err := m.svc.outbox(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[events.DeadLetter]{Data: dl})
}

func (m *Module) replay(w http.ResponseWriter, r *http.Request) error {
	var in ReplayInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.replay(r.Context(), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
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
	if tid != nil {
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.outbox", "", readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(e EventRecord) any { return tenantCursor{At: e.CreatedAt, ID: e.ID} }))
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
	if tid != nil {
		if err := m.svc.viewedTenantData(r.Context(), *tid, "platform.audit_log", "", readReason(r)); err != nil {
			return err
		}
	}
	return httpx.OK(w, httpx.Page[audit.Record]{Data: recs, NextCursor: next})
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(i Incident) any { return tenantCursor{At: i.OpenedAt, ID: i.ID} }))
}

func (m *Module) createIncident(w http.ResponseWriter, r *http.Request) error {
	var in IncidentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.createIncident(r.Context(), in)
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

func (m *Module) getIncident(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.getIncident(r.Context(), chi.URLParam(r, "iid"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) patchIncident(w http.ResponseWriter, r *http.Request) error {
	var in IncidentPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.patchIncident(r.Context(), chi.URLParam(r, "iid"), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) deleteIncident(w http.ResponseWriter, r *http.Request) error {
	if err := m.svc.deleteIncident(r.Context(), chi.URLParam(r, "iid")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) appendTimeline(w http.ResponseWriter, r *http.Request) error {
	var in TimelineInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.appendTimeline(r.Context(), chi.URLParam(r, "iid"), in)
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

func (m *Module) resolveIncident(w http.ResponseWriter, r *http.Request) error {
	var in ResolveInput
	if err := optionalBody(r, &in); err != nil {
		return err
	}
	out, err := m.svc.resolveIncident(r.Context(), chi.URLParam(r, "iid"), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
