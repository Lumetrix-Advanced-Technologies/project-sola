package testkit

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// ZoneWorkspace stands in for identity's contracts.Workspace: a workspace in the time zone TZ, the rest of its
// profile empty (the tests of a day that follows the workspace's zone, BUG-1043).
type ZoneWorkspace struct {
	contracts.Workspace
	TZ string
}

// Profile implements contracts.Workspace.
func (w ZoneWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Timezone: w.TZ}, nil
}
