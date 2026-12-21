package connect_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Money review of the alpha's phases 1-2 (2026-12-08). Each test fails before its fix.

// The losing order of a last-unit contest is cancelled in owletly only when its channel cancelled (and refunded) it, or
// when the owner decided: Whop has no seller cancellation, so it is no longer on the default auto-cancel list, and a
// listed channel the adapter cannot cancel (Amazon here) is handed back to the owner instead of being cancelled on
// owletly's side alone, which left the buyer's paid order live on the channel.
func TestLastUnitAutoCancelNeverCancelsOnlyInOwletly(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	shop := w.connectPlatform(commerce.PlatformShopify)
	whop := w.connectPlatform(commerce.PlatformWhop)
	amz := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	order := func(conn uuid.UUID, l connect.Link) string {
		ext := extID(t, w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
		w.settle()
		w.sync(conn, "orders")
		return ext
	}
	statusOf := func(conn uuid.UUID, ext string) contracts.OrderStatus {
		l := w.orderLinks(conn)[ext]
		if l.OrderID == nil {
			t.Fatalf("order %s not imported: %+v", ext, l)
		}
		return w.salesOrder(*l.OrderID).Status
	}

	// 1. Whop loses by arrival: it waits for the owner (the default list is Shopify and WooCommerce)
	a := w.product("MB-LU-A", 50000, 1)
	sA, wA := linkFor(t, w.publishTo(shop, a), a), linkFor(t, w.publishTo(whop, a), a)
	w.settle()
	sFirst := order(shop, sA)
	w.env.Clock.Advance(5 * time.Minute)
	wLate := order(whop, wA)
	ds := w.lastUnit("")
	if len(ds) != 1 || ds[0].LoserPlatform != commerce.PlatformWhop || ds[0].Action != "owner_approval" || ds[0].Status != "pending_approval" {
		t.Fatalf("the Whop order was not left to the owner: %+v", ds)
	}
	// the decision names both orders as their channels number them (the owner looks them up there)
	if ds[0].LoserNumber == "" || ds[0].LoserNumber != w.orderLinks(whop)[wLate].ExternalNumber || ds[0].WinnerPlatform != commerce.PlatformShopify ||
		ds[0].WinnerExternalID != sFirst || ds[0].WinnerNumber != w.orderLinks(shop)[sFirst].ExternalNumber || ds[0].WinnerNumber == "" {
		t.Fatalf("order numbers %+v", ds[0])
	}
	if st := statusOf(whop, wLate); st == contracts.StatusCancelled {
		t.Fatal("a paid Whop order was cancelled in owletly only")
	}

	// 2. a channel listed for auto-cancel whose adapter cannot cancel (Amazon): handed back, nothing cancelled
	w.setConnect(map[string]any{"last_unit_auto_cancel": []any{"shopify", "woocommerce", "amazon"}})
	b := w.product("MB-LU-B", 50000, 1)
	sB, aB := linkFor(t, w.publishTo(shop, b), b), linkFor(t, w.publishTo(amz, b), b)
	w.settle()
	order(shop, sB)
	w.env.Clock.Advance(5 * time.Minute)
	aLate := order(amz, aB)
	w.settle()
	var d connect.LastUnitDecision
	for _, x := range w.lastUnit("") {
		if x.LoserExternalID == aLate {
			d = x
		}
	}
	if d.Action != "auto_cancel" || d.Status != "failed" || d.CancelOnChannel != "failed" || d.Error == "" {
		t.Fatalf("an uncancellable channel order was recorded as %+v", d)
	}
	if st := statusOf(amz, aLate); st == contracts.StatusCancelled {
		t.Fatal("the Amazon order was cancelled in owletly although Amazon still has it")
	}
	if len(notes.titled("Cancel an order on Amazon yourself")) != 1 {
		t.Fatal("the owner was not told to cancel and refund it on the channel")
	}
	// the owner cancels it in Seller Central and approves: owletly records it (by hand)
	w.call("POST", "/v1/connect/last-unit/"+d.ID.String()+"/approve", nil, 200)
	w.settle()
	for _, x := range w.lastUnit("") {
		if x.ID == d.ID && (x.Status != "cancelled" || x.CancelOnChannel != "by_hand") {
			t.Fatalf("approved hand-back %+v", x)
		}
	}
	if st := statusOf(amz, aLate); st != contracts.StatusCancelled {
		t.Fatalf("approved order is %s", st)
	}
}

// A last-unit contest needs ANOTHER channel's order holding the shortfall: an earlier order of the same connection,
// or a holder whose reservation does not explain the shortfall (owletly's count lowered by hand), never gets an order
// auto-cancelled — the product is paused and the owner decides.
func TestLastUnitContestNeedsAnotherChannelsHolder(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	order := func(conn uuid.UUID, l connect.Link, n int) {
		w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, n)}})
		w.settle()
	}

	// 1. the same Shopify shop sells the product twice: not two channels
	a := w.product("MB-SC-A", 50000, 1)
	sA := linkFor(t, w.publishTo(shop, a), a)
	w.settle()
	order(shop, sA, 1)
	w.env.Clock.Advance(5 * time.Minute)
	order(shop, sA, 1)
	if ds := w.lastUnit(""); len(ds) != 0 {
		t.Fatalf("a contest against an order of the same channel: %+v", ds)
	}

	// 2. a Daraz order holds 1 of 5; the count is lowered to 1 by hand; a Shopify order for 2 cannot be served — the
	// Daraz unit does not explain that shortfall
	b := w.product("MB-SC-B", 50000, 5)
	sB, dB := linkFor(t, w.publishTo(shop, b), b), linkFor(t, w.publishTo(dz, b), b)
	w.settle()
	order(dz, dB, 1)
	whID := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200)).Data[0].ID
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "adjustment", "ref": "COUNT-MB",
		"lines": []map[string]any{{"product_id": b, "counted_qty": 1, "warehouse_id": whID}}}, 201)
	w.env.Clock.Advance(5 * time.Minute)
	order(shop, sB, 2)
	if ds := w.lastUnit(""); len(ds) != 0 {
		t.Fatalf("a contest for a shortfall the other channel's order does not explain: %+v", ds)
	}
}

