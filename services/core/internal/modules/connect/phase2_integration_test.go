package connect_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

// P2i (NEW-16): a Meta data deletion request disconnects the person's catalog at once, tells the owner (one-click
// reconnect), and leaves an ops review with a deadline; connecting the same catalog again brings it back.
func TestMetaDeletionDisconnectsTheCatalog(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	ports.Replace[contracts.MetaPrivacy](w.env.Deps.Ports, fakeMetaPrivacy{})
	conn := w.connectPlatform(commerce.PlatformMetaCatalog)
	c := w.conn(conn)
	hash := fakeHash(commerce.SimMetaUserID(c.ExternalAccountID))
	rv := ports.MustGet[contracts.MetaCatalogReview](w.env.Deps.Ports)
	if refs, err := rv.FlagMetaCatalogUser(w.ctx, hash, "DELREQ0000000000000A"); err != nil || len(refs) != 1 {
		t.Fatalf("flag %v %v", refs, err)
	}
	got := w.conn(conn)
	if got.Status != connect.StatusDisconnected || got.Credentials != nil || got.PrivacyReview == nil || got.PrivacyReview.DisconnectedAt == nil ||
		got.PrivacyReview.DueAt == nil || !got.PrivacyReview.DueAt.Equal(w.env.Clock.Now().Add(7*24*time.Hour)) {
		t.Fatalf("after the deletion request %+v %+v", got.Status, got.PrivacyReview)
	}
	n := notes.titled("Your Meta catalog was disconnected")
	if len(n) != 1 || n[0].Data["action_path"] != "/apps/connections/"+conn.String() || strings.Contains(n[0].Data["body"], hash) {
		t.Fatalf("owner notice %+v", n)
	}
	// a retry of closer's job changes nothing
	if refs, _ := rv.FlagMetaCatalogUser(w.ctx, hash, "DELREQ0000000000000A"); len(refs) != 0 || len(notes.titled("Your Meta catalog was disconnected")) != 1 {
		t.Fatal("a retry flagged or notified again")
	}
	ops := ports.MustGet[contracts.ConnectOps](w.env.Deps.Ports)
	rows, err := ops.OpsPrivacyReviews(w.ctx, "", 10)
	if err != nil || len(rows) != 1 || rows[0].DueAt == nil || rows[0].DisconnectedAt == nil || rows[0].Overdue {
		t.Fatalf("ops review %+v %v", rows, err)
	}
	w.env.Clock.Advance(8 * 24 * time.Hour)
	if rows, _ := ops.OpsPrivacyReviews(w.ctx, "", 10); !rows[0].Overdue {
		t.Fatal("the review's deadline passed unnoticed")
	}
	w.relogin() // eight days later
	// one-click recovery: the shop connects the same catalog again (another admin) → the same connection comes back
	back := w.connectSameAccount(commerce.PlatformMetaCatalog, c.ExternalAccountID, c.ShopDomain)
	if back.Query().Get("connection") != conn.String() {
		t.Fatalf("reconnect landed on %s", back)
	}
	if got := w.conn(conn); got.Status != connect.StatusActive {
		t.Fatalf("revived %+v", got.Status)
	}
	// ops closes the review: keep
	if _, err := w.invoke(connect.ActionResolveReview, true, `{"connection_id":"`+conn.String()+`","decision":"keep","reason":"the shop reconnected with its current admin"}`); err != nil {
		t.Fatal(err)
	}
	if got := w.conn(conn); got.PrivacyReview != nil {
		t.Fatalf("review not closed %+v", got.PrivacyReview)
	}
	var n2 int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action IN ('connect.connection.privacy_review_flagged',
			'connect.connection.disconnected','connect.connection.privacy_review_resolved') AND resource_id=$1`, conn.String()).Scan(&n2)
	})
	if n2 < 3 {
		t.Fatalf("audit entries %d", n2)
	}
}

// P2j (NEW-20): automatic courier booking is the merchant's per-connection switch, off by default, answered to
// shield through contracts.ConnectPolicies.
func TestAutoCourierBookingSwitch(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	pol := ports.MustGet[contracts.ConnectPolicies](w.env.Deps.Ports)
	if on, err := pol.AutoCourierBooking(w.ctx, w.tid, conn); err != nil || on {
		t.Fatalf("default %v %v", on, err)
	}
	if c := testkit.JSON[connect.Connection](t, w.call("PATCH", "/v1/connect/connections/"+conn.String(), map[string]any{"auto_courier_booking": true}, 200)); !c.Settings.AutoCourierBooking {
		t.Fatal("not saved")
	}
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, conn); !on {
		t.Fatal("switch on not answered")
	}
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, uuid.New()); on {
		t.Fatal("an unknown connection answered on")
	}
	w.call("DELETE", "/v1/connect/connections/"+conn.String(), nil, 200)
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, conn); on {
		t.Fatal("a disconnected connection answered on")
	}
}

// P2k (NEW-22): a WooCommerce connection is attached only when the starter types the one-time code owletly placed in
// the shop; wrong codes count; "assist me" reaches ops.
func TestWooCommerceShopCodeAndAssist(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	sim := w.env.Deps.Integr.CommerceSimulator()
	roundTrip := func() *url.URL {
		start, cookie := w.startFlow("/v1/connect/connections", map[string]any{"platform": "woocommerce", "return_path": "/apps"})
		u, _ := url.Parse(start.AuthorizeURL)
		form := u.Query()
		form.Set("decision", "allow")
		form.Set("shop_name", "Woo shop")
		dec := w.env.Do(t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		cb := w.env.Do(t, "GET", pathOf(t, dec.Header().Get("Location")), "", nil, "Cookie", cookie) // the starter's own browser
		back, _ := url.Parse(cb.Header().Get("Location"))
		return back
	}
	back := roundTrip()
	if back.Query().Get("connect") != "confirm" || back.Query().Get("verify") != "1" || w.connectionCount() != 0 {
		t.Fatalf("WooCommerce connected without the shop code: %s (%d)", back, w.connectionCount())
	}
	tok := back.Query().Get("confirm")
	pend := testkit.JSON[connect.PendingConsent](t, w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": tok}, 200))
	if pend.Verification == nil || !pend.Verification.Required || !pend.Verification.Placed || !strings.Contains(pend.Verification.Where, "Webhooks") ||
		pend.Verification.AttemptsLeft != 5 {
		t.Fatalf("pending %+v", pend.Verification)
	}
	code := sim.SimLatestVerificationCode(commerce.PlatformWooCommerce)
	if len(code) != 8 || strings.Contains(w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": tok}, 200).Body.String(), code) {
		t.Fatalf("code %q shown or missing", code)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok}); testkit.ProblemCode(rec) != "shop_code_required" {
		t.Fatalf("no code %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 4; i++ {
		if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": "00000000"}); testkit.ProblemCode(rec) != "shop_code_invalid" {
			t.Fatalf("wrong code %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": "00000000"}); testkit.ProblemCode(rec) != "shop_code_failed" {
		t.Fatalf("fifth wrong code %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": code}); rec.Code == 200 || w.connectionCount() != 0 {
		t.Fatal("a dropped request still connected")
	}
	// again, with the code from the shop: connected, and the code leaves the shop
	back = roundTrip()
	tok, code = back.Query().Get("confirm"), sim.SimLatestVerificationCode(commerce.PlatformWooCommerce)
	res := testkit.JSON[connect.ConsentResult](t, w.call("POST", "/v1/connect/consent/confirm", map[string]any{"confirm": tok, "code": code}, 200))
	if res.Outcome != "connected" || w.connectionCount() != 1 {
		t.Fatalf("confirmed %+v", res)
	}
	if sim.SimVerificationCodeByShop(commerce.PlatformWooCommerce, res.Connection.ShopDomain) != "" {
		t.Fatal("the verification code stayed in the shop")
	}
	// an operator assisting a shop by hand switches the code off for the workspace
	w.setConnect(map[string]any{"woocommerce_shop_code": false})
	if back := roundTrip(); back.Query().Get("connect") != "connected" {
		t.Fatalf("assisted connect %s", back)
	}

	// assist me
	w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "ebay"}, 400)
	a := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce",
		"shop": "https://shop.example.com", "message": "the code page never loads"}, 201))
	if a.Status != "open" || a.RequestedBy == "" {
		t.Fatalf("assist %+v", a)
	}
	if b := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce"}, 201)); b.ID != a.ID {
		t.Fatal("a second open request for the same platform")
	}
	list, err := w.invoke(connect.ActionListAssist, false, `{"status":"open"}`)
	raw, _ := json.Marshal(list)
	if err != nil || len(list.(map[string]any)["data"].([]map[string]any)) != 1 || strings.Contains(string(raw), "never loads") {
		t.Fatalf("ops list %v %v", list, err)
	}
	if _, err := w.invoke(connect.ActionHandleAssist, true, `{"request_id":"`+a.ID.String()+`","status":"in_progress","note":"we will call you at 3 pm"}`); err != nil {
		t.Fatal(err)
	}
	if len(notes.titled("Owletly's team answered your connection request")) != 1 {
		t.Fatal("the merchant was not told")
	}
	if c := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests/"+a.ID.String()+"/cancel", nil, 200)); c.Status != "cancelled" || c.OpsNote == "" {
		t.Fatalf("cancelled %+v", c)
	}
	w.call("POST", "/v1/connect/assist-requests/"+a.ID.String()+"/cancel", nil, 409)
}

// P2l (NEW-23): stock the channel holds (FBA) is counted separately: its orders never reserve the merchant's stock,
// the channel's count goes down with them, and the owner corrects it by hand (audited, with history).
func TestChannelHeldStock(t *testing.T) {
	w := newWorld(t)
	am := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	pid := w.product("FBA-1", 70000, 5)
	l := linkFor(t, w.publishTo(am, pid), pid)
	w.simCtl(am).SetChannelHeld(l.ExternalVariantID, true)
	w.call("PATCH", "/v1/connect/links/"+l.ID.String(), map[string]any{"channel_held": true}, 200)
	w.call("PUT", "/v1/connect/links/"+l.ID.String()+"/channel-stock", map[string]any{"qty": 10}, 400)
	got := testkit.JSON[connect.Link](t, w.call("PUT", "/v1/connect/links/"+l.ID.String()+"/channel-stock",
		map[string]any{"qty": 10, "reason": "FBA inventory report 7 Dec"}, 200))
	if got.ChannelQty == nil || *got.ChannelQty != qty.Int(10) || got.ChannelQtySource != "owner" {
		t.Fatalf("corrected %+v", got)
	}
	// an FBA order: Amazon ships from its own stock
	w.simulate(am, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 2), "fulfilled_by_channel": true}})
	w.settle()
	if a := w.available(pid); a != qty.Int(5) {
		t.Fatalf("the FBA order reserved the shop's own stock: %s available", a)
	}
	loc := testkit.JSON[connect.ChannelLocation](t, w.call("GET", "/v1/connect/connections/"+am.String()+"/channel-stock", nil, 200))
	if loc.Name != "Amazon fulfilment (FBA)" || len(loc.Lines) != 1 || loc.Lines[0].Qty == nil || *loc.Lines[0].Qty != qty.Int(8) || loc.Lines[0].Source != "order" {
		t.Fatalf("channel location %+v", loc)
	}
	hist := testkit.JSON[struct {
		Data []connect.ChannelStockCorrection `json:"data"`
	}](t, w.call("GET", "/v1/connect/links/"+l.ID.String()+"/channel-stock/history", nil, 200)).Data
	if len(hist) != 1 || hist[0].AfterQty != qty.Int(10) || hist[0].Reason != "FBA inventory report 7 Dec" || hist[0].Actor == "" {
		t.Fatalf("history %+v", hist)
	}
	// the channel's own count
	ref := testkit.JSON[connect.ChannelLocation](t, w.call("POST", "/v1/connect/connections/"+am.String()+"/channel-stock/refresh", nil, 200))
	n, _ := w.simCtl(am).ChannelAvailable(l.ExternalVariantID)
	if ref.Lines[0].Qty == nil || *ref.Lines[0].Qty != qty.Int(n) || ref.Lines[0].Source != "channel" {
		t.Fatalf("refreshed %+v (channel %d)", ref.Lines, n)
	}
	// the shop's own listing is not corrected here
	shop := w.connectPlatform(commerce.PlatformShopify)
	own := linkFor(t, w.publishTo(shop, pid), pid)
	if rec := w.env.Do(t, "PUT", "/v1/connect/links/"+own.ID.String()+"/channel-stock", w.owner, map[string]any{"qty": 1, "reason": "nope nope"}); testkit.ProblemCode(rec) != "not_channel_held" {
		t.Fatalf("own stock corrected %d", rec.Code)
	}
}

// P2m (NEW-32): supplier orders for a trusted supplier are confirmed and placed automatically on the merchant's own
// AliExpress account (never paid by owletly); other suppliers still wait for the owner.
func TestAutoSupplierOrders(t *testing.T) {
	w := newWorld(t)
	ae := w.connectPlatform(commerce.PlatformAliExpress)
	w.settle()
	offers := testkit.JSON[struct {
		Data []commerce.SourcingOffer `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/offers?connection_id="+ae.String()+"&q=saree", nil, 200)).Data
	var first, second *commerce.SourcingOffer
	for i := range offers {
		switch {
		case first == nil:
			first = &offers[i]
		case second == nil && offers[i].Supplier != first.Supplier:
			second = &offers[i]
		}
	}
	if first == nil || second == nil {
		t.Fatalf("offers of two suppliers needed: %+v", offers)
	}
	imp := func(o commerce.SourcingOffer, sku string) uuid.UUID {
		res := testkit.JSON[struct {
			Product struct {
				ID uuid.UUID `json:"id"`
			} `json:"product"`
		}](t, w.call("POST", "/v1/connect/sourcing/import?connection_id="+ae.String(), map[string]any{"offer_id": o.ExternalID, "sku": sku, "price_minor": 150000}, 201))
		w.receive(res.Product.ID, 5)
		return res.Product.ID
	}
	trusted, other := imp(*first, "AE-T-1"), imp(*second, "AE-O-1")
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"auto_order_suppliers": []string{"x"}}, 400) // not a sourcing platform
	c := testkit.JSON[connect.Connection](t, w.call("PATCH", "/v1/connect/connections/"+ae.String(), map[string]any{"auto_order_suppliers": []string{first.Supplier}}, 200))
	if len(c.Settings.AutoOrderSuppliers) != 1 {
		t.Fatalf("suppliers %+v", c.Settings)
	}
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000066"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: trusted, Qty: qty.Int(1)}, {ProductID: other, Qty: qty.Int(1)}},
		Currency: "BDT", Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if st := w.salesOrder(o.ID).Status; st != contracts.StatusReadyForDispatch {
		t.Skipf("the order is %s, not ready for dispatch, in this module set", st)
	}
	list := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o.ID.String(), nil, 200)).Data
	if len(list) != 1 {
		t.Fatalf("supplier orders %+v (only the trusted supplier's is automatic)", list)
	}
	so := list[0]
	if !so.Auto || so.Supplier != first.Supplier || so.Status != "placed" || so.ExternalOrderID == "" || so.ConfirmedBy == "" {
		t.Fatalf("automatic supplier order %+v", so)
	}
	// owletly never pays the supplier: the order waits for payment in the owner's own account
	if so.Status == "paid" {
		t.Fatal("owletly paid a supplier")
	}
	// the kill switch stops it
	w.flag(connect.FlagSourcingAutoOrder, false)
	o2, _ := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000067"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: trusted, Qty: qty.Int(1)}}, Currency: "BDT", Submit: true})
	w.settle()
	if l := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o2.ID.String(), nil, 200)).Data; len(l) != 0 {
		t.Fatalf("flag off still ordered %+v", l)
	}
}

