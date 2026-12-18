package stock_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// TestReserveConcurrencyLastUnits is the Facebook Live scenario: 50 viewers comment "A12" at the same moment for
// the last 10 units. Exactly 10 reservations succeed, the rest get insufficient_stock, and quants stay exact.
func TestReserveConcurrencyLastUnits(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "LIVE-1", 1200, map[string]any{"codes": []string{"A12"}})
	h.receive(t, p.ID, 10, 60000, nil)
	inv := h.inventory(t)

	const viewers = 50
	var ok, short, other atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, viewers)
	for i := 0; i < viewers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: fmt.Sprintf("live:s1:c%d", i),
				Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}, TTL: 10 * time.Minute})
			switch {
			case err == nil:
				ok.Add(1)
			case apperr.HasCode(err, "insufficient_stock"):
				short.Add(1)
			default:
				other.Add(1)
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected error: %v", err)
	}
	if ok.Load() != 10 || short.Load() != viewers-10 || other.Load() != 0 {
		t.Fatalf("ok=%d short=%d other=%d, want 10/%d/0", ok.Load(), short.Load(), other.Load(), viewers-10)
	}
	on, res := h.quantTotals(t, p.ID)
	if on != q(10) || res != q(10) {
		t.Fatalf("quants on=%s reserved=%s, want 10/10", on, res)
	}
	if a := h.available(t, p.ID, nil); a != 0 {
		t.Fatalf("available = %s", a)
	}
	if n := len(h.outbox(t, stock.EvtReservationCreated)); n != 10 {
		t.Fatalf("%d reservation.created events, want 10", n)
	}
}

// TestReserveConcurrentMultiLineNoDeadlock: opposite line orders across goroutines must not deadlock
// (quants are locked in a deterministic order) and stay all-or-nothing.
func TestReserveConcurrentMultiLineNoDeadlock(t *testing.T) {
	h := newHarness(t)
	a := h.product(t, "ML-A", 500, nil)
	b := h.product(t, "ML-B", 500, nil)
	h.receive(t, a.ID, 15, 100, nil)
	h.receive(t, b.ID, 15, 100, nil)
	inv := h.inventory(t)
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lines := []contracts.ReserveLine{{ProductID: a.ID, Qty: q(1)}, {ProductID: b.ID, Qty: q(1)}}
			if i%2 == 1 {
				lines[0], lines[1] = lines[1], lines[0]
			}
			_, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: fmt.Sprintf("order:%d", i), Lines: lines})
			if err == nil {
				ok.Add(1)
			} else if !apperr.HasCode(err, "insufficient_stock") {
				t.Errorf("reserve %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 15 {
		t.Fatalf("%d succeeded, want 15", ok.Load())
	}
	for _, id := range []uuid.UUID{a.ID, b.ID} {
		if _, res := h.quantTotals(t, id); res != q(15) {
			t.Fatalf("reserved = %s", res)
		}
	}
}

