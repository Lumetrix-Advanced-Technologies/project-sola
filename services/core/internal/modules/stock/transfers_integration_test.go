package stock_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// qtyAt is on hand of a product at a location (by code: a warehouse's primary location or VIRTUAL/TRANSIT), straight
// from the quants.
func (h *harness) qtyAt(t *testing.T, productID uuid.UUID, locationCode string) qty.Qty {
	t.Helper()
	var n qty.Qty
	must.NoErr(t, h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(sum(q.qty), 0) FROM stock.quants q
			JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id
			WHERE q.product_id = $1 AND l.code = $2`, productID, locationCode).Scan(&n)
	}))
	return n
}

// primaryCode is the code of a warehouse's primary stock location.
func (h *harness) primaryCode(t *testing.T, warehouseID uuid.UUID) string {
	t.Helper()
	w := call[stock.WarehouseDetail](t, h, "GET", "/v1/stock/warehouses/"+warehouseID.String(), h.owner, nil, 200)
	for _, l := range w.Locations {
		if l.IsPrimary {
			return l.Code
		}
	}
	t.Fatalf("warehouse %s has no primary location", w.Code)
	return ""
}

// ledgerNet is Σ(in − out) of a product's done moves per location code: the double-entry ledger, whose stock-holding
// locations must equal the quants and whose sum over every location is zero.
func (h *harness) ledgerNet(t *testing.T, productID uuid.UUID) map[string]qty.Qty {
	t.Helper()
	out := map[string]qty.Qty{}
	must.NoErr(t, h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT l.code, sum(x.q) FROM (
				SELECT to_location_id AS loc, qty AS q FROM stock.moves WHERE product_id = $1 AND state = 'done'
				UNION ALL SELECT from_location_id, -qty FROM stock.moves WHERE product_id = $1 AND state = 'done') x
			JOIN stock.locations l ON l.id = x.loc GROUP BY l.code`, productID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var code string
			var n qty.Qty
			if err := rows.Scan(&code, &n); err != nil {
				return err
			}
			out[code] = n
		}
		return rows.Err()
	}))
	return out
}

func (h *harness) ctgBranch(t *testing.T) stock.Branch {
	t.Helper()
	return call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Chattogram"}, 201)
}

