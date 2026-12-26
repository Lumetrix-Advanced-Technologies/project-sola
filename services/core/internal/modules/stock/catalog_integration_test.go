package stock_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestCatalogCRUDVariantsCodesAndLookup(t *testing.T) {
	h := newHarness(t)
	cat := call[stock.Category](t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "winter", "name": "Winter Wear",
		"name_bn": "শীতের পোশাক"}, 201)
	problem(t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "winter", "name": "dup"}, 409, "")

	hood := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{
		"sku": "dt-hood-001", "name": "Fleece Hoodie", "name_bn": "ফ্লিস হুডি", "category_id": cat.ID, "list_price_minor": 185000,
		"cost_minor": 105000, "codes": []string{"a2"}, "active_months": []int{11, 12, 1, 2}, "off_season_behavior": "show_off_price",
		"off_season_price_minor": 129000, "barcode": "2001000000017",
		"variants": []map[string]any{
			{"attributes": map[string]string{"size": "M", "color": "Black"}, "codes": []string{"A2-M-BLK"}},
			{"attributes": map[string]string{"size": "L", "color": "Black"}, "list_price_minor": 189000},
		}}, 201)
	if hood.SKU != "DT-HOOD-001" || len(hood.Variants) != 2 || hood.VariantCount != 2 || !hood.IsSeasonal ||
		hood.OffSeasonBehavior != contracts.OffSeasonPrice || hood.CategoryName != "Winter Wear" {
		t.Fatalf("product = %+v", hood.Product)
	}
	bySKU := map[string]stock.Product{}
	for _, v := range hood.Variants {
		bySKU[v.SKU] = v
	}
	vM, vL := bySKU["DT-HOOD-001-M-BLACK"], bySKU["DT-HOOD-001-L-BLACK"]
	if vM.ListPriceMinor != 185000 || vL.ListPriceMinor != 189000 || vM.ParentID == nil || *vM.ParentID != hood.ID {
		t.Fatalf("variants = %+v", hood.Variants)
	}
	if n := len(h.outbox(t, stock.EvtProductCreated)); n != 3 {
		t.Fatalf("%d product.created events", n)
	}

	// lookup by live code (case/space/# insensitive), variant code and barcode
	for _, code := range []string{"a2", " #A2 ", "A2"} {
		got := call[stock.Product](t, h, "GET", "/v1/stock/lookup?code="+url.QueryEscape(code), h.owner, nil, 200)
		if got.ID != hood.ID {
			t.Fatalf("lookup %q = %s", code, got.SKU)
		}
	}
	if got := call[stock.Product](t, h, "GET", "/v1/stock/lookup?code=a2-m-blk", h.owner, nil, 200); got.ID != vM.ID {
		t.Fatal("variant code lookup")
	}
	if got := call[stock.Product](t, h, "GET", "/v1/stock/barcodes/2001000000017", h.owner, nil, 200); got.ID != hood.ID {
		t.Fatal("barcode lookup")
	}
	pc, err := h.catalog(t).GetProductByCode(ctx, h.env.Tenant, "a2")
	if err != nil || pc.ID != hood.ID || pc.NameBN != "ফ্লিস হুডি" || pc.VariantCount != 2 {
		t.Fatalf("port lookup = %+v %v", pc, err)
	}
	vs, err := h.catalog(t).ListVariants(ctx, h.env.Tenant, hood.ID)
	if err != nil || len(vs) != 2 {
		t.Fatalf("port variants = %d %v", len(vs), err)
	}
	// codes are unique per tenant
	problem(t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "X-1", "name": "x", "list_price_minor": 100,
		"codes": []string{"A2"}}, 409, "")
	// set codes replaces the list
	call[stock.ProductDetail](t, h, "PUT", "/v1/stock/products/"+hood.ID.String()+"/codes", h.owner, map[string]any{"codes": []string{"W1", "a2"}}, 200)
	if got := call[stock.Product](t, h, "GET", "/v1/stock/lookup?code=W1", h.owner, nil, 200); got.ID != hood.ID {
		t.Fatal("new code")
	}

	// add a variant later; patch the template with optimistic locking and propagation
	xl := call[stock.Product](t, h, "POST", "/v1/stock/products/"+hood.ID.String()+"/variants", h.owner,
		map[string]any{"attributes": map[string]string{"size": "XL", "color": "Maroon"}}, 201)
	if xl.SKU != "DT-HOOD-001-XL-MAROON" {
		t.Fatalf("added variant = %s", xl.SKU)
	}
	cur := call[stock.ProductDetail](t, h, "GET", "/v1/stock/products/"+hood.ID.String(), h.owner, nil, 200)
	problem(t, h, "PATCH", "/v1/stock/products/"+hood.ID.String(), h.owner, map[string]any{"version": cur.Version + 5, "name": "x"}, 409, "")
	upd := call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+hood.ID.String(), h.owner, map[string]any{
		"version": cur.Version, "list_price_minor": 195000, "active_months": []int{10, 11, 12, 1, 2}}, 200)
	if upd.ListPriceMinor != 195000 || len(upd.ActiveMonths) != 5 {
		t.Fatalf("patched = %+v", upd.Product)
	}
	after := call[stock.Product](t, h, "GET", "/v1/stock/products/"+vM.ID.String(), h.owner, nil, 200)
	other := call[stock.Product](t, h, "GET", "/v1/stock/products/"+vL.ID.String(), h.owner, nil, 200)
	if after.ListPriceMinor != 195000 || len(after.ActiveMonths) != 5 || other.ListPriceMinor != 189000 {
		t.Fatalf("propagation: M=%d/%v L=%d (L had its own price and must keep it)", after.ListPriceMinor, after.ActiveMonths, other.ListPriceMinor)
	}
	if len(h.outbox(t, stock.EvtPriceRuleChanged)) == 0 {
		t.Fatal("season change must publish stock.price_rule.changed")
	}

	// archive frees codes; restore
	call[stock.Product](t, h, "DELETE", "/v1/stock/products/"+hood.ID.String(), h.owner, nil, 200)
	problem(t, h, "GET", "/v1/stock/lookup?code=W1", h.owner, nil, 404, "")
	if len(h.outbox(t, stock.EvtProductArchived)) == 0 {
		t.Fatal("archive event")
	}
	call[stock.Product](t, h, "POST", "/v1/stock/products/"+hood.ID.String()+"/restore", h.owner, nil, 200)

	// list + pagination
	for i := 0; i < 3; i++ {
		h.product(t, "PG-"+string(rune('A'+i)), 100, nil)
	}
	page1 := call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products?limit=2", h.owner, nil, 200)
	if len(page1.Data) != 2 || page1.NextCursor == nil {
		t.Fatalf("page1 = %d %v", len(page1.Data), page1.NextCursor)
	}
	page2 := call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products?limit=2&cursor="+url.QueryEscape(*page1.NextCursor), h.owner, nil, 200)
	if len(page2.Data) == 0 || page2.Data[0].ID == page1.Data[1].ID {
		t.Fatal("cursor did not advance")
	}

	// RBAC: viewer reads; sales cannot manage products; warehouse can (stock.*)
	call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products", h.env.Token(t, "viewer"), nil, 200)
	problem(t, h, "POST", "/v1/stock/products", h.env.Token(t, "viewer"), map[string]any{"sku": "V-1", "name": "v", "list_price_minor": 1}, 403, "")
	problem(t, h, "POST", "/v1/stock/products", h.env.Token(t, "sales"), map[string]any{"sku": "V-1", "name": "v", "list_price_minor": 1}, 403, "")
	call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.env.Token(t, "warehouse"), map[string]any{"sku": "V-1", "name": "v",
		"list_price_minor": 1}, 201)
	problem(t, h, "GET", "/v1/stock/products", "", nil, 401, "")

	// validation is reported per field
	problem(t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "bad sku", "name": "", "list_price_minor": -1}, 400, "validation_failed")
	problem(t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "U-1", "name": "u", "list_price_minor": 1, "nope": 1}, 400, "")
}

