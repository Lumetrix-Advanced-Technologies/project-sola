// Package migrate applies the platform migrations and then every module's
// migrations in topological order (contract §5).
//
//   - Files are NNNN_description.sql (4 digits, starting 0001), forward-only.
//   - Each file runs in its own transaction and is recorded in
//     platform.schema_migrations(module, version, name, checksum, applied_at).
//   - Re-running is a no-op (idempotent). An applied file whose content
//     changed is reported (Status: "modified") and logged, never re-run. In
//     strict mode (Runner.Strict: `owletly migrate up --strict`,
//     OWLETLY_MIGRATE_STRICT=1) Up refuses such drift instead, and
//     `owletly migrate verify` fails on it (Drifted, BUG-0094).
//   - The runner connects as the database OWNER (in dev the docker "owletly"
//     user, a superuser). It idempotently creates the runtime role
//     owletly_app (NOLOGIN NOSUPERUSER NOBYPASSRLS), grants it to the current
//     user, and after each module grants owletly_app USAGE on the module's schema
//     plus SELECT/INSERT/UPDATE/DELETE on its tables and USAGE/SELECT on its
//     sequences (with ALTER DEFAULT PRIVILEGES for future objects).
//     platform.audit_log is append-only for owletly_app (INSERT, SELECT only).
package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// PlatformModule is the schema_migrations "module" value for platform files.
const PlatformModule = "platform"

// lockKey serialises concurrent runners on the same database.
const lockKey = 7_100_100_100

var fileRe = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// File is one migration file.
type File struct {
	Module   string
	Version  int
	Name     string
	Checksum string
	SQL      string
}

// Source is a module's migrations.
type Source struct {
	Module string
	FS     fs.FS // nil = no migrations
}

// Runner applies migrations with an owner (non-RLS-restricted) pool.
type Runner struct {
	pool   *pgxpool.Pool
	log    *slog.Logger
	strict bool
}

// New builds a runner. The pool must connect as the database owner (no SET ROLE).
func New(pool *pgxpool.Pool, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.Default()
	}
	return &Runner{pool: pool, log: log}
}

// Strict makes Up fail on checksum drift (an applied file changed on disk) instead of only logging it. BUG-0094: a
// file applied by someone's `migrate up` while it was still being edited never re-runs, so later edits silently miss
// the database and seeders fail on a stale schema. Off by default (forward-only: production keeps starting).
func (r *Runner) Strict(on bool) *Runner {
	r.strict = on
	return r
}

// Sources returns the platform source followed by mods in the given order
// (pass registry.Modules() for topological order).
func Sources(mods []module.Module) []Source {
	out := []Source{{Module: PlatformModule, FS: migrations.FS}}
	for _, m := range mods {
		out = append(out, Source{Module: m.Manifest().ID, FS: m.Migrations()})
	}
	return out
}

