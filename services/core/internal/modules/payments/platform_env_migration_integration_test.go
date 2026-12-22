package payments

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Migration 0012 (D-1676, CRED-2): the platform Stripe keys leave the settings. Built on a database migrated to 0011 and
// seeded with a global layer holding a sealed secret key, a plaintext Connect webhook secret, a publishable key and a
// mode (the pre-D-1676 world) next to the settings that stay, plus a workspace layer that somehow holds a key too. After
// 0012 no layer carries any of the four, the non-credential settings are untouched, and a second run changes nothing.
func TestPlatformStripeKeysClearedByMigration(t *testing.T) {
	admin := testkit.AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := "owletly_t_paystripemig_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	exec := func(sql string) {
		ctx := context.Background() // also runs in t.Cleanup, after ctx is cancelled
		conn, err := pgx.Connect(ctx, admin)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`CREATE DATABASE ` + pgx.Identifier{name}.Sanitize() + ` TEMPLATE template1`)
	t.Cleanup(func() {
		if os.Getenv(testkit.EnvKeepDB) != "1" {
			exec(`DROP DATABASE IF EXISTS ` + pgx.Identifier{name}.Sanitize() + ` WITH (FORCE)`)
		}
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	owner, err := db.Open(ctx, u.String(), db.Options{Admin: true, MaxConns: 2, AppName: "payments-stripemig"})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	full := New().Migrations()
	partial := fstest.MapFS{}
	entries, err := fs.ReadDir(full, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if en.Name() >= "0012" {
			continue
		}
		b, err := fs.ReadFile(full, "migrations/"+en.Name())
		if err != nil {
			t.Fatal(err)
		}
		partial["migrations/"+en.Name()] = &fstest.MapFile{Data: b}
	}
	run := func(payments fs.FS) {
		t.Helper()
		if _, err := migrate.New(owner.Pool(), testkit.Logger()).Up(ctx, []migrate.Source{
			{Module: migrate.PlatformModule, FS: migrations.FS}, {Module: ModuleID, FS: payments}}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	run(partial)

	tid := uuid.New()
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, country) VALUES ($1, $2, 'T', 'AU')`, tid, "t-"+tid.String()[:8]); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by) VALUES
		  ('payments', NULL, '{"stripe": {"secret_key": "owv1.k1.c2VhbGVkLXNlY3JldC1rZXk", "connect_webhook_secret": "whsec_plaintext_0123456789",
		                                  "publishable_key": "pk_test_0123456789abcdef", "mode": "test", "api_version": "2026-01-01",
		                                  "base_url": "http://127.0.0.1:1", "connect_client_id": "ca_x"},
		                        "attempt_ttl_minutes": 45}'::jsonb, 'test'),
		  ('payments', $1, '{"stripe": {"secret_key": "sk_test_in_a_workspace_layer"}, "providers_enabled": ["stripe"]}'::jsonb, 'test'),
		  ('billing', NULL, '{"stripe": {"secret_key": "another-module-is-not-touched"}}'::jsonb, 'test')`, tid)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	run(full)

	check := func(pass string) {
		t.Helper()
		err := owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
			var global, tenant, billing string
			var version int
			if err := tx.QueryRow(ctx, `SELECT data::text, version FROM platform.module_settings WHERE module_id = 'payments' AND tenant_id IS NULL`).Scan(&global, &version); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'payments' AND tenant_id = $1`, tid).Scan(&tenant); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'billing'`).Scan(&billing); err != nil {
				return err
			}
			for _, leaked := range []string{"secret_key", "connect_webhook_secret", "publishable_key", `"mode"`, "owv1.", "whsec_", "pk_test_", "sk_test_"} {
				if strings.Contains(global, leaked) || strings.Contains(tenant, leaked) {
					t.Errorf("%s: %q still in a payments layer: global %s tenant %s", pass, leaked, global, tenant)
				}
			}
			for _, kept := range []string{`"api_version": "2026-01-01"`, `"base_url": "http://127.0.0.1:1"`, `"connect_client_id": "ca_x"`, `"attempt_ttl_minutes": 45`} {
				if !strings.Contains(global, kept) {
					t.Errorf("%s: %s lost from the global layer: %s", pass, kept, global)
				}
			}
			if !strings.Contains(tenant, `"providers_enabled": ["stripe"]`) || !strings.Contains(billing, "another-module-is-not-touched") {
				t.Errorf("%s: tenant %s billing %s", pass, tenant, billing)
			}
			if version != 2 { // bumped once by the migration, never again by a re-run
				t.Errorf("%s: global layer version %d", pass, version)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check("after 0012")
	sql, err := fs.ReadFile(full, "migrations/0012_platform_stripe_env_only.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, string(sql))
		return err
	}); err != nil {
		t.Fatalf("second run of 0012: %v", err)
	}
	check("second run")
}
