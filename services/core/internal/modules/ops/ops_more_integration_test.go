package ops_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

func TestTenantLifecycle(t *testing.T) {
	h := newHarness(t)
	created := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{
		"slug": "rupkotha-bd", "name": "Rupkotha Fashion", "plan": "growth", "metadata": map[string]any{"segment": "saree"},
		"modules": map[string]bool{"probedep": false},
		"owner":   map[string]any{"email": "Owner@Rupkotha.test", "name": "Farzana Akter"},
	}, http.StatusCreated))
	tid := created.Tenant.ID
	if created.Tenant.Slug != "rupkotha-bd" || created.Tenant.Plan != "growth" || created.Tenant.Metadata["segment"] != "saree" ||
		created.Modules["probedep"] || !created.Modules["probe"] {
		t.Fatalf("created = %+v", created)
	}
	if created.Owner == nil || created.Owner.Email != "owner@rupkotha.test" || created.Owner.TemporaryPassword == "" {
		t.Fatalf("owner = %+v", created.Owner)
	}
	// identity received an owner invite from a principal of the NEW tenant, attributed to the operator
	p := h.identity.lastPrin.Load().(httpx.Principal)
	body := h.identity.lastBody.Load().(map[string]any)
	if p.TenantID != tid || p.UserID != h.adminID || !p.HasRole("owner") || toStrings(body["roles"])[0] != "owner" {
		t.Fatalf("invite principal=%+v body=%v", p, body)
	}
	ev := h.outboxEvents(t, ops.EventTenantCreated)
	if len(ev) != 1 || ev[0]["tenant_id"] != tid.String() || ev[0]["slug"] != "rupkotha-bd" || ev[0]["_envelope_tenant"] != tid.String() {
		t.Fatalf("tenant.created = %v", ev)
	}
	if _, has := ev[0]["owner"]; has {
		t.Fatal("ops.tenant.created must not carry personal data")
	}
	if dis := h.outboxEvents(t, ops.EventModuleDisabled); len(dis) != 1 || dis[0]["module_id"] != "probedep" {
		t.Fatalf("initially disabled modules must be announced: %v", dis)
	}
	if rows := h.auditRows(t, "ops.tenant.created"); len(rows) != 1 {
		t.Fatal("tenant creation audit")
	}
	// duplicate slug, invalid input
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "rupkotha-bd", "name": "Again"}, http.StatusConflict)); p.Code != "slug_taken" {
		t.Fatalf("dup: %+v", p)
	}
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "X", "name": ""}, http.StatusBadRequest)); len(p.Errors) != 2 {
		t.Fatalf("invalid: %+v", p)
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "deps-bad", "name": "x", "modules": map[string]bool{"probe": false}}, http.StatusUnprocessableEntity))
	// failed owner provisioning rolls the tenant back (slug stays free)
	h.identity.fail.Store(true)
	p2 := asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "half-made", "name": "Half", "owner": map[string]any{"email": "a@b.test"}}, http.StatusUnprocessableEntity))
	if len(p2.Errors) != 1 || p2.Errors[0].Field != "owner.email" {
		t.Fatalf("owner failure: %+v", p2)
	}
	h.identity.fail.Store(false)
	if _, err := h.Deps.Platform.Tenancy.TenantBySlug(context.Background(), "half-made"); err == nil {
		t.Fatal("tenant must be rolled back when the owner cannot be created")
	}
	h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "half-made", "name": "Half"}, http.StatusCreated)
	// tenant creation can be switched off
	h.do(t, "PUT", "/ops/v1/flags", h.admin, map[string]any{"key": ops.FlagTenantCreation, "value": false}, http.StatusOK)
	h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "blocked", "name": "Blocked"}, http.StatusForbidden)
	h.do(t, "PUT", "/ops/v1/flags", h.admin, map[string]any{"key": ops.FlagTenantCreation, "value": nil}, http.StatusOK)

	// list, search, detail
	page := decode[httpx.Page[ops.TenantRow]](t, h.do(t, "GET", "/ops/v1/tenants?q=rupkotha", h.admin, nil, http.StatusOK))
	if len(page.Data) != 1 || page.Data[0].DisabledModules != 1 {
		t.Fatalf("search = %+v", page)
	}
	first := decode[httpx.Page[ops.TenantRow]](t, h.do(t, "GET", "/ops/v1/tenants?limit=1", h.admin, nil, http.StatusOK))
	if len(first.Data) != 1 || first.NextCursor == "" {
		t.Fatalf("paging = %+v", first)
	}
	second := decode[httpx.Page[ops.TenantRow]](t, h.do(t, "GET", "/ops/v1/tenants?limit=1&cursor="+first.NextCursor, h.admin, nil, http.StatusOK))
	if len(second.Data) != 1 || second.Data[0].ID == first.Data[0].ID {
		t.Fatalf("second page = %+v", second)
	}
	detail := decode[ops.TenantDetail](t, h.do(t, "GET", "/ops/v1/tenants/"+tid.String()+"?reason=support+ticket+42", h.admin, nil, http.StatusOK))
	if detail.Modules["probedep"] || !detail.Modules["probe"] || len(detail.ModuleStates) == 0 || detail.Usage.Jobs == nil {
		t.Fatalf("detail = %+v", detail)
	}
	views := h.auditRows(t, "ops.tenant_data.viewed")
	if len(views) != 1 || !strings.Contains(string(views[0].After), "support ticket 42") {
		t.Fatalf("view audit = %+v", views)
	}
	if ev := h.outboxEvents(t, ops.EventTenantDataViewed); len(ev) != 1 || ev[0]["resource"] != "platform.tenant" {
		t.Fatalf("viewed events = %v", ev)
	}
	// a second read inside the window is not re-audited
	h.do(t, "GET", "/ops/v1/tenants/"+tid.String(), h.admin, nil, http.StatusOK)
	if len(h.auditRows(t, "ops.tenant_data.viewed")) != 1 {
		t.Fatal("tenant read audit must be de-duplicated within the window")
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/tenants/"+uuid.NewString(), h.admin, nil, http.StatusNotFound))

	// suspend → 403 tenant_suspended on /v1, reactivate
	userTok := h.TokenFor(t, tid, ids.New(), "owner")
	h.do(t, "GET", "/v1/probe/ping", userTok, nil, http.StatusOK)
	upd := decode[tenancy.Tenant](t, h.do(t, "PATCH", "/ops/v1/tenants/"+tid.String(), h.admin,
		map[string]any{"status": "suspended", "reason": "unpaid invoice"}, http.StatusOK))
	if upd.Status != "suspended" {
		t.Fatalf("updated = %+v", upd)
	}
	if p := asProblem(t, h.do(t, "GET", "/v1/probe/ping", userTok, nil, http.StatusForbidden)); p.Code != "tenant_suspended" {
		t.Fatalf("suspended: %+v", p)
	}
	sc := h.outboxEvents(t, ops.EventTenantStatusChanged)
	if len(sc) != 1 || sc[0]["from"] != "active" || sc[0]["to"] != "suspended" || sc[0]["reason"] != "unpaid invoice" {
		t.Fatalf("status_changed = %v", sc)
	}
	h.do(t, "PUT", "/ops/v1/tenants/"+tid.String(), h.admin, map[string]any{"status": "active"}, http.StatusOK)
	h.do(t, "GET", "/v1/probe/ping", userTok, nil, http.StatusOK)
	asProblem(t, h.do(t, "PATCH", "/ops/v1/tenants/"+tid.String(), h.admin, map[string]any{"status": "deleted"}, http.StatusBadRequest))
	md := decode[tenancy.Tenant](t, h.do(t, "PATCH", "/ops/v1/tenants/"+tid.String(), h.admin,
		map[string]any{"metadata": map[string]any{"kam": "Nadia", "segment": nil}}, http.StatusOK))
	if md.Metadata["kam"] != "Nadia" || md.Metadata["segment"] != nil {
		t.Fatalf("metadata merge = %v", md.Metadata)
	}
	if rows := h.auditRows(t, "ops.tenant.status_changed"); len(rows) != 2 {
		t.Fatalf("status audits = %d", len(rows))
	}

	// module enablement with dependency rules
	set := func(module string, body map[string]any, want int) *httptest.ResponseRecorder {
		return h.do(t, "PUT", "/ops/v1/tenants/"+tid.String()+"/modules/"+module, h.admin, body, want)
	}
	set("probedep", map[string]any{"enabled": true}, http.StatusOK)
	if p := asProblem(t, set("probe", map[string]any{"enabled": false}, http.StatusUnprocessableEntity)); p.Code != "dependents_enabled" {
		t.Fatalf("dependents: %+v", p)
	}
	res := decode[ops.SetModuleResult](t, set("probe", map[string]any{"enabled": false, "force": true, "reason": "merchant asked"}, http.StatusOK))
	if !res.Changed || res.Enabled {
		t.Fatalf("set = %+v", res)
	}
	if p := asProblem(t, h.do(t, "GET", "/v1/probe/ping", userTok, nil, http.StatusForbidden)); p.Code != "module_disabled" {
		t.Fatalf("disabled: %+v", p)
	}
	set("probedep", map[string]any{"enabled": false}, http.StatusOK)
	if p := asProblem(t, set("probedep", map[string]any{"enabled": true}, http.StatusUnprocessableEntity)); p.Code != "dependency_disabled" {
		t.Fatalf("dependency: %+v", p)
	}
	if p := asProblem(t, set("ops", map[string]any{"enabled": false}, http.StatusUnprocessableEntity)); p.Code != "module_protected" {
		t.Fatalf("protected: %+v", p)
	}
	noop := decode[ops.SetModuleResult](t, set("probedep", map[string]any{"enabled": false}, http.StatusOK))
	if noop.Changed {
		t.Fatal("no-op toggle reported a change")
	}
	set("probe", map[string]any{"enabled": true}, http.StatusOK)
	h.do(t, "GET", "/v1/probe/ping", userTok, nil, http.StatusOK)
	en := h.outboxEvents(t, ops.EventModuleEnabled)
	if len(en) == 0 || en[len(en)-1]["module_id"] != "probe" || en[len(en)-1]["tenant_id"] != tid.String() || en[len(en)-1]["by"] == "" {
		t.Fatalf("module.enabled = %v", en)
	}
	mods := decode[map[string][]ops.TenantModule](t, h.do(t, "GET", "/ops/v1/tenants/"+tid.String()+"/modules", h.admin, nil, http.StatusOK))
	if len(mods["data"]) != 4 {
		t.Fatalf("modules = %+v", mods)
	}
}

