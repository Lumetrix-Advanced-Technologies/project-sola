package sales_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// TestMarkDeliveredRecordsTheCourierCollection (BUG-1010): shield delivers an order through contracts.OrderDelivery
// with what the courier collected (the parcel's cod_collected_minor). Sales records that amount as the order's
// cod_collected_minor and in sales.order.delivered, which books posts as the COD collection and
// shield.parcel.settled later credits to the courier receivable. Before, sales always recorded its own due
// (total − paid): a duplicate advance it still counted, or a partial collection, left the courier receivable off
// by the difference. Without an amount the order's own due stays the rule; a platform-collected marketplace order
// records nothing (the channel collects).
func TestMarkDeliveredRecordsTheCourierCollection(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	od := ports.MustGet[contracts.OrderDelivery](h.env.Deps.Ports)
	// a COD order (total 2,570 = 2,500 + 70 delivery) with a 120 advance recorded, handed to the courier
	dispatched := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		o, err := orders.CreateOrder(ctx, h.env.Tenant, contracts.CreateOrderInput{Channel: contracts.ChannelMessenger,
			Customer:        contracts.Customer{Name: "Nusrat Jahan", Phone: phone},
			ShippingAddress: contracts.Address{Line1: "House 12, Road 7", District: "Dhaka"},
			Lines:           []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}, Submit: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "advance:" + uuid.NewString(),
			Kind: contracts.OrderPaymentAdvance, Method: "bkash", Amount: money.BDT(12000), ReceivedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if o, err = orders.Transition(ctx, h.env.Tenant, o.ID, contracts.StatusDispatched, "shield: parcel with steadfast"); err != nil {
			t.Fatal(err)
		}
		if o.Totals.Total.Minor != 257000 || o.Totals.Due.Minor != 245000 {
			t.Fatalf("setup: total %d due %d", o.Totals.Total.Minor, o.Totals.Due.Minor)
		}
		return o
	}
	delivered := func(o contracts.OrderSnapshot, collected *int64) (contracts.OrderSnapshot, any) {
		t.Helper()
		snap, err := od.MarkDelivered(ctx, h.env.Tenant, o.ID, collected, "shield: delivered by steadfast")
		if err != nil {
			t.Fatal(err)
		}
		evs := h.events(t, o.ID.String())
		last := evs[len(evs)-1]
		if snap.Status != contracts.StatusDelivered || last.Type != "sales.order.delivered" {
			t.Fatalf("delivered: %s, last event %s", snap.Status, last.Type)
		}
		return snap, last.Data["cod_collected_minor"]
	}
	cod := func(v int64) *int64 { return &v }

	// a partial collection: the courier collected 2,000 of the 2,450 due; the rest is still owed
	o := dispatched("01711000801")
	snap, ev := delivered(o, cod(200000))
	if ev != float64(200000) || h.get(t, o.ID).CODCollectedMinor != 200000 || snap.Totals.Due.Minor != 45000 {
		t.Fatalf("partial collection: event %v, order %d, due %d", ev, h.get(t, o.ID).CODCollectedMinor, snap.Totals.Due.Minor)
	}
	// delivered again (a replayed courier update): the amount recorded first stays
	if _, err := od.MarkDelivered(ctx, h.env.Tenant, o.ID, cod(245000), "shield: replay"); err != nil || h.get(t, o.ID).CODCollectedMinor != 200000 {
		t.Fatalf("replayed delivery: %v, cod %d", err, h.get(t, o.ID).CODCollectedMinor)
	}

	// the courier collected more than sales' own due (sales still counted a duplicate advance shield holds): the parcel wins
	o = dispatched("01711000802")
	if _, ev := delivered(o, cod(257000)); ev != float64(257000) || h.get(t, o.ID).CODCollectedMinor != 257000 {
		t.Fatalf("parcel COD above sales' due: event %v", ev)
	}
	// never more than the order total
	o = dispatched("01711000803")
	if _, ev := delivered(o, cod(900000)); ev != float64(257000) {
		t.Fatalf("collection above the total: event %v", ev)
	}
	// no amount: sales' own due, as Transition records it
	o = dispatched("01711000804")
	if _, ev := delivered(o, nil); ev != float64(245000) {
		t.Fatalf("no parcel amount: event %v", ev)
	}

	// a platform-collected marketplace order: the channel collects, never the merchant's courier
	res, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-1010",
		contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orders.Transition(ctx, h.env.Tenant, res.Order.ID, contracts.StatusDispatched, "shipped by daraz"); err != nil {
		t.Fatal(err)
	}
	if _, ev := delivered(res.Order, cod(256000)); ev != float64(0) || h.get(t, res.Order.ID).CODCollectedMinor != 0 {
		t.Fatalf("platform-collected order: event %v", ev)
	}
}
