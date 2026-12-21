package connect_test

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// 2026-12-05 review, money lens: regression tests.

// connectSameAccount runs a consent round trip that signs in to an existing simulated account (account, shop).
func (w *world) connectSameAccount(platform, account, shop string) *url.URL {
	w.t.Helper()
	start, cookie := w.startFlow("/v1/connect/connections", map[string]any{"platform": platform, "display_name": "Again", "return_path": "/apps"})
	u, _ := url.Parse(start.AuthorizeURL)
	q := u.Query()
	q.Set("account", account)
	q.Set("shop", shop)
	testkit.Status(w.t, w.env.Do(w.t, "GET", u.Path+"?"+q.Encode(), "", nil), http.StatusOK)
	q.Set("decision", "allow")
	dec := w.env.Do(w.t, "POST", commerce.ConsentPath, "", q.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(w.t, dec, http.StatusSeeOther)
	cb := w.env.Do(w.t, "GET", pathOf(w.t, dec.Header().Get("Location")), "", nil, "Cookie", cookie)
	testkit.Status(w.t, cb, http.StatusSeeOther)
	back, _ := url.Parse(cb.Header().Get("Location"))
	return back
}

// Disconnecting a channel account and connecting the SAME account again brings the earlier connection back: its open
// orders are not imported a second time (no second sales order, reservation or invoice) and the money stays on one
// clearing account. BUG (review): the new connection re-imported every open order of the last 30 days.
func TestConnectAgainRevivesTheDisconnectedConnection(t *testing.T) {
	w := newWorld(t)
	tee := w.product("DUP-TEE", 100000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 2)}}))
	w.settle()
	w.sync(shop, "orders")
	old := w.orderLinks(shop)[ext]
	if old.State != "imported" || old.OrderID == nil || w.available(tee) != qty.Int(8) {
		t.Fatalf("first import %+v, available %s", old, w.available(tee))
	}
	before := w.conn(shop)
	// the platform allows the app to be installed again (the simulator would otherwise revoke the account)
	w.simCtl(shop).FailNext("revoke", errors.New("simulate: the platform keeps the account installable"))
	w.call("DELETE", "/v1/connect/connections/"+shop.String(), nil, 200)
	w.settle()

	back := w.connectSameAccount(commerce.PlatformShopify, before.ExternalAccountID, before.ShopDomain)
	if back.Query().Get("connect") != "connected" {
		t.Fatalf("callback %s", back)
	}
	again, err := uuid.Parse(back.Query().Get("connection"))
	if err != nil || again != shop {
		t.Fatalf("connecting the same account again made connection %s, want the earlier %s back", back.Query().Get("connection"), shop)
	}
	w.settle()
	w.sync(shop, "catalog", "orders")
	c := w.conn(shop)
	if c.Status != "active" || c.DisconnectedAt != nil || c.ClearingAccountCode != before.ClearingAccountCode || c.ExternalAccountID != before.ExternalAccountID {
		t.Fatalf("revived connection %+v (was %+v)", c, before)
	}
	links := w.orderLinks(shop)
	if n := links[ext]; len(links) != 1 || n.OrderID == nil || *n.OrderID != *old.OrderID {
		t.Fatalf("order links after connecting again %+v (first import %+v)", links, old)
	}
	if got := w.available(tee); got != qty.Int(8) {
		t.Fatalf("available %s after connecting again, want 8 (the order is reserved once)", got)
	}
	var conns, orders int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		if err := tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.connections`).Scan(&conns); err != nil {
			return err
		}
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM sales.orders`).Scan(&orders)
	}); err != nil {
		t.Fatal(err)
	}
	if conns != 1 || orders != 1 {
		t.Fatalf("%d connections and %d sales orders, want 1 and 1", conns, orders)
	}
	// the revived connection keeps working: a new order imports once, the stock is pushed again
	ext2 := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	w.sync(shop, "orders")
	if n := w.orderLinks(shop)[ext2]; n.State != "imported" || w.available(tee) != qty.Int(7) {
		t.Fatalf("new order after connecting again %+v, available %s", n, w.available(tee))
	}
	// audited as a connection (revived)
	var revived int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='connect.connection.connected' AND resource_id=$1
			AND after->>'revived' = 'true'`, shop.String()).Scan(&revived)
	})
	if revived != 1 {
		t.Fatalf("revival audit rows %d", revived)
	}
	_ = contracts.StatusReadyForDispatch
}

// Tax a marketplace collects and remits itself (Amazon marketplace facilitator) is not the merchant's: the order is
// imported net of it and untaxed, books carries no output tax for it, and the payout (which pays the order net of the
// withheld tax) clears the clearing account without any misc expense. BUG (review): the US sales tax was booked as
// the workspace's VAT output and the withheld amount was expensed again as a payout adjustment.
func TestConnectMarketplaceFacilitatorTaxIsNotTheMerchants(t *testing.T) {
	w := newWorld(t)
	// a VAT-registered workspace (15 % default): its own rates must not be carved out of the channel's prices either
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, "sales", map[string]any{"default_tax_bps": 1500}, "test"); err != nil {
		t.Fatal(err)
	}
	tee := w.product("MF-TEE", 100000, 10)
	amz := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	l := linkFor(t, w.publishTo(amz, tee), tee)
	ext := extID(t, w.simulate(amz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"tax_minor": 8260, "tax_remitted_by_channel": true, "fulfilled_by_channel": true}}))
	w.settle()
	w.sync(amz, "orders")
	link := w.orderLinks(amz)[ext]
	if link.State != "imported" || link.OrderID == nil || !link.PaymentRecorded {
		t.Fatalf("link %+v", link)
	}
	so := w.salesOrder(*link.OrderID)
	if so.Totals.Tax.Minor != 0 || so.Totals.Total.Minor != link.TotalMinor || so.Source.Marketplace == nil ||
		so.Source.Marketplace.ChannelRemittedTaxMinor != 8260 {
		t.Fatalf("imported order: tax %d total %d (link %d) source %+v — the channel's remitted tax must stay out of the order",
			so.Totals.Tax.Minor, so.Totals.Total.Minor, link.TotalMinor, so.Source.Marketplace)
	}
	for _, ln := range so.Lines {
		if ln.TaxRateBP != 0 || ln.TaxAmount.Minor != 0 {
			t.Fatalf("line taxed by the workspace: %+v", ln)
		}
	}
	// the channel ships it: the invoice books no output tax
	w.simulate(amz, map[string]any{"action": "status", "external_order_id": ext, "status": "shipped"})
	w.settle()
	w.sync(amz, "orders")
	if so := w.salesOrder(*link.OrderID); so.Status != contracts.StatusDispatched {
		t.Fatalf("status %s", so.Status)
	}
	if vat := w.accountBalance("2210"); vat != 0 {
		t.Fatalf("VAT output %d for a marketplace-facilitator order", vat)
	}
	// the payout pays the order net of the withheld tax: clearing clears, nothing is expensed as misc
	w.simulate(amz, map[string]any{"action": "payout"})
	w.settle()
	w.sync(amz, "payouts")
	c := w.conn(amz)
	if bal, misc := w.accountBalance(c.ClearingAccountCode), w.accountBalance("6900"); bal != 0 || misc != 0 {
		t.Fatalf("after the payout: clearing %d, misc %d", bal, misc)
	}
}

// The clearing view of a channel whose payouts list their orders keeps every unsettled order outstanding even when
// the clearing balance is negative (a payout paid out an order owletly never imported). BUG (review): the FIFO
// capped at max(balance, 0) hid every genuinely unpaid order (seen live: balance −10,220.00, orders []).
func TestClearingViewKeepsUnpaidOrdersWhenTheBalanceIsNegative(t *testing.T) {
	w := newWorld(t)
	tee := w.product("NEG-TEE", 100000, 20)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	// an open order placed before the 30-day history window: never imported, but the channel pays it out
	old := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 3),
		"placed_days_ago": 40}}))
	w.settle()
	w.sync(shop, "orders")
	if ol := w.orderLinks(shop)[old]; ol.State != "skipped" {
		t.Fatalf("history order %+v", ol)
	}
	w.simulate(shop, map[string]any{"action": "payout"})
	w.settle()
	w.sync(shop, "payouts")
	// an order owletly imported and the channel has not paid out yet
	fresh := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	w.sync(shop, "orders")
	fl := w.orderLinks(shop)[fresh]
	if fl.State != "imported" || !fl.PaymentRecorded {
		t.Fatalf("fresh order %+v", fl)
	}
	views := testkit.JSON[struct {
		Data []connect.ClearingView `json:"data"`
	}](t, w.call("GET", "/v1/connect/clearing?connection_id="+shop.String(), nil, 200)).Data
	if len(views) != 1 {
		t.Fatalf("views %+v", views)
	}
	v := views[0]
	if !v.PerOrder || v.BalanceMinor >= 0 {
		t.Fatalf("fixture: per-order payouts and a negative balance expected, got %+v", v)
	}
	if len(v.Orders) != 1 || v.Orders[0].ExternalOrderID != fresh || v.OutstandingMinor != fl.TotalMinor-fl.FeeMinor ||
		v.UnexplainedMinor != v.BalanceMinor-v.OutstandingMinor {
		t.Fatalf("the unpaid order is missing from the clearing view: %+v", v)
	}
}

// invoiceDue is what is still due on an order's invoice (books).
func (w *world) invoiceDue(oid uuid.UUID) int64 {
	w.t.Helper()
	inv, err := ports.MustGet[contracts.Invoicing](w.env.Deps.Ports).InvoiceForOrder(w.ctx, w.tid, oid)
	if err != nil {
		w.t.Fatal(err)
	}
	return inv.AmountDue.Minor
}

// A partial refund on the channel is booked per order: the recorded channel payment is refunded by it out of the
// clearing account and the invoice is credited (revenue down, nothing left as a receivable). Payouts — the one that
// pays the sale with its refund line and a later one that takes back a refund made after it — then clear the clearing
// account. BUG (review): partially_refunded was ignored; the payout's refund line left the refunded amount in
// clearing for good and the invoice kept the whole sale.
func TestConnectPartialRefundsAreBookedPerOrder(t *testing.T) {
	w := newWorld(t)
	tee := w.product("PR-TEE", 100000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 2)}}))
	w.settle()
	w.sync(shop, "orders")
	link := w.orderLinks(shop)[ext]
	if link.State != "imported" || !link.PaymentRecorded || link.OrderID == nil {
		t.Fatalf("link %+v", link)
	}
	total, oid := link.TotalMinor, *link.OrderID
	clearing := w.conn(shop).ClearingAccountCode
	// the merchant ships it: invoiced and paid by the channel's money
	if _, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).Transition(w.ctx, w.tid, oid, contracts.StatusDispatched, "shipped"); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if due := w.invoiceDue(oid); due != 0 {
		t.Fatalf("invoice due %d before any refund", due)
	}
	// 1. the channel pays 500.00 back to the buyer
	w.simulate(shop, map[string]any{"action": "refund", "external_order_id": ext, "amount_minor": 50000})
	w.settle()
	w.sync(shop, "orders")
	if got := w.orderLinks(shop)[ext]; got.ReducedMinor != 50000 || got.PaymentStatus != commerce.PaymentPartRef {
		t.Fatalf("after a partial refund: link %+v", got)
	}
	if bal, due, ar, adv := w.accountBalance(clearing), w.invoiceDue(oid), w.accountBalance("1120"), w.accountBalance("2310"); bal != total-50000 ||
		due != 0 || ar != 0 || adv != 0 {
		t.Fatalf("after a partial refund: clearing %d (want %d), invoice due %d, receivable %d, advances %d", bal, total-50000, due, ar, adv)
	}
	// replays book nothing twice
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/sync", map[string]any{"streams": []string{"orders"}, "full": true}, 202)
	w.settle()
	if bal := w.accountBalance(clearing); bal != total-50000 {
		t.Fatalf("clearing %d after a replay", bal)
	}
	// 2. the payout pays the sale and lists the refund: clearing clears
	w.simulate(shop, map[string]any{"action": "payout"})
	w.settle()
	w.sync(shop, "payouts")
	if bal := w.accountBalance(clearing); bal != 0 {
		t.Fatalf("clearing %d after the payout", bal)
	}
	// 3. another partial refund after the payout: taken back from the next payout
	w.simulate(shop, map[string]any{"action": "refund", "external_order_id": ext, "amount_minor": 20000})
	w.settle()
	w.sync(shop, "orders")
	if bal, due, ar := w.accountBalance(clearing), w.invoiceDue(oid), w.accountBalance("1120"); bal != -20000 || due != 0 || ar != 0 {
		t.Fatalf("after a refund after the payout: clearing %d, invoice due %d, receivable %d", bal, due, ar)
	}
	w.simulate(shop, map[string]any{"action": "payout"})
	w.settle()
	w.sync(shop, "payouts")
	if bal, ar := w.accountBalance(clearing), w.accountBalance("1120"); bal != 0 || ar != 0 {
		t.Fatalf("after the second payout: clearing %d, receivable %d", bal, ar)
	}
	if got := w.orderLinks(shop)[ext]; got.ReducedMinor != 70000 {
		t.Fatalf("reduced %d", got.ReducedMinor)
	}
}

// Items a channel cancels while the rest of the order still ships (Daraz) leave the order before dispatch: their
// stock is released (never committed at dispatch), the order, its invoice and the recorded payment drop to the
// channel's total and the payout clears the clearing account. BUG (review): the cancelled item stayed reserved, was
// committed at dispatch (on-hand down, COGS booked) and its price stayed owed by the channel.
func TestConnectChannelCancelledItemsLeaveTheOrder(t *testing.T) {
	w := newWorld(t)
	a := w.product("DZ-A", 70000, 10)
	b := w.product("DZ-B", 80000, 10)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	ls := w.publishTo(dz, a, b)
	la, lb := linkFor(t, ls, a), linkFor(t, ls, b)
	ext := extID(t, w.simulate(dz, map[string]any{"action": "order", "order": map[string]any{"payment_method": "daraz_wallet",
		"lines": []map[string]any{{"external_variant_id": la.ExternalVariantID, "quantity": 1}, {"external_variant_id": lb.ExternalVariantID, "quantity": 1}}}}))
	w.settle()
	w.sync(dz, "orders")
	link := w.orderLinks(dz)[ext]
	if link.State != "imported" || !link.PaymentRecorded || link.OrderID == nil || w.available(a) != qty.Int(9) || w.available(b) != qty.Int(9) {
		t.Fatalf("import %+v, available %s / %s", link, w.available(a), w.available(b))
	}
	oid, total := *link.OrderID, link.TotalMinor
	clearing := w.conn(dz).ClearingAccountCode
	// Daraz cancels item B (out of stock) and refunds it; A still ships
	w.simulate(dz, map[string]any{"action": "cancel_line", "external_order_id": ext, "external_variant_id": lb.ExternalVariantID})
	w.settle()
	w.sync(dz, "orders")
	so := w.salesOrder(oid)
	if len(so.Lines) != 1 || so.Lines[0].ProductID != a || so.Totals.Total.Minor != total-80000 {
		t.Fatalf("order after the channel cancelled B: %d lines, total %d (want %d)", len(so.Lines), so.Totals.Total.Minor, total-80000)
	}
	if w.available(b) != qty.Int(10) || w.available(a) != qty.Int(9) {
		t.Fatalf("available after the cancel: A %s (want 9), B %s (want 10: released)", w.available(a), w.available(b))
	}
	if bal := w.accountBalance(clearing); bal != total-80000 {
		t.Fatalf("clearing %d, want %d (B is no longer owed by Daraz)", bal, total-80000)
	}
	// Daraz ships A: only A's stock leaves; the invoice is A's
	w.simulate(dz, map[string]any{"action": "status", "external_order_id": ext, "status": "shipped"})
	w.settle()
	w.sync(dz, "orders")
	if so := w.salesOrder(oid); so.Status != contracts.StatusDispatched {
		t.Fatalf("status %s", so.Status)
	}
	if w.available(b) != qty.Int(10) || w.available(a) != qty.Int(9) {
		t.Fatalf("available after dispatch: A %s, B %s (B's stock was committed)", w.available(a), w.available(b))
	}
	if due, ar := w.invoiceDue(oid), w.accountBalance("1120"); due != 0 || ar != 0 {
		t.Fatalf("invoice due %d, receivable %d", due, ar)
	}
	w.simulate(dz, map[string]any{"action": "payout"})
	w.settle()
	w.sync(dz, "payouts")
	if bal := w.accountBalance(clearing); bal != 0 {
		t.Fatalf("clearing %d after the payout", bal)
	}
}
