package shield

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// TestCODDue: the courier collects total − the allocated advance − the order's other payments, whatever sales'
// paid_minor already counts of the advance (it applies it asynchronously) and of a late / duplicate advance shield
// holds to refund (BUG-0199: sales counted it, which lowered the COD amount by the duplicate; BUG-1009: sales now
// leaves it out once it has seen the hold and reports it as held, salesHeld).
func TestCODDue(t *testing.T) {
	const total = 150000
	for _, c := range []struct {
		name                  string
		paid, allocated, held int64
		want                  int64
		salesHeld             int64
	}{
		{"plain COD order", 0, 0, 0, 150000, 0},
		{"other payment only", 20000, 0, 0, 130000, 0},
		{"advance counted by sales", 12000, 12000, 0, 138000, 0},
		{"advance not yet counted by sales", 0, 12000, 0, 138000, 0},
		{"refunded advance (net 0) is collected again", 0, 0, 0, 150000, 0},
		// BUG-0199: a held duplicate never lowers the COD amount
		{"duplicate counted by sales", 24000, 12000, 12000, 138000, 0},
		{"duplicate not yet counted by sales", 12000, 12000, 12000, 138000, 0},
		{"neither counted yet", 0, 12000, 12000, 138000, 0},
		{"duplicate counted, advance not yet", 12000, 12000, 12000, 138000, 0},
		{"larger duplicate counted, advance not yet", 20000, 12000, 20000, 138000, 0},
		{"duplicate and another payment counted", 44000, 12000, 12000, 118000, 0},
		{"duplicate refunded at shield and sales", 12000, 12000, 0, 138000, 0},
		{"late advance held, nothing allocated", 13000, 0, 13000, 150000, 0},
		{"late advance reinstated (allocated)", 13000, 13000, 0, 137000, 0},
		{"held money pushes paid above the total", 160000, 10000, 10000, 0, 0},
		// shield records the duplicate's refund before sales does and sales has not seen the hold either: a parcel
		// booked in those seconds is still lowered by it (exact once sales has seen the hold, below)
		{"duplicate refunded at shield, not yet at sales", 24000, 12000, 0, 126000, 0},
		// BUG-1009: sales has seen the hold and leaves the held money out of paid (Totals.Held)
		{"duplicate held by sales", 12000, 12000, 12000, 138000, 12000},
		{"duplicate held by sales, advance not yet counted", 0, 12000, 12000, 138000, 12000},
		{"duplicate held by sales and another payment", 32000, 12000, 12000, 118000, 12000},
		{"duplicate refunded at shield, still held at sales", 12000, 12000, 0, 138000, 12000},
		{"duplicate refunded at both", 12000, 12000, 0, 138000, 0},
		{"late advance held by sales, nothing allocated", 0, 0, 13000, 150000, 13000},
		{"late advance held by sales and another payment", 20000, 0, 13000, 130000, 13000},
		// the remaining window: sales has seen the hold but not yet the capture, so it reports nothing held; the COD is
		// too high by at most the other payment until the capture arrives
		{"held at sales before its capture", 32000, 12000, 12000, 130000, 0},
	} {
		o := contracts.OrderSnapshot{Totals: contracts.OrderTotals{Total: money.BDT(total), Paid: money.BDT(c.paid),
			Due: money.BDT(max(total-c.paid, 0)), Held: money.BDT(c.salesHeld)}}
		if got := codDue(o, c.allocated, c.held); got != c.want {
			t.Errorf("%s (paid %d, allocated %d, held %d): COD %d, want %d", c.name, c.paid, c.allocated, c.held, got, c.want)
		}
	}
}
