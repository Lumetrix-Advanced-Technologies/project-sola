package books_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0526 (S1, 2026-12-02), re-checked 2026-12-07: sales prices an order inside its transaction and asks books for
// the workspace's tax regime (contracts.TaxRegimes.Workspace), which reads books' company and then the workspace
// profile through identity (contracts.Workspace.Profile → Tenancy.GetTenant). When any of those opened a second
// transaction the order transaction waited for a second pool connection: 12 concurrent checkout submits on a
// 12-connection pool hung for 60 s. The whole chain — books → identity → tenancy — must read through the caller's
// transaction: on a ONE-connection pool it completes instead of blocking until the deadline.
func TestTaxRegimeInsideTheOrderTransactionNeedsNoSecondConnection(t *testing.T) {
	mods := []module.Module{identity.New(), books.New()}
	base := testkit.NewDB(t, mods...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	one, err := db.Open(ctx, testkit.URL(base), db.Options{MaxConns: 1, AppName: "bug0526-test"})
	must.NoErr(t, err)
	defer one.Close()
	d := testkit.NewDeps(t, one, testkit.WithModules(mods...))
	testkit.InitModules(t, d)
	tenant := testkit.NewTenant(t, base)
	tr, err := ports.Get[contracts.TaxRegimes](d.Ports)
	must.NoErr(t, err)
	// warm nothing: the settings, flags and tenancy caches are cold, as on the first order after a restart
	tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
	defer tcancel()
	start := time.Now()
	var ws contracts.WorkspaceTax
	err = one.InTenantTx(tctx, tenant, func(tx pgx.Tx) error {
		var err error
		ws, err = tr.Workspace(db.WithTx(tctx, tx), tenant)
		return err
	})
	if err != nil {
		t.Fatalf("tax regime inside the order transaction on a 1-connection pool: %v (after %s)", err, time.Since(start))
	}
	if ws.Country != "BD" || ws.Regime.Code == "" {
		t.Fatalf("workspace tax %+v", ws)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("the tax regime waited %s for a second connection", el)
	}
}
