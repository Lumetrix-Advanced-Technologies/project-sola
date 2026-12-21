package live_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type zoneWorkspace struct {
	contracts.Workspace
	tz string
}

func (w zoneWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Timezone: w.tz}, nil
}

// BUG-1043: GET /stats?from&to dates are days of the workspace's zone (Sydney midnights for an Australian workspace,
// Dhaka midnights in Bangladesh), the whole `to` day included.
func TestStatsDatesAreWorkspaceDays(t *testing.T) {
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	h := newHarness(t)
	for _, c := range []struct {
		tz       string
		from, to time.Time
	}{
		{"Australia/Sydney", time.Date(2026, 11, 1, 0, 0, 0, 0, syd), time.Date(2026, 11, 3, 0, 0, 0, 0, syd)},
		{"Asia/Dhaka", time.Date(2026, 10, 31, 18, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)},
	} {
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, zoneWorkspace{tz: c.tz})
		rec := h.do(t, "GET", "/stats?from=2026-11-01&to=2026-11-02", nil)
		testkit.Status(t, rec, 200)
		o := testkit.JSON[live.Overview](t, rec)
		if !o.From.Equal(c.from) || !o.To.Equal(c.to) {
			t.Fatalf("%s: range %v..%v, want %v..%v", c.tz, o.From, o.To, c.from, c.to)
		}
		if o.Timezone != c.tz { // the answer says which zone the dates were read in
			t.Fatalf("%s: timezone %q", c.tz, o.Timezone)
		}
	}
}
