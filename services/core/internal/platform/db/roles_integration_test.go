package db_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// BUG-0015: the runtime pool must not be able to regain owner or superuser rights with RESET ROLE. The startup check
// inspects the SESSION user (a current_user check alone passes, because SET ROLE changes it) and every role it can
// become.
func TestCheckRuntimeRole(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	ownerURL := testkit.URL(database)

	// 1. the dev construction (superuser login + SET ROLE) is refused: exactly what production must never run
	rep, err := database.CheckRuntimeRole(ctx)
	if !errors.Is(err, db.ErrUnsafeRuntimeRole) || rep.OK() {
		t.Fatalf("superuser login passed the check: %+v %v", rep, err)
	}
	if rep.CurrentUser != db.AppRole || !strings.Contains(err.Error(), "SUPERUSER") {
		t.Fatalf("report %+v / %v", rep, err)
	}

	// 2. a dedicated login role created as documented passes
	owner, err := pgx.Connect(ctx, ownerURL)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	role := "owletly_app_login_t" + strings.ToLower(strings.TrimPrefix(dbName(t, ownerURL), "owletly_t_"))
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), ownerURL)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), `DROP OWNED BY `+pgx.Identifier{role}.Sanitize())
		_, _ = c.Exec(context.Background(), `DROP ROLE IF EXISTS `+pgx.Identifier{role}.Sanitize())
	})
	for _, stmt := range db.CreateRuntimeLoginRoleSQL(role, dbName(t, ownerURL)) {
		if _, err := owner.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	const pw = "t3st-only-runtime-password"
	if err := db.SetRolePassword(ctx, owner, role, pw); err != nil {
		t.Fatal(err)
	}
	loginURL := withUser(t, ownerURL, role, pw)
	open := func() *db.DB {
		t.Helper()
		d, err := db.Open(ctx, loginURL, db.Options{MaxConns: 1, AppName: "role-check-test"})
		if err != nil {
			t.Fatalf("open as %s: %v", role, err)
		}
		return d
	}
	rt := open()
	rep, err = rt.CheckRuntimeRole(ctx)
	rt.Close()
	if err != nil || !rep.OK() || rep.SessionUser != role || rep.CurrentUser != db.AppRole {
		t.Fatalf("dedicated login role refused: %+v %v", rep, err)
	}
	// RESET ROLE on that pool regains nothing: the login role cannot switch RLS off (the dev superuser could)
	rt = open()
	conn, err := rt.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE testmod.items DISABLE ROW LEVEL SECURITY`); err == nil {
		t.Fatal("the runtime login role disabled RLS after RESET ROLE")
	}
	conn.Release()
	rt.Close()

	// 3. every way back to privileges is refused: membership of the owner, BYPASSRLS, CREATEROLE, owning a table
	cases := []struct {
		name, grant, revoke, want string
	}{
		{"member of the schema owner", `GRANT ` + pgx.Identifier{ownerUser(t, ownerURL)}.Sanitize() + ` TO ` + pgx.Identifier{role}.Sanitize(),
			`REVOKE ` + pgx.Identifier{ownerUser(t, ownerURL)}.Sanitize() + ` FROM ` + pgx.Identifier{role}.Sanitize(), "SUPERUSER"},
		{"BYPASSRLS", `ALTER ROLE ` + pgx.Identifier{role}.Sanitize() + ` BYPASSRLS`, `ALTER ROLE ` + pgx.Identifier{role}.Sanitize() + ` NOBYPASSRLS`, "BYPASSRLS"},
		{"CREATEROLE", `ALTER ROLE ` + pgx.Identifier{role}.Sanitize() + ` CREATEROLE`, `ALTER ROLE ` + pgx.Identifier{role}.Sanitize() + ` NOCREATEROLE`, "CREATEROLE"},
		{"owns a table", `ALTER TABLE testmod.items OWNER TO ` + pgx.Identifier{role}.Sanitize(),
			`ALTER TABLE testmod.items OWNER TO ` + pgx.Identifier{ownerUser(t, ownerURL)}.Sanitize(), "testmod.items"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := owner.Exec(ctx, c.grant); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := owner.Exec(ctx, c.revoke); err != nil {
					t.Fatal(err)
				}
			}()
			d := open()
			defer d.Close()
			rep, err := d.CheckRuntimeRole(ctx)
			if !errors.Is(err, db.ErrUnsafeRuntimeRole) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%s passed: %+v %v", c.name, rep, err)
			}
		})
	}
	// an admin (owner) pool is never checked
	adm, err := db.Open(ctx, ownerURL, db.Options{Admin: true, MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer adm.Close()
	if _, err := adm.CheckRuntimeRole(ctx); err == nil {
		t.Fatal("an admin pool was accepted by the runtime check")
	}
}

func dbName(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(u.Path, "/")
}

func ownerUser(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Username()
}

func withUser(t *testing.T, raw, user, pw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(user, pw)
	return u.String()
}
