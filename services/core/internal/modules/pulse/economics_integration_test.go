package pulse_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// A delivered COD order: every figure of the net-realised-profit formula, to the paisa.
//
//	revenue ex VAT  120000 − 10000 tax                 = 110000
//	cost of goods   unit cost on the order line        =  40000
//	courier fee     reported by shield on delivery     =   7000
//	COD fee         cod_fee_bps 100 of 120000 collected =   1200
//	packaging       packaging_cost_minor               =   2000
//	net profit                                         =  59800
func TestDeliveredOrderEconomics(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 120000, 10000, 40000)
	h.place(o)
	h.deliver(o, 7000)
	e := h.econ(o)
	want := econ{Status: "delivered", Stage: 4, RevenueExVATMinor: 110000, COGSMinor: 40000, ForwardShippingMinor: 7000, CODFeeMinor: 1200,
		PackagingMinor: 2000, NetProfitMinor: 59800, COGSSource: "order_lines", ShippingSource: "delivered"}
	e.Attribution = nil
	if e != want {
		t.Fatalf("economics\n got %+v\nwant %+v", e, want)
	}
}

// A refused parcel earns nothing but still costs the courier both ways, the packaging and (later) the ad spend.
func TestRefusedOrderCostsRTO(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 120000, 10000, 40000)
	h.place(o)
	h.refuse(o, 7000, 3500)
	e := h.econ(o)
	if e.Status != "refused" || e.RevenueExVATMinor != 0 || e.COGSMinor != 0 || e.ForwardShippingMinor != 7000 || e.ReturnShippingMinor != 3500 ||
		e.CODFeeMinor != 0 || e.PackagingMinor != 2000 || e.NetProfitMinor != -12500 {
		t.Fatalf("refused economics: %+v", e)
	}
}

// Without courier facts the cost model estimates: zone-based forward fee, return = ratio of forward, and says so.
func TestEstimatedShippingWhenCourierSilent(t *testing.T) {
	h := newHarness(t)
	inside := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(inside)
	h.deliver(inside, 0)
	outside := newOrder(h.at(5, 30), 100000, 0, 30000)
	outside.Zone = "outside_dhaka"
	h.place(outside)
	h.refuse(outside, 0, 0)
	if e := h.econ(inside); e.ForwardShippingMinor != 6000 || e.ShippingSource != "estimate" {
		t.Fatalf("inside Dhaka estimate: %+v", e)
	}
	// outside Dhaka: 11000 forward, return 50 % of it
	if e := h.econ(outside); e.ForwardShippingMinor != 11000 || e.ReturnShippingMinor != 5500 || e.ShippingSource != "estimate" {
		t.Fatalf("outside Dhaka estimate: %+v", e)
	}
}

// Prepaid money carries a wallet fee and shrinks the COD the courier collects (and its fee).
func TestPrepaidOrderGatewayFee(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	o.Paid = 100000 // fully prepaid by bKash
	h.place(o)
	h.deliver(o, 6000)
	h.econ(o)
	e := h.econ(o)
	// gateway_fee_bps 150 of 100000 = 1500; nothing collected on delivery → no COD fee
	if e.GatewayFeeMinor != 1500 || e.CODFeeMinor != 0 {
		t.Fatalf("prepaid fees: %+v", e)
	}
	if want := int64(100000 - 30000 - 6000 - 1500 - 2000); e.NetProfitMinor != want {
		t.Fatalf("net profit %d, want %d", e.NetProfitMinor, want)
	}
}

// shield's advance fee counts as prepaid money even when sales' paid_minor has not caught up; a refund removes it.
func TestAdvanceFeeEvents(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	adv := uuid.New()
	h.emit("shield.advance_fee.paid", o.ID.String(), map[string]any{"advance_fee_id": adv, "order_id": o.ID, "amount_minor": 20000, "currency": "BDT"}, h.at(5, 10))
	h.deliver(o, 6000)
	// 150 bps of the 20000 advance = 300; COD collected was total − paid(0) = 100000 per sales → 1000
	if e := h.econ(o); e.GatewayFeeMinor != 300 {
		t.Fatalf("advance gateway fee: %+v", e)
	}
	h.emit("shield.advance_fee.refunded", o.ID.String(), map[string]any{"advance_fee_id": adv, "order_id": o.ID, "amount_minor": 20000}, h.at(4, 0))
	if e := h.econ(o); e.GatewayFeeMinor != 0 {
		t.Fatalf("refunded advance must not carry a gateway fee: %+v", e)
	}
	// replaying the same payment is idempotent (keyed by advance_fee_id)
	h.emit("shield.advance_fee.paid", o.ID.String(), map[string]any{"advance_fee_id": adv, "order_id": o.ID, "amount_minor": 20000}, h.at(5, 10))
	if e := h.econ(o); e.GatewayFeeMinor != 0 {
		t.Fatalf("replayed payment after refund: %+v", e)
	}
}

