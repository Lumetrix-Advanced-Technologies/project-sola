package db_test

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// A read-only transaction is ONE consistent snapshot: a commit that lands between two of its statements is seen by
// neither. Found by the E2E suite (TestQuoteToCash/voice_confirm, intermittently): GET /v1/shield/orders/{id} read
// the verification ("voice_pending"), then shield's call job committed the call together with the state change
// ("calling"), then the same read listed the calls — and answered a call next to a verification that had not placed
// it. At READ COMMITTED every statement takes a new snapshot; read transactions now run at REPEATABLE READ (which
// never fails a read-only transaction).
func TestReadTxIsOneSnapshot(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	must.NoErr(t, database.InTenantTx(ctx, a, func(tx pgx.Tx) error { return insertItem(ctx, tx, a, "a1") }))

	for _, rd := range []struct {
		name string
		read func(fn db.TxFunc) error
	}{
		{"tenant", func(fn db.TxFunc) error { return database.InTenantReadTx(ctx, a, fn) }},
		{"platform", func(fn db.TxFunc) error { return database.InPlatformReadTx(ctx, fn) }},
	} {
		t.Run(rd.name, func(t *testing.T) {
			var before, after []string
			err := rd.read(func(tx pgx.Tx) error {
				before = names(t, ctx, tx)
				// another request commits while this read is between two statements (its own connection: ctx
				// carries no transaction)
				if err := database.InTenantTx(ctx, a, func(w pgx.Tx) error { return insertItem(ctx, w, a, "late-"+rd.name) }); err != nil {
					return err
				}
				after = names(t, ctx, tx)
				return nil
			})
			must.NoErr(t, err)
			if !slices.Equal(before, after) {
				t.Fatalf("one read transaction saw two states: %v, then %v", before, after)
			}
			// the commit is there for the next read
			_ = database.InTenantReadTx(ctx, a, func(tx pgx.Tx) error {
				if got := names(t, ctx, tx); !slices.Contains(got, "late-"+rd.name) {
					t.Fatalf("the next read does not see the commit: %v", got)
				}
				return nil
			})
		})
	}

	// read-write transactions keep READ COMMITTED (a writer must see the rows committed before its statements)
	err := database.InTenantTx(ctx, a, func(tx pgx.Tx) error {
		var iso string
		if err := tx.QueryRow(ctx, `SHOW transaction_isolation`).Scan(&iso); err != nil {
			return err
		}
		if iso != "read committed" {
			t.Fatalf("read-write transaction isolation %q, want read committed", iso)
		}
		return nil
	})
	must.NoErr(t, err)
}
