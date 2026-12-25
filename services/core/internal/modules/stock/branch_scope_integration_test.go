package stock_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
)

// Branch-scoped roles (public beta, track B2): a cashier or branch manager of CTG sees CTG's branch, warehouses,
// operations and moves and nothing of MAIN; writes outside CTG are refused with 403 branch_forbidden before anything
// changes; opening a branch is for callers who see every branch. The same isolation the tenant tests prove, one
// level down.
func TestBranchScopedStockIsolation(t *testing.T) {
	h := newHarness(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	ctg := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Chattogram"}, 201)
	p := h.product(t, "SCOPE-1", 500, nil)
	mainOp := h.receive(t, p.ID, 10, 20000, nil)
	ctgOp := h.receive(t, p.ID, 5, 20000, ctg.DefaultWarehouseID)

	cashier := h.env.BranchToken(t, []string{"cashier"}, ctg.ID)
	manager := h.env.BranchToken(t, []string{"branch_manager"}, ctg.ID)

	// branches: only CTG, by list and by id
	bs := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches?include_archived=true", cashier, nil, 200)
	if len(bs.Data) != 1 || bs.Data[0].ID != ctg.ID {
		t.Fatalf("cashier sees branches %+v", bs.Data)
	}
	call[stock.Branch](t, h, "GET", "/v1/stock/branches/"+ctg.ID.String(), cashier, nil, 200)
	problem(t, h, "GET", "/v1/stock/branches/"+mainBranch.String(), cashier, nil, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/branches", manager, map[string]any{"code": "SYL", "name": "Sylhet"}, 403, "branch_forbidden")
	problem(t, h, "PATCH", "/v1/stock/branches/"+mainBranch.String(), manager, map[string]any{"phone": "+8801700000000"}, 403, "branch_forbidden")
	if b := call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), manager, map[string]any{"phone": "+8801811000002"}, 200); b.Phone != "+8801811000002" {
		t.Fatalf("manager's own branch edit = %+v", b)
	}
	// which branch is the default, and which exist, is the workspace's to decide (review fix: a CTG manager could
	// make CTG the default and pull every un-branched order and receipt to it)
	problem(t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), manager, map[string]any{"is_default": true}, 403, "branch_forbidden")
	problem(t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), manager, map[string]any{"archived": true}, 403, "branch_forbidden")
	if b := call[stock.Branch](t, h, "GET", "/v1/stock/branches/"+mainBranch.String(), h.owner, nil, 200); !b.IsDefault {
		t.Fatal("MAIN lost the default to a branch manager")
	}
	if b := call[stock.Branch](t, h, "GET", "/v1/stock/branches/"+ctg.ID.String(), h.owner, nil, 200); b.IsDefault || b.ArchivedAt != nil {
		t.Fatalf("CTG after the refused patches = %+v", b)
	}
	// a credential scoped to no branch at all (a key whose creator lost every branch) is refused, not answered empty
	none := h.env.BranchToken(t, []string{"cashier"})
	problem(t, h, "GET", "/v1/stock/branches", none, nil, 403, "branch_forbidden")
	problem(t, h, "GET", "/v1/stock/warehouses", none, nil, 403, "branch_forbidden")
	problem(t, h, "GET", "/v1/stock/operations", none, nil, 403, "branch_forbidden")

	// warehouses: CTG's only
	ws := call[pageOf[stock.Warehouse]](t, h, "GET", "/v1/stock/warehouses", cashier, nil, 200)
	if len(ws.Data) != 1 || ws.Data[0].ID != *ctg.DefaultWarehouseID {
		t.Fatalf("cashier sees warehouses %+v", ws.Data)
	}
	problem(t, h, "GET", "/v1/stock/warehouses/"+h.main.ID.String(), cashier, nil, 403, "branch_forbidden")
	call[stock.WarehouseDetail](t, h, "GET", "/v1/stock/warehouses/"+ctg.DefaultWarehouseID.String(), cashier, nil, 200)
	problem(t, h, "POST", "/v1/stock/warehouses", manager, map[string]any{"code": "MAIN2", "name": "Second Dhaka", "branch_id": mainBranch}, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/warehouses", manager, map[string]any{"code": "NOBR", "name": "Defaults to MAIN"}, 403, "branch_forbidden")
	ctg2 := call[stock.WarehouseDetail](t, h, "POST", "/v1/stock/warehouses", manager, map[string]any{"code": "CTG2", "name": "Agrabad hub", "branch_id": ctg.ID}, 201)
	problem(t, h, "PATCH", "/v1/stock/warehouses/"+ctg2.ID.String(), manager, map[string]any{"branch_id": mainBranch}, 403, "branch_forbidden")
	problem(t, h, "PATCH", "/v1/stock/warehouses/"+h.main.ID.String(), manager, map[string]any{"name": "Taken"}, 403, "branch_forbidden")
	if all := call[pageOf[stock.Warehouse]](t, h, "GET", "/v1/stock/warehouses", h.owner, nil, 200); len(all.Data) != 3 {
		t.Fatalf("owner sees %d warehouses, want 3", len(all.Data))
	}

	// operations and moves: CTG's only, the MAIN filter refused, MAIN's operation refused by id
	ops := call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations", cashier, nil, 200)
	if len(ops.Data) != 1 || ops.Data[0].ID != ctgOp.ID {
		t.Fatalf("cashier sees operations %+v", ops.Data)
	}
	problem(t, h, "GET", "/v1/stock/operations?branch_id="+mainBranch.String(), cashier, nil, 403, "branch_forbidden")
	call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations?branch_id="+ctg.ID.String(), cashier, nil, 200)
	problem(t, h, "GET", "/v1/stock/operations/"+mainOp.ID.String(), cashier, nil, 403, "branch_forbidden")
	call[stock.Operation](t, h, "GET", "/v1/stock/operations/"+ctgOp.ID.String(), cashier, nil, 200)
	moves := call[pageOf[stock.Move]](t, h, "GET", "/v1/stock/moves", cashier, nil, 200)
	if len(moves.Data) != 1 || moves.Data[0].BranchID != ctg.ID {
		t.Fatalf("cashier sees moves %+v", moves.Data)
	}
	problem(t, h, "GET", "/v1/stock/moves?branch_id="+mainBranch.String(), cashier, nil, 403, "branch_forbidden")
	if all := call[pageOf[stock.Move]](t, h, "GET", "/v1/stock/moves", h.owner, nil, 200); len(all.Data) != 2 {
		t.Fatalf("owner sees %d moves, want 2", len(all.Data))
	}

	// writes: a receipt into MAIN's warehouse is refused and leaves no trace; into CTG it lands
	problem(t, h, "POST", "/v1/stock/moves", manager, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID, "unit_cost_minor": 20000}}}, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/moves", manager, map[string]any{"kind": "receipt", "branch_id": mainBranch, "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "unit_cost_minor": 20000}}}, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/moves", cashier, map[string]any{"kind": "receipt", "branch_id": ctg.ID, "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "unit_cost_minor": 20000}}}, 403, "permission_denied") // a cashier does not move stock
	op := call[stock.Operation](t, h, "POST", "/v1/stock/moves", manager, map[string]any{"kind": "receipt", "branch_id": ctg.ID, "lines": []map[string]any{
		{"product_id": p.ID, "qty": 2, "unit_cost_minor": 20000}}}, 201)
	if op.BranchID != ctg.ID {
		t.Fatalf("manager's receipt branch = %s", op.BranchID)
	}
	if n := len(call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations", h.owner, nil, 200).Data); n != 3 {
		t.Fatalf("operations after the refused receipts = %d, want 3", n)
	}
	if got := h.available(t, p.ID, &h.main.ID); got.String() != "10" {
		t.Fatalf("MAIN stock after a refused receipt = %s, want 10", got)
	}

}