// P2n: NEW-33 the owner dismisses a failed import the channel cannot have paid out (ops decides the others);
// NEW-35 ops opens an account-move window; NEW-37 one explicit default location gets the unmapped stock, never twice.
func TestOpsDecisionsAndDefaultLocation(t *testing.T) {
	w := newWorld(t)
	// NEW-33: a WooCommerce cash-on-delivery order is not collected by the channel → the owner dismisses it
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	unknown := w.links(woo, "unmatched")
	if len(unknown) == 0 {
		t.Fatal("no unmatched WooCommerce listing")
	}
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(unknown[0].ExternalVariantID, 1), "payment_method": "cod"}})
	w.sync(woo, "orders")
	var failed connect.OrderLink
	for _, l := range w.orderLinks(woo) {
		if l.State == "failed" {
			failed = l
		}
	}
	if failed.PlatformCollected {
		t.Fatalf("expected a merchant-collected order %+v", failed)
	}
	if d := testkit.JSON[connect.OrderLink](t, w.call("POST", "/v1/connect/order-links/"+failed.ID.String()+"/dismiss", map[string]any{"reason": "a test order"}, 200)); d.State != "skipped" {
		t.Fatalf("owner dismissal %+v", d)
	}

	// NEW-35: another account is refused until ops opens a window; then the connection moves and keeps its id
	sim := w.env.Deps.Integr.CommerceSimulator()
	key, acct, _ := sim.APIKey("whop", "Old Biz", "BDT")
	c := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/api-key", map[string]any{"platform": "whop", "api_key": key, "account_id": acct}, 201))
	newKey, newAcct, _ := sim.APIKey("whop", "New Owner Biz", "BDT")
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{"api_key": newKey}); testkit.ProblemCode(rec) != "account_mismatch" {
		t.Fatalf("move without ops %d %s", rec.Code, rec.Body.String())
	}
	if _, err := w.invoke(connect.ActionAllowAccountMove, true, `{"connection_id":"`+c.ID.String()+`","reason":"x"}`); err == nil {
		t.Fatal("a move without a real reason")
	}
	if _, err := w.invoke(connect.ActionAllowAccountMove, true, `{"connection_id":"`+c.ID.String()+`","reason":"the store was sold to New Owner Biz","hours":2}`); err != nil {
		t.Fatal(err)
	}
	if got := w.conn(c.ID); got.AccountMoveUntil == nil {
		t.Fatal("no move window")
	}
	moved := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", map[string]any{"api_key": newKey}, 200))
	if moved.ID != c.ID || moved.ExternalAccountID != newAcct || moved.MovedFromAccount != acct || moved.AccountMoveUntil != nil {
		t.Fatalf("moved %+v", moved)
	}
	// the window closed: moving back needs ops again
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{"api_key": key}); testkit.ProblemCode(rec) != "account_mismatch" {
		t.Fatalf("a second move %d", rec.Code)
	}

	// NEW-37: a second warehouse; one Shopify location mapped to the main warehouse; the other location is the
	// explicit default and shows only the stock no mapped location shows
	shop := w.connectPlatform(commerce.PlatformShopify)
	whs := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200)).Data
	main := whs[0].ID
	wh2 := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/warehouses", map[string]any{"code": "OUTLET", "name": "Outlet"}, 201)).ID
	pid := w.product("LOC-1", 30000, 4) // 4 in the main warehouse
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-LOC-2", "lines": []map[string]any{{"product_id": pid,
		"qty": 3, "warehouse_id": wh2, "unit_cost_minor": 100}}}, 201)
	locs := testkit.JSON[connect.LocationsResult](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/locations", nil, 200)).Data
	primary, pickup := locs[0].ExternalID, locs[1].ExternalID
	// one quantity at two locations is refused (the channel adds them up)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main, pickup: main}}, 400)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main}, "default_location_id": primary}, 400)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main}, "default_location_id": pickup}, 200)
	l := linkFor(t, w.publishTo(shop, pid), pid)
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/sync", map[string]any{"streams": []string{"inventory"}, "full": true}, 202)
	w.advance(10 * time.Second)
	acc := w.conn(shop).ExternalAccountID
	if n, ok := sim.SimLocationAvailable(commerce.PlatformShopify, acc, l.ExternalVariantID, primary); !ok || n != 4 {
		t.Fatalf("mapped location shows %d (%v), want 4", n, ok)
	}
	if n, ok := sim.SimLocationAvailable(commerce.PlatformShopify, acc, l.ExternalVariantID, pickup); !ok || n != 3 {
		t.Fatalf("default location shows %d (%v), want the 3 no mapped location shows", n, ok)
	}
}