func TestFlagsCRUD(t *testing.T) {
	h := newHarness(t)
	list := decode[map[string][]flags.State](t, h.do(t, "GET", "/ops/v1/flags?module=probe", h.admin, nil, http.StatusOK))
	if len(list["data"]) != 1 || list["data"][0].Key != "probe.beta" || list["data"][0].Effective {
		t.Fatalf("flags = %+v", list)
	}
	st := decode[flags.State](t, h.do(t, "PUT", "/ops/v1/flags", h.admin, map[string]any{"key": "probe.beta", "value": true, "reason": "rollout"}, http.StatusOK))
	if !st.Effective || st.Global == nil || !*st.Global {
		t.Fatalf("global set = %+v", st)
	}
	if !h.Deps.Flags.Enabled(context.Background(), h.Tenant, "probe.beta") {
		t.Fatal("flag not effective")
	}
	tst := decode[flags.State](t, h.do(t, "PUT", "/ops/v1/flags/probe.beta", h.admin, map[string]any{"value": false, "tenant_id": h.Tenant}, http.StatusOK))
	if tst.Effective || tst.Tenant == nil || *tst.Tenant {
		t.Fatalf("tenant set = %+v", tst)
	}
	if h.Deps.Flags.Enabled(context.Background(), h.Tenant, "probe.beta") {
		t.Fatal("tenant override not effective")
	}
	detail := decode[ops.FlagDetail](t, h.do(t, "GET", "/ops/v1/flags/probe.beta", h.admin, nil, http.StatusOK))
	if len(detail.Overrides) != 2 || detail.Overrides[0].TenantID != nil {
		t.Fatalf("overrides = %+v", detail.Overrides)
	}
	cleared := decode[flags.State](t, h.do(t, "DELETE", "/ops/v1/flags/probe.beta?tenant_id="+h.Tenant.String(), h.admin, nil, http.StatusOK))
	if !cleared.Effective || cleared.Tenant != nil {
		t.Fatalf("cleared = %+v", cleared)
	}
	h.do(t, "DELETE", "/ops/v1/flags/probe.beta?tenant_id="+h.Tenant.String(), h.admin, nil, http.StatusOK) // idempotent
	ev := h.outboxEvents(t, ops.EventFlagChanged)
	if len(ev) != 3 || ev[0]["enabled"] != true || ev[1]["enabled"] != false || ev[2]["cleared"] != true || ev[2]["enabled"] != true {
		t.Fatalf("flag events = %v", ev)
	}
	if len(h.auditRows(t, "ops.flag.set")) != 2 || len(h.auditRows(t, "ops.flag.cleared")) != 1 {
		t.Fatal("flag audits")
	}
	asProblem(t, h.do(t, "PUT", "/ops/v1/flags", h.admin, map[string]any{"key": "probe.nope", "value": true}, http.StatusNotFound))
	asProblem(t, h.do(t, "PUT", "/ops/v1/flags/probe.beta", h.admin, map[string]any{"key": "other.key", "value": true}, http.StatusBadRequest))
	asProblem(t, h.do(t, "PUT", "/ops/v1/flags", h.admin, map[string]any{"key": "probe.beta", "value": true, "tenant_id": uuid.New()}, http.StatusNotFound))
}

