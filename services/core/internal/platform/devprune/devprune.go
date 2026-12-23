// Package devprune deletes the workspaces `make e2e` creates, in the DEV database only (`owletly dev prune-e2e`,
// kb/runbooks/e2e.md). Every E2E run signs up fresh workspaces ("E2E <scenario> <run>", slug "e2e-…", owner
// "…@e2e.owletly.test"); they pile up in the dev database. Prune deletes those older than N days, every row of them
// in every schema (tables with a tenant_id column, children before parents), then the tenant itself. The audit log
// is append-only by design and keeps its rows (they name the workspace id only).
//
// Refusals (nothing is deleted): OWLETLY_ENV other than dev; a candidate whose name or slug does not match the E2E
// pattern (never the demo tenant); fewer than 1 day; a connection that is not the database owner (CheckOwner).
//
// A purge runs as the database OWNER (OWLETLY_MIGRATE_DATABASE_URL; in dev the compose superuser) and marks its
// transaction with owletly.purge_tenant = <the workspace>: books' posted journal lines and entries and its issued
// invoices are immutable (BK002, BK005) for everyone else, the runtime role included (books migration 0042, review
// 2026-12-08: graduation and prune-e2e stopped on every workspace that had ever posted an entry).
package devprune

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// NamePattern / SlugPattern are what the E2E harness gives the workspaces it signs up (e2e/payments_fixtures_test.go
// NewWorkspace: "E2E <label> <run>", slug "e2e-<country>-<run>-<rand>").
var (
	NamePattern = regexp.MustCompile(`^E2E [A-Za-z0-9][A-Za-z0-9 ._-]{0,80} [0-9a-z]{4,12}$`)
	SlugPattern = regexp.MustCompile(`^e2e-[a-z0-9][a-z0-9-]{2,60}$`)
)

// Options of a prune.
type Options struct {
	Env string // config.Config.Env: "dev" is allowed
	// Disposable is config.Config.Disposable(): a disposable copy of the production stack (the rehearsal or the E2E
	// copy on a reserved test domain, never the alpha, never live) is allowed too (2026-12-07).
	Disposable bool
	OlderThan  int       // days (>= 1)
	DryRun     bool      // list only
	Now        time.Time // zero = time.Now()
}

// Workspace is one pruned (or, dry run, prunable) workspace.
type Workspace struct {
	ID        uuid.UUID `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Rows      int64     `json:"rows_deleted"`
	Error     string    `json:"error,omitempty"`
}

// Result of a prune.
type Result struct {
	DryRun     bool        `json:"dry_run"`
	Cutoff     time.Time   `json:"cutoff"`
	Workspaces []Workspace `json:"workspaces"`
	Deleted    int         `json:"deleted"`
	Failed     int         `json:"failed"`
	// UsersDeleted counts E2E owners (…@e2e.owletly.test) left without any workspace and deleted with them.
	UsersDeleted int64 `json:"users_deleted"`
}

// ErrNotDev refuses a prune outside the dev environment.
var ErrNotDev = errors.New("dev prune-e2e: refusing to delete workspaces unless OWLETLY_ENV=dev or the stack is a disposable copy of the production stack (simulator mode on a reserved test domain such as owletly.test)")

// Matches reports whether a workspace looks like one `make e2e` created.
func Matches(slug, name string) bool {
	return SlugPattern.MatchString(slug) && NamePattern.MatchString(name)
}

// ErrNotOwner refuses a purge on a connection that cannot act as the owner of every workspace table.
var ErrNotOwner = errors.New("workspace purge: the connection is not the database owner")

// PurgeSetting is the transaction-local setting a workspace purge sets to the workspace's id; books' immutability
// guards let the owner delete that workspace's ledger only inside such a transaction (books migration 0042).
const PurgeSetting = "owletly.purge_tenant"

// CheckOwner verifies, before anything is deleted, that database's connections run as a role that can act as the
// owner of every table with a tenant_id column: the runtime role (owletly_app) is refused, because books' posted
// ledger and issued invoices are immutable for it and the purge would stop on the first workspace that ever posted.
func CheckOwner(ctx context.Context, database *db.DB) error {
	var who string
	var notOwned []string
	err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT current_user::text`).Scan(&who); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT n.nspname || '.' || c.relname FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped
			WHERE c.relkind IN ('r', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			  AND NOT pg_has_role(current_user, c.relowner, 'USAGE')
			ORDER BY 1 LIMIT 4`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			notOwned = append(notOwned, s)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("workspace purge: owner check: %w", err)
	}
	if len(notOwned) > 0 {
		more := ""
		if len(notOwned) > 3 {
			notOwned, more = notOwned[:3], ", …"
		}
		return fmt.Errorf("%w: it runs as %q, which does not own %s%s; run it with the owner URL in OWLETLY_MIGRATE_DATABASE_URL "+
			"(books' posted ledger and issued invoices are immutable for the runtime role)", ErrNotOwner, who, strings.Join(notOwned, ", "), more)
	}
	return nil
}

// Prune deletes the E2E workspaces created before now − OlderThan days. database must be the owner connection
// (CheckOwner) unless it is a dry run.
func Prune(ctx context.Context, database *db.DB, o Options) (Result, error) {
	if o.Env != config.EnvDev && !o.Disposable {
		return Result{}, ErrNotDev
	}
	if o.OlderThan < 1 {
		return Result{}, fmt.Errorf("dev prune-e2e: --older-than must be at least 1 day")
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	res := Result{DryRun: o.DryRun, Cutoff: now.Add(-time.Duration(o.OlderThan) * 24 * time.Hour).UTC(), Workspaces: []Workspace{}}
	var cands []Workspace
	if err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, slug::text, name, created_at FROM platform.tenants
			WHERE created_at < $1 AND slug::text LIKE 'e2e-%' AND name LIKE 'E2E %' ORDER BY created_at, id`, res.Cutoff)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w Workspace
			if err := rows.Scan(&w.ID, &w.Slug, &w.Name, &w.CreatedAt); err != nil {
				return err
			}
			if Matches(w.Slug, w.Name) { // the SQL prefilter is loose; the patterns decide
				cands = append(cands, w)
			}
		}
		return rows.Err()
	}); err != nil {
		return res, err
	}
	if o.DryRun || len(cands) == 0 {
		res.Workspaces = append(res.Workspaces, cands...)
		return res, nil
	}
	if err := CheckOwner(ctx, database); err != nil {
		return res, err
	}
	tables, err := tenantTables(ctx, database)
	if err != nil {
		return res, err
	}
	for _, w := range cands {
		n, err := deleteWorkspace(ctx, database, w.ID, tables, true)
		w.Rows = n
		if err != nil {
			w.Error = err.Error()
			res.Failed++
		} else {
			res.Deleted++
		}
		res.Workspaces = append(res.Workspaces, w)
	}
	if res.Deleted > 0 {
		res.UsersDeleted = deleteOrphanE2EUsers(ctx, database)
	}
	return res, nil
}

