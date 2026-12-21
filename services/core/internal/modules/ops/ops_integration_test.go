package ops_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestAuthzNonAdminForbidden(t *testing.T) {
	h := newHarness(t)
	owner := h.Token(t, "owner") // tenant owner, not a platform admin
	routes := []struct{ method, path string }{
		{"GET", "/ops/v1/overview"}, {"GET", "/ops/v1/modules"}, {"GET", "/ops/v1/modules/probe/settings"},
		{"PUT", "/ops/v1/modules/probe/settings"}, {"POST", "/ops/v1/modules/probe/kill-switch"},
		{"DELETE", "/ops/v1/modules/probe/kill-switch"}, {"GET", "/ops/v1/tenants"}, {"POST", "/ops/v1/tenants"},
		{"GET", "/ops/v1/kb"}, {"GET", "/ops/v1/kb/README.md"}, {"GET", "/ops/v1/audit"}, {"PUT", "/ops/v1/maintenance"},
		{"POST", "/ops/v1/modules/probe/actions/probe.noop"}, {"GET", "/ops/v1/integrations"}, {"GET", "/ops/v1/system"},
	}
	for _, rt := range routes {
		rec := h.do(t, rt.method, rt.path, owner, map[string]any{}, http.StatusForbidden)
		if p := asProblem(t, rec); p.Code != "platform_admin_required" {
			t.Errorf("%s %s: code %q", rt.method, rt.path, p.Code)
		}
		if rec := h.do(t, rt.method, rt.path, "", nil, http.StatusUnauthorized); asProblem(t, rec).Code != "unauthorized" {
			t.Errorf("%s %s without token", rt.method, rt.path)
		}
	}
	h.do(t, "GET", "/ops/v1/modules", h.admin, nil, http.StatusOK)
	me := decode[map[string]any](t, h.do(t, "GET", "/ops/v1/me", h.admin, nil, http.StatusOK))
	if me["read_only"] != false || !strings.Contains(strings.Join(toStrings(me["permissions"]), ","), "ops.kill_switch.manage") {
		t.Fatalf("me = %v", me)
	}
}

func TestReadOnlyOperators(t *testing.T) {
	h := newHarness(t)
	support := ids.New()
	supportTok := h.adminToken(t, support, "support")
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"read_only_operators": []string{support.String()}}}, http.StatusOK)
	h.do(t, "GET", "/ops/v1/modules/probe/settings", supportTok, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/overview", supportTok, nil, http.StatusOK)
	rec := h.do(t, "PUT", "/ops/v1/modules/probe/settings", supportTok, map[string]any{"values": map[string]any{}}, http.StatusForbidden)
	if p := asProblem(t, rec); p.Code != "permission_denied" {
		t.Fatalf("read-only write: %+v", p)
	}
	h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", supportTok, map[string]any{"reason": "nope nope"}, http.StatusForbidden)
	me := decode[map[string]any](t, h.do(t, "GET", "/ops/v1/me", supportTok, nil, http.StatusOK))
	if me["read_only"] != true {
		t.Fatalf("me = %v", me)
	}
}

