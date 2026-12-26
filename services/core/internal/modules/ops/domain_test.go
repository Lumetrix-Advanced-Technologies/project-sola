package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func TestManifestIsValidAndDefaultsSatisfySchema(t *testing.T) {
	man := New().Manifest()
	if err := module.ValidateManifest(man); err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschemax.Compile("ops-settings", man.Settings.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(man.Settings.Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	for _, a := range man.Actions {
		if _, err := jsonschemax.Compile("a", a.InputSchema); err != nil {
			t.Fatalf("action %s schema: %v", a.Key, err)
		}
	}
	// every declared setting key has a default (the console renders the defaults)
	props := man.Settings.Schema["properties"].(map[string]any)
	for k := range props {
		if _, ok := man.Settings.Defaults[k]; !ok {
			t.Errorf("setting %s has no default", k)
		}
	}
	for k := range man.Settings.Defaults {
		if _, ok := props[k]; !ok {
			t.Errorf("default %s is not in the schema", k)
		}
	}
	// required spec settings
	for _, k := range []string{"maintenance_mode", "maintenance_message", "auto_incident_on_kill_switch", "audit_retention_days"} {
		if _, ok := props[k]; !ok {
			t.Errorf("missing setting %s", k)
		}
	}
	// BUG-0132: the audit log is kept 7 years (security.md §6.3), the default and the minimum
	if man.Settings.Defaults["auto_incident_on_kill_switch"] != true || man.Settings.Defaults["audit_retention_days"] != 2555 {
		t.Errorf("spec defaults changed: %v", man.Settings.Defaults)
	}
	for _, k := range []string{ActionVacuumIdempotency, ActionPruneEvents, ActionReindexKB} {
		found := false
		for _, a := range man.Actions {
			found = found || a.Key == k
		}
		if !found {
			t.Errorf("missing action %s", k)
		}
	}
}

func TestSettingsSchemaRejects(t *testing.T) {
	sch := jsonschemax.MustCompile("ops", New().Manifest().Settings.Schema)
	bad := []map[string]any{
		{"audit_retention_days": 5},
		{"audit_retention_days": 365}, // BUG-0132: below the 7-year floor
		{"maintenance_message": ""},
		{"maintenance_until": "tomorrow"},
		{"maintenance_until": "2026-11-22T03:00+06:00"}, // seconds required (RFC 3339)
		{"maintenance_exempt_modules": []any{"Not A Module"}},
		{"auto_incident_severity": "sev9"},
		{"unknown_key": true},
		{"secret_mask_visible_chars": 5},
	}
	for _, b := range bad {
		doc := mergeInto(New().Manifest().Settings.Defaults, b)
		err := sch.Validate(doc)
		if err == nil {
			t.Errorf("accepted %v", b)
			continue
		}
		if len(apperr.From(err).Fields) == 0 {
			t.Errorf("%v: no field errors", b)
		}
	}
	ok := mergeInto(New().Manifest().Settings.Defaults, map[string]any{"maintenance_until": "2026-11-22T03:00:00+06:00", "maintenance_mode": true})
	if err := sch.Validate(ok); err != nil {
		t.Fatalf("valid doc rejected: %v", err)
	}
}

func mergeInto(base, over map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

func TestSettingsInvalidIs422WithFields(t *testing.T) {
	err := settingsInvalid(apperr.Invalid("validation failed", apperr.Field("x", "schema_minimum", "too small")))
	ae := apperr.From(err)
	if ae.Status() != 422 || ae.Code != "settings_invalid" || len(ae.Fields) != 1 || ae.Fields[0].Field != "x" {
		t.Fatalf("got %+v", ae)
	}
	other := apperr.NotFound("module", "x")
	if settingsInvalid(other) != other {
		t.Fatal("non-validation errors must pass through")
	}
}

func TestKBCleanPath(t *testing.T) {
	ok := map[string]string{
		"README.md":                 "README.md",
		"adr/0014-ops.md":           "adr/0014-ops.md",
		"brand/logo.SVG":            "brand/logo.SVG",
		"architecture/modules/x.md": "architecture/modules/x.md",
		"logbook/inc%20report.md":   "logbook/inc report.md",
		"images/diagram.final.webp": "images/diagram.final.webp",
	}
	for in, want := range ok {
		got, err := kbCleanPath(in)
		if err != nil || got != want {
			t.Errorf("kbCleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "../etc/passwd", "../../etc/passwd.md", "adr/../../secrets.md", "..%2f..%2fetc%2fpasswd", "%2e%2e/%2e%2e/x.md",
		"/etc/passwd", "/abs.md", "a//b.md", "a/./b.md", ".git/config", ".env", "adr/.hidden.md", `adr\..\x.md`,
		"x.txt", "x.go", "a:b.md", "x.md.exe", "notes", "a/b/", "C:/windows/x.md", "x\x00.md", "x%00.md", "%zz.md", "a\nb.md",
		"..", ".", "adr/..",
	}
	for _, in := range bad {
		if got, err := kbCleanPath(in); err == nil {
			t.Errorf("kbCleanPath(%q) accepted as %q", in, got)
		} else if ae := apperr.From(err); ae.Status() != 400 || ae.Code != "kb_path_invalid" {
			t.Errorf("kbCleanPath(%q): %v", in, err)
		}
	}
}

func TestIncidentCodes(t *testing.T) {
	if got := incidentCodeIn("INC-0007: closer quoting wrong price"); got != "INC-0007" {
		t.Fatal(got)
	}
	if got := incidentCodeIn("see inc-12345 and INC-0001"); got != "INC-12345" {
		t.Fatal(got)
	}
	if got := incidentCodeIn("no code INC-12 here"); got != "" {
		t.Fatal(got)
	}
	if normalizeIncidentCode("inc-0042") != "INC-0042" || normalizeIncidentCode("INC-42") != "" || normalizeIncidentCode("x INC-0042") != "" {
		t.Fatal("normalize")
	}
}

func TestValidateKill(t *testing.T) {
	st := defaultSettings()
	tid := uuid.New()
	strict := defaultSettings()
	strict.RequireIncidentForGlobalKill = true
	strict.KillSwitchProtectedModules = []string{"books"}
	cases := []struct {
		name   string
		module string
		in     KillSwitchInput
		st     Settings
		code   string
	}{
		{"identity protected", "identity", KillSwitchInput{Reason: "x y z"}, st, "kill_switch_forbidden"},
		{"ops protected", "ops", KillSwitchInput{Reason: "x y z"}, st, "kill_switch_forbidden"},
		{"extra protected", "books", KillSwitchInput{Reason: "broken"}, strict, "kill_switch_forbidden"},
		{"reason required", "closer", KillSwitchInput{Reason: " "}, st, "validation_failed"},
		{"reason too long", "closer", KillSwitchInput{Reason: strings.Repeat("x", 501)}, st, "validation_failed"},
		{"bad incident code", "closer", KillSwitchInput{Reason: "abc", IncidentCode: "INC7"}, st, "validation_failed"},
		{"ok global", "closer", KillSwitchInput{Reason: "loops on a customer"}, st, ""},
		{"strict global needs approval", "closer", KillSwitchInput{Reason: "loops"}, strict, "global_kill_needs_approval"},
		{"strict self approval refused", "closer", KillSwitchInput{Reason: "loops", ApprovedBy: "me"}, strict, "global_kill_needs_approval"},
		{"strict with approver", "closer", KillSwitchInput{Reason: "loops", ApprovedBy: "rafiq@owletly"}, strict, ""},
		{"strict with code in reason", "closer", KillSwitchInput{Reason: "INC-0007: loops"}, strict, ""},
		{"strict tenant scope ok", "closer", KillSwitchInput{Reason: "loops", TenantID: &tid}, strict, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateKill(c.module, c.in, c.st, httpx.Principal{Name: "me"})
			if c.code == "" {
				if err != nil {
					t.Fatalf("unexpected %v", err)
				}
				return
			}
			if err == nil || apperr.From(err).Code != c.code {
				t.Fatalf("got %v, want %s", err, c.code)
			}
		})
	}
}

func TestEnablementProblem(t *testing.T) {
	reg := []module.Manifest{
		{ID: "identity", Tier: module.TierPlatform},
		{ID: "ops", Tier: module.TierPlatform, DependsOn: []string{"identity"}},
		{ID: "stock", Tier: module.TierCore},
		{ID: "books", Tier: module.TierCore},
		{ID: "sales", Tier: module.TierCore, DependsOn: []string{"stock", "books", "crm"}}, // crm not registered
		{ID: "checkout", Tier: module.TierSuite, DependsOn: []string{"sales"}},
	}
	st := defaultSettings()
	all := map[string]bool{}
	cases := []struct {
		name    string
		id      string
		enabled bool
		force   bool
		state   map[string]bool
		code    string
	}{
		{"unknown", "nope", true, false, all, "not_found"},
		{"platform cannot be disabled", "identity", false, false, all, "module_protected"},
		{"ops cannot be disabled", "ops", false, true, all, "module_protected"},
		{"dependents block disable", "sales", false, false, all, "dependents_enabled"},
		{"force disables", "sales", false, true, all, ""},
		{"leaf disable ok", "checkout", false, false, all, ""},
		{"disable when dependent already off", "sales", false, false, map[string]bool{"checkout": false}, ""},
		{"enable needs deps", "sales", true, false, map[string]bool{"stock": false}, "dependency_disabled"},
		{"unregistered dep ignored", "sales", true, false, all, ""},
		{"no row means enabled", "checkout", true, false, map[string]bool{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := enablementProblem(reg, c.id, c.enabled, c.force, c.state, st)
			if c.code == "" {
				if err != nil {
					t.Fatalf("unexpected %v", err)
				}
				return
			}
			if err == nil || apperr.From(err).Code != c.code {
				t.Fatalf("got %v, want %s", err, c.code)
			}
		})
	}
	err := enablementProblem(reg, "sales", false, false, all, st)
	if deps, _ := apperr.From(err).Meta["dependents"].([]string); len(deps) != 1 || deps[0] != "checkout" {
		t.Fatalf("dependents meta: %v", apperr.From(err).Meta)
	}
}

func TestApplyIncidentPatch(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	known := func(id string) bool { return id == "closer" || id == "shield" }
	cur := Incident{Draft: true, Source: "kill_switch"}
	cur.Incident = incidents.Incident{Title: "x", Severity: "sev3", Status: "investigating", Timeline: []incidents.TimelineEntry{{At: t0, Note: "opened"}}}
	str := func(s string) *string { return &s }

	next, changed, err := applyIncidentPatch(cur, IncidentPatch{Status: str("resolved"), RootCause: str("bad deploy")}, t0.Add(time.Hour), "op", known)
	if err != nil || !changed {
		t.Fatal(err, changed)
	}
	if next.Status != "resolved" || next.ResolvedAt == nil || !next.ResolvedAt.Equal(t0.Add(time.Hour)) || next.Draft {
		t.Fatalf("resolve: %+v", next)
	}
	if len(next.Timeline) != 2 || next.Timeline[1].Status != "resolved" || !strings.Contains(next.Timeline[1].Note, "investigating -> resolved") {
		t.Fatalf("timeline: %+v", next.Timeline)
	}
	if len(cur.Timeline) != 1 {
		t.Fatal("input timeline mutated")
	}
	reopened, _, err := applyIncidentPatch(next, IncidentPatch{Status: str("monitoring"), Note: "regressed"}, t0.Add(2*time.Hour), "op", known)
	if err != nil || reopened.ResolvedAt != nil || reopened.Timeline[2].Note != "regressed" {
		t.Fatalf("reopen: %+v %v", reopened, err)
	}
	same, changed, err := applyIncidentPatch(cur, IncidentPatch{Title: str("x")}, t0, "op", known)
	if err != nil || changed || same.Title != "x" {
		t.Fatal("no-op patch reported a change")
	}
	_, _, err = applyIncidentPatch(cur, IncidentPatch{Severity: str("sev0"), ModuleID: str("nope"), Note: strings.Repeat("n", 2001)}, t0, "op", known)
	if ae := apperr.From(err); ae == nil || len(ae.Fields) != 3 {
		t.Fatalf("want 3 field errors, got %v", err)
	}
	confirmed, changed, err := applyIncidentPatch(cur, IncidentPatch{Draft: boolPtr(false)}, t0, "op", known)
	if err != nil || !changed || confirmed.Draft {
		t.Fatalf("confirm draft: %+v %v", confirmed, err)
	}
	if _, _, err := applyIncidentPatch(confirmed, IncidentPatch{Draft: boolPtr(true)}, t0, "op", known); err == nil {
		t.Fatal("re-drafting must be refused")
	}
	if incidentEventType(cur, next) != EventIncidentResolved || incidentEventType(next, reopened) != EventIncidentUpdated {
		t.Fatal("event types")
	}
}

func boolPtr(b bool) *bool { return &b }

func TestMaintenanceBlocks(t *testing.T) {
	now := time.Date(2026, 11, 21, 20, 0, 0, 0, time.UTC)
	on := defaultSettings()
	on.MaintenanceMode = true
	allowed := uuid.New()
	on.MaintenanceAllowedTenantIDs = []string{strings.ToUpper(allowed.String())}
	past := on
	past.MaintenanceUntil = now.Add(-time.Minute).Format(time.RFC3339)
	future := on
	future.MaintenanceUntil = now.Add(time.Hour).Format(time.RFC3339)
	hooks := on
	hooks.MaintenanceBlockHooks = true
	noAdmins := on
	noAdmins.MaintenanceAllowPlatformAdmin = false
	other := uuid.New()
	cases := []struct {
		name string
		st   Settings
		r    maintenanceRequest
		want bool
	}{
		{"off", defaultSettings(), maintenanceRequest{Module: "sales", Surface: surfaceAPI}, false},
		{"api blocked", on, maintenanceRequest{Module: "sales", Tenant: other, Surface: surfaceAPI}, true},
		{"public blocked", on, maintenanceRequest{Module: "checkout", Surface: surfacePublic}, true},
		{"ops never", on, maintenanceRequest{Module: "ops", Surface: surfaceAPI}, false},
		{"identity exempt by default", on, maintenanceRequest{Module: "identity", Surface: surfacePublic}, false},
		{"hooks pass by default", on, maintenanceRequest{Module: "shield", Surface: surfaceHooks}, false},
		{"hooks blocked when configured", hooks, maintenanceRequest{Module: "shield", Surface: surfaceHooks}, true},
		{"platform admin passes", on, maintenanceRequest{Module: "sales", Surface: surfaceAPI, PlatformAdmin: true}, false},
		{"platform admin blocked when disallowed", noAdmins, maintenanceRequest{Module: "sales", Surface: surfaceAPI, PlatformAdmin: true}, true},
		{"admin flag irrelevant on public", on, maintenanceRequest{Module: "checkout", Surface: surfacePublic, PlatformAdmin: true}, true},
		{"allowed tenant passes", on, maintenanceRequest{Module: "sales", Tenant: allowed, Surface: surfaceAPI}, false},
		{"window over", past, maintenanceRequest{Module: "sales", Surface: surfaceAPI}, false},
		{"window running", future, maintenanceRequest{Module: "sales", Surface: surfaceAPI}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := maintenanceBlocks(c.st, now, c.r); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
	e := apperr.From(maintenanceError(future))
	if e.Status() != 503 || e.Code != "maintenance" || e.Meta["retry_after"] != 300 || e.Meta["maintenance_until"] == nil {
		t.Fatalf("maintenance error: %+v", e)
	}
}

func TestReadOnlyOperator(t *testing.T) {
	uid := uuid.New()
	st := defaultSettings()
	st.ReadOnlyOperators = []string{"Support@Owletly.local", uid.String()}
	if !readOnlyOperator(st, "support@owletly.local", uuid.Nil) || !readOnlyOperator(st, "", uid) || readOnlyOperator(st, "ops@owletly.local", uuid.New()) {
		t.Fatal("read-only operator matching")
	}
}

func TestCreateTenantInputValidate(t *testing.T) {
	in := CreateTenantInput{Slug: " Rupkotha-BD ", Name: " Rupkotha ", Country: "bd", Currency: "bdt", Plan: "Growth",
		Owner: &OwnerInput{Email: " Owner@Rupkotha.EXAMPLE "}}
	if err := in.validate(); err != nil {
		t.Fatal(err)
	}
	if in.Slug != "rupkotha-bd" || in.Country != "BD" || in.Currency != "BDT" || in.Plan != "growth" || in.Owner.Email != "owner@rupkotha.example" {
		t.Fatalf("normalisation: %+v", in)
	}
	bad := CreateTenantInput{Slug: "-", Name: "", Country: "BGD", Currency: "TK", Timezone: "Mars/Olympus", Plan: "gold",
		Owner: &OwnerInput{Email: "nope", Password: "short"}}
	err := bad.validate()
	if ae := apperr.From(err); ae == nil || len(ae.Fields) != 8 {
		t.Fatalf("want 8 field errors, got %v", err)
	}
}

func TestSearchKBAndTitles(t *testing.T) {
	entries := []KBEntry{{Path: "runbooks/kill-switch.md", Title: "Runbook — Kill switches", Kind: "file"},
		{Path: "adr/0014.md", Title: "ADR-0014: Manifest-driven ops", Kind: "file"}}
	docs := map[string]string{
		"runbooks/kill-switch.md": "# Runbook — Kill switches\nEngage a kill switch when closer loops. kill kill",
		"adr/0014.md":             "# ADR-0014\nThe kill switch semantics: near-immediate.",
	}
	hits := searchKB(entries, docs, "kill switch", 10)
	if len(hits) != 2 || hits[0].Path != "runbooks/kill-switch.md" || hits[0].Snippet == "" {
		t.Fatalf("hits = %+v", hits)
	}
	if h := searchKB(entries, docs, "kill nonexistentterm", 10); len(h) != 0 {
		t.Fatalf("all terms must match: %+v", h)
	}
	if markdownTitle([]byte("```\n# not a title\n```\n# Real Title\n"), "x.md") != "Real Title" {
		t.Fatal("fenced headings must be skipped")
	}
	if markdownTitle([]byte("no heading"), "notes.md") != "notes" {
		t.Fatal("fallback title")
	}
}

func TestSecretMatchesProvider(t *testing.T) {
	cases := map[[2]string]bool{
		{"credentials.steadfast.api_key", "steadfast"}:    true,
		{"credentials.pathao.client_secret", "steadfast"}: false,
		{"meta_page_access_token", "messenger"}:           true,
		{"whatsapp_access_token", "whatsapp"}:             true,
		{"meta_ads_access_token", "meta"}:                 true,
		{"credentials.gateway.api_key", "gateway"}:        true,
	}
	for c, want := range cases {
		if got := secretMatchesProvider(c[0], c[1]); got != want {
			t.Errorf("%v = %v, want %v", c, got, want)
		}
	}
}

// The autopilot's GLOBAL kill switch needs an open incident (or a second operator) in production whatever
// require_incident_for_global_kill says (public beta C7); elsewhere, for other modules and per workspace the setting
// decides as before.
func TestPilotGlobalKillNeedsAnIncidentInProd(t *testing.T) {
	tid := uuid.New()
	loose := Settings{RequireIncidentForGlobalKill: false}
	for _, c := range []struct {
		module, env string
		in          KillSwitchInput
		code        string
	}{
		{"pilot", config.EnvProd, KillSwitchInput{Reason: "acting oddly"}, "global_kill_needs_approval"},
		{"pilot", config.EnvProd, KillSwitchInput{Reason: "acting oddly", ApprovedBy: "me"}, "global_kill_needs_approval"},
		{"pilot", config.EnvProd, KillSwitchInput{Reason: "INC-0042: acting oddly"}, ""},
		{"pilot", config.EnvProd, KillSwitchInput{Reason: "acting oddly", ApprovedBy: "rafiq@owletly"}, ""},
		{"pilot", config.EnvProd, KillSwitchInput{Reason: "one workspace", TenantID: &tid}, ""},
		{"pilot", config.EnvDev, KillSwitchInput{Reason: "acting oddly"}, ""},
		{"closer", config.EnvProd, KillSwitchInput{Reason: "loops"}, ""},
	} {
		st := killPolicyFor(c.module, c.env, loose)
		err := validateKill(c.module, c.in, st, httpx.Principal{Name: "me"})
		if c.code == "" && err != nil || c.code != "" && (err == nil || apperr.From(err).Code != c.code) {
			t.Errorf("%s in %s %+v: %v, want %q", c.module, c.env, c.in, err, c.code)
		}
	}
	if loose.RequireIncidentForGlobalKill {
		t.Fatal("killPolicyFor changed the settings it was given")
	}
}
