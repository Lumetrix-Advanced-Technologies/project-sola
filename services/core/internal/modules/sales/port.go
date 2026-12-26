package sales

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// ordersPort implements contracts.Orders for other modules (closer, checkout,
// live, shield, books...). Every method resolves through the same service as
// the HTTP API, so prices always come from the catalog and every state
// change goes through the state machine, history, audit and events.
//
// Callers may pass a ctx carrying their own tenant transaction (db.WithTx);
// sales then joins it, so the order exists iff the caller commits.
type ordersPort struct{ s *service }

var _ contracts.Orders = ordersPort{}

// sameCurrency checks an optional money input against the order currency.
func sameCurrency(field string, a money.Amount, cur string) error {
	if a.Minor == 0 || a.Currency == "" || cur == "" {
		return nil
	}
	if !strings.EqualFold(a.Currency, cur) {
		return fieldErr(field, "currency_mismatch", fmt.Sprintf("%s must be in %s", field, strings.ToUpper(cur)))
	}
	return nil
}

// fromContract maps the port input to the unified create input.
func fromContract(in contracts.CreateOrderInput, opts contracts.CreateOrderOptions) (createInput, error) {
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	for _, c := range []struct {
		f string
		a money.Amount
	}{{"delivery_fee", in.DeliveryFee}, {"discount", in.Discount}, {"prepaid_amount", in.PrepaidAmount}} {
		if err := sameCurrency(c.f, c.a, cur); err != nil {
			return createInput{}, err
		}
	}
	ci := createInput{IdempotencyKey: in.IdempotencyKey, Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, Currency: cur, ManualDiscount: in.Discount.Minor, PaymentMethod: in.PaymentMethod,
		PrepaidMinor: in.PrepaidAmount.Minor, Notes: in.Notes, Source: sourceFromContract(in.Source), VoucherCode: opts.VoucherCode,
		ReservationRef: opts.ReservationRef, Submit: in.Submit, DeliveryMethod: in.DeliveryMethod, BranchID: in.BranchID,
		AllowNegative: in.AllowNegativeStock, PricedAt: in.PricedAt}
	ci.Source.CampaignID = cleanText(opts.CampaignID, 120)
	if in.DeliveryFee.Minor > 0 { // contract: DeliveryFee > 0 overrides the computed charge
		v := in.DeliveryFee.Minor
		ci.DeliveryOverride = &v
	}
	ci.Lines = make([]lineRequest, len(in.Lines))
	for i, l := range in.Lines {
		if err := sameCurrency(fmt.Sprintf("lines[%d].discount", i), l.Discount, cur); err != nil {
			return createInput{}, err
		}
		ci.Lines[i] = lineRequest{ProductID: l.ProductID, Qty: l.Qty, ExpectedUnitPrice: l.UnitPrice, DiscountMinor: l.Discount.Minor,
			WarehouseID: l.WarehouseID, Note: l.Note}
	}
	return ci, nil
}

func (p ordersPort) CreateOrder(ctx context.Context, tenantID uuid.UUID, in contracts.CreateOrderInput) (contracts.OrderSnapshot, error) {
	return p.CreateOrderWith(ctx, tenantID, in, contracts.CreateOrderOptions{})
}

func (p ordersPort) CreateOrderWith(ctx context.Context, tenantID uuid.UUID, in contracts.CreateOrderInput,
	opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return contracts.OrderSnapshot{}, err
	}
	ci, err := fromContract(in, opts)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.create(ctx, tenantID, ci)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) QuoteOrder(ctx context.Context, tenantID uuid.UUID, in contracts.CreateOrderInput,
	opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	ci, err := fromContract(in, opts)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.quote(ctx, tenantID, ci)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) GetOrder(ctx context.Context, tenantID, orderID uuid.UUID) (contracts.OrderSnapshot, error) {
	o, err := p.s.get(ctx, tenantID, orderID)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) GetOrderByNumber(ctx context.Context, tenantID uuid.UUID, number string) (contracts.OrderSnapshot, error) {
	if strings.TrimSpace(number) == "" {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	o, err := p.s.getByNumber(ctx, tenantID, number)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) ListOrdersByContact(ctx context.Context, tenantID, contactID uuid.UUID, limit int) ([]contracts.OrderSnapshot, error) {
	switch {
	case limit <= 0:
		limit = 20
	case limit > 100:
		limit = 100
	}
	cid := contactID
	orders, err := p.s.list(ctx, tenantID, orderFilter{ContactID: &cid, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.OrderSnapshot, len(orders))
	for i := range orders {
		out[i] = toSnapshot(&orders[i], false, 0)
	}
	return out, nil
}

func (p ordersPort) Transition(ctx context.Context, tenantID, orderID uuid.UUID, to contracts.OrderStatus, reason string) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.transition(ctx, tenantID, orderID, to, reason, transitionOpts{})
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

var _ contracts.OrderDelivery = ordersPort{}

// MarkDelivered implements contracts.OrderDelivery (shield, BUG-1010): → delivered with what the courier collected.
func (p ordersPort) MarkDelivered(ctx context.Context, tenantID, orderID uuid.UUID, codCollectedMinor *int64, reason string) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.transition(ctx, tenantID, orderID, contracts.StatusDelivered, reason, transitionOpts{CODCollected: codCollectedMinor})
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) AttachTracking(ctx context.Context, tenantID, orderID uuid.UUID, courier, trackingID string) error {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return err
	}
	_, err := p.s.attachTracking(ctx, tenantID, orderID, courier, trackingID, false)
	return err
}

func (p ordersPort) UpdateShippingAddress(ctx context.Context, tenantID, orderID uuid.UUID, addr contracts.Address,
	reason string) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.update(ctx, tenantID, orderID, orderPatch{ShippingAddress: &addr, Reason: reason})
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

// ImportOrder implements contracts.Orders (owletly connect; marketplace.go).
func (p ordersPort) ImportOrder(ctx context.Context, tenantID uuid.UUID, in contracts.ImportOrderInput) (contracts.ImportOrderResult, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.ImportOrderResult{}, err
	}
	return p.s.importOrder(ctx, tenantID, in)
}

var _ contracts.CounterPricing = ordersPort{}

// PricingTerms implements contracts.CounterPricing: the terms computePricing runs with for the workspace (its VAT mode,
// the regime's rounding, the default rate, a workspace that charges no tax), so the POS app prices an offline sale as
// this module will when the sale is replayed (B4).
func (p ordersPort) PricingTerms(ctx context.Context, tenantID uuid.UUID) (contracts.PricingTerms, error) {
	cfg, err := p.s.settings(ctx, tenantID)
	if err != nil {
		return contracts.PricingTerms{}, err
	}
	return contracts.PricingTerms{VATInclusive: cfg.VATInclusive, Rounding: cfg.tax.roundingMode(), DefaultTaxBPS: cfg.DefaultTaxBPS,
		TaxForbidden: cfg.tax.Forbidden}, nil
}
