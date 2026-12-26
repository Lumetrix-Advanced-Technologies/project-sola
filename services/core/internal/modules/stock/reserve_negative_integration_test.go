package stock_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// A reservation with AllowNegative (a POS register that sells past its stock, public beta track B3) holds what the
// stock cannot cover and its commit takes the quant below zero, while the tenant's allow_negative_stock stays off: a
// plain reservation of the same product is still refused, and the flag is the reservation's own (kept on revive).
func TestReserveAllowNegativePerReservation(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "NEG-1", 500, nil)
	h.receive(t, p.ID, 2, 100, nil)
	inv := h.inventory(t)
	wid := h.main.ID
	line := []contracts.ReserveLine{{ProductID: p.ID, WarehouseID: &wid, Qty: q(3)}}

	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "plain", Lines: line}); !apperr.HasCode(err, "insufficient_stock") {
		t.Fatalf("a plain reservation past the stock: %v, want insufficient_stock", err)
	}
	res, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "pos:counter", Lines: line, AllowNegative: true})
	must.NoErr(t, err, "reserve past the stock with AllowNegative")
	if len(res.Lines) == 0 {
		t.Fatalf("reservation without lines: %+v", res)
	}
	must.NoErr(t, inv.Commit(ctx, h.env.Tenant, "pos:counter"), "commit past the stock")
	on, reserved := h.quantTotals(t, p.ID)
	if on != q(-1) || reserved != 0 {
		t.Fatalf("quants on=%s reserved=%s, want -1/0", on, reserved)
	}
	// the tenant's setting is untouched: the next plain sale of the product is refused
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "plain-2", Lines: []contracts.ReserveLine{{ProductID: p.ID,
		WarehouseID: &wid, Qty: q(1)}}}); !apperr.HasCode(err, "insufficient_stock") {
		t.Fatalf("a plain reservation below zero: %v, want insufficient_stock", err)
	}

	// released and revived: the flag follows the latest request
	h.receive(t, p.ID, 5, 100, nil) // on hand 4
	_, err = inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "again", Lines: []contracts.ReserveLine{{ProductID: p.ID,
		WarehouseID: &wid, Qty: q(6)}}, AllowNegative: true})
	must.NoErr(t, err)
	must.NoErr(t, inv.Release(ctx, h.env.Tenant, "again"))
	if _, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "again", Lines: []contracts.ReserveLine{{ProductID: p.ID,
		WarehouseID: &wid, Qty: q(6)}}}); !apperr.HasCode(err, "insufficient_stock") {
		t.Fatalf("a revived reservation without AllowNegative: %v, want insufficient_stock", err)
	}
}
