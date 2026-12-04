// Owned by module identity. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Workspace statuses (platform.tenants.status).
const (
	WorkspaceActive    = "active"
	WorkspaceSuspended = "suspended"
	WorkspaceArchived  = "archived"
)

// WorkspaceProfile is what business modules may know about a tenant (workspace) without reading platform
// tables: its identity, market and plan. Pack is the tenant's country pack (ADR-0019), resolved with the
// tenant's own currency; ADR-0021 rails (which payment providers a tenant may use, how Owletly bills it) come
// from Pack, never from branching on Country.
type WorkspaceProfile struct {
	TenantID uuid.UUID        `json:"tenant_id"`
	Name     string           `json:"name"`
	Slug     string           `json:"slug"`
	Country  string           `json:"country"`  // ISO 3166-1 alpha-2
	Currency string           `json:"currency"` // ISO 4217 operating currency
	Timezone string           `json:"timezone"` // IANA
	Locale   string           `json:"locale"`
	Plan     string           `json:"plan"`   // platform.tenants.plan (label; billing maps subscriptions onto it)
	Status   string           `json:"status"` // WorkspaceActive | WorkspaceSuspended | WorkspaceArchived
	Pack     countrypack.Pack `json:"pack"`
}

// WorkspaceUser is a member of a workspace (for notifications, billing contacts).
type WorkspaceUser struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// Workspace is provided by identity. payments and billing use it instead of reading platform.tenants or
// identity tables (contract §4 rule 2).
type Workspace interface {
	// Profile returns the tenant's profile; 404 not_found when the tenant does not exist. Archived and suspended
	// tenants are returned (check Status).
	Profile(ctx context.Context, tenantID uuid.UUID) (WorkspaceProfile, error)
	// Owners lists the workspace's active owners (role owner, membership and account not disabled), oldest
	// first. Empty when the workspace has none.
	Owners(ctx context.Context, tenantID uuid.UUID) ([]WorkspaceUser, error)
}