// Load lists a source's files sorted by version. It accepts an FS rooted at
// the migrations dir or one containing a "migrations/" directory.
func Load(src Source) ([]File, error) {
	if src.FS == nil {
		return nil, nil
	}
	fsys := src.FS
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("migrate: %s: %w", src.Module, err)
	}
	hasSQL := false
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			hasSQL = true
		}
	}
	if !hasSQL {
		if sub, err := fs.Sub(fsys, "migrations"); err == nil {
			if es, err := fs.ReadDir(sub, "."); err == nil {
				fsys, entries = sub, es
			}
		}
	}
	var out []File
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := fileRe.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migrate: %s: file %q must be named NNNN_description.sql (lowercase)", src.Module, e.Name())
		}
		v, _ := strconv.Atoi(m[1])
		if v < 1 {
			return nil, fmt.Errorf("migrate: %s: versions start at 0001 (%s)", src.Module, e.Name())
		}
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("migrate: %s: version %04d used twice (%s, %s)", src.Module, v, prev, e.Name())
		}
		seen[v] = e.Name()
		b, err := fs.ReadFile(fsys, path.Clean(e.Name()))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		out = append(out, File{Module: src.Module, Version: v, Name: m[2], Checksum: hex.EncodeToString(sum[:]), SQL: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Applied is a row of platform.schema_migrations.
type Applied struct {
	Version   int
	Name      string
	Checksum  string
	AppliedAt time.Time
}

// Result summarises an Up run.
type Result struct {
	Applied []File
	Skipped int
	// SkippedModules counts the skipped files of the modules alone (the platform's excluded): non-zero means a build
	// has already run this database's modules, which is how app.Migrate tells a pre-marker database from a fresh one.
	SkippedModules int
}

// Up applies every pending migration of srcs (in order) and (re)applies grants.
func (r *Runner) Up(ctx context.Context, srcs []Source) (Result, error) {
	var res Result
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return res, fmt.Errorf("migrate: acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		return res, fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey) }()

	if err := EnsureRole(ctx, conn.Conn()); err != nil {
		return res, err
	}
	if err := bootstrap(ctx, conn.Conn()); err != nil {
		return res, err
	}
	if r.strict { // before anything is applied, so a refused run changes nothing
		if err := checkDrift(ctx, conn.Conn(), srcs); err != nil {
			return res, err
		}
	}
	for _, src := range srcs {
		files, err := Load(src)
		if err != nil {
			return res, err
		}
		applied, err := appliedVersions(ctx, conn.Conn(), src.Module)
		if err != nil {
			return res, err
		}
		for _, f := range files {
			if a, ok := applied[f.Version]; ok {
				res.Skipped++
				if src.Module != PlatformModule {
					res.SkippedModules++
				}
				if a.Checksum != "" && a.Checksum != f.Checksum {
					r.log.Warn("migrate: applied migration changed on disk (forward-only: add a new file instead; "+
						"`owletly migrate verify` fails on it, --strict refuses to run)",
						"module", f.Module, "version", f.Version, "name", f.Name)
				}
				continue
			}
			if err := r.apply(ctx, conn.Conn(), f); err != nil {
				return res, err
			}
			res.Applied = append(res.Applied, f)
		}
		if err := Grant(ctx, conn.Conn(), src.Module); err != nil {
			return res, err
		}
	}
	return res, nil
}

// checkDrift fails when an applied file of srcs changed on disk (strict mode), naming every such file.
func checkDrift(ctx context.Context, conn *pgx.Conn, srcs []Source) error {
	var drifted []string
	for _, src := range srcs {
		files, err := Load(src)
		if err != nil {
			return err
		}
		applied, err := appliedVersions(ctx, conn, src.Module)
		if err != nil {
			return err
		}
		for _, f := range files {
			if a, ok := applied[f.Version]; ok && a.Checksum != "" && a.Checksum != f.Checksum {
				drifted = append(drifted, fmt.Sprintf("%s/%04d_%s.sql", f.Module, f.Version, f.Name))
			}
		}
	}
	if len(drifted) == 0 {
		return nil
	}
	return fmt.Errorf("migrate: %s changed after being applied (checksum drift; strict mode): restore the applied text and "+
		"put the change in a new migration, or rebuild the dev database", strings.Join(drifted, ", "))
}

func (r *Runner) apply(ctx context.Context, conn *pgx.Conn, f File) error {
	start := time.Now()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, f.SQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("migrate: %s/%04d_%s.sql: %w", f.Module, f.Version, f.Name, describe(err))
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.schema_migrations (module, version, name, checksum, applied_at, duration_ms)
		VALUES ($1,$2,$3,$4,now(),$5)`, f.Module, f.Version, f.Name, f.Checksum, time.Since(start).Milliseconds()); err != nil {
		return fmt.Errorf("migrate: record %s/%04d: %w", f.Module, f.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("migrate: commit %s/%04d: %w", f.Module, f.Version, err)
	}
	r.log.Info("migrate: applied", "module", f.Module, "version", f.Version, "name", f.Name, "ms", time.Since(start).Milliseconds())
	return nil
}

func describe(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		msg := pg.Message
		if pg.Detail != "" {
			msg += " (" + pg.Detail + ")"
		}
		if pg.Position > 0 {
			msg += fmt.Sprintf(" at position %d", pg.Position)
		}
		return fmt.Errorf("%s: %s", pg.Code, msg)
	}
	return err
}

func bootstrap(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS platform;
		CREATE TABLE IF NOT EXISTS platform.schema_migrations (
		  module      text        NOT NULL,
		  version     int         NOT NULL,
		  name        text        NOT NULL DEFAULT '',
		  checksum    text        NOT NULL DEFAULT '',
		  applied_at  timestamptz NOT NULL DEFAULT now(),
		  duration_ms int         NOT NULL DEFAULT 0,
		  PRIMARY KEY (module, version))`)
	if err != nil {
		return fmt.Errorf("migrate: bootstrap: %w", err)
	}
	return nil
}

func appliedVersions(ctx context.Context, conn *pgx.Conn, mod string) (map[int]Applied, error) {
	rows, err := conn.Query(ctx, `SELECT version, name, checksum, applied_at FROM platform.schema_migrations WHERE module=$1`, mod)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]Applied{}
	for rows.Next() {
		var a Applied
		if err := rows.Scan(&a.Version, &a.Name, &a.Checksum, &a.AppliedAt); err != nil {
			return nil, err
		}
		out[a.Version] = a
	}
	return out, rows.Err()
}

// EnsureRole creates owletly_app if missing and grants it to the current user.
// Safe under concurrency (parallel test packages share the cluster-wide role).
func EnsureRole(ctx context.Context, conn *pgx.Conn) error {
	stmt := fmt.Sprintf(`DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[1]s') THEN
    BEGIN
      CREATE ROLE %[1]s NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE;
    EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL;
    END;
  END IF;
  IF NOT pg_has_role(current_user, '%[1]s', 'MEMBER') THEN
    BEGIN
      EXECUTE format('GRANT %[1]s TO %%I', current_user);
    EXCEPTION WHEN OTHERS THEN NULL;
    END;
  END IF;
END $$`, db.AppRole)
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if _, err = conn.Exec(ctx, stmt); err == nil {
			return nil
		}
		time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
	}
	return fmt.Errorf("migrate: ensure role %s: %w", db.AppRole, err)
}