func TestActions(t *testing.T) {
	h := newHarness(t)
	tid := h.Tenant
	path := "/ops/v1/modules/probe/actions/probe.rotate_token"
	if p := asProblem(t, h.do(t, "POST", path, h.admin, map[string]any{"tenant_id": tid, "input": map[string]any{"password": "hunter2"}}, http.StatusUnprocessableEntity)); p.Code != "confirmation_required" {
		t.Fatalf("confirm: %+v", p)
	}
	asProblem(t, h.do(t, "POST", path, h.admin, map[string]any{"confirm": true, "input": map[string]any{"password": "hunter2"}}, http.StatusBadRequest)) // tenant missing
	asProblem(t, h.do(t, "POST", path, h.admin, map[string]any{"tenant_id": tid, "confirm": true, "input": map[string]any{}}, http.StatusBadRequest))    // schema
	asProblem(t, h.do(t, "POST", "/ops/v1/modules/probedep/actions/probe.rotate_token", h.admin, map[string]any{}, http.StatusNotFound))
	res := decode[ops.ActionResult](t, h.do(t, "POST", path, h.admin, map[string]any{"tenant_id": tid, "confirm": true,
		"input": map[string]any{"password": "hunter2"}, "reason": "leaked token"}, http.StatusOK))
	r, _ := res.Result.(map[string]any)
	token, _ := r["token"].(string)
	if !res.OK || !res.Dangerous || !strings.HasPrefix(token, "new-secret-token-") {
		t.Fatalf("result = %+v", res)
	}
	rows := h.auditRows(t, "probe.rotate_token")
	if len(rows) != 1 || rows[0].TenantID == nil || *rows[0].TenantID != tid {
		t.Fatalf("action audit = %+v", rows)
	}
	assertNoSecrets(t, string(rows[0].Before)+string(rows[0].After), "hunter2", token)
	if !strings.Contains(string(rows[0].Before), "leaked token") {
		t.Fatalf("reason not audited: %s", rows[0].Before)
	}
	ev := h.outboxEvents(t, ops.EventActionExecuted)
	if len(ev) != 1 || ev[0]["action_key"] != "probe.rotate_token" || ev[0]["outcome"] != "ok" || ev[0]["dangerous"] != true || ev[0]["scope"] != "tenant" {
		t.Fatalf("action event = %v", ev)
	}
	// failures are audited and announced too
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/modules/probe/actions/probe.noop", h.admin, map[string]any{"input": map[string]any{"fail": true}}, http.StatusUnprocessableEntity)); p.Code != "probe_failed" {
		t.Fatalf("fail: %+v", p)
	}
	if ev := h.outboxEvents(t, ops.EventActionExecuted); len(ev) != 2 || ev[1]["outcome"] != "failed" {
		t.Fatalf("failed action event = %v", ev)
	}
	list := decode[map[string][]ops.ActionView](t, h.do(t, "GET", "/ops/v1/modules/probe/actions", h.admin, nil, http.StatusOK))
	var rotate ops.ActionView
	for _, a := range list["data"] {
		if a.Key == "probe.rotate_token" {
			rotate = a
		}
	}
	if !rotate.Runnable || rotate.LastRun == nil || !rotate.LastRun.OK {
		t.Fatalf("actions = %+v", list)
	}

	// ops's own actions
	vac := decode[ops.ActionResult](t, h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.vacuum_idempotency_keys", h.admin,
		map[string]any{"input": map[string]any{"dry_run": true}}, http.StatusOK))
	if vr, _ := vac.Result.(map[string]any); vr["dry_run"] != true {
		t.Fatalf("vacuum = %+v", vac)
	}
	h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.vacuum_idempotency_keys", h.admin, map[string]any{"input": map[string]any{"stale_in_progress_minutes": 5}}, http.StatusOK)
	h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.prune_events_buffer", h.admin, map[string]any{}, http.StatusUnprocessableEntity)
	pr := decode[ops.ActionResult](t, h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.prune_events_buffer", h.admin,
		map[string]any{"confirm": true, "input": map[string]any{"older_than_hours": 24, "dry_run": true}}, http.StatusOK))
	if prr, _ := pr.Result.(map[string]any); prr["outbox_rows"] == nil {
		t.Fatalf("prune dry run = %+v", pr)
	}
	h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.prune_events_buffer", h.admin, map[string]any{"confirm": true, "input": map[string]any{"older_than_hours": 24}}, http.StatusOK)
	ar := decode[ops.ActionResult](t, h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.enforce_audit_retention", h.admin,
		map[string]any{"confirm": true, "input": map[string]any{"dry_run": true}}, http.StatusOK))
	if arr, _ := ar.Result.(map[string]any); arr["retention_days"] != 2555.0 || arr["prune_function"] != true {
		t.Fatalf("retention = %+v", ar)
	}
	h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.invalidate_caches", h.admin, map[string]any{}, http.StatusOK)
	// the daily retention job runs
	if _, err := h.Deps.Jobs.Enqueue(context.Background(), jobs.Job{Kind: ops.JobAuditRetention}); err != nil {
		t.Fatal(err)
	}
	if n := h.RunJobs(t, ops.JobAuditRetention); n != 1 {
		t.Fatalf("retention job runs = %d", n)
	}
}

