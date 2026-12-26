package commerce

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func TestShopifyUpsertListingAndInventory(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	g.on("owletlyShop", func(shopifyCall) string { return shopifyShopBDT })
	g.on("owletlyVariantBySku", func(c shopifyCall) string {
		if c.Vars["query"] != `sku:"TS-M"` {
			t.Errorf("sku lookup %v", c.Vars)
		}
		return `{"data":{"productVariants":{"nodes":[]}}}`
	})
	g.on("owletlyProductSet", func(shopifyCall) string {
		return `{"data":{"productSet":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	g.on("owletlyProduct", func(shopifyCall) string {
		return `{"data":{"shop":{"currencyCode":"BDT"},"product":{"id":"gid://shopify/Product/6001","title":"Cotton tee","descriptionHtml":"Soft","status":"ACTIVE","updatedAt":"2026-12-04T06:00:00Z","onlineStoreUrl":null,
			"media":{"nodes":[]},"variants":{"nodes":[
			{"id":"gid://shopify/ProductVariant/7001","sku":"TS-M","barcode":null,"title":"M","price":"1200.00","compareAtPrice":null,"inventoryQuantity":0,"selectedOptions":[{"name":"Size","value":"M"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8001"}},
			{"id":"gid://shopify/ProductVariant/7003","sku":"TS-L","barcode":null,"title":"L","price":"1200.00","compareAtPrice":"1500.00","inventoryQuantity":0,"selectedOptions":[{"name":"Size","value":"L"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8003"}}]}}}}`
	})
	g.on("owletlyPrimaryLocation", func(shopifyCall) string { return `{"data":{"location":{"id":"gid://shopify/Location/24826418"}}}` })
	g.on("owletlySetQuantities", func(shopifyCall) string {
		return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":{"reason":"Inventory correction"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clk)
	seven, zero := int64(7), int64(0)
	compare := money.BDT(150000)
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-1", Title: "Cotton tee", Description: "Soft <cotton>\nBD made",
		Images: []Image{{URL: "https://cdn.example.com/tee.jpg"}, {URL: "http://insecure.example.com/x.jpg"}},
		Variants: []VariantInput{{Ref: "var-m", SKU: "TS-M", Options: map[string]string{"Size": "M"}, Price: money.BDT(120000), Quantity: &seven},
			{Ref: "var-l", SKU: "TS-L", Options: map[string]string{"Size": "L"}, Price: money.BDT(120000), CompareAt: &compare, Quantity: &zero}}})
	if err != nil {
		t.Fatal(err)
	}
	if l.ExternalID != "gid://shopify/Product/6001" || len(l.Variants) != 2 || l.Variants[1].CompareAt == nil || *l.Variants[1].CompareAt != money.BDT(150000) ||
		l.Variants[0].InventoryItemID != "gid://shopify/InventoryItem/8001" {
		t.Fatalf("listing %+v", l)
	}
	ps := g.last("owletlyProductSet")
	if !strings.Contains(ps.Query, "productSet(synchronous: true") {
		t.Fatalf("productSet query %s", ps.Query)
	}
	in := ps.Vars["input"].(map[string]any)
	js, _ := json.Marshal(in)
	for _, want := range []string{`"title":"Cotton tee"`, `"status":"ACTIVE"`, `"descriptionHtml":"Soft \u0026lt;cotton\u0026gt;\u003cbr\u003eBD made"`,
		`"productOptions":[{"name":"Size","values":[{"name":"M"},{"name":"L"}]}]`, `"optionValues":[{"name":"M","optionName":"Size"}]`,
		`"sku":"TS-M"`, `"price":"1200.00"`, `"compareAtPrice":"1500.00"`, `"inventoryItem":{"tracked":true}`,
		`{"key":"ref","namespace":"owletly","type":"single_line_text_field","value":"prod-1"}`,
		`"files":[{"alt":"","contentType":"IMAGE","originalSource":"https://cdn.example.com/tee.jpg"}]`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("productSet input lacks %s:\n%s", want, js)
		}
	}
	sq := g.last("owletlySetQuantities")
	if !strings.Contains(sq.Query, "@idempotent(key: $idempotencyKey)") {
		t.Fatalf("inventorySetQuantities without @idempotent: %s", sq.Query)
	}
	if k, _ := sq.Vars["idempotencyKey"].(string); !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(k) {
		t.Fatalf("idempotency key %q", k)
	}
	sin := sq.Vars["input"].(map[string]any)
	qs := sin["quantities"].([]any)
	q0 := qs[0].(map[string]any)
	if sin["name"] != "available" || sin["reason"] != "correction" || !strings.HasPrefix(sin["referenceDocumentUri"].(string), "owletly://stock-sync/") ||
		len(qs) != 2 || q0["inventoryItemId"] != "gid://shopify/InventoryItem/8001" || q0["locationId"] != "gid://shopify/Location/24826418" ||
		q0["quantity"] != float64(7) {
		t.Fatalf("set quantities %v", sin)
	}
	if v, present := q0["changeFromQuantity"]; !present || v != nil {
		t.Fatalf("changeFromQuantity must be sent as null (owletly leads stock): %v", q0)
	}

	// a refused item is reported permanent; the rest of the (atomic) batch is sent again
	calls := 0
	g.on("owletlySetQuantities", func(c shopifyCall) string {
		calls++
		if calls == 1 {
			return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":null,"userErrors":[{"field":["input","quantities","1","inventoryItemId"],"message":"The specified inventory item could not be found.","code":"INVALID_INVENTORY_ITEM"}]}}}`
		}
		if n := len(c.Vars["input"].(map[string]any)["quantities"].([]any)); n != 3 {
			t.Errorf("resend carries %d quantities, want 3", n)
		}
		return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":{"reason":"correction"},"userErrors":[]}}}`
	})
	g.on("owletlyInventoryItems", func(c shopifyCall) string {
		return `{"data":{"nodes":[{"id":"gid://shopify/ProductVariant/7003","inventoryItem":{"id":"gid://shopify/InventoryItem/8003"}},null]}}`
	})
	res, err := p.SetInventory(context.Background(), []InventoryUpdate{
		{ExternalVariantID: "gid://shopify/ProductVariant/7001", InventoryItemID: "gid://shopify/InventoryItem/8001", Available: 4},
		{ExternalVariantID: "gid://shopify/ProductVariant/7999", InventoryItemID: "gid://shopify/InventoryItem/8999", Available: 1},
		{ExternalVariantID: "gid://shopify/ProductVariant/7003", Available: -3},                                           // item id resolved through nodes(); never negative
		{ExternalVariantID: "gid://shopify/ProductVariant/7404", Available: 2},                                            // unknown variant
		{ExternalVariantID: "gid://shopify/ProductVariant/7001", InventoryItemID: "8001", LocationID: "77", Available: 1}, // explicit location
	})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Error != "" || res[1].Error == "" || !res[1].Permanent || res[2].Error != "" || res[2].Available != 0 ||
		!res[3].Permanent || res[4].Error != "" {
		t.Fatalf("results %+v", res)
	}
	last := g.last("owletlySetQuantities").Vars["input"].(map[string]any)["quantities"].([]any)
	if loc := last[2].(map[string]any)["locationId"]; loc != "gid://shopify/Location/77" {
		t.Fatalf("explicit location %v", loc)
	}

	// prices in another currency are refused; a retried create updates the product it already made
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: "X", Price: money.New(100, "USD")}}}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}
	g.on("owletlyVariantBySku", func(c shopifyCall) string {
		return `{"data":{"productVariants":{"nodes":[{"sku":"TS-M","product":{"id":"gid://shopify/Product/6001"}}]}}}`
	})
	g.on("owletlyProductUpdate", func(shopifyCall) string {
		return `{"data":{"productUpdate":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	g.on("owletlyVariantsUpdate", func(shopifyCall) string {
		return `{"data":{"productVariantsBulkUpdate":{"productVariants":[],"userErrors":[]}}}`
	})
	sets := g.count("owletlyProductSet")
	if _, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-1", Title: "Cotton tee v2",
		Variants: []VariantInput{{SKU: "TS-M", Options: map[string]string{"Size": "M"}, Price: money.BDT(110000)}}}); err != nil {
		t.Fatal(err)
	}
	if g.count("owletlyProductSet") != sets {
		t.Fatal("a retried create made a second product")
	}
	vu := g.last("owletlyVariantsUpdate").Vars
	if vu["productId"] != "gid://shopify/Product/6001" || !strings.Contains(mustJSON(vu["variants"]), `"id":"gid://shopify/ProductVariant/7001"`) ||
		!strings.Contains(mustJSON(vu["variants"]), `"price":"1100.00"`) {
		t.Fatalf("variants update %v", vu)
	}
	if g.last("owletlyProductUpdate").Vars["product"].(map[string]any)["title"] != "Cotton tee v2" {
		t.Fatal("product title not updated")
	}

	g.on("owletlyProductStatus", func(c shopifyCall) string {
		return `{"data":{"productUpdate":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	if err := p.SetListingStatus(context.Background(), "6001", ListingPaused); err != nil {
		t.Fatal(err)
	}
	if st := g.last("owletlyProductStatus").Vars["product"].(map[string]any); st["status"] != "DRAFT" || st["id"] != "gid://shopify/Product/6001" {
		t.Fatalf("pause %v", st)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestShopifyFulfillmentIsIdempotent(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	existing := `[]`
	g.on("owletlyFulfillmentOrders", func(c shopifyCall) string {
		return `{"data":{"order":{"fulfillments":` + existing + `,"fulfillmentOrders":{"nodes":[
			{"id":"gid://shopify/FulfillmentOrder/1","status":"OPEN","lineItems":{"nodes":[
				{"id":"gid://shopify/FulfillmentOrderLineItem/11","remainingQuantity":2,"lineItem":{"id":"gid://shopify/LineItem/9001"}},
				{"id":"gid://shopify/FulfillmentOrderLineItem/12","remainingQuantity":1,"lineItem":{"id":"gid://shopify/LineItem/9004"}}]}},
			{"id":"gid://shopify/FulfillmentOrder/2","status":"CLOSED","lineItems":{"nodes":[]}}]}}}}`
	})
	g.on("owletlyFulfil", func(c shopifyCall) string {
		return `{"data":{"fulfillmentCreate":{"fulfillment":{"id":"gid://shopify/Fulfillment/3009","status":"SUCCESS","displayStatus":"FULFILLED","createdAt":"2026-12-04T06:00:00Z",
			"trackingInfo":[{"company":"Pathao","number":"PTH123","url":"https://merchant.pathao.com/tracking?consignment_id=PTH123"}]},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clk)
	in := FulfillmentInput{ExternalOrderID: "gid://shopify/Order/1001", Carrier: "Pathao", TrackingNumber: "PTH123",
		TrackingURL: "https://merchant.pathao.com/tracking?consignment_id=PTH123", NotifyCustomer: true, Ref: "owletly:o1"}
	f, err := p.CreateFulfillment(context.Background(), in)
	if err != nil || f.ExternalID != "gid://shopify/Fulfillment/3009" || f.TrackingNumber != "PTH123" || f.Status != "shipped" {
		t.Fatalf("fulfillment %+v %v", f, err)
	}
	fv := g.last("owletlyFulfil").Vars["fulfillment"].(map[string]any)
	if mustJSON(fv["lineItemsByFulfillmentOrder"]) != `[{"fulfillmentOrderId":"gid://shopify/FulfillmentOrder/1"}]` || fv["notifyCustomer"] != true ||
		mustJSON(fv["trackingInfo"]) != `{"company":"Pathao","number":"PTH123","url":"https://merchant.pathao.com/tracking?consignment_id=PTH123"}` {
		t.Fatalf("fulfillmentCreate input %v", fv)
	}
	// a subset of lines lists them explicitly
	in.LineIDs, in.TrackingNumber = []string{"9004"}, "PTH124"
	if _, err := p.CreateFulfillment(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(g.last("owletlyFulfil").Vars["fulfillment"].(map[string]any)["lineItemsByFulfillmentOrder"]); got !=
		`[{"fulfillmentOrderId":"gid://shopify/FulfillmentOrder/1","fulfillmentOrderLineItems":[{"id":"gid://shopify/FulfillmentOrderLineItem/12","quantity":1}]}]` {
		t.Fatalf("partial: %s", got)
	}
	// a retry finds the fulfillment with the same tracking number and creates nothing
	existing = `[{"id":"gid://shopify/Fulfillment/3009","status":"SUCCESS","displayStatus":"IN_TRANSIT","createdAt":"2026-12-04T06:00:00Z","trackingInfo":[{"company":"Pathao","number":"PTH123","url":null}]}]`
	n := g.count("owletlyFulfil")
	in.LineIDs, in.TrackingNumber = nil, "PTH123"
	f, err = p.CreateFulfillment(context.Background(), in)
	if err != nil || f.ExternalID != "gid://shopify/Fulfillment/3009" || g.count("owletlyFulfil") != n {
		t.Fatalf("retry %+v %v", f, err)
	}
}

func TestShopifyListListings(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyProducts", func(c shopifyCall) string {
		if !strings.Contains(c.Query, "sortKey: ID") || c.Vars["query"] != "updated_at:>='2026-12-01T00:00:00Z'" || c.Vars["after"] != "cur-1" {
			t.Errorf("products request %v", c.Vars)
		}
		return `{"data":{"shop":{"currencyCode":"BDT"},"products":{"pageInfo":{"hasNextPage":true,"endCursor":"cur-2"},"nodes":[
			{"id":"gid://shopify/Product/6001","title":"Cotton tee","descriptionHtml":"<p>Soft</p>","status":"UNLISTED","updatedAt":"2026-12-03T10:00:00Z",
			 "onlineStoreUrl":"https://dhaka-threads.com/products/tee","media":{"nodes":[{"image":{"url":"https://cdn.shopify.com/tee.jpg","altText":"tee"}},{}]},
			 "variants":{"nodes":[{"id":"gid://shopify/ProductVariant/7001","sku":"TS-M","barcode":"8901234567890","title":"Default Title","price":"1200.00",
			   "compareAtPrice":"1500.00","inventoryQuantity":4,"selectedOptions":[{"name":"Title","value":"Default Title"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8001"}}]}}]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pg, err := p.ListListings(context.Background(), ListingQuery{Cursor: "cur-1", Limit: 10, UpdatedSince: &since})
	if err != nil || !pg.HasMore || pg.Next != "cur-2" || len(pg.Items) != 1 {
		t.Fatalf("listings %+v %v", pg, err)
	}
	l := pg.Items[0]
	v := l.Variants[0]
	if l.Status != ListingPaused || len(l.Images) != 1 || l.URL != "https://dhaka-threads.com/products/tee" || v.Price != money.BDT(120000) ||
		v.CompareAt == nil || *v.CompareAt != money.BDT(150000) || v.Options != nil || v.Barcode != "8901234567890" || *v.Available != 4 ||
		v.InventoryItemID != "gid://shopify/InventoryItem/8001" {
		t.Fatalf("listing %+v", l)
	}
}
