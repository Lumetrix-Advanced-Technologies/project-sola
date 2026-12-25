package sales_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// A counter sale of owlERP POS (channel pos with source.pos_sale_id, public beta track B3) is handed over at the
// counter: through the Orders port it confirms without a phone or an address, is approved at once whatever
// verification_mode says, is never charged for delivery and, when the register sells past its stock, reserves with
// AllowNegative. The sales API cannot make one: POST /orders drops
// source.pos_sale_id, so a pos-channel order taken there is an ordinary order (address, delivery charge, stock check).
func TestCounterSalesThroughThePort(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	sale := uuid.New()
	in := contracts.CreateOrderInput{Channel: contracts.ChannelPOS, Customer: contracts.Customer{Name: "Walk-in customer"}, Currency: "BDT",
		Lines: []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(12), Discount: money.BDT(0)}}, Submit: true,
		Source: contracts.OrderSource{POSSaleID: &sale}, AllowNegativeStock: true}
	// nothing to verify at the counter: approved at confirmation in shield mode with shield installed and in manual
	// mode, while an ordinary order waits as before
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{})
	for _, mode := range []string{"shield", "manual"} {
		h.setSettings(t, map[string]any{"verification_mode": mode})
		other := uuid.New()
		vin := in
		vin.Source.POSSaleID, vin.AllowNegativeStock = &other, false
		vin.Lines = []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1), Discount: money.BDT(0)}}
		v, err := orders.CreateOrder(ctx, h.env.Tenant, vin)
		if err != nil || v.Status != contracts.StatusReadyForDispatch {
			t.Fatalf("verification_mode %s: a counter sale is %s (%v), want ready_for_dispatch", mode, v.Status, err)
		}
		body := orderBody(ln(h.panjabi.ID, "1"))
		body["submit"] = true
		if got := h.create(t, body); got.Status != contracts.StatusPendingVerification {
			t.Fatalf("verification_mode %s: an ordinary order is %s, want pending_verification", mode, got.Status)
		}
	}
	h.setSettings(t, map[string]any{"verification_mode": "shield"})
	o, err := orders.CreateOrder(ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatalf("a counter sale past the stock: %v", err)
	}
	if o.Status != contracts.StatusReadyForDispatch || o.Totals.Delivery.Minor != 0 || o.Source.POSSaleID == nil || *o.Source.POSSaleID != sale ||
		o.Totals.Total.Minor != 12*250000 {
		t.Fatalf("counter order %+v", o)
	}
	if r := h.inv.res[o.ReservationRef]; r == nil || !r.allowNeg {
		t.Fatalf("the reservation of a register selling past its stock: %+v", r)
	}
	// AllowNegativeStock means nothing without a pos sale: an ordinary pos-channel order is checked against the stock
	in.Source.POSSaleID, in.Customer.Phone = nil, "01711000101"
	in.ShippingAddress = contracts.Address{Line1: "House 12, Road 7", Area: "Dhanmondi", District: "Dhaka"}
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); err == nil {
		t.Fatal("AllowNegativeStock reserved past the stock for an order that is not a counter sale")
	}

	body := orderBody(ln(h.panjabi.ID, "1"))
	body["channel"] = "pos"
	body["source"] = map[string]any{"pos_sale_id": uuid.New()}
	got := h.create(t, body)
	if got.Source.POSSaleID != nil || got.DeliveryChargeMinor == 0 {
		t.Fatalf("POST /orders made a counter sale: source %+v, delivery %d", got.Source, got.DeliveryChargeMinor)
	}
	delete(body, "shipping_address")
	if rec := h.do(t, "POST", "/orders", "sales", map[string]any{"channel": "pos", "customer": body["customer"], "lines": body["lines"],
		"submit": true, "source": map[string]any{"pos_sale_id": uuid.New()}}); rec.Code < 400 {
		t.Fatalf("a submitted pos-channel order without an address through the API: %d %s", rec.Code, rec.Body)
	}
}

// atCatalog records the instant each quote is asked for.
type atCatalog struct {
	*fakeCatalog
	ats []time.Time
}