func TestReserveIdempotentAllOrNothingAndLifecycle(t *testing.T) {
	h := newHarness(t)
	shirt := h.product(t, "RS-1", 650, nil)
	cap := h.product(t, "RS-2", 300, nil)
	h.receive(t, shirt.ID, 5, 30000, nil)
	h.receive(t, cap.ID, 1, 10000, nil)
	inv := h.inventory(t)
	tid := h.env.Tenant

	// all-or-nothing: the cap line cannot be met → nothing is held
	_, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:x", Lines: []contracts.ReserveLine{
		{ProductID: shirt.ID, Qty: q(2)}, {ProductID: cap.ID, Qty: q(2)}}})
	if !apperr.HasCode(err, "insufficient_stock") {
		t.Fatalf("err = %v", err)
	}
	if _, res := h.quantTotals(t, shirt.ID); res != 0 {
		t.Fatal("partial reservation leaked")
	}
	if _, err := inv.GetReservation(ctx, tid, "order:x"); !apperr.IsNotFound(err) {
		t.Fatalf("failed reserve left a reservation: %v", err)
	}

	// success + idempotent replay by ref
	r1, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:1", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:1", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(2)}}})
	if err != nil || r2.ID != r1.ID {
		t.Fatalf("replay = %v %v", r2.ID, err)
	}
	if a := h.available(t, shirt.ID, nil); a != q(3) {
		t.Fatalf("available after replay = %s", a)
	}
	if r1.Lines[0].WarehouseID != h.main.ID || r1.ExpiresAt != nil || r1.Status != contracts.ReservationActive {
		t.Fatalf("reservation = %+v", r1)
	}

	// template products need a variant
	tmpl := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "TMP-1", "name": "Tee",
		"list_price_minor": 65000, "variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}}, 201)
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:t", Lines: []contracts.ReserveLine{{ProductID: tmpl.ID, Qty: q(1)}}}); !apperr.HasCode(err, "variant_required") {
		t.Fatalf("template reserve: %v", err)
	}

	// commit → outgoing moves internal → customer, quants decremented, idempotent
	if err := inv.Commit(ctx, tid, "order:1"); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, tid, "order:1"); err != nil {
		t.Fatalf("second commit: %v", err)
	}
	on, res := h.quantTotals(t, shirt.ID)
	if on != q(3) || res != 0 {
		t.Fatalf("after commit on=%s res=%s", on, res)
	}
	got, _ := inv.GetReservation(ctx, tid, "order:1")
	if got.Status != contracts.ReservationCommitted {
		t.Fatalf("status = %s", got.Status)
	}
	moves := call[pageOf[stock.Move]](t, h, "GET", "/v1/stock/moves?product_id="+shirt.ID.String()+"&kind=outgoing", h.owner, nil, 200)
	if len(moves.Data) != 1 || moves.Data[0].Qty != q(2) || moves.Data[0].State != stock.StateDone || moves.Data[0].UnitCostMinor != 30000 {
		t.Fatalf("outgoing moves = %+v", moves.Data)
	}
	mc := h.outbox(t, stock.EvtMoveCompleted)
	last := mc[len(mc)-1]
	if last["kind"] != "outgoing" || last["ref"] != "order:1" || last["total_cost_minor"].(float64) != 60000 {
		t.Fatalf("move.completed = %v", last)
	}
	if n := len(h.outbox(t, stock.EvtReservationCommit)); n != 1 {
		t.Fatalf("%d committed events", n)
	}
	// committed refs cannot be released or re-reserved
	if err := inv.Release(ctx, tid, "order:1"); !apperr.HasCode(err, "reservation_not_active") {
		t.Fatalf("release committed: %v", err)
	}
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:1", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(1)}}}); !apperr.HasCode(err, "reservation_not_active") {
		t.Fatalf("re-reserve committed: %v", err)
	}

	// release is idempotent and frees stock; unknown refs are 404
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:2", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(3)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Release(ctx, tid, "order:2"); err != nil {
		t.Fatal(err)
	}
	if err := inv.Release(ctx, tid, "order:2"); err != nil {
		t.Fatalf("second release: %v", err)
	}
	if a := h.available(t, shirt.ID, nil); a != q(3) {
		t.Fatalf("available after release = %s", a)
	}
	if err := inv.Release(ctx, tid, "order:nope"); !apperr.IsNotFound(err) {
		t.Fatalf("unknown release: %v", err)
	}
	// a released ref can be reserved again (revived)
	again, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:2", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(1)}}})
	if err != nil || again.Status != contracts.ReservationActive {
		t.Fatalf("revive: %+v %v", again, err)
	}

	// services hold nothing; consumables are recorded but never enforced
	svc := h.product(t, "SVC-1", 100, map[string]any{"type": "service"})
	cons := h.product(t, "CON-1", 50, map[string]any{"type": "consumable"})
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:3", Lines: []contracts.ReserveLine{
		{ProductID: svc.ID, Qty: q(1)}, {ProductID: cons.ID, Qty: q(99)}}}); err != nil {
		t.Fatalf("service/consumable reserve: %v", err)
	}
}

