package connect_test

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The demo workspace gets simulated Shopify and Daraz channels with linked listings and imported orders; a second
// seed run changes nothing.
func TestConnectSeedDemoIsIdempotent(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), connect.New())
	ctx := context.Background()
	res := env.Seed(t)
	count := func(q string) int { return testkit.TenantScalar[int](t, env.DB, res.TenantID, q) }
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
	_, err := seed.Run(ctx, env.Deps)
	must.NoErr(t, err, "seed (2nd run)")
	if second := snapshot(); second != first {
		t.Fatalf("second seed changed data: %v → %v", first, second)
	}
}
