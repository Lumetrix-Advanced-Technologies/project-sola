package stock_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Port methods for owletly connect (connect_ports.go).
func TestConnectPortsAvailableManyAndCreateProduct(t *testing.T) {
	h := newHarness(t)
	a := h.product(t, "AM-1", 100, nil)
	b := h.product(t, "AM-2", 100, nil)
	h.receive(t, a.ID, 7, 5000, nil)
	h.receive(t, b.ID, 3, 5000, nil)
	inv := h.inventory(t)
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "t:1", Lines: []contracts.ReserveLine{{ProductID: a.ID, Qty: q(2)}}}); err != nil {
		t.Fatal(err)
	}
	ghost := uuid.New()
	got, err := inv.AvailableMany(ctx, h.env.Tenant, []uuid.UUID{a.ID, b.ID, ghost, a.ID}, nil)
	must.NoErr(t, err)
	if got[a.ID] != q(5) || got[b.ID] != q(3) || len(got) != 2 {
		t.Fatalf("available many %v", got)
	}
	if got, _ := inv.AvailableMany(ctx, h.env.Tenant, nil, nil); len(got) != 0 {
		t.Fatal("empty input")
	}
	// warehouse filter matches Available
	if w, _ := inv.AvailableMany(ctx, h.env.Tenant, []uuid.UUID{a.ID}, &h.main.ID); w[a.ID] != h.available(t, a.ID, &h.main.ID) {
		t.Fatal("warehouse filter")
	}

	cat := h.catalog(t)
	p, err := cat.CreateProduct(ctx, h.env.Tenant, contracts.NewProduct{SKU: "SHOP-TEE-1", Name: "Imported tee", Barcode: "8901234567890",
		BasePrice: money.BDT(99000), Images: []string{"https://cdn.example.com/tee.jpg"}, Attributes: map[string]string{"source": "shopify"}})
	must.NoErr(t, err)
	if p.SKU != "SHOP-TEE-1" || !p.Tracked || p.BasePrice.Minor != 99000 || p.Barcode != "8901234567890" || p.Type != contracts.ProductStockable {
		t.Fatalf("created %+v", p)
	}
	if _, err := cat.CreateProduct(ctx, h.env.Tenant, contracts.NewProduct{SKU: "SHOP-TEE-1", Name: "dup", BasePrice: money.BDT(1)}); err == nil || apperr.From(err).Kind == apperr.KindInternal {
		t.Fatalf("duplicate sku: %v", err)
	}
}
