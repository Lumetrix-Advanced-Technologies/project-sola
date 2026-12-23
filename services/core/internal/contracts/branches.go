// Owned by module stock. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// DefaultBranchNamespace is the UUID v3 namespace of a workspace's implicit main branch (public beta, track B1).
// It is the same constant as platform.default_branch_id in platform/migrations/0005_default_branch.sql.
var DefaultBranchNamespace = uuid.MustParse("b7a1c2d3-e4f5-401a-9b8c-7d6e5f403001")

// DefaultBranchID is the id of the tenant's default ("main") branch: deterministic, so every module can carry the
// branch dimension on rows written before branches existed, or written while stock's Branches port is unavailable,
// and stock creates the branch under that very id. Byte for byte what platform.default_branch_id(tenant_id) returns.
func DefaultBranchID(tenantID uuid.UUID) uuid.UUID {
	return uuid.NewMD5(DefaultBranchNamespace, tenantID[:])
}

// Branch is a shop, outlet or office of the workspace: the dimension orders, stock operations and journal lines are
// reported by. Every workspace has exactly one default branch (never archived); each branch has one default
// warehouse (nil only while stock is still provisioning it).
type Branch struct {
	ID                 uuid.UUID         `json:"id"`
	Code               string            `json:"code"`
	Name               string            `json:"name"`
	Address            Address           `json:"address"`
	TradeLicence       string            `json:"trade_licence"`
	BIN                string            `json:"bin"` // VAT registration (Business Identification Number); "" = none
	Phone              string            `json:"phone"`
	OpeningHours       map[string]string `json:"opening_hours"` // weekday ("mon".."sun") → "10:00-21:00" or "closed"
	Timezone           string            `json:"timezone"`
	IsDefault          bool              `json:"is_default"`
	DefaultWarehouseID *uuid.UUID        `json:"default_warehouse_id"`
	ArchivedAt         *time.Time        `json:"archived_at,omitempty"`
}

// ErrBranchNotFound is the sentinel for unknown branch ids (404).
var ErrBranchNotFound = apperr.NotFound("branch", nil)

// ErrBranchArchived is returned when a write names an archived branch (422).
var ErrBranchArchived = apperr.Unprocessable("branch_archived", "the branch is archived")

// Branches is provided by stock (public beta, 2026-12-23): the branch dimension sales stamps on orders.
type Branches interface {
	// ListBranches returns the tenant's live branches, the default first.
	ListBranches(ctx context.Context, tenantID uuid.UUID) ([]Branch, error)
	// GetBranch returns a branch, archived included, or ErrBranchNotFound.
	GetBranch(ctx context.Context, tenantID, branchID uuid.UUID) (Branch, error)
	// DefaultBranch returns the tenant's default branch, provisioning it (and its warehouse) when the workspace has
	// none yet.
	DefaultBranch(ctx context.Context, tenantID uuid.UUID) (Branch, error)
}
