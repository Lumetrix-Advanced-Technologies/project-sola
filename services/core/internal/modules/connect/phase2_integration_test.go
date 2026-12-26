package connect_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Alpha Phase 2 (2026-12-07; alpha-plan §5 P2g-P2n). One test per task; each fails before its change.

// captured notices (contracts.Notifier)
type fakeNotifier struct {
	mu      sync.Mutex
	notices []contracts.Notice
}

func (f *fakeNotifier) Notify(_ context.Context, _ uuid.UUID, n contracts.Notice) (contracts.NoticeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notices = append(f.notices, n)
	return contracts.NoticeResult{Queued: 1}, nil
}

func (f *fakeNotifier) titled(title string) []contracts.Notice {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.Notice
	for _, n := range f.notices {
		if n.Data["title"] == title {
			out = append(out, n)
		}
	}
	return out
}

func (w *world) notifier() *fakeNotifier {
	w.t.Helper()
	n := &fakeNotifier{}
	ports.Replace[contracts.Notifier](w.env.Deps.Ports, n)
	return n
}

// setConnect merges values into the workspace's connect settings layer.
func (w *world) setConnect(values map[string]any) {
	w.t.Helper()
	tid := w.tid
	layer, err := w.env.Deps.Settings.Get(w.ctx, &tid, connect.ModuleID)
	if err != nil {
		w.t.Fatal(err)
	}
	for k, v := range values {
		layer[k] = v
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, &tid, connect.ModuleID, layer, "test"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) invoke(key string, tenant bool, input string) (any, error) {
	call := module.ActionCall{Key: key, Confirm: true, Input: []byte(input), Actor: audit.System("ops-test")}
	if tenant {
		call.TenantID = &w.tid
	}
	return w.env.Deps.Platform.Registry.Invoke(w.ctx, call, w.env.Deps.Audit)
}

func (w *world) lastUnit(status string) []connect.LastUnitDecision {
	w.t.Helper()
	return testkit.JSON[struct {
		Data []connect.LastUnitDecision `json:"data"`
	}](w.t, w.call("GET", "/v1/connect/last-unit?status="+status, nil, 200)).Data
}

// P2g (NEW-10): the import that reaches owletly first keeps the last unit; imports within the tie window are told
// apart by the channel's own order time, then the fixed channel order; the losing order is cancelled automatically
// on the merchant's own stores and waits for the owner on Daraz; the winner gets the freed stock; an order that just
// finds no stock (no competing channel order) is never cancelled.
func TestLastUnitDecisions(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	shop := w.connectPlatform(commerce.PlatformShopify)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	sh, dd := w.simCtl(shop), w.simCtl(dz)
	order := func(conn uuid.UUID, l connect.Link, secondsAgo int) string {
		return extID(t, w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
			"placed_seconds_ago": secondsAgo}}))
	}
	linked := func(pid uuid.UUID) (connect.Link, connect.Link) {
		return linkFor(t, w.publishTo(shop, pid), pid), linkFor(t, w.publishTo(dz, pid), pid)
	}
	salesOf := func(conn uuid.UUID, ext string) contracts.OrderSnapshot {
		l := w.orderLinks(conn)[ext]
		if l.OrderID == nil {
			t.Fatalf("order %s not imported: %+v", ext, l)
		}
		return w.salesOrder(*l.OrderID)
	}

	// 1. arrival: Daraz first, Shopify five minutes later (outside the 120 s window) → Shopify declined, automatically
	a := w.product("LU-A", 50000, 1)
	sA, dA := linked(a)
	w.settle()
	dFirst := order(dz, dA, 0)
	w.settle()
	w.env.Clock.Advance(5 * time.Minute)
	sLate := order(shop, sA, 0)
	w.settle()
	ds := w.lastUnit("")
	if len(ds) != 1 || ds[0].Rule != "arrival" || ds[0].Action != "auto_cancel" || ds[0].Status != "cancelled" || ds[0].CancelOnChannel != "done" ||
		ds[0].LoserPlatform != commerce.PlatformShopify || ds[0].LoserExternalID != sLate {
		t.Fatalf("arrival decision %+v", ds)
	}
	if st := salesOf(shop, sLate).Status; st != contracts.StatusCancelled {
		t.Fatalf("the declined Shopify order is %s in owletly", st)
	}
	if o, err := sh.(commerce.Provider).GetOrder(w.ctx, sLate); err != nil || o.Status != commerce.OrderCancelled {
		t.Fatalf("the declined order on Shopify %v %v", o.Status, err)
	}
	// Shopify restocks the cancelled order's unit; owletly pushes its own 0 again at once (no reconcile wait), so the
	// last unit is not offered on Shopify a second time
	if n, _ := sh.ChannelAvailable(sA.ExternalVariantID); n != 0 {
		t.Fatalf("Shopify offers %d after cancelling the losing order, want 0", n)
	}
	if so := salesOf(dz, dFirst); so.Status == contracts.StatusCancelled || so.ReservationRef == "" {
		t.Fatalf("the first order lost its unit %+v", so.Status)
	}
	if len(notes.titled("Two channels sold the last unit")) != 1 {
		t.Fatal("the owner was not told")
	}

	// 2. tie: Shopify reaches owletly first, but the Daraz order was placed earlier on Daraz → Daraz wins; the
	// Shopify order (holding the unit) is cancelled and its unit goes to the Daraz order
	b := w.product("LU-B", 50000, 1)
	sB, dB := linked(b)
	w.settle()
	sFirst := order(shop, sB, 0)
	w.settle()
	w.env.Clock.Advance(30 * time.Second)
	dEarlier := order(dz, dB, 90)
	w.settle()
	d := w.lastUnit("")[0]
	if d.Rule != "channel_time" || d.LoserExternalID != sFirst || d.Status != "cancelled" || d.Action != "auto_cancel" {
		t.Fatalf("tie decision %+v", d)
	}
	if so := salesOf(dz, dEarlier); so.ReservationRef == "" || so.Status == contracts.StatusCancelled {
		t.Fatalf("the winner did not get the freed unit: %+v", so)
	}
	if a := w.available(b); a != qty.Int(0) {
		t.Fatalf("available after the swap %s", a)
	}
	if n, _ := sh.ChannelAvailable(sB.ExternalVariantID); n != 0 {
		t.Fatalf("Shopify offers %d after cancelling the order that held the unit, want 0", n)
	}

	// 3. the Daraz order loses (Shopify placed earlier): cancelling on Daraz hurts the seller rating → owner approval
	c := w.product("LU-C", 50000, 1)
	sC, dC := linked(c)
	w.settle()
	dLoser := order(dz, dC, 0)
	w.settle()
	sWinner := order(shop, sC, 600)
	w.settle()
	pending := w.lastUnit("pending_approval")
	if len(pending) != 1 || pending[0].LoserExternalID != dLoser || pending[0].Action != "owner_approval" {
		t.Fatalf("owner approval %+v", pending)
	}
	if st := salesOf(dz, dLoser).Status; st == contracts.StatusCancelled {
		t.Fatal("a Daraz order was cancelled without the owner")
	}
	w.call("POST", "/v1/connect/last-unit/"+pending[0].ID.String()+"/approve", nil, 200)
	w.settle()
	if got := w.lastUnit("cancelled"); len(got) != 3 {
		t.Fatalf("approved decision not cancelled: %+v", w.lastUnit(""))
	}
	if st := salesOf(dz, dLoser).Status; st != contracts.StatusCancelled {
		t.Fatalf("approved Daraz order is %s", st)
	}
	if o, err := dd.(commerce.Provider).GetOrder(w.ctx, dLoser); err != nil || o.Status != commerce.OrderCancelled {
		t.Fatalf("the Daraz order was not cancelled on Daraz: %v %v", o.Status, err)
	}
	if so := salesOf(shop, sWinner); so.ReservationRef == "" {
		t.Fatal("the Shopify winner holds no stock")
	}
	w.call("POST", "/v1/connect/last-unit/"+pending[0].ID.String()+"/approve", nil, 409)

	// 4. automatic cancellation switched off: the owner keeps both (with a note)
	w.flag(connect.FlagLastUnitAutoCancel, false)
	e := w.product("LU-E", 50000, 1)
	sE, dE := linked(e)
	w.settle()
	order(dz, dE, 0)
	w.settle()
	w.env.Clock.Advance(10 * time.Minute)
	order(shop, sE, 0)
	w.settle()
	p := w.lastUnit("pending_approval")
	if len(p) != 1 || p[0].LoserPlatform != commerce.PlatformShopify {
		t.Fatalf("flag off %+v", p)
	}
	w.call("POST", "/v1/connect/last-unit/"+p[0].ID.String()+"/keep", map[string]any{}, 400)
	if k := testkit.JSON[connect.LastUnitDecision](t, w.call("POST", "/v1/connect/last-unit/"+p[0].ID.String()+"/keep",
		map[string]any{"note": "restocking two more tomorrow"}, 200)); k.Status != "kept" || k.DecidedBy == "" {
		t.Fatalf("kept %+v", k)
	}

	// 5. no competing channel order: owletly's stock is simply short — paused and alerted, never cancelled
	f := w.product("LU-F", 50000, 1)
	sF, _ := linked(f)
	w.settle()
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sF.ExternalVariantID, 2)}})
	w.settle()
	if n := len(w.lastUnit("")); n != 4 {
		t.Fatalf("an order without a competitor was contested (%d decisions)", n)
	}
	w.call("GET", "/v1/connect/last-unit?status=bogus", nil, 400)
}