func (c *atCatalog) QuotePrice(ctx context.Context, tid, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	c.ats = append(c.ats, at)
	return c.fakeCatalog.QuotePrice(ctx, tid, id, at)
}

// The POS app prices a sale offline (B4): CounterPricing gives it sales' terms, and a counter sale replayed later is
// priced at the instant it was sold (PricedAt), never ahead of now nor more than 30 days back; any other order ignores
// PricedAt.
func TestCounterPricingTermsAndPricedAt(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	terms, err := ports.MustGet[contracts.CounterPricing](h.env.Deps.Ports).PricingTerms(ctx, h.env.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	h.setSettings(t, map[string]any{"vat_inclusive": !terms.VATInclusive, "default_tax_bps": 750})
	flipped, err := ports.MustGet[contracts.CounterPricing](h.env.Deps.Ports).PricingTerms(ctx, h.env.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	if flipped.VATInclusive == terms.VATInclusive || flipped.DefaultTaxBPS != 750 || flipped.EffectiveRateBP(0) != 750 || flipped.EffectiveRateBP(1500) != 1500 {
		t.Fatalf("terms %+v after the settings changed, were %+v", flipped, terms)
	}
	if (contracts.PricingTerms{TaxForbidden: true, DefaultTaxBPS: 1500}).EffectiveRateBP(1500) != 0 {
		t.Fatal("a workspace that charges no tax prices every line at 0 %")
	}

	cat := &atCatalog{fakeCatalog: h.cat}
	ports.Replace[contracts.Catalog](h.env.Deps.Ports, cat)
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	now := h.env.Clock.Now()
	sold := now.Add(-3 * time.Hour)
	sale := uuid.New()
	in := contracts.CreateOrderInput{Channel: contracts.ChannelPOS, Customer: contracts.Customer{Name: "Walk-in customer"}, Currency: "BDT",
		Lines: []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1), Discount: money.BDT(0)}}, Submit: true,
		Source: contracts.OrderSource{POSSaleID: &sale}, PricedAt: &sold}
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); err != nil {
		t.Fatal(err)
	}
	future := now.Add(time.Hour)
	other := uuid.New()
	in.Source.POSSaleID, in.PricedAt = &other, &future
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); err != nil {
		t.Fatal(err)
	}
	ancient := now.Add(-31 * 24 * time.Hour) // further back than any till keeps a sale: priced now
	third := uuid.New()
	in.Source.POSSaleID, in.PricedAt = &third, &ancient
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); err != nil {
		t.Fatal(err)
	}
	in.Source.POSSaleID, in.PricedAt, in.Channel = nil, &sold, contracts.ChannelManual
	in.Customer.Phone, in.ShippingAddress = "01711000101", contracts.Address{Line1: "House 12, Road 7", Area: "Dhanmondi", District: "Dhaka"}
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); err != nil {
		t.Fatal(err)
	}
	if len(cat.ats) != 4 || !cat.ats[0].Equal(sold) || !cat.ats[1].Equal(now) || !cat.ats[2].Equal(now) || !cat.ats[3].Equal(now) {
		t.Fatalf("priced at %v, want the sale's instant, then now (a future instant, an instant 31 days back), then now (not a counter sale)", cat.ats)
	}

	// QuoteOrder prices as CreateOrder would, PricedAt included (BUG-1343: pos compares a back-dated sale's price then
	// and now through the quote, which priced every order now)
	cat.ats = nil
	fourth := uuid.New()
	in.Source.POSSaleID, in.PricedAt, in.Channel = &fourth, &sold, contracts.ChannelPOS
	if _, err := orders.QuoteOrder(ctx, h.env.Tenant, in, contracts.CreateOrderOptions{}); err != nil {
		t.Fatal(err)
	}
	in.PricedAt = nil
	if _, err := orders.QuoteOrder(ctx, h.env.Tenant, in, contracts.CreateOrderOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(cat.ats) != 2 || !cat.ats[0].Equal(sold) || !cat.ats[1].Equal(now) {
		t.Fatalf("quoted at %v, want the sale's instant, then now", cat.ats)
	}
}
