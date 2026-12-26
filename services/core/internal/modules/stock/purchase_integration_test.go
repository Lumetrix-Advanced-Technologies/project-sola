package stock_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestPurchaseOrderLifecycleAndMovingAverage(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "PO-1", 2450, map[string]any{"cost_minor": 135000})
	h.receive(t, p.ID, 10, 135000, nil)
	vendor := uuid.New()
	po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_contact_id": vendor,
		"vendor_name": "Rangpur Panjabi Karkhana", "expected_on": "2026-11-25",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 10, "unit_cost_minor": 140000}}}, 201)
	if po.State != stock.POStateDraft || po.TotalMinor != 1400000 || po.Number == "" || po.WarehouseID != h.main.ID {
		t.Fatalf("po = %+v", po)
	}
	// incoming quantity shows up in stock levels
	lv := call[map[string]map[string][]stock.StockLevel](t, h, "GET", "/v1/stock/stock-levels?product_id="+p.ID.String(), h.owner, nil, 200)
	if l := lv["data"][p.ID.String()]; len(l) != 1 || l[0].Incoming != q(10) || l[0].OnHand != q(10) {
		t.Fatalf("levels = %+v", l)
	}
	sent := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/send", h.owner, nil, 200)
	if sent.State != stock.POStateSent || sent.SentAt == nil {
		t.Fatalf("sent = %+v", sent)
	}
	problem(t, h, "PATCH", "/v1/stock/purchase-orders/"+po.ID.String(), h.owner, map[string]any{"note": "x"}, 409, "")

	// partial receipt keeps it sent; the rest completes it
	part := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/receive", h.owner,
		map[string]any{"lines": []map[string]any{{"line_id": po.Lines[0].ID, "qty": 4}}}, 200)
	if part.State != stock.POStateSent || part.Lines[0].QtyReceived != q(4) {
		t.Fatalf("partial = %+v", part)
	}
	problem(t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/receive", h.owner,
		map[string]any{"lines": []map[string]any{{"line_id": po.Lines[0].ID, "qty": 7}}}, 400, "")
	done := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/receive", h.owner, nil, 200)
	if done.State != stock.POStateReceived || done.ReceivedAt == nil {
		t.Fatalf("received = %+v", done)
	}
	// moving average: (10 × 1350 + 10 × 1400) / 20 = 1375
	got, _ := h.catalog(t).GetProduct(ctx, h.env.Tenant, p.ID)
	cost, _ := h.catalog(t).UnitCost(ctx, h.env.Tenant, p.ID)
	if cost.Minor != 137500 || got.BasePrice.Minor != 245000 {
		t.Fatalf("moving average = %d", cost.Minor)
	}
	if a := h.available(t, p.ID, nil); a != q(20) {
		t.Fatalf("available = %s", a)
	}
	// events: one received event per receipt, keyed by receipt id, carrying this receipt's lines (books)
	recv := h.outbox(t, stock.EvtPOReceived)
	if len(recv) != 2 {
		t.Fatalf("%d received events", len(recv))
	}
	first, second := recv[0], recv[1]
	if first["receipt_id"] == nil || first["receipt_id"] == second["receipt_id"] || first["po_number"] != po.Number ||
		first["supplier_id"] != vendor.String() || first["supplier_name"] != "Rangpur Panjabi Karkhana" ||
		first["total_minor"].(float64) != 560000 || second["total_minor"].(float64) != 840000 || second["fully_received"] != true {
		t.Fatalf("received events = %v / %v", first, second)
	}
	lines := first["lines"].([]any)
	if l := lines[0].(map[string]any); l["sku"] != "PO-1" || l["qty"] != "4" || l["unit_cost_minor"].(float64) != 140000 {
		t.Fatalf("event line = %v", l)
	}
	if n := len(h.outbox(t, stock.EvtPOCreated)); n != 1 {
		t.Fatalf("%d created events", n)
	}
	problem(t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/cancel", h.owner, nil, 409, "po_received")

	// cancel a draft; templates/services cannot be purchased
	d2 := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "X",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1}}}, 201)
	if d2.Lines[0].UnitCostMinor != 137500 {
		t.Fatalf("default unit cost = moving average, got %d", d2.Lines[0].UnitCostMinor)
	}
	call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders/"+d2.ID.String()+"/cancel", h.owner, nil, 200)
	svc := h.product(t, "SVC-2", 100, map[string]any{"type": "service"})
	problem(t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"lines": []map[string]any{{"product_id": svc.ID, "qty": 1}}}, 400, "")

	// RBAC: purchasing needs stock.purchase.manage (warehouse holds stock.*; sales does not)
	problem(t, h, "POST", "/v1/stock/purchase-orders", h.env.Token(t, "sales"), map[string]any{}, 403, "")
	// flag off → feature_disabled
	h.setFlag(t, stock.FlagPurchaseOrders, false)
	problem(t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "X",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1}}}, 403, "feature_disabled")
}

