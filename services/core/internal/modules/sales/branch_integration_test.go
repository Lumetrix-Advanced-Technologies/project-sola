package sales_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeBranches is stock's Branches port as sales sees it (public beta, track B1).
type fakeBranches struct {
	byID map[uuid.UUID]contracts.Branch
	def  contracts.Branch
}

func (f *fakeBranches) ListBranches(context.Context, uuid.UUID) ([]contracts.Branch, error) {
	out := []contracts.Branch{f.def}
	for _, b := range f.byID {
		if !b.IsDefault && b.ArchivedAt == nil {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeBranches) GetBranch(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Branch, error) {
	b, ok := f.byID[id]
	if !ok {
		return contracts.Branch{}, contracts.ErrBranchNotFound
	}
	return b, nil
}

func (f *fakeBranches) DefaultBranch(context.Context, uuid.UUID) (contracts.Branch, error) {
	return f.def, nil
}

// Every order belongs to a branch: the default branch when none is named (also when stock's port is absent, under
// the deterministic id every module backfills to), the named one otherwise, whose default warehouse the lines ship
// from; the branch rides on the order, its events and the snapshot, and /orders filters by it.
func TestOrdersCarryTheirBranch(t *testing.T) {
	h := setup(t)
	tid := h.env.Tenant
	def := contracts.DefaultBranchID(tid)

	// no Branches port at all (sales' own test build): the default branch's deterministic id
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if o.BranchID != def {
		t.Fatalf("order branch without the port = %s, want %s", o.BranchID, def)
	}
	if o.Lines[0].WarehouseID != nil {
		t.Fatalf("a default-branch line kept stock's own warehouse choice, got %v", o.Lines[0].WarehouseID)
	}
	ev := h.events(t, o.ID.String())
	if len(ev) == 0 || ev[0].Data["branch_id"] != def.String() {
		t.Fatalf("sales.order.created without branch_id: %v", ev)
	}
	if snap, ok := ev[0].Data["snapshot"].(map[string]any); !ok || snap["branch_id"] != def.String() {
		t.Fatalf("snapshot without branch_id: %v", ev[0].Data["snapshot"])
	}

	// the port present: a named branch is checked and its default warehouse ships the lines
	ctgWH := uuid.New()
	ctg := contracts.Branch{ID: uuid.New(), Code: "CTG", Name: "Chattogram", DefaultWarehouseID: &ctgWH}
	gone := time.Now()
	old := contracts.Branch{ID: uuid.New(), Code: "OLD", Name: "Closed outlet", ArchivedAt: &gone}
	mainWH := uuid.New()
	fb := &fakeBranches{def: contracts.Branch{ID: def, Code: "MAIN", IsDefault: true, DefaultWarehouseID: &mainWH},
		byID: map[uuid.UUID]contracts.Branch{ctg.ID: ctg, old.ID: old}}
	fb.byID[def] = fb.def
	ports.Replace[contracts.Branches](h.env.Deps.Ports, fb)

	body := orderBody(ln(h.panjabi.ID, "2"), ln(h.saree.ID, "1"))
	body["branch_id"] = ctg.ID
	body["submit"] = true
	o2 := h.create(t, body)
	if o2.BranchID != ctg.ID {
		t.Fatalf("order branch = %s, want CTG %s", o2.BranchID, ctg.ID)
	}
	for _, l := range o2.Lines {
		if l.WarehouseID == nil || *l.WarehouseID != ctgWH {
			t.Fatalf("CTG order line ships from %v, want the branch warehouse %s", l.WarehouseID, ctgWH)
		}
	}
	// the hold went to the branch's warehouse
	h.inv.mu.Lock()
	res := h.inv.res["order:"+o2.ID.String()]
	h.inv.mu.Unlock()
	if res == nil {
		t.Fatal("no reservation for the CTG order")
	}
	for _, l := range res.lines {
		if l.WarehouseID == nil || *l.WarehouseID != ctgWH {
			t.Fatalf("reserved at %v, want %s", l.WarehouseID, ctgWH)
		}
	}
	// a default-branch order with the port present keeps stock's own choice (nil warehouse)
	o3 := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if o3.BranchID != def || o3.Lines[0].WarehouseID != nil {
		t.Fatalf("default-branch order = branch %s warehouse %v", o3.BranchID, o3.Lines[0].WarehouseID)
	}
	// an explicit line warehouse wins over the branch default
	body = orderBody(map[string]any{"product_id": h.panjabi.ID, "qty": "1", "warehouse_id": mainWH})
	body["branch_id"] = ctg.ID
	o4 := h.create(t, body)
	if o4.Lines[0].WarehouseID == nil || *o4.Lines[0].WarehouseID != mainWH {
		t.Fatalf("explicit warehouse lost: %v", o4.Lines[0].WarehouseID)
	}

	// unknown and archived branches are refused
	body = orderBody(ln(h.panjabi.ID, "1"))
	body["branch_id"] = uuid.New()
	rec := h.do(t, "POST", "/orders", "sales", body)
	if rec.Code != 400 {
		t.Fatalf("unknown branch: %d %s", rec.Code, rec.Body)
	}
	body["branch_id"] = old.ID
	rec = h.do(t, "POST", "/orders", "sales", body)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "branch_archived" {
		t.Fatalf("archived branch: %d %s", rec.Code, rec.Body)
	}

	// the filter
	rec = h.do(t, "GET", "/orders?branch_id="+ctg.ID.String(), "sales", nil)
	testkit.Status(t, rec, 200)
	page := testkit.JSON[struct{ Data []sales.Order }](t, rec)
	if len(page.Data) != 2 {
		t.Fatalf("CTG orders = %d, want 2", len(page.Data))
	}
	for _, x := range page.Data {
		if x.BranchID != ctg.ID {
			t.Fatalf("order %s in the CTG list has branch %s", x.Number, x.BranchID)
		}
	}
	rec = h.do(t, "GET", "/orders?branch_id="+def.String(), "sales", nil)
	testkit.Status(t, rec, 200)
	if n := len(testkit.JSON[struct{ Data []sales.Order }](t, rec).Data); n != 2 {
		t.Fatalf("default-branch orders = %d, want 2", n)
	}
	rec = h.do(t, "GET", "/orders?branch_id=nope", "sales", nil)
	testkit.Status(t, rec, 400)

	// replacing the lines of a branch order keeps shipping them from the branch
	rec = h.do(t, "PUT", "/orders/"+o2.ID.String()+"/lines", "sales", map[string]any{"lines": []any{ln(h.panjabi.ID, "1")}, "version": o2.Version})
	testkit.Status(t, rec, 200)
	o2b := testkit.JSON[sales.Order](t, rec)
	if o2b.Lines[0].WarehouseID == nil || *o2b.Lines[0].WarehouseID != ctgWH {
		t.Fatalf("replaced line ships from %v, want %s", o2b.Lines[0].WarehouseID, ctgWH)
	}
}
