package stock_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestSeedDemoTenant runs the seeder twice (idempotent) and checks the demo "Dhaka Threads Ltd." looks alive.
func TestSeedDemoTenant(t *testing.T) {
	h := newHarness(t) // testkit clock: 2026-11-18 10:00 Dhaka
	seeder := h.mod.(module.Seeder)
	for i := 0; i < 2; i++ {
		if err := seeder.Seed(ctx, h.env.Deps.ForModule(stock.ModuleID), h.env.Tenant); err != nil {
			t.Fatalf("seed run %d: %v", i+1, err)
		}
	}
	tid := h.env.Tenant
	c, inv := h.catalog(t), h.inventory(t)

	// warehouses: provisioning default renamed, Chattogram added
	ws := call[pageOf[stock.Warehouse]](t, h, "GET", "/v1/stock/warehouses", h.owner, nil, 200)
	if len(ws.Data) != 2 {
		t.Fatalf("warehouses = %+v", ws.Data)
	}
	names := map[string]string{}
	var ctg stock.Warehouse
	for _, w := range ws.Data {
		names[w.Code] = w.Name
		if w.Code == "CTG" {
			ctg = w
		}
	}
	if names["MAIN"] != "Dhaka-Mirpur Main" || names["CTG"] != "Chattogram Hub" {
		t.Fatalf("warehouse names = %v", names)
	}

	// catalog: 24+ templates, deterministic ids, codes, Bangla names
	all := call[pageOf[stock.Product]](t, h, "GET", "/v1/stock/products?limit=200", h.owner, nil, 200)
	if len(all.Data) < 24 {
		t.Fatalf("%d templates", len(all.Data))
	}
	hood, err := c.GetProductByCode(ctx, tid, "A2")
	if err != nil || hood.ID != stock.SeedProductID(tid, "DT-HOOD-001") || hood.NameBN != "ফ্লিস হুডি" || hood.VariantCount != 6 {
		t.Fatalf("A2 = %+v %v", hood, err)
	}
	v, err := c.GetProductByCode(ctx, tid, "A2-M-BLK")
	if err != nil || v.ID != stock.SeedProductID(tid, "DT-HOOD-001-M-BLACK") {
		t.Fatalf("variant code = %+v %v", v, err)
	}

	// pricing story on 18 Nov 2026
	quote := func(sku string) contracts.Quote {
		t.Helper()
		q, err := c.QuotePrice(ctx, tid, stock.SeedProductID(tid, sku), h.env.Clock.Now())
		must.NoErr(t, err)
		return q
	}
	if q := quote("DT-WTS-001-M"); q.Rule != contracts.RuleSeason || q.Price.Minor != 145000 || !q.Available {
		t.Fatalf("thermal (in season) = %+v", q)
	}
	if q := quote("DT-RAIN-001-M"); q.Available || q.Rule != contracts.RuleOffSeason {
		t.Fatalf("raincoat (hidden off season) = %+v", q)
	}
	if q := quote("DT-PRE-001"); !q.PreOrder || !q.Available || q.Price.Minor != 495000 {
		t.Fatalf("pre-order = %+v", q)
	}
	if q := quote("DT-SHW-001-40"); q.Rule != contracts.RuleOffSeason || q.Price.Minor != 790000 {
		t.Fatalf("sherwani (off season price until December) = %+v", q)
	}
	if q := quote("DT-HJB-001-BLACK"); q.Rule != "event:hijab_flash_week" || q.Price.Minor != 29900 || q.ListPrice.Minor != 35000 {
		t.Fatalf("hijab flash sale = %+v", q)
	}
	events := call[pageOf[stock.PriceEvent]](t, h, "GET", "/v1/stock/price-events", h.owner, nil, 200)
	codes := map[string]bool{}
	for _, e := range events.Data {
		codes[e.Code] = true
	}
	for _, want := range []string{"winter_sale_2026", "eid_ul_fitr_2027", "eid_ul_fitr_silk_2027", "pohela_boishakh_2027", "eid_ul_adha_2027",
		"durga_puja_2027", "hijab_flash_week"} {
		if !codes[want] {
			t.Errorf("missing price event %s (have %v)", want, codes)
		}
	}
	// the winter sale applies in December, Eid pricing in March, Boishakh store-wide in April (not to hidden products)
	at := func(sku, ts string) contracts.Quote {
		t.Helper()
		q := call[contracts.Quote](t, h, "GET", "/v1/stock/quote?product_id="+stock.SeedProductID(tid, sku).String()+"&at="+ts, h.owner, nil, 200)
		return q
	}
	if q := at("DT-HOOD-001-L-BLACK", "2026-12-10"); q.Rule != "event:winter_sale_2026" || q.Price.Minor != 148000 {
		t.Fatalf("winter sale = %+v", q)
	}
	if q := at("DT-PNJ-002-42", "2027-03-05"); q.Rule != "event:eid_ul_fitr_silk_2027" || q.Price.Minor != 345000 {
		t.Fatalf("eid silk offer = %+v", q)
	}
	if q := at("DT-PNJ-001-40", "2027-03-05"); q.Rule != "event:eid_ul_fitr_2027" || q.Price.Minor != 208300 {
		t.Fatalf("eid category offer = %+v", q)
	}
	if q := at("DT-TSH-001-L", "2027-04-14"); q.Rule != "event:pohela_boishakh_2027" || q.Price.Minor != 58500 {
		t.Fatalf("boishakh = %+v", q)
	}
	if q := at("DT-RAIN-001-L", "2027-04-14"); q.Available {
		t.Fatalf("store-wide event must not resurrect a hidden product: %+v", q)
	}

	// stock: both warehouses, low-stock muffler, sold-out pre-order
	mufMain := stock.SeedProductID(tid, "DT-MUF-001")
	main := h.main.ID
	if a, _ := inv.Available(ctx, tid, mufMain, &main); a != q(3) {
		t.Fatalf("muffler at MAIN = %s", a)
	}
	if a, _ := inv.Available(ctx, tid, stock.SeedProductID(tid, "DT-HOOD-001-L-BLACK"), &ctg.ID); a != q(14) { // 10 + 4 transferred
		t.Fatalf("hoodie L black at CTG = %s", a)
	}
	if a, _ := inv.Available(ctx, tid, stock.SeedProductID(tid, "DT-HJB-002"), &main); a != q(33) { // cycle count
		t.Fatalf("chiffon hijab at MAIN = %s", a)
	}
	if a, _ := inv.Available(ctx, tid, stock.SeedProductID(tid, "DT-PRE-001"), nil); a != 0 {
		t.Fatalf("pre-order stock = %s", a)
	}
	// purchasing: received (moving average moved), sent (incoming), exactly one draft (from the reorder rule)
	pos := call[pageOf[stock.PurchaseOrder]](t, h, "GET", "/v1/stock/purchase-orders", h.owner, nil, 200)
	states := map[string]int{}
	var draft stock.PurchaseOrder
	for _, po := range pos.Data {
		states[po.State]++
		if po.State == stock.POStateDraft {
			draft = po
		}
	}
	if states["received"] != 1 || states["sent"] != 1 || states["draft"] != 1 {
		t.Fatalf("PO states = %v", states)
	}
	draft = call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+draft.ID.String(), h.owner, nil, 200)
	if draft.Origin != "reorder" || draft.VendorName != "Tangail Tant Weavers Co." || len(draft.Lines) != 1 || draft.Lines[0].Qty != q(25) {
		t.Fatalf("draft PO = %+v", draft)
	}
	cost, _ := c.UnitCost(ctx, tid, stock.SeedProductID(tid, "DT-PNJ-001-40"))
	if cost.Minor != 136563 { // (22 on hand × 1350 + 10 received × 1400) / 32 = 1365.625 → half away from zero
		t.Fatalf("panjabi 40 moving average = %d", cost.Minor)
	}
	// events a fresh demo shows: low stock + reorder, season starting (sherwani), PO received
	if n := len(h.outbox(t, stock.EvtReorderTriggered)); n != 2 {
		t.Fatalf("%d reorder events", n)
	}
	if ev := h.outbox(t, stock.EvtSeasonStarting); len(ev) != 1 || ev[0]["sku"] != "DT-SHW-001" {
		t.Fatalf("season starting = %v", ev)
	}
	// quants are exactly the replay of moves
	var rc stock.RecomputeResult
	mustJSON(t, h.action(t, tid, stock.ActionRecomputeQuants, map[string]any{"dry_run": true}, true), &rc)
	if len(rc.Drift) != 0 {
		t.Fatalf("drift after seed: %+v", rc.Drift)
	}
	// what sales' seeder sees: sellable leaves (sorted by SKU), quotable now
	browse, err := c.SearchProducts(ctx, tid, "", 50)
	if err != nil || len(browse) != 50 {
		t.Fatalf("browse = %d %v", len(browse), err)
	}
	sellable := 0
	for _, p := range browse {
		if p.VariantCount > 0 || p.Type == contracts.ProductService {
			t.Fatalf("browse returned a template/service: %s", p.SKU)
		}
		if qt, err := c.QuotePrice(ctx, tid, p.ID, h.env.Clock.Now()); err == nil && qt.Available && !qt.PreOrder {
			sellable++
		}
	}
	if sellable < 30 {
		t.Fatalf("only %d sellable products for the sales seeder", sellable)
	}
	// search over the seeded catalog
	if r := call[stock.SearchResponse](t, h, "GET", "/v1/stock/search?q=panjabi", h.owner, nil, 200); len(r.Data) < 3 {
		t.Fatalf("search panjabi = %d hits", len(r.Data))
	}
}