func TestReservationTTLExpiry(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "TTL-1", 900, nil)
	h.receive(t, p.ID, 3, 100, nil)
	inv := h.inventory(t)
	// default TTL (setting 30 min) via ReserveDefaultTTL
	r, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "live:s9:c1", TTL: contracts.ReserveDefaultTTL,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	if r.ExpiresAt == nil || !r.ExpiresAt.Equal(h.env.Clock.Now().Add(30*time.Minute)) {
		t.Fatalf("expires_at = %v", r.ExpiresAt)
	}
	h.env.Clock.Advance(29 * time.Minute)
	h.env.RunJobs(t, stock.JobExpireReservation)
	if got, _ := inv.GetReservation(ctx, h.env.Tenant, r.Ref); got.Status != contracts.ReservationActive {
		t.Fatal("expired early")
	}
	h.env.Clock.Advance(2 * time.Minute)
	h.env.RunJobs(t, stock.JobExpireReservation)
	got, _ := inv.GetReservation(ctx, h.env.Tenant, r.Ref)
	if got.Status != contracts.ReservationExpired {
		t.Fatalf("status = %s", got.Status)
	}
	if a := h.available(t, p.ID, nil); a != q(3) {
		t.Fatalf("available = %s", a)
	}
	ev := h.outbox(t, stock.EvtReservationExpired)
	if len(ev) != 1 || ev[0]["ref"] != r.Ref {
		t.Fatalf("expired events = %v", ev)
	}
	// commit after expiry is refused
	if err := inv.Commit(ctx, h.env.Tenant, r.Ref); !apperr.HasCode(err, "reservation_expired") || !apperr.IsConflict(err) {
		t.Fatalf("commit expired: %v", err)
	}

	// the ops action sweeps overdue reservations too (fallback when the per-reservation job is lost)
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "live:s9:c2", TTL: time.Minute,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(5 * time.Minute)
	out := h.action(t, h.env.Tenant, stock.ActionExpireReservations, map[string]any{"limit": 10}, false)
	if string(out) != `{"expired":1}` {
		t.Fatalf("action = %s", out)
	}
}

func TestOperationsTransferAdjustWriteOffAndNegativeStock(t *testing.T) {
	h := newHarness(t)
	ctg := call[stock.WarehouseDetail](t, h, "POST", "/v1/stock/warehouses", h.owner, map[string]any{"code": "CTG", "name": "Chattogram",
		"address": map[string]any{"line1": "Agrabad", "district": "Chattogram"}}, 201)
	if len(ctg.Locations) != 1 || ctg.Locations[0].Code != "CTG/STOCK" || !ctg.Locations[0].IsPrimary {
		t.Fatalf("locations = %+v", ctg.Locations)
	}
	p := h.product(t, "OP-1", 1000, nil)
	h.receive(t, p.ID, 10, 50000, nil)

	// transfer MAIN → CTG
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "transfer", "ref": "T-1",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 4, "from_warehouse_id": h.main.ID, "to_warehouse_id": ctg.ID}}}, 201)
	if a := h.available(t, p.ID, &ctg.ID); a != q(4) {
		t.Fatalf("CTG = %s", a)
	}
	if a := h.available(t, p.ID, nil); a != q(10) {
		t.Fatalf("total = %s", a)
	}
	// adjustment by count (MAIN 6 → 5) and write-off at CTG
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "adjustment",
		"lines": []map[string]any{{"product_id": p.ID, "counted_qty": 5, "warehouse_id": h.main.ID}}}, 201)
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "write_off",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "warehouse_id": ctg.ID}}}, 201)
	if a, b := h.available(t, p.ID, &h.main.ID), h.available(t, p.ID, &ctg.ID); a != q(5) || b != q(3) {
		t.Fatalf("MAIN=%s CTG=%s", a, b)
	}
	// moving more than on hand is refused (allow_negative_stock false) and changes nothing
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "transfer",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 50, "from_warehouse_id": h.main.ID, "to_warehouse_id": ctg.ID}}}, 422, "insufficient_stock")
	// reserved stock cannot be moved away either
	if _, err := h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:hold",
		Lines: []contracts.ReserveLine{{ProductID: p.ID, WarehouseID: &h.main.ID, Qty: q(4)}}}); err != nil {
		t.Fatal(err)
	}
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "write_off",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 2, "warehouse_id": h.main.ID}}}, 422, "insufficient_stock")
	// with allow_negative_stock the same write-off goes through
	h.setSettings(t, map[string]any{"allow_negative_stock": true})
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "write_off",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 7, "warehouse_id": h.main.ID}}}, 201)
	if a := h.available(t, p.ID, &h.main.ID); a != q(-6) {
		t.Fatalf("negative available = %s", a)
	}
	// event kinds for books
	kinds := map[string]int{}
	for _, e := range h.outbox(t, stock.EvtMoveCompleted) {
		kinds[e["kind"].(string)]++
	}
	if kinds["receipt"] != 1 || kinds["transfer"] != 1 || kinds["adjustment"] != 1 || kinds["write_off"] != 2 {
		t.Fatalf("move kinds = %v", kinds)
	}
	// RBAC: viewers read, cannot move; warehouse role can
	problem(t, h, "POST", "/v1/stock/moves", h.env.Token(t, "viewer"), map[string]any{"kind": "receipt"}, 403, "")
	call[pageOf[stock.Quant]](t, h, "GET", "/v1/stock/quants?product_id="+p.ID.String(), h.env.Token(t, "viewer"), nil, 200)
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.env.Token(t, "warehouse"), map[string]any{"kind": "receipt",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 20, "warehouse_id": h.main.ID}}}, 201)
}

