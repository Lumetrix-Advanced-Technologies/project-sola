package sales_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A channel-fulfilled marketplace order (Daraz delivery, Amazon FBA) is never handed to a courier by the merchant:
// POST /orders/{id}/transition → dispatched answers 409 channel_fulfilled, while the channel's status sync (the
// Orders port connect uses) still moves it. A merchant-shipped marketplace order is dispatched as usual.
func TestChannelFulfilledOrderRefusesMerchantDispatch(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	res, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-RTS",
		contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if err != nil {
		t.Fatal(err)
	}
	id := res.Order.ID
	rec := h.transition(t, id, contracts.StatusDispatched, map[string]any{"courier": "steadfast", "tracking_id": "SF-1"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("merchant dispatch of a channel-fulfilled order: %d %s", rec.Code, rec.Body.String())
	}
	if p := testkit.JSON[map[string]any](t, rec); p["code"] != "channel_fulfilled" || p["platform"] != "daraz" {
		t.Fatalf("problem %+v", p)
	}
	if o, _ := orders.GetOrder(ctx, h.env.Tenant, id); o.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("status moved: %s", o.Status)
	}
	// "Add tracking" by the merchant is refused too: the channel's carrier and tracking come from the channel
	rec = h.do(t, "POST", "/orders/"+id.String()+"/tracking", "sales", map[string]any{"courier": "steadfast", "tracking_id": "SF-2"})
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "channel_fulfilled" {
		t.Fatalf("merchant tracking on a channel-fulfilled order: %d %s", rec.Code, rec.Body.String())
	}
	// the channel's status sync moves it (and attaches the channel's tracking through the port)
	if err := orders.AttachTracking(ctx, h.env.Tenant, id, "Daraz Logistics", "DZ-123"); err != nil {
		t.Fatalf("channel tracking through the port: %v", err)
	}
	if o, err := orders.Transition(ctx, h.env.Tenant, id, contracts.StatusDispatched, "shipped on daraz"); err != nil || o.Status != contracts.StatusDispatched {
		t.Fatalf("channel sync dispatch: %v %v", o.Status, err)
	}
	// "Mark delivered" by the merchant is refused (2026-12-05 review): the channel reports the delivery
	rec = h.transition(t, id, contracts.StatusDelivered, nil)
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "channel_fulfilled" {
		t.Fatalf("merchant delivered on a channel-fulfilled order: %d %s", rec.Code, rec.Body.String())
	}
	if o, err := orders.Transition(ctx, h.env.Tenant, id, contracts.StatusDelivered, "delivered on daraz"); err != nil || o.Status != contracts.StatusDelivered {
		t.Fatalf("channel sync delivered: %v %v", o.Status, err)
	}
	// a merchant-shipped marketplace order (Shopify, the merchant's courier) is dispatched by the merchant
	own := importInput(uuid.New(), "SH-OWN", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	own.Source.Platform, own.Source.FulfilledByChannel = "shopify", false
	res, err = orders.ImportOrder(ctx, h.env.Tenant, own)
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.transition(t, res.Order.ID, contracts.StatusDispatched, nil); rec.Code != http.StatusOK {
		t.Fatalf("merchant-shipped dispatch: %d %s", rec.Code, rec.Body.String())
	}
}

// A COD order the channel collects (Daraz: the buyer pays Daraz on delivery) owes the merchant nothing from the
// buyer: due 0 (never courier COD, never "to collect"), channel_due = the total Daraz pays out through clearing,
// source.marketplace.payment_method = cod. Once the channel's payment is recorded nothing changes for the buyer;
// cancelled → the channel owes nothing either. A merchant-shipped COD order (WooCommerce) keeps its due.
func TestPlatformCollectedCODOwesNothingFromTheBuyer(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	in := importInput(uuid.New(), "DZ-COD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	in.Source.PaymentMethod = "COD"
	res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	snap := res.Order
	if snap.Totals.Due.Minor != 0 || snap.Totals.Paid.Minor != 0 || snap.Source.Marketplace.PaymentMethod != "cod" {
		t.Fatalf("snapshot due %d paid %d method %q", snap.Totals.Due.Minor, snap.Totals.Paid.Minor, snap.Source.Marketplace.PaymentMethod)
	}
	o := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+snap.ID.String(), "viewer", nil))
	if o.DueMinor != 0 || o.ChannelDueMinor != 256000 || o.TotalMinor != 256000 || o.PaymentMethod != "prepaid" {
		t.Fatalf("daraz COD: due %d channel_due %d total %d method %s", o.DueMinor, o.ChannelDueMinor, o.TotalMinor, o.PaymentMethod)
	}
	// the channel confirms it collected: recorded, still nothing due from the buyer, still owed by the channel
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, snap.ID, contracts.OrderPayment{DedupeKey: "platform:daraz:DZ-COD",
		Kind: contracts.OrderPaymentPrepaid, Method: "daraz", Amount: money.BDT(256000)}); err != nil {
		t.Fatal(err)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+snap.ID.String(), "viewer", nil))
	if o.DueMinor != 0 || o.ChannelDueMinor != 256000 || o.PaidMinor != 256000 {
		t.Fatalf("after the channel's payment: due %d channel_due %d paid %d", o.DueMinor, o.ChannelDueMinor, o.PaidMinor)
	}
	// cancelled on the channel before it shipped: nobody owes anything
	other, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(in.Source.ConnectionID, "DZ-COD-2",
		contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orders.Transition(ctx, h.env.Tenant, other.Order.ID, contracts.StatusCancelled, "cancelled on daraz"); err != nil {
		t.Fatal(err)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+other.Order.ID.String(), "viewer", nil))
	if o.DueMinor != 0 || o.ChannelDueMinor != 0 {
		t.Fatalf("cancelled: due %d channel_due %d", o.DueMinor, o.ChannelDueMinor)
	}
	// merchant-shipped COD (the merchant's courier collects): due as before, nothing owed by the channel
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{})
	h.setSettings(t, map[string]any{"marketplace_cod_verification": false})
	wc := importInput(uuid.New(), "WC-COD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	wc.Source.Platform, wc.Source.PlatformCollected, wc.Source.FulfilledByChannel, wc.Source.PaymentMethod = "woocommerce", false, false, "cod"
	res, err = orders.ImportOrder(ctx, h.env.Tenant, wc)
	if err != nil {
		t.Fatal(err)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+res.Order.ID.String(), "viewer", nil))
	if o.DueMinor != 256000 || o.ChannelDueMinor != 0 || o.PaymentMethod != "cod" || res.Order.Totals.Due.Minor != 256000 {
		t.Fatalf("merchant COD: due %d channel_due %d method %s", o.DueMinor, o.ChannelDueMinor, o.PaymentMethod)
	}
}

