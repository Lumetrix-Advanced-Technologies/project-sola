package try_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// zoneWorkspace is identity's contracts.Workspace for a workspace in a time zone.
type zoneWorkspace struct {
	contracts.Workspace
	tz string
}

func (w zoneWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Timezone: w.tz}, nil
}

// BUG-1043: an Australian workspace's analytics count Sydney days. A visit at 00:30 on 19 Nov in Sydney (13:30 UTC,
// still 18 Nov in Dhaka) is today's, and a date range is Sydney midnights.
func TestAnalyticsWorkspaceZone(t *testing.T) {
	h := setup(t)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, zoneWorkspace{tz: "Australia/Sydney"})
	h.env.Clock.Set(time.Date(2026, 11, 18, 13, 30, 0, 0, time.UTC))
	l := h.shareLink(t, h.hoodie.ID, nil)
	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)

	an := jsonOf[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics", nil), 200)
	last := an.Daily[len(an.Daily)-1]
	if an.Timezone != "Australia/Sydney" || len(an.Daily) != 30 || last.Day != "2026-11-19" || last.Views != 1 || an.Totals.Views != 1 {
		t.Fatalf("Sydney analytics: zone %q, %d days, last %+v", an.Timezone, len(an.Daily), last)
	}
	if day := jsonOf[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?from=2026-11-18&to=2026-11-18", nil), 200); day.Totals.Views != 0 {
		t.Fatalf("18 Nov in Sydney holds %d views, want none (the visit was on the 19th there)", day.Totals.Views)
	}
	if day := jsonOf[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?from=2026-11-19&to=2026-11-19", nil), 200); day.Totals.Views != 1 || len(day.Daily) != 1 {
		t.Fatalf("19 Nov in Sydney: %+v", day.Totals)
	}

	// the same visit in a Bangladeshi workspace is 18 Nov (unchanged)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, zoneWorkspace{tz: "Asia/Dhaka"})
	dk := jsonOf[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics", nil), 200)
	if dk.Timezone != "Asia/Dhaka" || dk.Daily[len(dk.Daily)-1].Day != "2026-11-18" || dk.Daily[len(dk.Daily)-1].Views != 1 {
		t.Fatalf("Dhaka analytics: zone %q, last %+v", dk.Timezone, dk.Daily[len(dk.Daily)-1])
	}
}
