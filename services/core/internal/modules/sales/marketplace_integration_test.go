package sales_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func importInput(conn uuid.UUID, ext string, lines ...contracts.ImportLine) contracts.ImportOrderInput {
	return contracts.ImportOrderInput{
		Source: contracts.MarketplaceRef{ConnectionID: conn, Platform: "daraz", ExternalOrderID: ext, ExternalNumber: "#DA-1001",
			PlatformCollected: true, FulfilledByChannel: true},
		Customer:        contracts.Customer{Name: "Ayesha Rahman", Phone: "+8801711000555"},
		ShippingAddress: contracts.Address{Line1: "House 5", District: "Dhaka"},
		Lines:           lines, Currency: "BDT", DeliveryFee: money.BDT(6000),
	}
}

func TestImportOrderIdempotentAtChannelPrices(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	conn := uuid.New()
	h.inv.stock(h.shawl.ID, 4)
	// the channel sells below owletly's price (250000) and the saree is on an event price: kept as sold
	in := importInput(conn, "DZ-1", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(2), UnitPrice: money.BDT(240000)},
		contracts.ImportLine{ProductID: h.shawl.ID, Qty: qty.Int(1), UnitPrice: money.BDT(100000)}) // off-season: the channel sold it
	in.Payment = &contracts.OrderPayment{DedupeKey: "connect:x:paid", Kind: contracts.OrderPaymentPrepaid, Method: "daraz",
		Amount: money.BDT(2*240000 + 100000 + 6000)}
	res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Order
	if !res.Created || o.Channel != contracts.ChannelMarketplace || o.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("imported %+v created=%v", o.Status, res.Created)
	}
	if o.Totals.Total.Minor != 2*240000+100000+6000 || o.Lines[0].UnitPrice.Minor != 240000 {
		t.Fatalf("channel prices not kept: %+v", o.Totals)
	}
	if o.Source.Marketplace == nil || o.Source.Marketplace.ExternalOrderID != "DZ-1" || !o.Source.Marketplace.PlatformCollected {
		t.Fatalf("source %+v", o.Source)
	}
	if o.PaymentMethod != "prepaid" || o.Totals.Paid.Minor != o.Totals.Total.Minor || o.Totals.Due.Minor != 0 {
		t.Fatalf("platform-collected payment: method %s paid %d due %d", o.PaymentMethod, o.Totals.Paid.Minor, o.Totals.Due.Minor)
	}
	if o.ReservationRef == "" || h.inv.status(o.ReservationRef) != contracts.ReservationActive || h.inv.ttl(o.ReservationRef) != 0 {
		t.Fatalf("stock must be held without expiry: %q ttl=%v", o.ReservationRef, h.inv.ttl(o.ReservationRef))
	}
	// idempotent: same channel order → same owletly order, nothing reserved twice
	again, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	if err != nil || again.Created || again.Order.ID != o.ID {
		t.Fatalf("second import %+v %v", again, err)
	}
	// the same external id on another connection is another order
	other, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-1", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(240000)}))
	if err != nil || !other.Created || other.Order.ID == o.ID {
		t.Fatalf("other connection %v", err)
	}
	// history: created as draft, then pending verification, then ready (verified by the channel)
	if evs := h.events(t, o.ID.String()); len(evs) < 3 || evs[0].Type != "sales.order.created" || evs[len(evs)-1].Type != "sales.order.ready_for_dispatch" {
		t.Fatalf("events %+v", evs)
	}
}

func TestImportOrderConcurrentRetriesCreateOne(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	in := importInput(uuid.New(), "DZ-RACE", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := orders.ImportOrder(ctx, h.env.Tenant, in); err == nil {
				ids <- r.Order.ID
			} else if !apperr.HasCode(err, "idempotency_conflict") {
				t.Errorf("import: %v", err)
			}
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[uuid.UUID]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("concurrent imports created %d orders", len(seen))
	}
}

