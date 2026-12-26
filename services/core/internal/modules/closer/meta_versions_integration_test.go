package closer_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Meta API version guard (2026-12-05, meta.md §2). The settings refuse a version owletly does not know and one whose
// expiry Meta announced (per family: Graph for messaging, Marketing for the Conversions API); closer's health grades
// every version in use and the daily job announces 90 / 30 / 7 days before an expiry once per threshold.
func TestMetaAPIVersionGuard(t *testing.T) {
	h := newHarness(t)
	ctx, set := h.ctx, h.env.Deps.Settings
	refused := func(values map[string]any, field, msg string) {
		t.Helper()
		_, err := set.Set(ctx, nil, "closer", values, "test")
		ae, ok := apperr.As(err)
		if !ok || len(ae.Fields) == 0 || ae.Fields[0].Field != field || !strings.Contains(ae.Fields[0].Message, msg) {
			t.Fatalf("%v accepted or refused wrongly: %v", values, err)
		}
	}
	// the testkit clock starts 2026-11-18: Marketing v24.0 expired 2026-11-10, Graph v20.0 on 2026-09-24
	refused(map[string]any{"marketing_api_version": "v24.0"}, "marketing_api_version", "expired on 2026-11-10")
	refused(map[string]any{"graph_api_version": "v20.0"}, "graph_api_version", "expired on 2026-09-24")
	refused(map[string]any{"graph_api_version": "v99.0"}, "graph_api_version", "not a Meta API version Owletly knows")
	tid := h.env.Tenant
	if _, err := set.Set(ctx, &tid, "closer", map[string]any{"marketing_api_version": "v21.0"}, "test"); err == nil {
		t.Fatal("a workspace override with a retired Marketing version was accepted")
	}
	// Graph v24.0 lives until 2028 (messaging), Marketing v25.0 until 2027-02-23 (CAPI)
	h.setGlobalSettings(t, map[string]any{"graph_api_version": "v24.0", "marketing_api_version": "v25.0"})
	cfg, err := set.Effective(ctx, tid, "closer")
	if err != nil || cfg["marketing_api_version"] != "v25.0" || cfg["graph_api_version"] != "v24.0" {
		t.Fatalf("effective %v %v", cfg, err)
	}

	health := func() closer.MetaVersionReport {
		t.Helper()
		hl := h.mod.(module.HealthChecker).Health(ctx)
		b, _ := json.Marshal(hl.Details["meta_api_versions"])
		var rep closer.MetaVersionReport
		if err := json.Unmarshal(b, &rep); err != nil {
			t.Fatalf("health detail %s: %v", b, err)
		}
		rep.CheckedAt = time.Time{}
		if hl.Status == module.HealthOK && rep.Worst.Rank() >= metaapi.LevelWarning.Rank() {
			t.Fatalf("health %s with %s", hl.Status, rep.Worst)
		}
		return rep
	}
	find := func(rep closer.MetaVersionReport, v string, f metaapi.Family) closer.MetaVersionEntry {
		t.Helper()
		for _, e := range rep.Versions {
			if e.Version == v && e.Family == f {
				return e
			}
		}
		t.Fatalf("%s/%s not in the report %+v", v, f, rep.Versions)
		return closer.MetaVersionEntry{}
	}
	rep := health()
	if rep.Pinned != "v26.0" || rep.Worst != metaapi.LevelOK {
		t.Fatalf("report on 2026-11-18 %+v", rep)
	}
	e := find(rep, "v25.0", metaapi.Marketing)
	if e.ExpiresOn != "2027-02-23" || !e.Announced || len(e.Sources) != 1 || !strings.Contains(e.Sources[0], "marketing_api_version (platform-wide)") {
		t.Fatalf("v25.0 marketing %+v", e)
	}
	pin := find(rep, "v26.0", metaapi.Marketing)
	if pin.Announced || pin.ExpiresOn != "2027-07-29" || !strings.Contains(strings.Join(pin.Sources, ";"), "Owletly pin") {
		t.Fatalf("the pin %+v", pin)
	}

	runCheck := func() {
		t.Helper()
		_, err := h.env.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: closer.JobMetaAPIVersions})
		must.NoErr(t, err)
		h.env.RunJobs(t, closer.JobMetaAPIVersions)
	}
	warned := func() []map[string]any { return h.outboxEvents(t, closer.EvMetaAPIVersionWarned) }
	runCheck()
	if n := len(warned()); n != 0 {
		t.Fatalf("%d warnings 97 days before the expiry", n)
	}
	// 90 days before v25.0's Marketing expiry: one notice, not repeated by the next daily run
	h.env.Clock.Set(time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC))
	runCheck()
	runCheck()
	ev := warned()
	if len(ev) != 1 || ev[0]["version"] != "v25.0" || ev[0]["family"] != "marketing" || ev[0]["threshold"] != float64(90) ||
		ev[0]["level"] != "notice" || ev[0]["expires_on"] != "2027-02-23" || ev[0]["newest"] != "v27.0" {
		t.Fatalf("notice events %+v", ev)
	}
	if rep := health(); rep.Worst != metaapi.LevelNotice || len(rep.Warnings) != 1 {
		t.Fatalf("health at 90 days %+v", rep)
	}
	// 30 days: warning, health degraded; 7 days: critical; then expired
	for _, step := range []struct {
		at        time.Time
		threshold float64
		level     string
	}{
		{time.Date(2027, 1, 24, 6, 0, 0, 0, time.UTC), 30, "warning"},
		{time.Date(2027, 2, 16, 6, 0, 0, 0, time.UTC), 7, "critical"},
		{time.Date(2027, 2, 23, 6, 0, 0, 0, time.UTC), 0, "expired"},
	} {
		h.env.Clock.Set(step.at)
		runCheck()
		ev = warned()
		last := ev[len(ev)-1]
		if last["version"] != "v25.0" || last["threshold"] != step.threshold || last["level"] != step.level {
			t.Fatalf("%s: events %+v", step.at, ev)
		}
		if hl := h.mod.(module.HealthChecker).Health(ctx); hl.Status != module.HealthDegraded {
			t.Fatalf("%s: health %s", step.at, hl.Status)
		}
	}
	// a stored value that expired does not block an unrelated edit of the same layer (ops PATCH merges the layer)
	h.setGlobalSettings(t, map[string]any{"graph_api_version": "v24.0", "marketing_api_version": "v25.0", "picks_count": 2})
	// moving to a supported version clears the warning; the event stream has one row per threshold
	h.setGlobalSettings(t, map[string]any{"graph_api_version": "v26.0", "marketing_api_version": "v27.0"})
	if rep := health(); find(rep, "v27.0", metaapi.Marketing).Level != metaapi.LevelOK {
		t.Fatalf("after moving %+v", rep)
	}
	if len(warned()) != 4 {
		t.Fatalf("warning events %d, want 4 (90, 30, 7, expired)", len(warned()))
	}
}
