package stock_test

// Regression tests from the adversarial review of the stock module (2026-11-21). Each test failed against the
// implementation as delivered and documents one logbook bug (see kb/architecture/modules/stock.md §13).

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ctgWarehouse creates a second warehouse.
func (h *harness) ctgWarehouse(t *testing.T) stock.WarehouseDetail {
	t.Helper()
	return call[stock.WarehouseDetail](t, h, "POST", "/v1/stock/warehouses", h.owner, map[string]any{"code": "CTG",
		"name": "Chattogram Hub"}, 201)
}

func linesOf(e map[string]any) []map[string]any {
	raw, _ := e["lines"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, l := range raw {
		out = append(out, l.(map[string]any))
	}
	return out
}

func movesFor(h *harness, t *testing.T, kind, ref string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range h.outbox(t, stock.EvtMoveCompleted) {
		if e["kind"] == kind && (ref == "" || e["ref"] == ref) {
			out = append(out, e)
		}
	}
	return out
}

// Concurrent retries of the SAME ref (a live comment processed twice, a client retrying) on the last unit: the
// losers waited on the quant lock, then saw the stock taken by the winner and failed with insufficient_stock
// instead of returning the existing reservation (Reserve is idempotent by ref).
func TestReviewConcurrentSameRefReserveIsIdempotent(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "IDEM-1", 100, nil)
	h.receive(t, p.ID, 1, 50, nil)
	inv := h.inventory(t)
	const n = 8
	var wg sync.WaitGroup
	errs, ids := make([]error, n), make([]uuid.UUID, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "live:s1:c42",
				Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}})
			errs[i], ids[i] = err, r.ID
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("retry %d of the same ref failed: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("retries returned different reservations: %v", ids)
		}
	}
	if on, res := h.quantTotals(t, p.ID); on != q(1) || res != q(1) {
		t.Fatalf("on=%s reserved=%s", on, res)
	}
}

// contracts.ReserveLine.WarehouseID nil = "stock chooses (default warehouse first)", and Available(nil) sums every
// warehouse — but Reserve only ever looked at the default warehouse, so stock at the Chattogram hub was
// unsellable through chat/live (live computes partial claims from Available(nil) and then failed to reserve them).
func TestReviewReserveWithoutWarehouseFallsBackBeyondTheDefault(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgWarehouse(t)
	p := h.product(t, "WH-1", 100, nil)
	h.receive(t, p.ID, 2, 50, nil)
	h.receive(t, p.ID, 3, 50, &ctg.ID)
	inv := h.inventory(t)
	if a := h.available(t, p.ID, nil); a != q(5) {
		t.Fatalf("available = %s", a)
	}
	reserve := func(ref string, n int64) (contracts.Reservation, error) {
		return inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: ref, Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(n)}}})
	}
	// the default warehouse is preferred when it can serve the line
	r, err := reserve("order:a", 2)
	if err != nil || len(r.Lines) != 1 || r.Lines[0].WarehouseID != h.main.ID {
		t.Fatalf("default first: %+v %v", r, err)
	}
	// MAIN is now empty: the line is served whole by the hub
	r, err = reserve("order:b", 3)
	if err != nil || len(r.Lines) != 1 || r.Lines[0].WarehouseID != ctg.ID {
		t.Fatalf("fallback to CTG: %+v %v", r, err)
	}
	// only when no single warehouse can serve the line is it split (default first)
	for _, ref := range []string{"order:a", "order:b"} {
		if err := inv.Release(ctx, h.env.Tenant, ref); err != nil {
			t.Fatal(err)
		}
	}
	r, err = reserve("order:c", 5)
	if err != nil || len(r.Lines) != 2 || r.Lines[0].WarehouseID != h.main.ID || r.Lines[0].Qty != q(2) || r.Lines[1].Qty != q(3) {
		t.Fatalf("split: %+v %v", r, err)
	}
	if _, err := reserve("order:d", 1); !strings.Contains(fmt.Sprint(err), "insufficient") {
		t.Fatalf("nothing left anywhere: %v", err)
	}
	if a := h.available(t, p.ID, nil); a != q(0) {
		t.Fatalf("available after = %s", a)
	}
}

