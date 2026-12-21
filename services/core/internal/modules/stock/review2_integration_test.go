package stock_test

// Regression tests from the second pass of the adversarial review (2026-11-21). Each test failed against the code as
// it stood after the first pass and documents one logbook bug (kb/architecture/modules/stock.md §13).

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// templateWithVariant creates a template with one size variant and returns (template, variant).
func templateWithVariant(t *testing.T, h *harness, sku string) (stock.ProductDetail, stock.Product) {
	t.Helper()
	tpl := call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": sku, "name": "Template " + sku,
		"list_price_minor": 100000, "variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}}, 201)
	if len(tpl.Variants) != 1 {
		t.Fatalf("variants = %+v", tpl.Variants)
	}
	return tpl, tpl.Variants[0]
}

// The "type and tracking cannot change while the product holds stock or reservations" guard only looked at the
// product being edited. Stock lives on the VARIANTS of a template, and editing the template propagates type and
// tracking to them: PATCH {"type":"service"} on a template turned variants holding stock (and live reservations)
// into services (quants stranded, reservations no longer committable as stock), and {"tracking":"lot"} made their
// untracked quants unreachable for lot-required operations.
func TestReview2TemplateTypeChangeIsBlockedWhileVariantsHoldStock(t *testing.T) {
	h := newHarness(t)
	tpl, v := templateWithVariant(t, h, "R2-TYPE")
	h.receive(t, v.ID, 5, 50000, nil)
	path := "/v1/stock/products/" + tpl.ID.String()
	problem(t, h, "PATCH", path, h.owner, map[string]any{"type": "service"}, 422, "product_has_stock")
	problem(t, h, "PATCH", path, h.owner, map[string]any{"tracking": "lot"}, 422, "product_has_stock")
	got := call[stock.Product](t, h, "GET", "/v1/stock/products/"+v.ID.String(), h.owner, nil, 200)
	if got.Type != stock.TypeStockable || got.Tracking != stock.TrackNone {
		t.Fatalf("variant changed behind the guard: type=%s tracking=%s", got.Type, got.Tracking)
	}
	// without stock the change is allowed and reaches the variants
	tpl2, v2 := templateWithVariant(t, h, "R2-TYPE2")
	call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+tpl2.ID.String(), h.owner, map[string]any{"type": "consumable"}, 200)
	if got := call[stock.Product](t, h, "GET", "/v1/stock/products/"+v2.ID.String(), h.owner, nil, 200); got.Type != stock.TypeConsumable {
		t.Fatalf("variant type = %s, want consumable", got.Type)
	}
}

// POST /products/import with update_existing applied its own copy of the update logic: it skipped the stock guard on
// type/tracking, never propagated template changes to the variants and never announced season changes
// (stock.price_rule.changed), so an import could strand stock and leave quote caches and variants stale.
func TestReview2ImportUpdateFollowsTheProductRules(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "R2-IMP-1", 500, nil)
	h.receive(t, p.ID, 3, 25000, nil)
	res := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"update_existing": true,
		"products": []map[string]any{{"sku": "R2-IMP-1", "type": "service"}}}, 200)
	if res.Failed != 1 || res.Rows[0].Code != "product_has_stock" {
		t.Fatalf("import changed the type of a stocked product: %+v", res)
	}
	if got := call[stock.Product](t, h, "GET", "/v1/stock/products/"+p.ID.String(), h.owner, nil, 200); got.Type != stock.TypeStockable {
		t.Fatalf("type = %s", got.Type)
	}

	tpl, v := templateWithVariant(t, h, "R2-IMP-T")
	before := len(h.outbox(t, stock.EvtPriceRuleChanged))
	res = call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"update_existing": true,
		"products": []map[string]any{{"sku": "R2-IMP-T", "active_months": []int{11, 12, 1, 2}, "off_season_behavior": "hide"}}}, 200)
	if res.Updated != 1 {
		t.Fatalf("import = %+v", res)
	}
	got := call[stock.Product](t, h, "GET", "/v1/stock/products/"+v.ID.String(), h.owner, nil, 200)
	if !got.IsSeasonal || len(got.ActiveMonths) != 4 || got.OffSeasonBehavior != "hide" {
		t.Fatalf("variant not updated by the template import: seasonal=%v months=%v behaviour=%s", got.IsSeasonal, got.ActiveMonths, got.OffSeasonBehavior)
	}
	changed := h.outbox(t, stock.EvtPriceRuleChanged)[before:]
	seen := map[string]bool{}
	for _, e := range changed {
		seen[e["product_id"].(string)] = true
	}
	if !seen[tpl.ID.String()] || !seen[v.ID.String()] {
		t.Fatalf("stock.price_rule.changed for template %v / variant %v missing: %v", seen[tpl.ID.String()], seen[v.ID.String()], changed)
	}
}

