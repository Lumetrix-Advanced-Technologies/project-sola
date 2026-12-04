package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

func insertItem(ctx context.Context, tx pgx.Tx, tenant any, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO testmod.items (id, tenant_id, name, created_at) VALUES ($1,$2,$3,now())`, ids.New(), tenant, name)
	return err
}

func names(t *testing.T, ctx context.Context, tx pgx.Tx) []string {
	t.Helper()
	rows, err := tx.Query(ctx, `SELECT name FROM testmod.items ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func TestRLSTenantIsolation(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, testmod.New())
	a := testkit.NewTenant(t, database)
	b := testkit.NewTenant(t, database)

	if err := database.InTenantTx(ctx, a, func(tx pgx.Tx) error { return insertItem(ctx, tx, a, "a1") }); err != nil {
		t.Fatal(err)
	}
	if err := database.InTenantTx(ctx, b, func(tx pgx.Tx) error { return insertItem(ctx, tx, b, "b1") }); err != nil {
		t.Fatal(err)
	}

	t.Run("runtime role is owletly_app without BYPASSRLS", func(t *testing.T) {
		var user string
		var super, bypass bool
		err := database.Pool().QueryRow(ctx, `SELECT current_user, r.rolsuper, r.rolbypassrls FROM pg_roles r WHERE r.rolname = current_user`).
			Scan(&user, &super, &bypass)
		if err != nil {
			t.Fatal(err)
		}
		if user != db.AppRole || super || bypass {
			t.Fatalf("runtime role = %s super=%v bypassrls=%v; want owletly_app, false, false", user, super, bypass)
		}
	})

	t.Run("tenant A reads only its rows", func(t *testing.T) {
		_ = database.InTenantReadTx(ctx, a, func(tx pgx.Tx) error {
			if got := names(t, ctx, tx); len(got) != 1 || got[0] != "a1" {
				t.Fatalf("tenant A sees %v, want [a1]", got)
			}
			return nil
		})
	})

	t.Run("tenant A cannot insert rows for tenant B", func(t *testing.T) {
		err := database.InTenantTx(ctx, a, func(tx pgx.Tx) error { return insertItem(ctx, tx, b, "evil") })
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42501" {
			t.Fatalf("cross-tenant insert err = %v, want 42501 (RLS WITH CHECK)", err)
		}
	})

	t.Run("tenant A cannot update or delete tenant B rows", func(t *testing.T) {
		_ = database.InTenantTx(ctx, a, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE testmod.items SET name='hacked' WHERE name='b1'`)
			if err != nil || tag.RowsAffected() != 0 {
				t.Fatalf("update affected %d rows (err %v), want 0", tag.RowsAffected(), err)
			}
			tag, err = tx.Exec(ctx, `DELETE FROM testmod.items WHERE name='b1'`)
			if err != nil || tag.RowsAffected() != 0 {
				t.Fatalf("delete affected %d rows (err %v), want 0", tag.RowsAffected(), err)
			}
			return nil
		})
		// moving a row to another tenant is also blocked (WITH CHECK on UPDATE)
		err := database.InTenantTx(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE testmod.items SET tenant_id=$1 WHERE name='a1'`, b)
			return err
		})
		if err == nil {
			t.Fatal("re-assigning a row to another tenant succeeded")
		}
	})

	t.Run("queries outside InTenantTx see zero rows", func(t *testing.T) {
		var n int
		if err := database.Pool().QueryRow(ctx, `SELECT count(*) FROM testmod.items`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("raw pool sees %d rows, want 0", n)
		}
		// and after a tenant tx ran on the same pooled connection (setting is tx-local)
		_ = database.InTenantReadTx(ctx, a, func(pgx.Tx) error { return nil })
		if err := database.Pool().QueryRow(ctx, `SELECT count(*) FROM testmod.items`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("raw pool after tenant tx sees %d rows, want 0", n)
		}
		if _, err := database.Pool().Exec(ctx, `INSERT INTO testmod.items (id, tenant_id, name, created_at) VALUES ($1,$2,'x',now())`, ids.New(), a); err == nil {
			t.Fatal("insert outside a tenant tx succeeded")
		}
	})

	t.Run("InPlatformTx sees every tenant", func(t *testing.T) {
		_ = database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			if got := names(t, ctx, tx); len(got) != 2 {
				t.Fatalf("platform tx sees %v, want 2 rows", got)
			}
			return nil
		})
	})

	t.Run("nil tenant is rejected", func(t *testing.T) {
		if err := database.InTenantTx(ctx, [16]byte{}, func(pgx.Tx) error { return nil }); !errors.Is(err, db.ErrNoTenant) {
			t.Fatalf("err = %v, want ErrNoTenant", err)
		}
	})

	t.Run("audit_log is append-only for owletly_app", func(t *testing.T) {
		err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.audit_log (id, actor_type, action, at) VALUES ($1,'system','test.audit.written',now())`, ids.New())
			return err
		})
		if err != nil {
			t.Fatalf("insert audit: %v", err)
		}
		err = database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.audit_log SET action='x'`)
			return err
		})
		if err == nil {
			t.Fatal("UPDATE on audit_log succeeded")
		}
		err = database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM platform.audit_log`)
			return err
		})
		if err == nil {
			t.Fatal("DELETE on audit_log succeeded")
		}
	})

	t.Run("nested InTenantTx joins the outer transaction", func(t *testing.T) {
		err := database.InTenantTx(ctx, a, func(tx pgx.Tx) error {
			inner := db.WithTx(ctx, tx)
			return database.InTenantTx(inner, a, func(tx2 pgx.Tx) error {
				if db.Unwrap(tx2) != db.Unwrap(tx) {
					t.Error("nested call did not reuse the transaction")
				}
				return nil
			})
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