// P2g: a product's safety buffer is withheld from slower channels (marketplaces by default; per connection
// switch), and reaching it pushes 0 to them at once, without the debounce.
func TestSafetyBufferAndInstantZero(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	pid := w.product("SB-1", 40000, 3)
	sL, dL := linkFor(t, w.publishTo(shop, pid), pid), linkFor(t, w.publishTo(dz, pid), pid)
	w.advance(10 * time.Second)
	sh, dd := w.simCtl(shop), w.simCtl(dz)
	w.call("PUT", "/v1/connect/products/"+pid.String()+"/safety-buffer", map[string]any{"safety_qty": -1}, 400)
	w.call("PUT", "/v1/connect/products/"+uuid.NewString()+"/safety-buffer", map[string]any{"safety_qty": 1}, 404)
	sb := testkit.JSON[connect.SafetyBuffer](t, w.call("PUT", "/v1/connect/products/"+pid.String()+"/safety-buffer", map[string]any{"safety_qty": 2}, 200))
	if sb.SafetyQty != 2 || sb.UpdatedBy == "" {
		t.Fatalf("buffer %+v", sb)
	}
	w.settle() // pushed at once
	if n, _ := dd.ChannelAvailable(dL.ExternalVariantID); n != 1 {
		t.Fatalf("Daraz (slower) shows %d, want 3 − 2", n)
	}
	if n, _ := sh.ChannelAvailable(sL.ExternalVariantID); n != 3 {
		t.Fatalf("Shopify shows %d, want 3", n)
	}
	// a sale on Shopify brings it to the buffer: Daraz goes to 0 at once (no clock advance)
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sL.ExternalVariantID, 1)}})
	w.settle()
	if n, _ := dd.ChannelAvailable(dL.ExternalVariantID); n != 0 {
		t.Fatalf("Daraz shows %d after the sale, want 0 without waiting for the debounce", n)
	}
	// the owner lets Daraz have the last units
	w.call("PATCH", "/v1/connect/connections/"+dz.String(), map[string]any{"withhold_safety_buffer": false}, 200)
	w.settle()
	if n, _ := dd.ChannelAvailable(dL.ExternalVariantID); n != 2 {
		t.Fatalf("Daraz shows %d without the buffer, want 2", n)
	}
	if got := testkit.JSON[connect.SafetyBuffer](t, w.call("GET", "/v1/connect/products/"+pid.String()+"/safety-buffer", nil, 200)); got.SafetyQty != 2 {
		t.Fatalf("read %+v", got)
	}
}

