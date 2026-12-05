package connect_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The demo workspace gets simulated Shopify and Daraz channels with linked listings and imported orders; a second
// seed run changes nothing.
func TestConnectSeedDemoIsIdempotent(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), connect.New())
	ctx := context.Background()
	res, err := seed.Run(ctx, env.Deps)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	count := func(q string) int {
		var n int
		if err := env.DB.InTenantReadTx(ctx, res.TenantID, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	snapshot := func() [4]int {
		return [4]int{count(`SELECT count(*) FROM connect.connections WHERE status='active'`),
			count(`SELECT count(*) FROM connect.listing_links WHERE status='linked'`),
			count(`SELECT count(*) FROM connect.order_links WHERE state='imported'`),
			count(`SELECT count(*) FROM sales.orders WHERE channel='marketplace'`)}
	}
	first := snapshot()
	if first[0] != 2 || first[1] < 4 || first[2] != 3 || first[3] != 3 {
		t.Fatalf("demo connect data: connections/links/imported/orders = %v", first)
	}
	if _, err := seed.Run(ctx, env.Deps); err != nil {
		t.Fatalf("seed (2nd run): %v", err)
	}
	if second := snapshot(); second != first {
		t.Fatalf("second seed changed data: %v → %v", first, second)
	}
}
