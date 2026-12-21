package db_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// BUG-0517: runtime.Goexit inside a transaction callback — what a test's t.Fatal does — neither returns an error nor
// panics. The transaction used to stay open with its connection acquired (rows open or not), so closing the pool in the
// test cleanup waited until go test's 10-minute timeout. Every kind of transaction now rolls back and releases its
// connection, and nothing it wrote is committed.
func TestGoexitInsideATransactionReleasesTheConnection(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	for _, c := range []struct {
		name string
		run  func(fn db.TxFunc) error
	}{
		{"tenant", func(fn db.TxFunc) error { return database.InTenantTx(ctx, a, fn) }},
		{"tenant read", func(fn db.TxFunc) error { return database.InTenantReadTx(ctx, a, fn) }},
		{"platform", func(fn db.TxFunc) error { return database.InPlatformTx(ctx, fn) }},
		{"platform read", func(fn db.TxFunc) error { return database.InPlatformReadTx(ctx, fn) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = c.run(func(tx pgx.Tx) error {
					if c.name == "tenant" {
						if err := insertItem(ctx, tx, a, "never-committed"); err != nil {
							return err
						}
					}
					rows, err := tx.Query(ctx, `SELECT name FROM testmod.items`) // left open, as a failing assertion leaves them
					if err != nil {
						return err
					}
					_ = rows
					runtime.Goexit()
					return nil
				})
			}()
			<-done
			deadline := time.Now().Add(5 * time.Second)
			for database.Pool().Stat().AcquiredConns() != 0 {
				if time.Now().After(deadline) {
					t.Fatalf("%d connection(s) still acquired after Goexit", database.Pool().Stat().AcquiredConns())
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
	var committed int
	if err := database.InTenantReadTx(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM testmod.items WHERE name = 'never-committed'`).Scan(&committed)
	}); err != nil {
		t.Fatal(err)
	}
	if committed != 0 {
		t.Fatal("a transaction left by Goexit was committed")
	}
}
