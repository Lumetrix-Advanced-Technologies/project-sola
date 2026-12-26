package stock_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestCatalogFeed: the till's catalogue feed (contracts.CatalogFeed, B4) pages the sellable products in (updated_at, id)
// order with their price and the warehouse's availability, then sends only what changed: a product written since (an
// archived one too, unsellable), the stock that moved since, and whether a price event asks for a full sync.
func TestCatalogFeed(t *testing.T) {
	h := newHarness(t)
	feed, ok := h.catalog(t).(contracts.CatalogFeed)
	if !ok {
		t.Fatal("stock's Catalog does not implement contracts.CatalogFeed")
	}
	a := h.product(t, "FEED-A", 500, map[string]any{"barcode": "8941000000017"})
	h.env.Clock.Advance(time.Minute)
	b := h.product(t, "FEED-B", 700, nil)
	h.env.Clock.Advance(time.Minute)
	tpl := h.product(t, "FEED-T", 900, map[string]any{"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}})
	h.receive(t, a.ID, 4, 25000, nil)

	// a full sync, one product a page: the variant, never its template; prices and availability at MAIN
	var got []contracts.CatalogItem
	req := contracts.CatalogChangesRequest{WarehouseID: h.main.ID, Limit: 1}
	for {
		page, err := feed.CatalogChanges(ctx, h.env.Tenant, req)
		must.NoErr(t, err)
		got = append(got, page.Items...)
		if !page.More {
			break
		}
		last := page.Items[len(page.Items)-1]
		req.AfterUpdatedAt, req.AfterID = last.UpdatedAt, last.Product.ID
	}
	skus := map[string]contracts.CatalogItem{}
	for _, it := range got {
		skus[it.Product.SKU] = it
	}
	if len(got) != 3 || skus["FEED-T"].Product.ID != uuid.Nil || !skus["FEED-A"].Sellable || skus["FEED-A"].Available != qty.Int(4) ||
		skus["FEED-A"].Quote.Price.Minor != 50000 || skus["FEED-A"].Product.Barcode != "8941000000017" || skus["FEED-B"].Available != 0 {
		t.Fatalf("full sync = %+v", skus)
	}
	if v := tpl.Variants[0]; skus[v.SKU].Product.ParentID == nil || *skus[v.SKU].Product.ParentID != tpl.ID {
		t.Fatalf("the variant of the template: %+v", skus[v.SKU])
	}

	// a delta: B archived (unsellable), A's stock moved (listed with its availability), nothing about pricing
	since := h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	testkit.Status(t, h.env.Do(t, "DELETE", "/v1/stock/products/"+b.ID.String(), h.owner, nil), 200)
	h.receive(t, a.ID, 2, 25000, nil)
	page, err := feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: h.main.ID, Since: &since})
	must.NoErr(t, err)
	if len(page.Items) != 1 || page.Items[0].Product.ID != b.ID || page.Items[0].Sellable || page.PricingChanged {
		t.Fatalf("delta items = %+v (pricing changed %v)", page.Items, page.PricingChanged)
	}
	if len(page.Stock) != 1 || page.Stock[a.ID] != qty.Int(6) {
		t.Fatalf("delta stock = %v", page.Stock)
	}

	// a price event written since: the caller syncs everything again
	since = h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	call[map[string]any](t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "feed_flash", "name": "Flash",
		"kind": "flash", "starts_at": since.Add(24 * time.Hour), "ends_at": since.Add(48 * time.Hour), "percent_off_bps": 1000,
		"scope": "product", "product_id": a.ID}, 201)
	if page, err = feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: h.main.ID, Since: &since}); err != nil {
		t.Fatal(err)
	}
	if !page.PricingChanged || len(page.Items) != 0 {
		t.Fatalf("after a price event: %+v", page)
	}
	// it begins later: a sync after its start asks for everything again too, and prices it
	since = since.Add(23 * time.Hour)
	h.env.Clock.Set(since.Add(2 * time.Hour))
	if page, err = feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: h.main.ID, Since: &since}); err != nil {
		t.Fatal(err)
	}
	if !page.PricingChanged {
		t.Fatal("an event that began since the last sync asks for a full sync")
	}
	full, err := feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: h.main.ID})
	must.NoErr(t, err)
	for _, it := range full.Items {
		if it.Product.ID == a.ID && it.Quote.Price.Minor != 45000 {
			t.Fatalf("A during the flash sale = %+v", it.Quote)
		}
		if it.Product.ID == b.ID {
			t.Fatal("a full sync lists no archived product")
		}
	}
}