// deleteOrphanE2EUsers deletes the E2E harness's sign-up users (…@e2e.owletly.test) that no longer belong to any
// workspace (best effort: a user something else still references is kept).
func deleteOrphanE2EUsers(ctx context.Context, database *db.DB) int64 {
	var n int64
	_ = database.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass('identity.users') IS NOT NULL AND to_regclass('identity.memberships') IS NOT NULL`).Scan(&exists); err != nil || !exists {
			return err
		}
		return savepoint(ctx, tx, func() error {
			tag, err := tx.Exec(ctx, `DELETE FROM identity.users u WHERE u.email::text LIKE '%@e2e.owletly.test'
				AND NOT EXISTS (SELECT 1 FROM identity.memberships m WHERE m.user_id = u.id)`)
			n = tag.RowsAffected()
			return err
		})
	})
	return n
}

// DeleteWorkspace deletes every row of one workspace in every schema (tables with a tenant_id column, children
// before parents) and then the tenant, in one transaction; the append-only audit log keeps its rows. database must be
// the owner connection (CheckOwner: books' ledger). It does not check the environment: callers decide (Prune: dev
// only; `owletly alpha graduate`: flagged alpha workspaces only; identity's "Close workspace": a confirmed closure
// after its 30 days, with PurgeOptions).
func DeleteWorkspace(ctx context.Context, database *db.DB, id uuid.UUID) (int64, error) {
	return DeleteWorkspaceWith(ctx, database, id, PurgeOptions{})
}

// PurgeOptions narrows a purge. The zero value is the full purge (every row, then the tenant).
type PurgeOptions struct {
	// Keep lists tables ("schema.table") whose rows of the workspace stay: Owletly's own billing and tax records a
	// closed workspace leaves behind for the statutory period (security.md §6.3, §6.5). Pass what KeepClosure
	// returns, so that every table a kept table points at through a foreign key is kept too; a table that is not
	// listed is deleted whatever it is.
	Keep []string
	// KeepTenant keeps the platform.tenants row (the caller anonymises it): required while anything is kept, since the
	// kept rows reference it.
	KeepTenant bool
}

// DeleteWorkspaceWith is DeleteWorkspace narrowed by o (identity's workspace closure, E7). It refuses a keep list
// without KeepTenant: the kept rows would cascade away with the tenant.
func DeleteWorkspaceWith(ctx context.Context, database *db.DB, id uuid.UUID, o PurgeOptions) (int64, error) {
	if len(o.Keep) > 0 && !o.KeepTenant {
		return 0, errors.New("workspace purge: tables are kept but not the tenant row they reference (set KeepTenant)")
	}
	tables, err := tenantTables(ctx, database)
	if err != nil {
		return 0, err
	}
	if len(o.Keep) > 0 {
		keep := make(map[string]bool, len(o.Keep))
		for _, k := range o.Keep {
			keep[k] = true
		}
		kept := tables[:0:0]
		for _, t := range tables {
			if !keep[unquote(t)] {
				kept = append(kept, t)
			}
		}
		tables = kept
	}
	return deleteWorkspace(ctx, database, id, tables, !o.KeepTenant)
}

// KeepClosure returns seeds ("schema.table", sorted, duplicates and tables that do not exist dropped) plus, transitively,
// every table a kept table references through a foreign key, so that keeping the seeds leaves no dangling reference
// (billing.invoices keeps billing.subscriptions). Only tables with a tenant_id column count (others are never purged).
func KeepClosure(ctx context.Context, database *db.DB, seeds []string) ([]string, error) {
	keep := map[string]bool{}
	var err error
	tables := map[string]bool{}
	all, err := tenantTables(ctx, database)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		tables[unquote(t)] = true
	}
	pending := []string{}
	for _, s := range seeds {
		if tables[s] && !keep[s] {
			keep[s] = true
			pending = append(pending, s)
		}
	}
	err = database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		for len(pending) > 0 {
			t := pending[0]
			pending = pending[1:]
			rows, err := tx.Query(ctx, `SELECT DISTINCT rn.nspname || '.' || rc.relname FROM pg_constraint con
				JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
				JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
				WHERE con.contype = 'f' AND n.nspname || '.' || c.relname = $1`, t)
			if err != nil {
				return err
			}
			var parents []string
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					rows.Close()
					return err
				}
				parents = append(parents, p)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, p := range parents {
				if tables[p] && !keep[p] {
					keep[p] = true
					pending = append(pending, p)
				}
			}
		}
		return nil
	})
	out := make([]string, 0, len(keep))
	for t := range keep {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, err
}

// unquote turns a sanitised identifier ("billing"."invoices") back into schema.table (identifiers here are plain).
func unquote(s string) string { return strings.ReplaceAll(s, `"`, "") }

// tenantTables lists every table with a tenant_id column (schema-qualified), except the append-only audit log and
// the tenants table itself.
func tenantTables(ctx context.Context, database *db.DB) ([]string, error) {
	var out []string
	err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.table_schema, c.table_name FROM information_schema.columns c
			JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
			WHERE c.column_name = 'tenant_id' AND c.table_schema NOT IN ('pg_catalog', 'information_schema')
			  AND NOT (c.table_schema = 'platform' AND c.table_name IN ('audit_log', 'tenants'))`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s, n string
			if err := rows.Scan(&s, &n); err != nil {
				return err
			}
			out = append(out, pgx.Identifier{s, n}.Sanitize())
		}
		return rows.Err()
	})
	sort.Strings(out)
	return out, err
}

// deleteWorkspace deletes one workspace's rows in one transaction: tables are retried until no foreign key blocks
// them (children first), then (deleteTenant) the tenant row. Any other error rolls the whole workspace back.
func deleteWorkspace(ctx context.Context, database *db.DB, id uuid.UUID, tables []string, deleteTenant bool) (int64, error) {
	var total int64
	err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
		total = 0
		// the deliberate whole-workspace purge books' immutability guards let the owner through (migration 0042)
		if _, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, PurgeSetting, id.String()); err != nil {
			return fmt.Errorf("mark the purge: %w", err)
		}
		pending := append([]string(nil), tables...)
		for len(pending) > 0 {
			var next []string
			var lastFK error
			for _, tbl := range pending {
				var n int64
				err := savepoint(ctx, tx, func() error {
					tag, err := tx.Exec(ctx, `DELETE FROM `+tbl+` WHERE tenant_id = $1`, id)
					n = tag.RowsAffected()
					return err
				})
				var pg *pgconn.PgError
				switch {
				case err == nil:
					total += n
				case errors.As(err, &pg) && pg.Code == "23503": // a child still points here: try again after the others
					next, lastFK = append(next, tbl), err
				default:
					return fmt.Errorf("%s: %w", tbl, err)
				}
			}
			if len(next) == len(pending) {
				return fmt.Errorf("blocked by foreign keys (%s): %w", strings.Join(next, ", "), lastFK)
			}
			pending = next
		}
		if !deleteTenant {
			return nil
		}
		tag, err := tx.Exec(ctx, `DELETE FROM platform.tenants WHERE id = $1`, id)
		if err != nil {
			return fmt.Errorf("platform.tenants: %w", err)
		}
		total += tag.RowsAffected()
		return nil
	})
	return total, err
}

func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	if _, err := tx.Exec(ctx, "SAVEPOINT devprune"); err != nil {
		return err
	}
	if err := fn(); err != nil {
		if _, rerr := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT devprune"); rerr != nil {
			return rerr
		}
		return err
	}
	_, err := tx.Exec(ctx, "RELEASE SAVEPOINT devprune")
	return err
}
