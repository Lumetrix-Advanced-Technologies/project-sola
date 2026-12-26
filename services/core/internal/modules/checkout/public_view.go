package checkout

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------------------------------
// GET link
// ---------------------------------------------------------------------------------------------------

func initials(name string) string { return contracts.MerchantInitials(name) }

// merchant is the page's store header: the seller is the business owner (D-587, founders 2026-12-03) — the store's own
// merchant_name, else the workspace's name (contracts.Workspace), so a store that never set a name is still presented
// as the seller instead of an anonymous heading. Neutral ("") only when identity cannot say.
func (s *service) merchant(ctx context.Context, tenantID uuid.UUID, cfg Settings) PublicMerchant {
	name := strings.TrimSpace(cfg.MerchantName)
	if name == "" {
		name = s.workspaceName(ctx, tenantID)
	}
	return PublicMerchant{Name: name, Initials: initials(name), LogoColor: cfg.LogoColor, ShowPoweredBy: s.showPoweredBy(ctx, tenantID, cfg)}
}

// rules are the page's client-side constraints for this link (allow_qty_edit is what applies to this link, not
// only the store setting: draft-order and stock-lock links are fixed).
func (s *service) rules(ctx context.Context, l Link, cfg Settings) *PublicRules {
	return &PublicRules{AllowQtyEdit: lineRuleFor(l, cfg).AllowEdit, MaxQtyPerLine: cfg.MaxQtyPerLine, RequireAddressArea: cfg.RequireAddressArea,
		VouchersEnabled: s.d.Flags.Enabled(ctx, l.TenantID, FlagVouchers) && l.Kind == KindCart, MinAddressLength: minAddressLen, MinNameLength: minNameLen,
		DeviceCheck: s.deviceCheck(ctx, l.TenantID)}
}

// PublicView builds the checkout page payload and records the open.
func (s *service) PublicView(ctx context.Context, token string, meta reqMeta) (PublicLink, error) {
	r, err := s.resolve(ctx, token, resolveOpts{MarkOpen: true, Meta: meta, AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicLink{}, err
	}
	l, cfg := r.Link, r.Cfg
	now := s.now()
	out := PublicLink{
		Link: PublicLinkMeta{Purpose: l.Purpose, Kind: l.Kind, State: l.State(now), Channel: string(l.Channel), ExpiresAt: l.ExpiresAt,
			ExpiresInSeconds: max64(int64(l.ExpiresAt.Sub(now).Seconds()), 0)},
		Merchant: s.merchant(ctx, l.TenantID, cfg),
		Site:     s.publicSite(ctx, l.TenantID), // every shopper page carries the shop's own content (BUG-0600)
	}
	switch {
	case l.Submittable() && out.Link.State == StateSubmitted:
		info, err := s.submittedInfo(ctx, l, cfg)
		if err != nil {
			return PublicLink{}, err
		}
		out.Submitted = info
		if l.OrderID != nil {
			if st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg); err == nil {
				out.Status = &st
			}
		}
	case l.Purpose == PurposeOrderStatus:
		st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg)
		if err != nil {
			return PublicLink{}, err
		}
		out.Status = &st
	case l.Purpose == PurposeAdvanceFee:
		out.Advance = &PublicAdvance{AmountMinor: deref64(l.AmountMinor), Currency: l.Currency, Methods: s.advanceMethods(ctx, l.TenantID),
			Paid: l.State(now) == StateSubmitted}
		if st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg); err == nil {
			out.Status = &st
		}
	default: // a cart or a draft order to confirm
		f, pol := s.form(ctx, l.TenantID)
		out.AddressForm = publicForm(f)
		if !f.International { // outside Bangladesh the page asks for an international address instead (BUG-0490)
			out.Districts, out.Divisions = Districts, Divisions
		}
		if l.Kind == KindCart { // a draft is confirmed with the payment method staff agreed (Orders cannot change it)
			out.Payment = s.paymentChoices(ctx, l.TenantID, cfg)
		}
		out.Rules = s.rules(ctx, l, cfg)
		out.Prefill = s.prefillFor(ctx, l, f)
		if err := s.fillOrderable(ctx, l, cfg, f, pol, &out); err != nil {
			return PublicLink{}, err
		}
	}
	return out, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// advanceMethods are the providers an advance fee can be paid with: since 2026-12-02 shield collects it through
