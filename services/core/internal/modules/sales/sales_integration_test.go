package sales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type harness struct {
	env *testkit.Env
	mod module.Module
	cat *fakeCatalog
	inv *fakeInventory
	crm *fakeContacts

	panjabi, saree, shawl, lehenga, wrap contracts.Product
}

func setup(t *testing.T) *harness {
	t.Helper()
	mod := sales.New()
	env := testkit.New(t, mod)
	h := &harness{env: env, mod: mod, cat: newFakeCatalog(), inv: newFakeInventory(), crm: newFakeContacts()}
	ports.Replace[contracts.Catalog](env.Deps.Ports, h.cat)
	ports.Replace[contracts.Inventory](env.Deps.Ports, h.inv)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.crm)

	h.panjabi = h.cat.add("PJ-12-M", "Eid Panjabi", 250000, true)
	h.inv.stock(h.panjabi.ID, 10)
	h.cat.cost[h.panjabi.ID] = 140000
	h.saree = h.cat.add("SR-JAM-01", "Jamdani Saree", 450000, true)
	h.inv.stock(h.saree.ID, 3)
	h.cat.setQuote(h.saree.ID, contracts.Quote{Price: money.BDT(405000), ListPrice: money.BDT(450000), Rule: "event:eid_2027", Available: true})
	h.shawl = h.cat.add("WS-SHAWL", "Winter Shawl", 120000, true) // off-season, hidden
	h.cat.setQuote(h.shawl.ID, contracts.Quote{Price: money.BDT(120000), Rule: contracts.RuleOffSeason, Available: false})
	h.lehenga = h.cat.add("LH-EID-27", "Eid Lehenga", 800000, true) // pre-order only
	h.cat.setQuote(h.lehenga.ID, contracts.Quote{Price: money.BDT(800000), Rule: contracts.RulePreOrder, PreOrder: true})
	h.wrap = h.cat.add("GW-BOX", "Gift wrap", 5000, false) // not stock-tracked
	return h
}

func (h *harness) setSettings(t *testing.T, values map[string]any) {
	t.Helper()
	tid := h.env.Tenant
	if _, err := h.env.Deps.Settings.Set(context.Background(), &tid, "sales", values, "test"); err != nil {
		t.Fatalf("settings: %v", err)
	}
}

func (h *harness) do(t *testing.T, method, path, role string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, "/v1/sales"+path, h.env.Token(t, role), body)
}

func orderBody(lines ...map[string]any) map[string]any {
	ls := make([]any, len(lines))
	for i, l := range lines {
		ls[i] = l
	}
	return map[string]any{
		"channel":          "messenger",
		"customer":         map[string]any{"name": "Nusrat Jahan", "phone": "01711000101"},
		"shipping_address": map[string]any{"line1": "House 12, Road 7", "area": "Dhanmondi", "district": "Dhaka"},
		"lines":            ls,
	}
}

func ln(id uuid.UUID, q string) map[string]any { return map[string]any{"product_id": id, "qty": q} }

func (h *harness) create(t *testing.T, body map[string]any) sales.Order {
	t.Helper()
	rec := h.do(t, "POST", "/orders", "sales", body)
	testkit.Status(t, rec, 201)
	return testkit.JSON[sales.Order](t, rec)
}

type outboxRow struct {
	Type string
	Data map[string]any
}

