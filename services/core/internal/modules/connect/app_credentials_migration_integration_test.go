package connect

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Migration 0053 (D-1676, CRED-2): Owletly's app ids and sealed app secrets leave connect.app_credentials. Built on a
// database migrated to 0052 and seeded with the pre-D-1676 rows (a client id, sealed client and webhook secrets, sealed
// extras, the variable names, next to public extras and an api_version), it drops the credential columns, keeps the
// extras and the api_version, and the store reads the rows as extras only.
func TestAppCredentialsMigrationDropsSecrets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	owner := testkit.EmptyDB(t)
	full := New().Migrations()
	run := func(connect fs.FS) { t.Helper(); testkit.MigrateModule(t, owner, ModuleID, connect) }
	run(testkit.MigrationsBefore(t, full, "0053"))

	err := owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO connect.app_credentials (platform, client_id, sealed_client_secret, sealed_webhook_secret, client_secret_hint,
		   api_version, updated_by, updated_at, extra, sealed_extra, secret_envs) VALUES
		  ('meta_catalog', '424242', 'owv1.k1.c2VhbGVkLWFwcC1zZWNyZXQ', '', '••••0001', 'v26.0', 'ops', now(),
		   '{"config_id": "3333333333", "whatsapp_config_id": "4444444444"}'::jsonb, 'owv1.k1.c2VhbGVkLWV4dHJhcw', '{"client_secret": "OWLETLY_CONNECT_META_APP_SECRET"}'::jsonb),
		  ('amazon', 'amzn1.application-oa2-client.x', '', 'owv1.k1.c2VhbGVkLXdlYmhvb2s', '', '', 'ops', now(),
		   '{"version": "beta", "pii_role": "false"}'::jsonb, '', '{}'::jsonb)`)
		return err
	})
	must.NoErr(t, err)
	run(full)

	err = owner.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema = 'connect' AND table_name = 'app_credentials' ORDER BY 1`)
		if err != nil {
			return err
		}
		var columns []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			columns = append(columns, c)
		}
		rows.Close()
		if got := strings.Join(columns, ","); got != "api_version,extra,platform,updated_at,updated_by" {
			t.Errorf("columns after 0053: %s", got)
		}
		for _, platform := range []string{"meta_catalog", "amazon"} {
			row, ok, err := getAppCred(ctx, tx, platform)
			if err != nil || !ok {
				t.Fatalf("%s row after 0053: %v %v", platform, ok, err)
			}
			switch platform {
			case "meta_catalog":
				if row.APIVersion != "v26.0" || row.Extra["config_id"] != "3333333333" || row.Extra["whatsapp_config_id"] != "4444444444" || len(row.Extra) != 2 {
					t.Errorf("meta_catalog extras after 0053: %+v", row)
				}
			case "amazon":
				if row.APIVersion != "" || row.Extra["version"] != "beta" || row.Extra["pii_role"] != "false" {
					t.Errorf("amazon extras after 0053: %+v", row)
				}
			}
		}
		var dump string
		if err := tx.QueryRow(ctx, `SELECT coalesce(string_agg(t::text, ' '), '') FROM connect.app_credentials t`).Scan(&dump); err != nil {
			return err
		}
		for _, leaked := range []string{"owv1.", "424242", "amzn1.application", "OWLETLY_CONNECT_", "••••"} {
			if strings.Contains(dump, leaked) {
				t.Errorf("%q still in connect.app_credentials: %s", leaked, dump)
			}
		}
		return nil
	})
	must.NoErr(t, err)
}
