// Owned by module identity. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// WorkspaceStatus is one of the constants below.
type WorkspaceStatus = string

// Workspace statuses (platform.tenants.status).
const (
	WorkspaceActive    WorkspaceStatus = "active"
	WorkspaceSuspended WorkspaceStatus = "suspended"
	WorkspaceArchived  WorkspaceStatus = "archived"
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

// WorkspaceMember is an active member of a workspace with their roles and the branches the membership is narrowed to.
type WorkspaceMember struct {
	WorkspaceUser
	Roles []string `json:"roles"`
	// BranchIDs: nil = every branch (owners and admins always, and members without a branch limit); otherwise the
	// membership's branches (httpx.BranchScope).
	BranchIDs []uuid.UUID `json:"branch_ids"`
}

// WorkspaceMembers is provided by identity (added 2026-12-25, public beta track C5; additive): the active members of a
// workspace by id or by role (membership and account not disabled), so notify reaches a member who is not an owner —
// an admin who approves the autopilot's proposals — and pilot finds the people who may approve. Never a password,
// never a phone number (notify keeps the verified SMS number in its own preferences).
type WorkspaceMembers interface {
	// Member is one active member; ok false when the user is no active member of the workspace.
	Member(ctx context.Context, tenantID, userID uuid.UUID) (m WorkspaceMember, ok bool, err error)
	// MembersWithRole lists the active members holding any of roles, oldest membership first.
	MembersWithRole(ctx context.Context, tenantID uuid.UUID, roles ...string) ([]WorkspaceMember, error)
}