// Free text past the database CHECK limits was not validated (price event name_bn, PO note and vendor name on edit):
// Postgres rejected the row with 23514 and the API answered 500. Creating a PO measured vendor_name in BYTES, so a
// 70-character Bangla vendor name (210 bytes, well under the 200-character column) was refused.
func TestReview2LongTextIsValidatedNotA500(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "R2-TXT", 300, nil)
	problem(t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "r2_long", "name": "Long", "kind": "flash",
		"name_bn": strings.Repeat("ঈ", 121), "starts_at": "2027-01-01T00:00:00Z", "ends_at": "2027-01-02T00:00:00Z",
		"percent_off_bps": 1000, "scope": "all"}, 400, "validation_failed")
	ev := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "r2_ok", "name": "Ok",
		"kind": "flash", "starts_at": "2027-01-01T00:00:00Z", "ends_at": "2027-01-02T00:00:00Z", "percent_off_bps": 1000, "scope": "all"}, 201)
	problem(t, h, "PATCH", "/v1/stock/price-events/"+ev.ID.String(), h.owner, map[string]any{"name_bn": strings.Repeat("ঈ", 121)},
		400, "validation_failed")

	bangla := strings.Repeat("তাঁ", 35) // 70 characters, 315 bytes
	po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": bangla,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 2}}}, 201)
	if po.VendorName != bangla {
		t.Fatalf("vendor_name = %q", po.VendorName)
	}
	path := "/v1/stock/purchase-orders/" + po.ID.String()
	problem(t, h, "PATCH", path, h.owner, map[string]any{"note": strings.Repeat("x", 2001)}, 400, "validation_failed")
	problem(t, h, "PATCH", path, h.owner, map[string]any{"vendor_name": strings.Repeat("x", 201)}, 400, "validation_failed")
	problem(t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": strings.Repeat("ক", 201),
		"lines": []map[string]any{{"product_id": p.ID, "qty": 2}}}, 400, "validation_failed")
	// reorder rules and manual operations counted bytes too
	call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": p.ID,
		"min_qty": 1, "max_qty": 5, "vendor_name": bangla}, 201)
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt",
		"note": strings.Repeat("গুদাম ", 300), "lines": []map[string]any{{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID}}}, 201)
}

// doStreamed sends body without a Content-Length (chunked transfer encoding, as streaming clients and some proxies
// do): r.ContentLength is -1.
func doStreamed(t *testing.T, h *harness, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, io.MultiReader(strings.NewReader(body)))
	if req.ContentLength != -1 {
		t.Fatalf("ContentLength = %d, want -1", req.ContentLength)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.owner)
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