func TestSettingsValidationProblemJSON(t *testing.T) {
	h := newHarness(t)
	rec := h.do(t, "PUT", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"audit_retention_days": 5, "maintenance_until": "soon"}}, http.StatusUnprocessableEntity)
	p := asProblem(t, rec)
	if p.Code != "settings_invalid" || len(p.Errors) < 2 {
		t.Fatalf("problem = %+v", p)
	}
	fields := map[string]bool{}
	for _, e := range p.Errors {
		fields[e.Field] = true
		if e.Code == "" || e.Message == "" {
			t.Errorf("field error without code/message: %+v", e)
		}
	}
	if !fields["audit_retention_days"] || !fields["maintenance_until"] {
		t.Fatalf("field errors = %+v", p.Errors)
	}
	p = asProblem(t, h.do(t, "PUT", "/ops/v1/modules/probe/settings", h.admin,
		map[string]any{"values": map[string]any{"bogus": 1}}, http.StatusUnprocessableEntity))
	if p.Code != "settings_invalid" || len(p.Errors) == 0 {
		t.Fatalf("unknown key: %+v", p)
	}
	tid := h.Tenant.String()
	p = asProblem(t, h.do(t, "PUT", "/ops/v1/modules/ops/settings?tenant_id="+tid, h.admin,
		map[string]any{"values": map[string]any{}}, http.StatusUnprocessableEntity))
	if p.Code != "global_only" {
		t.Fatalf("ops tenant layer: %+v", p)
	}
	asProblem(t, h.do(t, "GET", "/ops/v1/modules/nope/settings", h.admin, nil, http.StatusNotFound))
	asProblem(t, h.do(t, "PUT", "/ops/v1/modules/probe/settings", h.admin, `{"values":{},"extra":1}`, http.StatusBadRequest))

	// a valid write is effective, versioned, audited and announced without values
	view := decode[ops.SettingsView](t, h.do(t, "PUT", "/ops/v1/modules/probe/settings?tenant_id="+tid, h.admin,
		map[string]any{"values": map[string]any{"limit": 42}, "reason": "INC-0001 tuning"}, http.StatusOK))
	if view.Effective["limit"] != 42.0 || view.TenantMeta == nil || view.TenantMeta.Version != 1 {
		t.Fatalf("view = %+v", view)
	}
	eff, err := h.Deps.Settings.Effective(context.Background(), h.Tenant, "probe")
	if err != nil || eff["limit"] != 42.0 {
		t.Fatalf("effective = %v %v", eff, err)
	}
	// optimistic concurrency
	p = asProblem(t, h.do(t, "PUT", "/ops/v1/modules/probe/settings?tenant_id="+tid, h.admin,
		map[string]any{"values": map[string]any{"limit": 43}, "expected_version": 7}, http.StatusConflict))
	if p.Code != "settings_version_conflict" {
		t.Fatalf("version conflict: %+v", p)
	}
	h.do(t, "PUT", "/ops/v1/modules/probe/settings?tenant_id="+tid, h.admin,
		map[string]any{"values": map[string]any{"limit": 43}, "expected_version": 1}, http.StatusOK)
	if rows := h.auditRows(t, "ops.settings.updated"); len(rows) != 2 || rows[0].TenantID == nil || *rows[0].TenantID != h.Tenant {
		t.Fatalf("audit rows = %+v", rows)
	}
	evs := h.outboxEvents(t, ops.EventSettingUpdated)
	if len(evs) != 2 || evs[0]["module_id"] != "probe" || evs[0]["_envelope_tenant"] != tid {
		t.Fatalf("events = %v", evs)
	}
	if keys := toStrings(evs[0]["changed_keys"]); len(keys) != 1 || keys[0] != "limit" {
		t.Fatalf("changed_keys = %v", evs[0]["changed_keys"])
	}
	if _, has := evs[0]["values"]; has {
		t.Fatal("ops.setting.updated must not carry values")
	}
	// reset the tenant layer
	view = decode[ops.SettingsView](t, h.do(t, "DELETE", "/ops/v1/modules/probe/settings?tenant_id="+tid+"&reason=back+to+defaults", h.admin, nil, http.StatusOK))
	if view.Tenant != nil || view.Effective["limit"] != 10.0 {
		t.Fatalf("after reset: %+v", view)
	}
	if rows := h.auditRows(t, "ops.settings.reset"); len(rows) != 1 {
		t.Fatalf("reset audit = %v", rows)
	}
}

