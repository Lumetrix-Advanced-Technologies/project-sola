package tenancy_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Regression (E2E suite 2026-12-02, TestInventoryConcurrency): sales prices an order inside its transaction and,
// for the country-locked tax regime, reads the workspace profile (books → identity → Tenancy.GetTenant). GetTenant
// opened a second transaction, i.e. waited for a second pool connection while holding one: 12 concurrent checkout
// submits on a 12-connection pool all hung for 60 s. Inside a caller's transaction (db.WithTx, tenant or platform
// scope) GetTenant must read through it; with a one-connection pool the old code blocked until the deadline.
func TestGetTenantReadsThroughTheCallersTransaction(t *testing.T) {
	base := testkit.NewDB(t)
	tenant := testkit.NewTenant(t, base)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	one, err := db.Open(ctx, testkit.URL(base), db.Options{MaxConns: 1, AppName: "tenancy-ambient-test"})
	must.NoErr(t, err)
	defer one.Close()
	st := tenancy.NewStore(one, clock.Real{}, nil, time.Minute)

	for _, scope := range []string{"tenant", "platform"} {
		t.Run(scope, func(t *testing.T) {
			tctx, tcancel := context.WithTimeout(ctx, 3*time.Second)
			defer tcancel()
			start := time.Now()
			fn := func(tx pgx.Tx) error {
				got, err := st.GetTenant(db.WithTx(tctx, tx), tenant)
				if err != nil {
					return err
				}
				if got.ID != tenant || got.Slug == "" {
					t.Errorf("GetTenant inside the transaction = %+v", got)
				}
				return nil
			}
			if scope == "tenant" {
				err = one.InTenantTx(tctx, tenant, fn)
			} else {
				err = one.InPlatformTx(tctx, fn)
			}
			if err != nil {
				t.Fatalf("GetTenant inside a %s transaction on a 1-connection pool: %v", scope, err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("GetTenant inside the %s transaction waited %s for a second connection", scope, d)
			}
		})
	}

	// outside any transaction it still opens its own; an unknown tenant is still 404
	got, err := st.GetTenant(ctx, tenant)
	if err != nil || got.ID != tenant {
		t.Fatalf("GetTenant outside a transaction = %+v, %v", got, err)
	}
	if _, err := st.GetTenant(ctx, [16]byte{1}); err == nil {
		t.Fatal("unknown tenant: want not found")
	}
}