// Every Phase 2 tenant table has FORCED row-level security and another workspace sees none of its rows.
func TestPhase2TablesAreIsolated(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	pid := w.product("ISO-P2", 50000, 1)
	sL, dL := linkFor(t, w.publishTo(shop, pid), pid), linkFor(t, w.publishTo(dz, pid), pid)
	w.settle()
	w.call("PUT", "/v1/connect/products/"+pid.String()+"/safety-buffer", map[string]any{"safety_qty": 1}, 200)
	w.simulate(dz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(dL.ExternalVariantID, 1)}})
	w.settle()
	w.env.Clock.Advance(5 * time.Minute)
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sL.ExternalVariantID, 1)}})
	w.settle()
	w.simulate(shop, map[string]any{"action": "settlement", "settlement_id": "ISO-1", "lines": []map[string]any{{"external_order_id": "NOPE", "type": "sale",
		"amount": map[string]any{"minor": 100, "currency": "BDT"}}}})
	w.sync(shop, "orders")
	w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce"}, 201)
	w.call("PATCH", "/v1/connect/links/"+dL.ID.String(), map[string]any{"channel_held": true}, 200)
	w.call("PUT", "/v1/connect/links/"+dL.ID.String()+"/channel-stock", map[string]any{"qty": 3, "reason": "FBD count"}, 200)

	tables := []string{"last_unit_decisions", "product_safety_buffers", "settlement_imports", "reconciliation_items", "assist_requests", "channel_stock_corrections"}
	other := testkit.NewTenant(t, w.env.DB)
	for _, tbl := range tables {
		var enabled, forced bool
		var mine, theirs int
		if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = ('connect.'||$1)::regclass`, tbl).Scan(&enabled, &forced)
		}); err != nil {
			t.Fatal(err)
		}
		_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&mine)
		})
		_ = w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&theirs)
		})
		if !enabled || !forced || mine == 0 || theirs != 0 {
			t.Errorf("connect.%s: rls=%v forced=%v mine=%d theirs=%d", tbl, enabled, forced, mine, theirs)
		}
	}
}

// Authorization of the Phase 2 routes: every role reads, only owner and admin act.
func TestPhase2Authz(t *testing.T) {
	env := testkit.New(t, connect.New())
	viewer, sales, admin := env.Token(t, "viewer"), env.Token(t, "sales"), env.Token(t, "admin")
	id := uuid.NewString()
	manage := []struct{ method, path string }{
		{"POST", "/v1/connect/last-unit/" + id + "/approve"}, {"POST", "/v1/connect/last-unit/" + id + "/keep"},
		{"PUT", "/v1/connect/products/" + id + "/safety-buffer"}, {"POST", "/v1/connect/connections/" + id + "/settlements/import"},
		{"POST", "/v1/connect/settlements/" + id + "/rerun"}, {"POST", "/v1/connect/reconciliation/" + id + "/accept"},
		{"POST", "/v1/connect/reconciliation/" + id + "/ignore"}, {"POST", "/v1/connect/reconciliation/" + id + "/retry"},
		{"POST", "/v1/connect/assist-requests"}, {"POST", "/v1/connect/assist-requests/" + id + "/cancel"},
		{"POST", "/v1/connect/connections/" + id + "/channel-stock/refresh"}, {"PUT", "/v1/connect/links/" + id + "/channel-stock"},
	}
	for _, r := range manage {
		for _, tok := range []string{viewer, sales} {
			if rec := env.Do(t, r.method, r.path, tok, map[string]any{}); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s by a non-manager = %d", r.method, r.path, rec.Code)
			}
		}
		if rec := env.Do(t, r.method, r.path, admin, map[string]any{}); rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Errorf("%s %s by an admin = %d", r.method, r.path, rec.Code)
		}
	}
	for _, p := range []string{"/v1/connect/last-unit", "/v1/connect/products/" + id + "/safety-buffer", "/v1/connect/connections/" + id + "/settlements",
		"/v1/connect/reconciliation", "/v1/connect/assist-requests", "/v1/connect/connections/" + id + "/channel-stock",
		"/v1/connect/links/" + id + "/channel-stock/history"} {
		if rec := env.Do(t, "GET", p, viewer, nil); rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Errorf("GET %s by a viewer = %d", p, rec.Code)
		}
		if rec := env.Do(t, "GET", p, "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s anonymously = %d", p, rec.Code)
		}
	}
}