func TestRecomputeQuantsReportsAndRepairsDrift(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "RQ-1", 100, nil)
	h.receive(t, p.ID, 8, 100, nil)
	if _, err := h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:rq",
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(3)}}}); err != nil {
		t.Fatal(err)
	}
	// corrupt the quant behind the module's back
	h.exec(t, `UPDATE stock.quants SET qty = 100, reserved_qty = 0 WHERE product_id = $1`, p.ID)
	// Dangerous action: refused without confirmation
	if _, err := h.env.Deps.Platform.Registry.Invoke(ctx, actionCall(h, stock.ActionRecomputeQuants, `{"dry_run":true}`, false), nil); !apperr.HasCode(err, "confirmation_required") {
		t.Fatalf("unconfirmed dangerous action: %v", err)
	}
	var dry stock.RecomputeResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRecomputeQuants, map[string]any{"dry_run": true}, true), &dry)
	if len(dry.Drift) != 1 || dry.Fixed != 0 {
		t.Fatalf("dry run = %+v", dry)
	}
	if on, _ := h.quantTotals(t, p.ID); on != q(100) {
		t.Fatal("dry run wrote")
	}
	var fix stock.RecomputeResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRecomputeQuants, map[string]any{}, true), &fix)
	on, res := h.quantTotals(t, p.ID)
	if on != q(8) || res != q(3) || fix.Fixed != 1 {
		t.Fatalf("after recompute on=%s res=%s result=%+v", on, res, fix)
	}
	var again stock.RecomputeResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRecomputeQuants, map[string]any{"dry_run": true}, true), &again)
	if len(again.Drift) != 0 {
		t.Fatalf("drift after repair: %+v", again)
	}
}

func TestOrderEventsReleaseAndReturn(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "OE-1", 2450, nil)
	h.receive(t, p.ID, 5, 135000, nil)
	inv := h.inventory(t)
	order1, order2 := uuid.New(), uuid.New()
	for _, o := range []uuid.UUID{order1, order2} {
		if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:" + o.String(),
			Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}}); err != nil {
			t.Fatal(err)
		}
	}
	// cancelled before dispatch → released (twice: idempotent)
	ref1 := "order:" + order1.String()
	for i := 0; i < 2; i++ {
		h.publish(t, "sales.order.cancelled", map[string]any{"order_id": order1, "reservation_ref": ref1, "reason": "customer cancelled"})
	}
	if r, _ := inv.GetReservation(ctx, h.env.Tenant, ref1); r.Status != contracts.ReservationReleased {
		t.Fatalf("cancelled order reservation = %s", r.Status)
	}
	// dispatched then refused → goods return to stock once
	ref2 := "order:" + order2.String()
	if err := inv.Commit(ctx, h.env.Tenant, ref2); err != nil {
		t.Fatal(err)
	}
	if on, _ := h.quantTotals(t, p.ID); on != q(3) {
		t.Fatalf("after dispatch on=%s", on)
	}
	for i := 0; i < 2; i++ {
		h.publish(t, "sales.order.refused", map[string]any{"order_id": order2, "reservation_ref": ref2, "refusal_reason": "not at home"})
	}
	if on, _ := h.quantTotals(t, p.ID); on != q(5) {
		t.Fatalf("after refusal on=%s, want 5 (returned once)", on)
	}
	var ret map[string]any
	for _, e := range h.outbox(t, stock.EvtMoveCompleted) {
		if e["kind"] == "return" {
			ret = e
		}
	}
	if ret == nil || ret["order_id"] != order2.String() || ret["total_cost_minor"].(float64) != 270000 {
		t.Fatalf("return event = %v", ret)
	}
	// unknown refs are ignored (not dead-lettered)
	h.publish(t, "sales.order.cancelled", map[string]any{"order_id": uuid.New(), "reservation_ref": "order:unknown"})
}

