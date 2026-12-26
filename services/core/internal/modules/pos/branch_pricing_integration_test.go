package pos_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func (w *world) flag(key string, on bool) {
	w.t.Helper()
	must.NoErr(w.t, w.env.Deps.Flags.Set(w.ctx, &w.tid, key, on, "test"))
}

// Branch prices across the modules (stock B7): the till's catalogue and the counter sale of a CTG register are priced
// at CTG's branch price and promotion, an order keyed in for CTG (manual) too, while an online order shipped from the
// same branch, and a manual order for MAIN, pay the workspace's price. With the flag off every channel pays the list
// price again.
func TestCounterAndBranchOrdersTakeTheBranchPrice(t *testing.T) {
	w := newWorld(t)
	w.flag(stock.FlagBranchPricing, true)
	a := w.product("BRP-A", 120_000, 10, w.ctg.DefaultWarehouseID)
	w.call("PUT", "/v1/stock/branches/"+w.ctg.ID.String()+"/prices/"+a.String(), w.owner, map[string]any{"price_minor": 99_000}, 200)
	reg := w.register(w.owner, w.ctg, "AGR-1", nil)

	cat := testkit.JSON[pos.Catalogue](t, w.call("GET", "/v1/pos/registers/"+reg.ID.String()+"/catalogue", w.owner, nil, 200))
	var item *pos.CatalogueItem
	for i := range cat.Data {
		if cat.Data[i].ProductID == a {
			item = &cat.Data[i]
		}
	}
	if item == nil || item.PriceMinor != 99_000 || item.ListPriceMinor != 99_000 {
		t.Fatalf("CTG till's catalogue item %+v", item)
	}
	w.open(w.owner, reg, 0)
	sale := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner,
		map[string]any{"client_id": "brp-1", "lines": []any{line(a, 1)}, "payments": []any{cash(99_000)}}, 201))
	if sale.TotalMinor != 99_000 {
		t.Fatalf("counter sale at CTG %+v", sale)
	}

	orders := ports.MustGet[contracts.Orders](w.env.Deps.Ports)
	order := func(ch contracts.Channel, branch uuid.UUID) contracts.OrderSnapshot {
		t.Helper()
		o, err := orders.CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: ch, BranchID: &branch,
			Customer:        contracts.Customer{Name: "Rahim", Phone: "+8801711000111"},
			ShippingAddress: contracts.Address{Line1: "House 1", District: "Chattogram", Division: "Chattogram"},
			Lines:           []contracts.OrderLineInput{{ProductID: a, Qty: qty.Int(1)}}})
		if err != nil {
			t.Fatalf("%s order at %s: %v", ch, branch, err)
		}
		return o
	}
	if o := order(contracts.ChannelManual, w.ctg.ID); o.Lines[0].UnitPrice.Minor != 99_000 {
		t.Fatalf("manual order for CTG priced %d", o.Lines[0].UnitPrice.Minor)
	}
	if o := order(contracts.ChannelWeb, w.ctg.ID); o.Lines[0].UnitPrice.Minor != 120_000 {
		t.Fatalf("web order shipped from CTG priced %d, want the workspace's price", o.Lines[0].UnitPrice.Minor)
	}
	if o := order(contracts.ChannelManual, w.main.ID); o.Lines[0].UnitPrice.Minor != 120_000 {
		t.Fatalf("manual order for MAIN priced %d", o.Lines[0].UnitPrice.Minor)
	}

	// the till syncs, then branch pricing is switched off: no product row, event or branch price changed, so only the
	// switch says prices moved, and the till's next delta must be a full sync at the list price (else every counter sale
	// of A would be refused 422 price_changed and held until the daily full sync); switching back on does the same
	catPath := "/v1/pos/registers/" + reg.ID.String() + "/catalogue"
	priceOf := func(c pos.Catalogue) int64 {
		for _, it := range c.Data {
			if it.ProductID == a {
				return it.PriceMinor
			}
		}
		return -1
	}
	w.env.Clock.Advance(10 * time.Minute)
	synced := testkit.JSON[pos.Catalogue](t, w.call("GET", catPath, w.owner, nil, 200))
	w.env.Clock.Advance(10 * time.Minute)
	delta := func() pos.Catalogue {
		t.Helper()
		return testkit.JSON[pos.Catalogue](t, w.call("GET", catPath+"?updated_since="+url.QueryEscape(synced.AsOf.Format(time.RFC3339Nano)),
			w.owner, nil, 200))
	}
	if d := delta(); d.Full || len(d.Data) != 0 {
		t.Fatalf("nothing changed, yet the delta is full=%v with %d items", d.Full, len(d.Data))
	}
	w.flag(stock.FlagBranchPricing, false)
	if d := delta(); !d.Full || priceOf(d) != 120_000 {
		t.Fatalf("delta after branch pricing was switched off: full=%v, A at %d", d.Full, priceOf(d))
	}
	if o := order(contracts.ChannelManual, w.ctg.ID); o.Lines[0].UnitPrice.Minor != 120_000 {
		t.Fatalf("flag off: manual order for CTG priced %d", o.Lines[0].UnitPrice.Minor)
	}
	w.env.Clock.Advance(10 * time.Minute)
	synced = testkit.JSON[pos.Catalogue](t, w.call("GET", catPath, w.owner, nil, 200))
	w.env.Clock.Advance(10 * time.Minute)
	if d := delta(); d.Full {
		t.Fatal("a delta after the switch was synced is full again")
	}
	w.flag(stock.FlagBranchPricing, true)
	if d := delta(); !d.Full || priceOf(d) != 99_000 {
		t.Fatalf("delta after branch pricing was switched on again: full=%v, A at %d", d.Full, priceOf(d))
	}
}