// B6 end to end: the flag gates the API; a transfer is requested into CTG, dispatched from MAIN (MAIN → transit, under
// MAIN) and received with a short count (transit → CTG for what arrived, the rest written off under CTG at the
// dispatched cost), with both events; the ledger balances afterwards (transit empty, the quants equal the moves,
// recompute finds no drift) and a received transfer is final.
func TestBranchTransferWithShortCount(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgBranch(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	p := h.product(t, "TR-SHORT", 400, nil)
	h.receive(t, p.ID, 10, 20000, nil)
	body := map[string]any{"source_branch_id": mainBranch, "destination_branch_id": ctg.ID, "note": "weekend restock",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 6}}}

	// flag off (the default): every route is refused
	problem(t, h, "GET", "/v1/stock/transfers", h.owner, nil, 403, "feature_disabled")
	problem(t, h, "POST", "/v1/stock/transfers", h.owner, body, 403, "feature_disabled")
	h.setFlag(t, stock.FlagTransfers, true)

	tr := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, body, 201)
	if tr.State != stock.TransferRequested || tr.SourceWarehouseID != h.main.ID || tr.DestinationWarehouseID != *ctg.DefaultWarehouseID ||
		len(tr.Lines) != 1 || tr.Lines[0].RequestedQty != q(6) || tr.Lines[0].DispatchedQty != nil || len(tr.Number) != len("TR-2026-0001") {
		t.Fatalf("requested transfer %+v", tr)
	}
	base := "/v1/stock/transfers/" + tr.ID.String()
	problem(t, h, "POST", base+"/receive", h.owner, nil, 409, "transfer_state") // nothing was sent yet

	// dispatch less than requested: MAIN → transit under MAIN
	tr = call[stock.Transfer](t, h, "POST", base+"/dispatch", h.owner, map[string]any{"lines": []map[string]any{{"product_id": p.ID, "qty": 5}}}, 200)
	if tr.State != stock.TransferDispatched || tr.DispatchOperationID == nil || *tr.Lines[0].DispatchedQty != q(5) || tr.DispatchedAt == nil {
		t.Fatalf("dispatched transfer %+v", tr)
	}
	mainLoc, ctgLoc := h.primaryCode(t, h.main.ID), h.primaryCode(t, *ctg.DefaultWarehouseID)
	if h.qtyAt(t, p.ID, mainLoc) != q(5) || h.qtyAt(t, p.ID, stock.LocCodeTransit) != q(5) || h.qtyAt(t, p.ID, ctgLoc) != 0 {
		t.Fatalf("after dispatch: MAIN %s transit %s CTG %s", h.qtyAt(t, p.ID, mainLoc), h.qtyAt(t, p.ID, stock.LocCodeTransit), h.qtyAt(t, p.ID, ctgLoc))
	}
	if a := h.available(t, p.ID, nil); a != q(5) { // goods in transit are nobody's to sell
		t.Fatalf("available while in transit = %s", a)
	}
	disp := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.DispatchOperationID.String(), h.owner, nil, 200)
	if disp.Kind != stock.OpTransfer || disp.BranchID != mainBranch || disp.Ref != tr.Number || len(disp.Moves) != 1 {
		t.Fatalf("dispatch operation %+v", disp)
	}
	if ev := h.outbox(t, stock.EvtTransferDispatched); len(ev) != 1 || ev[0]["transfer_id"] != tr.ID.String() ||
		ev[0]["source_branch_id"] != mainBranch.String() || ev[0]["destination_branch_id"] != ctg.ID.String() {
		t.Fatalf("dispatched events %v", ev)
	}
	problem(t, h, "POST", base+"/dispatch", h.owner, nil, 409, "transfer_state")

	// the destination counts 4 of the 5 sent
	tr = call[stock.Transfer](t, h, "POST", base+"/receive", h.owner, map[string]any{"lines": []map[string]any{{"line_id": tr.Lines[0].ID, "qty": 4}}}, 200)
	l := tr.Lines[0]
	if tr.State != stock.TransferReceived || *l.ReceivedQty != q(4) || *l.DiscrepancyQty != q(-1) || tr.ReceiveOperationID == nil ||
		tr.WriteOffOperationID == nil || tr.AdjustmentOperationID != nil {
		t.Fatalf("received transfer %+v line %+v", tr, l)
	}
	if h.qtyAt(t, p.ID, mainLoc) != q(5) || h.qtyAt(t, p.ID, stock.LocCodeTransit) != 0 || h.qtyAt(t, p.ID, ctgLoc) != q(4) ||
		h.qtyAt(t, p.ID, stock.LocCodeScrap) != 0 {
		t.Fatalf("after receipt: MAIN %s transit %s CTG %s", h.qtyAt(t, p.ID, mainLoc), h.qtyAt(t, p.ID, stock.LocCodeTransit), h.qtyAt(t, p.ID, ctgLoc))
	}
	for _, id := range []uuid.UUID{*tr.ReceiveOperationID, *tr.WriteOffOperationID} {
		op := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+id.String(), h.owner, nil, 200)
		if op.BranchID != ctg.ID || op.Ref != tr.Number {
			t.Fatalf("receipt-side operation %+v: want it under CTG", op)
		}
	}
	// the write-off is valued at the cost the goods left with, under the destination branch (books posts it there)
	var wo map[string]any
	for _, e := range h.outbox(t, stock.EvtMoveCompleted) {
		if e["operation_id"] == tr.WriteOffOperationID.String() {
			wo = e
		}
	}
	if wo == nil || wo["kind"] != stock.OpWriteOff || wo["branch_id"] != ctg.ID.String() || wo["total_cost_minor"] != float64(20000) {
		t.Fatalf("write-off valuation event %v", wo)
	}
	rcv := h.outbox(t, stock.EvtTransferReceived)
	if len(rcv) != 1 || rcv[0]["short_qty"] != "1" || rcv[0]["surplus_qty"] != "0" || rcv[0]["write_off_operation_id"] != tr.WriteOffOperationID.String() {
		t.Fatalf("received events %v", rcv)
	}

	// the ledger balances: every move has two sides, transit holds nothing, the quants are the moves, no drift
	net := h.ledgerNet(t, p.ID)
	var sum qty.Qty
	for _, n := range net {
		sum = sum.Add(n)
	}
	if sum != 0 || net[stock.LocCodeTransit] != 0 || net[mainLoc] != q(5) || net[ctgLoc] != q(4) || net[stock.LocCodeScrap] != q(1) ||
		net[stock.LocCodeVendors] != q(-10) {
		t.Fatalf("ledger %v (Σ %s)", net, sum)
	}
	var rc stock.RecomputeResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRecomputeQuants, map[string]any{"dry_run": true}, true), &rc)
	if len(rc.Drift) != 0 {
		t.Fatalf("drift after the transfer: %+v", rc.Drift)
	}
	problem(t, h, "POST", base+"/receive", h.owner, nil, 409, "transfer_state")
	problem(t, h, "POST", base+"/cancel", h.owner, nil, 409, "transfer_state")
	list := call[pageOf[stock.Transfer]](t, h, "GET", "/v1/stock/transfers?state=received", h.owner, nil, 200)
	if len(list.Data) != 1 || list.Data[0].ID != tr.ID || len(list.Data[0].Lines) != 1 {
		t.Fatalf("received transfers %+v", list.Data)
	}
}

