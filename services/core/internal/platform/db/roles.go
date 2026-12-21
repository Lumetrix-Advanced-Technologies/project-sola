package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The runtime role model (BUG-0015, D-055, security.md §3.4).
//
// In dev and tests the pool logs in as the compose superuser and runs SET ROLE owletly_app, so RLS applies. In
// production that is not enough: RESET ROLE, reachable from any SQL injection, returns the session to the LOGIN
// user, and a superuser, a BYPASSRLS role or a table owner ignores RLS. Production therefore logs in as a dedicated
// role (owletly_app_login) that is a member of owletly_app and of nothing privileged, and CheckRuntimeRole refuses to
// start otherwise. A check of current_user alone would pass (SET ROLE changes it), so it inspects the SESSION user
// and every role that user can become.

// RuntimeLoginRole is the documented production login role of the runtime pool.
const RuntimeLoginRole = "owletly_app_login"

// RoleReport is what CheckRuntimeRole found.
type RoleReport struct {
	SessionUser string `json:"session_user"`
	CurrentUser string `json:"current_user"`
	// Problems are the reasons the role setup is unsafe; empty when it passed.
	Problems []string `json:"problems"`
}

// OK reports whether the role setup passed.
func (r RoleReport) OK() bool { return len(r.Problems) == 0 }

// ErrUnsafeRuntimeRole is returned by CheckRuntimeRole when the setup is unsafe.
var ErrUnsafeRuntimeRole = errors.New("db: unsafe runtime database role")

