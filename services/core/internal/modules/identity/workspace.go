package identity

import (
	"context"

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