func TestImportOrderOversoldIsRecorded(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	// only 3 sarees in stock; the channel sold 5
	res, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-OVER",
		contracts.ImportLine{ProductID: h.saree.ID, Qty: qty.Int(5), UnitPrice: money.BDT(400000)}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || len(res.Oversold) != 1 || res.Oversold[0] != h.saree.ID || res.Order.ReservationRef != "" {
		t.Fatalf("oversold %+v ref=%q", res.Oversold, res.Order.ReservationRef)
	}
	if res.Order.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("status %s", res.Order.Status)
	}
	// BUG-1014: no stock is held to ship it, so shield's ready-to-ship check must see it as not ready (a merchant-shipped
	// COD import is verified by shield: in Bangladesh at most 10 % of the goods may be asked in advance)
	if got, err := orders.GetOrder(ctx, h.env.Tenant, res.Order.ID); err != nil || !res.Order.HasPreOrder || !got.HasPreOrder {
		t.Fatalf("an oversold import is not marked pre-order: result %v, stored %v %v", res.Order.HasPreOrder, got.HasPreOrder, err)
	}
	// it wins the restocked units: ready to ship again
	h.inv.stock(h.saree.ID, 8)
	reserver, _ := ports.Get[contracts.MarketplaceReservations](h.env.Deps.Ports)
	won, err := reserver.ReserveImportedOrder(ctx, h.env.Tenant, res.Order.ID)
	if err != nil || won.ReservationRef == "" || won.HasPreOrder {
		t.Fatalf("reserved oversold import: ref %q, pre-order %v, %v", won.ReservationRef, won.HasPreOrder, err)
	}
	// an import with its stock held is not a pre-order
	held, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-HELD",
		contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if err != nil || held.Order.ReservationRef == "" || held.Order.HasPreOrder {
		t.Fatalf("import with stock: ref %q, pre-order %v, %v", held.Order.ReservationRef, held.Order.HasPreOrder, err)
	}
}

