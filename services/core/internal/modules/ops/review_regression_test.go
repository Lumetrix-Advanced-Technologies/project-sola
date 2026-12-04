package ops_test

// Regression tests added by the adversarial review of the ops module. Each
// test failed before its fix (bug ids in the comments are the review's; the
// orchestrator maps them to BUG-NNNN in kb/logbook/bugs.md).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// R1: GET /ops/v1/jobs?limit=200 asked the platform queue for 201 rows, which
// it silently resets to 50 — operators saw 50 jobs and no next_cursor.
func TestReviewJobsPaginationAtMaxLimit(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	tid := h.Tenant
	enqueue := func(n int) {
		for i := 0; i < n; i++ {
			if _, err := h.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "probe.work", TenantID: &tid, RunAt: h.Clock.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	enqueue(60)
	page := decode[httpx.Page[jobs.Job]](t, h.do(t, "GET", "/ops/v1/jobs?limit=200&kind=probe.work", h.admin, nil, http.StatusOK))
	if len(page.Data) != 60 || page.NextCursor != "" {
		t.Fatalf("limit=200 over 60 jobs: got %d rows, next %q", len(page.Data), page.NextCursor)
	}
	mj := decode[ops.ModuleJobs](t, h.do(t, "GET", "/ops/v1/modules/probe/jobs?limit=200", h.admin, nil, http.StatusOK))
	if len(mj.Data) != 60 || mj.NextCursor != nil {
		t.Fatalf("module jobs limit=200 over 60 jobs: got %d rows, next %v", len(mj.Data), mj.NextCursor)
	}
	// More than one full page: 200 rows, a cursor, then the rest.
	enqueue(150)
	first := decode[httpx.Page[jobs.Job]](t, h.do(t, "GET", "/ops/v1/jobs?limit=200&kind=probe.work", h.admin, nil, http.StatusOK))
	if len(first.Data) != 200 || first.NextCursor == "" {
		t.Fatalf("first page: %d rows, next %q", len(first.Data), first.NextCursor)
	}
	second := decode[httpx.Page[jobs.Job]](t, h.do(t, "GET", "/ops/v1/jobs?limit=200&kind=probe.work&cursor="+first.NextCursor, h.admin, nil, http.StatusOK))
	if len(second.Data) != 10 || second.NextCursor != "" {
		t.Fatalf("second page: %d rows, next %q", len(second.Data), second.NextCursor)
	}
	mj = decode[ops.ModuleJobs](t, h.do(t, "GET", "/ops/v1/modules/probe/jobs?limit=200", h.admin, nil, http.StatusOK))
	if len(mj.Data) != 200 || mj.NextCursor == nil {
		t.Fatalf("module jobs first page: %d rows, next %v", len(mj.Data), mj.NextCursor)
	}
	// R10: an unknown status is a 400, not an empty list.
	asProblem(t, h.do(t, "GET", "/ops/v1/modules/probe/jobs?status=bogus", h.admin, nil, http.StatusBadRequest))
}

// R2: the action's audit row and ops.action.executed were written with the
// request context, so a client that disconnected after the action ran left
// no audit trail (and got a 500) although the action had taken effect.
func TestReviewActionAuditSurvivesClientDisconnect(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onAction.Store(func() { cancel() }) // the operator closes the tab while the action runs
	req := httptest.NewRequest(http.MethodPost, "/ops/v1/modules/probe/actions/probe.noop", strings.NewReader(`{"reason":"tab closed"}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+h.admin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Handler.ServeHTTP(rec, req)
	h.probe.onAction.Store(func() {})
	if rows := h.auditRows(t, "probe.noop"); len(rows) != 1 {
		t.Fatalf("action ran but %d audit rows were written (status %d: %s)", len(rows), rec.Code, rec.Body.String())
	}
	if ev := h.outboxEvents(t, ops.EventActionExecuted); len(ev) != 1 || ev[0]["outcome"] != "ok" {
		t.Fatalf("ops.action.executed = %v", ev)
	}
}

// R3: when owner provisioning failed because the request was cancelled, the
// compensating delete ran with the cancelled context and left an orphan
// tenant (no owner, no ops.tenant.created) whose slug then blocked retries.
func TestReviewTenantCompensationSurvivesCancellation(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.identity.onCall.Store(func() { cancel() })
	h.identity.fail.Store(true)
	defer func() { h.identity.onCall.Store(func() {}); h.identity.fail.Store(false) }()
	body := `{"slug":"orphan-shop","name":"Orphan Shop","owner":{"email":"owner@orphan.test","name":"O"}}`
	req := httptest.NewRequest(http.MethodPost, "/ops/v1/tenants", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+h.admin)
	req.Header.Set("Content-Type", "application/json")
	h.Handler.ServeHTTP(httptest.NewRecorder(), req)

	var n int
	err := h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.tenants WHERE slug = 'orphan-shop'`).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("a tenant whose owner could not be created must be removed again, even when the request was cancelled")
	}
	// the slug is free for the retry
	h.identity.onCall.Store(func() {})
	h.identity.fail.Store(false)
	h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "orphan-shop", "name": "Orphan Shop",
		"owner": map[string]any{"email": "owner@orphan.test", "name": "O"}}, http.StatusCreated)
}

