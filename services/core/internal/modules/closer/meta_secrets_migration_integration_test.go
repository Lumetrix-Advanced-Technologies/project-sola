package closer_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Migration 0012_meta_secrets_env_only.sql (D-1676, CRED-2) clears Owletly's Meta app secret and verify token from every closer settings layer: the
// pre-D-1676 world is seeded straight into the table (the schema refuses the keys now), the migration file is run again
// over it (it is idempotent, so re-running the applied file is the migration's own effect), and afterwards no layer
// carries the keys while every other setting stays. A second run changes nothing.
func TestMetaSecretsClearedByMigration(t *testing.T) {
	env := testkit.New(t, closer.New())
	ctx := context.Background()
	tid := env.Tenant
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by) VALUES
		  ('closer', NULL, '{"meta_app_secret": "dev-app-secret-0001", "meta_verify_token": "dev-verify-0001", "meta_app_id": "1234567890", "persona_name": "kept-global"}'::jsonb, 'test'),
		  ('closer', $1, '{"meta_app_secret": "own-app-secret-0001", "persona_name": "kept-tenant"}'::jsonb, 'test'),
		  ('notify', NULL, '{"meta_app_secret": "another-module-is-not-touched"}'::jsonb, 'test')
		  ON CONFLICT (module_id, tenant_id) DO UPDATE SET data = EXCLUDED.data`, tid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("migrations/0012_meta_secrets_env_only.sql")
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, string(sql)); return err }); err != nil {
			t.Fatalf("migration: %v", err)
		}
	}
	check := func(pass string) {
		t.Helper()
		var global, tenant, other string
		var version int
		if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT data::text, version FROM platform.module_settings WHERE module_id = 'closer' AND tenant_id IS NULL`).Scan(&global, &version); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'closer' AND tenant_id = $1`, tid).Scan(&tenant); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'notify'`).Scan(&other)
		}); err != nil {
			t.Fatal(err)
		}
		for _, leaked := range []string{"meta_app_secret", "meta_verify_token", "dev-app-secret", "dev-verify", "own-app-secret"} {
			if strings.Contains(global, leaked) || strings.Contains(tenant, leaked) {
				t.Errorf("%s: %q still in a closer layer: global %s tenant %s", pass, leaked, global, tenant)
			}
		}
		if !strings.Contains(global, "kept-global") || !strings.Contains(tenant, "kept-tenant") || !strings.Contains(other, "another-module-is-not-touched") {
			t.Errorf("%s: other settings lost: global %s tenant %s other %s", pass, global, tenant, other)
		}
		if version != 2 { // bumped once by the migration, never again by a re-run
			t.Errorf("%s: global layer version %d", pass, version)
		}
	}
	run()
	check("after 0012_meta_secrets_env_only.sql")
	run()
	check("second run")
	// the store reads a clean document
	env.Deps.Settings.Invalidate(closer.ModuleID)
	eff, err := env.Deps.Settings.Effective(ctx, tid, closer.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"meta_app_secret", "meta_verify_token"} {
		if _, ok := eff[k]; ok {
			t.Errorf("%s still in the effective settings", k)
		}
	}
}