// POST /purchase-orders/{id}/receive and /reservations/{id}/release only decoded the body when ContentLength > 0. A
// body sent without a Content-Length (-1, chunked) was silently ignored: a PARTIAL receipt of one line was booked as
// a receipt of EVERYTHING outstanding (irreversible stock, cost and a books posting), and a release reason was lost.
func TestReview2StreamedBodiesAreNotIgnored(t *testing.T) {
	h := newHarness(t)
	a, b := h.product(t, "R2-RCV-A", 400, nil), h.product(t, "R2-RCV-B", 400, nil)
	po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Vendor",
		"lines": []map[string]any{{"product_id": a.ID, "qty": 5, "unit_cost_minor": 20000}, {"product_id": b.ID, "qty": 4, "unit_cost_minor": 20000}}}, 201)
	call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/send", h.owner, nil, 200)
	rec := doStreamed(t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/receive",
		`{"lines":[{"line_id":"`+po.Lines[0].ID.String()+`","qty":1}]}`)
	testkit.Status(t, rec, http.StatusOK)
	got := testkit.JSON[stock.PurchaseOrder](t, rec)
	if got.State != stock.POStateSent || got.Lines[0].QtyReceived != q(1) || got.Lines[1].QtyReceived != q(0) {
		t.Fatalf("partial receipt booked as %s: received %s / %s", got.State, got.Lines[0].QtyReceived, got.Lines[1].QtyReceived)
	}
	if on := h.available(t, b.ID, nil); on != q(0) {
		t.Fatalf("line B received without being asked: available %s", on)
	}
	// an empty streamed body still means "everything outstanding"
	rec = doStreamed(t, h, "POST", "/v1/stock/purchase-orders/"+po.ID.String()+"/receive", "")
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[stock.PurchaseOrder](t, rec); got.State != stock.POStateReceived {
		t.Fatalf("state = %s", got.State)
	}

	res := call[stock.Reservation](t, h, "POST", "/v1/stock/reservations", h.owner, map[string]any{"ref": "phone:r2-1",
		"lines": []map[string]any{{"product_id": a.ID, "qty": 1}}}, 201)
	rec = doStreamed(t, h, "POST", "/v1/stock/reservations/"+res.ID.String()+"/release", `{"reason":"customer called back"}`)
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[stock.Reservation](t, rec); got.ReleaseReason != "customer called back" {
		t.Fatalf("release reason = %q", got.ReleaseReason)
	}
}

// Live/chat codes are typed on Bangla keyboards ("A১২"): Lookup and Catalog.GetProductByCode only matched ASCII
// digits, so a code the customer typed with Bangla numerals was "not found" (closer's AI passes codes through as the
// customer wrote them). Codes stored with Bangla digits were kept verbatim and never matched an ASCII lookup either.
func TestReview2LiveCodesAcceptBanglaDigits(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "R2-CODE", 450, map[string]any{"codes": []string{"B12"}})
	for _, code := range []string{"B১২", "b১2", "#B১২"} {
		got, err := h.catalog(t).GetProductByCode(ctx, h.env.Tenant, code)
		if err != nil || got.ID != p.ID {
			t.Fatalf("GetProductByCode(%q) = %v, %v", code, got.ID, err)
		}
	}
	q2 := h.product(t, "R2-CODE2", 450, map[string]any{"codes": []string{"C১৩"}})
	if len(q2.Codes) != 1 || q2.Codes[0] != "C13" {
		t.Fatalf("stored codes = %v, want [C13]", q2.Codes)
	}
	if got := call[stock.Product](t, h, "GET", "/v1/stock/lookup?code=C13", h.owner, nil, 200); got.ID != q2.ID {
		t.Fatalf("lookup C13 = %s", got.ID)
	}
	_ = uuid.Nil
}