func TestReorderRulesAndLowStock(t *testing.T) {
	h := newHarness(t)
	saree := h.product(t, "SAR-1", 2850, map[string]any{"cost_minor": 170000})
	muffler := h.product(t, "MUF-1", 450, nil)
	plenty := h.product(t, "TSH-1", 650, nil)
	h.receive(t, saree.ID, 5, 170000, nil)
	h.receive(t, muffler.ID, 3, 22000, nil)
	h.receive(t, plenty.ID, 40, 32000, nil)
	vendor := uuid.New()
	rule := call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": saree.ID,
		"min_qty": 8, "max_qty": 30, "multiple_qty": 5, "vendor_contact_id": vendor, "vendor_name": "Tangail Tant Weavers Co."}, 201)
	if rule.WarehouseID != h.main.ID {
		t.Fatalf("rule = %+v", rule)
	}
	problem(t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": saree.ID, "min_qty": 10, "max_qty": 5}, 400, "")

	res := call[stock.ReorderResult](t, h, "POST", "/v1/stock/reorder-rules/run", h.owner, nil, 200)
	if res.Triggered != 1 || res.LowStock != 1 || len(res.PurchaseOrders) != 1 {
		t.Fatalf("run = %+v", res)
	}
	po := call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+res.PurchaseOrders[0].String(), h.owner, nil, 200)
	if po.State != stock.POStateDraft || po.Origin != "reorder" || *po.VendorContactID != vendor || len(po.Lines) != 1 ||
		po.Lines[0].Qty != q(25) || po.Lines[0].UnitCostMinor != 170000 {
		t.Fatalf("draft reorder PO = %+v", po)
	}
	ev := h.outbox(t, stock.EvtReorderTriggered)
	if len(ev) != 2 {
		t.Fatalf("%d reorder events", len(ev))
	}
	sources := map[string]map[string]any{}
	for _, e := range ev {
		sources[e["source"].(string)] = e
	}
	if r := sources["reorder_rule"]; r["suggested_qty"] != "25" || r["reorder_point"] != "8" || r["on_hand"] != "5" {
		t.Fatalf("rule event = %v", r)
	}
	if r := sources["low_stock_threshold"]; r["product_id"] != muffler.ID.String() {
		t.Fatalf("low stock event = %v", r)
	}
	// idempotent: nothing fires twice while still low (draft PO counts as incoming)
	again := call[stock.ReorderResult](t, h, "POST", "/v1/stock/reorder-rules/run", h.owner, nil, 200)
	if again.Triggered != 0 || again.LowStock != 0 {
		t.Fatalf("second run = %+v", again)
	}
	// stock-decreasing operations schedule a debounced check (job)
	_, err := h.inventory(t).Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:p", Lines: []contracts.ReserveLine{
		{ProductID: plenty.ID, Qty: q(38)}}})
	must.NoErr(t, err)
	must.NoErr(t, h.inventory(t).Commit(ctx, h.env.Tenant, "order:p"))
	h.env.Clock.Advance(2 * time.Minute)
	h.env.RunJobs(t, stock.JobRunReorder)
	if n := len(h.outbox(t, stock.EvtReorderTriggered)); n != 3 {
		t.Fatalf("after dispatch: %d reorder events, want 3 (t-shirt dipped under 5)", n)
	}
	// threshold 0 switches the low-stock alerts off; rules keep working
	h.setSettings(t, map[string]any{"low_stock_threshold": 0})
	call[stock.ReorderRule](t, h, "PATCH", "/v1/stock/reorder-rules/"+rule.ID.String(), h.owner, map[string]any{"min_qty": 9}, 200)
}