func TestSecretMaskingRoundTrip(t *testing.T) {
	h := newHarness(t)
	tid := h.Tenant.String()
	path := "/ops/v1/modules/probe/settings?tenant_id=" + tid
	const sfSecret = "steadfast-secret-key-abcdef"
	rec := h.do(t, "PUT", path, h.admin, map[string]any{"values": map[string]any{
		"greeting": "salam", "api_key": probeSecret,
		"credentials": map[string]any{"steadfast": map[string]any{"secret_key": sfSecret, "base_url": "https://portal.steadfast.com.bd"}},
	}}, http.StatusOK)
	assertNoSecrets(t, rec.Body.String(), probeSecret, sfSecret)
	view := decode[ops.SettingsView](t, rec)
	masked, _ := view.Tenant["api_key"].(string)
	if !strings.HasPrefix(masked, "•") || !strings.HasSuffix(masked, "6789") {
		t.Fatalf("masked api_key = %q", masked)
	}
	if view.Effective["greeting"] != "salam" {
		t.Fatalf("plain values must be visible: %v", view.Effective)
	}
	configured := map[string]bool{}
	for _, s := range view.Secrets {
		configured[s.Path] = s.Configured
	}
	if !configured["api_key"] || !configured["credentials.steadfast.secret_key"] {
		t.Fatalf("secrets = %+v", view.Secrets)
	}

	// GET masks too; sending the masked document back (with an edit) keeps the secrets
	get := h.do(t, "GET", path, h.admin, nil, http.StatusOK)
	assertNoSecrets(t, get.Body.String(), probeSecret, sfSecret)
	gv := decode[ops.SettingsView](t, get)
	gv.Tenant["greeting"] = "assalamu alaikum"
	h.do(t, "PUT", path, h.admin, map[string]any{"values": gv.Tenant}, http.StatusOK)
	layer, err := h.Deps.Settings.Get(context.Background(), &h.Tenant, "probe")
	if err != nil {
		t.Fatal(err)
	}
	if layer["api_key"] != probeSecret || layer["greeting"] != "assalamu alaikum" {
		t.Fatalf("stored layer = %v", layer)
	}
	if sf := layer["credentials"].(map[string]any)["steadfast"].(map[string]any); sf["secret_key"] != sfSecret {
		t.Fatalf("nested secret lost: %v", sf)
	}
	// a placeholder for a secret the layer never had is dropped (global stays in force)
	h.do(t, "PUT", "/ops/v1/modules/probe/settings", h.admin, map[string]any{"values": map[string]any{"api_key": "••••••••"}}, http.StatusOK)
	global, _ := h.Deps.Settings.Get(context.Background(), nil, "probe")
	if _, ok := global["api_key"]; ok {
		t.Fatalf("placeholder stored as a value: %v", global)
	}
	// a new real value replaces the stored one (PATCH merges)
	h.do(t, "PATCH", path, h.admin, map[string]any{"values": map[string]any{"api_key": "sk_live_ROTATED_9876543210"}}, http.StatusOK)
	layer, _ = h.Deps.Settings.Get(context.Background(), &h.Tenant, "probe")
	if layer["api_key"] != "sk_live_ROTATED_9876543210" || layer["greeting"] != "assalamu alaikum" {
		t.Fatalf("patch = %v", layer)
	}
	// nothing secret reached the audit log, the outbox or the integrations view
	var auditDump, outboxDump string
	_ = h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		_ = tx.QueryRow(context.Background(), `SELECT coalesce(string_agg(coalesce(before::text,'') || coalesce(after::text,''), ' '), '') FROM platform.audit_log`).Scan(&auditDump)
		return tx.QueryRow(context.Background(), `SELECT coalesce(string_agg(data::text, ' '), '') FROM platform.outbox`).Scan(&outboxDump)
	})
	assertNoSecrets(t, auditDump, probeSecret, sfSecret, "sk_live_ROTATED")
	assertNoSecrets(t, outboxDump, probeSecret, sfSecret, "sk_live_ROTATED")
	integ := h.do(t, "GET", "/ops/v1/integrations?tenant_id="+tid, h.admin, nil, http.StatusOK)
	assertNoSecrets(t, integ.Body.String(), probeSecret, sfSecret, "sk_live_ROTATED")
	iv := decode[ops.IntegrationsView](t, integ)
	var steadfast *ops.ProviderStatus
	for _, m := range iv.Modules {
		for i := range m.Providers {
			if m.ModuleID == "probe" && m.Providers[i].Key == "courier.steadfast" {
				steadfast = &m.Providers[i]
			}
		}
	}
	if steadfast == nil || !steadfast.Configured || steadfast.Mode != "simulator" || len(steadfast.Credentials) != 1 ||
		!strings.HasPrefix(steadfast.Credentials[0].Masked, "•") {
		t.Fatalf("steadfast = %+v", steadfast)
	}
	if rows := h.auditRows(t, "ops.tenant_data.viewed"); len(rows) == 0 {
		t.Fatal("tenant-scoped reads must be audited")
	}
	// the module list masks secret defaults as well
	assertNoSecrets(t, h.do(t, "GET", "/ops/v1/modules", h.admin, nil, http.StatusOK).Body.String(), probeSecret)
}