func TestTenantIsolation(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "ISO-1", 100, map[string]any{"codes": []string{"Z9"}})
	h.receive(t, p.ID, 4, 100, nil)
	tok := h.env.TokenFor(t, newTenant(t, h), uuid.New(), "owner")
	if got := call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products", tok, nil, 200); len(got.Data) != 0 {
		t.Fatal("tenant leak: products")
	}
	problem(t, h, "GET", "/v1/stock/products/"+p.ID.String(), tok, nil, 404, "")
	problem(t, h, "GET", "/v1/stock/lookup?code=Z9", tok, nil, 404, "")
	// the same SKU and code are free in the other tenant
	call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", tok, map[string]any{"sku": "ISO-1", "name": "x", "list_price_minor": 1,
		"codes": []string{"Z9"}}, 201)
	if a := h.available(t, p.ID, nil); a != q(4) {
		t.Fatalf("available = %s", a)
	}
}

func TestDefaultTTLAndLotsFlag(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, map[string]any{"reservation_ttl_minutes": 0})
	p := h.product(t, "LOT-1", 100, map[string]any{"tracking": "lot"})
	r, err := h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "x", TTL: contracts.ReserveDefaultTTL,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}})
	if !apperr.HasCode(err, "insufficient_stock") {
		t.Fatalf("no stock yet: %+v %v", r, err)
	}
	// lot codes need the flag
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 2, "warehouse_id": h.main.ID, "lot_code": "L-2026-11"}}}, 403, "feature_disabled")
	h.setFlag(t, stock.FlagLotsSerials, true)
	// with the flag on, a lot-tracked product needs a lot code
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 2, "warehouse_id": h.main.ID}}}, 400, "")
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 2, "warehouse_id": h.main.ID, "lot_code": "L-2026-11"}}}, 201)
	lots := call[pageOf[stock.Lot]](t, h, "GET", "/v1/stock/lots?product_id="+p.ID.String(), h.owner, nil, 200)
	if len(lots.Data) != 1 || lots.Data[0].Code != "L-2026-11" {
		t.Fatalf("lots = %+v", lots.Data)
	}
	r, err = h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "y", TTL: contracts.ReserveDefaultTTL,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}})
	if err != nil || r.ExpiresAt != nil {
		t.Fatalf("ttl setting 0 = no expiry: %+v %v", r, err)
	}
	res := call[pageOf[stock.Reservation]](t, h, "GET", "/v1/stock/reservations?ref=y", h.owner, nil, 200)
	if len(res.Data) != 1 || res.Data[0].Lines[0].LotID == nil {
		t.Fatalf("reservation lines carry the lot: %+v", res.Data)
	}
}

