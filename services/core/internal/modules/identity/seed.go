package identity

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

// Demo identities (DEV ONLY). Every seeded user's password is
// OWLETLY_SEED_PASSWORD (default "owletly-dev-password").
const (
	PlatformAdminEmail = "ops@owletly.local"
	PlatformAdminName  = "Owletly Ops"
)

// seedUser is one demo workspace member; the email is <local>@<slug without dashes>.test.
type seedUser struct {
	local, name string
	roles       []string
}

var demoUsers = []seedUser{
	{"owner", "Nusrat Jahan", []string{rbac.Owner}},
	{"accounts", "Rafiq Ahmed", []string{rbac.Accountant}},
	{"sales", "Tania Akter", []string{rbac.Sales}},
	{"warehouse", "Kamal Hossain", []string{rbac.Warehouse}},
}

// SeedEmail returns the demo email for a local part and tenant slug, e.g.
// ("owner", "dhaka-threads") → "owner@dhakathreads.test".
func SeedEmail(local, slug string) string {
	return local + "@" + strings.ReplaceAll(slug, "-", "") + ".test"
}

// Seed implements module.Seeder. Idempotent: existing users keep their
// passwords; missing users, memberships and the company are created.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	t, err := d.Platform.Tenancy.GetTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	alpha := seed.ModeFrom(ctx) == seed.ModeAlphaDemo
	pw := d.Config.SeedPassword
	if alpha {
		// the alpha's demo shop on the production system: nobody knows these passwords (an operator resets one when
		// a tester needs a demo staff account); testers join the shop with their own accounts (ops.add_workspace_member)
		pw = randomPassword(24)
	}
	if pw == "" {
		return apperr.Invalid("OWLETLY_SEED_PASSWORD is empty")
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	now := d.Clock.Now()
	return d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		ensure := func(email, name string, admin bool) (uuid.UUID, error) {
			u, err := m.svc.st.userByEmail(ctx, tx, email)
			if err == nil {
				if admin && !u.IsPlatformAdmin {
					_, err = tx.Exec(ctx, `UPDATE identity.users SET is_platform_admin=true, updated_at=$2 WHERE id=$1`, u.ID, now)
				}
				return u.ID, err
			}
			if !apperr.IsNotFound(err) {
				return uuid.Nil, err
			}
			u = userRow{ID: ids.New(), Email: email, Name: name, PasswordHash: hash, IsPlatformAdmin: admin, CreatedAt: now,
				PasswordChangeRequired: alpha, EmailVerifiedAt: &now} // the team's own accounts: no link to open
			return u.ID, m.svc.st.insertUser(ctx, tx, u)
		}
		if !alpha { // production operators are created by name (`owletly admin create`), never by a seed
			if _, err := ensure(PlatformAdminEmail, PlatformAdminName, true); err != nil {
				return err
			}
		}
		c := Company{TenantID: t.ID, Name: t.Name, LegalName: legalName(t.Name), Country: t.Country, Currency: t.Currency,
			BINVATRegNo: "000000000-0000", FiscalYearStartMonth: 7, Timezone: t.Timezone,
			Address: contracts.Address{Line1: "House 12, Road 5", Area: "Dhanmondi", Upazila: "Dhanmondi",
				District: "Dhaka", Division: "Dhaka", PostCode: "1205", Country: "BD"}}
		if t.Slug == "dhaka-threads" {
			c.BINVATRegNo = "004587219-0101" // fictional
		}
		if err := m.svc.st.insertCompanyIfMissing(ctx, tx, ids.New(), c, now); err != nil {
			return err
		}
		for _, su := range demoUsers {
			uid, err := ensure(SeedEmail(su.local, t.Slug), su.name, false)
			if err != nil {
				return err
			}
			if _, err := m.svc.st.insertMembership(ctx, tx, ids.New(), t.ID, uid, su.roles, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func legalName(name string) string {
	if strings.HasSuffix(name, " Ltd.") {
		return strings.TrimSuffix(name, " Ltd.") + " Limited"
	}
	return name
}