// A long count adjusts the surplus in (adjustment → destination, a gain under the destination); cancelling a requested
// transfer moves nothing; cancelling a dispatched one brings the goods back from transit to the source; a count that
// leaves out a dispatched line is refused; with the flag switched off again the transfers are out of reach.
func TestBranchTransferSurplusCancelAndCounts(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagTransfers, true)
	ctg := h.ctgBranch(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	a := h.product(t, "TR-A", 100, nil)
	b := h.product(t, "TR-B", 100, nil)
	h.receive(t, a.ID, 20, 5000, nil)
	h.receive(t, b.ID, 20, 5000, nil)
	ctgLoc := h.primaryCode(t, *ctg.DefaultWarehouseID)
	newTr := func(lines ...map[string]any) stock.Transfer {
		return call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": mainBranch,
			"destination_warehouse_id": ctg.DefaultWarehouseID, "lines": lines}, 201)
	}

	// surplus: 3 sent, 4 counted
	tr := newTr(map[string]any{"product_id": a.ID, "qty": 3}, map[string]any{"product_id": b.ID, "qty": 2})
	path := "/v1/stock/transfers/" + tr.ID.String()
	call[stock.Transfer](t, h, "POST", path+"/dispatch", h.owner, nil, 200)
	// a count that leaves out a line that was sent is refused: the count is the point
	problem(t, h, "POST", path+"/receive", h.owner, map[string]any{"lines": []map[string]any{{"product_id": a.ID, "qty": 4}}}, 400, "")
	tr = call[stock.Transfer](t, h, "POST", path+"/receive", h.owner, map[string]any{"lines": []map[string]any{
		{"product_id": a.ID, "qty": 4}, {"product_id": b.ID, "qty": 2}}}, 200)
	if tr.AdjustmentOperationID == nil || tr.WriteOffOperationID != nil || *tr.Lines[0].DiscrepancyQty != q(1) || *tr.Lines[1].DiscrepancyQty != 0 {
		t.Fatalf("surplus receipt %+v", tr)
	}
	adj := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.AdjustmentOperationID.String(), h.owner, nil, 200)
	if adj.Kind != stock.OpAdjustment || adj.BranchID != ctg.ID || len(adj.Moves) != 1 || adj.Moves[0].Qty != q(1) {
		t.Fatalf("surplus adjustment %+v", adj)
	}
	if h.qtyAt(t, a.ID, ctgLoc) != q(4) || h.qtyAt(t, a.ID, stock.LocCodeTransit) != 0 || h.qtyAt(t, b.ID, ctgLoc) != q(2) {
		t.Fatalf("after the surplus: CTG A %s, transit A %s", h.qtyAt(t, a.ID, ctgLoc), h.qtyAt(t, a.ID, stock.LocCodeTransit))
	}

	// cancel before the dispatch: nothing moves
	tr = newTr(map[string]any{"product_id": a.ID, "qty": 1})
	tr = call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+tr.ID.String()+"/cancel", h.owner, map[string]any{"reason": "found it locally"}, 200)
	if tr.State != stock.TransferCancelled || tr.ReturnOperationID != nil || tr.CancelReason != "found it locally" {
		t.Fatalf("cancelled request %+v", tr)
	}
	call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+tr.ID.String()+"/cancel", h.owner, nil, 200) // idempotent

	// cancel after the dispatch: the goods come back to MAIN
	before := h.available(t, a.ID, &h.main.ID)
	tr = newTr(map[string]any{"product_id": a.ID, "qty": 5})
	path = "/v1/stock/transfers/" + tr.ID.String()
	call[stock.Transfer](t, h, "POST", path+"/dispatch", h.owner, nil, 200)
	if got := h.available(t, a.ID, &h.main.ID); got != before.Sub(q(5)) {
		t.Fatalf("MAIN after dispatch %s", got)
	}
	tr = call[stock.Transfer](t, h, "POST", path+"/cancel", h.owner, map[string]any{"reason": "van broke down"}, 200)
	if tr.State != stock.TransferCancelled || tr.ReturnOperationID == nil {
		t.Fatalf("cancelled in transit %+v", tr)
	}
	if got := h.available(t, a.ID, &h.main.ID); got != before || h.qtyAt(t, a.ID, stock.LocCodeTransit) != 0 {
		t.Fatalf("MAIN after the return %s (was %s), transit %s", got, before, h.qtyAt(t, a.ID, stock.LocCodeTransit))
	}
	ret := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.ReturnOperationID.String(), h.owner, nil, 200)
	if ret.BranchID != mainBranch || ret.Kind != stock.OpTransfer {
		t.Fatalf("return operation %+v", ret)
	}

	// refused requests
	problem(t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": mainBranch, "destination_warehouse_id": h.main.ID,
		"lines": []map[string]any{{"product_id": a.ID, "qty": 1}}}, 400, "")
	problem(t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": ctg.ID, "source_warehouse_id": h.main.ID,
		"destination_branch_id": mainBranch, "lines": []map[string]any{{"product_id": a.ID, "qty": 1}}}, 422, "branch_mismatch")
	problem(t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": mainBranch, "destination_branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": a.ID, "qty": 1}, {"product_id": a.ID, "qty": 2}}}, 400, "")
	short := newTr(map[string]any{"product_id": b.ID, "qty": 500})
	problem(t, h, "POST", "/v1/stock/transfers/"+short.ID.String()+"/dispatch", h.owner, nil, 422, "insufficient_stock")
	problem(t, h, "POST", "/v1/stock/transfers/"+short.ID.String()+"/dispatch", h.owner,
		map[string]any{"lines": []map[string]any{{"product_id": b.ID, "qty": 0}}}, 422, "nothing_to_move")

	h.setFlag(t, stock.FlagTransfers, false)
	problem(t, h, "GET", path, h.owner, nil, 403, "feature_disabled")
	problem(t, h, "POST", "/v1/stock/transfers/"+short.ID.String()+"/cancel", h.owner, nil, 403, "feature_disabled")
}