// Partial refunds of one advance add up: shield.advance_fee.refunded carries this refund (amount_minor) and everything
// refunded so far (refunded_total_minor). Keeping the last amount_minor made a second partial refund (payments, or one
// the merchant recorded after refunding outside Owletly, BUG-1021) replace the first, so the order kept a prepaid
// advance (and its gateway fee) that had gone back to the customer. Events arriving out of order never lower it.
func TestPartialAdvanceRefundsAddUp(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	adv := uuid.New()
	h.emit("shield.advance_fee.paid", o.ID.String(), map[string]any{"advance_fee_id": adv, "order_id": o.ID, "amount_minor": 20000, "currency": "BDT"}, h.at(5, 10))
	h.deliver(o, 6000)
	refunded := func(amount, total int64, at time.Time) {
		h.emit("shield.advance_fee.refunded", o.ID.String(), map[string]any{"advance_fee_id": adv, "order_id": o.ID, "amount_minor": amount,
			"refunded_total_minor": total, "recorded_outside": true}, at)
	}
	refunded(5000, 5000, h.at(4, 0))
	if e := h.econ(o); e.GatewayFeeMinor != 225 { // 150 bps of the 15000 still held
		t.Fatalf("after the first partial refund: %+v", e)
	}
	refunded(15000, 20000, h.at(3, 0))
	if e := h.econ(o); e.GatewayFeeMinor != 0 {
		t.Fatalf("refunded in full in two parts: %+v", e)
	}
	// the first refund redelivered late changes nothing
	refunded(5000, 5000, h.at(4, 0))
	if e := h.econ(o); e.GatewayFeeMinor != 0 {
		t.Fatalf("a late earlier refund lowered the total: %+v", e)
	}
}

// A settlement is the courier's final invoice: it replaces estimates and earlier reports and sets the COD fee.
func TestSettlementWins(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 7000)
	h.emit("shield.parcel.settled", o.ID.String(), map[string]any{"order_id": o.ID, "courier": "steadfast", "delivery_fee_minor": 6500, "cod_fee_minor": 900,
		"cod_amount_minor": 100000, "currency": "BDT"}, h.at(2, 0))
	e := h.econ(o)
	if e.ForwardShippingMinor != 6500 || e.CODFeeMinor != 900 || e.ShippingSource != "settled" {
		t.Fatalf("settled figures: %+v", e)
	}
	// a late "delivered" report (weaker source) must not undo the settlement
	h.emit("shield.parcel.delivered", o.ID.String(), map[string]any{"order_id": o.ID, "delivery_fee_minor": 7000, "cod_collected_minor": 100000}, h.at(4, 0))
	if e := h.econ(o); e.ForwardShippingMinor != 6500 || e.ShippingSource != "settled" {
		t.Fatalf("late weaker report overwrote the settlement: %+v", e)
	}
}

// Cost of goods: the stock ledger beats the order snapshot; a return move reverses it.
func TestCOGSFromStockMoves(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	if e := h.econ(o); e.COGSMinor != 30000 || e.COGSSource != "order_lines" {
		t.Fatalf("snapshot cost: %+v", e)
	}
	op := uuid.New()
	h.emit("stock.move.completed", op.String(), map[string]any{"operation_id": op, "move_id": op, "kind": "outgoing", "ref": "order:" + o.ID.String(),
		"order_id": o.ID, "total_cost_minor": 32500, "currency": "BDT", "done_at": h.at(5, 200)}, h.at(5, 200))
	if e := h.econ(o); e.COGSMinor != 32500 || e.COGSSource != "stock" {
		t.Fatalf("stock cost: %+v", e)
	}
	// duplicate delivery of the same operation changes nothing
	h.emit("stock.move.completed", op.String(), map[string]any{"operation_id": op, "kind": "outgoing", "order_id": o.ID, "total_cost_minor": 32500}, h.at(5, 200))
	if e := h.econ(o); e.COGSMinor != 32500 {
		t.Fatalf("duplicate stock move double counted: %+v", e)
	}
	ret := uuid.New()
	h.emit("stock.move.completed", ret.String(), map[string]any{"operation_id": ret, "kind": "return", "ref": "order:" + o.ID.String() + ":return",
		"total_cost_minor": 10000}, h.at(3, 0))
	if e := h.econ(o); e.COGSMinor != 22500 {
		t.Fatalf("return move must reverse cost: %+v", e)
	}
	// receipts and adjustments carry no order cost
	rc := uuid.New()
	h.emit("stock.move.completed", rc.String(), map[string]any{"operation_id": rc, "kind": "receipt", "order_id": o.ID, "total_cost_minor": 99999}, h.at(3, 0))
	if e := h.econ(o); e.COGSMinor != 22500 {
		t.Fatalf("receipt leaked into order cost: %+v", e)
	}
}

