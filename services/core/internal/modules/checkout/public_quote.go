package checkout

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ---------------------------------------------------------------------------------------------------
// Quote
// ---------------------------------------------------------------------------------------------------

// pickedForRequest resolves a request against the link's lines (variant swaps go through the catalog).
func (s *service) pickedForRequest(ctx context.Context, l Link, cfg Settings, base []contracts.CartLine, req []reqLine) ([]pickedLine, error) {
	rule := lineRuleFor(l, cfg)
	var cat contracts.Catalog
	isVariantOf := func(variant, template uuid.UUID) (bool, error) {
		if l.Kind != KindCart || l.ReservationRef != "" { // a stock lock holds exactly the products on the link
			return false, nil
		}
		if cat == nil {
			c, err := s.catalog()
			if err != nil {
				return false, err
			}
			cat = c
		}
		p, err := cat.GetProduct(ctx, l.TenantID, variant)
		if err != nil {
			if apperr.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		return p.ParentID != nil && *p.ParentID == template, nil
	}
	return pickLines(base, req, rule, isVariantOf)
}

// Quote prices what the customer is about to order (no side effects, no stock held).
func (s *service) Quote(ctx context.Context, token string, req QuoteRequest, meta reqMeta) (PublicQuote, error) {
	r, err := s.resolve(ctx, token, resolveOpts{UsedAfterExpiry: true})
	if err != nil {
		return PublicQuote{}, err
	}
	l, cfg := r.Link, r.Cfg
	if !l.Submittable() {
		return PublicQuote{}, apperr.Unprocessable("link_purpose_mismatch", "this link cannot be priced")
	}
	if err := s.hit(ctx, "quote", l, meta, cfg.QuoteRequestsPerHour); err != nil {
		return PublicQuote{}, err
	}
	base, draft, problem, err := s.baseLines(ctx, l)
	if err != nil {
		return PublicQuote{}, err
	}
	if problem != nil {
		return PublicQuote{}, apperr.Unprocessable(problem.Code, problem.Message)
	}
	picks, err := s.pickedForRequest(ctx, l, cfg, base, req.Lines)
	if err != nil {
		return PublicQuote{}, err
	}
	pm := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	salesMethod := pm
	if draft != nil {
		pm = draft.PaymentMethod // fixed: confirming a draft keeps its payment method
	} else {
		pay := s.paymentChoices(ctx, l.TenantID, cfg)
		if pm == "" {
			pm = pay.Default
		}
		opt, ok := pay.option(pm)
		if !ok {
			return PublicQuote{}, apperr.Invalid("invalid payment method", apperr.Field("payment_method", "not_available", "this payment method is not available"))
		}
		salesMethod = salesPaymentMethod(opt)
	}
	voucher := cleanText(req.VoucherCode, maxVoucherLen)
	if voucher != "" {
		if !s.d.Flags.Enabled(ctx, l.TenantID, FlagVouchers) {
			return PublicQuote{}, apperr.Unprocessable("vouchers_disabled", "voucher codes are not accepted on this store")
		}
		if l.Kind != KindCart {
			return PublicQuote{}, apperr.Unprocessable("voucher_not_applicable", "a voucher cannot be added to an existing order")
		}
		voucher = strings.ReplaceAll(voucher, " ", "")
	}
	f, _ := s.form(ctx, l.TenantID)
	method, err := quoteMethod(f, req.DeliveryMethod, draft)
	if err != nil {
		return PublicQuote{}, err
	}
	orders, err := s.orders()
	if err != nil {
		return PublicQuote{}, err
	}
	if f.International { // the merchant's shipping is known without an address: no district, no zone (BUG-0490)
		if draft != nil {
			return PublicQuote{Lines: orderLines(*draft), Totals: s.totals(ctx, l.TenantID, *draft), DeliveryKnown: true, PaymentMethod: pm,
				DeliveryMethod: method}, nil
		}
		in, opts := quoteInput(l, picks, "", salesMethod, voucher)
		in.DeliveryMethod = method
		snap, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
		if err != nil {
			return PublicQuote{}, err
		}
		return PublicQuote{Lines: orderLines(snap), Totals: s.totals(ctx, l.TenantID, snap), DeliveryKnown: true, VoucherApplied: voucher != "",
			PaymentMethod: pm, DeliveryMethod: method}, nil
	}
	district := ""
	if d, ok := LookupDistrict(req.Address.District); ok {
		district = d.Name
	} else if strings.TrimSpace(req.Address.District) != "" {
		return PublicQuote{}, apperr.Invalid("invalid district", apperr.Field("address.district", "unknown_district", "choose your district"))
	}
	if draft != nil { // the draft as staff typed it (its lines are fixed), shipped to the chosen district
		t, err := s.draftTotals(ctx, orders, l, *draft, district)
		if err != nil {
			return PublicQuote{}, err
		}
		shown := district
		if shown == "" {
			shown = draft.ShippingAddress.District
		}
		if shown == "" {
			t = withoutDelivery(t)
		}
		return PublicQuote{Lines: orderLines(*draft), Totals: t, DeliveryKnown: shown != "", District: shown, PaymentMethod: pm}, nil
	}
	in, opts := quoteInput(l, picks, district, salesMethod, voucher)
	snap, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
	if err != nil {
		return PublicQuote{}, err
	}
	// sales refuses an invalid or non-qualifying code (voucher_* 422), so a priced quote with a code means it
	// applied, including free-delivery and gift vouchers, which change no discount
	t := s.totals(ctx, l.TenantID, snap)
	if district == "" {
		t = withoutDelivery(t)
	}
	return PublicQuote{Lines: orderLines(snap), Totals: t, DeliveryKnown: district != "", District: district,
		VoucherApplied: voucher != "", PaymentMethod: pm}, nil
}

// quoteMethod is the delivery method a quote prices: outside Bangladesh ship or pickup (when the shop offers it; a draft
// keeps its own), in Bangladesh always the courier (delivery_method must be empty or ship).
func quoteMethod(f addressForm, requested string, draft *contracts.OrderSnapshot) (string, error) {
	m := strings.ToLower(strings.TrimSpace(requested))
	switch {
	case f.International && draft != nil:
		return orDefault(draft.DeliveryMethod, contracts.DeliveryShip), nil
	case m == "" || m == contracts.DeliveryShip:
		if f.International {
			return contracts.DeliveryShip, nil
		}
		return "", nil
	case m == contracts.DeliveryPickup && f.International && f.Pickup:
		return contracts.DeliveryPickup, nil
	}
	return "", apperr.Invalid("invalid delivery method", apperr.Field("delivery_method", "not_available", "this delivery method is not available"))
}

// withoutDelivery takes delivery out of quote totals while no district is chosen (delivery_known false): sales
// prices an address without a district at the outside-Dhaka rate, which the customer has not chosen yet, so
// the quote shows items, discount and tax only and the page asks for the district.
func withoutDelivery(t PublicOrderTotals) PublicOrderTotals {
	t.TotalMinor -= t.DeliveryMinor
	t.DueMinor = max(t.DueMinor-t.DeliveryMinor, 0)
	t.DeliveryMinor = 0
	return t
}
