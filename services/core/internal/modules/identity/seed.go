package identity

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/contracts"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/auth"
	"github.com/patihash/sola/core/internal/platform/ids"
	"github.com/patihash/sola/core/internal/platform/module"
	"github.com/patihash/sola/core/internal/platform/rbac"
)

// Demo identities (DEV ONLY). Every seeded user's password is
// SOLA_SEED_PASSWORD (default "sola-dev-password").
const (
	PlatformAdminEmail = "ops@owletly.local"
	PlatformAdminName  = "Owletly Ops"

	// LegacyPlatformAdminEmail is the demo platform admin before the Owletly rename (D-664). Seed renames it
	// in place (same user id, audit history kept) when the new address does not exist yet.
	LegacyPlatformAdminEmail = "ops@sola.local"
	legacyPlatformAdminName  = "Sola Ops"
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
	pw := d.Config.SeedPassword
	if pw == "" {
		return apperr.Invalid("SOLA_SEED_PASSWORD is empty")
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
			u = userRow{ID: ids.New(), Email: email, Name: name, PasswordHash: hash, IsPlatformAdmin: admin, CreatedAt: now}
			return u.ID, m.svc.st.insertUser(ctx, tx, u)
		}
		if err := m.renameLegacyPlatformAdmin(ctx, tx); err != nil {
			return err
		}
		if _, err := ensure(PlatformAdminEmail, PlatformAdminName, true); err != nil {
			return err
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

// renameLegacyPlatformAdmin moves the pre-rename demo platform admin (ops@sola.local) to ops@owletly.local so a
// dev database keeps one platform admin with its history. No-op when the new address exists or the legacy one
// does not; the display name changes only while it is still the old default.
func (m *Module) renameLegacyPlatformAdmin(ctx context.Context, tx pgx.Tx) error {
	if _, err := m.svc.st.userByEmail(ctx, tx, PlatformAdminEmail); err == nil || !apperr.IsNotFound(err) {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE identity.users
		SET email = $2, name = CASE WHEN name = $3 THEN $4 ELSE name END, updated_at = now()
		WHERE lower(email) = lower($1)`, LegacyPlatformAdminEmail, PlatformAdminEmail, legacyPlatformAdminName, PlatformAdminName)
	return err
}