// A transfer with a short count in the books (stock B6): the transfer legs post nothing (one inventory account), the
// shortfall posts Dr inventory write-off / Cr inventory at the dispatched cost under the receiving branch, and the
// inventory account still equals the stock's value.
func TestTransferShortCountInTheBooks(t *testing.T) {
	w := newWorld(t)
	w.flag(stock.FlagTransfers, true)
	a := w.product("TRB-A", 10_000, 10, w.main.DefaultWarehouseID) // cost 5,000 a unit
	w.settle()
	inventory, writeoff := w.balance("1140"), w.balance("6130")
	tr := testkit.JSON[stock.Transfer](t, w.call("POST", "/v1/stock/transfers", w.owner, map[string]any{"source_branch_id": w.main.ID,
		"destination_branch_id": w.ctg.ID, "lines": []map[string]any{{"product_id": a, "qty": 5}}}, 201))
	path := "/v1/stock/transfers/" + tr.ID.String()
	w.call("POST", path+"/dispatch", w.owner, nil, 200)
	w.call("POST", path+"/receive", w.owner, map[string]any{"lines": []map[string]any{{"product_id": a, "qty": 3}}}, 200)
	w.settle()
	if got := w.balance("6130") - writeoff; got != 10_000 {
		t.Fatalf("write-off posted %d, want 2 × 5,000", got)
	}
	if got := inventory - w.balance("1140"); got != 10_000 {
		t.Fatalf("inventory fell by %d, want the 10,000 written off and nothing for the transfer legs", got)
	}
	if n := w.count(`SELECT count(*) FROM books.journal_lines l JOIN books.accounts c ON c.tenant_id = l.tenant_id AND c.id = l.account_id
		WHERE c.code = '6130' AND l.branch_id = $1`, w.ctg.ID); n != 1 {
		t.Fatalf("%d write-off lines under CTG, want 1", n)
	}
	if got := w.available(a, w.ctg.DefaultWarehouseID); got.Whole() != 3 {
		t.Fatalf("CTG has %s", got)
	}
}