// One reorder tick that puts two products on the same vendor's draft announces it once, with both lines and its
// whole total (BUG-1411); the PO port reads the same total.
func TestReorderPOCreatedCarriesEveryLine(t *testing.T) {
	h := newHarness(t)
	saree := h.product(t, "SAR-2", 2850, map[string]any{"cost_minor": 170000})
	gamcha := h.product(t, "GAM-2", 350, map[string]any{"cost_minor": 15000})
	h.receive(t, saree.ID, 5, 170000, nil)
	h.receive(t, gamcha.ID, 2, 15000, nil)
	vendor := uuid.New()
	for _, p := range []uuid.UUID{saree.ID, gamcha.ID} {
		call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": p,
			"min_qty": 8, "max_qty": 20, "vendor_contact_id": vendor, "vendor_name": "Tangail Tant Weavers Co."}, 201)
	}
	res := call[stock.ReorderResult](t, h, "POST", "/v1/stock/reorder-rules/run", h.owner, nil, 200)
	if res.Triggered != 2 || len(res.PurchaseOrders) != 1 {
		t.Fatalf("run = %+v", res)
	}
	po := call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+res.PurchaseOrders[0].String(), h.owner, nil, 200)
	ev := h.outbox(t, stock.EvtPOCreated)
	if len(po.Lines) != 2 || len(ev) != 1 {
		t.Fatalf("po %+v, %d created events", po, len(ev))
	}
	if lines, _ := ev[0]["lines"].([]any); len(lines) != 2 || fmt.Sprint(ev[0]["total_minor"]) != fmt.Sprint(float64(po.TotalMinor)) ||
		ev[0]["po_id"] != po.ID.String() || ev[0]["origin"] != "reorder" {
		t.Fatalf("created event %v, PO total %d", ev[0], po.TotalMinor)
	}
	pos, err := ports.Get[contracts.PurchaseOrders](h.env.Deps.Ports)
	must.NoErr(t, err)
	if got, err := pos.GetPurchaseOrder(ctx, h.env.Tenant, po.ID); err != nil || got.TotalMinor != po.TotalMinor {
		t.Fatalf("port %+v %v, want total %d", got, err, po.TotalMinor)
	}
}

