package connect_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Run 5 (2026-12-05 review) regression tests.

type orderMoney struct {
	Status    string `json:"status"`
	RefundDue int64  `json:"refund_due_minor"`
	Paid      int64  `json:"paid_minor"`
}

func (w *world) orderMoney(oid uuid.UUID) orderMoney {
	w.t.Helper()
	return testkit.JSON[orderMoney](w.t, w.call("GET", "/v1/sales/orders/"+oid.String(), nil, 200))
}

// accountBalance is a books account's balance; 0 when the account does not exist (never posted to).
func (w *world) accountBalance(code string) int64 {
	w.t.Helper()
	var n int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM books.accounts WHERE code=$1`, code).Scan(&n)
	}); err != nil {
		w.t.Fatal(err)
	}
	if n == 0 {
		return 0
	}
	return w.balance(code)
}

// A channel refund after the order was paid out: the refund is booked per order (customer advances discharged, sales
// owes the buyer nothing) and the later payout's refund line offsets the clearing account instead of debiting 2320,
// which nothing ever credits (2026-12-05 review: Shopify refunds were booked twice / against 2320).
func TestRun5RefundAfterPayoutOffsetsClearing(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-REFUND", 100000, 5)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	code := w.conn(shop).ClearingAccountCode
	oid := *w.orderLinks(shop)[ext].OrderID
	ctl := w.simCtl(shop)
	if _, err := ctl.SimulatePayout(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.sync(shop, "payouts")
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after the payout %d", got)
	}
	if ol := w.orderLinks(shop)[ext]; ol.SettledAt == nil || ol.Settlement != "payout" {
		t.Fatalf("paid out %+v", ol)
	}
	// refunded on the channel after it was paid out
	w.simulate(shop, map[string]any{"action": "status", "external_order_id": ext, "status": "refunded"})
	w.settle()
	if m := w.orderMoney(oid); m.Status != string(contracts.StatusCancelled) || m.RefundDue != 0 || m.Paid != 0 {
		t.Fatalf("the merchant is told to refund what the channel refunded: %+v", m)
	}
	if got := w.balance(code); got != -106000 {
		t.Fatalf("clearing after a refund after the payout %d, want -106000 (the channel takes it back from the next payout)", got)
	}
	if ol := w.orderLinks(shop)[ext]; ol.RefundRecordedAt == nil {
		t.Fatalf("refund not recorded on the link %+v", ol)
	}
	// the next payout carries the refund line: clearing back to 0, 2320 untouched
	po, err := ctl.SimulatePayout(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if po.Refunds.Minor != 106000 || po.Net.Minor != -106000 {
		t.Fatalf("refund payout %+v", po)
	}
	w.sync(shop, "payouts")
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after the refund payout %d, want 0", got)
	}
	if got := w.accountBalance("2320"); got != 0 {
		t.Fatalf("2320 customer refunds payable %d, want 0", got)
	}
	// replays book nothing twice
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/sync", map[string]any{"streams": []string{"orders", "payouts"}, "full": true}, 202)
	w.settle()
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after replays %d", got)
	}
}

// A Daraz order paid on the channel and returned (failed delivery): Daraz refunds the buyer itself, so the recorded
// payment is refunded out of clearing and sales shows no refund due (2026-12-05 review: refund_due stayed the whole
// total, a customer advance stayed open and the clearing view listed it as owed by Daraz).
func TestRun5DarazPrepaidReturned(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-RET", 100000, 5)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	l := linkFor(t, w.publishTo(dz, tee), tee)
	ext := extID(t, w.simulate(dz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"payment_method": "daraz_card"}}))
	w.settle()
	code := w.conn(dz).ClearingAccountCode
	if got := w.balance(code); got != 106000 {
		t.Fatalf("clearing after a prepaid sale %d", got)
	}
	oid := *w.orderLinks(dz)[ext].OrderID
	w.simulate(dz, map[string]any{"action": "status", "external_order_id": ext, "status": "shipped"})
	w.settle()
	w.simulate(dz, map[string]any{"action": "status", "external_order_id": ext, "status": "returned"})
	w.settle()
	if m := w.orderMoney(oid); m.Status != string(contracts.StatusReturned) || m.RefundDue != 0 || m.Paid != 0 {
		t.Fatalf("returned order %+v", m)
	}
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after the return %d, want 0", got)
	}
	ol := w.orderLinks(dz)[ext]
	if ol.Settlement != "refunded" || ol.SettledAt == nil {
		t.Fatalf("order link %+v", ol)
	}
	views := testkit.JSON[struct {
		Data []connect.ClearingView `json:"data"`
	}](t, w.call("GET", "/v1/connect/clearing?connection_id="+dz.String(), nil, 200)).Data
	if len(views) != 1 || views[0].OutstandingMinor != 0 || len(views[0].Orders) != 0 {
		t.Fatalf("clearing view %+v", views)
	}
}

// Daraz collects cash on delivery itself: the simulator's payment_method "cod" lever makes a channel-collected COD
// order on Daraz (known gap: it made it merchant-collected).
func TestRun5DarazCODIsChannelCollected(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-DCOD", 50000, 5)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	l := linkFor(t, w.publishTo(dz, tee), tee)
	sim := w.simulate(dz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "payment_method": "cod"}})
	o, _ := sim["order"].(map[string]any)
	if o["platform_collected"] != true || o["payment_status"] != commerce.PaymentCOD {
		t.Fatalf("Daraz COD %v", o)
	}
}

// Two WooCommerce stores in one workspace both have an order 1500: each store's money is booked against its own
// clearing account under its own reference (2026-12-05 review: the second store's payment matched the first one's).
func TestRun5TwoWooStoresSameOrderID(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-WOO", 120000, 10)
	a := w.connectPlatform(commerce.PlatformWooCommerce)
	b := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	la := linkFor(t, w.publishTo(a, tee), tee)
	lb := linkFor(t, w.publishTo(b, tee), tee)
	for _, c := range []struct {
		conn uuid.UUID
		v    string
	}{{a, la.ExternalVariantID}, {b, lb.ExternalVariantID}} {
		w.simulate(c.conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(c.v, 1), "payment_method": "bkash",
			"external_id": "1500"}})
	}
	w.settle()
	oa, ob := w.orderLinks(a)["1500"], w.orderLinks(b)["1500"]
	if oa.OrderID == nil || ob.OrderID == nil || *oa.OrderID == *ob.OrderID || !oa.PaymentRecorded || !ob.PaymentRecorded {
		t.Fatalf("links %+v / %+v", oa, ob)
	}
	ca, cb := w.conn(a).ClearingAccountCode, w.conn(b).ClearingAccountCode
	if w.balance(ca) != oa.TotalMinor || w.balance(cb) != ob.TotalMinor {
		t.Fatalf("clearing %d / %d, want %d / %d", w.balance(ca), w.balance(cb), oa.TotalMinor, ob.TotalMinor)
	}
	if m := w.orderMoney(*ob.OrderID); m.Paid != ob.TotalMinor {
		t.Fatalf("store B's order paid %+v", m)
	}
	var salesPays, booksPays int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		if err := tx.QueryRow(w.ctx, `SELECT count(*) FROM sales.order_payments WHERE order_id = ANY($1)`,
			[]uuid.UUID{*oa.OrderID, *ob.OrderID}).Scan(&salesPays); err != nil {
			return err
		}
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM books.payments WHERE method='platform' AND direction='inbound' AND ref LIKE 'woocommerce:%1500'`).Scan(&booksPays)
	}); err != nil {
		t.Fatal(err)
	}
	if salesPays != 2 || booksPays != 2 {
		t.Fatalf("payments: sales %d books %d, want 2 / 2", salesPays, booksPays)
	}
	// refunding store B's order refunds store B's money, not store A's
	w.simulate(b, map[string]any{"action": "status", "external_order_id": "1500", "status": "cancelled"})
	w.settle()
	if w.balance(ca) != oa.TotalMinor || w.balance(cb) != 0 {
		t.Fatalf("after B's refund: clearing %d / %d", w.balance(ca), w.balance(cb))
	}
}

