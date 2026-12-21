package contracts

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type zoneWorkspace struct {
	tz  string
	err error
}

func (w zoneWorkspace) Profile(context.Context, uuid.UUID) (WorkspaceProfile, error) {
	return WorkspaceProfile{Timezone: w.tz}, w.err
}
func (zoneWorkspace) Owners(context.Context, uuid.UUID) ([]WorkspaceUser, error) { return nil, nil }

// BUG-1043: business days follow the workspace's zone; Asia/Dhaka whenever it cannot be known.
func TestWorkspaceZone(t *testing.T) {
	ctx := context.Background()
	reg := ports.NewRegistry()
	if zone, loc, err := WorkspaceZone(ctx, reg, uuid.New()); err == nil || zone != clock.DhakaZone || loc != clock.Dhaka {
		t.Fatalf("no port: %s %v %v", zone, loc, err)
	}
	for _, c := range []struct {
		tz, want string
		err      error
		fails    bool
	}{
		{"Australia/Sydney", "Australia/Sydney", nil, false},
		{"Asia/Dhaka", clock.DhakaZone, nil, false},
		{"", clock.DhakaZone, nil, false},
		{"Mars/Olympus", clock.DhakaZone, nil, true},
		{"Australia/Sydney", clock.DhakaZone, errors.New("identity down"), true},
	} {
		reg := ports.NewRegistry()
		ports.Provide[Workspace](reg, zoneWorkspace{tz: c.tz, err: c.err})
		zone, loc, err := WorkspaceZone(ctx, reg, uuid.New())
		if zone != c.want || (err != nil) != c.fails || clock.ZoneName(loc) != c.want {
			t.Errorf("%q (%v): %s %v %v", c.tz, c.err, zone, loc, err)
		}
	}
}