func TestIncidentsCRUD(t *testing.T) {
	h := newHarness(t)
	inc := decode[ops.Incident](t, h.do(t, "POST", "/ops/v1/incidents", h.admin, map[string]any{
		"title": "Checkout down for Dhaka Threads", "severity": "sev1", "module_id": "probe", "tenant_id": h.Tenant,
		"summary": "customers see 500 on submit"}, http.StatusCreated))
	if !strings.HasPrefix(inc.Code, "INC-") || inc.Status != "investigating" || inc.Draft || len(inc.Timeline) != 1 {
		t.Fatalf("created = %+v", inc)
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/incidents", h.admin, map[string]any{"title": "", "severity": "sev9", "module_id": "nope"}, http.StatusBadRequest))
	tl := decode[ops.Incident](t, h.do(t, "POST", "/ops/v1/incidents/"+inc.Code+"/timeline", h.admin,
		map[string]any{"note": "Rolled back release 1.4.2", "status": "identified"}, http.StatusCreated))
	if tl.Status != "identified" || len(tl.Timeline) != 2 || tl.Timeline[1].Note != "Rolled back release 1.4.2" {
		t.Fatalf("timeline = %+v", tl)
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/incidents/"+inc.Code+"/timeline", h.admin, map[string]any{"note": "  "}, http.StatusBadRequest))
	pt := decode[ops.Incident](t, h.do(t, "PATCH", "/ops/v1/incidents/"+inc.ID.String(), h.admin, map[string]any{"severity": "sev2"}, http.StatusOK))
	if pt.Severity != "sev2" {
		t.Fatalf("patch = %+v", pt)
	}
	open := decode[httpx.Page[ops.Incident]](t, h.do(t, "GET", "/ops/v1/incidents?status=open", h.admin, nil, http.StatusOK))
	if len(open.Data) != 1 {
		t.Fatalf("open = %+v", open)
	}
	res := decode[ops.Incident](t, h.do(t, "POST", "/ops/v1/incidents/"+inc.Code+"/resolve", h.admin,
		map[string]any{"root_cause": "bad migration", "note": "verified"}, http.StatusOK))
	if res.Status != "resolved" || res.ResolvedAt == nil || res.RootCause != "bad migration" {
		t.Fatalf("resolved = %+v", res)
	}
	if open := decode[httpx.Page[ops.Incident]](t, h.do(t, "GET", "/ops/v1/incidents?status=open", h.admin, nil, http.StatusOK)); len(open.Data) != 0 {
		t.Fatalf("still open = %+v", open)
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/incidents?status=weird", h.admin, nil, http.StatusBadRequest))
	if p := asProblem(t, h.do(t, "DELETE", "/ops/v1/incidents/"+inc.Code, h.admin, nil, http.StatusUnprocessableEntity)); p.Code != "incident_not_draft" {
		t.Fatalf("delete confirmed: %+v", p)
	}
	if len(h.outboxEvents(t, ops.EventIncidentOpened)) != 1 || len(h.outboxEvents(t, ops.EventIncidentUpdated)) != 2 ||
		len(h.outboxEvents(t, ops.EventIncidentResolved)) != 1 {
		t.Fatal("incident events")
	}
	// drafts (from kill switches) can be confirmed or deleted
	ks := decode[ops.KillSwitchView](t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "test drill"}, http.StatusCreated))
	drafts := decode[httpx.Page[ops.Incident]](t, h.do(t, "GET", "/ops/v1/incidents?draft=true", h.admin, nil, http.StatusOK))
	if len(drafts.Data) != 1 || drafts.Data[0].Code != ks.IncidentCode {
		t.Fatalf("drafts = %+v", drafts)
	}
	h.do(t, "DELETE", "/ops/v1/incidents/"+ks.IncidentCode, h.admin, nil, http.StatusNoContent)
	asProblem(t, h.do(t, "GET", "/ops/v1/incidents/"+ks.IncidentCode, h.admin, nil, http.StatusNotFound))
	last := h.outboxEvents(t, ops.EventIncidentResolved)
	if last[len(last)-1]["dismissed"] != true {
		t.Fatalf("dismissal event = %v", last)
	}
	// releasing the switch after the draft was deleted still works
	h.do(t, "DELETE", "/ops/v1/modules/probe/kill-switch", h.admin, nil, http.StatusOK)
}

func TestJobsOutboxAndEvents(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	tid := h.Tenant
	// a job that dies, then gets retried
	jid, err := h.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "probe.work", TenantID: &tid, Payload: jobs.MustJSON(map[string]any{"fail": true})})
	if err != nil {
		t.Fatal(err)
	}
	h.RunJobs(t, "probe.work")
	dead := decode[httpx.Page[jobs.Job]](t, h.do(t, "GET", "/ops/v1/jobs?status=dead", h.admin, nil, http.StatusOK))
	if len(dead.Data) != 1 || dead.Data[0].ID != jid {
		t.Fatalf("dead = %+v", dead)
	}
	mj := decode[ops.ModuleJobs](t, h.do(t, "GET", "/ops/v1/modules/probe/jobs", h.admin, nil, http.StatusOK))
	if len(mj.Data) != 1 || len(mj.Kinds) != 1 || len(mj.Stats) != 1 || mj.Stats[0].Dead != 1 {
		t.Fatalf("module jobs = %+v", mj)
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/modules/probe/jobs?kind=ops.x", h.admin, nil, http.StatusBadRequest))
	rj := decode[jobs.Job](t, h.do(t, "POST", "/ops/v1/jobs/"+jid.String()+"/retry", h.admin, nil, http.StatusOK))
	if rj.Status != "pending" || rj.Attempts != 0 {
		t.Fatalf("retried = %+v", rj)
	}
	cj := decode[jobs.Job](t, h.do(t, "POST", "/ops/v1/jobs/"+jid.String()+"/cancel", h.admin, map[string]any{"reason": "not needed"}, http.StatusOK))
	if cj.Status != "dead" || !strings.Contains(cj.LastError, "not needed") {
		t.Fatalf("cancelled = %+v", cj)
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/jobs/"+jid.String()+"/cancel", h.admin, map[string]any{"reason": ""}, http.StatusBadRequest))
	if len(h.auditRows(t, "ops.job.retried")) != 1 || len(h.auditRows(t, "ops.job.cancelled")) != 1 {
		t.Fatal("job audits")
	}
	h.do(t, "GET", "/ops/v1/jobs/"+jid.String(), h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/jobs/stats", h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/jobs?limit=1", h.admin, nil, http.StatusOK)

	// an event whose handler dead-letters, then a replay
	var evID string
	err = h.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		e := events.MustNew(tid, "probe.thing.happened", "thing-1", map[string]any{"fail": true})
		evID = e.ID.String()
		return h.Deps.Bus.PublishTx(ctx, tx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Drain(t)
	ob := decode[ops.OutboxView](t, h.do(t, "GET", "/ops/v1/outbox", h.admin, nil, http.StatusOK))
	if ob.DeadLetters != 1 || len(ob.DeadLetterList) != 1 || ob.DeadLetterList[0].Consumer != "probe__on_thing" {
		t.Fatalf("outbox = %+v", ob)
	}
	dl := decode[httpx.Page[events.DeadLetter]](t, h.do(t, "GET", "/ops/v1/outbox/dead-letters?consumer=probe__on_thing", h.admin, nil, http.StatusOK))
	if len(dl.Data) != 1 {
		t.Fatalf("dead letters = %+v", dl)
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/outbox/replay", h.admin, map[string]any{}, http.StatusBadRequest))
	asProblem(t, h.do(t, "POST", "/ops/v1/outbox/replay", h.admin, map[string]any{"consumer": "Bad Name", "all": true}, http.StatusBadRequest))
	rr := decode[ops.ReplayResult](t, h.do(t, "POST", "/ops/v1/outbox/replay", h.admin,
		map[string]any{"ids": []string{evID, uuid.NewString()}, "reason": "handler fixed"}, http.StatusOK))
	if rr.Replayed != 1 || len(rr.Missing) != 1 {
		t.Fatalf("replay = %+v", rr)
	}
	h.do(t, "POST", "/ops/v1/outbox/replay", h.admin, map[string]any{"retry_failing": true}, http.StatusOK)
	if len(h.auditRows(t, "ops.outbox.replayed")) != 2 {
		t.Fatal("replay audits")
	}

	// recent events, module events (published and consumed)
	recent := decode[httpx.Page[ops.EventRecord]](t, h.do(t, "GET", "/ops/v1/events/recent?type=probe.", h.admin, nil, http.StatusOK))
	if len(recent.Data) != 1 || recent.Data[0].Type != "probe.thing.happened" {
		t.Fatalf("recent = %+v", recent)
	}
	pub := decode[httpx.Page[ops.EventRecord]](t, h.do(t, "GET", "/ops/v1/modules/probe/events", h.admin, nil, http.StatusOK))
	if len(pub.Data) != 1 {
		t.Fatalf("published = %+v", pub)
	}
	h.Drain(t) // the replayed event dead-letters again
	con := decode[httpx.Page[ops.EventRecord]](t, h.do(t, "GET", "/ops/v1/modules/probe/events?kind=consumed", h.admin, nil, http.StatusOK))
	if len(con.Data) != 1 || con.Data[0].Consumer != "probe__on_thing" || con.Data[0].ConsumeState != "dead" {
		t.Fatalf("consumed = %+v", con)
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/modules/probe/events?kind=sideways", h.admin, nil, http.StatusBadRequest))
	h.do(t, "GET", "/ops/v1/events/recent?tenant_id="+tid.String()+"&since=2026-01-01T00:00:00Z", h.admin, nil, http.StatusOK)
	asProblem(t, h.do(t, "GET", "/ops/v1/events/recent?since=yesterday", h.admin, nil, http.StatusBadRequest))
	asProblem(t, h.do(t, "GET", "/ops/v1/events/recent?cursor=bm90LWpzb24", h.admin, nil, http.StatusBadRequest))
}

func TestOverviewModulesSystemAudit(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// an order event so "orders today" has something to count
	err := h.DB.InTenantTx(ctx, h.Tenant, func(tx pgx.Tx) error {
		e := events.MustNew(h.Tenant, "sales.order.created", "o1", map[string]any{"order_id": ids.New(), "total_minor": 125000, "currency": "BDT"})
		e.Source = "sales"
		return h.Deps.Bus.PublishTx(ctx, tx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "drill for overview"}, http.StatusCreated)
	ov := decode[ops.Overview](t, h.do(t, "GET", "/ops/v1/overview?fresh=true", h.admin, nil, http.StatusOK))
	if ov.Tenants["active"] < 1 || ov.Tenants["total"] < 1 || ov.OrdersToday.Count != 1 || ov.OrdersToday.ValueMinor["BDT"] != 125000 ||
		len(ov.OrdersToday.ByTenant) != 1 || ov.KillSwitches != 1 || ov.Incidents["total"] != 1 || ov.Events.Last24h < 2 ||
		ov.Integrations.Mode != "simulator" || ov.System.Status == "" {
		t.Fatalf("overview = %+v", ov)
	}
	rows := map[string]ops.ModuleHealthRow{}
	for _, r := range ov.Modules {
		rows[r.ID] = r
	}
	if !rows["probe"].KilledGlobal || rows["probe"].Status != "ok" || !rows["ops"].MaintenanceExempt || len(rows) != 4 {
		t.Fatalf("matrix = %+v", rows)
	}
	mods := decode[httpx.Page[ops.ModuleSummary]](t, h.do(t, "GET", "/ops/v1/modules", h.admin, nil, http.StatusOK))
	if len(mods.Data) != 4 {
		t.Fatalf("modules = %d", len(mods.Data))
	}
	det := decode[ops.ModuleDetail](t, h.do(t, "GET", "/ops/v1/modules/ops", h.admin, nil, http.StatusOK))
	// job kinds: ops.audit_retention and ops.finish_tenant_creation (BUG-0133)
	if len(det.Migrations) < 2 || !det.Protected || len(det.JobKinds) != 2 || len(det.Actions) != 7 || len(det.Flags) != 3 ||
		len(det.Ports) == 0 || !det.Capabilities.Router {
		t.Fatalf("ops detail = %+v", det)
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/modules/nope", h.admin, nil, http.StatusNotFound))
	met := decode[ops.ModuleMetrics](t, h.do(t, "GET", "/ops/v1/modules/ops/metrics", h.admin, nil, http.StatusOK))
	if len(met.Declared) == 0 || len(met.Process) == 0 || len(met.HTTP) == 0 {
		t.Fatalf("metrics = %+v", met)
	}
	h.do(t, "GET", "/ops/v1/modules/probe/flags", h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/modules/probe/kill-switch", h.admin, nil, http.StatusOK)
	sys := decode[ops.SystemView](t, h.do(t, "GET", "/ops/v1/system", h.admin, nil, http.StatusOK))
	if sys.RelayMode != "inprocess" || !sys.KBAvailable || len(sys.Modules) != 4 {
		t.Fatalf("system = %+v", sys)
	}
	// what the E2E suite reads before it changes anything: the environment, the alpha acknowledgement and whether
	// this stack is disposable (config.Disposable: dev/test, or a production copy on a reserved test domain)
	if sys.Env != "test" || sys.Alpha || !sys.Disposable {
		t.Fatalf("system env = %q alpha = %v disposable = %v", sys.Env, sys.Alpha, sys.Disposable)
	}
	ms := decode[ops.MetricsSummary](t, h.do(t, "GET", "/ops/v1/metrics/summary?prefix=ops_", h.admin, nil, http.StatusOK))
	if len(ms.Samples) == 0 || ms.Totals["ops_kill_switch_changes_total"] != 1 {
		t.Fatalf("summary = %+v", ms.Totals)
	}
	iv := decode[ops.IntegrationsView](t, h.do(t, "GET", "/ops/v1/integrations", h.admin, nil, http.StatusOK))
	if len(iv.Tenants) == 0 || iv.Tenants[0].Providers["courier.steadfast"] != "simulator" {
		t.Fatalf("integrations matrix = %+v", iv)
	}
	au := decode[httpx.Page[map[string]any]](t, h.do(t, "GET", "/ops/v1/audit?module=ops&limit=5", h.admin, nil, http.StatusOK))
	if len(au.Data) == 0 {
		t.Fatal("audit list empty")
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/audit?from=yesterday", h.admin, nil, http.StatusBadRequest))
	// health of ops itself
	health := h.mod.Health(ctx)
	if health.Status != "ok" || health.Details["kill_switches"] != int64(1) || health.Details["kb_available"] != true {
		t.Fatalf("health = %+v", health)
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	d := h.Deps.ForModule("ops")
	for i := 0; i < 2; i++ {
		if err := h.mod.Seed(ctx, d, h.Tenant); err != nil {
			t.Fatal(err)
		}
	}
	page := decode[httpx.Page[ops.Incident]](t, h.do(t, "GET", "/ops/v1/incidents", h.admin, nil, http.StatusOK))
	if len(page.Data) != 3 {
		t.Fatalf("seeded incidents = %d", len(page.Data))
	}
	var open, tenantScoped int
	for _, in := range page.Data {
		if in.Status != "resolved" {
			open++
		}
		if in.TenantID != nil && *in.TenantID == h.Tenant {
			tenantScoped++
		}
		if in.Source != "seed" || len(in.Timeline) < 3 {
			t.Fatalf("seed incident = %+v", in)
		}
	}
	if open != 1 || tenantScoped != 1 {
		t.Fatalf("open=%d tenant=%d", open, tenantScoped)
	}
	tn, err := h.Deps.Platform.Tenancy.GetTenant(ctx, h.Tenant)
	if err != nil || tn.Metadata["segment"] != "fashion f-commerce" {
		t.Fatalf("metadata = %v %v", tn.Metadata, err)
	}
}
