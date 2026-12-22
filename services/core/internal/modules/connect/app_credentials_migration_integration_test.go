package connect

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

// Migration 0053 (D-1676, CRED-2): Owletly's app ids and sealed app secrets leave connect.app_credentials. Built on a
// database migrated to 0052 and seeded with the pre-D-1676 rows (a client id, sealed client and webhook secrets, sealed
// extras, the variable names, next to public extras and an api_version), it drops the credential columns, keeps the
// extras and the api_version, and the store reads the rows as extras only.
func TestAppCredentialsMigrationDropsSecrets(t *testing.T) {
	admin := testkit.AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	name := "owletly_t_connappmig_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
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
	owner, err := db.Open(ctx, u.String(), db.Options{Admin: true, MaxConns: 2, AppName: "connect-appmig"})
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
		if en.Name() >= "0053" {
			continue
		}
		b, err := fs.ReadFile(full, "migrations/"+en.Name())
		if err != nil {
			t.Fatal(err)
		}
		partial["migrations/"+en.Name()] = &fstest.MapFile{Data: b}
	}
	run := func(connect fs.FS) {
		t.Helper()
		if _, err := migrate.New(owner.Pool(), testkit.Logger()).Up(ctx, []migrate.Source{
			{Module: migrate.PlatformModule, FS: migrations.FS}, {Module: ModuleID, FS: connect}}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	run(partial)

	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO connect.app_credentials (platform, client_id, sealed_client_secret, sealed_webhook_secret, client_secret_hint,
		   api_version, updated_by, updated_at, extra, sealed_extra, secret_envs) VALUES
		  ('meta_catalog', '424242', 'owv1.k1.c2VhbGVkLWFwcC1zZWNyZXQ', '', '••••0001', 'v26.0', 'ops', now(),
		   '{"config_id": "3333333333", "whatsapp_config_id": "4444444444"}'::jsonb, 'owv1.k1.c2VhbGVkLWV4dHJhcw', '{"client_secret": "OWLETLY_CONNECT_META_APP_SECRET"}'::jsonb),
		  ('amazon', 'amzn1.application-oa2-client.x', '', 'owv1.k1.c2VhbGVkLXdlYmhvb2s', '', '', 'ops', now(),
		   '{"version": "beta", "pii_role": "false"}'::jsonb, '', '{}'::jsonb)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatal(err)
	}
}