func (h *harness) events(t *testing.T, subject string) []outboxRow {
	t.Helper()
	var out []outboxRow
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT type, data FROM platform.outbox WHERE subject = $1 ORDER BY created_at, occurred_at, id`, subject)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r outboxRow
			var b []byte
			if err := rows.Scan(&r.Type, &b); err != nil {
				return err
			}
			if err := json.Unmarshal(b, &r.Data); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	return out
}

func eventTypes(rows []outboxRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Type
	}
	return out
}

func (h *harness) transition(t *testing.T, id uuid.UUID, to contracts.OrderStatus, extra map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"to": to, "reason": "test"}
	for k, v := range extra {
		body[k] = v
	}
	return h.do(t, "POST", "/orders/"+id.String()+"/transition", "sales", body)
}

// --- tests -----------------------------------------------------------------------------

func TestQuoteDoesNotSaveAndPricesFromCatalog(t *testing.T) {
	h := setup(t)
	rec := h.do(t, "POST", "/quote", "sales", orderBody(ln(h.panjabi.ID, "2"), ln(h.saree.ID, "1")))
	testkit.Status(t, rec, 200)
	q := testkit.JSON[sales.Order](t, rec)
	// 2 × 2500 + 4050 (Eid event price) = 9050 + ৳70 inside Dhaka
	if q.ItemsTotalMinor != 905000 || q.DeliveryChargeMinor != 7000 || q.TotalMinor != 912000 || q.ID != uuid.Nil {
		t.Fatalf("quote = items %d delivery %d total %d id %s", q.ItemsTotalMinor, q.DeliveryChargeMinor, q.TotalMinor, q.ID)
	}
	if q.Lines[1].PriceRule != "event:eid_2027" || q.Lines[1].UnitPriceMinor != 405000 {
		t.Fatalf("event price not applied: %+v", q.Lines[1])
	}
	if q.DeliveryZone != "inside_dhaka" || q.Status != contracts.StatusDraft {
		t.Fatalf("zone/status = %s/%s", q.DeliveryZone, q.Status)
	}
	list := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders", "viewer", nil))
	if len(list.Data) != 0 {
		t.Fatalf("quote saved an order")
	}
	// the client can never dictate a price
	body := orderBody(map[string]any{"product_id": h.panjabi.ID, "qty": "1", "unit_price_minor": 100})
	if rec := h.do(t, "POST", "/quote", "sales", body); rec.Code != 400 {
		t.Fatalf("unit_price_minor accepted: %d %s", rec.Code, rec.Body)
	}
	body = orderBody(map[string]any{"product_id": h.panjabi.ID, "qty": "1", "expected_unit_price_minor": 240000})
	rec = h.do(t, "POST", "/orders", "sales", body)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "price_changed" {
		t.Fatalf("stale shown price: %d %s", rec.Code, rec.Body)
	}
}

func TestOrderLifecycle(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	o := h.create(t, orderBody(ln(h.panjabi.ID, "2")))
	if o.Number != "SO-2026-000001" || o.Status != contracts.StatusDraft || o.Version != 1 || o.ContactID == nil {
		t.Fatalf("created %s %s v%d contact %v", o.Number, o.Status, o.Version, o.ContactID)
	}
	if o.Customer.Phone != "+8801711000101" || len(o.History) != 1 || o.TotalMinor != 507000 {
		t.Fatalf("created: phone %s history %d total %d", o.Customer.Phone, len(o.History), o.TotalMinor)
	}
	if h.inv.status("order:"+o.ID.String()) != "" {
		t.Fatal("a draft must not reserve stock")
	}

	// edit draft lines (re-quoted)
	rec := h.do(t, "PUT", "/orders/"+o.ID.String()+"/lines", "sales", map[string]any{
		"lines": []any{ln(h.panjabi.ID, "1"), ln(h.wrap.ID, "1")}, "version": 1})
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	if o.ItemsTotalMinor != 255000 || len(o.Lines) != 2 || o.Version != 2 {
		t.Fatalf("lines edit: items %d lines %d v%d", o.ItemsTotalMinor, len(o.Lines), o.Version)
	}

	// confirm → pending_verification, stock reserved for the TTL
	rec = h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", map[string]any{"version": 2})
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	ref := "order:" + o.ID.String()
	if o.Status != contracts.StatusPendingVerification || o.ConfirmedAt == nil || o.ReservationRef != ref || o.ReservationStatus != "active" {
		t.Fatalf("confirm: %s confirmed_at %v ref %q %s", o.Status, o.ConfirmedAt, o.ReservationRef, o.ReservationStatus)
	}
	if h.inv.status(ref) != contracts.ReservationActive || h.inv.ttl(ref) != 48*time.Hour {
		t.Fatalf("reservation %s ttl %s", h.inv.status(ref), h.inv.ttl(ref))
	}
	if o.Lines[0].UnitCostMinor == nil || *o.Lines[0].UnitCostMinor != 140000 {
		t.Fatalf("unit cost not snapshotted at confirm: %+v", o.Lines[0].UnitCostMinor)
	}

	// optimistic locking
	rec = h.transition(t, o.ID, contracts.StatusVoiceConfirming, map[string]any{"version": 1})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "version_conflict" {
		t.Fatalf("stale version: %d %s", rec.Code, rec.Body)
	}
	// state machine
	rec = h.transition(t, o.ID, contracts.StatusDelivered, nil)
	if rec.Code != 409 || testkit.ProblemCode(rec) != "invalid_transition" {
		t.Fatalf("pending → delivered: %d %s", rec.Code, rec.Body)
	}
	// RBAC: warehouse has no sales permissions, viewer is read-only
	if rec := h.env.Do(t, "POST", "/v1/sales/orders/"+o.ID.String()+"/transition", h.env.Token(t, "warehouse"),
		map[string]any{"to": "voice_confirming"}); rec.Code != 403 {
		t.Fatalf("warehouse transitioned: %d", rec.Code)
	}
	if rec := h.do(t, "POST", "/orders", "viewer", orderBody(ln(h.panjabi.ID, "1"))); rec.Code != 403 {
		t.Fatalf("viewer created: %d", rec.Code)
	}
	if rec := h.do(t, "GET", "/orders/"+o.ID.String(), "viewer", nil); rec.Code != 200 {
		t.Fatalf("viewer read: %d", rec.Code)
	}

	for _, step := range []contracts.OrderStatus{contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired, contracts.StatusReadyForDispatch} {
		testkit.Status(t, h.transition(t, o.ID, step, nil), 200)
	}
	rec = h.transition(t, o.ID, contracts.StatusDispatched, map[string]any{"courier": "steadfast", "tracking_id": "SF123"})
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	if o.Courier != "steadfast" || o.TrackingID != "SF123" || o.DispatchedAt == nil || o.ReservationStatus != "committed" {
		t.Fatalf("dispatch: %+v", o)
	}
	if h.inv.status(ref) != contracts.ReservationCommitted {
		t.Fatalf("stock not committed: %s", h.inv.status(ref))
	}
	// no-op transition to the current status
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	rec = h.transition(t, o.ID, contracts.StatusDelivered, nil)
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	if o.DeliveredAt == nil || o.CODCollectedMinor != o.TotalMinor || len(o.AllowedTransitions) != 0 {
		t.Fatalf("delivered: cod %d / %d allowed %v", o.CODCollectedMinor, o.TotalMinor, o.AllowedTransitions)
	}
	if rec := h.do(t, "POST", "/orders/"+o.ID.String()+"/cancel", "sales", nil); rec.Code != 409 {
		t.Fatalf("cancelled a delivered order: %d", rec.Code)
	}
	if len(o.History) != 7 { // draft + 6 transitions
		t.Fatalf("history has %d rows", len(o.History))
	}

	want := []string{"sales.order.created", "sales.order.pending_verification", "sales.order.voice_confirming",
		"sales.order.advance_required", "sales.order.ready_for_dispatch", "sales.order.dispatched", "sales.order.delivered"}
	got := eventTypes(h.events(t, o.ID.String()))
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	evs := h.events(t, o.ID.String())
	pv := evs[1].Data
	if pv["confirmed_at"] == nil || pv["from_status"] != "draft" || pv["to_status"] != "pending_verification" {
		t.Fatalf("pending_verification payload: %v", pv)
	}
	snap := pv["snapshot"].(map[string]any)
	if snap["number"] != o.Number || snap["customer"].(map[string]any)["phone"] != "" {
		t.Fatalf("snapshot missing or leaks PII: %v", snap)
	}
	if d := evs[5].Data; d["courier"] != "steadfast" || d["tracking_id"] != "SF123" || d["dispatched_at"] == nil {
		t.Fatalf("dispatched payload: %v", d)
	}
	if d := evs[6].Data; d["cod_collected_minor"] != float64(o.TotalMinor) {
		t.Fatalf("delivered payload: %v", d)
	}
	// get by number, list filters
	if rec := h.do(t, "GET", "/orders/by-number/so-2026-000001", "viewer", nil); rec.Code != 200 {
		t.Fatalf("by number: %d", rec.Code)
	}
	page := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders?status=delivered&channel=messenger&from=2026-11-18&to=2026-11-18", "viewer", nil))
	if len(page.Data) != 1 {
		t.Fatalf("filtered list: %d", len(page.Data))
	}
	page = testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders?status=draft", "viewer", nil))
	if len(page.Data) != 0 {
		t.Fatalf("status filter leaked: %d", len(page.Data))
	}
	if rec := h.do(t, "GET", "/orders?status=shipped", "viewer", nil); rec.Code != 400 {
		t.Fatalf("bad status filter: %d", rec.Code)
	}
}

func TestAutoApproveWithoutShieldAndSubmit(t *testing.T) {
	h := setup(t)
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["submit"] = true
	o := h.create(t, body)
	// default verification_mode=shield, but no module provides contracts.Risk → auto-approved
	if o.Status != contracts.StatusReadyForDispatch || o.ReservationStatus != "active" {
		t.Fatalf("status %s reservation %s", o.Status, o.ReservationStatus)
	}
	// with a Risk provider orders wait for shield
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{})
	o = h.create(t, body)
	if o.Status != contracts.StatusPendingVerification {
		t.Fatalf("with shield: %s", o.Status)
	}
}

func TestRejectsUnavailableAndFlagsPreOrder(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	rec := h.do(t, "POST", "/orders", "sales", orderBody(ln(h.shawl.ID, "1")))
	if rec.Code != 422 || testkit.ProblemCode(rec) != "product_unavailable" {
		t.Fatalf("off-season hidden: %d %s", rec.Code, rec.Body)
	}
	rec = h.do(t, "POST", "/orders", "sales", orderBody(ln(uuid.New(), "1")))
	if rec.Code != 400 {
		t.Fatalf("unknown product: %d %s", rec.Code, rec.Body)
	}
	rec = h.do(t, "POST", "/orders", "sales", orderBody(ln(h.panjabi.ID, "1.5")))
	if rec.Code != 400 {
		t.Fatalf("fractional pcs: %d %s", rec.Code, rec.Body)
	}
	o := h.create(t, orderBody(ln(h.lehenga.ID, "1"), ln(h.panjabi.ID, "1")))
	if !o.HasPreOrder || !o.Lines[0].PreOrder || o.Lines[0].PriceRule != contracts.RulePreOrder {
		t.Fatalf("pre-order not flagged: %+v", o.Lines[0])
	}
	// BUG-0502: other modules see it (shield caps the advance of goods not ready to ship)
	if snap, err := ports.MustGet[contracts.Orders](h.env.Deps.Ports).GetOrder(context.Background(), h.env.Tenant, o.ID); err != nil || !snap.HasPreOrder {
		t.Fatalf("snapshot has_pre_order: %v %v", snap.HasPreOrder, err)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil))
	h.inv.mu.Lock()
	lines := h.inv.res["order:"+o.ID.String()].lines
	h.inv.mu.Unlock()
	if len(lines) != 1 || lines[0].ProductID != h.panjabi.ID {
		t.Fatalf("pre-order line must not be reserved: %+v", lines)
	}
	// out of stock: 3 sarees in stock
	rec = h.do(t, "POST", "/orders", "sales", func() map[string]any {
		b := orderBody(ln(h.saree.ID, "4"))
		b["submit"] = true
		return b
	}())
	if rec.Code != 422 || testkit.ProblemCode(rec) != "insufficient_stock" {
		t.Fatalf("insufficient stock: %d %s", rec.Code, rec.Body)
	}
	// nothing half-created: the failed submit rolled back
	page := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders", "viewer", nil))
	if len(page.Data) != 1 {
		t.Fatalf("orders after failed submit: %d", len(page.Data))
	}
}

func TestDeliveryZonesVATAndSettings(t *testing.T) {
	h := setup(t)
	h.cat.setTax(h.panjabi.ID, 1500)
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["shipping_address"] = map[string]any{"line1": "Zindabazar", "district": "Sylhet"}
	q := testkit.JSON[sales.Order](t, h.do(t, "POST", "/quote", "sales", body))
	// VAT-inclusive 15%: ৳2500 contains ৳326.09 → 32609; outside Dhaka ৳130
	if q.DeliveryChargeMinor != 13000 || q.TaxMinor != 32609 || q.TotalMinor != 263000 || q.SubtotalMinor != 217391 {
		t.Fatalf("inclusive: delivery %d tax %d subtotal %d total %d", q.DeliveryChargeMinor, q.TaxMinor, q.SubtotalMinor, q.TotalMinor)
	}
	if len(q.Taxes) != 1 || q.Taxes[0].Code != "VAT15" {
		t.Fatalf("tax summary %+v", q.Taxes)
	}
	h.setSettings(t, map[string]any{"vat_inclusive": false, "free_delivery_over_minor": 250000, "delivery_charge_outside_dhaka_minor": 15000})
	q = testkit.JSON[sales.Order](t, h.do(t, "POST", "/quote", "sales", body))
	if q.DeliveryChargeMinor != 0 || q.TaxMinor != 37500 || q.TotalMinor != 287500 {
		t.Fatalf("exclusive + free delivery: delivery %d tax %d total %d", q.DeliveryChargeMinor, q.TaxMinor, q.TotalMinor)
	}
	// manual discount needs the setting
	h.setSettings(t, map[string]any{"allow_manual_discounts": false})
	body["discount_minor"] = 1000
	if rec := h.do(t, "POST", "/quote", "sales", body); rec.Code != 422 || testkit.ProblemCode(rec) != "manual_discounts_disabled" {
		t.Fatalf("manual discount: %d %s", rec.Code, rec.Body)
	}
	// order prefix
	h.setSettings(t, map[string]any{"order_prefix": "DT", "allow_manual_discounts": true})
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if o.Number != "DT-2026-000001" {
		t.Fatalf("number %s", o.Number)
	}
}

func TestCancelReleasesStockAndVoucher(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	body := orderBody(ln(h.panjabi.ID, "2"))
	body["voucher_code"] = "EID10"
	rec := h.do(t, "POST", "/orders", "sales", body)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "vouchers_unavailable" {
		t.Fatalf("voucher without play: %d %s", rec.Code, rec.Body)
	}
	vs := newFakeVouchers()
	vs.percent["EID10"] = 1000
	ports.Replace[contracts.Vouchers](h.env.Deps.Ports, vs)
	rec = h.do(t, "POST", "/orders", "sales", map[string]any{"channel": "web", "customer": map[string]any{"phone": "01811000000"},
		"shipping_address": map[string]any{"line1": "x", "district": "Dhaka"}, "lines": []any{ln(h.panjabi.ID, "1")}, "voucher_code": "NOPE"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "voucher_not_found" {
		t.Fatalf("unknown voucher: %d %s", rec.Code, rec.Body)
	}
	o := h.create(t, body)
	if o.VoucherDiscountMinor != 50000 || o.TotalMinor != 457000 || !o.VoucherApplied {
		t.Fatalf("voucher: discount %d total %d", o.VoucherDiscountMinor, o.TotalMinor)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil))
	if !vs.isRedeemed("EID10") || !o.VoucherRedeemed {
		t.Fatal("voucher not redeemed on confirm")
	}
	rec = h.do(t, "POST", "/orders/"+o.ID.String()+"/cancel", "sales", map[string]any{"reason": "customer changed mind"})
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	if o.Status != contracts.StatusCancelled || o.CancelReason != "customer changed mind" || o.CancelledAt == nil {
		t.Fatalf("cancel: %+v", o)
	}
	if h.inv.status("order:"+o.ID.String()) != contracts.ReservationReleased || vs.isRedeemed("EID10") {
		t.Fatal("cancel did not release stock and voucher")
	}
	evs := h.events(t, o.ID.String())
	last := evs[len(evs)-1]
	if last.Type != "sales.order.cancelled" || last.Data["cancel_reason"] != "customer changed mind" {
		t.Fatalf("cancel event: %v", last)
	}
	for _, e := range evs {
		b, _ := json.Marshal(e.Data)
		if strings.Contains(string(b), "EID10") {
			t.Fatalf("voucher code leaked into %s", e.Type)
		}
	}
	// flag off → vouchers rejected
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(context.Background(), &tid, sales.FlagVouchers, false, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := h.do(t, "POST", "/quote", "sales", body); rec.Code != 422 || testkit.ProblemCode(rec) != "vouchers_unavailable" {
		t.Fatalf("flag off: %d %s", rec.Code, rec.Body)
	}
}

func TestRefusedReturnedAndCustomerReturns(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	mk := func() sales.Order {
		b := orderBody(ln(h.panjabi.ID, "2"), ln(h.wrap.ID, "1"))
		b["submit"] = true
		o := h.create(t, b)
		testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
		return o
	}
	refused := mk()
	rec := h.transition(t, refused.ID, contracts.StatusRefused, map[string]any{"reason": "customer refused at the door"})
	testkit.Status(t, rec, 200)
	if o := testkit.JSON[sales.Order](t, rec); o.RefusedAt == nil || o.CODCollectedMinor != 0 {
		t.Fatalf("refused: %+v", o)
	}
	returned := mk()
	testkit.Status(t, h.transition(t, returned.ID, contracts.StatusReturned, map[string]any{"reason": "wrong address"}), 200)
	page := testkit.JSON[httpx.Page[sales.Return]](t, h.do(t, "GET", "/returns?order_id="+returned.ID.String(), "viewer", nil))
	if len(page.Data) != 1 || page.Data[0].Origin != "courier" || page.Data[0].State != "received" || len(page.Data[0].Lines) != 2 {
		t.Fatalf("courier return: %+v", page.Data)
	}

	// customer return on a delivered order
	delivered := mk()
	if rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": delivered.ID}); rec.Code != 422 ||
		testkit.ProblemCode(rec) != "order_not_delivered" {
		t.Fatalf("return before delivery: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.transition(t, delivered.ID, contracts.StatusDelivered, nil), 200)
	delivered = testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+delivered.ID.String(), "viewer", nil))
	pjLine := delivered.Lines[0]
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": delivered.ID, "reason": "size too small",
		"lines": []any{map[string]any{"order_line_id": pjLine.ID, "qty": "1"}}})
	testkit.Status(t, rec, 201)
	r := testkit.JSON[sales.Return](t, rec)
	if r.Number != "RET-2026-000002" || r.State != "requested" || r.RefundMinor != 250000 || !r.Restock {
		t.Fatalf("return: %+v", r)
	}
	// over-return
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": delivered.ID,
		"lines": []any{map[string]any{"order_line_id": pjLine.ID, "qty": "2"}}})
	if rec.Code != 400 {
		t.Fatalf("over-return: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do(t, "POST", "/returns/"+r.ID.String()+"/refund", "sales", nil); rec.Code != 409 {
		t.Fatalf("refund before receive: %d", rec.Code)
	}
	testkit.Status(t, h.do(t, "POST", "/returns/"+r.ID.String()+"/receive", "sales", map[string]any{"restock": true}), 200)
	rec = h.do(t, "POST", "/returns/"+r.ID.String()+"/refund", "sales", map[string]any{"refund_minor": 200000})
	testkit.Status(t, rec, 200)
	r = testkit.JSON[sales.Return](t, rec)
	if r.State != "refunded" || r.RefundMinor != 200000 || r.RefundedAt == nil {
		t.Fatalf("refunded: %+v", r)
	}
	got := eventTypes(h.events(t, r.ID.String()))
	if fmt.Sprint(got) != "[sales.return.requested sales.return.received sales.return.refunded]" {
		t.Fatalf("return events %v", got)
	}
	if rec := h.do(t, "POST", "/returns", "viewer", map[string]any{"order_id": delivered.ID}); rec.Code != 403 {
		t.Fatalf("viewer created a return: %d", rec.Code)
	}
	// flag off
	tid := h.env.Tenant
	_ = h.env.Deps.Flags.Set(context.Background(), &tid, sales.FlagReturns, false, "test")
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": delivered.ID})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "returns_disabled" {
		t.Fatalf("returns flag off: %d %s", rec.Code, rec.Body)
	}
}
