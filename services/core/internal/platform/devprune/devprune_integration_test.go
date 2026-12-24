package devprune_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// ownerPool opens the owner connection (no SET ROLE) to database: what OWLETLY_MIGRATE_DATABASE_URL gives the CLI.
func ownerPool(t *testing.T, database *db.DB) *db.DB {
	t.Helper()
	owner, err := db.Open(context.Background(), testkit.URL(database), db.Options{Admin: true, MaxConns: 2, AppName: "devprune-test-owner"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	return owner
}

// prune-e2e deletes only old workspaces that match the E2E pattern, every row of them, and only in dev.
func TestPruneE2EWorkspaces(t *testing.T) {
	database := testkit.NewDB(t, identity.New(), sales.New())
	ctx := context.Background()
	old := time.Now().Add(-10 * 24 * time.Hour)
	mk := func(slug, name string, created time.Time) uuid.UUID {
		id := uuid.New()
		if err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, created_at) VALUES ($1,$2,$3,$4)`, id, slug, name, created); err != nil {
				return err
			}
			// rows in a module table (sales series + settings) and a platform table
			if _, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
				VALUES ('sales', $1, '{}', 'test', now())`, id); err != nil {
				return err
			}
			uid := uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO identity.users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'x', now(), now())`,
				uid, slug+"@e2e.owletly.test"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at) VALUES ($1,$2,$3,'{owner}', now(), now())`,
				uuid.New(), id, uid)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone := mk("e2e-bd-k3x9a1-abc", "E2E Connect k3x9a1", old)
	recent := mk("e2e-bd-k3x9a2-abc", "E2E Connect k3x9a2", time.Now())
	demo := mk("dhaka-threads-x", "Dhaka Threads", old)
	lookalike := mk("e2e-bd-k3x9a3-abc", "My real shop", old) // slug only: kept

	if _, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvProd, OlderThan: 7}); err != devprune.ErrNotDev {
		t.Fatalf("prod: %v", err)
	}
	// a disposable copy of the production stack (the rehearsal / E2E copy on a reserved test domain) may prune too
	if _, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvProd, Disposable: true, OlderThan: 7, DryRun: true}); err != nil {
		t.Fatalf("prune on a disposable production copy: %v", err)
	}
	if _, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvDev, OlderThan: 0}); err == nil {
		t.Fatal("0 days accepted")
	}
	dry, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvDev, OlderThan: 7, DryRun: true})
	if err != nil || len(dry.Workspaces) != 1 || dry.Workspaces[0].ID != gone || dry.Deleted != 0 {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	// the purge runs as the owner (review 2026-12-08: books' ledger is immutable for the runtime role)
	if _, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvDev, OlderThan: 7}); !errors.Is(err, devprune.ErrNotOwner) {
		t.Fatalf("a purge on the runtime pool: %v", err)
	}
	owner := ownerPool(t, database)
	res, err := devprune.Prune(ctx, owner, devprune.Options{Env: config.EnvDev, OlderThan: 7})
	if err != nil || res.Deleted != 1 || res.Failed != 0 || res.Workspaces[0].Rows < 3 || res.UsersDeleted != 1 {
		t.Fatalf("prune %+v %v", res, err)
	}
	count := func(q string, args ...any) (n int) {
		_ = database.InPlatformReadTx(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&n) })
		return n
	}
	if count(`SELECT count(*) FROM platform.tenants WHERE id=$1`, gone) != 0 || count(`SELECT count(*) FROM platform.module_settings WHERE tenant_id=$1`, gone) != 0 {
		t.Fatal("pruned workspace still has rows")
	}
	for _, id := range []uuid.UUID{recent, demo, lookalike} {
		if count(`SELECT count(*) FROM platform.tenants WHERE id=$1`, id) != 1 {
			t.Fatalf("workspace %s was deleted", id)
		}
	}
	if !devprune.Matches("e2e-bd-k3x9a1-abc", "E2E BD Card k3x9a1") || devprune.Matches("dhaka-threads", "E2E X abcd") {
		t.Fatal("pattern")
	}
}