// One reservation committed from two warehouses produced one stock.move.completed PER WAREHOUSE, both with the
// order's ref. books keys COGS per order ("order:<id>:cogs") and keeps only the first, so the second warehouse's
// cost of goods silently vanished from the ledger (same for the return on refusal).
func TestReviewMultiWarehouseCommitPublishesOneValuedMovePerOrder(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgWarehouse(t)
	p := h.product(t, "MW-1", 1000, nil)
	h.receive(t, p.ID, 2, 40000, nil)
	h.receive(t, p.ID, 2, 40000, &ctg.ID)
	order := uuid.New()
	ref := "order:" + order.String()
	inv := h.inventory(t)
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: ref, Lines: []contracts.ReserveLine{
		{ProductID: p.ID, WarehouseID: &h.main.ID, Qty: q(2)}, {ProductID: p.ID, WarehouseID: &ctg.ID, Qty: q(2)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, h.env.Tenant, ref); err != nil {
		t.Fatal(err)
	}
	out := movesFor(h, t, "outgoing", ref)
	if len(out) != 1 || out[0]["total_cost_minor"].(float64) != 160000 || len(linesOf(out[0])) != 2 || out[0]["order_id"] != order.String() {
		t.Fatalf("outgoing events = %v", out)
	}
	h.publish(t, "sales.order.refused", map[string]any{"order_id": order, "reservation_ref": ref, "refusal_reason": "not home"})
	ret := movesFor(h, t, "return", ref)
	if len(ret) != 1 || ret[0]["total_cost_minor"].(float64) != 160000 {
		t.Fatalf("return events = %v", ret)
	}
	if on, _ := h.quantTotals(t, p.ID); on != q(4) {
		t.Fatalf("on hand after return = %s", on)
	}
}

// Adjustment moves always carried a positive qty and total, so a cycle count that FOUND LESS stock than recorded was
// indistinguishable from one that found more: books (loss = total < 0 or a line qty < 0) posted every shrinkage as
// an inventory GAIN. A count with both directions must also not net them into one ambiguous figure.
func TestReviewAdjustmentLossIsSignedAndDirectionsAreSplit(t *testing.T) {
	h := newHarness(t)
	a := h.product(t, "ADJ-A", 1000, nil)
	b := h.product(t, "ADJ-B", 400, nil)
	h.receive(t, a.ID, 10, 500, nil)
	h.receive(t, b.ID, 10, 200, nil)
	// shrinkage: 10 → 7
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "adjustment", "ref": "COUNT-1",
		"lines": []map[string]any{{"product_id": a.ID, "counted_qty": 7, "warehouse_id": h.main.ID}}}, 201)
	evs := movesFor(h, t, "adjustment", "COUNT-1")
	if len(evs) != 1 || evs[0]["total_cost_minor"].(float64) != -1500 || linesOf(evs[0])[0]["qty"] != "-3" {
		t.Fatalf("shrinkage event = %v", evs)
	}
	// mixed count: A found 2 more (+1000), B found 4 fewer (−800) → one event per direction, never netted (+200)
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "adjustment", "ref": "COUNT-2",
		"lines": []map[string]any{{"product_id": a.ID, "counted_qty": 9, "warehouse_id": h.main.ID},
			{"product_id": b.ID, "counted_qty": 6, "warehouse_id": h.main.ID}}}, 201)
	evs = movesFor(h, t, "adjustment", "COUNT-2")
	if len(evs) != 2 {
		t.Fatalf("mixed count events = %v", evs)
	}
	totals := map[float64]bool{}
	for _, e := range evs {
		total := e["total_cost_minor"].(float64)
		totals[total] = true
		for _, l := range linesOf(e) {
			neg := strings.HasPrefix(l["qty"].(string), "-")
			if neg != (total < 0) {
				t.Fatalf("line sign disagrees with the event total: %v", e)
			}
		}
	}
	if !totals[1000] || !totals[-800] || evs[0]["move_id"] == evs[1]["move_id"] {
		t.Fatalf("mixed count events = %v", evs)
	}
}