// R4: PATCH tenants accepted timezone "" (stored as an empty string, which
// time.LoadLocation reads as UTC) and "Local" (the server's zone), moving the
// tenant's day boundaries away from Asia/Dhaka.
func TestReviewTenantPatchRejectsBadTimezone(t *testing.T) {
	h := newHarness(t)
	path := "/ops/v1/tenants/" + h.Tenant.String()
	for _, tz := range []string{"", "  ", "Local"} {
		p := asProblem(t, h.do(t, "PATCH", path, h.admin, map[string]any{"timezone": tz}, http.StatusBadRequest))
		if len(p.Errors) != 1 || p.Errors[0].Field != "timezone" {
			t.Fatalf("timezone %q: %+v", tz, p)
		}
	}
	got := decode[map[string]any](t, h.do(t, "PATCH", path, h.admin, map[string]any{"timezone": " Asia/Dhaka "}, http.StatusOK))
	if got["timezone"] != "Asia/Dhaka" {
		t.Fatalf("timezone = %v", got["timezone"])
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "tz-local", "name": "TZ", "timezone": "Local"}, http.StatusBadRequest))
}

// R5: expected_version did not protect the first write of a layer: two
// operators both editing version 0 both "won" and the second silently
// overwrote the first (no row existed to lock).
func TestReviewConcurrentSettingsVersionCheck(t *testing.T) {
	h := newHarness(t)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := testkit.Do(t, h.Handler, "PUT", "/ops/v1/modules/probe/settings", h.admin,
				map[string]any{"values": map[string]any{"greeting": "hi " + string(rune('a'+i))}, "expected_version": 0})
			codes[i] = rec.Code
		}(i)
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != n-1 {
		t.Fatalf("concurrent first writes with expected_version=0: %d ok, %d conflicts (%v)", ok, conflict, codes)
	}
}

// R6: concurrent engages of the same switch each saw "no switch yet" and
// each auto-opened a draft incident.
func TestReviewConcurrentKillSwitchOpensOneDraft(t *testing.T) {
	h := newHarness(t)
	const n = 6
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = testkit.Do(t, h.Handler, "POST", "/ops/v1/modules/probe/kill-switch", h.admin,
				map[string]any{"reason": "probe loops on customers"}).Code
		}(i)
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusOK {
			t.Fatalf("engage status %v", codes)
		}
	}
	drafts := decode[httpx.Page[ops.Incident]](t, h.do(t, "GET", "/ops/v1/incidents?draft=true", h.admin, nil, http.StatusOK))
	if created != 1 || len(drafts.Data) != 1 {
		t.Fatalf("%d engages reported created, %d draft incidents (want 1 and 1)", created, len(drafts.Data))
	}
	if ev := h.outboxEvents(t, ops.EventIncidentOpened); len(ev) != 1 {
		t.Fatalf("ops.incident.opened published %d times", len(ev))
	}
}