// Accepting an amount_mismatch settlement line of an order whose fee was booked at payment books only the report's fee
// beyond it: the payment-time fee is not expensed twice (and the shortfall is a misc expense, not other income).
func TestAcceptedSettlementDoesNotBookTheFeeTwice(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	pid := w.product("MB-ST-1", 100000, 5)
	l := linkFor(t, w.publishTo(shop, pid), pid)
	w.settle()
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"channel_fee_minor": 2000}}))
	w.settle()
	link := w.orderLinks(shop)[ext]
	if link.FeeMinor != 2000 || !link.PaymentRecorded {
		t.Fatalf("the fee was not booked at payment: %+v", link)
	}
	c := w.conn(shop)
	bal := func(code string) int64 {
		b, err := ports.MustGet[contracts.Ledger](w.env.Deps.Ports).BalanceOf(w.ctx, w.tid, code, w.env.Clock.Now())
		if err != nil {
			return 0
		}
		return b.Balance.Minor
	}
	fees, other, misc, bank, clearing := bal("6330"), bal("4910"), bal("6900"), bal("1110"), bal(c.ClearingAccountCode)
	// the gateway short-pays Tk 10 and reports the same Tk 20 fee
	w.simulate(shop, map[string]any{"action": "settlement", "settlement_id": "MB-ST-1", "lines": []map[string]any{
		{"external_order_id": ext, "type": "sale", "amount": map[string]any{"minor": link.TotalMinor - 1000, "currency": "BDT"}},
		{"external_order_id": ext, "type": "fee", "amount": map[string]any{"minor": -2000, "currency": "BDT"}},
	}})
	w.sync(shop, "orders")
	items := testkit.JSON[struct {
		Data []connect.ReconciliationItem `json:"data"`
	}](t, w.call("GET", "/v1/connect/reconciliation?status=open", nil, 200)).Data
	if len(items) != 1 || items[0].Reason != "amount_mismatch" {
		t.Fatalf("queue %+v", items)
	}
	// the detail speaks money (major units), not minor-unit integers
	if want := money.New(link.TotalMinor-1000, "BDT").Format(); !strings.Contains(items[0].Detail, want) {
		t.Fatalf("detail %q, want the reported %s", items[0].Detail, want)
	}
	w.call("POST", "/v1/connect/reconciliation/"+items[0].ID.String()+"/accept", map[string]any{"note": "short-paid; claimed"}, 200)
	if got := bal("6330") - fees; got != 0 {
		t.Fatalf("fees booked again on accept: %d (the Tk 20 was expensed at payment)", got)
	}
	if got := bal("4910") - other; got != 0 {
		t.Fatalf("other income %d", got)
	}
	if got := bal("6900") - misc; got != 1000 {
		t.Fatalf("misc expense %d, want the Tk 10 short-payment", got)
	}
	if got := bal("1110") - bank; got != link.TotalMinor-3000 {
		t.Fatalf("bank %d, want %d", got, link.TotalMinor-3000)
	}
	if got := clearing - bal(c.ClearingAccountCode); got != link.TotalMinor-2000 {
		t.Fatalf("clearing %d, want %d", got, link.TotalMinor-2000)
	}
}