// Free-text reasons were cut with s[:n] on BYTES: a Bangla reason longer than the limit was cut inside a UTF-8
// sequence and Postgres rejected the text (22021) — release returned 500 and a refused parcel was never booked back.
func TestReviewLongBanglaReasonsAreCutOnRuneBoundaries(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "BN-1", 100, nil)
	h.receive(t, p.ID, 4, 50, nil)
	inv := h.inventory(t)
	r, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:bn-1", Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	reason := strings.Repeat("ফেরত ", 100) // 1300 bytes, 500 runes
	out := call[stock.Reservation](t, h, "POST", "/v1/stock/reservations/"+r.ID.String()+"/release", h.owner,
		map[string]any{"reason": reason}, 200)
	if out.State != contracts.ReservationReleased || !strings.HasPrefix(reason, out.ReleaseReason) || out.ReleaseReason == "" {
		t.Fatalf("released = %+v", out)
	}
	// refusal with a long Bangla reason still books the goods back
	order := uuid.New()
	ref := "order:" + order.String()
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: ref, Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, h.env.Tenant, ref); err != nil {
		t.Fatal(err)
	}
	h.publish(t, "sales.order.refused", map[string]any{"order_id": order, "reservation_ref": ref,
		"refusal_reason": strings.Repeat("ফেরত ", 200)})
	if on, _ := h.quantTotals(t, p.ID); on != q(4) {
		t.Fatalf("refused parcel not booked back: on hand %s", on)
	}
	// sales.order.returned carries its reason in "reason" (event catalog §3.5): it reaches the return note
	order2 := uuid.New()
	ref2 := "order:" + order2.String()
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: ref2, Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, h.env.Tenant, ref2); err != nil {
		t.Fatal(err)
	}
	h.publish(t, "sales.order.returned", map[string]any{"order_id": order2, "reservation_ref": ref2, "reason": "wrong address"})
	ops := call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations?kind=return", h.owner, nil, 200)
	found := false
	for _, op := range ops.Data {
		if op.Ref == ref2 && strings.Contains(op.Note, "wrong address") {
			found = true
		}
	}
	if !found {
		t.Fatalf("return note lost the courier's reason: %+v", ops.Data)
	}
}

// RunReorder runs from the tenant tick, the debounced reorder_check job and two manual entry points. Concurrent runs
// each saw the rule un-triggered: duplicate stock.reorder.triggered events and the draft PO quantity counted twice
// (and the run wrote back its whole stale rule snapshot, undoing a concurrent edit of min/max).
func TestReviewConcurrentReorderRunsFireOnce(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, map[string]any{"low_stock_threshold": 5})
	ruled := h.product(t, "RR-1", 500, nil)
	thresh := h.product(t, "RR-2", 500, nil)
	h.receive(t, ruled.ID, 5, 100, nil)
	h.receive(t, thresh.ID, 2, 100, nil)
	call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": ruled.ID,
		"min_qty": 8, "max_qty": 20, "vendor_name": "Tangail Weavers"}, 201)
	h.exec(t, `DELETE FROM platform.jobs WHERE kind = 'stock.reorder_check'`) // only the concurrent runs below
	const n = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = h.env.Deps.Platform.Registry.Invoke(ctx, actionCall(h, stock.ActionRunReorderRules, `{}`, false), nil)
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	per := map[string]int{}
	for _, e := range h.outbox(t, stock.EvtReorderTriggered) {
		per[e["sku"].(string)]++
	}
	if per["RR-1"] != 1 || per["RR-2"] != 1 {
		t.Fatalf("reorder events per SKU = %v", per)
	}
	pos := call[pageOf[stock.PurchaseOrder]](t, h, "GET", "/v1/stock/purchase-orders?state=draft", h.owner, nil, 200)
	if len(pos.Data) != 1 {
		t.Fatalf("draft POs = %+v", pos.Data)
	}
	po := call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+pos.Data[0].ID.String(), h.owner, nil, 200)
	if len(po.Lines) != 1 || po.Lines[0].Qty != q(15) {
		t.Fatalf("reorder PO lines = %+v", po.Lines)
	}
}

