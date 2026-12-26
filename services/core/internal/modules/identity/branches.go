package identity

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Branch-scoped roles (public beta, track B2; identity.md §8). A membership narrowed to branches
// (identity.membership_branches) reaches only those branches on every branch-aware surface: the authenticator puts
// them on the Principal and httpx.BranchScope applies them. Owners and admins are never narrowed. An API key may
// carry its own limit (api_keys.branch_ids), narrowed again by its creator's scope on every use.

// scopedGrantable are the roles a branch-scoped member with identity.user.* may give the staff of their branches:
// branch roles and the ordinary staff roles, never one that is unscoped (owner, admin) or reaches the whole
// workspace's books or marketing (accountant, marketer).
var scopedGrantable = []string{rbac.BranchManager, rbac.Cashier, rbac.Sales, rbac.Warehouse, rbac.Viewer}

// errScopeNotApplicable: branches were named for a member whose roles are never narrowed.
var errScopeNotApplicable = apperr.Unprocessable("branch_scope_not_applicable", "owners and admins see every branch; take the branches off or change the roles")

// normBranchIDs de-duplicates and sorts branch ids; nil for none.
func normBranchIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) == 0 {
		return nil
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id != uuid.Nil && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return out
}

// checkBranches refuses unknown and archived branch ids through stock's Branches port (the module that owns them);
// without the port (identity's own tests, a build without stock) the ids are taken as given.
func (s *service) checkBranches(ctx context.Context, tenantID uuid.UUID, field string, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	br, err := ports.Get[contracts.Branches](s.d.Ports)
	if err != nil {
		return nil
	}
	for _, id := range ids {
		b, err := br.GetBranch(ctx, tenantID, id)
		switch {
		case contracts.ErrBranchNotFound.Is(err):
			return apperr.Invalid("unknown branch", apperr.Field(field, "not_found", "unknown branch "+id.String()))
		case err != nil:
			return err
		case b.ArchivedAt != nil:
			return contracts.ErrBranchArchived.WithMeta("branch_id", id.String())
		}
	}
	return nil
}

// within reports whether every id is in scope (an unscoped caller: always).
func within(scope httpx.BranchScope, ids []uuid.UUID) bool {
	for _, id := range ids {
		if !scope.Allows(id) {
			return false
		}
	}
	return true
}

// staffRules checks what a caller may make of a member: roles and the branches they end up with. A branch-scoped
// caller (a branch manager) sees and shapes only the staff of their branches: the member must stay within the
// caller's branches (non-empty: a member without branches would be everyone's) and hold scoped-grantable roles.
// Everyone: branches on an owner or admin are refused (they are never narrowed).
func staffRules(p httpx.Principal, roles []string, branchIDs []uuid.UUID) error {
	if rbac.BranchUnscoped(roles) && len(branchIDs) > 0 {
		return errScopeNotApplicable
	}
	scope := p.BranchScope()
	if scope.Unscoped() {
		return nil
	}
	for _, r := range roles {
		if !slices.Contains(scopedGrantable, r) {
			return apperr.Forbidden("permission_denied", "a branch-scoped member grants branch roles only (branch_manager, cashier, sales, warehouse, viewer)").
				WithMeta("role", r)
		}
	}
	if len(branchIDs) == 0 {
		return apperr.Forbidden("branch_forbidden", "name the member's branches: a member without branches would see every branch")
	}
	if !within(scope, branchIDs) {
		return apperr.Forbidden("branch_forbidden", "a member's branches must be within your own")
	}
	return nil
}

// visibleStaff: a branch-scoped caller reads and changes only members narrowed to branches within their own.
func visibleStaff(p httpx.Principal, m Member) error {
	scope := p.BranchScope()
	if scope.Unscoped() {
		return nil
	}
	if m.BranchIDs == nil || !within(scope, m.BranchIDs) {
		return apperr.Forbidden("branch_forbidden", "this member is not staff of your branches")
	}
	return nil
}

// branchScopeOf is what the authenticator puts on a member's principal: nil (every branch) for owners and admins
// and for a membership without branches, else the membership's branches.
func branchScopeOf(roles []string, branches []uuid.UUID) []uuid.UUID {
	if rbac.BranchUnscoped(roles) || len(branches) == 0 {
		return nil
	}
	return slices.Clone(branches)
}

// keyBranches is an API key's effective scope: its own limit (nil = none), narrowed to its creator's branches when
// the creator is scoped — a key never reaches a branch the person who made it cannot. An empty, non-nil result is a
// key that reaches no branch (httpx.ScopeBranches treats it so).
func keyBranches(key []uuid.UUID, creator *membershipState) []uuid.UUID {
	if creator == nil || rbac.BranchUnscoped(creator.Roles) || len(creator.Branches) == 0 {
		return key
	}
	if key == nil {
		return slices.Clone(creator.Branches)
	}
	out := make([]uuid.UUID, 0, len(key))
	for _, id := range key {
		if slices.Contains(creator.Branches, id) {
			out = append(out, id)
		}
	}
	return out
}