// online payments (ADR-0021 step 4), so these are the payments providers the workspace can take a payment with now
// (its country pack's, enabled and ready; Bangladesh: bKash), the pack default first. They do not depend on payment_methods (how the customer may pay the ORDER): a COD-only store still
// collects shield's advance. shield's payment page (/public/v1/shield/advance/{token}) has the authoritative list.
// Without online payments (not installed) the legacy wallets are listed: only advances requested before the move
// (deprecated wallet kind) can still be paid then.
func (s *service) advanceMethods(ctx context.Context, tenantID uuid.UUID) []string {
	if _, ok := s.payments(); ok {
		usable := s.usableProviders(ctx, tenantID)
		out := []string{}
		for _, m := range []string{PayBkash, PayCard} { // a provider serves one method; keep a stable order
			if p, ok := usable[m]; ok && !slices.Contains(out, p.Name) {
				if p.Default {
					out = append([]string{p.Name}, out...)
				} else {
					out = append(out, p.Name)
				}
			}
		}
		return out
	}
	var out []string
	for _, m := range AllPaymentMethods {
		if IsAdvanceMethod(m) {
			out = append(out, m)
		}
	}
	return out
}

// prefillFor returns the masked details known about the customer (link contact, else the draft order).
func (s *service) prefillFor(ctx context.Context, l Link, f addressForm) *PublicPrefill {
	sv := s.savedDetails(ctx, l)
	if !f.keeps(sv.Address) { // outside Bangladesh: not a Bangladeshi address, nor one in a country not shipped to (BUG-0490)
		sv.Address = nil
	}
	if sv.Name == "" && sv.Phone == "" && sv.Address == nil {
		return &PublicPrefill{}
	}
	p := &PublicPrefill{Name: sv.Name, HasPhone: sv.Phone != "", HasAddress: sv.Address != nil}
	if sv.Phone != "" {
		p.PhoneMasked = maskPhone(sv.Phone)
	}
	if a := sv.Address; a != nil {
		hint := &PublicAddressHint{Line1Hint: maskLine1(a.Line1), Area: a.Area}
		if !a.IsBangladeshi() { // an international address: its city, region and country (BUG-0490)
			hint.City, hint.Region, hint.Country, hint.District = a.City, a.Region, a.Country, a.District
			p.Address = hint
			return p
		}
		if d, ok := LookupDistrict(a.District); ok {
			hint.District, hint.Division = d.Name, DivisionName(d.Division)
		} else {
			hint.District = a.District
		}
		p.Address = hint
	}
	return p
}

// savedDetails is what the link's contact (or the draft order) already has on file. Errors degrade to "nothing known".
func (s *service) savedDetails(ctx context.Context, l Link) saved {
	var sv saved
	if l.Kind == KindOrder && l.OrderID != nil {
		if orders, err := s.orders(); err == nil {
			if o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID); err == nil {
				sv.Name, sv.Phone, sv.DeliveryMethod = o.Customer.Name, o.Customer.Phone, o.DeliveryMethod
				if !o.ShippingAddress.IsZero() {
					a := o.ShippingAddress
					sv.Address = &a
				}
			}
		}
	}
	if l.ContactID != nil {
		if crm, ok := s.contacts(); ok {
			if c, err := crm.GetContact(ctx, l.TenantID, *l.ContactID); err == nil {
				if sv.Name == "" {
					sv.Name = c.Name
				}
				if sv.Phone == "" {
					sv.Phone = c.Phone
				}
				if sv.Address == nil && c.DefaultAddress != nil && !c.DefaultAddress.IsZero() {
					a := *c.DefaultAddress
					sv.Address = &a
				}
			}
		}
	}
	return sv
}