// sales documents that customer RMAs (sales.return.received with restock = true) are restocked by stock — no stock
// consumer existed, so returned goods never came back on hand (and books never reversed their cost of goods).
func TestReviewCustomerReturnIsRestockedOnce(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "RMA-1", 1500, nil)
	h.receive(t, p.ID, 5, 60000, nil)
	inv := h.inventory(t)
	order := uuid.New()
	ref := "order:" + order.String()
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: ref, Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(3)}}}); err != nil {
		t.Fatal(err)
	}
	if err := inv.Commit(ctx, h.env.Tenant, ref); err != nil {
		t.Fatal(err)
	}
	ret := func(id uuid.UUID, n int64, restock bool) {
		h.publish(t, "sales.return.received", map[string]any{"return_id": id, "number": "RET-2026-0001", "order_id": order,
			"state": "received", "origin": "customer", "reason": "size too small", "restock": restock, "currency": "BDT",
			"lines": []map[string]any{{"order_line_id": uuid.New(), "product_id": p.ID, "sku": "RMA-1", "qty": fmt.Sprint(n),
				"warehouse_id": nil}}})
	}
	r1 := uuid.New()
	ret(r1, 2, true)
	ret(r1, 2, true) // redelivery
	if on, _ := h.quantTotals(t, p.ID); on != q(4) {
		t.Fatalf("on hand after RMA = %s, want 2 + 2", on)
	}
	evs := movesFor(h, t, "return", "")
	if len(evs) != 1 || evs[0]["order_id"] != order.String() || evs[0]["total_cost_minor"].(float64) != 120000 {
		t.Fatalf("return events = %v", evs)
	}
	// restock=false (damaged goods) books nothing; a second RMA cannot bring back more than was shipped
	ret(uuid.New(), 1, false)
	ret(uuid.New(), 3, true)
	if on, _ := h.quantTotals(t, p.ID); on != q(5) {
		t.Fatalf("on hand after second RMA = %s, want 5 (only 1 unit was still out)", on)
	}
	// an order stock never shipped (history / forced dispatch) is not restocked from thin air
	h.publish(t, "sales.return.received", map[string]any{"return_id": uuid.New(), "order_id": uuid.New(), "restock": true,
		"lines": []map[string]any{{"product_id": p.ID, "qty": "1"}}})
	if on, _ := h.quantTotals(t, p.ID); on != q(5) {
		t.Fatalf("phantom restock: on hand %s", on)
	}
}