// Grant gives owletly_app DML on the module's schema (no-op if the schema does
// not exist). The platform schema gets the audit_log/schema_migrations
// restrictions.
func Grant(ctx context.Context, conn *pgx.Conn, schema string) error {
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname=$1)`, schema).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	s := pgx.Identifier{schema}.Sanitize()
	role := pgx.Identifier{db.AppRole}.Sanitize()
	stmts := []string{
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, s, role),
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %s TO %s`, s, role),
		fmt.Sprintf(`GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %s TO %s`, s, role),
		fmt.Sprintf(`GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA %s TO %s`, s, role),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s`, s, role),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT USAGE, SELECT ON SEQUENCES TO %s`, s, role),
	}
	if schema == PlatformModule {
		stmts = append(stmts,
			fmt.Sprintf(`REVOKE UPDATE, DELETE, TRUNCATE ON platform.audit_log FROM %s`, role),
			fmt.Sprintf(`REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON platform.schema_migrations FROM %s`, role),
		)
	}
	for _, st := range stmts {
		if _, err := conn.Exec(ctx, st); err != nil {
			return fmt.Errorf("migrate: grant on %s: %w", schema, describe(err))
		}
	}
	return nil
}

// FileStatus is one row of Status.
type FileStatus struct {
	Module    string     `json:"module"`
	Version   int        `json:"version"`
	Name      string     `json:"name"`
	State     string     `json:"state"` // applied | pending | modified | missing (applied but file gone)
	AppliedAt *time.Time `json:"applied_at,omitempty"`
}