// BUG-1014 (review): an import holding no stock stays not ready to ship through every re-price. HasPreOrder was set
// again from the pre-order lines only, so an address edit, a delivery change or a channel reduction of an oversold
// import cleared it, and shield's re-assessment of the amendment took the order as ready to ship again (a later advance
// above the 10 % not-ready cap, DCOG ৩.২.১০). A reduction whose stock is not won again leaves the import awaiting it.
func TestOversoldImportStaysNotReadyWhenAmended(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	red, _ := ports.Get[contracts.MarketplaceOrderReducer](h.env.Deps.Ports)
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{}) // shield verifies a merchant-shipped COD import
	cod := func(ext string, l contracts.ImportLine) contracts.ImportOrderInput {
		in := importInput(uuid.New(), ext, l)
		in.Source.Platform, in.Source.PlatformCollected, in.Source.FulfilledByChannel = "woocommerce", false, false
		return in
	}
	stored := func(id uuid.UUID) contracts.OrderSnapshot {
		t.Helper()
		o, err := orders.GetOrder(ctx, h.env.Tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	amendedPreOrder := func(id uuid.UUID) any {
		t.Helper()
		evs := h.events(t, id.String())
		last := evs[len(evs)-1]
		snap, _ := last.Data["snapshot"].(map[string]any)
		if last.Type != "sales.order.amended" || snap == nil {
			t.Fatalf("last event %s", last.Type)
		}
		return snap["has_pre_order"]
	}

	// 5 sarees sold, 3 in stock: recorded oversold, awaiting its stock
	res, err := orders.ImportOrder(ctx, h.env.Tenant, cod("WC-OVER", contracts.ImportLine{ProductID: h.saree.ID, Qty: qty.Int(5), UnitPrice: money.BDT(400000)}))
	if err != nil || res.Order.Status != contracts.StatusPendingVerification || res.Order.ReservationRef != "" || !res.Order.HasPreOrder {
		t.Fatalf("oversold COD import: %s ref %q pre-order %v %v", res.Order.Status, res.Order.ReservationRef, res.Order.HasPreOrder, err)
	}
	id := res.Order.ID
	// the merchant corrects the address (an amendment shield re-assesses): still no stock held
	rec := h.do(t, "PATCH", "/orders/"+id.String(), "sales", map[string]any{
		"shipping_address": map[string]any{"line1": "Zindabazar 4", "district": "Sylhet"}})
	testkit.Status(t, rec, 200)
	if o := testkit.JSON[sales.Order](t, rec); !o.HasPreOrder || !stored(id).HasPreOrder || amendedPreOrder(id) != true {
		t.Fatalf("address edit cleared the oversold marking: %v %v %v", o.HasPreOrder, stored(id).HasPreOrder, amendedPreOrder(id))
	}
	// and the delivery charge
	testkit.Status(t, h.do(t, "PATCH", "/orders/"+id.String(), "sales", map[string]any{"delivery_charge_override_minor": 8000}), 200)
	if o := stored(id); !o.HasPreOrder || o.Totals.Delivery.Minor != 8000 {
		t.Fatalf("delivery edit: pre-order %v, delivery %d", o.HasPreOrder, o.Totals.Delivery.Minor)
	}
	// the channel lowers it: by its total only, then by one saree (4 are still more than the 3 in stock)
	got, err := red.ReduceImportedOrder(ctx, h.env.Tenant, id, contracts.ReduceImportInput{Total: money.BDT(1900000)})
	if err != nil || got.Totals.Total.Minor != 1900000 || !got.HasPreOrder || !stored(id).HasPreOrder {
		t.Fatalf("total-only reduction: total %d pre-order %v %v", got.Totals.Total.Minor, got.HasPreOrder, err)
	}
	got, err = red.ReduceImportedOrder(ctx, h.env.Tenant, id, contracts.ReduceImportInput{
		Lines: []contracts.ReduceLine{{ProductID: h.saree.ID, Qty: qty.Int(4)}}})
	if err != nil || got.Lines[0].Qty != qty.Int(4) || got.ReservationRef != "" || !got.HasPreOrder || amendedPreOrder(id) != true {
		t.Fatalf("line reduction: %+v ref %q pre-order %v %v", got.Lines, got.ReservationRef, got.HasPreOrder, err)
	}

	// an import holding its stock is ready to ship; lowered by the channel after its units went (a stock count), its
	// reservation is not won again: it awaits its stock now
	h.inv.stock(h.panjabi.ID, 2)
	held, err := orders.ImportOrder(ctx, h.env.Tenant, cod("WC-HELD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(2), UnitPrice: money.BDT(250000)}))
	if err != nil || held.Order.ReservationRef == "" || held.Order.HasPreOrder {
		t.Fatalf("import with stock: ref %q pre-order %v %v", held.Order.ReservationRef, held.Order.HasPreOrder, err)
	}
	h.inv.stock(h.panjabi.ID, 0)
	got, err = red.ReduceImportedOrder(ctx, h.env.Tenant, held.Order.ID, contracts.ReduceImportInput{
		Lines: []contracts.ReduceLine{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}})
	if err != nil || got.ReservationRef != "" || !got.HasPreOrder || !stored(held.Order.ID).HasPreOrder {
		t.Fatalf("reduced without its stock: ref %q pre-order %v %v", got.ReservationRef, got.HasPreOrder, err)
	}
	// restocked and won: ready to ship again
	h.inv.stock(h.panjabi.ID, 5)
	reserver, _ := ports.Get[contracts.MarketplaceReservations](h.env.Deps.Ports)
	if won, err := reserver.ReserveImportedOrder(ctx, h.env.Tenant, held.Order.ID); err != nil || won.ReservationRef == "" || won.HasPreOrder {
		t.Fatalf("reserved again: ref %q pre-order %v %v", won.ReservationRef, won.HasPreOrder, err)
	}
}

func TestImportOrderStatusFlowAndCOD(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	in := importInput(uuid.New(), "DZ-FLOW", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	id := res.Order.ID
	if _, err := orders.Transition(ctx, h.env.Tenant, id, contracts.StatusDispatched, "shipped by daraz"); err != nil {
		t.Fatal(err)
	}
	if h.inv.status(res.Order.ReservationRef) != contracts.ReservationCommitted {
		t.Fatal("dispatch commits the hold")
	}
	o, err := orders.Transition(ctx, h.env.Tenant, id, contracts.StatusDelivered, "delivered by daraz")
	if err != nil {
		t.Fatal(err)
	}
	// the channel collects: never courier COD, even before its payment is recorded
	if o.Totals.Due.Minor == 0 && o.Totals.Paid.Minor == 0 {
		t.Log("due shown as 0")
	}
	if ev := h.events(t, id.String()); ev[len(ev)-1].Type != "sales.order.delivered" || ev[len(ev)-1].Data["cod_collected_minor"] != float64(0) {
		t.Fatalf("delivered event %+v", ev[len(ev)-1].Data["cod_collected_minor"])
	}
	// a cancellation on the channel releases the hold
	res2, _ := orders.ImportOrder(ctx, h.env.Tenant, importInput(in.Source.ConnectionID, "DZ-CANCEL",
		contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if _, err := orders.Transition(ctx, h.env.Tenant, res2.Order.ID, contracts.StatusCancelled, "cancelled on daraz"); err != nil {
		t.Fatal(err)
	}
	if h.inv.status(res2.Order.ReservationRef) != contracts.ReservationReleased {
		t.Fatal("cancel releases the hold")
	}
}

func TestImportOrderValidationAndChannelGuard(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, contracts.ImportOrderInput{}); !apperr.HasCode(err, "validation_failed") && apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("empty: %v", err)
	}
	tpl, _ := h.cat.addVariants("TS-TPL", "Tee", 50000, "S", "M")
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-TPL", contracts.ImportLine{ProductID: tpl.ID, Qty: qty.Int(1), UnitPrice: money.BDT(50000)})); !apperr.HasCode(err, "variant_required") {
		t.Fatalf("template: %v", err)
	}
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "DZ-USD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.New(1000, "USD")})); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}
	// the regular create paths can never make a marketplace order (HTTP and CreateOrder)
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["channel"] = "marketplace"
	rec := h.do(t, "POST", "/orders", "sales", body)
	if rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("HTTP marketplace channel: %d %s", rec.Code, rec.Body.String())
	}
	body["channel"] = "messenger"
	body["source"] = map[string]any{"marketplace": map[string]any{"connection_id": uuid.New(), "external_order_id": "spoof", "platform": "daraz"}}
	o := h.create(t, body)
	if o.Source.Marketplace != nil {
		t.Fatal("a client set source.marketplace")
	}
}

// A marketplace order the merchant ships and the buyer pays on delivery waits for shield's COD checks (when shield
// is installed); channel-prepaid and channel-fulfilled orders skip them; the setting switches it off. The channel's
// tax is kept as charged.
func TestImportOrderCODVerificationAndChannelTax(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{}) // shield is installed
	cod := importInput(uuid.New(), "WC-COD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	cod.Source.Platform, cod.Source.PlatformCollected, cod.Source.FulfilledByChannel = "woocommerce", false, false
	res, err := orders.ImportOrder(ctx, h.env.Tenant, cod)
	if err != nil {
		t.Fatal(err)
	}
	if res.Order.Status != contracts.StatusPendingVerification || res.Order.PaymentMethod != "cod" || res.Order.Totals.Due.Minor == 0 {
		t.Fatalf("merchant-shipped COD %s %s due %d", res.Order.Status, res.Order.PaymentMethod, res.Order.Totals.Due.Minor)
	}
	prepaid := importInput(uuid.New(), "SH-PAID", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	prepaid.Source.Platform, prepaid.Source.FulfilledByChannel = "shopify", false
	if res, err := orders.ImportOrder(ctx, h.env.Tenant, prepaid); err != nil || res.Order.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("channel-prepaid %v %v", res.Order.Status, err)
	}
	if _, err := h.env.Deps.Settings.Set(ctx, &h.env.Tenant, "sales", map[string]any{"marketplace_cod_verification": false}, "test"); err != nil {
		t.Fatal(err)
	}
	cod2 := cod
	cod2.Source.ExternalOrderID = "WC-COD-2"
	if res, err := orders.ImportOrder(ctx, h.env.Tenant, cod2); err != nil || res.Order.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("setting off %v %v", res.Order.Status, err)
	}

	// tax-exclusive channel: 2500.00 + 60.00 delivery + 200.00 tax = 2760.00, recorded as charged
	taxed := importInput(uuid.New(), "SH-TAX", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	taxed.Source.Platform, taxed.Source.FulfilledByChannel = "shopify", false
	taxed.Tax, taxed.TaxInclusive = money.BDT(20000), false
	taxed.Payment = &contracts.OrderPayment{DedupeKey: "x:tax", Kind: contracts.OrderPaymentPrepaid, Method: "shopify", Amount: money.BDT(276000)}
	res, err = orders.ImportOrder(ctx, h.env.Tenant, taxed)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Order; o.Totals.Tax.Minor != 20000 || o.Totals.Total.Minor != 276000 || o.Totals.Paid.Minor != 276000 || len(o.Taxes) != 1 ||
		o.Taxes[0].Code != "CHANNEL" || o.Taxes[0].RateBP != 800 {
		t.Fatalf("exclusive channel tax %+v %+v", o.Totals, o.Taxes)
	}
	// tax-inclusive channel: the total stays the channel's
	incl := importInput(uuid.New(), "SH-INCL", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	incl.Tax, incl.TaxInclusive = money.BDT(32609), true
	res, err = orders.ImportOrder(ctx, h.env.Tenant, incl)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Order; o.Totals.Tax.Minor != 32609 || o.Totals.Total.Minor != 256000 {
		t.Fatalf("inclusive channel tax %+v", o.Totals)
	}
	bad := importInput(uuid.New(), "SH-BAD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	bad.Tax = money.New(100, "USD")
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, bad); !apperr.HasCode(err, "invalid_tax") {
		t.Fatalf("tax in another currency: %v", err)
	}

	// a free (giveaway) item with taxed shipping imports with the channel's total instead of failing for good:
	// tax-exclusive: 0 + 60.00 delivery + 5.00 tax = 65.00, the tax on the first line at 0 bp
	free := importInput(uuid.New(), "SH-FREE-EX", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(0)})
	free.Tax = money.BDT(500)
	res, err = orders.ImportOrder(ctx, h.env.Tenant, free)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Order; o.Totals.Tax.Minor != 500 || o.Totals.Delivery.Minor != 6000 || o.Totals.Total.Minor != 6500 ||
		len(o.Taxes) != 1 || o.Taxes[0].Code != "CHANNEL" || o.Taxes[0].RateBP != 0 {
		t.Fatalf("free item, exclusive tax %+v %+v", o.Totals, o.Taxes)
	}
	// tax-inclusive: the 5.00 tax is inside the 60.00 shipping → shipping 55.00 + tax 5.00, total still 60.00
	freeIncl := importInput(uuid.New(), "SH-FREE-IN", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(0)})
	freeIncl.Tax, freeIncl.TaxInclusive = money.BDT(500), true
	res, err = orders.ImportOrder(ctx, h.env.Tenant, freeIncl)
	if err != nil {
		t.Fatal(err)
	}
	if o := res.Order; o.Totals.Tax.Minor != 500 || o.Totals.Delivery.Minor != 5500 || o.Totals.Total.Minor != 6000 {
		t.Fatalf("free item, inclusive tax %+v", o.Totals)
	}
	// a fully discounted order whose inclusive shipping holds the tax: same rule
	disc := importInput(uuid.New(), "SH-DISC-IN", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)})
	disc.Discount, disc.Tax, disc.TaxInclusive = money.BDT(250000), money.BDT(500), true
	if res, err = orders.ImportOrder(ctx, h.env.Tenant, disc); err != nil || res.Order.Totals.Total.Minor != 6000 || res.Order.Totals.Tax.Minor != 500 {
		t.Fatalf("fully discounted, inclusive tax %+v %v", res.Order.Totals, err)
	}
	// inclusive tax larger than everything it could sit in is still refused
	tooMuch := importInput(uuid.New(), "SH-FREE-BAD", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(0)})
	tooMuch.Tax, tooMuch.TaxInclusive = money.BDT(7000), true
	if _, err := orders.ImportOrder(ctx, h.env.Tenant, tooMuch); !apperr.HasCode(err, "invalid_tax") {
		t.Fatalf("inclusive tax above the shipping: %v", err)
	}
}