// The owner's connection view says when the privacy review's deadline has passed (the ops view did; the tenant API
// carried only due_at).
func TestPrivacyReviewOverdueInTheConnectionView(t *testing.T) {
	w := newWorld(t)
	_ = w.notifier()
	ports.Replace[contracts.MetaPrivacy](w.env.Deps.Ports, fakeMetaPrivacy{})
	conn := w.connectPlatform(commerce.PlatformMetaCatalog)
	c := w.conn(conn)
	rv := ports.MustGet[contracts.MetaCatalogReview](w.env.Deps.Ports)
	if _, err := rv.FlagMetaCatalogUser(w.ctx, fakeHash(commerce.SimMetaUserID(c.ExternalAccountID)), "DELREQ0000000000000B"); err != nil {
		t.Fatal(err)
	}
	if got := w.conn(conn).PrivacyReview; got == nil || got.DueAt == nil || got.Overdue {
		t.Fatalf("fresh review %+v", got)
	}
	w.env.Clock.Advance(8 * 24 * time.Hour)
	w.relogin()
	if got := w.conn(conn).PrivacyReview; got == nil || !got.Overdue {
		t.Fatalf("a review past its deadline is not overdue: %+v", got)
	}
	list := testkit.JSON[struct {
		Data []connect.Connection `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections?include_disconnected=true", nil, 200)).Data
	for _, x := range list {
		if x.ID == conn && (x.PrivacyReview == nil || !x.PrivacyReview.Overdue) {
			t.Fatalf("list view %+v", x.PrivacyReview)
		}
	}
}

// Ops sees the money queues of every workspace in one place: open settlement reconciliation items (NEW-12) and owners'
// requests to dismiss a failed import the channel may have paid out (NEW-33) — before, both were visible only inside
// each workspace.
func TestOpsListsMoneyQueuesAcrossWorkspaces(t *testing.T) {
	w := newWorld(t)
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	unknown := w.links(woo, "unmatched")
	if len(unknown) == 0 {
		t.Fatal("no unmatched WooCommerce listing")
	}
	// a paid (channel-collected) order of an unmatched listing fails to import; the owner asks to dismiss it
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(unknown[0].ExternalVariantID, 1), "payment_method": "bkash"}})
	w.sync(woo, "orders")
	var failed connect.OrderLink
	for _, l := range w.orderLinks(woo) {
		if l.State == "failed" {
			failed = l
		}
	}
	if !failed.PlatformCollected {
		t.Fatalf("expected a channel-collected failed import %+v", failed)
	}
	w.call("POST", "/v1/connect/order-links/"+failed.ID.String()+"/dismiss", map[string]any{"reason": "a duplicate of #1001"}, 202)
	// a settlement line for an order owletly does not have
	csv := "settlement_id,external_order_id,type,amount,currency,settled_at,description\nMB-OPS-1,NOT-OURS-1,sale,50.00,BDT,2026-12-06,\n"
	w.call("POST", "/v1/connect/connections/"+woo.String()+"/settlements/import", map[string]any{"csv": csv}, 201)

	out, err := w.invoke(connect.ActionListReconciliation, false, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	recon := out.(map[string]any)["data"].([]connect.OpsReconRow)
	if len(recon) != 1 || recon[0].TenantID != w.tid || recon[0].Reason != "no_order" || recon[0].Platform != commerce.PlatformWooCommerce ||
		recon[0].GrossMinor != 5000 || recon[0].Status != "open" {
		t.Fatalf("ops reconciliation rows %+v", recon)
	}
	out, err = w.invoke(connect.ActionListDismissRequests, false, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	reqs := out.(map[string]any)["data"].([]connect.OpsDismissRequest)
	if len(reqs) != 1 || reqs[0].LinkID != failed.ID || reqs[0].TenantID != w.tid || reqs[0].Reason != "a duplicate of #1001" || !reqs[0].PlatformCollected {
		t.Fatalf("ops dismissal requests %+v", reqs)
	}
	// decided by ops: the request leaves the list
	if _, err := w.invoke(connect.ActionDismissImport, true, `{"order_link_id":"`+failed.ID.String()+`","reason":"checked: never paid out"}`); err != nil {
		t.Fatal(err)
	}
	out, _ = w.invoke(connect.ActionListDismissRequests, false, `{}`)
	if reqs := out.(map[string]any)["data"].([]connect.OpsDismissRequest); len(reqs) != 0 {
		t.Fatalf("a decided request is still listed %+v", reqs)
	}
}