// Status lists every migration file and whether it is applied.
func (r *Runner) Status(ctx context.Context, srcs []Source) ([]FileStatus, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	var hasTable bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('platform.schema_migrations') IS NOT NULL`).Scan(&hasTable); err != nil {
		return nil, err
	}
	var out []FileStatus
	for _, src := range srcs {
		files, err := Load(src)
		if err != nil {
			return nil, err
		}
		applied := map[int]Applied{}
		if hasTable {
			if applied, err = appliedVersions(ctx, conn.Conn(), src.Module); err != nil {
				return nil, err
			}
		}
		onDisk := map[int]bool{}
		for _, f := range files {
			onDisk[f.Version] = true
			fsr := FileStatus{Module: f.Module, Version: f.Version, Name: f.Name, State: "pending"}
			if a, ok := applied[f.Version]; ok {
				at := a.AppliedAt
				fsr.AppliedAt = &at
				fsr.State = "applied"
				if a.Checksum != "" && a.Checksum != f.Checksum {
					fsr.State = "modified"
				}
			}
			out = append(out, fsr)
		}
		var gone []int // in version order, so `migrate status` / `verify` print a stable list
		for v := range applied {
			if !onDisk[v] {
				gone = append(gone, v)
			}
		}
		sort.Ints(gone)
		for _, v := range gone {
			a := applied[v]
			at := a.AppliedAt
			out = append(out, FileStatus{Module: src.Module, Version: v, Name: a.Name, State: "missing", AppliedAt: &at})
		}
	}
	return out, nil
}

// Pending counts pending files.
func Pending(st []FileStatus) int {
	n := 0
	for _, s := range st {
		if s.State == "pending" {
			n++
		}
	}
	return n
}

// Drifted returns the rows of st whose applied migration no longer matches the binary: "modified" (the file changed
// after it was applied) or "missing" (applied, but the file is gone). `owletly migrate verify` fails on any (BUG-0094).
func Drifted(st []FileStatus) []FileStatus {
	var out []FileStatus
	for _, s := range st {
		if s.State == "modified" || s.State == "missing" {
			out = append(out, s)
		}
	}
	return out
}

// Unknown lists the applied migrations this binary does not embed ("sales 0007_marketplace_v2"): a newer release has
// migrated the database, so this process is an OLD worker or API server of a rolling deploy (BUG-0657, 2026-12-05).
// Such a process must not consume jobs or events: it would re-save rows with its older structs (BUG-0657: an old
// worker re-marshalled sales orders without source.marketplace). q runs as owletly_app (SELECT on
// platform.schema_migrations) or as the owner. A database not migrated at all, or one with pending migrations of
// this binary, is not "ahead". Module names compare as stored.
func Unknown(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, srcs []Source) ([]string, error) {
	known := map[string]map[int]bool{}
	for _, src := range srcs {
		files, err := Load(src)
		if err != nil {
			return nil, err
		}
		m := map[int]bool{}
		for _, f := range files {
			m[f.Version] = true
		}
		known[src.Module] = m
	}
	neverMigrated := func(err error) bool {
		var pg *pgconn.PgError
		return errors.As(err, &pg) && pg.Code == "42P01"
	}
	rows, err := q.Query(ctx, `SELECT module, version, name FROM platform.schema_migrations ORDER BY module, version`)
	if neverMigrated(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: read applied migrations: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var mod, name string
		var v int
		if err := rows.Scan(&mod, &v, &name); err != nil {
			return nil, err
		}
		if !known[mod][v] {
			out = append(out, fmt.Sprintf("%s %04d_%s", mod, v, name))
		}
	}
	if err := rows.Err(); err != nil {
		if neverMigrated(err) { // never migrated: nothing is ahead
			return nil, nil
		}
		return nil, err
	}
	return out, nil
}