func assertNoSecrets(t *testing.T, body string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(body, s) {
			t.Fatalf("secret %q leaked: %s", s, body)
		}
	}
}

func toStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func TestKillSwitchEndToEnd(t *testing.T) {
	h := newHarness(t)
	tenantTok := h.Token(t, "owner")
	h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusOK)

	rec := h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "probe loops on customers"}, http.StatusCreated)
	ks := decode[ops.KillSwitchView](t, rec)
	if ks.Scope != "global" || !ks.IncidentNew || !strings.HasPrefix(ks.IncidentCode, "INC-") {
		t.Fatalf("engaged = %+v", ks)
	}
	p := asProblem(t, h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusServiceUnavailable))
	if p.Code != "module_killed" {
		t.Fatalf("killed: %+v", p)
	}
	asProblem(t, h.do(t, "GET", "/public/v1/probe/ping", "", nil, http.StatusServiceUnavailable))
	// other modules keep running
	h.do(t, "GET", "/v1/probedep/ping", tenantTok, nil, http.StatusOK)
	// re-engaging updates the reason (200) and reuses the linked incident
	again := decode[ops.KillSwitchView](t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin,
		map[string]any{"reason": "still looping"}, http.StatusOK))
	if again.IncidentCode != ks.IncidentCode || again.IncidentNew {
		t.Fatalf("re-engage = %+v", again)
	}
	list := decode[map[string][]ops.KillSwitchView](t, h.do(t, "GET", "/ops/v1/kill-switches", h.admin, nil, http.StatusOK))
	if len(list["data"]) != 1 || list["data"][0].Reason != "still looping" {
		t.Fatalf("list = %+v", list)
	}

	rel := decode[ops.ReleaseResult](t, h.do(t, "DELETE", "/ops/v1/modules/probe/kill-switch?reason=fixed", h.admin, nil, http.StatusOK))
	if !rel.Released || len(rel.IncidentCodes) != 1 || rel.IncidentCodes[0] != ks.IncidentCode {
		t.Fatalf("release = %+v", rel)
	}
	h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusOK)
	h.do(t, "GET", "/public/v1/probe/ping", "", nil, http.StatusOK)
	if again := decode[ops.ReleaseResult](t, h.do(t, "DELETE", "/ops/v1/modules/probe/kill-switch", h.admin, nil, http.StatusOK)); again.Released {
		t.Fatal("second release must be a no-op")
	}

	// the draft incident tells the whole story
	inc := decode[ops.Incident](t, h.do(t, "GET", "/ops/v1/incidents/"+ks.IncidentCode, h.admin, nil, http.StatusOK))
	if !inc.Draft || inc.Source != "kill_switch" || inc.ModuleID != "probe" || len(inc.Timeline) != 4 ||
		!strings.Contains(inc.Timeline[3].Note, "released") {
		t.Fatalf("incident = %+v", inc)
	}
	// audit + events
	if len(h.auditRows(t, "ops.kill_switch.engaged")) != 2 || len(h.auditRows(t, "ops.kill_switch.released")) != 1 {
		t.Fatal("kill switch audit rows")
	}
	eng := h.outboxEvents(t, ops.EventKillSwitchEngaged)
	relEv := h.outboxEvents(t, ops.EventKillSwitchReleased)
	if len(eng) != 2 || eng[0]["module_id"] != "probe" || eng[0]["scope"] != "global" || eng[0]["incident_code"] != ks.IncidentCode ||
		eng[0]["tenant_id"] != nil || len(relEv) != 1 || relEv[0]["released_by"] == "" {
		t.Fatalf("events engaged=%v released=%v", eng, relEv)
	}
	if len(h.outboxEvents(t, ops.EventIncidentOpened)) != 1 {
		t.Fatal("auto incident must announce ops.incident.opened")
	}

	// tenant-scoped switch only affects that tenant
	other := testkit.NewTenant(t, h.DB)
	otherTok := h.TokenFor(t, other, ids.New(), "owner")
	tk := decode[ops.KillSwitchView](t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin,
		map[string]any{"reason": "one merchant's config is broken", "tenant_id": other}, http.StatusCreated))
	if tk.Scope != "tenant" {
		t.Fatalf("tenant switch = %+v", tk)
	}
	h.do(t, "GET", "/v1/probe/ping", otherTok, nil, http.StatusServiceUnavailable)
	h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusOK)
	h.do(t, "DELETE", "/ops/v1/modules/probe/kill-switch?tenant_id="+other.String(), h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/v1/probe/ping", otherTok, nil, http.StatusOK)

	// protected modules and bad requests
	for _, id := range []string{"ops", "identity"} {
		if p := asProblem(t, h.do(t, "POST", "/ops/v1/modules/"+id+"/kill-switch", h.admin, map[string]any{"reason": "try it"}, http.StatusUnprocessableEntity)); p.Code != "kill_switch_forbidden" {
			t.Fatalf("%s: %+v", id, p)
		}
	}
	asProblem(t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": ""}, http.StatusBadRequest))
	asProblem(t, h.do(t, "POST", "/ops/v1/modules/nope/kill-switch", h.admin, map[string]any{"reason": "abcdef"}, http.StatusNotFound))
	asProblem(t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "abcdef", "incident_code": "INC-9999"}, http.StatusNotFound))
}