// Review 2026-12-08: an E2E workspace (or an alpha one) that ever posted an entry holds books' posted journal lines and
// issued invoices, immutable by trigger (BK002, BK005); the purge stopped on them, every time. The owner, inside the
// marked purge transaction of that one workspace, deletes them with the rest; the runtime role still cannot, setting
// or not.
func TestPruneDeletesThePostedLedger(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, books.New())
	tok := env.Token(t, "accountant")
	rec := env.Do(t, "POST", "/v1/books/invoices", tok, map[string]any{"kind": "out_invoice", "partner_name": "Rangdhonu Boutique",
		"issue_date": "2026-11-10", "post": true,
		"lines": []map[string]any{{"description": "Panjabi", "qty": "2", "unit_price_minor": 150000, "tax_code": "VAT15"}}})
	testkit.Status(t, rec, http.StatusCreated)
	rec = env.Do(t, "POST", "/v1/books/entries", tok, map[string]any{"journal_code": "MISC", "date": "2026-11-12", "memo": "petty cash top-up",
		"lines": []map[string]any{{"account_code": "1102", "debit_minor": 50000}, {"account_code": "1101", "credit_minor": 50000}}})
	testkit.Status(t, rec, http.StatusCreated)
	count := func(q string) (n int) {
		if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, env.Tenant).Scan(&n) }); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	lines, posted := count(`SELECT count(*) FROM books.journal_lines WHERE tenant_id=$1`), count(`SELECT count(*) FROM books.invoices WHERE tenant_id=$1 AND state <> 'draft'`)
	if lines == 0 || posted == 0 {
		t.Fatalf("fixture: %d journal lines, %d issued invoices", lines, posted)
	}
	// make it an old E2E workspace
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.tenants SET slug = 'e2e-bd-ledger1-abc', name = 'E2E Ledger ledger1', created_at = now() - interval '10 days'
			WHERE id = $1`, env.Tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// the runtime role cannot delete the posted ledger, even with the purge setting set by hand
	err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, devprune.PurgeSetting, env.Tenant.String()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM books.journal_lines WHERE tenant_id = $1`, env.Tenant)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("the runtime role deleted posted journal lines: %v", err)
	}
	// nor can the owner outside a purge of that very workspace
	owner := ownerPool(t, env.DB)
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, devprune.PurgeSetting, uuid.New().String()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM books.journal_lines WHERE tenant_id = $1`, env.Tenant)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("the owner deleted posted journal lines outside the workspace's purge: %v", err)
	}
	if _, err := devprune.Prune(ctx, env.DB, devprune.Options{Env: config.EnvDev, OlderThan: 7}); !errors.Is(err, devprune.ErrNotOwner) {
		t.Fatalf("a purge on the runtime pool: %v", err)
	}

	res, err := devprune.Prune(ctx, owner, devprune.Options{Env: config.EnvDev, OlderThan: 7})
	if err != nil || res.Deleted != 1 || res.Failed != 0 {
		t.Fatalf("prune %+v %v", res, err)
	}
	if n := count(`SELECT count(*) FROM books.journal_lines WHERE tenant_id=$1`) + count(`SELECT count(*) FROM books.journal_entries WHERE tenant_id=$1`) +
		count(`SELECT count(*) FROM books.invoices WHERE tenant_id=$1`) + count(`SELECT count(*) FROM books.invoice_lines WHERE tenant_id=$1`) +
		count(`SELECT count(*) FROM platform.tenants WHERE id=$1`); n != 0 {
		t.Fatalf("%d rows of the pruned workspace's books left", n)
	}
}

// A workspace closure (identity, E7) deletes every row of the workspace but Owletly's own billing records, which stay
// for the statutory period with the tenant row they reference: KeepClosure adds the tables a kept table points at
// (billing.invoices → billing.subscriptions), DeleteWorkspaceWith skips them and keeps the tenant, and another
// workspace's rows are never touched.
func TestDeleteWorkspaceKeepsTheStatutoryBillingRecords(t *testing.T) {
	database := testkit.NewDB(t, identity.New(), billing.New())
	ctx := context.Background()
	now := time.Now()
	mk := func(slug string) uuid.UUID {
		id := uuid.New()
		if err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, created_at) VALUES ($1,$2,$3,$4)`, id, slug, slug, now); err != nil {
				return err
			}
			uid := uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO identity.users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'x', now(), now())`,
				uid, slug+"@closure.test"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at) VALUES ($1,$2,$3,'{owner}', now(), now())`,
				uuid.New(), id, uid); err != nil {
				return err
			}
			sub := uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO billing.subscriptions (id, tenant_id, plan_code, rail, collection, status, currency, amount_minor, "interval",
				current_period_start, current_period_end, created_at, updated_at) VALUES ($1, $2, 'starter', 'simulator', 'owletly_managed', 'active', 'BDT', 1000, 'month', $3, $4, $3, $3)`,
				sub, id, now, now.Add(24*time.Hour)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start, period_end, amount_minor, currency,
				status, issued_at, due_at, paid_at, legal_issuer, provider, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'simulator', 'subscribe', 'starter', $5, $5, 1000, 'BDT', 'paid', $5, $5, $5, '{}', 'simulator', $5, $5)`,
				uuid.New(), id, sub, "OWL-2026-"+strings.ToUpper(slug[len(slug)-6:]), now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	closing := mk("closing-shop-100001")
	staying := mk("staying-shop-100002")
	owner := ownerPool(t, database)

	keep, err := devprune.KeepClosure(ctx, owner, []string{"billing.invoices", "billing.invoices", "billing.no_such_table", "identity.users"})
	if err != nil {
		t.Fatal(err)
	}
	// deduplicated, sorted, the unknown and the tenant-less table dropped, the referenced subscriptions added
	if strings.Join(keep, ",") != "billing.invoices,billing.subscriptions" {
		t.Fatalf("keep closure %v", keep)
	}
	// a keep list without the tenant row is refused: the kept rows would cascade away with it
	if _, err := devprune.DeleteWorkspaceWith(ctx, owner, closing, devprune.PurgeOptions{Keep: keep}); err == nil {
		t.Fatal("kept tables without KeepTenant accepted")
	}
	n, err := devprune.DeleteWorkspaceWith(ctx, owner, closing, devprune.PurgeOptions{Keep: keep, KeepTenant: true})
	if err != nil || n < 1 {
		t.Fatalf("purge %d %v", n, err)
	}
	count := func(q string, args ...any) (n int) {
		if err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(`SELECT count(*) FROM identity.memberships WHERE tenant_id=$1`, closing) != 0 {
		t.Fatal("memberships kept")
	}
	if count(`SELECT count(*) FROM billing.invoices WHERE tenant_id=$1`, closing) != 1 || count(`SELECT count(*) FROM billing.subscriptions WHERE tenant_id=$1`, closing) != 1 {
		t.Fatal("the statutory billing records were deleted")
	}
	if count(`SELECT count(*) FROM platform.tenants WHERE id=$1`, closing) != 1 {
		t.Fatal("the tenant row the kept rows reference was deleted")
	}
	// the other workspace is whole
	if count(`SELECT count(*) FROM identity.memberships WHERE tenant_id=$1`, staying) != 1 || count(`SELECT count(*) FROM billing.invoices WHERE tenant_id=$1`, staying) != 1 {
		t.Fatal("another workspace lost rows")
	}
	// the full purge (DeleteWorkspace) still removes everything, tenant included
	if _, err := devprune.DeleteWorkspace(ctx, owner, staying); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM platform.tenants WHERE id=$1`, staying) != 0 || count(`SELECT count(*) FROM billing.invoices WHERE tenant_id=$1`, staying) != 0 {
		t.Fatal("full purge left rows")
	}
}
