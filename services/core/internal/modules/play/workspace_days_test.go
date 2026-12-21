package play_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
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

// BUG-1043: the daily prize budget is a day of the workspace's zone. In Sydney a new day (and a fresh allowance)
// starts at midnight there, 19:00 in Dhaka; a Bangladeshi workspace's day still starts at Dhaka midnight.
func TestDailyBudgetFollowsTheWorkspaceDay(t *testing.T) {
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	for _, c := range []struct {
		tz       string
		newDay   bool      // a second award fits after 13:00 UTC
		startsAt time.Time // the day the overview counts at 13:10 UTC
	}{
		{"Australia/Sydney", true, time.Date(2026, 11, 19, 0, 0, 0, 0, syd)},
		{"Asia/Dhaka", false, time.Date(2026, 11, 17, 18, 0, 0, 0, time.UTC)},
	} {
		h := setup(t)
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, zoneWorkspace{tz: c.tz})
		h.setSettings(map[string]any{"max_daily_budget_minor": 10000})
		camp := h.liveCampaign(map[string]any{"name": "Spin"}, prizeSpec{"label": "৳100 off", "type": "amount_off", "value": 10000, "weight": 1000000}, nothing(1))
		h.advance(time.Date(2026, 11, 18, 12, 50, 0, 0, time.UTC).Sub(h.env.Clock.Now())) // 23:50 in Sydney, 18:50 in Dhaka
		if r := h.mustPlay(h.link(camp.ID, h.person("A").ID).Token); r.Outcome != "win" {
			t.Fatalf("%s: first play %+v", c.tz, r)
		}
		if r := h.mustPlay(h.link(camp.ID, h.person("B").ID).Token); r.Outcome == "win" {
			t.Fatalf("%s: a second award the same day exceeded the cap", c.tz)
		}
		h.advance(20 * time.Minute) // 00:10 on 19 Nov in Sydney, 19:10 on 18 Nov in Dhaka
		if won := h.mustPlay(h.link(camp.ID, h.person("C").ID).Token).Outcome == "win"; won != c.newDay {
			t.Fatalf("%s: award after 13:00 UTC = %v, want %v", c.tz, won, c.newDay)
		}
		if ov := api[play.OverviewStats](h, "GET", "/stats", nil, 200); !ov.StartOfDayAt.Equal(c.startsAt) {
			t.Fatalf("%s: day started at %v, want %v", c.tz, ov.StartOfDayAt, c.startsAt)
		}
	}
}