// P2h (NEW-12): a gateway's settlement report (adapter or CSV) books the orders it settles, books the fees kept on
// refunds as an expense, and queues what does not match for a person, who accepts, ignores or retries (recovery).
func TestGatewaySettlementsAndReconciliation(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	pid := w.product("ST-1", 100000, 20)
	l := linkFor(t, w.publishTo(shop, pid), pid)
	w.settle()
	place := func(ext string) (string, int64) {
		o := w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "external_id": ext}})
		w.settle()
		id := extID(t, o)
		return id, w.orderLinks(shop)[id].TotalMinor
	}
	aID, aTotal := place("")
	bID, bTotal := place("")
	cID, cTotal := place("")
	w.simulate(shop, map[string]any{"action": "status", "external_order_id": bID, "status": "refunded"})
	w.settle()
	if lb := w.orderLinks(shop)[bID]; lb.Settlement != "refunded" {
		t.Fatalf("refunded order link %+v", lb)
	}
	c := w.conn(shop)
	bal := func(code string) int64 {
		b, err := ports.MustGet[contracts.Ledger](w.env.Deps.Ports).BalanceOf(w.ctx, w.tid, code, w.env.Clock.Now())
		if err != nil {
			return 0 // not opened yet
		}
		return b.Balance.Minor
	}
	clearingBefore, feesBefore, bankBefore := bal(c.ClearingAccountCode), bal("6330"), bal("1110")
	sale := func(ext string, v int64) map[string]any {
		return map[string]any{"external_order_id": ext, "type": "sale", "amount": map[string]any{"minor": v, "currency": "BDT"}}
	}
	line := func(ext, typ string, v int64) map[string]any {
		return map[string]any{"external_order_id": ext, "type": typ, "amount": map[string]any{"minor": v, "currency": "BDT"}}
	}
	w.simulate(shop, map[string]any{"action": "settlement", "settlement_id": "BK-ST-1", "lines": []map[string]any{
		sale(aID, aTotal), line(aID, "fee", -2000), // matched
		sale(bID, bTotal), line(bID, "refund", -bTotal), line(bID, "fee", -1000), // refunded: the fee is kept
		sale(cID, 1),             // amount mismatch
		sale("NOT-OURS-9", 5000), // unknown order
	}})
	w.sync(shop, "orders") // the adapter's reports are pulled after the orders
	imps := testkit.JSON[struct {
		Data []connect.SettlementImport `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/settlements", nil, 200)).Data
	if len(imps) != 1 || imps[0].Source != "api" || imps[0].Matched != 2 || imps[0].Queued != 2 || imps[0].Status != "partial" {
		t.Fatalf("import %+v", imps)
	}
	if got := bal("6330") - feesBefore; got != 3000 {
		t.Fatalf("fees booked %d, want 2000 + 1000 kept on the refund", got)
	}
	if got := clearingBefore - bal(c.ClearingAccountCode); got != aTotal {
		t.Fatalf("clearing settled %d, want %d", got, aTotal)
	}
	if got := bal("1110") - bankBefore; got != aTotal-3000 {
		t.Fatalf("bank %d, want %d", got, aTotal-3000)
	}
	if la := w.orderLinks(shop)[aID]; la.Settlement != "gateway" || la.SettledAt == nil {
		t.Fatalf("settled link %+v", la)
	}
	if len(notes.titled("A settlement needs your review")) != 1 {
		t.Fatal("the owner was not asked to review")
	}
	items := testkit.JSON[struct {
		Data []connect.ReconciliationItem `json:"data"`
	}](t, w.call("GET", "/v1/connect/reconciliation?status=open", nil, 200)).Data
	reasons := map[string]connect.ReconciliationItem{}
	for _, it := range items {
		reasons[it.Reason] = it
	}
	if len(items) != 2 || reasons["no_order"].ExternalOrderID != "NOT-OURS-9" || reasons["amount_mismatch"].ExternalOrderID != cID {
		t.Fatalf("queue %+v", items)
	}
	// review gap (2026-12-11): the detail a person reads names the amounts in major units with the currency, and the
	// amounts are structured fields too (gross_minor, expected_minor) — never a bare count of minor units in the text
	mm := reasons["amount_mismatch"]
	if want := "the report settles ৳0.01, Owletly expected " + money.New(cTotal, "BDT").Format(); mm.Detail != want ||
		mm.GrossMinor != 1 || mm.ExpectedMinor == nil || *mm.ExpectedMinor != cTotal || mm.Currency != "BDT" {
		t.Fatalf("amount_mismatch detail %q (want %q), gross %d, expected %v", mm.Detail, want, mm.GrossMinor, mm.ExpectedMinor)
	}
	// human decisions: ignore needs a note; accept books as reported (the difference is an adjustment)
	w.call("POST", "/v1/connect/reconciliation/"+reasons["no_order"].ID.String()+"/ignore", map[string]any{}, 400)
	ig := testkit.JSON[connect.ReconciliationItem](t, w.call("POST", "/v1/connect/reconciliation/"+reasons["no_order"].ID.String()+"/ignore",
		map[string]any{"note": "another shop's order"}, 200))
	if ig.Status != "ignored" || ig.JournalEntryID != nil {
		t.Fatalf("ignored %+v", ig)
	}
	ac := testkit.JSON[connect.ReconciliationItem](t, w.call("POST", "/v1/connect/reconciliation/"+reasons["amount_mismatch"].ID.String()+"/accept",
		map[string]any{"note": "the gateway short-paid; claimed separately"}, 200))
	if ac.Status != "accepted" || ac.JournalEntryID == nil {
		t.Fatalf("accepted %+v", ac)
	}
	if lc := w.orderLinks(shop)[cID]; lc.Settlement != "gateway" {
		t.Fatalf("accepted order not settled %+v", lc)
	}
	w.call("POST", "/v1/connect/reconciliation/"+reasons["amount_mismatch"].ID.String()+"/accept", map[string]any{"note": "again"}, 409)
	if imps := testkit.JSON[struct {
		Data []connect.SettlementImport `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/settlements", nil, 200)).Data; imps[0].Status != "booked" || imps[0].Queued != 0 {
		t.Fatalf("import after the queue emptied %+v", imps[0])
	}

	// CSV + recovery: a settlement for an order owletly has not imported yet waits; once the import is fixed, a re-run
	// books it
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/pause", nil, 200)
	late := w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "external_id": "LATE-1"}})
	total := int64(late["order"].(map[string]any)["total"].(map[string]any)["minor"].(float64))
	w.settle()
	csv := "settlement_id,external_order_id,type,amount,currency,settled_at,description\n" +
		"CSV-7,LATE-1,sale," + moneyMajor(total) + ",BDT,2026-12-06,\n" +
		"CSV-7,LATE-1,fee,-10.00,BDT,2026-12-06,gateway fee\n"
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/settlements/import", map[string]any{"csv": "settlement_id,type\nX,teleport\n"}, 400)
	got := testkit.JSON[struct {
		Data []connect.SettlementImport `json:"data"`
	}](t, w.call("POST", "/v1/connect/connections/"+shop.String()+"/settlements/import", map[string]any{"csv": csv}, 201)).Data
	if len(got) != 1 || got[0].Source != "csv" || got[0].Queued != 1 || got[0].Matched != 0 {
		t.Fatalf("csv import %+v", got)
	}
	again := testkit.JSON[struct {
		Data []connect.SettlementImport `json:"data"`
	}](t, w.call("POST", "/v1/connect/connections/"+shop.String()+"/settlements/import", map[string]any{"csv": csv}, 201)).Data
	if again[0].ID != got[0].ID {
		t.Fatal("the same settlement was imported twice")
	}
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/resume", nil, 200)
	w.sync(shop, "orders")
	if ll := w.orderLinks(shop)["LATE-1"]; ll.State != "imported" {
		t.Fatalf("late order %+v", ll)
	}
	res := testkit.JSON[map[string]any](t, w.call("POST", "/v1/connect/settlements/"+got[0].ID.String()+"/rerun", nil, 200))
	if res["resolved"] != float64(1) {
		t.Fatalf("rerun %v", res)
	}
	if ll := w.orderLinks(shop)["LATE-1"]; ll.Settlement != "gateway" {
		t.Fatalf("recovered order not settled %+v", ll)
	}
	w.call("POST", "/v1/connect/settlements/"+uuid.NewString()+"/rerun", nil, 404)

	// flag off: adapters' reports are no longer pulled (CSV imports still work)
	w.flag(connect.FlagSettlementReports, false)
	w.simulate(shop, map[string]any{"action": "settlement", "settlement_id": "BK-ST-2", "lines": []map[string]any{sale("NOT-OURS-10", 100)}})
	w.env.Clock.Advance(7 * time.Hour) // past payouts_poll_interval_minutes
	w.relogin()
	w.sync(shop, "orders")
	if n := len(testkit.JSON[struct {
		Data []connect.SettlementImport `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/settlements", nil, 200)).Data); n != 2 {
		t.Fatalf("a report was pulled with the flag off (%d imports)", n)
	}
}

// moneyMajor formats minor units as a two-decimal major amount ("1234.50").
func moneyMajor(minor int64) string { return fmt.Sprintf("%d.%02d", minor/100, minor%100) }