// An inclusive channel tax that is partly inside the shipping (small lines, taxed shipping) imports instead of
// failing: the order is kept tax-exclusive with the shipping net of the tax, the total and the tax are the channel's,
// and source.marketplace.shipping_tax_minor records the adjustment. The simulated Shopify order of BUG-0696 (a ৳0
// rehydrated line, ৳60 shipping, ৳50 tax on top: ৳110) imports too.
func TestChannelTaxPartlyInShippingImports(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	// 10.00 item + 100.00 shipping = 110.00 with 50.00 tax included: the items alone cannot hold it
	small := importInput(uuid.New(), "SH-SMALL-IN", contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.BDT(1000)})
	small.Source.Platform, small.Source.FulfilledByChannel = "shopify", false
	small.DeliveryFee, small.Tax, small.TaxInclusive = money.BDT(10000), money.BDT(5000), true
	res, err := orders.ImportOrder(ctx, h.env.Tenant, small)
	if err != nil {
		t.Fatalf("inclusive tax partly in the shipping: %v", err)
	}
	if o := res.Order; o.Totals.Total.Minor != 11000 || o.Totals.Tax.Minor != 5000 || o.Totals.Delivery.Minor != 5000 ||
		o.Source.Marketplace.ShippingTaxMinor != 5000 || len(o.Taxes) != 1 || o.Taxes[0].Code != "CHANNEL" {
		t.Fatalf("small lines, inclusive tax %+v taxes %+v source %+v", o.Totals, o.Taxes, o.Source.Marketplace)
	}
	// a fitting inclusive tax is unchanged (no adjustment)
	fit := importInput(uuid.New(), "SH-FIT-IN", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	fit.Tax, fit.TaxInclusive = money.BDT(32609), true
	if res, err := orders.ImportOrder(ctx, h.env.Tenant, fit); err != nil || res.Order.Source.Marketplace.ShippingTaxMinor != 0 ||
		res.Order.Totals.Total.Minor != 256000 || res.Order.Totals.Delivery.Minor != 6000 {
		t.Fatalf("fitting inclusive tax: %+v %v", res.Order.Totals, err)
	}
	// BUG-0696: ৳0 line, ৳60 shipping, ৳50 tax on top = ৳110
	bug := importInput(uuid.New(), "SH-0696", contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.BDT(0)})
	bug.Source.Platform, bug.Source.FulfilledByChannel = "shopify", false
	bug.Tax, bug.TaxInclusive = money.BDT(5000), false
	if res, err := orders.ImportOrder(ctx, h.env.Tenant, bug); err != nil || res.Order.Totals.Total.Minor != 11000 || res.Order.Totals.Tax.Minor != 5000 {
		t.Fatalf("BUG-0696 shape: %+v %v", res.Order.Totals, err)
	}
	// a caller cannot set the adjustment itself
	forged := importInput(uuid.New(), "SH-FORGED", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	forged.Source.ShippingTaxMinor = 999
	if res, err := orders.ImportOrder(ctx, h.env.Tenant, forged); err != nil || res.Order.Source.Marketplace.ShippingTaxMinor != 0 {
		t.Fatalf("forged adjustment kept: %v", err)
	}
	// still refused: a tax larger than the items and the shipping together
	bad := importInput(uuid.New(), "SH-TOO-MUCH", contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.BDT(1000)})
	bad.DeliveryFee, bad.Tax, bad.TaxInclusive = money.BDT(2000), money.BDT(2500), true
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, bad); !apperr.HasCode(err, "invalid_tax") {
		t.Fatalf("impossible tax: %v", err)
	}
}