func TestBulkImport(t *testing.T) {
	h := newHarness(t)
	call[stock.Category](t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "saree", "name": "Saree"}, 201)
	body := map[string]any{"products": []map[string]any{
		{"sku": "IMP-1", "name": "Taant Saree", "list_price_minor": 285000, "category_code": "saree", "codes": []string{"S1"}},
		{"sku": "IMP-2", "name": "Bad", "list_price_minor": -5},
		{"sku": "IMP-3", "name": "Panjabi", "list_price_minor": 245000, "variants": []map[string]any{
			{"attributes": map[string]string{"size": "40"}}, {"attributes": map[string]string{"size": "42"}}}},
	}}
	dry := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"products": body["products"], "dry_run": true}, 200)
	if dry.Created != 2 || dry.Failed != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	if got := call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products", h.owner, nil, 200); len(got.Data) != 0 {
		t.Fatal("dry run wrote products")
	}
	res := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, body, 200)
	if res.Created != 2 || res.Failed != 1 || res.Rows[1].Status != "error" || res.Rows[1].Error == nil {
		t.Fatalf("import = %+v", res)
	}
	// re-import: existing SKUs are skipped unless update_existing
	again := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"products": []map[string]any{
		{"sku": "imp-1", "name": "Taant Saree (new)", "list_price_minor": 299000}}}, 200)
	if again.Skipped != 1 {
		t.Fatalf("re-import = %+v", again)
	}
	upd := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"update_existing": true,
		"products": []map[string]any{{"sku": "imp-1", "name": "Taant Saree (new)", "list_price_minor": 299000}}}, 200)
	if upd.Updated != 1 {
		t.Fatalf("update = %+v", upd)
	}
	p, err := h.catalog(t).GetProductBySKU(ctx, h.env.Tenant, "IMP-1")
	if err != nil || p.BasePrice.Minor != 299000 || p.Name != "Taant Saree (new)" || p.Category != "Saree" {
		t.Fatalf("updated = %+v %v", p, err)
	}
}