// Lots travel as they left: a lot-tracked dispatch is split FEFO across the source's lots and the receipt books those
// very lots in (a short count writes off what is left of each lot), never another transfer's lots sitting in transit.
// Opposite transfers dispatched and received concurrently do not deadlock.
func TestBranchTransferLotsAndOppositeTransfers(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagTransfers, true)
	h.setFlag(t, stock.FlagLotsSerials, true)
	ctg := h.ctgBranch(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	p := h.product(t, "TR-LOT", 100, map[string]any{"tracking": "lot"})
	for _, rc := range []struct {
		wh  uuid.UUID
		lot string
		exp string
		n   int
	}{{h.main.ID, "L-OLD", "2027-01-31", 2}, {h.main.ID, "L-NEW", "2027-12-31", 300}, {*ctg.DefaultWarehouseID, "L-CTG", "2027-06-30", 300}} {
		call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
			{"product_id": p.ID, "qty": rc.n, "warehouse_id": rc.wh, "lot_code": rc.lot, "lot_expires_on": rc.exp}}}, 201)
	}
	lots := map[string]uuid.UUID{}
	for _, l := range call[pageOf[stock.Lot]](t, h, "GET", "/v1/stock/lots?product_id="+p.ID.String(), h.owner, nil, 200).Data {
		lots[l.Code] = l.ID
	}
	// another transfer's goods in transit under L-CTG, to prove the receipt never takes them
	other := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": ctg.ID,
		"destination_branch_id": mainBranch, "lines": []map[string]any{{"product_id": p.ID, "qty": 7}}}, 201)
	call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+other.ID.String()+"/dispatch", h.owner, nil, 200)

	tr := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": mainBranch,
		"destination_branch_id": ctg.ID, "lines": []map[string]any{{"product_id": p.ID, "qty": 5}}}, 201)
	tr = call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+tr.ID.String()+"/dispatch", h.owner, nil, 200)
	disp := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.DispatchOperationID.String(), h.owner, nil, 200)
	sent := map[uuid.UUID]qty.Qty{}
	for _, m := range disp.Moves {
		sent[*m.LotID] = sent[*m.LotID].Add(m.Qty)
	}
	if len(sent) != 2 || sent[lots["L-OLD"]] != q(2) || sent[lots["L-NEW"]] != q(3) { // FEFO: the older expiry first
		t.Fatalf("dispatched lots %v", sent)
	}
	tr = call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+tr.ID.String()+"/receive", h.owner,
		map[string]any{"lines": []map[string]any{{"product_id": p.ID, "qty": 4}}}, 200)
	rcv := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.ReceiveOperationID.String(), h.owner, nil, 200)
	wo := call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+tr.WriteOffOperationID.String(), h.owner, nil, 200)
	got := map[uuid.UUID]qty.Qty{}
	for _, m := range rcv.Moves {
		got[*m.LotID] = got[*m.LotID].Add(m.Qty)
	}
	if got[lots["L-OLD"]] != q(2) || got[lots["L-NEW"]] != q(2) || len(wo.Moves) != 1 || *wo.Moves[0].LotID != lots["L-NEW"] || wo.Moves[0].Qty != q(1) {
		t.Fatalf("received lots %v, written off %+v", got, wo.Moves)
	}
	if n := h.qtyAt(t, p.ID, stock.LocCodeTransit); n != q(7) { // the other transfer's L-CTG units are untouched
		t.Fatalf("transit holds %s, want the other transfer's 7", n)
	}
	call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+other.ID.String()+"/receive", h.owner, nil, 200)

	// opposite transfers, dispatched and received concurrently
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	fail := func(s string) { mu.Lock(); failures = append(failures, s); mu.Unlock() }
	for _, dir := range [][2]uuid.UUID{{mainBranch, ctg.ID}, {ctg.ID, mainBranch}} {
		for k := 0; k < 2; k++ {
			wg.Add(1)
			go func(from, to uuid.UUID) {
				defer wg.Done()
				for i := 0; i < 8; i++ {
					rec := h.env.Do(t, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": from, "destination_branch_id": to,
						"lines": []map[string]any{{"product_id": p.ID, "qty": 1}}})
					if rec.Code != 201 {
						fail(fmt.Sprintf("create %d %s", rec.Code, rec.Body))
						continue
					}
					id := mustTransferID(t, rec.Body.Bytes())
					for _, step := range []string{"dispatch", "receive"} {
						if rec := h.env.Do(t, "POST", "/v1/stock/transfers/"+id+"/"+step, h.owner, nil); rec.Code != 200 {
							fail(fmt.Sprintf("%s %d %s", step, rec.Code, rec.Body))
						}
					}
				}
			}(dir[0], dir[1])
		}
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("%d of 96 steps failed, first: %s", len(failures), failures[0])
	}
	if n := h.qtyAt(t, p.ID, stock.LocCodeTransit); n != 0 {
		t.Fatalf("transit holds %s after every transfer was received", n)
	}
	if a := h.available(t, p.ID, nil); a != q(601) { // 602 received, 1 written off
		t.Fatalf("available = %s", a)
	}
}