// Every stock table must be RLS-enrolled (enabled AND forced), and a second tenant must see — and be able to touch —
// none of the demo tenant's rows.
func TestReviewEveryStockTableIsTenantIsolated(t *testing.T) {
	h := newHarness(t)
	if err := h.mod.(module.Seeder).Seed(ctx, h.env.Deps.ForModule(stock.ModuleID), h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	// rows the seeder does not create: a lot and an active reservation
	h.setFlag(t, stock.FlagLotsSerials, true)
	lp := h.product(t, "RLS-LOT", 100, map[string]any{"tracking": "lot"})
	call[stock.Lot](t, h, "POST", "/v1/stock/lots", h.owner, map[string]any{"product_id": lp.ID, "code": "L1"}, 201)
	hood := stock.SeedProductID(h.env.Tenant, "DT-HOOD-001-M-BLACK")
	if _, err := h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:rls",
		Lines: []contracts.ReserveLine{{ProductID: hood, Qty: q(1)}}}); err != nil {
		t.Fatal(err)
	}
	// and a branch transfer, a branch price and the feed's pricing state (B6, B7: behind their flags, off in the demo)
	h.setFlag(t, stock.FlagTransfers, true)
	h.setFlag(t, stock.FlagBranchPricing, true)
	var ctgID, ctgWH uuid.UUID
	for _, b := range call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200).Data {
		if !b.IsDefault {
			ctgID, ctgWH = b.ID, *b.DefaultWarehouseID
		}
	}
	call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": contracts.DefaultBranchID(h.env.Tenant),
		"destination_branch_id": ctgID, "lines": []map[string]any{{"product_id": hood, "qty": 1}}}, 201)
	call[stock.BranchPrice](t, h, "PUT", "/v1/stock/branches/"+ctgID.String()+"/prices/"+hood.String(), h.owner, map[string]any{"price_minor": 100000}, 200)
	// a till's catalogue sync records the branch-pricing state it served (stock.pricing_state)
	if _, err := h.catalog(t).(contracts.CatalogFeed).CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{
		WarehouseID: ctgWH, BranchID: &ctgID, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	var tables []string
	if err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'stock' AND c.relkind = 'r' ORDER BY 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var rls, force bool
			if err := rows.Scan(&name, &rls, &force); err != nil {
				return err
			}
			if !rls || !force {
				t.Errorf("stock.%s: row level security enabled=%v forced=%v", name, rls, force)
			}
			tables = append(tables, name)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(tables) < 20 {
		t.Fatalf("tables = %v", tables)
	}
	other := newTenant(t, h)
	count := func(tid uuid.UUID, table string) int {
		var n int
		if err := h.env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM stock.`+pgx.Identifier{table}.Sanitize()).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range tables {
		if n := count(h.env.Tenant, table); n == 0 {
			t.Errorf("stock.%s: the demo tenant has no rows (the isolation check would be vacuous)", table)
		}
		if n := count(other, table); n != 0 {
			t.Errorf("stock.%s: another tenant sees %d rows", table, n)
		}
	}
	// writes from the other tenant reach nothing, and cannot plant rows for the demo tenant
	if err := h.env.DB.InTenantTx(ctx, other, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE stock.products SET name = 'pwned'`)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Errorf("cross-tenant update touched %d products", tag.RowsAffected())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := h.env.DB.InTenantTx(ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO stock.categories (id, tenant_id, code, name, created_at, updated_at)
			VALUES ($1, $2, 'planted', 'Planted', now(), now())`, uuid.New(), h.env.Tenant)
		return err
	})
	if err == nil {
		t.Fatal("a tenant inserted a row owned by another tenant")
	}
	// referencing another tenant's product by id is a 404, never a link
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	problem(t, h, "POST", "/v1/stock/price-events", tok, map[string]any{"code": "x", "name": "x", "kind": "flash",
		"starts_at": "2026-12-01T00:00:00Z", "ends_at": "2026-12-02T00:00:00Z", "percent_off_bps": 1000, "product_id": hood}, 404, "")
	problem(t, h, "POST", "/v1/stock/reservations", tok, map[string]any{"ref": "steal", "lines": []map[string]any{
		{"product_id": hood, "qty": "1"}}}, 404, "")
}

// An operation's stock.move.completed carries ONE currency; products priced in another currency must not be summed
// into it (books would post BDT + USD minor units as one figure).
func TestReviewOperationsNeverMixCurrencies(t *testing.T) {
	h := newHarness(t)
	bdt := h.product(t, "CUR-BDT", 100, nil)
	usd := h.product(t, "CUR-USD", 100, map[string]any{"currency": "USD"})
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": bdt.ID, "qty": 1, "warehouse_id": h.main.ID, "unit_cost_minor": 100},
		{"product_id": usd.ID, "qty": 1, "warehouse_id": h.main.ID, "unit_cost_minor": 100}}}, 422, "currency_mismatch")
	if on, _ := h.quantTotals(t, bdt.ID); on != qty.Int(0) {
		t.Fatalf("rejected receipt changed stock: %s", on)
	}
}

// Lot-tracked transfers without an explicit lot locked the source quants (lot split) in one statement and the
// destination quants in a second one, so two opposite transfers (A→B while B→A) took the same rows in opposite
// orders and deadlocked (40P01 → 409 retry). Every quant an operation touches must be locked in one ascending pass.
func TestReviewOppositeLotTransfersDoNotDeadlock(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagLotsSerials, true)
	ctg := h.ctgWarehouse(t)
	p := h.product(t, "LOTX-1", 100, map[string]any{"tracking": "lot"})
	for _, wid := range []uuid.UUID{h.main.ID, ctg.ID} {
		call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
			{"product_id": p.ID, "qty": 500, "warehouse_id": wid, "lot_code": "L1"}}}, 201)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	for _, dir := range [][2]uuid.UUID{{h.main.ID, ctg.ID}, {ctg.ID, h.main.ID}} {
		for k := 0; k < 2; k++ {
			wg.Add(1)
			go func(from, to uuid.UUID) {
				defer wg.Done()
				for i := 0; i < 25; i++ {
					rec := h.env.Do(t, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "transfer", "lines": []map[string]any{
						{"product_id": p.ID, "qty": 1, "from_warehouse_id": from, "to_warehouse_id": to}}})
					if rec.Code != 201 {
						mu.Lock()
						failures = append(failures, fmt.Sprintf("%d %s", rec.Code, rec.Body.String()))
						mu.Unlock()
					}
				}
			}(dir[0], dir[1])
		}
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("%d of 100 transfers failed, first: %s", len(failures), failures[0])
	}
	if a := h.available(t, p.ID, nil); a != q(1000) {
		t.Fatalf("available = %s", a)
	}
}

// sales re-reserves an amended order (and live pins a lock) by releasing and reserving again in ONE transaction.
// Release used to lock only the quants it held; the re-reserve then also locked the product's quants elsewhere
// (another warehouse), taking rows in non-ascending order against concurrent reservations of the same product.
func TestReviewReleaseThenReserveInOneTransactionDoesNotDeadlock(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgWarehouse(t)
	p := h.product(t, "RR-TX", 100, nil)
	h.receive(t, p.ID, 1000, 50, &ctg.ID) // the hub's quant is older (lower id) than the default warehouse's
	h.receive(t, p.ID, 1000, 50, nil)
	inv := h.inventory(t)
	line := []contracts.ReserveLine{{ProductID: p.ID, Qty: q(1)}}
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:amend:r0", Lines: line}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	fail := func(err error) {
		mu.Lock()
		failures = append(failures, err.Error())
		mu.Unlock()
	}
	wg.Add(1)
	go func() { // the amending order: release r<i>, reserve r<i+1> in one transaction (as sales does through the port)
		defer wg.Done()
		for i := 0; i < 30; i++ {
			err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
				tctx := db.WithTx(ctx, tx)
				if err := inv.Release(tctx, h.env.Tenant, fmt.Sprintf("order:amend:r%d", i)); err != nil {
					return err
				}
				_, err := inv.Reserve(tctx, h.env.Tenant, contracts.ReserveRequest{Ref: fmt.Sprintf("order:amend:r%d", i+1), Lines: line})
				return err
			})
			if err != nil {
				fail(err)
				return
			}
		}
	}()
	for k := 0; k < 3; k++ { // a live sale reserving the same product
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: fmt.Sprintf("live:%d:%d", k, i),
					Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: q(2)}}}); err != nil {
					fail(err)
				}
			}
		}(k)
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("%d failures, first: %s", len(failures), failures[0])
	}
}

// Editing a template's season propagates to its variants, but only the template got stock.price_rule.changed: quote
// caches keyed by the variant (the product actually sold) were never invalidated.
func TestReviewSeasonEditOnTemplateAnnouncesVariantPriceRules(t *testing.T) {
	h := newHarness(t)
	tpl := h.product(t, "SEAS-1", 1500, map[string]any{"is_seasonal": true, "active_months": []int{11, 12, 1, 2},
		"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}, {"attributes": map[string]string{"size": "L"}}}})
	if len(tpl.Variants) != 2 {
		t.Fatalf("variants = %+v", tpl.Variants)
	}
	call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+tpl.ID.String(), h.owner,
		map[string]any{"active_months": []int{10, 11, 12, 1, 2}}, 200)
	got := map[string]bool{}
	for _, e := range h.outbox(t, stock.EvtPriceRuleChanged) {
		if e["kind"] == "season" {
			got[fmt.Sprint(e["product_id"])] = true
		}
	}
	for _, id := range []uuid.UUID{tpl.ID, tpl.Variants[0].ID, tpl.Variants[1].ID} {
		if !got[id.String()] {
			t.Fatalf("no season price_rule.changed for %s (got %v)", id, got)
		}
	}
}

// POST /reservations (manual holds) accepted refs in the namespaces sales ("order:<id>") and live ("live:…") own. A
// manual hold under an order's ref is silently "replayed" by sales' Reserve — the order then believes whatever the
// manual hold contains is its stock and commits it at dispatch.
func TestReviewManualReservationsCannotTakeSalesOrLiveRefs(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "MAN-1", 100, nil)
	h.receive(t, p.ID, 5, 50, nil)
	for _, ref := range []string{"order:" + uuid.NewString(), "live:s1:c1", " ORDER:x"} {
		problem(t, h, "POST", "/v1/stock/reservations", h.owner, map[string]any{"ref": ref,
			"lines": []map[string]any{{"product_id": p.ID, "qty": "1"}}}, 400, "")
	}
	call[stock.Reservation](t, h, "POST", "/v1/stock/reservations", h.owner, map[string]any{"ref": "phone:01711",
		"lines": []map[string]any{{"product_id": p.ID, "qty": "1"}}}, 201)
}
