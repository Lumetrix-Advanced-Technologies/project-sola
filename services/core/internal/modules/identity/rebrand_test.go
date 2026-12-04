package identity_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/modules/identity"
	"github.com/patihash/sola/core/internal/platform/auth"
	"github.com/patihash/sola/core/internal/platform/ids"
	"github.com/patihash/sola/core/internal/platform/seed"
	"github.com/patihash/sola/core/internal/platform/testkit"
)

// The Owletly rename (D-664) moves the demo platform admin from ops@sola.local to ops@owletly.local in place: an
// existing dev database keeps one platform admin (same user id, audit history) and the seed stays idempotent.
func TestSeedRenamesLegacyPlatformAdmin(t *testing.T) {
	if identity.PlatformAdminEmail != "ops@owletly.local" || identity.PlatformAdminName != "Owletly Ops" {
		t.Fatalf("demo admin %s / %s", identity.PlatformAdminEmail, identity.PlatformAdminName)
	}
	env := testkit.New(t, identity.New())
	ctx := context.Background()
	hash, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	legacyID := ids.New()
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.users (id, email, name, password_hash, is_platform_admin, created_at, updated_at)
			VALUES ($1, $2, 'Sola Ops', $3, true, now(), now())`, legacyID, identity.LegacyPlatformAdminEmail, hash)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := seed.Run(ctx, env.Deps); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	s := login(t, env, identity.PlatformAdminEmail, pw)
	if !s.User.IsPlatformAdmin || s.User.Email != identity.PlatformAdminEmail {
		t.Fatalf("session %+v", s)
	}
	var n int
	var id, name string
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM identity.users WHERE is_platform_admin`).Scan(&n); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id::text, name FROM identity.users WHERE email = $1`, identity.PlatformAdminEmail).Scan(&id, &name)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 || id != legacyID.String() || name != "Owletly Ops" {
		t.Fatalf("admins %d, id %s (want %s), name %q", n, id, legacyID, name)
	}
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": identity.LegacyPlatformAdminEmail, "password": pw}); rec.Code != 401 {
		t.Fatalf("legacy login still works: %d", rec.Code)
	}
}