// fillOrderable fills lines, totals and delivery rules for a cart link or a draft-order link. A cart is priced live
// from the catalog; a draft order shows its own prices, line discounts, order discount and delivery charge, because
// confirming it keeps them (sales re-prices a draft from its stored lines when the address changes).
func (s *service) fillOrderable(ctx context.Context, l Link, cfg Settings, f addressForm, pol contracts.ShippingPolicy, out *PublicLink) error {
	rule := lineRuleFor(l, cfg)
	base, draft, orderErr, err := s.baseLines(ctx, l)
	if err != nil {
		return err
	}
	cat, err := s.catalog()
	if err != nil {
		return err
	}
	var draftLines []PublicOrderLine
	if draft != nil {
		draftLines = orderLines(*draft)
	}
	now := s.now()
	orderable := orderErr == nil
	var items int64
	var count int64
	cur := ""
	mixed := false // a line priced in another currency than the first: never summed (money.Amount rule)
	for i, cl := range base {
		pl := PublicLine{ProductID: cl.ProductID, Variant: cl.Variant, Qty: cl.Qty, MaxQty: lineMax(cl, rule), Editable: rule.AllowEdit}
		if !rule.AllowEdit {
			pl.MaxQty = cl.Qty
		}
		p, err := cat.GetProduct(ctx, l.TenantID, cl.ProductID)
		if err != nil {
			if !apperr.IsNotFound(err) {
				return err
			}
			pl.Unavailable, orderable = "product_removed", false
			pl.Name = "Unavailable item"
			out.Lines = append(out.Lines, pl)
			continue
		}
		q, err := cat.QuotePrice(ctx, l.TenantID, cl.ProductID, now)
		if err != nil {
			if !apperr.IsNotFound(err) {
				return err
			}
			pl.Unavailable, orderable = "product_removed", false
			out.Lines = append(out.Lines, pl)
			continue
		}
		pl.SKU, pl.Name, pl.NameBN, pl.Unit, pl.Attributes = p.SKU, p.Name, p.NameBN, p.Unit, p.Attributes
		if len(p.Images) > 0 {
			pl.ImageURL = p.Images[0]
		}
		pl.Currency = q.Price.Currency
		pl.UnitPriceMinor, pl.ListPriceMinor = q.Price.Minor, q.ListPrice.Minor
		if pl.ListPriceMinor == 0 {
			pl.ListPriceMinor = q.Price.Minor
		}
		pl.PriceRule, pl.PriceDetail, pl.EventName, pl.ValidUntil, pl.PreOrder = q.Rule, q.Detail, q.EventName, q.ValidUntil, q.PreOrder
		if lt, err := q.Price.MulQty(cl.Qty); err == nil {
			pl.LineTotalMinor = lt.Minor
		}
		if draft != nil && i < len(draftLines) { // the price the customer confirms is the draft's
			pl.Currency, pl.UnitPriceMinor, pl.LineTotalMinor = draft.Currency, draftLines[i].UnitPriceMinor, draftLines[i].LineTotalMinor
			if pl.ListPriceMinor < pl.UnitPriceMinor {
				pl.ListPriceMinor = pl.UnitPriceMinor
			}
			pl.PriceRule, pl.PriceDetail, pl.EventName, pl.ValidUntil = "", "", "", nil
		}
		if pl.Currency == "" {
			pl.Currency = money.DefaultCurrency
		}
		if cur == "" {
			cur = pl.Currency
		}
		sameCurrency := pl.Currency == cur
		if !sameCurrency {
			mixed, orderable = true, false
		}
		pl.Available = p.Active && (q.Available || q.PreOrder)
		if p.VariantCount > 0 {
			pl.VariantRequired, pl.Available = true, false
			pl.Variants = s.variantsOf(ctx, cat, l.TenantID, p, now)
			pl.Unavailable = "variant_required"
			// the line price is the template's; the real price is that of the variant the customer picks
		} else if !pl.Available {
			pl.Unavailable = "unavailable"
		}
		if !pl.Available && !pl.VariantRequired {
			orderable = false
		}
		if pl.VariantRequired {
			orderable = false // totals need a concrete variant; the page re-quotes after the pick
		}
		if sameCurrency {
			items += pl.LineTotalMinor
		}
		count += cl.Qty.Whole()
		out.Lines = append(out.Lines, pl)
	}
	if cur == "" {
		cur = money.DefaultCurrency
	}
	out.Totals = &PublicTotals{Currency: cur, ItemCount: count, ItemsMinor: items}
	if draft != nil {
		out.Totals.DiscountMinor = draft.Totals.Discount.Minor
	}
	if f.International {
		// the merchant's shipping, not the Dhaka zones (BUG-0490), even before the cart can be priced (a variant still to
		// pick): the page offers pickup from it and the quote, not this page, prices the cart once it can
		out.Shipping = policyShipping(pol, draft, items-out.Totals.DiscountMinor)
	}
	if orderErr != nil {
		out.QuoteErr = orderErr
		return nil
	}
	if mixed {
		out.QuoteErr = &PublicProblem{Code: "currency_mismatch", Message: "the items on this link are priced in different currencies; ask the seller for a new link"}
		return nil
	}
	if !orderable {
		return nil
	}
	orders, err := s.orders()
	if err != nil {
		out.QuoteErr = &PublicProblem{Code: "orders_unavailable", Message: "prices are not available right now"}
		return nil
	}
	if f.International { // what this cart costs to ship, as sales prices it
		if err := s.shippingFor(ctx, orders, l, cfg, base, draft, out.Shipping); err != nil {
			out.QuoteErr = problemOf(err)
		}
		return nil
	}
	if draft != nil {
		inside, errIn := s.draftDelivery(ctx, orders, l, *draft, insideSampleDistrict)
		outside, errOut := s.draftDelivery(ctx, orders, l, *draft, outsideSampleDistrict)
		if errIn != nil || errOut != nil {
			e := errIn
			if e == nil {
				e = errOut
			}
			out.QuoteErr = problemOf(e)
			return nil
		}
		out.Delivery = &PublicDelivery{Currency: draft.Currency, InsideDhakaMinor: inside, OutsideDhakaMinor: outside}
		return nil
	}
	in, opts := quoteInput(l, pickedFromBase(base), "", cfg.defaultMethod(), "")
	inside, errIn := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, insideSampleDistrict)
	outside, errOut := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, outsideSampleDistrict)
	if errIn != nil || errOut != nil {
		e := errIn
		if e == nil {
			e = errOut
		}
		out.QuoteErr = problemOf(e)
		return nil
	}
	out.Delivery = &PublicDelivery{Currency: inside.Currency, InsideDhakaMinor: inside.Totals.Delivery.Minor, OutsideDhakaMinor: outside.Totals.Delivery.Minor}
	return nil
}