// RedactOrders erases the customer data of finished orders at once and of in-flight orders when they finish.
func TestRedactOrders(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	red, err := ports.Get[contracts.OrderRedaction](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "R-1", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	b, _ := orders.ImportOrder(ctx, h.env.Tenant, importInput(uuid.New(), "R-2", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(250000)}))
	if _, err := orders.Transition(ctx, h.env.Tenant, a.Order.ID, contracts.StatusCancelled, "cancelled on the channel"); err != nil {
		t.Fatal(err)
	}
	erased, scheduled, err := red.RedactOrders(ctx, h.env.Tenant, []uuid.UUID{a.Order.ID, b.Order.ID, uuid.New()}, "shopify customer_redact")
	if err != nil || erased != 1 || scheduled != 1 {
		t.Fatalf("redact %d %d %v", erased, scheduled, err)
	}
	if o, _ := orders.GetOrder(ctx, h.env.Tenant, a.Order.ID); o.Customer.Phone != "" || o.Customer.Name != "" {
		t.Fatalf("finished order kept %+v", o.Customer)
	}
	if o, _ := orders.GetOrder(ctx, h.env.Tenant, b.Order.ID); o.Customer.Phone == "" {
		t.Fatal("an in-flight order keeps what the courier needs until it finishes")
	}
	if _, err := orders.Transition(ctx, h.env.Tenant, b.Order.ID, contracts.StatusCancelled, "x"); err != nil {
		t.Fatal(err)
	}
	if o, _ := orders.GetOrder(ctx, h.env.Tenant, b.Order.ID); o.Customer.Phone != "" {
		t.Fatal("erased when it finished")
	}
	if e, s, err := red.RedactOrders(ctx, h.env.Tenant, []uuid.UUID{a.Order.ID}, "again"); err != nil || e+s != 0 {
		t.Fatal("idempotent")
	}
}

// A channel that reports no tax sells at the prices the buyer paid: in a tax-exclusive workspace the workspace's VAT
// is inside them, never added on top, so the order total stays the channel's (2026-12-05 review).
func TestImportOrderZeroTaxInTaxExclusiveWorkspace(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if _, err := h.env.Deps.Settings.Set(ctx, &h.env.Tenant, "sales", map[string]any{"vat_inclusive": false, "default_tax_bps": 1500}, "test"); err != nil {
		t.Fatal(err)
	}
	in := importInput(uuid.New(), "DZ-ZT", contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(100000)})
	in.DeliveryFee = money.BDT(0)
	in.Payment = &contracts.OrderPayment{DedupeKey: "connect:zt:paid", Kind: contracts.OrderPaymentPrepaid, Method: "daraz", Amount: money.BDT(100000)}
	res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Order.Totals.Total.Minor != 100000 || res.Order.Totals.Paid.Minor != 100000 {
		t.Fatalf("zero-tax channel order total %d paid %d, want the channel's 100000", res.Order.Totals.Total.Minor, res.Order.Totals.Paid.Minor)
	}
}