// GET /orders filters marketplace orders by channel platform and by connection.
func TestListOrdersByChannelPlatformAndConnection(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	darazConn, shopifyConn := uuid.New(), uuid.New()
	mk := func(conn uuid.UUID, platform, ext string) uuid.UUID {
		in := importInput(conn, ext, contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.BDT(5000)})
		in.Source.Platform = platform
		res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
		if err != nil {
			t.Fatal(err)
		}
		return res.Order.ID
	}
	d1, d2 := mk(darazConn, "daraz", "D-1"), mk(uuid.New(), "daraz", "D-2")
	s1 := mk(shopifyConn, "shopify", "S-1")
	h.create(t, orderBody(ln(h.wrap.ID, "1"))) // a messenger order
	ids := func(path string) map[uuid.UUID]bool {
		rec := h.do(t, "GET", path, "viewer", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		out := map[uuid.UUID]bool{}
		for _, o := range testkit.JSON[httpx.Page[sales.Order]](t, rec).Data {
			out[o.ID] = true
		}
		return out
	}
	if got := ids("/orders?platform=daraz"); len(got) != 2 || !got[d1] || !got[d2] {
		t.Fatalf("platform=daraz: %v", got)
	}
	if got := ids("/orders?platform=shopify&channel=marketplace"); len(got) != 1 || !got[s1] {
		t.Fatalf("platform=shopify: %v", got)
	}
	if got := ids("/orders?connection_id=" + darazConn.String()); len(got) != 1 || !got[d1] {
		t.Fatalf("connection: %v", got)
	}
	if rec := h.do(t, "GET", "/orders?platform=Not+A+Platform", "viewer", nil); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad platform: %d", rec.Code)
	}
	if rec := h.do(t, "GET", "/orders?connection_id=nope", "viewer", nil); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad connection: %d", rec.Code)
	}
}
