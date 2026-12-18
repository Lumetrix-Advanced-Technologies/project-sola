package all

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// prodRolesScript is deploy/prod/postgres/init/10-roles.sh, seen from this package (services/core/internal/modules/all).
var prodRolesScript = filepath.Join("..", "..", "..", "..", "..", "deploy", "prod", "postgres", "init", "10-roles.sh")

var (
	paramGrantRe = regexp.MustCompile(`(?m)^GRANT SET ON PARAMETER ([a-z_][a-z0-9_.]*) TO owletly_owner;`)
	extensionRe  = regexp.MustCompile(`(?m)^CREATE EXTENSION IF NOT EXISTS ([a-z_][a-z0-9_]*);`)
)

// BUG-0132 review: production migrates as owletly_owner, a NON-superuser that owns the database
// (deploy/prod/postgres/init/10-roles.sh, D-1201), while dev, CI and every other test migrate as the compose
// superuser. platform 0004_audit_prune created platform.prune_audit_log with `SET owletly.audit_prune = 'on'`, which
// PostgreSQL 15+ refuses to a non-superuser without GRANT SET ON PARAMETER ("permission denied to set parameter"):
// core-migrate stopped, and api and worker, which wait for it, never started. The 2026-12-07 rehearsal had hit the
// same with app.bypass_rls. Nothing a superuser migration shows catches this class, so this test builds production's
// layout (an owner with exactly 10-roles.sh's role attributes, parameter grants and pre-created extensions), applies
// every migration as that owner, and prunes the audit log the way ops does, as the runtime role.
func TestMigrationsApplyAsNonSuperuserOwner(t *testing.T) {
	admin := testkit.AdminURL(t)
	script, err := os.ReadFile(prodRolesScript)
	if os.IsNotExist(err) {
		t.Skip("deploy/prod/postgres/init/10-roles.sh not in this checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	var params, extensions []string
	for _, m := range paramGrantRe.FindAllStringSubmatch(string(script), -1) {
		params = append(params, m[1])
	}
	for _, m := range extensionRe.FindAllStringSubmatch(string(script), -1) {
		extensions = append(extensions, m[1])
	}
	if len(params) == 0 || len(extensions) == 0 || !strings.Contains(string(script), "\nGRANT owletly_app TO owletly_owner;") {
		t.Fatalf("10-roles.sh changed shape (parameter grants %v, extensions %v): update this test with it", params, extensions)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	suffix, password := hex.EncodeToString(b[:6]), hex.EncodeToString(b) // a throw-away role's password, not a secret
	owner, name := "owletly_t_owner_"+suffix, "owletly_t_"+suffix
	ownerID, nameID := pgx.Identifier{owner}.Sanitize(), pgx.Identifier{name}.Sanitize()

	adminExec := func(ctx context.Context, dbURL, sql string) error {
		conn, err := pgx.Connect(ctx, dbURL)
		if err != nil {
			return err
		}
		defer conn.Close(context.WithoutCancel(ctx))
		_, err = conn.Exec(ctx, sql)
		return err
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		for _, sql := range []string{`DROP DATABASE IF EXISTS ` + nameID + ` WITH (FORCE)`,
			`DROP OWNED BY ` + ownerID, // its parameter grants (shared objects)
			`DROP ROLE IF EXISTS ` + ownerID} {
			if err := adminExec(cctx, admin, sql); err != nil {
				t.Logf("cleanup %q: %v", sql, err)
			}
		}
	})

	// the roles, as 10-roles.sh creates them (owletly_app is cluster-wide and shared by every test database)
	setup := []string{
		`CREATE ROLE ` + ownerID + ` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '` + password + `'`,
		`DO $$ BEGIN
		   IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + db.AppRole + `') THEN
		     CREATE ROLE ` + db.AppRole + ` NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
		   END IF;
		 EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL;
		 END $$`,
		`GRANT ` + db.AppRole + ` TO ` + ownerID,
	}
	for _, p := range params {
		setup = append(setup, `GRANT SET ON PARAMETER `+p+` TO `+ownerID)
	}
	for _, sql := range setup {
		if err := adminExec(ctx, admin, sql); err != nil {
			t.Fatalf("%s: %v", strings.ReplaceAll(sql, password, "…"), err)
		}
	}
	// the database, owned by it, with the extensions pre-created by the superuser
	for attempt := 0; ; attempt++ {
		err := adminExec(ctx, admin, `CREATE DATABASE `+nameID+` OWNER `+ownerID+` TEMPLATE template1`)
		var pg *pgconn.PgError
		if err == nil {
			break
		}
		if attempt == 4 || !errors.As(err, &pg) || pg.Code != "55006" { // template1 busy: other packages create databases
			t.Fatalf("create database: %v", err)
		}
		time.Sleep(time.Duration(200*(attempt+1)) * time.Millisecond)
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	superURL := u.String()
	for _, ext := range extensions {
		if err := adminExec(ctx, superURL, `CREATE EXTENSION IF NOT EXISTS `+pgx.Identifier{ext}.Sanitize()); err != nil {
			t.Fatalf("create extension %s: %v", ext, err)
		}
	}
	u.User = url.UserPassword(owner, password)
	ownerURL := u.String()

	// every migration, as that owner
	log := testkit.Logger()
	adm, err := db.Open(ctx, ownerURL, db.Options{Admin: true, MaxConns: 2, AppName: "prod-owner-migrate-test", Log: log})
	if err != nil {
		t.Fatal(err)
	}
	defer adm.Close()
	var super bool
	if err := adm.Pool().QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil || super {
		t.Fatalf("the migrator is a superuser (err %v): the test would prove nothing", err)
	}
	reg := testkit.Registry(t, Modules()...)
	if _, err := migrate.New(adm.Pool(), log).Up(ctx, migrate.Sources(reg.Modules())); err != nil {
		t.Fatalf("migrating as production's non-superuser owner failed (dev's superuser hides this; a function's "+
			"SET clause on a custom parameter needs set_config in the body or a grant in 10-roles.sh): %v", err)
	}

	// the audit prune works in that layout: the SECURITY DEFINER function runs as the non-superuser owner, which the
	// audit_log trigger requires, and the runtime role still cannot delete by itself
	if _, err := adm.Pool().Exec(ctx, `INSERT INTO platform.audit_log (id, actor_type, action, at) VALUES
		(gen_random_uuid(), 'system', 'test.old', now() - interval '8 years'),
		(gen_random_uuid(), 'system', 'test.recent', now() - interval '1 year')`); err != nil {
		t.Fatal(err)
	}
	rt, err := db.Open(ctx, ownerURL, db.Options{MaxConns: 1, AppName: "prod-owner-runtime-test", Log: log}) // SET ROLE owletly_app
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.audit_log WHERE action = 'test.old'`)
		return err
	}); err == nil {
		t.Fatal("the runtime role deleted an audit row without platform.prune_audit_log")
	}
	var deleted int64
	if err := rt.InPlatformTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT platform.prune_audit_log(now())`).Scan(&deleted)
	}); err != nil || deleted != 1 {
		t.Fatalf("prune_audit_log as the runtime role: deleted %d, %v", deleted, err)
	}
	var left []string
	rows, err := adm.Pool().Query(ctx, `SELECT action FROM platform.audit_log WHERE action LIKE 'test.%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		left = append(left, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(left, ",") != "test.recent" {
		t.Fatalf("audit rows left after the prune: %v, want test.recent", left)
	}
}