func TestKillSwitchLinksExistingIncidentAndTwoPersonRule(t *testing.T) {
	h := newHarness(t)
	inc := decode[ops.Incident](t, h.do(t, "POST", "/ops/v1/incidents", h.admin,
		map[string]any{"title": "Probe double-books parcels", "severity": "sev2", "module_id": "probe"}, http.StatusCreated))
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"require_incident_for_global_kill": true}}, http.StatusOK)
	p := asProblem(t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin, map[string]any{"reason": "no incident"}, http.StatusUnprocessableEntity))
	if p.Code != "global_kill_needs_approval" {
		t.Fatalf("two-person rule: %+v", p)
	}
	ks := decode[ops.KillSwitchView](t, h.do(t, "POST", "/ops/v1/modules/probe/kill-switch", h.admin,
		map[string]any{"reason": inc.Code + ": stop double booking"}, http.StatusCreated))
	if ks.IncidentCode != inc.Code || ks.IncidentNew {
		t.Fatalf("linked = %+v", ks)
	}
	got := decode[ops.Incident](t, h.do(t, "GET", "/ops/v1/incidents/"+inc.ID.String(), h.admin, nil, http.StatusOK))
	if got.Draft || len(got.Timeline) != 2 || !strings.Contains(got.Timeline[1].Note, "Kill switch engaged") {
		t.Fatalf("timeline = %+v", got.Timeline)
	}
	h.do(t, "DELETE", "/ops/v1/modules/probe/kill-switch", h.admin, nil, http.StatusOK)
	// approval by a second operator works without an incident
	h.do(t, "POST", "/ops/v1/modules/probedep/kill-switch", h.admin,
		map[string]any{"reason": "approved stop", "approved_by": "rafiq@owletly.local"}, http.StatusCreated)
}