// CheckRuntimeRole verifies, on a connection of the runtime pool, that:
//
//   - current_user is the pool's role (owletly_app: SET ROLE ran);
//   - the session (login) user is not owletly_app's owner role and is neither superuser, BYPASSRLS, CREATEROLE,
//     CREATEDB nor REPLICATION — and neither is any role it is a member of (it could SET ROLE to it);
//   - neither the session user nor any role it belongs to owns the database, a schema or a table outside the system
//     catalogs (an owner can disable RLS or bypass it);
//
// It returns the report and ErrUnsafeRuntimeRole (wrapped with the problems) when one fails. Admin pools (migrations)
// are not checked: they are the owner on purpose.
func (d *DB) CheckRuntimeRole(ctx context.Context) (RoleReport, error) {
	var rep RoleReport
	if d.role == "" {
		return rep, errors.New("db: CheckRuntimeRole on an admin pool (no SET ROLE)")
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	defer conn.Release()
	q := conn.Conn()
	if err := q.QueryRow(ctx, `SELECT session_user::text, current_user::text`).Scan(&rep.SessionUser, &rep.CurrentUser); err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	if rep.CurrentUser != d.role {
		rep.Problems = append(rep.Problems, fmt.Sprintf("current_user is %q, expected %q (SET ROLE did not apply)", rep.CurrentUser, d.role))
	}
	if rep.SessionUser == rep.CurrentUser && rep.SessionUser != d.role {
		rep.Problems = append(rep.Problems, "the session user is the current user")
	}
	// every role the session user can become (itself included), with its dangerous attributes
	rows, err := q.Query(ctx, `
		SELECT r.rolname::text, r.rolsuper, r.rolbypassrls, r.rolcreaterole, r.rolcreatedb, r.rolreplication
		FROM pg_roles r
		WHERE pg_has_role(session_user, r.oid, 'MEMBER')
		ORDER BY r.rolname`)
	if err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	type roleRow struct {
		name                                     string
		super, bypass, createRole, createDB, rep bool
	}
	var roles []roleRow
	for rows.Next() {
		var r roleRow
		if err := rows.Scan(&r.name, &r.super, &r.bypass, &r.createRole, &r.createDB, &r.rep); err != nil {
			rows.Close()
			return rep, fmt.Errorf("db: role check: %w", err)
		}
		roles = append(roles, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	for _, r := range roles {
		var attrs []string
		for _, a := range []struct {
			on   bool
			name string
		}{{r.super, "SUPERUSER"}, {r.bypass, "BYPASSRLS"}, {r.createRole, "CREATEROLE"}, {r.createDB, "CREATEDB"}, {r.rep, "REPLICATION"}} {
			if a.on {
				attrs = append(attrs, a.name)
			}
		}
		if len(attrs) > 0 {
			who := "the session user " + quote(rep.SessionUser)
			if r.name != rep.SessionUser {
				who = fmt.Sprintf("role %q (the session user %q is a member)", r.name, rep.SessionUser)
			}
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s has %s", who, strings.Join(attrs, ", ")))
		}
	}
	var dbOwner bool
	if err := q.QueryRow(ctx, `SELECT pg_has_role(session_user, d.datdba, 'MEMBER') FROM pg_database d WHERE d.datname = current_database()`).
		Scan(&dbOwner); err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	if dbOwner {
		rep.Problems = append(rep.Problems, fmt.Sprintf("the session user %q owns (or is a member of the owner of) the database", rep.SessionUser))
	}
	var owned []string
	orows, err := q.Query(ctx, `
		SELECT 'schema ' || n.nspname FROM pg_namespace n
		WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema' AND n.nspname <> 'public'
		  AND pg_has_role(session_user, n.nspowner, 'MEMBER')
		UNION ALL
		SELECT 'table ' || n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema' AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
		  AND pg_has_role(session_user, c.relowner, 'MEMBER')
		LIMIT 6`)
	if err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	for orows.Next() {
		var s string
		if err := orows.Scan(&s); err != nil {
			orows.Close()
			return rep, fmt.Errorf("db: role check: %w", err)
		}
		owned = append(owned, s)
	}
	orows.Close()
	if err := orows.Err(); err != nil {
		return rep, fmt.Errorf("db: role check: %w", err)
	}
	if len(owned) > 0 {
		more := ""
		if len(owned) > 5 {
			owned, more = owned[:5], ", …"
		}
		rep.Problems = append(rep.Problems, fmt.Sprintf("the session user %q owns (or can become the owner of) %s%s", rep.SessionUser, strings.Join(owned, ", "), more))
	}
	if !rep.OK() {
		return rep, fmt.Errorf("%w: %s (log in as a dedicated non-owner role such as %s: kb/runbooks/migrations.md §6, BUG-0015)",
			ErrUnsafeRuntimeRole, strings.Join(rep.Problems, "; "), RuntimeLoginRole)
	}
	return rep, nil
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

// CreateRuntimeLoginRoleSQL returns the statements an OWNER connection runs to create (or repair) the runtime login
// role: LOGIN, every dangerous attribute off, member of owletly_app only, CONNECT on the database. The password is
// set separately (SetRolePassword) so it never appears in a statement that might be logged by the caller.
func CreateRuntimeLoginRoleSQL(role, database string) []string {
	r := pgx.Identifier{role}.Sanitize()
	return []string{
		fmt.Sprintf(`DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) THEN
    CREATE ROLE %s LOGIN;
  END IF;
END $$`, quoteLiteral(role), r),
		fmt.Sprintf(`ALTER ROLE %s LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION INHERIT`, r),
		fmt.Sprintf(`GRANT %s TO %s`, pgx.Identifier{AppRole}.Sanitize(), r),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, pgx.Identifier{database}.Sanitize(), r),
	}
}

// SetRolePassword sets a LOGIN role's password through a parameterless statement built with a quoted literal
// (ALTER ROLE does not accept bind parameters).
func SetRolePassword(ctx context.Context, conn *pgx.Conn, role, password string) error {
	_, err := conn.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s PASSWORD %s`, pgx.Identifier{role}.Sanitize(), quoteLiteral(password)))
	return err
}

// quoteLiteral quotes s as a SQL string literal (standard_conforming_strings on: only ' is special).
func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