// A Shopify test order (Bogus Gateway, test mode) is never imported (2026-12-05 review: it reserved stock and booked
// revenue).
func TestRun5TestOrdersSkipped(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-TEST", 100000, 5)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "test": true}}))
	w.settle()
	ol := w.orderLinks(shop)[ext]
	if ol.State != "skipped" || ol.SkipReason != "test_order" || ol.OrderID != nil {
		t.Fatalf("test order link %+v", ol)
	}
	if q := w.available(tee); q.String() != "5" {
		t.Fatalf("stock reserved for a test order: %s", q)
	}
	if got := w.balance(w.conn(shop).ClearingAccountCode); got != 0 {
		t.Fatalf("clearing %d", got)
	}
}

// The shopper notice the merchant's WooCommerce checkout recorded on an order (the snippet's order meta, D-1686)
// reaches the sales order (source.marketplace.notice_version), where shield reads it per order; an order without it,
// or with a value that is not a version the pages have shown, carries none.
func TestWooOrderCarriesItsShopperNotice(t *testing.T) {
	w := newWorld(t)
	tee := w.product("R5-NOTICE", 120000, 10)
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	l := linkFor(t, w.publishTo(woo, tee), tee)
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "external_id": "1601",
		"notice_version": contracts.ShopperNoticeVersion}})
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "external_id": "1602"}})
	// the meta is the merchant's shop's text: anything but a version the shopper pages have shown is no record
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "external_id": "1603",
		"notice_version": "V2 edited"}})
	w.settle()
	orders := ports.MustGet[contracts.Orders](w.env.Deps.Ports)
	for ext, want := range map[string]string{"1601": contracts.ShopperNoticeVersion, "1602": "", "1603": ""} {
		link := w.orderLinks(woo)[ext]
		if link.OrderID == nil {
			t.Fatalf("order %s was not imported: %+v", ext, link)
		}
		so, err := orders.GetOrder(w.ctx, w.tid, *link.OrderID)
		if err != nil || so.Source.Marketplace == nil || so.Source.Marketplace.NoticeVersion != want {
			t.Fatalf("order %s: %+v %v, want notice %q", ext, so.Source.Marketplace, err, want)
		}
	}
}
