package sales_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// contracts.MarketplaceOrderReducer (connect, 2026-12-05 review): a channel lowered an imported order before dispatch.
// The cancelled quantities leave the order with their stock (the reservation is made again without expiry), the
// channel's own tax shrinks with its lines, anything else the channel took off becomes discount, replays change
// nothing and a dispatched order is refused.
func TestReduceImportedOrder(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	red, err := ports.Get[contracts.MarketplaceOrderReducer](h.env.Deps.Ports)
	must.NoErr(t, err)
	h.inv.stock(h.shawl.ID, 4)
	in := importInput(uuid.New(), "DZ-RED", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(2), UnitPrice: money.BDT(240000)},
		contracts.ImportLine{ProductID: h.shawl.ID, Qty: qty.Int(1), UnitPrice: money.BDT(100000)})
	in.Source.FulfilledByChannel = false
	in.Tax, in.TaxInclusive = money.BDT(29000), false // the channel's own tax on top: 24000 on the panjabis, 5000 on the shawl
	res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	must.NoErr(t, err)
	o := res.Order
	if o.Totals.Total.Minor != 2*240000+100000+29000+6000 || o.ReservationRef == "" {
		t.Fatalf("import %+v ref %q", o.Totals, o.ReservationRef)
	}
	first := o.ReservationRef
	// the channel cancels the shawl and one panjabi
	got, err := red.ReduceImportedOrder(ctx, h.env.Tenant, o.ID, contracts.ReduceImportInput{Total: money.BDT(240000 + 12000 + 6000),
		Lines: []contracts.ReduceLine{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}, Reason: "cancelled on daraz"})
	must.NoErr(t, err)
	if len(got.Lines) != 1 || got.Lines[0].ProductID != h.panjabi.ID || got.Lines[0].Qty != qty.Int(1) || got.Totals.Tax.Minor != 12000 ||
		got.Totals.Total.Minor != 258000 || got.Totals.Discount.Minor != 0 {
		t.Fatalf("reduced %+v lines %+v", got.Totals, got.Lines)
	}
	if h.inv.status(first) != contracts.ReservationReleased || got.ReservationRef == first ||
		h.inv.status(got.ReservationRef) != contracts.ReservationActive || h.inv.ttl(got.ReservationRef) != 0 {
		t.Fatalf("reservation: first %s, now %q %s ttl %v", h.inv.status(first), got.ReservationRef, h.inv.status(got.ReservationRef), h.inv.ttl(got.ReservationRef))
	}
	// a replay changes nothing
	again, err := red.ReduceImportedOrder(ctx, h.env.Tenant, o.ID, contracts.ReduceImportInput{Total: money.BDT(258000),
		Lines: []contracts.ReduceLine{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}})
	if err != nil || again.Version != got.Version || again.ReservationRef != got.ReservationRef {
		t.Fatalf("replay %+v %v", again.Totals, err)
	}
	// a partial refund on top (no line change): the rest is discount, the stock stays held
	ref, err := red.ReduceImportedOrder(ctx, h.env.Tenant, o.ID, contracts.ReduceImportInput{Total: money.BDT(248000)})
	if err != nil || ref.Totals.Total.Minor != 248000 || ref.Totals.Discount.Minor != 10000 || ref.Totals.Tax.Minor != 12000 ||
		ref.ReservationRef != got.ReservationRef {
		t.Fatalf("total-only reduction %+v %v", ref.Totals, err)
	}
	// dispatched: books credits it instead
	_, err = orders.Transition(ctx, h.env.Tenant, o.ID, contracts.StatusDispatched, "shipped")
	must.NoErr(t, err)
	if _, err := red.ReduceImportedOrder(ctx, h.env.Tenant, o.ID, contracts.ReduceImportInput{Total: money.BDT(1000)}); !apperr.HasCode(err, "order_not_editable") {
		t.Fatalf("dispatched order reduced: %v", err)
	}
}