func TestSeasonAlertsAndTick(t *testing.T) {
	h := newHarness(t) // testkit clock: 2026-11-18 10:00 Dhaka
	sherwani := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "SHW-1", "name": "Wedding Sherwani",
		"list_price_minor": 890000, "active_months": []int{12, 1, 2}, "off_season_behavior": "show_off_price", "codes": []string{"A8"}}, 201)
	call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "RAIN-1", "name": "Raincoat",
		"list_price_minor": 165000, "active_months": []int{6, 7, 8, 9}, "off_season_behavior": "hide"}, 201)
	var res stock.SeasonResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRunSeasonAlerts, nil, false), &res)
	if res.Checked != 2 || res.Alerted != 1 || res.SKUs[0] != "SHW-1" {
		t.Fatalf("season alerts = %+v", res)
	}
	ev := h.outbox(t, stock.EvtSeasonStarting)
	if len(ev) != 1 || ev[0]["season_starts_on"] != "2026-12-01" || ev[0]["days_until"].(float64) != 13 ||
		ev[0]["product_id"] != sherwani.ID.String() || ev[0]["season_ends_on"] != "2027-02-28" {
		t.Fatalf("season.starting = %v", ev)
	}
	// once per season start
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRunSeasonAlerts, nil, false), &res)
	if res.Alerted != 0 {
		t.Fatal("alerted twice")
	}
	// setting: a shorter horizon would not have fired
	h.setSettings(t, map[string]any{"season_alert_days_before": 7})

	// the per-tenant tick chain runs every tick_interval_minutes and reschedules itself
	var tick stock.TickResult
	mustJSON(t, h.action(t, h.env.Tenant, stock.ActionRunTick, nil, false), &tick)
	h.env.Clock.Advance(61 * time.Minute)
	if n := h.env.RunJobs(t, stock.JobTenantTick); n == 0 {
		t.Fatal("no tick ran after an interval")
	}
	h.env.Clock.Advance(61 * time.Minute)
	if n := h.env.RunJobs(t, stock.JobTenantTick); n == 0 {
		t.Fatal("tick chain did not reschedule itself")
	}
	var next *time.Time
	if err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tick_next_at FROM stock.tenant_state`).Scan(&next)
	}); err != nil || next == nil || !next.After(h.env.Clock.Now()) {
		t.Fatalf("tick_next_at = %v %v", next, err)
	}
}

func TestHealthAndProvisioningIdempotent(t *testing.T) {
	h := newHarness(t)
	hl := h.mod.(module.HealthChecker).Health(ctx)
	if hl.Status != module.HealthOK || hl.Details["db"] != "ok" || hl.Details["catalog_port"] != true {
		t.Fatalf("health = %+v", hl)
	}
	// provisioning twice keeps one default warehouse; tenant-created events provision too
	h.action(t, h.env.Tenant, stock.ActionProvision, nil, false)
	other := newTenant(t, h)
	h.publishFor(t, other, "ops.tenant.created", map[string]any{"tenant_id": other, "slug": "x"})
	h.publishFor(t, other, "ops.tenant.created", map[string]any{"tenant_id": other, "slug": "x"})
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	ws := call[pageOf[stock.Warehouse]](t, h, "GET", "/v1/stock/warehouses", tok, nil, 200)
	if len(ws.Data) != 1 || ws.Data[0].Code != "MAIN" {
		t.Fatalf("event provisioning = %+v", ws.Data)
	}
	locs := call[pageOf[stock.Location]](t, h, "GET", "/v1/stock/locations", tok, nil, 200)
	kinds := map[string]int{}
	for _, l := range locs.Data {
		kinds[l.Kind]++
	}
	if kinds["internal"] != 1 || kinds["customer"] != 1 || kinds["supplier"] != 1 || kinds["loss"] == 0 {
		t.Fatalf("locations = %v", kinds)
	}
}

// Regression (UI review 2026-12-01): the console rebuilt the low-stock list client-side with a hard-coded
// threshold; GET /low-stock answers it (rule min_qty or the low_stock_threshold setting) for any reader.
func TestLowStockEndpoint(t *testing.T) {
	h := newHarness(t)
	saree := h.product(t, "SAR-L", 2850, nil)
	muffler := h.product(t, "MUF-L", 450, nil)
	plenty := h.product(t, "TSH-L", 650, nil)
	h.receive(t, saree.ID, 5, 170000, nil)
	h.receive(t, muffler.ID, 3, 22000, nil)
	h.receive(t, plenty.ID, 40, 32000, nil)
	call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": saree.ID,
		"min_qty": 8, "max_qty": 30, "multiple_qty": 5}, 201)
	rep := call[stock.LowStockReport](t, h, "GET", "/v1/stock/low-stock", h.env.Token(t, "viewer"), nil, 200)
	if rep.LowStockThreshold != q(5) || len(rep.Data) != 2 {
		t.Fatalf("low stock = %+v", rep)
	}
	by := map[string]stock.LowStockItem{}
	for _, it := range rep.Data {
		by[it.SKU] = it
	}
	if s := by["SAR-L"]; s.Source != "reorder_rule" || s.Threshold != q(8) || s.Available != q(5) || s.SuggestedQty != q(25) || s.WarehouseCode != "MAIN" {
		t.Fatalf("rule row = %+v", s)
	}
	if m := by["MUF-L"]; m.Source != "low_stock_threshold" || m.Threshold != q(5) || m.Available != q(3) || m.Name == "" {
		t.Fatalf("threshold row = %+v", m)
	}
	if rep.Data[0].SKU != "MUF-L" {
		t.Fatalf("not lowest-available first: %+v", rep.Data)
	}
	// read-only: no event, no PO
	if n := len(call[pageOf[stock.PurchaseOrder]](t, h, "GET", "/v1/stock/purchase-orders", h.owner, nil, 200).Data); n != 0 {
		t.Fatalf("low-stock created %d POs", n)
	}
}