// Events are at-least-once and unordered: any order, any number of times, same result.
func TestEventsCommuteAndRepeat(t *testing.T) {
	build := func(h *harness, o *order, shuffle bool) {
		h.status(o, "created", o.CreatedAt, nil)
		conf := o.CreatedAt.Add(2 * time.Minute)
		o.ConfirmedAt = &conf
		disp, del := conf.Add(3*time.Hour), conf.Add(27*time.Hour)
		steps := []func(){
			func() { h.status(o, "pending_verification", conf, nil) },
			func() { h.status(o, "ready_for_dispatch", conf.Add(time.Hour), nil) },
			func() { h.status(o, "dispatched", disp, map[string]any{"dispatched_at": disp}) },
			func() {
				h.emit("shield.parcel.delivered", o.ID.String(), map[string]any{"order_id": o.ID, "delivery_fee_minor": 7000, "cod_collected_minor": o.Total}, del)
			},
			func() {
				h.status(o, "delivered", del, map[string]any{"delivered_at": del, "cod_collected_minor": o.Total})
			},
		}
		if shuffle { // cost fact first, outcome before dispatch, a duplicate in the middle
			steps = []func(){steps[3], steps[4], steps[2], steps[2], steps[1], steps[0]}
		}
		for _, s := range steps {
			s()
		}
	}
	// the order version rises with every status call in the helper, so shuffled delivery uses explicit versions
	a, b := newHarness(t), newHarness(t)
	oa := newOrder(a.at(6, 0), 120000, 10000, 40000)
	ob := newOrder(b.at(6, 0), 120000, 10000, 40000)
	build(a, oa, false)
	// shuffled: pin versions to the in-order run (created 1 … delivered 5) so staleness rules see real versions
	ob.Version = 0
	conf := ob.CreatedAt.Add(2 * time.Minute)
	ob.ConfirmedAt = &conf
	disp, del := conf.Add(3*time.Hour), conf.Add(27*time.Hour)
	send := func(status string, version int, at time.Time, extra map[string]any) {
		ob.Version = version - 1
		b.status(ob, status, at, extra)
	}
	b.emit("shield.parcel.delivered", ob.ID.String(), map[string]any{"order_id": ob.ID, "delivery_fee_minor": 7000, "cod_collected_minor": ob.Total}, del)
	send("delivered", 5, del, map[string]any{"delivered_at": del, "cod_collected_minor": ob.Total})
	send("dispatched", 4, disp, map[string]any{"dispatched_at": disp})
	send("dispatched", 4, disp, map[string]any{"dispatched_at": disp}) // duplicate
	send("ready_for_dispatch", 3, conf.Add(time.Hour), nil)
	send("pending_verification", 2, conf, nil)
	send("created", 1, ob.CreatedAt, nil)
	ea, eb := a.econ(oa), b.econ(ob)
	if ea != eb {
		t.Fatalf("shuffled delivery changed the outcome\n in order %+v\n shuffled %+v", ea, eb)
	}
	if ea.NetProfitMinor != 59800 {
		t.Fatalf("net profit %d, want 59800", ea.NetProfitMinor)
	}
	// KPI days agree too (placed day, dispatched day, delivered day are distinct facts)
	oa1, ob1 := a.overview(a.day(10), a.day(0)), b.overview(b.day(10), b.day(0))
	if oa1.Totals.Profit.NetProfitMinor != ob1.Totals.Profit.NetProfitMinor || oa1.Totals.Orders != 1 || ob1.Totals.Orders != 1 {
		t.Fatalf("overview differs: %+v vs %+v", oa1.Totals, ob1.Totals)
	}
}

// A stale event (lower order version) never overwrites newer amounts or status.
func TestStaleEventIgnored(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 120000, 10000, 40000)
	h.place(o)
	h.deliver(o, 7000)
	stale := *o
	stale.Total, stale.Version = 999, 1 // an old amendment replayed after delivery
	h.status(&stale, "amended", h.at(5, 5), map[string]any{"order_version": 1})
	e := h.econ(o)
	if e.Status != "delivered" || e.RevenueExVATMinor != 110000 {
		t.Fatalf("stale event changed the order: %+v", e)
	}
}

// Cost facts that arrive before the order itself are applied when it shows up.
func TestCostFactsBeforeOrder(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.emit("shield.parcel.booked", o.ID.String(), map[string]any{"order_id": o.ID, "courier": "pathao", "delivery_fee_minor": 8000}, h.at(5, 60))
	h.place(o)
	h.deliver(o, 0) // delivered without a fee: the booked 8000 stays the best figure
	if e := h.econ(o); e.ForwardShippingMinor != 8000 || e.ShippingSource != "booked" {
		t.Fatalf("early courier fact lost: %+v", e)
	}
}

// Unknown orders are 404, not empty economics.
func TestUnknownOrderEconomics404(t *testing.T) {
	h := newHarness(t)
	if rec := h.get("/orders/" + uuid.NewString() + "/economics"); rec.Code != 404 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
