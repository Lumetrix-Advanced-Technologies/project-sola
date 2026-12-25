package sales_test

import (
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Branch-scoped roles (public beta, track B2): a cashier of CTG reads CTG's orders only (by list, id, number and the
// dashboard's figures; the MAIN filter is refused), a branch manager of CTG takes orders for CTG only and edits CTG's
// only; every refusal is 403 branch_forbidden and changes nothing — not even a crm contact.
func TestBranchScopedOrdersIsolation(t *testing.T) {
	h := setup(t)
	tid := h.env.Tenant
	def := contracts.DefaultBranchID(tid)
	ctgWH, mainWH := uuid.New(), uuid.New()
	ctg := contracts.Branch{ID: uuid.New(), Code: "CTG", Name: "Chattogram", DefaultWarehouseID: &ctgWH}
	fb := &fakeBranches{def: contracts.Branch{ID: def, Code: "MAIN", IsDefault: true, DefaultWarehouseID: &mainWH}, byID: map[uuid.UUID]contracts.Branch{ctg.ID: ctg}}
	fb.byID[def] = fb.def
	ports.Replace[contracts.Branches](h.env.Deps.Ports, fb)

	mainOrder := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["branch_id"] = ctg.ID
	ctgOrder := h.create(t, body)

	cashier := h.env.BranchToken(t, []string{"cashier"}, ctg.ID)
	manager := h.env.BranchToken(t, []string{"branch_manager"}, ctg.ID)
	do := func(method, path, tok string, body any) int {
		t.Helper()
		return h.env.Do(t, method, "/v1/sales"+path, tok, body).Code
	}
	forbidden := func(method, path, tok string, body any) {
		t.Helper()
		rec := h.env.Do(t, method, "/v1/sales"+path, tok, body)
		if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Fatalf("%s %s = %d %s, want 403 branch_forbidden", method, path, rec.Code, rec.Body)
		}
	}

	// reads
	rec := h.env.Do(t, "GET", "/v1/sales/orders", cashier, nil)
	testkit.Status(t, rec, 200)
	page := testkit.JSON[struct{ Data []sales.Order }](t, rec)
	if len(page.Data) != 1 || page.Data[0].ID != ctgOrder.ID {
		t.Fatalf("cashier sees orders %+v", page.Data)
	}
	forbidden("GET", "/orders?branch_id="+def.String(), cashier, nil)
	if c := do("GET", "/orders?branch_id="+ctg.ID.String(), cashier, nil); c != 200 {
		t.Fatalf("own-branch filter: %d", c)
	}
	forbidden("GET", "/orders/"+mainOrder.ID.String(), cashier, nil)
	if c := do("GET", "/orders/"+ctgOrder.ID.String(), cashier, nil); c != 200 {
		t.Fatalf("own order: %d", c)
	}
	forbidden("GET", "/orders/by-number/"+mainOrder.Number, cashier, nil)
	if c := do("GET", "/orders/by-number/"+ctgOrder.Number, cashier, nil); c != 200 {
		t.Fatalf("own order by number: %d", c)
	}

	// the dashboard: the cashier's figures are CTG's (review fix: GET /stats counted the whole workspace above a list
	// narrowed to the branch), the MAIN filter refused, the owner's the workspace's
	rec = h.env.Do(t, "GET", "/v1/sales/stats", cashier, nil)
	testkit.Status(t, rec, 200)
	st := testkit.JSON[sales.Stats](t, rec)
	if st.Today.Orders != 1 || st.Last30Days.Orders != 1 || len(st.BranchIDs) != 1 || st.BranchIDs[0] != ctg.ID {
		t.Fatalf("cashier stats: today %d, 30d %d, branches %v; want CTG's one order", st.Today.Orders, st.Last30Days.Orders, st.BranchIDs)
	}
	var open int64
	for _, b := range st.OpenByStatus {
		open += b.Count
	}
	if open != 1 {
		t.Fatalf("cashier open_by_status counts %d orders, want 1", open)
	}
	forbidden("GET", "/stats?branch_id="+def.String(), cashier, nil)
	if c := do("GET", "/stats?branch_id="+ctg.ID.String(), cashier, nil); c != 200 {
		t.Fatalf("own-branch stats: %d", c)
	}
	st = testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "owner", nil))
	if st.Today.Orders != 2 || st.BranchIDs != nil {
		t.Fatalf("owner stats: today %d, branches %v; want both orders, no branch", st.Today.Orders, st.BranchIDs)
	}
	st = testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats?branch_id="+ctg.ID.String(), "owner", nil))
	if st.Today.Orders != 1 || len(st.BranchIDs) != 1 || st.BranchIDs[0] != ctg.ID {
		t.Fatalf("owner's CTG stats: today %d, branches %v", st.Today.Orders, st.BranchIDs)
	}

	// writes: an order for MAIN (named, or by default) is refused before the customer is touched (review fix: the crm
	// contact was created first); for CTG it lands
	contacts := h.crm.count()
	mainBody := orderBody(ln(h.panjabi.ID, "1"))
	mainBody["branch_id"] = def
	mainBody["customer"] = map[string]any{"name": "Nobody New", "phone": "01711000777"}
	forbidden("POST", "/orders", manager, mainBody)
	forbidden("POST", "/orders", manager, orderBody(ln(h.panjabi.ID, "1")))
	// a quote is refused as create is (review fix of B7: a manual quote without branch_id was priced at MAIN, with
	// MAIN's branch prices and promotions)
	for _, ch := range []string{"manual", "pos", "messenger"} {
		q := orderBody(ln(h.panjabi.ID, "1"))
		q["channel"] = ch
		forbidden("POST", "/quote", manager, q)
		q["branch_id"] = def
		forbidden("POST", "/quote", manager, q)
		q["branch_id"] = ctg.ID
		if rec := h.env.Do(t, "POST", "/v1/sales/quote", manager, q); rec.Code != 200 {
			t.Fatalf("%s quote for CTG = %d %s", ch, rec.Code, rec.Body)
		}
	}
	if n := h.crm.count(); n != contacts {
		t.Fatalf("a refused order created a contact: %d → %d", contacts, n)
	}
	ctgBody := orderBody(ln(h.panjabi.ID, "1"))
	ctgBody["branch_id"] = ctg.ID
	rec = h.env.Do(t, "POST", "/v1/sales/orders", manager, ctgBody)
	testkit.Status(t, rec, 201)
	if o := testkit.JSON[sales.Order](t, rec); o.BranchID != ctg.ID {
		t.Fatalf("manager's order branch = %s", o.BranchID)
	}
	forbidden("PATCH", "/orders/"+mainOrder.ID.String(), manager, map[string]any{"notes": "taken over"})
	forbidden("POST", "/orders/"+mainOrder.ID.String()+"/cancel", manager, map[string]any{"reason": "no"})
	if c := do("PATCH", "/orders/"+ctgOrder.ID.String(), manager, map[string]any{"notes": "ours"}); c != 200 {
		t.Fatalf("own order edit: %d", c)
	}
	// nothing changed on the MAIN order
	if got := h.get(t, mainOrder.ID); got.Notes != mainOrder.Notes || got.Status != mainOrder.Status || got.Version != mainOrder.Version {
		t.Fatalf("MAIN order changed: %+v", got)
	}
	// the owner still sees both
	rec = h.do(t, "GET", "/orders", "owner", nil)
	if n := len(testkit.JSON[struct{ Data []sales.Order }](t, rec).Data); n != 3 {
		t.Fatalf("owner sees %d orders, want 3", n)
	}
}