// R7: enablement checks read the tenant's module rows without a lock, so
// disabling a dependency while a dependent was being enabled could leave the
// dependent on and its dependency off.
func TestReviewConcurrentEnablementKeepsDependencies(t *testing.T) {
	h := newHarness(t)
	base := "/ops/v1/tenants/" + h.Tenant.String() + "/modules/"
	for i := 0; i < 8; i++ {
		h.do(t, "PUT", base+"probe", h.admin, map[string]any{"enabled": true}, http.StatusOK)
		h.do(t, "PUT", base+"probedep", h.admin, map[string]any{"enabled": false}, http.StatusOK)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			testkit.Do(t, h.Handler, "PUT", base+"probe", h.admin, map[string]any{"enabled": false})
		}()
		go func() {
			defer wg.Done()
			testkit.Do(t, h.Handler, "PUT", base+"probedep", h.admin, map[string]any{"enabled": true})
		}()
		wg.Wait()
		mods := decode[map[string][]ops.TenantModule](t, h.do(t, "GET", "/ops/v1/tenants/"+h.Tenant.String()+"/modules", h.admin, nil, http.StatusOK))
		state := map[string]bool{}
		for _, m := range mods["data"] {
			state[m.ModuleID] = m.Enabled
		}
		if state["probedep"] && !state["probe"] {
			t.Fatalf("round %d: probedep enabled while its dependency probe is disabled", i)
		}
	}
}

// R8: ops.incident_meta (incident drafts, kill-switch links, target tenant)
// had no row-level security, so any module code running in InTenantTx could
// read or write every row.
func TestReviewIncidentMetaIsPlatformOnly(t *testing.T) {
	h := newHarness(t)
	h.do(t, "POST", "/ops/v1/incidents", h.admin, map[string]any{"title": "Courier API down", "severity": "sev2", "tenant_id": h.Tenant}, http.StatusCreated)
	ctx := context.Background()
	var platform, tenant int
	if err := h.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM ops.incident_meta`).Scan(&platform)
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.DB.InTenantReadTx(ctx, h.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM ops.incident_meta`).Scan(&tenant)
	}); err != nil {
		t.Fatal(err)
	}
	if platform != 1 || tenant != 0 {
		t.Fatalf("incident_meta rows: platform tx sees %d (want 1), tenant tx sees %d (want 0)", platform, tenant)
	}
	other := testkit.NewTenant(t, h.DB)
	err := h.DB.InTenantTx(ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ops.incident_meta SET draft = true`)
		if err != nil {
			return err
		}
		var drafts int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ops.incident_meta WHERE draft`).Scan(&drafts); err != nil {
			return err
		}
		if drafts != 0 {
			t.Errorf("a tenant transaction could flip %d incident drafts", drafts)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// R9: identity could be removed from maintenance_exempt_modules, after which
// the guard refuses /public/v1/identity (sign-in) during maintenance and
// operators whose session expired can no longer reach the console to end it.
func TestReviewIdentityStaysReachableDuringMaintenance(t *testing.T) {
	h := newHarness(t)
	p := asProblem(t, h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"maintenance_exempt_modules": []string{}}}, http.StatusUnprocessableEntity))
	if p.Code != "settings_invalid" || len(p.Errors) == 0 || !strings.Contains(p.Errors[0].Field, "maintenance_exempt_modules") {
		t.Fatalf("dropping identity from the exempt list: %+v", p)
	}
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"maintenance_exempt_modules": []string{"identity", "probedep"}}}, http.StatusOK)
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": true}, http.StatusOK)
	tok := h.Token(t, "owner")
	rec := testkit.Do(t, h.guarded, "POST", "/v1/identity/users", tok, map[string]any{"email": "a@b.test", "name": "A"})
	if rec.Code == http.StatusServiceUnavailable {
		t.Fatalf("identity refused during maintenance: %s", rec.Body.String())
	}
	if rec := testkit.Do(t, h.guarded, "GET", "/v1/probe/ping", tok, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("probe must be in maintenance: %d", rec.Code)
	}
	h.do(t, "GET", "/v1/probedep/ping", tok, nil, http.StatusOK)
}

