package httpx

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// BranchScope is the set of branches a caller may see and write (public beta, track B2). It is the one helper every
// branch-aware list, get and write applies: lists narrow to the scope (Narrow), gets and writes check the row's
// branch (Check), single-branch reports pick the branch (One), company-wide figures need an unscoped caller
// (RequireUnscoped). The zero value is unscoped — owners, admins, members and API keys without a branch limit, and
// every job or event handler, which has no principal.
//
// Identity fills Principal.BranchIDs from identity.membership_branches (NULL / no rows = every branch) or the API
// key's limit, intersected with its creator's scope; the tenant still comes from the credential alone (contract
// §10): the scope never widens what RBAC allows, it only narrows it to branches.
type BranchScope struct {
	scoped bool
	ids    []uuid.UUID
}

// ScopeBranches builds a scope: nil = unscoped, any non-nil slice = exactly those branches (an empty one = none).
func ScopeBranches(ids []uuid.UUID) BranchScope {
	if ids == nil {
		return BranchScope{}
	}
	return BranchScope{scoped: true, ids: slices.Clone(ids)}
}

// BranchScopeFrom is the scope of the request's principal; unscoped when there is none (jobs, event handlers).
func BranchScopeFrom(ctx context.Context) BranchScope {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return BranchScope{}
	}
	return p.BranchScope()
}

// Unscoped reports whether every branch is in scope.
func (s BranchScope) Unscoped() bool { return !s.scoped }

// IDs returns the branches in scope (nil when unscoped).
func (s BranchScope) IDs() []uuid.UUID {
	if !s.scoped {
		return nil
	}
	return slices.Clone(s.ids)
}

// Allows reports whether rows of branchID may be read or written.
func (s BranchScope) Allows(branchID uuid.UUID) bool {
	return !s.scoped || slices.Contains(s.ids, branchID)
}

// errBranchForbidden is the one answer for a branch outside the scope: 403 branch_forbidden. The branch is named
// in the problem's meta (the caller knows the id: it asked for it, or the row carries it), not whether it exists.
func errBranchForbidden(branchID *uuid.UUID, message string) error {
	e := apperr.Forbidden("branch_forbidden", message)
	if branchID != nil {
		e = e.WithMeta("branch_id", branchID.String())
	}
	return e
}

// Check is nil when branchID is in scope, else 403 branch_forbidden. Every get and write of a branch-aware row calls
// it with the row's branch (reads before answering, writes before changing anything).
func (s BranchScope) Check(branchID uuid.UUID) error {
	if s.Allows(branchID) {
		return nil
	}
	return errBranchForbidden(&branchID, "this branch is outside your branches")
}

// Narrow resolves a list's branch filter: requested (the ?branch_id of the caller) is checked and returned alone;
// nothing requested returns the scope's branches, or nil (no filter) when unscoped. A scope with no branch at all
// is refused (403 branch_forbidden) rather than answering an empty page as if the branches were empty.
func (s BranchScope) Narrow(requested *uuid.UUID) ([]uuid.UUID, error) {
	if requested != nil {
		if err := s.Check(*requested); err != nil {
			return nil, err
		}
		return []uuid.UUID{*requested}, nil
	}
	if !s.scoped {
		return nil, nil
	}
	if len(s.ids) == 0 {
		return nil, errBranchForbidden(nil, "this credential reaches no branch any more")
	}
	return slices.Clone(s.ids), nil
}

// One resolves a single-branch report's branch: requested is checked; nothing requested is the whole workspace
// for an unscoped caller, the one branch of a caller scoped to exactly one, and 403 branch_forbidden (meta
// branch_ids: what to choose from) for a caller scoped to several, since a figure across their branches is not a
// branch's figure.
func (s BranchScope) One(requested *uuid.UUID) (*uuid.UUID, error) {
	if requested != nil {
		if err := s.Check(*requested); err != nil {
			return nil, err
		}
		return requested, nil
	}
	if !s.scoped {
		return nil, nil
	}
	if len(s.ids) == 1 {
		id := s.ids[0]
		return &id, nil
	}
	ids := make([]string, len(s.ids))
	for i, id := range s.ids {
		ids[i] = id.String()
	}
	return nil, apperr.Forbidden("branch_forbidden", "name one of your branches with branch_id; this figure has no whole-workspace form for you").
		WithMeta("branch_ids", ids)
}

// RequireUnscoped refuses a scoped caller a figure that has no branch dimension (a balance sheet, a trial balance):
// 403 branch_forbidden with what the figure is.
func (s BranchScope) RequireUnscoped(what string) error {
	if !s.scoped {
		return nil
	}
	return errBranchForbidden(nil, what+" is the whole workspace's and has no branch form; ask an owner or admin")
}