// TestBranchScopedReturnsIsolation: returns follow their order's branch (review fix of B2: GET /returns and
// /returns/{id} joined the order but never checked it, so a CTG cashier read MAIN's return with its number, refund and
// lines, and listed every branch's returns). Its own harness: the orders it delivers would move the counts above.
func TestBranchScopedReturnsIsolation(t *testing.T) {
	h := setup(t)
	tid := h.env.Tenant
	def := contracts.DefaultBranchID(tid)
	ctgWH, mainWH := uuid.New(), uuid.New()
	ctg := contracts.Branch{ID: uuid.New(), Code: "CTG", Name: "Chattogram", DefaultWarehouseID: &ctgWH}
	fb := &fakeBranches{def: contracts.Branch{ID: def, Code: "MAIN", IsDefault: true, DefaultWarehouseID: &mainWH}, byID: map[uuid.UUID]contracts.Branch{ctg.ID: ctg}}
	fb.byID[def] = fb.def
	ports.Replace[contracts.Branches](h.env.Deps.Ports, fb)
	cashier := h.env.BranchToken(t, []string{"cashier"}, ctg.ID)
	do := func(method, path, tok string, body any) int {
		t.Helper()
		return h.env.Do(t, method, "/v1/sales"+path, tok, body).Code
	}
	forbidden := func(method, path, tok string, body any) {
		t.Helper()
		rec := h.env.Do(t, method, "/v1/sales"+path, tok, body)
		if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Fatalf("%s %s = %d %s, want 403 branch_forbidden", method, path, rec.Code, rec.Body)
		}
	}
	var rec *httptest.ResponseRecorder

	delivered := func(branchID *uuid.UUID) sales.Order { // only a delivered order can be returned
		t.Helper()
		body := submitted(orderBody(ln(h.panjabi.ID, "1")))
		if branchID != nil {
			body["branch_id"] = *branchID
		}
		o := h.create(t, body)
		testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
		testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
		return o
	}
	mkReturn := func(orderID uuid.UUID) sales.Return {
		t.Helper()
		rec := h.do(t, "POST", "/returns", "owner", map[string]any{"order_id": orderID, "reason": "damaged"})
		testkit.Status(t, rec, 201)
		return testkit.JSON[sales.Return](t, rec)
	}
	mainRet, ctgRet := mkReturn(delivered(nil).ID), mkReturn(delivered(&ctg.ID).ID)
	forbidden("GET", "/returns/"+mainRet.ID.String(), cashier, nil)
	if c := do("GET", "/returns/"+ctgRet.ID.String(), cashier, nil); c != 200 {
		t.Fatalf("own branch's return: %d", c)
	}
	rec = h.env.Do(t, "GET", "/v1/sales/returns", cashier, nil)
	testkit.Status(t, rec, 200)
	rets := testkit.JSON[struct{ Data []sales.Return }](t, rec)
	if len(rets.Data) != 1 || rets.Data[0].ID != ctgRet.ID || rets.Data[0].BranchID != ctg.ID {
		t.Fatalf("cashier sees returns %+v, want CTG's one", rets.Data)
	}
	if all := testkit.JSON[struct{ Data []sales.Return }](t, h.do(t, "GET", "/returns", "owner", nil)); len(all.Data) != 2 {
		t.Fatalf("owner sees %d returns, want both", len(all.Data))
	}

}
