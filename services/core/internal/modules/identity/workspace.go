package identity

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// workspace implements contracts.Workspace: the tenant profile (with its country pack, ADR-0019 / ADR-0021) and
// its owners, so business modules (payments) and billing never read platform.tenants or identity tables.
type workspace struct{ s *service }

var _ contracts.Workspace = workspace{}

// Profile implements contracts.Workspace.
func (w workspace) Profile(ctx context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	t, err := w.s.d.Platform.Tenancy.GetTenant(ctx, tenantID)
	if err != nil {
		return contracts.WorkspaceProfile{}, err
	}
	return contracts.WorkspaceProfile{
		TenantID: t.ID, Name: t.Name, Slug: t.Slug, Country: t.Country, Currency: t.Currency, Timezone: t.Timezone,
		Locale: t.Locale, Plan: t.Plan, Status: t.Status, Pack: countrypack.ForTenant(t.Country, t.Currency),
	}, nil
}

// Owners implements contracts.Workspace: active owners (membership and account enabled), oldest first.
func (w workspace) Owners(ctx context.Context, tenantID uuid.UUID) ([]contracts.WorkspaceUser, error) {
	out := []contracts.WorkspaceUser{}
	err := w.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.id, u.name, u.email::text FROM identity.memberships m
			JOIN identity.users u ON u.id = m.user_id
			WHERE 'owner' = ANY(m.roles) AND m.disabled_at IS NULL AND u.disabled_at IS NULL
			ORDER BY m.created_at, u.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u contracts.WorkspaceUser
			if err := rows.Scan(&u.ID, &u.Name, &u.Email); err != nil {
				return err
			}
			out = append(out, u)
		}
		return rows.Err()
	})
	return out, err
}

// workspaceMembers implements contracts.WorkspaceMembers (public beta C5): active members by id or role, with their
// roles and branches, so notify reaches an admin approver and pilot finds who may approve.
type workspaceMembers struct{ s *service }

var _ contracts.WorkspaceMembers = workspaceMembers{}

const wsMemberCols = `u.id, u.name, u.email::text, m.roles,
	(SELECT array_agg(b.branch_id ORDER BY b.branch_id) FROM identity.membership_branches b WHERE b.membership_id = m.id)`

func scanWorkspaceMember(row pgx.Row) (contracts.WorkspaceMember, error) {
	var out contracts.WorkspaceMember
	var branches []uuid.UUID
	if err := row.Scan(&out.ID, &out.Name, &out.Email, &out.Roles, &branches); err != nil {
		return contracts.WorkspaceMember{}, err
	}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	out.BranchIDs = branchScopeOf(out.Roles, branches)
	return out, nil
}

// Member implements contracts.WorkspaceMembers.
func (w workspaceMembers) Member(ctx context.Context, tenantID, userID uuid.UUID) (contracts.WorkspaceMember, bool, error) {
	var out contracts.WorkspaceMember
	err := w.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = scanWorkspaceMember(tx.QueryRow(ctx, `SELECT `+wsMemberCols+` FROM identity.memberships m
			JOIN identity.users u ON u.id = m.user_id
			WHERE m.tenant_id = $1 AND m.user_id = $2 AND m.disabled_at IS NULL AND u.disabled_at IS NULL`, tenantID, userID))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.WorkspaceMember{}, false, nil
	}
	return out, err == nil, err
}

// MembersWithRole implements contracts.WorkspaceMembers.
func (w workspaceMembers) MembersWithRole(ctx context.Context, tenantID uuid.UUID, roles ...string) ([]contracts.WorkspaceMember, error) {
	out := []contracts.WorkspaceMember{}
	if len(roles) == 0 {
		return out, nil
	}
	err := w.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+wsMemberCols+` FROM identity.memberships m
			JOIN identity.users u ON u.id = m.user_id
			WHERE m.tenant_id = $1 AND m.roles && $2::text[] AND m.disabled_at IS NULL AND u.disabled_at IS NULL
			ORDER BY m.created_at, u.id`, tenantID, roles)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := scanWorkspaceMember(rows)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}