func TestPriceEventsAndQuotes(t *testing.T) {
	h := newHarness(t)
	panjabi := call[stock.Category](t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "panjabi", "name": "Panjabi"}, 201)
	p := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "PNJ-1", "name": "Eid Panjabi",
		"category_id": panjabi.ID, "list_price_minor": 245000, "variants": []map[string]any{{"attributes": map[string]string{"size": "40"}}}}, 201)
	v40 := p.Variants[0]
	d := func(y int, m time.Month, day int) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, clock.Dhaka) }
	eid := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.env.Token(t, "admin"), map[string]any{"code": "eid_ul_fitr_2027",
		"name": "Eid ul-Fitr 2027", "kind": "festival", "starts_at": d(2027, 2, 26), "ends_at": d(2027, 3, 13), "percent_off_bps": 1500,
		"scope": "category", "category_id": panjabi.ID, "priority": 10}, 201)
	// overlapping event for the same scope target at the same priority → 409 (EXCLUDE constraint)
	problem(t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "eid_dup", "name": "dup", "kind": "flash",
		"starts_at": d(2027, 3, 1), "ends_at": d(2027, 3, 2), "percent_off_bps": 500, "scope": "category", "category_id": panjabi.ID,
		"priority": 10}, 409, "")
	// same window at another priority is fine; a product-scoped fixed price with higher priority wins
	call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "pnj_flash", "name": "Panjabi flash",
		"kind": "flash", "starts_at": d(2027, 3, 1), "ends_at": d(2027, 3, 2), "price_minor": 199000, "scope": "product",
		"product_id": p.ID, "priority": 20}, 201)
	// marketers / sales cannot edit pricing
	problem(t, h, "POST", "/v1/stock/price-events", h.env.Token(t, "sales"), map[string]any{}, 403, "")

	quote := func(id uuid.UUID, at string) contracts.Quote {
		return call[contracts.Quote](t, h, "GET", "/v1/stock/quote?product_id="+id.String()+"&at="+url.QueryEscape(at), h.owner, nil, 200)
	}
	if q := quote(v40.ID, "2027-01-15"); q.Rule != contracts.RuleBase || q.Price.Minor != 245000 {
		t.Fatalf("before Eid = %+v", q)
	}
	if q := quote(v40.ID, "2027-03-05"); q.Rule != "event:eid_ul_fitr_2027" || q.Price.Minor != 208300 || q.ListPrice.Minor != 245000 ||
		q.EventName == "" {
		t.Fatalf("Eid = %+v", q) // 245000 × 0.85 = 208250 → rounded to ৳1 (event_price_rounding_minor 100) = 208300
	}
	if q := quote(v40.ID, "2027-03-01T10:00:00+06:00"); q.Rule != "event:pnj_flash" || q.Price.Minor != 199000 {
		t.Fatalf("flash = %+v", q)
	}
	// the event ends at local midnight (Asia/Dhaka): 2027-03-12T18:30Z is 00:30 on the 13th in Dhaka → over
	if q := quote(v40.ID, "2027-03-12T18:30:00Z"); q.Rule != contracts.RuleBase {
		t.Fatalf("after Eid (Dhaka midnight) = %+v", q)
	}
	// port quote agrees with HTTP
	pq, err := h.catalog(t).QuotePrice(ctx, h.env.Tenant, v40.ID, d(2027, 3, 5))
	if err != nil || pq.Price.Minor != 208300 {
		t.Fatalf("port quote = %+v %v", pq, err)
	}
	// editing / deleting events publishes stock.price_rule.changed
	call[stock.PriceEvent](t, h, "PATCH", "/v1/stock/price-events/"+eid.ID.String(), h.owner, map[string]any{"percent_off_bps": 2000}, 200)
	if q := quote(v40.ID, "2027-03-05"); q.Price.Minor != 196000 {
		t.Fatalf("after edit = %+v", q)
	}
	h.env.Do(t, "DELETE", "/v1/stock/price-events/"+eid.ID.String(), h.owner, nil)
	if q := quote(v40.ID, "2027-03-05"); q.Rule != contracts.RuleBase {
		t.Fatalf("after delete = %+v", q)
	}
	changes := h.outbox(t, stock.EvtPriceRuleChanged)
	if len(changes) < 3 {
		t.Fatalf("%d price_rule.changed events", len(changes))
	}
	// listing active events
	active := call[pageOf[stock.PriceEvent]](t, h, "GET", "/v1/stock/price-events?active_at=2027-03-01T10:00:00%2B06:00", h.owner, nil, 200)
	if len(active.Data) != 1 || active.Data[0].Code != "pnj_flash" {
		t.Fatalf("active events = %+v", active.Data)
	}
}

