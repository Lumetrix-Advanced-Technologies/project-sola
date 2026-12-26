package connect_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Regressions found by the black-box E2E scenario TestConnect (services/core/e2e/connect_test.go).

// Every sub-resource of a connection answers 404 for a connection the caller cannot see (unknown, or another
// workspace's). Before 2026-12-04 GET /connections/{id}/webhooks answered 200 with an empty list for any id while
// /links, /runs and /health answered 404 (no data leaked: the inbox rows are under forced RLS).
func TestConnectSubResourcesOfUnknownConnection(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	for _, p := range []string{"/webhooks", "/links", "/runs", "/health", ""} {
		w.call("GET", "/v1/connect/connections/"+shop.String()+p, nil, 200)
		w.call("GET", "/v1/connect/connections/"+uuid.NewString()+p, nil, 404)
	}
}

// A channel that collected an order's money and then cancelled the order (paying the buyer back itself, before any
// payout) leaves nothing owed (BUG found by E2E TestConnect, 2026-12-04): the channel payment is refunded out of the
// clearing account, the order leaves the clearing view, and sales shows nothing paid and nothing to refund. Before,
// the clearing account claimed the money forever and sales showed the whole total as refund due (the owner could
// refund the buyer a second time).
func TestConnectChannelRefundBeforePayout(t *testing.T) {
	w := newWorld(t)
	tee := w.product("REFUND-TEE", 100000, 5)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	keep := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	code := w.conn(shop).ClearingAccountCode
	if got := w.balance(code); got != 2*106000 {
		t.Fatalf("clearing after two sales %d", got)
	}
	oid := *w.orderLinks(shop)[ext].OrderID

	w.simulate(shop, map[string]any{"action": "status", "external_order_id": ext, "status": "cancelled"})
	w.settle()
	so := w.salesOrder(oid)
	if so.Status != contracts.StatusCancelled || so.Totals.Paid.Minor != 0 {
		t.Fatalf("cancelled order: status %s paid %d", so.Status, so.Totals.Paid.Minor)
	}
	rec := w.call("GET", "/v1/sales/orders/"+oid.String(), nil, 200)
	view := testkit.JSON[struct {
		RefundDue int64 `json:"refund_due_minor"`
		Paid      int64 `json:"paid_minor"`
	}](t, rec)
	if view.RefundDue != 0 || view.Paid != 0 {
		t.Fatalf("the owner is told to refund what the channel refunded: %+v", view)
	}
	if got := w.balance(code); got != 106000 {
		t.Fatalf("clearing after the channel refunded one order %d, want 106000", got)
	}
	ol := w.orderLinks(shop)
	if ol[ext].Settlement != "refunded" || ol[ext].SettledAt == nil || ol[keep].SettledAt != nil {
		t.Fatalf("order links %+v / %+v", ol[ext], ol[keep])
	}
	views := testkit.Data[connect.ClearingView](t, w.call("GET", "/v1/connect/clearing?connection_id="+shop.String(), nil, 200))
	if len(views) != 1 || views[0].OutstandingMinor != 106000 || views[0].UnexplainedMinor != 0 || len(views[0].Orders) != 1 ||
		views[0].Orders[0].ExternalOrderID != keep {
		t.Fatalf("clearing view %+v", views)
	}
	// the channel re-sends the order (a webhook, a full poll): nothing is refunded twice
	w.sync(shop, "orders")
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/sync", map[string]any{"streams": []string{"orders"}, "full": true}, 202)
	w.settle()
	if got := w.balance(code); got != 106000 {
		t.Fatalf("clearing after a replay %d", got)
	}
	if so := w.salesOrder(oid); so.Totals.Paid.Minor != 0 {
		t.Fatalf("paid after a replay %d", so.Totals.Paid.Minor)
	}
	// the payout pays the other order only and nets the clearing account to zero
	ctl := w.simCtl(shop)
	_, err := ctl.SimulatePayout(w.ctx)
	must.NoErr(t, err)
	w.sync(shop, "payouts")
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after the payout %d, want 0", got)
	}
}
