package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// TenantWrite commits what fn wrote and returns fn's value; TenantRead reads in the tenant's scope; a failing fn
// rolls back and still hands back its value with its error.
func TestTenantReadAndWriteReturnFnsValue(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	b := testkit.NewTenant(t, database)

	n, err := db.TenantWrite(ctx, database, a, func(tx pgx.Tx) (int, error) { return 7, insertItem(ctx, tx, a, "a1") })
	if err != nil || n != 7 {
		t.Fatalf("TenantWrite: %d %v", n, err)
	}
	boom := errors.New("boom")
	n, err = db.TenantWrite(ctx, database, a, func(tx pgx.Tx) (int, error) {
		if err := insertItem(ctx, tx, a, "rolled-back"); err != nil {
			return 0, err
		}
		return 3, boom
	})
	if !errors.Is(err, boom) || n != 3 {
		t.Fatalf("failing TenantWrite: %d %v", n, err)
	}

	got, err := db.TenantRead(ctx, database, a, func(tx pgx.Tx) ([]string, error) { return names(t, ctx, tx), nil })
	if err != nil || !slices.Equal(got, []string{"a1"}) {
		t.Fatalf("TenantRead a: %v %v (want the committed row only)", got, err)
	}
	got, err = db.TenantRead(ctx, database, b, func(tx pgx.Tx) ([]string, error) { return names(t, ctx, tx), nil })
	if err != nil || len(got) != 0 {
		t.Fatalf("TenantRead b: %v %v (want none: another tenant's rows)", got, err)
	}
	if _, err := db.TenantRead(ctx, database, uuid.Nil, func(pgx.Tx) (int, error) { return 0, nil }); !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("no tenant: %v", err)
	}
}

// All scans every row in order (nil when there is none, AllOrEmpty an empty list, as the loops they replace answered);
// Column scans one column.
func TestAllAndColumn(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	got, err := db.TenantWrite(ctx, database, a, func(tx pgx.Tx) ([]string, error) {
		none, err := db.All(ctx, tx, db.Column[string], `SELECT name FROM testmod.items`)
		if err != nil || none != nil {
			t.Fatalf("no rows: %#v %v (want nil)", none, err)
		}
		empty, err := db.AllOrEmpty(ctx, tx, db.Column[string], `SELECT name FROM testmod.items`)
		if err != nil || empty == nil || len(empty) != 0 {
			t.Fatalf("no rows: %#v %v (want [])", empty, err)
		}
		for _, n := range []string{"b", "a"} {
			if err := insertItem(ctx, tx, a, n); err != nil {
				return nil, err
			}
		}
		return db.All(ctx, tx, func(r pgx.Row) (string, error) {
			var n string
			err := r.Scan(&n)
			return "item " + n, err
		}, `SELECT name FROM testmod.items WHERE name <> $1 ORDER BY name`, "z")
	})
	if err != nil || !slices.Equal(got, []string{"item a", "item b"}) {
		t.Fatalf("All: %v %v", got, err)
	}
	_, err = db.TenantRead(ctx, database, a, func(tx pgx.Tx) ([]int, error) {
		return db.All(ctx, tx, db.Column[int], `SELECT name FROM testmod.items`) // a text column into an int
	})
	if err == nil {
		t.Fatal("a failing scan must be the error")
	}
}

// PlatformWrite commits across tenants and PlatformRead reads every tenant's rows (the platform role bypasses the
// tenant scope); a failing fn rolls back and still hands back its value with its error.
func TestPlatformReadAndWriteReturnFnsValue(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	b := testkit.NewTenant(t, database)
	n, err := db.PlatformWrite(ctx, database, func(tx pgx.Tx) (int, error) {
		return 2, errors.Join(insertItem(ctx, tx, a, "a1"), insertItem(ctx, tx, b, "b1"))
	})
	if err != nil || n != 2 {
		t.Fatalf("PlatformWrite: %d %v", n, err)
	}
	boom := errors.New("boom")
	if n, err := db.PlatformWrite(ctx, database, func(tx pgx.Tx) (int, error) {
		return 5, errors.Join(insertItem(ctx, tx, a, "rolled-back"), boom)
	}); !errors.Is(err, boom) || n != 5 {
		t.Fatalf("failing PlatformWrite: %d %v", n, err)
	}
	got, err := db.PlatformRead(ctx, database, func(tx pgx.Tx) ([]string, error) {
		return db.All(ctx, tx, db.Column[string], `SELECT name FROM testmod.items ORDER BY name`)
	})
	if err != nil || !slices.Equal(got, []string{"a1", "b1"}) {
		t.Fatalf("PlatformRead: %v %v (want both tenants' committed rows)", got, err)
	}
}
