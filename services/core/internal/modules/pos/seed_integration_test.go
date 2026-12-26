package pos_test

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Dhaka Threads gets a register per branch (MAIN-1, CTG-1) and, at the main branch, a closed session with three
// counter sales rung up through the real path (one in cash with change, one on bKash, one on the card terminal: B5),
// counted without a variance; a second seed run changes nothing.
func TestPosSeedDemoIsIdempotent(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), pos.New())
	ctx := context.Background()
	res := env.Seed(t)
	count := func(q string) int { return testkit.TenantScalar[int](t, env.DB, res.TenantID, q) }
	snapshot := func() [7]int {
		return [7]int{count(`SELECT count(*) FROM pos.registers`),
			count(`SELECT count(*) FROM pos.sessions WHERE status = 'closed' AND variance_minor = 0`),
			count(`SELECT count(*) FROM pos.sales`),
			count(`SELECT count(*) FROM pos.payments WHERE method = 'merchant_bkash_qr' AND reference = 'DEMO8K2J4M'`),
			count(`SELECT count(*) FROM pos.payments WHERE method = 'merchant_card_terminal' AND reference = '482913'`),
			count(`SELECT count(*) FROM sales.orders WHERE channel = 'pos' AND status = 'delivered'`),
			count(`SELECT count(*) FROM pos.sales WHERE change_minor > 0`)}
	}
	first := snapshot()
	if first != [7]int{2, 1, 3, 1, 1, 3, 1} {
		t.Fatalf("demo pos data: registers/closed sessions/sales/bKash payments/card payments/orders/sales with change = %v", first)
	}
	if count(`SELECT count(DISTINCT branch_id) FROM pos.registers`) != 2 {
		t.Fatal("the registers are not one per branch")
	}
	_, err := seed.Run(ctx, env.Deps)
	must.NoErr(t, err, "seed (2nd run)")
	if second := snapshot(); second != first {
		t.Fatalf("second seed changed data: %v → %v", first, second)
	}
}