func TestSeasonalQuotesInTenantTimezone(t *testing.T) {
	h := newHarness(t)
	mk := func(sku, behavior string, months []int, off any) stock.ProductDetail {
		body := map[string]any{"sku": sku, "name": sku, "list_price_minor": 165000, "active_months": months, "off_season_behavior": behavior}
		if off != nil {
			body["off_season_price_minor"] = off
		}
		return call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, body, 201)
	}
	rain := mk("RAIN", "hide", []int{6, 7, 8, 9}, nil)
	thermal := mk("THERM", "show_off_price", []int{11, 12, 1, 2}, 99000)
	pre := mk("PRE", "pre_order", []int{2, 3}, nil)
	c := h.catalog(t)
	// 2026-05-31T18:30Z is already June 1 in Dhaka → raincoat in season
	at := time.Date(2026, 5, 31, 18, 30, 0, 0, time.UTC)
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, rain.ID, at); !q.Available || q.Rule != contracts.RuleSeason {
		t.Fatalf("raincoat Jun 1 Dhaka = %+v", q)
	}
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, rain.ID, at.Add(-time.Hour)); q.Available || q.Rule != contracts.RuleOffSeason {
		t.Fatalf("raincoat May 31 = %+v", q)
	}
	// a UTC tenant sees May 31 at the same instant
	h.setSettings(t, map[string]any{"pricing_timezone": "UTC"})
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, rain.ID, at); q.Available {
		t.Fatalf("raincoat in UTC tenant = %+v", q)
	}
	h.setSettings(t, map[string]any{"pricing_timezone": "Asia/Dhaka"})
	jul := time.Date(2026, 7, 10, 6, 0, 0, 0, time.UTC)
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, thermal.ID, jul); !q.Available || q.Price.Minor != 99000 || q.Rule != contracts.RuleOffSeason {
		t.Fatalf("thermal in July = %+v", q)
	}
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, thermal.ID, time.Date(2027, 1, 10, 6, 0, 0, 0, time.UTC)); q.Price.Minor != 165000 || q.Rule != contracts.RuleSeason {
		t.Fatalf("thermal in January (wrap-around) = %+v", q)
	}
	if q, _ := c.QuotePrice(ctx, h.env.Tenant, pre.ID, jul); !q.Available || !q.PreOrder || q.Price.Minor != 165000 {
		t.Fatalf("pre-order = %+v", q)
	}
	// HTTP quote preview defaults to now and accepts dates in the tenant zone
	q := call[contracts.Quote](t, h, "GET", "/v1/stock/products/"+rain.ID.String()+"/quote", h.owner, nil, 200)
	if q.Available { // testkit clock: 2026-11-18 → off season
		t.Fatalf("raincoat now = %+v", q)
	}
	problem(t, h, "GET", "/v1/stock/quote?product_id="+rain.ID.String()+"&at=yesterday", h.owner, nil, 400, "")
}

