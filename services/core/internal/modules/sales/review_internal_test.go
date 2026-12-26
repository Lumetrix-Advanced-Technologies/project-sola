package sales

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func bigOrder(n int, name string) *Order {
	o := &Order{ID: uuid.New(), Number: "SO-2026-000001", Status: contracts.StatusPendingVerification, Currency: "BDT",
		Customer: contracts.Customer{Name: "x", Phone: "+8801711000101"}}
	for i := 0; i < n; i++ {
		p, w := uuid.New(), uuid.New()
		c := int64(140000)
		o.Lines = append(o.Lines, Line{ID: uuid.New(), Position: i + 1, ProductID: uuid.New(), ParentProductID: &p, SKU: "PJ-12-M-BLUE-XL",
			Name: name, Qty: qty.Int(2), Currency: "BDT", UnitPriceMinor: 250000, UnitCostMinor: &c,
			DiscountMinor: 1000, OrderDiscountMinor: 500, TaxRateBP: 1500, TaxMinor: 30000, AmountMinor: 499000, LineTotalMinor: 469000,
			PriceRule: "event:eid_2027", Tracked: true, WarehouseID: &w})
	}
	o.finalize()
	return o
}

// event-catalog §2 rule 8: event payloads have a hard limit of 64 KiB. A
// 100-line order produced a ~98 KiB sales.order.* event (lines twice: top-level
// and snapshot). Lines are now trimmed to fit and flagged lines_truncated.
func TestOrderEventFitsSizeLimit(t *testing.T) {
	s := &service{d: &module.Deps{Config: config.Config{PIIPepper: "x"}}}
	long := strings.Repeat("জামদানি শাড়ি প্রিমিয়াম ", 8) // long Bangla product name (3 bytes per rune)
	for _, n := range []int{100, 250, 500} {
		ev := s.buildOrderEvent(bigOrder(n, long), nil, "x", audit.System("t"), nil)
		b, err := json.Marshal(ev)
		must.NoErr(t, err)
		if len(b) > maxEventBytes || len(b) > 64*1024 {
			t.Fatalf("%d lines: event is %d bytes (limit %d)", n, len(b), maxEventBytes)
		}
		if !ev.LinesTruncated || len(ev.Lines) == 0 || len(ev.Snapshot.Lines) > len(ev.Lines) {
			t.Fatalf("%d lines: truncated=%v lines=%d snapshot lines=%d", n, ev.LinesTruncated, len(ev.Lines), len(ev.Snapshot.Lines))
		}
		if ev.TotalMinor != bigOrder(n, long).TotalMinor || ev.Lines[0].LineID == uuid.Nil {
			t.Fatal("trimming must keep totals and the first lines")
		}
	}
	// ordinary orders are untouched
	ev := s.buildOrderEvent(bigOrder(3, "Eid Panjabi"), nil, "x", audit.System("t"), nil)
	if ev.LinesTruncated || len(ev.Lines) != 3 || len(ev.Snapshot.Lines) != 3 {
		t.Fatalf("3-line order: truncated=%v lines=%d snapshot=%d", ev.LinesTruncated, len(ev.Lines), len(ev.Snapshot.Lines))
	}
}

// BUG-0502: the contract snapshot (GetOrder and the events' snapshot) says when an order has a pre-order line, so
// shield caps the advance of goods not ready to ship (DCOG 2021 ৩.২.১০).
func TestSnapshotCarriesPreOrder(t *testing.T) {
	o := bigOrder(2, "Eid Lehenga")
	if toSnapshot(o, false, 0).HasPreOrder {
		t.Fatal("no pre-order line, yet has_pre_order")
	}
	o.Lines[1].PreOrder, o.HasPreOrder = true, true
	if !toSnapshot(o, false, 0).HasPreOrder || !toSnapshot(o, true, maxEventLines).HasPreOrder {
		t.Fatal("pre-order line not in the snapshot")
	}
	s := &service{d: &module.Deps{Config: config.Config{PIIPepper: "x"}}}
	if ev := s.buildOrderEvent(o, nil, "x", audit.System("t"), nil); !ev.Snapshot.HasPreOrder {
		t.Fatal("pre-order line not in the event's snapshot")
	}
}
