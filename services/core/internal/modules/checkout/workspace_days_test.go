package checkout_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// zoneWorkspace is identity's contracts.Workspace for a workspace in a time zone (a Bangladesh pack otherwise).
type zoneWorkspace struct {
	contracts.Workspace
	tz string
}

func (w zoneWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	p := countrypack.For("BD")
	return contracts.WorkspaceProfile{TenantID: tenantID, Country: p.Country, Currency: p.Currency, Pack: p, Timezone: w.tz,
		Status: contracts.WorkspaceActive}, nil
}

// BUG-1043: the link funnel's days are the workspace's. A link issued at 00:30 on 19 Nov in Sydney (13:30 UTC, still
// 18 Nov in Dhaka) is today's for an Australian workspace and yesterday's never; a Bangladeshi workspace is unchanged.
func TestStatsCountWorkspaceDays(t *testing.T) {
	if _, err := time.LoadLocation("Australia/Sydney"); err != nil {
		t.Skip("no tz database:", err)
	}
	h := setup(t)
	h.env.Clock.Set(time.Date(2026, 11, 18, 13, 30, 0, 0, time.UTC))
	h.issue(t, h.cart(cl(h.hoodie, 1)))
	for _, c := range []struct{ tz, zone, today, yesterday string }{
		{"Australia/Sydney", "Australia/Sydney", "2026-11-19", "2026-11-18"},
		{"Asia/Dhaka", "Asia/Dhaka", "2026-11-18", "2026-11-17"},
		{"", "Asia/Dhaka", "2026-11-18", "2026-11-17"},
	} {
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, zoneWorkspace{tz: c.tz})
		st := testkit.StatusJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7", nil), 200)
		last, before := st.Daily[len(st.Daily)-1], st.Daily[len(st.Daily)-2]
		if st.Timezone != c.zone || st.To != c.today || last.Key != c.today || last.Issued != 1 || before.Key != c.yesterday || before.Issued != 0 {
			t.Fatalf("%q: zone %q to %s, last %+v, before %+v", c.tz, st.Timezone, st.To, last, before)
		}
	}
}