// The open draft reorder PO was looked up by warehouse and vendor_contact_id only. Rules naming their vendor by
// vendor_name (no crm contact — the common case, and three of the four demo rules) all matched the SAME draft PO
// (contact NULL IS NOT DISTINCT FROM NULL): hoodies to reorder from "Gazipur Knit" were added to the PO addressed to
// "Hijab House", which the merchant then sends to the wrong supplier.
func TestReview2ReorderPOsAreNotSharedBetweenNamedVendors(t *testing.T) {
	h := newHarness(t)
	a, b := h.product(t, "R2-RO-A", 300, nil), h.product(t, "R2-RO-B", 300, nil)
	for _, r := range []struct {
		id     uuid.UUID
		vendor string
	}{{a.ID, "Hijab House Wholesale"}, {b.ID, "Gazipur Knit Composite"}} {
		h.receive(t, r.id, 1, 15000, nil)
		call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": r.id,
			"min_qty": 5, "max_qty": 10, "vendor_name": r.vendor}, 201)
	}
	res := call[stock.ReorderResult](t, h, "POST", "/v1/stock/reorder-rules/run", h.owner, nil, 200)
	if res.Triggered != 2 || len(res.PurchaseOrders) != 2 {
		t.Fatalf("reorder = %+v, want two triggers on two draft POs", res)
	}
	for _, id := range res.PurchaseOrders {
		po := call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+id.String(), h.owner, nil, 200)
		want := map[string]uuid.UUID{"Hijab House Wholesale": a.ID, "Gazipur Knit Composite": b.ID}[po.VendorName]
		if len(po.Lines) != 1 || po.Lines[0].ProductID != want {
			t.Fatalf("PO %s for %q has lines %+v", po.Number, po.VendorName, po.Lines)
		}
	}
	// a second dip for the same vendor tops up that vendor's draft instead of opening a third PO
	c := h.product(t, "R2-RO-C", 300, nil)
	call[stock.ReorderRule](t, h, "POST", "/v1/stock/reorder-rules", h.owner, map[string]any{"product_id": c.ID,
		"min_qty": 5, "max_qty": 10, "vendor_name": "hijab house wholesale "}, 201)
	res = call[stock.ReorderResult](t, h, "POST", "/v1/stock/reorder-rules/run", h.owner, nil, 200)
	if res.Triggered != 1 || len(res.PurchaseOrders) != 1 {
		t.Fatalf("reorder = %+v", res)
	}
	po := call[stock.PurchaseOrder](t, h, "GET", "/v1/stock/purchase-orders/"+res.PurchaseOrders[0].String(), h.owner, nil, 200)
	if po.VendorName != "Hijab House Wholesale" || len(po.Lines) != 2 {
		t.Fatalf("top-up went to %q with %d lines", po.VendorName, len(po.Lines))
	}
}

// A serial number identifies ONE unit, but only manual operations checked "qty = 1" — a PO receipt could book 5 units
// under one serial — and nothing stopped receiving a serial that is already in stock (a second receipt of SN-1 made
// two units of the same serial).
func TestReview2SerialNumbersStaySingleUnits(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagLotsSerials, true)
	p := h.product(t, "R2-SER", 25000, map[string]any{"tracking": "serial"})
	po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Phones BD",
		"lines": []map[string]any{{"product_id": p.ID, "qty": 5, "unit_cost_minor": 2000000}}}, 201)
	path := "/v1/stock/purchase-orders/" + po.ID.String() + "/receive"
	problem(t, h, "POST", path, h.owner, map[string]any{"lines": []map[string]any{{"line_id": po.Lines[0].ID, "qty": 5,
		"lot_code": "SN-1"}}}, 400, "validation_failed")
	call[stock.PurchaseOrder](t, h, "POST", path, h.owner, map[string]any{"lines": []map[string]any{
		{"line_id": po.Lines[0].ID, "qty": 1, "lot_code": "SN-1"}, {"line_id": po.Lines[0].ID, "qty": 1, "lot_code": "SN-2"}}}, 200)
	// SN-1 is on hand: neither a receipt nor a manual receipt may book it again (nor twice in one receipt)
	problem(t, h, "POST", path, h.owner, map[string]any{"lines": []map[string]any{{"line_id": po.Lines[0].ID, "qty": 1,
		"lot_code": "SN-1"}}}, 422, "serial_in_stock")
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID, "lot_code": "SN-1"}}}, 422, "serial_in_stock")
	problem(t, h, "POST", path, h.owner, map[string]any{"lines": []map[string]any{
		{"line_id": po.Lines[0].ID, "qty": 1, "lot_code": "SN-3"}, {"line_id": po.Lines[0].ID, "qty": 1, "lot_code": "SN-3"}}}, 422, "serial_in_stock")
	if on, _ := h.quantTotals(t, p.ID); on != q(2) {
		t.Fatalf("on hand = %s, want 2 (SN-1, SN-2)", on)
	}
	// once SN-1 has left (written off), it may come back
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "write_off", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID, "lot_code": "SN-1"}}}, 201)
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID, "lot_code": "SN-1"}}}, 201)
}
