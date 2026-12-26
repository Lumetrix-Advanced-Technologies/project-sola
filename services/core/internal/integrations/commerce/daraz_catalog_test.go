package commerce

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestDarazCatalogInventoryAndStatus(t *testing.T) {
	var pqPayloads []string
	failSku := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/products/get":
			return `{"code":"0","data":{"total_products":"3","products":[` + mustJSON(json.RawMessage(darazProductJSON(t))) + `]}}`
		case "/product/item/get":
			if c.Params.Get("seller_sku") == "NEW-1" {
				return `{"type":"ISV","code":"207","message":"E207: SKU not exist","request_id":"r"}`
			}
			return darazFixture(t, "product_item_get.json")
		case "/product/update", "/product/deactivate":
			return `{"code":"0","data":{},"request_id":"r"}`
		case "/product/price_quantity/update":
			pqPayloads = append(pqPayloads, c.Form.Get("payload"))
			if failSku != "" && strings.Contains(c.Form.Get("payload"), failSku) {
				return `{"type":"ISV","code":"501","message":"E501: Update product failed","request_id":"r","detail":[{"field":"SkuId","message":"SKU not found","sku_id":"` + failSku + `"}]}`
			}
			return `{"code":"0","data":{},"request_id":"r"}`
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 1})
	if err != nil || !pg.HasMore || pg.Next != "1" || len(pg.Items) != 1 {
		t.Fatalf("listings %+v %v", pg, err)
	}
	l := pg.Items[0]
	if l.ExternalID != "5001" || l.Status != ListingActive || len(l.Images) != 2 || len(l.Variants) != 2 || l.Variants[0].ExternalID != "5001:1001" ||
		l.Variants[0].Price != money.BDT(120000) || l.Variants[1].Price != money.BDT(110000) || l.Variants[1].CompareAt == nil ||
		*l.Variants[1].CompareAt != money.BDT(130000) || *l.Variants[0].Available != 4 || l.Variants[0].Options["size"] != "M" {
		t.Fatalf("listing %+v", l)
	}
	if q := d.find("/products/get")[0].Params; q.Get("filter") != "all" || q.Get("limit") != "1" || q.Get("offset") != "0" {
		t.Fatalf("products request %v", q)
	}

	ups := make([]InventoryUpdate, 0, 25)
	for i := 0; i < 24; i++ {
		ups = append(ups, InventoryUpdate{ExternalVariantID: "5001:" + strconv.Itoa(2000+i), Available: int64(i)})
	}
	ups = append(ups, InventoryUpdate{ExternalVariantID: "5001:1001", LocationID: "dhaka-wh", Available: -1})
	res, err := p.SetInventory(context.Background(), ups)
	if err != nil || len(res) != 25 || len(pqPayloads) != 2 {
		t.Fatalf("inventory %v %v (%d calls)", res, err, len(pqPayloads))
	}
	if !strings.Contains(pqPayloads[0], "<Sku><ItemId>5001</ItemId><SkuId>2000</SkuId><Quantity>0</Quantity></Sku>") ||
		strings.Count(pqPayloads[0], "<Sku>") != 20 || strings.Count(pqPayloads[1], "<Sku>") != 5 ||
		!strings.Contains(pqPayloads[1], "<MultiWarehouseInventories><MultiWarehouseInventory><WarehouseCode>dhaka-wh</WarehouseCode><Quantity>0</Quantity></MultiWarehouseInventory></MultiWarehouseInventories>") {
		t.Fatalf("payloads %v", pqPayloads)
	}
	failSku = "2003"
	res, err = p.SetInventory(context.Background(), ups[:5])
	if err != nil || res[3].Error == "" || !res[3].Permanent || res[0].Error == "" || res[0].Permanent {
		t.Fatalf("partial failure %+v %v", res, err)
	}
	failSku = ""

	seven := int64(7)
	compare := money.BDT(130000)
	got, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-pj", Title: "Cotton panjabi & co", Description: "Eid <b>collection</b>",
		Variants: []VariantInput{{SKU: "PJ-01", Price: money.BDT(125000), Quantity: &seven}, {SKU: "PJ-01-L", Price: money.BDT(110000), CompareAt: &compare}}})
	if err != nil || got.ExternalID != "5001" {
		t.Fatalf("upsert %+v %v", got, err)
	}
	up := d.find("/product/update")[0].Form.Get("payload")
	if !strings.Contains(up, "<ItemId>5001</ItemId>") || !strings.Contains(up, "<name>Cotton panjabi &amp; co</name>") ||
		!strings.Contains(up, "<description>Eid &lt;b&gt;collection&lt;/b&gt;</description>") ||
		!strings.Contains(up, "<Sku><SkuId>1001</SkuId><SellerSku>PJ-01</SellerSku><price>1250.00</price></Sku>") ||
		!strings.Contains(up, "<Sku><SkuId>1004</SkuId><SellerSku>PJ-01-L</SellerSku><price>1300.00</price><special_price>1100.00</special_price></Sku>") ||
		strings.Contains(up, "PrimaryCategory") {
		t.Fatalf("update payload %s", up)
	}
	if last := pqPayloads[len(pqPayloads)-1]; !strings.Contains(last, "<ItemId>5001</ItemId><SkuId>1001</SkuId><Quantity>7</Quantity>") {
		t.Fatalf("initial quantity %s", last)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "New", Variants: []VariantInput{{SKU: "NEW-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_category_required") {
		t.Fatalf("create: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{ExternalID: "5001", Title: "x", Variants: []VariantInput{{SKU: "PJ-09", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_variation_missing") {
		t.Fatalf("new variation: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{ExternalID: "5001", Title: "x", Variants: []VariantInput{{SKU: "PJ-01", Price: money.New(100, "PKR")}}}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}

	must.NoErr(t, p.SetListingStatus(context.Background(), "5001", ListingPaused))
	if b := d.find("/product/deactivate")[0].Form.Get("apiRequestBody"); b != "<Request><Product><ItemId>5001</ItemId></Product></Request>" {
		t.Fatalf("deactivate %s", b)
	}
	must.NoErr(t, p.SetListingStatus(context.Background(), "5001", ListingActive))
	ups2 := d.find("/product/update")
	if b := ups2[len(ups2)-1].Form.Get("payload"); !strings.Contains(b, "<SkuId>1004</SkuId><SellerSku>PJ-01-L</SellerSku><Status>active</Status>") {
		t.Fatalf("activate %s", b)
	}
}

func darazProductJSON(t *testing.T) string {
	var env map[string]any
	_ = json.Unmarshal([]byte(darazFixture(t, "product_item_get.json")), &env)
	prod := env["data"].(map[string]any)
	var imgs []string
	_ = json.Unmarshal([]byte(prod["images"].(string)), &imgs)
	prod["images"] = imgs // GetProducts returns a real array (GetProductItem a JSON string)
	return mustJSON(prod)
}

func TestDarazFulfillment(t *testing.T) {
	itemStatus := "pending"
	tracking := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/order/items/get":
			var env map[string]any
			_ = json.Unmarshal([]byte(darazFixture(t, "orders_items_get.json")), &env)
			items := env["data"].([]any)[0].(map[string]any)["order_items"].([]any)
			for _, it := range items[:2] {
				it.(map[string]any)["status"] = itemStatus
				it.(map[string]any)["tracking_code"] = tracking
			}
			return mustJSON(map[string]any{"code": "0", "data": items})
		case "/order/rts":
			return `{"code":"0","data":{"order_items":[{"order_item_id":"411234567890001","purchase_order_id":"1","purchase_order_number":"A"}]},"request_id":"r"}`
		case "/order/fulfill/pack":
			return darazFixture(t, "fulfill_pack.json")
		case "/order/package/rts":
			return darazFixture(t, "package_rts.json")
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	// the seller's own courier: ready to ship with its tracking number
	f, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123", Carrier: "Pathao", TrackingNumber: "PTH-1"})
	if err != nil || f.TrackingNumber != "PTH-1" || f.ByChannel {
		t.Fatalf("own courier %+v %v", f, err)
	}
	rts := d.find("/order/rts")[0].Form
	if rts.Get("delivery_type") != "dropship" || rts.Get("order_item_ids") != "[411234567890001,411234567890002]" || rts.Get("shipment_provider") != "Pathao" ||
		rts.Get("tracking_number") != "PTH-1" {
		t.Fatalf("rts %v", rts)
	}
	// Daraz logistics: pack (TFS, Daraz allocates the carrier) then ready-to-ship the package
	f, err = p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123"})
	if err != nil || f.ExternalID != "FP0225117" || f.TrackingNumber != "DEX-BD-7788" || f.Carrier != "Daraz Express" || !f.ByChannel {
		t.Fatalf("daraz logistics %+v %v", f, err)
	}
	var pack map[string]any
	_ = json.Unmarshal([]byte(d.find("/order/fulfill/pack")[0].Form.Get("packReq")), &pack)
	if mustJSON(pack) != `{"delivery_type":"dropship","pack_order_list":[{"order_id":"211234567890123","order_item_list":["411234567890001","411234567890002"]}],"shipping_allocate_type":"TFS"}` {
		t.Fatalf("packReq %v", pack)
	}
	if b := d.find("/order/package/rts")[0].Form.Get("readyToShipReq"); b != `{"packages":[{"package_id":"FP0225117"}]}` {
		t.Fatalf("readyToShipReq %s", b)
	}
	// a retry finds the items ready to ship and sends nothing
	itemStatus, tracking = "ready_to_ship", "DEX-BD-7788"
	packs := len(d.find("/order/fulfill/pack"))
	f, err = p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123"})
	if err != nil || f.TrackingNumber != "DEX-BD-7788" || len(d.find("/order/fulfill/pack")) != packs {
		t.Fatalf("retry %+v %v", f, err)
	}
	if _, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123", TrackingNumber: "X-1"}); !apperr.HasCode(err, "nothing_to_fulfil") {
		t.Fatalf("nothing left: %v", err)
	}
}

// A product that is not on Daraz yet is created when the listing names its Daraz category: images are migrated to
// Daraz first (/image/migrate), then /product/create carries PrimaryCategory, Images, the category attributes and
// the SKU attributes (Lazada-family CreateProduct XML payload).
func TestDarazCreateProductWithCategory(t *testing.T) {
	var migrated []string
	created := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/product/item/get":
			if c.Params.Get("item_id") == "7007" && created != "" {
				return `{"code":"0","data":{"item_id":7007,"primary_category":10002019,"attributes":{"name":"Clay cup set","brand":"Dhaka Clay"},` +
					`"skus":[{"SkuId":9901,"SellerSku":"CUP-4","quantity":5,"price":780.0,"Status":"active","Images":["https://static-01.daraz.com.bd/p/a.jpg"]}],` +
					`"status":"Active","images":["https://static-01.daraz.com.bd/p/a.jpg"]},"request_id":"r"}`
			}
			return `{"code":"0","data":{},"request_id":"r"}` // not on Daraz yet
		case "/image/migrate":
			p := c.Form.Get("payload")
			migrated = append(migrated, p)
			return `{"code":"0","data":{"image":{"hash_code":"h1","url":"https://static-01.daraz.com.bd/p/a.jpg"}},"request_id":"r"}`
		case "/product/create":
			created = c.Form.Get("payload")
			return `{"code":"0","data":{"item_id":7007,"sku_list":[{"shop_sku":"7007_BD-9901","seller_sku":"CUP-4","sku_id":9901}]},"request_id":"r"}`
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	five := int64(5)
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-cup", Title: "Clay cup set", Description: "Four <cups>",
		Category: "10002019", Attributes: map[string]string{"brand": "Dhaka Clay", "warranty_type": "No Warranty", "Bad Key!": "dropped"},
		Images: []Image{{URL: "https://cdn.owletly.test/cup.jpg"}, {URL: "http://insecure.example/x.jpg"}},
		Variants: []VariantInput{{SKU: "CUP-4", Price: money.BDT(78000), Quantity: &five,
			Attributes: map[string]string{"package_weight": "1.2", "package_length": "20", "package_width": "20", "package_height": "12"}}}})
	if err != nil || l.ExternalID != "7007" || len(l.Variants) != 1 {
		t.Fatalf("created %+v %v", l, err)
	}
	if len(migrated) != 1 || !strings.Contains(migrated[0], "<Url>https://cdn.owletly.test/cup.jpg</Url>") {
		t.Fatalf("migrated %v (https images only)", migrated)
	}
	for _, want := range []string{"<PrimaryCategory>10002019</PrimaryCategory>", "<Image>https://static-01.daraz.com.bd/p/a.jpg</Image>",
		"<name>Clay cup set</name>", "<description>Four &lt;cups&gt;</description>", "<brand>Dhaka Clay</brand>", "<warranty_type>No Warranty</warranty_type>",
		"<Sku><SellerSku>CUP-4</SellerSku><quantity>5</quantity><price>780.00</price><package_height>12</package_height><package_length>20</package_length>" +
			"<package_weight>1.2</package_weight><package_width>20</package_width></Sku>"} {
		if !strings.Contains(created, want) {
			t.Fatalf("create payload lacks %s: %s", want, created)
		}
	}
	if strings.Contains(created, "Bad Key") || strings.Count(created, "<brand>") != 1 {
		t.Fatalf("attributes not sanitised: %s", created)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Category: "electronics", Images: []Image{{URL: "https://a/b.jpg"}},
		Variants: []VariantInput{{SKU: "X-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_category_invalid") {
		t.Fatalf("non-numeric category: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Category: "123", Variants: []VariantInput{{SKU: "X-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_image_required") {
		t.Fatalf("no image: %v", err)
	}
}