// policyShipping is the merchant's shipping on an international page from its policy alone (no quote): the flat rate (0
// once itemsAfterDiscount reaches the free-over threshold) and pickup when the shop offers it. A draft order shows its
// own charge and keeps the method staff chose. It is on the page whether or not the cart can be priced yet, so a cart
// with a variant still to pick is offered pickup too (BUG-0490).
func policyShipping(pol contracts.ShippingPolicy, draft *contracts.OrderSnapshot, itemsAfterDiscount int64) *PublicShipping {
	sh := &PublicShipping{Currency: pol.Currency, ShipMinor: pol.FlatRate.Minor, FreeOverMinor: pol.FreeOver.Minor, Pickup: pol.Pickup,
		PickupInstructions: pol.PickupInstructions}
	if sh.FreeOverMinor > 0 && itemsAfterDiscount >= sh.FreeOverMinor {
		sh.ShipMinor = 0
	}
	if draft != nil {
		sh.Currency, sh.Method = draft.Currency, orDefault(draft.DeliveryMethod, contracts.DeliveryShip)
		sh.Pickup, sh.ShipMinor = sh.Method == contracts.DeliveryPickup, 0
		if !sh.Pickup {
			sh.ShipMinor = draft.Totals.Delivery.Minor
		}
	}
	return sh
}