func TestMaintenanceMode(t *testing.T) {
	h := newHarness(t)
	tenantTok := h.Token(t, "owner")
	mv := decode[ops.MaintenanceView](t, h.do(t, "PUT", "/ops/v1/maintenance", h.admin,
		map[string]any{"enabled": true, "message": "Upgrading the database; back at 03:30", "retry_after_seconds": 120, "reason": "release 1.4"}, http.StatusOK))
	if !mv.Active || mv.Message != "Upgrading the database; back at 03:30" {
		t.Fatalf("maintenance = %+v", mv)
	}
	// default router: authenticated /v1 traffic is refused (guard + authenticator decorator)
	rec := h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusServiceUnavailable)
	p := asProblem(t, rec)
	if p.Code != "maintenance" || p.Detail != "Upgrading the database; back at 03:30" || rec.Header().Get("Retry-After") != "120" {
		t.Fatalf("maintenance problem: %+v %v", p, rec.Header())
	}
	// regression (UI review 2026-12-01): app.NewHandler now resolves the guard from ops'
	// httpx.ModuleChecker port, so unauthenticated /public traffic honours maintenance too
	if p := asProblem(t, h.do(t, "GET", "/public/v1/probe/ping", "", nil, http.StatusServiceUnavailable)); p.Code != "maintenance" {
		t.Fatalf("default router public: %+v", p)
	}
	h.do(t, "POST", "/hooks/probe/ping", "", nil, http.StatusOK)
	// the control plane and health stay up
	h.do(t, "GET", "/ops/v1/overview", h.admin, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/maintenance", h.admin, nil, http.StatusOK)

	// the explicitly guarded router (h.guarded) behaves the same: /public too, hooks pass, identity exempt
	g := func(method, path, token string, want int) *problem {
		t.Helper()
		rec := testkit.Do(t, h.guarded, method, path, token, nil)
		if rec.Code != want {
			t.Fatalf("guarded %s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		if rec.Code >= 400 {
			pp := asProblem(t, rec)
			return &pp
		}
		return nil
	}
	if p := g("GET", "/public/v1/probe/ping", "", http.StatusServiceUnavailable); p.Code != "maintenance" {
		t.Fatalf("public: %+v", p)
	}
	if p := g("GET", "/v1/probe/ping", tenantTok, http.StatusServiceUnavailable); p.Code != "maintenance" {
		t.Fatalf("v1: %+v", p)
	}
	g("POST", "/hooks/probe/ping", "", http.StatusOK)
	g("GET", "/ops/v1/overview", h.admin, http.StatusOK)
	if mv := decode[ops.MaintenanceView](t, h.do(t, "GET", "/ops/v1/maintenance", h.admin, nil, http.StatusOK)); !mv.GuardWired {
		t.Fatal("guard_wired should flip once the router calls the guard")
	}
	// allow-listed tenant passes
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"maintenance_allowed_tenant_ids": []string{h.Tenant.String()}}}, http.StatusOK)
	h.do(t, "GET", "/v1/probe/ping", tenantTok, nil, http.StatusOK)
	g("GET", "/v1/probe/ping", tenantTok, http.StatusOK)
	// block hooks when configured
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin, map[string]any{"values": map[string]any{"maintenance_block_hooks": true}}, http.StatusOK)
	g("POST", "/hooks/probe/ping", "", http.StatusServiceUnavailable)
	// a window in the past ends maintenance by itself
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": true, "until": h.Clock.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}, http.StatusOK)
	g("GET", "/public/v1/probe/ping", "", http.StatusOK)
	// off
	h.do(t, "PUT", "/ops/v1/maintenance", h.admin, map[string]any{"enabled": false, "until": ""}, http.StatusOK)
	g("GET", "/public/v1/probe/ping", "", http.StatusOK)
	g("POST", "/hooks/probe/ping", "", http.StatusOK)
	if n := len(h.outboxEvents(t, ops.EventSettingUpdated)); n < 4 {
		t.Fatalf("maintenance changes must be settings events: %d", n)
	}
}