func mustTransferID(t *testing.T, body []byte) string {
	t.Helper()
	var tr stock.Transfer
	mustJSON(t, body, &tr)
	return tr.ID.String()
}

// Branch scope (B2): a CTG manager requests into CTG (not into MAIN), cannot dispatch MAIN's goods, receives into CTG;
// a MAIN manager dispatches but cannot receive into CTG; each sees the transfers that touch their branch; a cashier
// reads but does not move stock.
func TestBranchTransferScope(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagTransfers, true)
	ctg := h.ctgBranch(t)
	syl := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet"}, 201)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	p := h.product(t, "TR-SCOPE", 100, nil)
	h.receive(t, p.ID, 10, 1000, nil)
	h.receive(t, p.ID, 10, 1000, syl.DefaultWarehouseID)
	ctgMgr := h.env.BranchToken(t, []string{"branch_manager"}, ctg.ID)
	mainMgr := h.env.BranchToken(t, []string{"branch_manager"}, mainBranch)
	cashier := h.env.BranchToken(t, []string{"cashier"}, ctg.ID)
	lines := []map[string]any{{"product_id": p.ID, "qty": 2}}

	problem(t, h, "POST", "/v1/stock/transfers", ctgMgr, map[string]any{"source_branch_id": ctg.ID, "destination_branch_id": mainBranch,
		"lines": lines}, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/transfers", cashier, map[string]any{"source_branch_id": mainBranch, "destination_branch_id": ctg.ID,
		"lines": lines}, 403, "")
	tr := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", ctgMgr, map[string]any{"source_branch_id": mainBranch,
		"destination_branch_id": ctg.ID, "lines": lines}, 201)
	path := "/v1/stock/transfers/" + tr.ID.String()
	problem(t, h, "POST", path+"/dispatch", ctgMgr, nil, 403, "branch_forbidden")
	call[stock.Transfer](t, h, "POST", path+"/dispatch", mainMgr, nil, 200)
	problem(t, h, "POST", path+"/receive", mainMgr, nil, 403, "branch_forbidden")
	problem(t, h, "POST", path+"/cancel", ctgMgr, nil, 403, "branch_forbidden") // in transit: only the source takes it back
	call[stock.Transfer](t, h, "POST", path+"/receive", ctgMgr, nil, 200)

	// a SYL → MAIN transfer touches neither CTG nor its manager
	sylTr := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", h.owner, map[string]any{"source_branch_id": syl.ID,
		"destination_branch_id": mainBranch, "lines": lines}, 201)
	problem(t, h, "GET", "/v1/stock/transfers/"+sylTr.ID.String(), ctgMgr, nil, 403, "branch_forbidden")
	call[stock.Transfer](t, h, "GET", "/v1/stock/transfers/"+sylTr.ID.String(), mainMgr, nil, 200)
	call[stock.Transfer](t, h, "GET", path, cashier, nil, 200)
	if l := call[pageOf[stock.Transfer]](t, h, "GET", "/v1/stock/transfers", ctgMgr, nil, 200); len(l.Data) != 1 || l.Data[0].ID != tr.ID {
		t.Fatalf("CTG manager sees %+v", l.Data)
	}
	if l := call[pageOf[stock.Transfer]](t, h, "GET", "/v1/stock/transfers", mainMgr, nil, 200); len(l.Data) != 2 {
		t.Fatalf("MAIN manager sees %d transfers, want both", len(l.Data))
	}
	problem(t, h, "GET", "/v1/stock/transfers?branch_id="+syl.ID.String(), ctgMgr, nil, 403, "branch_forbidden")
	// a requested transfer is cancelled by either side
	req := call[stock.Transfer](t, h, "POST", "/v1/stock/transfers", ctgMgr, map[string]any{"source_branch_id": mainBranch,
		"destination_branch_id": ctg.ID, "lines": lines}, 201)
	call[stock.Transfer](t, h, "POST", "/v1/stock/transfers/"+req.ID.String()+"/cancel", mainMgr, nil, 200)
}
