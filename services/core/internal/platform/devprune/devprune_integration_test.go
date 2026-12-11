package devprune_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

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
	res, err := devprune.Prune(ctx, database, devprune.Options{Env: config.EnvDev, OlderThan: 7})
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
