package all

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The migrations of D-1676 (CRED-2) clear Owletly's Meta app secret and verify token from every settings layer of
// closer (0012_meta_secrets_env_only.sql), live (0003_meta_secrets_env_only.sql) and pulse
// (0006_meta_secret_env_only.sql): the pre-D-1676 world is seeded straight into the table (the schema refuses the keys
// now), the migration file is run again over it (it is idempotent, so re-running the applied file is the migration's
// own effect), and afterwards no layer carries the keys while every other setting stays. A second run changes nothing.
// (Merged at compaction R1 from the three modules' TestMetaSecretsClearedByMigration and TestMetaSecretClearedByMigration.)
func TestMetaSecretsClearedByMigration(t *testing.T) {
	for _, tc := range []struct {
		mod            module.Module
		file           string
		global, tenant string   // the seeded layers' JSON
		leaked         []string // what no layer may carry afterwards
	}{
		{closer.New(), "0012_meta_secrets_env_only.sql",
			`{"meta_app_secret": "dev-app-secret-0001", "meta_verify_token": "dev-verify-0001", "meta_app_id": "1234567890", "persona_name": "kept-global"}`,
			`{"meta_app_secret": "own-app-secret-0001", "persona_name": "kept-tenant"}`,
			[]string{"meta_app_secret", "meta_verify_token", "dev-app-secret", "dev-verify", "own-app-secret"}},
		{live.New(), "0003_meta_secrets_env_only.sql",
			`{"meta_app_secret": "dev-app-secret-0001", "meta_verify_token": "dev-verify-0001", "reply_language": "kept-global"}`,
			`{"meta_app_secret": "own-app-secret-0001", "reply_language": "kept-tenant"}`,
			[]string{"meta_app_secret", "meta_verify_token", "dev-app-secret", "dev-verify", "own-app-secret"}},
		{pulse.New(), "0006_meta_secret_env_only.sql",
			`{"meta_app_secret": "dev-app-secret-0001", "reporting_currency": "kept-global"}`,
			`{"meta_app_secret": "own-app-secret-0001", "meta_ads_access_token": "EAAB-kept-tenant", "reporting_currency": "kept-tenant"}`,
			[]string{"meta_app_secret", "dev-app-secret", "own-app-secret"}},
	} {
		id := tc.mod.Manifest().ID
		t.Run(id, func(t *testing.T) {
			env := testkit.New(t, tc.mod)
			ctx := context.Background()
			tid := env.Tenant
			if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by) VALUES
				  ($2, NULL, $3::jsonb, 'test'), ($2, $1, $4::jsonb, 'test'),
				  ('notify', NULL, '{"meta_app_secret": "another-module-is-not-touched"}'::jsonb, 'test')
				  ON CONFLICT (module_id, tenant_id) DO UPDATE SET data = EXCLUDED.data`, tid, id, tc.global, tc.tenant)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			sql, err := fs.ReadFile(tc.mod.Migrations(), "migrations/"+tc.file)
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
					if err := tx.QueryRow(ctx, `SELECT data::text, version FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NULL`, id).
						Scan(&global, &version); err != nil {
						return err
					}
					if err := tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = $1 AND tenant_id = $2`, id, tid).
						Scan(&tenant); err != nil {
						return err
					}
					return tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'notify'`).Scan(&other)
				}); err != nil {
					t.Fatal(err)
				}
				for _, leaked := range tc.leaked {
					if strings.Contains(global, leaked) || strings.Contains(tenant, leaked) {
						t.Errorf("%s: %q still in a %s layer: global %s tenant %s", pass, leaked, id, global, tenant)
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
			check("after " + tc.file)
			run()
			check("second run")
			// the store reads a clean document
			env.Deps.Settings.Invalidate(id)
			eff, err := env.Deps.Settings.Effective(ctx, tid, id)
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"meta_app_secret", "meta_verify_token"} {
				if _, ok := eff[k]; ok {
					t.Errorf("%s still in the effective settings", k)
				}
			}
		})
	}
}
