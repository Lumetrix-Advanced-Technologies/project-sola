package ops_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The Incidents port (public beta C7): a module's incident is opened with source "module" and the module as its author;
// with a caller's key a second report (a job retried after its first attempt opened one) returns the same incident
// with no second audit row or event, while another key, or the same key from another module, opens a new one.
func TestIncidentsPortOpensOncePerKey(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	inc, err := ports.Get[contracts.Incidents](h.Deps.Ports)
	must.NoErr(t, err)
	report := contracts.IncidentReport{TenantID: &h.Tenant, ModuleID: "probe", Title: "Probe paused an action", Severity: "sev3",
		Summary: "the probe's numbers", Key: "anomaly:policy-1:1766600000"}
	first, err := inc.OpenIncident(ctx, report)
	if err != nil || first.Code == "" {
		t.Fatalf("open %+v %v", first, err)
	}
	again, err := inc.OpenIncident(ctx, report)
	if err != nil || again != first {
		t.Fatalf("the same key opened %+v (first %+v) %v", again, first, err)
	}
	if n := len(h.auditRows(t, "ops.incident.opened")); n != 1 {
		t.Fatalf("%d incident audits for one key", n)
	}
	if n := len(h.outboxEvents(t, "ops.incident.opened")); n != 1 {
		t.Fatalf("%d incident events for one key", n)
	}
	var source, by string
	if err := h.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT m.source, i.opened_by FROM platform.incidents i JOIN ops.incident_meta m ON m.incident_id = i.id
			WHERE i.id = $1`, first.ID).Scan(&source, &by)
	}); err != nil || source != "module" || by != "system:probe" {
		t.Fatalf("incident source %q by %q %v", source, by, err)
	}

	other := report
	other.Key = "anomaly:policy-1:1766600999"
	if ref, err := inc.OpenIncident(ctx, other); err != nil || ref.ID == first.ID {
		t.Fatalf("another key %+v %v", ref, err)
	}
	fromDep := report
	fromDep.ModuleID = "probedep"
	if ref, err := inc.OpenIncident(ctx, fromDep); err != nil || ref.ID == first.ID {
		t.Fatalf("another module's same key %+v %v", ref, err)
	}
	unkeyed := report
	unkeyed.Key = ""
	a, err := inc.OpenIncident(ctx, unkeyed)
	must.NoErr(t, err)
	if b, err := inc.OpenIncident(ctx, unkeyed); err != nil || a.ID == b.ID {
		t.Fatalf("without a key every report opens one: %+v %+v %v", a, b, err)
	}
	long := report
	long.Key = strings.Repeat("k", 201)
	if _, err := inc.OpenIncident(ctx, long); err == nil {
		t.Fatal("a key over 200 characters was accepted")
	}
}