// R11: one tenant's job payloads (GET jobs/{id}, tenant-filtered job lists)
// were served without the tenant-data read audit (security.md §2.2, D-226).
func TestReviewTenantJobReadsAreAudited(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	tid := h.Tenant
	jid, err := h.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "probe.work", TenantID: &tid, RunAt: h.Clock.Now().Add(time.Hour),
		Payload: jobs.MustJSON(map[string]any{"order": "DT-1001"})})
	if err != nil {
		t.Fatal(err)
	}
	// platform job (no tenant): no audit
	if _, err := h.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "probe.work", RunAt: h.Clock.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	h.do(t, "GET", "/ops/v1/jobs?kind=probe.work", h.admin, nil, http.StatusOK)
	if n := len(h.auditRows(t, "ops.tenant_data.viewed")); n != 0 {
		t.Fatalf("an unfiltered job list is not a single-tenant read: %d audits", n)
	}
	h.do(t, "GET", "/ops/v1/jobs/"+jid.String()+"?reason=INC-0001", h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/jobs?tenant_id="+tid.String(), h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/modules/probe/jobs?tenant_id="+tid.String(), h.admin, nil, http.StatusOK)
	rows := h.auditRows(t, "ops.tenant_data.viewed")
	byResource := map[string]int{}
	for _, r := range rows {
		if r.TenantID == nil || *r.TenantID != tid {
			t.Fatalf("audit tenant = %v", r.TenantID)
		}
		byResource[r.Resource+":"+r.ResourceID]++
	}
	if byResource["platform.job:"+jid.String()] != 1 || byResource["platform.jobs:"] != 1 || byResource["platform.jobs:probe"] != 1 {
		t.Fatalf("tenant job read audits = %v", byResource)
	}
}

// R16: one stored ops setting that no longer decodes (a layer written by an
// older build, or by hand) made service.settings() discard the WHOLE document
// and use the defaults: read-only operators got full write access, the
// two-person rule and maintenance mode silently switched off.
func TestReviewStaleOpsSettingFailsSafe(t *testing.T) {
	h := newHarness(t)
	support := ids.New()
	supportTok := h.adminToken(t, support, "support")
	ctx := context.Background()
	layer := `{"read_only_operators":["` + support.String() + `"],"require_incident_for_global_kill":true,` +
		`"maintenance_mode":true,"health_timeout_ms":"slow"}`
	err := h.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
			VALUES ('ops', NULL, $1::jsonb, 'older build', now())
			ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO UPDATE SET data = EXCLUDED.data`, layer)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Deps.Settings.Invalidate("ops")
	time.Sleep(1100 * time.Millisecond) // the guard caches ops settings for 1 s

	if rec := h.do(t, "PUT", "/ops/v1/modules/probe/settings", supportTok, map[string]any{"values": map[string]any{"limit": 5}}, 0); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only operator wrote settings while one ops setting was stale: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "no incident, no approver"}, 0); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("two-person rule skipped: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, "GET", "/v1/probe/ping", h.Token(t, "owner"), nil, 0); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("maintenance mode silently ended: %d", rec.Code)
	}
	// the stale field itself falls back to its default; the console can repair the layer
	if mv := decode[ops.MaintenanceView](t, h.do(t, "GET", "/ops/v1/maintenance", h.admin, nil, http.StatusOK)); !mv.Enabled {
		t.Fatalf("maintenance view = %+v", mv)
	}
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin, map[string]any{"values": map[string]any{"health_timeout_ms": 1500}}, http.StatusOK)
}

// R17: the tenant-read dedupe counter was bumped BEFORE the audit row was
// written. When the audit write failed (the data was withheld, 500), the
// operator's retry inside tenant_read_audit_window_seconds found the counter
// and was served the tenant's data with no audit row at all.
func TestReviewTenantReadAuditNotSkippedAfterFailure(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testkit.URL(h.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE FUNCTION platform.review_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'audit store unavailable'; END $$;
		CREATE TRIGGER review_fail_audit BEFORE INSERT ON platform.audit_log FOR EACH ROW
			WHEN (NEW.action = 'ops.tenant_data.viewed') EXECUTE FUNCTION platform.review_fail_audit()`); err != nil {
		t.Fatal(err)
	}
	path := "/ops/v1/tenants/" + h.Tenant.String()
	if rec := h.do(t, "GET", path, h.admin, nil, 0); rec.Code < 500 {
		t.Fatalf("a tenant read whose audit failed must not be served: %d", rec.Code)
	}
	if _, err := conn.Exec(ctx, `DROP TRIGGER review_fail_audit ON platform.audit_log`); err != nil {
		t.Fatal(err)
	}
	h.do(t, "GET", path, h.admin, nil, http.StatusOK)
	if n := len(h.auditRows(t, "ops.tenant_data.viewed")); n != 1 {
		t.Fatalf("the retry was served with %d audit rows (want 1)", n)
	}
}