func TestKBEndpointsAndTraversal(t *testing.T) {
	h := newHarness(t)
	tree := decode[map[string][]ops.KBEntry](t, h.do(t, "GET", "/ops/v1/kb", h.admin, nil, http.StatusOK))
	paths := map[string]bool{}
	for _, e := range tree["data"] {
		paths[e.Path] = true
	}
	for _, want := range []string{"README.md", "adr", "adr/0014-manifest-driven-ops.md", "runbooks/kill-switch.md", "logo.png"} {
		if !paths[want] {
			t.Errorf("tree misses %s", want)
		}
	}
	for _, never := range []string{"notes.txt", ".git", ".git/config", "escape.md", "climb.md"} {
		if paths[never] {
			t.Errorf("tree lists %s", never)
		}
	}
	doc := decode[ops.KBDocument](t, h.do(t, "GET", "/ops/v1/kb/adr/0014-manifest-driven-ops.md", h.admin, nil, http.StatusOK))
	if doc.Title != "ADR-0014: Manifest-driven ops" || !strings.Contains(doc.Markdown, "near-immediate") {
		t.Fatalf("doc = %+v", doc)
	}
	raw := h.do(t, "GET", "/ops/v1/kb/README.md?raw=1", h.admin, nil, http.StatusOK)
	if !strings.HasPrefix(raw.Header().Get("Content-Type"), "text/markdown") || !strings.HasPrefix(raw.Body.String(), "# Owletly") {
		t.Fatalf("raw: %v %q", raw.Header(), raw.Body.String())
	}
	img := h.do(t, "GET", "/ops/v1/kb/logo.png", h.admin, nil, http.StatusOK)
	if img.Header().Get("Content-Type") != "image/png" || img.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("image headers: %v", img.Header())
	}
	search := decode[map[string]any](t, h.do(t, "GET", "/ops/v1/kb?q=kill+switch", h.admin, nil, http.StatusOK))
	if hits, _ := search["data"].([]any); len(hits) != 2 {
		t.Fatalf("search = %v", search)
	}

	attacks := map[string]int{
		"/ops/v1/kb/../../etc/passwd":                  http.StatusBadRequest,
		"/ops/v1/kb/..%2f..%2f..%2fetc%2fpasswd":       http.StatusBadRequest,
		"/ops/v1/kb/%2e%2e/%2e%2e/etc/passwd":          http.StatusBadRequest,
		"/ops/v1/kb/adr/..%2f..%2fprivate%2fsecret.md": http.StatusBadRequest,
		"/ops/v1/kb/%2fetc%2fpasswd":                   http.StatusBadRequest,
		"/ops/v1/kb/.git/config":                       http.StatusBadRequest,
		"/ops/v1/kb/notes.txt":                         http.StatusBadRequest,
		"/ops/v1/kb/README.md%00.png":                  http.StatusBadRequest,
		"/ops/v1/kb/adr//0014-manifest-driven-ops.md":  http.StatusBadRequest,
		"/ops/v1/kb/..%5c..%5cwindows%5cwin.ini":       http.StatusBadRequest,
		"/ops/v1/kb/escape.md":                         http.StatusNotFound,
		"/ops/v1/kb/climb.md":                          http.StatusNotFound,
		"/ops/v1/kb/missing.md":                        http.StatusNotFound,
	}
	for path, want := range attacks {
		rec := h.do(t, "GET", path, h.admin, nil, 0)
		if rec.Code != want {
			t.Errorf("GET %s = %d, want %d (%s)", path, rec.Code, want, rec.Body.String())
			continue
		}
		assertNoSecrets(t, rec.Body.String(), "SECRET outside", "root:")
	}
	// the re-index action picks up new files immediately
	res := decode[ops.ActionResult](t, h.do(t, "POST", "/ops/v1/modules/ops/actions/ops.reindex_kb", h.admin, map[string]any{}, http.StatusOK))
	if r, _ := res.Result.(map[string]any); r["files"] == nil {
		t.Fatalf("reindex = %+v", res)
	}
}
