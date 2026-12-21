// Owned by module identity (a helper over its Workspace port). Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// WorkspaceZone is the IANA zone a workspace counts its business days in (D-024: "today", "this week" and every day
// bucket of a report are the workspace's own calendar days; BUG-1043, they were Asia/Dhaka days for every
// workspace). It reads tenant.timezone through the Workspace port (resolve lazily: identity may init later).
//
// It always returns a usable zone: Asia/Dhaka when the profile names none. When no module provides the port, the
// profile cannot be read or it names a zone the tz database does not know, err says why and the zone is Asia/Dhaka,
// so a caller can still answer (in Dhaka days, and say so) or refuse.
func WorkspaceZone(ctx context.Context, reg *ports.Registry, tenantID uuid.UUID) (zone string, loc *time.Location, err error) {
	ws, err := ports.Get[Workspace](reg)
	if err != nil {
		return clock.DhakaZone, clock.Dhaka, err
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		return clock.DhakaZone, clock.Dhaka, err
	}
	name := strings.TrimSpace(p.Timezone)
	l, err := clock.LoadZone(name)
	if err != nil {
		return clock.DhakaZone, clock.Dhaka, fmt.Errorf("workspace time zone %q: %w", name, err)
	}
	return clock.ZoneName(l), l, nil
}