// R18: GET modules/{id}/events?kind=consumed&tenant_id=X ignored tenant_id —
// it returned every tenant's deliveries while auditing the call as a read of
// tenant X only.
func TestReviewConsumedEventsHonourTenantFilter(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	other := testkit.NewTenant(t, h.DB)
	for _, tid := range []uuid.UUID{h.Tenant, other} {
		err := h.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return h.Deps.Bus.PublishTx(ctx, tx, events.MustNew(tid, "probe.thing.happened", "thing", map[string]any{"fail": false}))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	h.Drain(t)
	all := decode[httpx.Page[ops.EventRecord]](t, h.do(t, "GET", "/ops/v1/modules/probe/events?kind=consumed", h.admin, nil, http.StatusOK))
	if len(all.Data) != 2 {
		t.Fatalf("consumed (all tenants) = %d rows", len(all.Data))
	}
	one := decode[httpx.Page[ops.EventRecord]](t, h.do(t, "GET", "/ops/v1/modules/probe/events?kind=consumed&tenant_id="+other.String(), h.admin, nil, http.StatusOK))
	if len(one.Data) != 1 || one.Data[0].TenantID == nil || *one.Data[0].TenantID != other {
		t.Fatalf("consumed for tenant %s = %+v", other, one.Data)
	}
}

// R19: PUT /ops/v1/maintenance decoded "enabled" as a plain bool, so updating
// only the message during maintenance ({"message": "new ETA"}) silently
// switched maintenance OFF for every tenant.
func TestReviewMaintenancePutRequiresEnabled(t *testing.T) {
	h := newHarness(t)
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": true, "message": "Database upgrade"}, http.StatusOK)
	p := asProblem(t, h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"message": "Back at 03:30 +06:00"}, http.StatusBadRequest))
	if len(p.Errors) != 1 || p.Errors[0].Field != "enabled" {
		t.Fatalf("missing enabled: %+v", p)
	}
	mv := decode[ops.MaintenanceView](t, h.do(t, "GET", "/ops/v1/maintenance", h.admin, nil, http.StatusOK))
	if !mv.Active || mv.Message != "Database upgrade" {
		t.Fatalf("maintenance changed by a rejected request: %+v", mv)
	}
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": true, "message": "Back at 03:30 +06:00"}, http.StatusOK)
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": false}, http.StatusOK)
}
