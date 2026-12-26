package stock_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// contracts.PurchaseOrders (beta C9 review): one PO with the branch of the warehouse it is received into, in the
// tenant's own transaction; another workspace's id and an unknown id are not found.
func TestPurchaseOrdersPort(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	p := h.product(t, "POP-1", 900, nil)
	ctg := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Chattogram"}, 201)
	po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Agrabad Supply",
		"warehouse_id": ctg.DefaultWarehouseID, "lines": []map[string]any{{"product_id": p.ID, "qty": 3, "unit_cost_minor": 50000}}}, 201)
	main := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Dhaka Supply",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "unit_cost_minor": 50000}}}, 201)
	pos, err := ports.Get[contracts.PurchaseOrders](h.env.Deps.Ports)
	must.NoErr(t, err)
	got, err := pos.GetPurchaseOrder(ctx, h.env.Tenant, po.ID)
	must.NoErr(t, err)
	if got.ID != po.ID || got.Number != po.Number || got.State != contracts.POStateDraft || got.Origin != "manual" ||
		got.WarehouseID != *ctg.DefaultWarehouseID || got.BranchID != ctg.ID || got.Currency != "BDT" || got.TotalMinor != 150000 {
		t.Fatalf("po = %+v, branch %s", got, ctg.ID)
	}
	if got, err := pos.GetPurchaseOrder(ctx, h.env.Tenant, main.ID); err != nil || got.BranchID != contracts.DefaultBranchID(h.env.Tenant) {
		t.Fatalf("main po = %+v %v", got, err)
	}
	other := testkit.NewTenant(t, h.env.DB)
	for _, c := range []struct {
		tenant, id uuid.UUID
	}{{other, po.ID}, {h.env.Tenant, uuid.New()}} {
		if _, err := pos.GetPurchaseOrder(ctx, c.tenant, c.id); !apperr.IsNotFound(err) || !errors.Is(err, contracts.ErrPurchaseOrderNotFound) {
			t.Fatalf("%v: %v, want not found", c, err)
		}
	}
}