func TestSearchHybridAndPortBrowse(t *testing.T) {
	h := newHarness(t)
	call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "DT-SAR-001", "name": "Tangail Taant Saree",
		"name_bn": "টাঙ্গাইল তাঁতের শাড়ি", "list_price_minor": 285000, "codes": []string{"A10"}}, 201)
	hood := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "DT-HOOD-001", "name": "Fleece Hoodie",
		"name_bn": "ফ্লিস হুডি", "list_price_minor": 185000, "codes": []string{"A2"},
		"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}, "codes": []string{"A2-M"}}}}, 201)
	h.product(t, "DT-GIFT-001", 100, map[string]any{"type": "service", "name": "Gift Wrapping"})

	search := func(q string) stock.SearchResponse {
		return call[stock.SearchResponse](t, h, "GET", "/v1/stock/search?q="+url.QueryEscape(q), h.owner, nil, 200)
	}
	if r := search("hoodi"); len(r.Data) == 0 || r.Data[0].Product.ID != hood.ID {
		t.Fatalf("typo search = %+v", r)
	}
	if r := search("শাড়ি"); len(r.Data) == 0 || r.Data[0].Product.SKU != "DT-SAR-001" {
		t.Fatalf("bangla search = %+v", r)
	}
	if r := search("a2"); len(r.Data) == 0 || r.Data[0].Product.ID != hood.ID || !r.Data[0].ExactMatch {
		t.Fatalf("code search = %+v", r)
	}
	if r := search("A2-M"); len(r.Data) == 0 || r.Data[0].Product.SKU != "DT-HOOD-001-M" {
		t.Fatalf("variant code search = %+v", r)
	}
	if r := search("hoodie"); r.Data[0].Quote.Price.Minor != 185000 {
		t.Fatalf("search hits carry a quote: %+v", r.Data[0].Quote)
	}
	problem(t, h, "GET", "/v1/stock/search?q=", h.owner, nil, 400, "")

	// embeddings (simulator embedder) → hybrid mode
	var emb stock.EmbedResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionReindexEmbeddings, map[string]any{"force": true}, false), &emb)
	if emb.Embedded != 3 {
		t.Fatalf("embedded = %+v", emb)
	}
	if r := search("warm fleece"); r.Mode != "hybrid" {
		t.Fatalf("mode = %s", r.Mode)
	}
	h.setFlag(t, stock.FlagVectorSearch, false)
	if r := search("fleece"); r.Mode != "trigram" || len(r.Data) == 0 {
		t.Fatalf("flag off: %+v", r)
	}

	// the port: a query searches; an empty query browses sellable leaves (sales' seeder relies on it)
	c := h.catalog(t)
	hits, err := c.SearchProducts(ctx, h.env.Tenant, "taant", 5)
	if err != nil || len(hits) == 0 || hits[0].SKU != "DT-SAR-001" {
		t.Fatalf("port search = %+v %v", hits, err)
	}
	browse, err := c.SearchProducts(ctx, h.env.Tenant, "", 50)
	must.NoErr(t, err)
	var skus []string
	for _, p := range browse {
		skus = append(skus, p.SKU)
	}
	if len(browse) != 2 || skus[0] != "DT-HOOD-001-M" || skus[1] != "DT-SAR-001" {
		t.Fatalf("browse = %v (templates with variants and services excluded, SKU order)", skus)
	}
	cost, err := c.UnitCost(ctx, h.env.Tenant, browse[1].ID)
	if err != nil || cost.Currency != "BDT" {
		t.Fatalf("unit cost = %+v %v", cost, err)
	}
}