// shippingFor prices what a cart that can be ordered costs to ship (sales' flat rate, 0 once free, a free-delivery
// voucher aside) into sh, the page's policyShipping; a draft order already shows its own charge.
func (s *service) shippingFor(ctx context.Context, orders contracts.Orders, l Link, cfg Settings, base []contracts.CartLine,
	draft *contracts.OrderSnapshot, sh *PublicShipping) error {
	if draft != nil {
		return nil
	}
	in, opts := quoteInput(l, pickedFromBase(base), "", cfg.defaultMethod(), "")
	in.DeliveryMethod = contracts.DeliveryShip
	q, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
	if err != nil {
		return err
	}
	sh.Currency, sh.ShipMinor = q.Currency, q.Totals.Delivery.Minor
	return nil
}

// draftDelivery is the delivery charge of a draft order shipped to district. contracts.Orders cannot re-quote an
// existing order, so the draft's lines are priced again for that district; but when the draft's own charge is not
// what sales computes for its current address (staff waived or set it, a free-delivery voucher), sales keeps that
// charge wherever the order goes, and so does the page.
func (s *service) draftDelivery(ctx context.Context, orders contracts.Orders, l Link, d contracts.OrderSnapshot, district string) (int64, error) {
	own := d.ShippingAddress.District
	if district == "" || strings.EqualFold(district, own) {
		return d.Totals.Delivery.Minor, nil
	}
	in, opts := quoteInput(l, pickedFromBase(linesOfOrder(d)), "", d.PaymentMethod, "")
	if own != "" {
		cur, err := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, own)
		if err != nil {
			return 0, err
		}
		if cur.Totals.Delivery.Minor != d.Totals.Delivery.Minor {
			return d.Totals.Delivery.Minor, nil // a fixed charge: not the computed one
		}
	}
	there, err := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, district)
	if err != nil {
		return 0, err
	}
	return there.Totals.Delivery.Minor, nil
}

// draftTotals are a draft order's totals with the delivery charge for district ("" = its current address).
func (s *service) draftTotals(ctx context.Context, orders contracts.Orders, l Link, d contracts.OrderSnapshot, district string) (PublicOrderTotals, error) {
	t := s.totals(ctx, l.TenantID, d)
	delivery, err := s.draftDelivery(ctx, orders, l, d, district)
	if err != nil {
		return t, err
	}
	diff := delivery - t.DeliveryMinor
	t.DeliveryMinor, t.TotalMinor, t.DueMinor = delivery, t.TotalMinor+diff, max(t.DueMinor+diff, 0)
	return t, nil
}

func linesOfOrder(o contracts.OrderSnapshot) []contracts.CartLine {
	base := make([]contracts.CartLine, 0, len(o.Lines))
	for _, ln := range o.Lines {
		base = append(base, contracts.CartLine{ProductID: ln.ProductID, Qty: ln.Qty})
	}
	return base
}

func quoteWithDistrict(ctx context.Context, orders contracts.Orders, tenantID uuid.UUID, in contracts.CreateOrderInput,
	opts contracts.CreateOrderOptions, district string) (contracts.OrderSnapshot, error) {
	in.ShippingAddress = contracts.Address{District: district}
	return orders.QuoteOrder(ctx, tenantID, in, opts)
}

func problemOf(err error) *PublicProblem {
	if ae, ok := apperr.As(err); ok {
		return &PublicProblem{Code: ae.Code, Message: ae.Message}
	}
	return &PublicProblem{Code: "quote_unavailable", Message: "prices are not available right now"}
}

// variantsOf lists the sizes/colours of a template line (price and availability per variant, capped).
func (s *service) variantsOf(ctx context.Context, cat contracts.Catalog, tenantID uuid.UUID, p contracts.Product, at time.Time) []PublicVariant {
	vs, err := cat.ListVariants(ctx, tenantID, p.ID)
	if err != nil {
		return nil
	}
	out := make([]PublicVariant, 0, len(vs))
	for i, v := range vs {
		pv := PublicVariant{ProductID: v.ID, SKU: v.SKU, Name: v.Name, Attributes: v.Attributes, Available: v.Active}
		if i < maxVariantQuotes {
			if q, err := cat.QuotePrice(ctx, tenantID, v.ID, at); err == nil {
				pv.Available, pv.PreOrder = v.Active && (q.Available || q.PreOrder), q.PreOrder
			}
		}
		out = append(out, pv)
	}
	return out
}