// BUG-0561: live expires a lock's reservation when the lock's time is up, and stock's own TTL job is due at the same
// moment. Live used Release, which always records "released", so the reservation ended released or expired depending
// on which job ran first. The port's ExpireReservation ends it as stock's TTL expiry does (state expired, reason
// ttl_elapsed, stock.reservation.expired) without waiting for stock's clock.
func TestExpireReservationEndsAsExpired(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "EXP-561", 900, nil)
	h.receive(t, p.ID, 3, 100, nil)
	inv := h.inventory(t)
	x, ok := inv.(contracts.ReservationExpirer)
	if !ok {
		t.Fatal("stock's Inventory port does not implement contracts.ReservationExpirer")
	}
	tid := h.env.Tenant
	r, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "live:s561:c1", TTL: 10 * time.Minute,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	if a := h.available(t, p.ID, nil); a != q(1) {
		t.Fatalf("available while held = %s", a)
	}
	if err := x.ExpireReservation(ctx, tid, r.Ref); err != nil {
		t.Fatal(err)
	}
	got := call[stock.Reservation](t, h, "GET", "/v1/stock/reservations/"+r.ID.String(), h.owner, nil, 200)
	if got.State != contracts.ReservationExpired || got.ReleaseReason != "ttl_elapsed" {
		t.Fatalf("reservation = %s / %q, want expired / ttl_elapsed", got.State, got.ReleaseReason)
	}
	if a := h.available(t, p.ID, nil); a != q(3) {
		t.Fatalf("available after expiry = %s", a)
	}
	if _, res := h.quantTotals(t, p.ID); res != 0 {
		t.Fatalf("reserved after expiry = %s", res)
	}
	if ev := h.outbox(t, stock.EvtReservationExpired); len(ev) != 1 || ev[0]["ref"] != r.Ref || ev[0]["reason"] != "ttl_elapsed" {
		t.Fatalf("reservation.expired events = %v", ev)
	}
	if n := len(h.outbox(t, stock.EvtReservationRelease)); n != 0 {
		t.Fatalf("an expiry announced as a release (%d events)", n)
	}

	// idempotent: again, and stock's own TTL job afterwards, change nothing and publish nothing
	if err := x.ExpireReservation(ctx, tid, r.Ref); err != nil {
		t.Fatalf("second expiry: %v", err)
	}
	h.env.Clock.Advance(11 * time.Minute)
	h.env.RunJobs(t, stock.JobExpireReservation)
	if n := len(h.outbox(t, stock.EvtReservationExpired)); n != 1 {
		t.Fatalf("%d reservation.expired events, want 1", n)
	}
	// a released reservation stays released
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "live:s561:c2", TTL: 10 * time.Minute,
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Release(ctx, tid, "live:s561:c2"); err != nil {
		t.Fatal(err)
	}
	if err := x.ExpireReservation(ctx, tid, "live:s561:c2"); err != nil {
		t.Fatalf("expire a released reservation: %v", err)
	}
	if got, _ := inv.GetReservation(ctx, tid, "live:s561:c2"); got.Status != contracts.ReservationReleased {
		t.Fatalf("released reservation became %s", got.Status)
	}
	// committed → 409 reservation_not_active; unknown → 404
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:561", Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, tid, "order:561"); err != nil {
		t.Fatal(err)
	}
	if err := x.ExpireReservation(ctx, tid, "order:561"); !apperr.HasCode(err, "reservation_not_active") || !apperr.IsConflict(err) {
		t.Fatalf("expire a committed reservation: %v", err)
	}
	if err := x.ExpireReservation(ctx, tid, "live:nope"); !apperr.IsNotFound(err) {
		t.Fatalf("expire an unknown reservation: %v", err)
	}
}

// D-064 (platform, 2026-12-01): a killed stock refuses mutating Inventory port
// calls with 503 module_killed (sales, live call them in-process); reads keep
// working, and the release of the switch restores writes.
func TestKilledStockRefusesInventoryMutations(t *testing.T) {
	h := newHarness(t)
	shirt := h.product(t, "KS-1", 650, nil)
	h.receive(t, shirt.ID, 5, 30000, nil)
	inv := h.inventory(t)
	tid := h.env.Tenant
	if _, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:k1", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	ten := h.env.Deps.Platform.Tenancy
	if _, err := ten.Kill(ctx, stock.ModuleID, &tid, "runaway reservations", "test"); err != nil {
		t.Fatal(err)
	}
	_, err := inv.Reserve(ctx, tid, contracts.ReserveRequest{Ref: "order:k2", Lines: []contracts.ReserveLine{{ProductID: shirt.ID, Qty: q(1)}}})
	if !apperr.HasCode(err, "module_killed") {
		t.Fatalf("reserve while killed: %v", err)
	}
	if err := inv.Release(ctx, tid, "order:k1"); !apperr.HasCode(err, "module_killed") {
		t.Fatalf("release while killed: %v", err)
	}
	if err := inv.(contracts.ReservationExpirer).ExpireReservation(ctx, tid, "order:k1"); !apperr.HasCode(err, "module_killed") {
		t.Fatalf("expire while killed: %v", err)
	}
	if err := inv.Commit(ctx, tid, "order:k1"); !apperr.HasCode(err, "module_killed") {
		t.Fatalf("commit while killed: %v", err)
	}
	if a, err := inv.Available(ctx, tid, shirt.ID, nil); err != nil || a != q(4) {
		t.Fatalf("available while killed = %s %v", a, err)
	}
	if _, err := inv.GetReservation(ctx, tid, "order:k1"); err != nil {
		t.Fatalf("read while killed: %v", err)
	}
	if _, err := ten.Revive(ctx, stock.ModuleID, &tid); err != nil {
		t.Fatal(err)
	}
	if err := inv.Release(ctx, tid, "order:k1"); err != nil {
		t.Fatalf("release after the switch: %v", err)
	}
}