// baseLines are the lines the link offers: its cart, or the lines of the draft order it confirms (then the draft
// is returned too: its prices are the ones that count). For an order link the third return value is a page-level
// problem (order no longer a draft, order gone, no phone).
func (s *service) baseLines(ctx context.Context, l Link) ([]contracts.CartLine, *contracts.OrderSnapshot, *PublicProblem, error) {
	if l.Kind == KindCart {
		return l.Cart, nil, nil, nil
	}
	orders, err := s.orders()
	if err != nil {
		return nil, nil, nil, err
	}
	o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil, nil, &PublicProblem{Code: "order_not_found", Message: "this order no longer exists"}, nil
		}
		return nil, nil, nil, err
	}
	base := linesOfOrder(o)
	if o.Status != contracts.StatusDraft {
		return base, &o, &PublicProblem{Code: "order_not_draft", Message: "this order has already been confirmed"}, nil
	}
	if o.Customer.Phone == "" && s.pack(ctx, l.TenantID).UsesDistricts() {
		return base, &o, &PublicProblem{Code: errOrderPhoneMissing.Code, Message: errOrderPhoneMissing.Message}, nil
	}
	return base, &o, nil, nil
}

// errOrderPhoneMissing: a draft-order link can change the shipping address (Orders.UpdateShippingAddress) but
// not the customer (contracts.Orders has no customer update), and sales confirms no Bangladeshi order without a
// phone. So a Bangladeshi draft without a phone cannot be confirmed through its link; staff must add the phone first.
// Outside Bangladesh the phone is optional (BUG-0490): sales confirms such a draft without one.
var errOrderPhoneMissing = &apperr.Error{Kind: apperr.KindUnprocessable, Code: "order_phone_missing",
	Message: "this order has no phone number yet; the seller has to add it before it can be confirmed here"}

func pickedFromBase(base []contracts.CartLine) []pickedLine {
	out := make([]pickedLine, len(base))
	for i, b := range base {
		out[i] = pickedLine{Index: i, Base: b, ProductID: b.ProductID, Qty: b.Qty}
	}
	return out
}

// quoteInput builds the sales quote/create input for picked lines.
func quoteInput(l Link, picks []pickedLine, district, payment, voucher string) (contracts.CreateOrderInput, contracts.CreateOrderOptions) {
	lines := make([]contracts.OrderLineInput, len(picks))
	for i, p := range picks {
		lines[i] = contracts.OrderLineInput{ProductID: p.ProductID, Qty: p.Qty}
	}
	// the link's contact prices contact-bound vouchers (play wins) like the submit does; place() replaces it
	// with the contact crm resolves for the phone the customer typed
	in := contracts.CreateOrderInput{Channel: orderChannel(l), Lines: lines, PaymentMethod: payment, ContactID: l.ContactID,
		ShippingAddress: contracts.Address{District: district}, Source: orderSource(l)}
	return in, contracts.CreateOrderOptions{VoucherCode: voucher, CampaignID: l.Source.CampaignID}
}

func orderChannel(l Link) contracts.Channel {
	if l.Channel.Valid() {
		return l.Channel
	}
	return contracts.ChannelWeb
}

func orderSource(l Link) contracts.OrderSource {
	id := l.ID
	return contracts.OrderSource{ConversationID: l.Source.ConversationID, LiveSessionID: l.Source.LiveSessionID, CheckoutLinkID: &id,
		AdID: l.Source.AdID, PostID: l.Source.PostID}
}

// lineRuleFor is what the customer may change on a link's lines. Only a plain cart link is editable (and only
// when allow_qty_edit is on): a draft-order link confirms the order as staff typed it, and a link backed by a
// stock reservation (a live lock) sells exactly what the reservation holds, because sales adopts that
// reservation instead of reserving again (CreateOrderOptions.ReservationRef) and commits it as is at dispatch.
func lineRuleFor(l Link, cfg Settings) lineRule {
	return lineRule{AllowEdit: cfg.AllowQtyEdit && l.Kind == KindCart && l.ReservationRef == "", MaxQty: qty.Int(int64(cfg.MaxQtyPerLine))}
}
