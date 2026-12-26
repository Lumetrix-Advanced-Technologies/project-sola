package sales

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- pricing resolution ------------------------------------------------------------

// lineRequest is one requested line (HTTP or port).
type lineRequest struct {
	ProductID         uuid.UUID
	Qty               qty.Qty
	ExpectedUnitPrice *money.Amount // price the customer was shown; must equal the quote (no currency: the line's)
	DiscountMinor     int64
	WarehouseID       *uuid.UUID
	Note              string
}

type priceRequest struct {
	Currency         string
	Lines            []lineRequest
	ManualDiscount   int64
	DeliveryOverride *int64
	District         string
	Pickup           bool // merchant shipping: the customer collects the order (Order.pickup, createInput.pickup)
	VoucherCode      string
	ContactID        *uuid.UUID
	Paid             int64
	At               time.Time
	// Branch prices the lines at this branch (stock's branch prices and branch promotions, B7): pricingBranch of the
	// order. nil = the workspace's prices.
	Branch *uuid.UUID
}

// pricingBranch is the branch an order's lines are priced at (stock B7): its own branch for a counter sale (pos) or an
// order keyed in for a branch (manual); none for the online channels, which sell at the workspace's prices whichever
// branch ships the parcel.
func pricingBranch(ch contracts.Channel, branchID uuid.UUID) *uuid.UUID {
	switch ch {
	case contracts.ChannelPOS, contracts.ChannelManual:
		if branchID == uuid.Nil {
			return nil
		}
		id := branchID
		return &id
	}
	return nil
}

type priced struct {
	pricing
	VoucherCode   string
	FreeDelivery  bool
	GiftProductID *uuid.UUID
}

func (s *service) validateLineRequests(cfg Settings, lines []lineRequest) error {
	if len(lines) > cfg.MaxLinesPerOrder {
		return fieldErr("lines", "too_many", fmt.Sprintf("an order can have at most %d lines", cfg.MaxLinesPerOrder))
	}
	var fes []apperr.FieldError
	manual := false
	for i, l := range lines {
		f := fmt.Sprintf("lines[%d]", i)
		if l.ProductID == uuid.Nil {
			fes = append(fes, apperr.Field(f+".product_id", "required", "product_id is required"))
		}
		if l.Qty.Raw() <= 0 {
			fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
		} else if l.Qty > qty.Int(cfg.MaxLineQty) {
			fes = append(fes, apperr.Field(f+".qty", "out_of_range", fmt.Sprintf("quantity must be at most %d", cfg.MaxLineQty)))
		}
		if l.DiscountMinor < 0 {
			fes = append(fes, apperr.Field(f+".discount_minor", "out_of_range", "discount must not be negative"))
		}
		if l.DiscountMinor > 0 {
			manual = true
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid order lines", fes...)
	}
	if manual && !cfg.AllowManualDiscounts {
		return apperr.Unprocessable("manual_discounts_disabled", "manual discounts are disabled for this workspace")
	}
	return nil
}

// resolveLines quotes every line from the catalog (the client never dictates price).
func (s *service) resolveLines(ctx context.Context, tenantID uuid.UUID, cfg Settings, req priceRequest) ([]priceLineInput, string, error) {
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(req.Lines) == 0 {
		if cur == "" { // a draft without lines: the workspace's currency, so its AUD products can be added later (BUG-0490)
			var err error
			if cur, err = s.workspaceCurrency(ctx, tenantID); err != nil {
				return nil, "", err
			}
		}
		return nil, cur, nil
	}
	cat, err := s.catalog()
	if err != nil {
		return nil, "", err
	}
	coster, _ := cat.(unitCoster)
	at := req.At
	if at.IsZero() {
		at = s.now()
	}
	out := make([]priceLineInput, 0, len(req.Lines))
	for i, l := range req.Lines {
		f := fmt.Sprintf("lines[%d]", i)
		p, err := cat.GetProduct(ctx, tenantID, l.ProductID)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil, "", apperr.Invalid("unknown product", apperr.Field(f+".product_id", "not_found", "product not found"))
			}
			return nil, "", err
		}
		q, err := contracts.QuoteAt(ctx, cat, tenantID, l.ProductID, req.Branch, at)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil, "", apperr.Invalid("unknown product", apperr.Field(f+".product_id", "not_found", "product not found"))
			}
			return nil, "", err
		}
		if p.VariantCount > 0 { // a template: the customer must pick a size/colour variant
			return nil, "", contracts.ErrVariantRequired.WithMessage("%s (%s) comes in variants; order a specific variant", p.Name, p.SKU).
				WithMeta("product_id", p.ID).WithMeta("line", i)
		}
		if !p.Active || (!q.Available && !q.PreOrder) {
			return nil, "", apperr.Unprocessable("product_unavailable",
				fmt.Sprintf("%s (%s) is not available for sale right now", p.Name, p.SKU)).
				WithMeta("product_id", p.ID).WithMeta("line", i)
		}
		if p.Unit == "pcs" && !l.Qty.IsWhole() {
			return nil, "", apperr.Invalid("invalid quantity", apperr.Field(f+".qty", "not_whole", "this product is sold in whole pieces"))
		}
		pc := strings.ToUpper(q.Price.Currency)
		if pc == "" {
			pc = money.DefaultCurrency
		}
		if cur == "" {
			cur = pc
		}
		if pc != cur {
			return nil, "", apperr.Unprocessable("currency_mismatch",
				fmt.Sprintf("%s is priced in %s but the order is in %s", p.SKU, pc, cur))
		}
		if l.ExpectedUnitPrice != nil && !shownIn(*l.ExpectedUnitPrice, pc).Equal(money.New(q.Price.Minor, pc)) {
			return nil, "", apperr.Unprocessable("price_changed",
				fmt.Sprintf("the price of %s is now %s", p.SKU, money.New(q.Price.Minor, pc).Format())).
				WithMeta("product_id", p.ID).WithMeta("unit_price_minor", q.Price.Minor).WithMeta("line", i)
		}
		rate := p.TaxRateBP
		if rate <= 0 {
			rate = cfg.DefaultTaxBPS
		}
		if cfg.tax.Forbidden { // UNCONFIGURED country, or a declared status that charges no tax (tax.go)
			rate = 0
		}
		if err := cfg.tax.checkRate(rate, p.SKU, f+".product_id"); err != nil { // country lock (tax.go)
			return nil, "", apperr.From(err).WithMeta("product_id", p.ID).WithMeta("line", i)
		}
		pl := priceLineInput{ProductID: p.ID, ParentID: p.ParentID, SKU: p.SKU, Name: p.Name, Attributes: p.Attributes, Qty: l.Qty,
			UnitPrice: q.Price.Minor, Discount: l.DiscountMinor, TaxRateBP: rate, PriceRule: q.Rule,
			PreOrder: q.PreOrder, Tracked: p.Tracked, WarehouseID: l.WarehouseID, Note: cleanText(l.Note, 500)}
		if pl.PreOrder && pl.PriceRule == "" {
			pl.PriceRule = contracts.RulePreOrder
		}
		if coster != nil {
			if c, err := coster.UnitCost(ctx, tenantID, p.ID); err == nil && c.Minor >= 0 {
				v := c.Minor
				pl.UnitCost = &v
			}
		}
		out = append(out, pl)
	}
	return out, cur, nil
}

// shownIn is the price a customer was shown, in the line's currency cur when the request named none (BUG-0490: read
// as taka, every shown price of an AUD product was refused as price_changed).
func shownIn(shown money.Amount, cur string) money.Amount {
	if strings.TrimSpace(shown.Currency) == "" {
		shown.Currency = cur
	}
	return shown
}

// workspaceCurrency is the currency of an order that names none and has no line to take one from (a draft without
// lines, a marketplace order sent without a currency): the workspace's operating currency (its country pack, read
// through contracts.Workspace), never an assumed BDT (BUG-0490: an Australian draft was stored in BDT and then refused
// its AUD products as currency_mismatch). BDT only where no module provides the port; when the profile cannot be
// read the request fails (503 workspace_unavailable) instead of storing the order in a guessed currency.
func (s *service) workspaceCurrency(ctx context.Context, tenantID uuid.UUID) (string, error) {
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return money.DefaultCurrency, nil
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		return "", apperr.Unavailable("workspace_unavailable", "the workspace's currency could not be read; try again").Wrap(err)
	}
	if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); len(cur) == 3 && strings.Trim(cur, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		return cur, nil
	}
	return money.DefaultCurrency, nil
}

// price resolves catalog quotes and the voucher, then runs the pure pricing.
func (s *service) price(ctx context.Context, tenantID uuid.UUID, cfg Settings, req priceRequest) (priced, error) {
	return s.priceWith(ctx, tenantID, cfg, req, nil)
}

// priceWith is price with an already-validated (e.g. redeemed) voucher.
func (s *service) priceWith(ctx context.Context, tenantID uuid.UUID, cfg Settings, req priceRequest, stored *storedVoucher) (priced, error) {
	if err := s.validateLineRequests(cfg, req.Lines); err != nil {
		return priced{}, err
	}
	if req.ManualDiscount > 0 && !cfg.AllowManualDiscounts {
		return priced{}, apperr.Unprocessable("manual_discounts_disabled", "manual discounts are disabled for this workspace")
	}
	lines, cur, err := s.resolveLines(ctx, tenantID, cfg, req)
	if err != nil {
		return priced{}, err
	}
	return s.priceResolved(ctx, tenantID, cfg, lines, cur, req, stored)
}

// storedVoucher carries an already-validated voucher when re-pricing stored lines.
type storedVoucher struct {
	Code         string
	Discount     int64
	FreeDelivery bool
	Gift         *uuid.UUID
}

func (s *service) priceResolved(ctx context.Context, tenantID uuid.UUID, cfg Settings, lines []priceLineInput, cur string,
	req priceRequest, stored *storedVoucher) (priced, error) {
	if err := cfg.delivery.unread; err != nil { // never the Dhaka zones on a workspace whose model is unknown (BUG-0490)
		return priced{}, err
	}
	in := pricingInput{Currency: cur, Lines: lines, ManualDiscount: req.ManualDiscount, DeliveryOverride: req.DeliveryOverride,
		District: req.District, Pickup: req.Pickup, Paid: req.Paid, Settings: cfg.pricing()}
	out := priced{}
	code := strings.TrimSpace(req.VoucherCode)
	switch {
	case stored != nil && stored.Code != "" && strings.EqualFold(stored.Code, code):
		in.VoucherDiscount, in.FreeDelivery = stored.Discount, stored.FreeDelivery
		if in.VoucherDiscount > 0 { // lines may have shrunk since the voucher was priced: cap it
			pre := in
			pre.VoucherDiscount, pre.DeliveryOverride = 0, nil
			p0, err := computePricing(pre)
			if err != nil {
				return priced{}, err
			}
			in.VoucherDiscount = min(in.VoucherDiscount, max(p0.ItemsTotal-in.ManualDiscount, 0))
		}
		out.VoucherCode, out.FreeDelivery, out.GiftProductID = stored.Code, stored.FreeDelivery, stored.Gift
		if stored.Gift != nil { // storedLineInputs dropped the gift line; the voucher re-adds it
			gift, err := s.giftLine(ctx, tenantID, *stored.Gift)
			if err != nil {
				return priced{}, err
			}
			in.Lines = append(in.Lines, gift)
		}
	case code != "":
		vs, err := s.vouchers(ctx, tenantID)
		if err != nil {
			return priced{}, err
		}
		pre, err := computePricing(in) // subtotal and delivery before the voucher
		if err != nil {
			return priced{}, err
		}
		vq, err := vs.Validate(ctx, tenantID, contracts.VoucherCheck{Code: code, ContactID: req.ContactID,
			Subtotal: money.New(pre.ItemsTotal-pre.Discount, pre.Currency), Delivery: money.New(pre.Delivery, pre.Currency)})
		if err != nil {
			return priced{}, voucherError(err)
		}
		if vq.Discount.Minor > 0 && vq.Discount.Currency != "" && !strings.EqualFold(vq.Discount.Currency, pre.Currency) {
			return priced{}, apperr.Unprocessable("currency_mismatch", "voucher currency differs from the order currency")
		}
		in.VoucherDiscount, in.FreeDelivery = vq.Discount.Minor, vq.FreeDelivery
		if in.VoucherDiscount+in.ManualDiscount > pre.ItemsTotal {
			in.VoucherDiscount = max(pre.ItemsTotal-in.ManualDiscount, 0)
		}
		out.VoucherCode, out.FreeDelivery, out.GiftProductID = code, vq.FreeDelivery, vq.GiftProductID
		if vq.GiftProductID != nil {
			gift, err := s.giftLine(ctx, tenantID, *vq.GiftProductID)
			if err != nil {
				return priced{}, err
			}
			in.Lines = append(in.Lines, gift)
		}
	}
	p, err := computePricing(in)
	if err != nil {
		return priced{}, err
	}
	out.pricing = p
	return out, nil
}

// giftLine is the zero-priced line a gift_product voucher adds.
func (s *service) giftLine(ctx context.Context, tenantID, productID uuid.UUID) (priceLineInput, error) {
	cat, err := s.catalog()
	if err != nil {
		return priceLineInput{}, err
	}
	p, err := cat.GetProduct(ctx, tenantID, productID)
	if err != nil {
		return priceLineInput{}, err
	}
	return priceLineInput{ProductID: p.ID, ParentID: p.ParentID, SKU: p.SKU, Name: p.Name, Attributes: p.Attributes, Qty: qty.Int(1),
		UnitPrice: 0, PriceRule: "voucher_gift", Tracked: p.Tracked, Note: "voucher gift"}, nil
}

// storedLineInputs turns saved lines back into pricing input (keeps the agreed unit prices).
func storedLineInputs(lines []Line, giftID *uuid.UUID) []priceLineInput {
	out := make([]priceLineInput, 0, len(lines))
	for _, l := range lines {
		if giftID != nil && l.PriceRule == "voucher_gift" && l.ProductID == *giftID {
			continue // re-added by the voucher
		}
		out = append(out, priceLineInput{ProductID: l.ProductID, ParentID: l.ParentProductID, SKU: l.SKU, Name: l.Name, Attributes: l.Attributes,
			Qty: l.Qty, UnitPrice: l.UnitPriceMinor, UnitCost: l.UnitCostMinor, Discount: l.DiscountMinor,
			TaxRateBP: l.TaxRateBP, TaxCode: l.TaxRuleCode, PriceRule: l.PriceRule, PreOrder: l.PreOrder, Tracked: l.Tracked,
			WarehouseID: l.WarehouseID, Note: l.Note})
	}
	return out
}

// pricesChanged reports whether re-quoted lines differ in unit price from the stored ones.
func pricesChanged(stored, requoted []priceLineInput) bool {
	if len(stored) != len(requoted) {
		return true
	}
	for i := range stored {
		if stored[i].ProductID != requoted[i].ProductID || stored[i].UnitPrice != requoted[i].UnitPrice {
			return true
		}
	}
	return false
}

// applyPricing writes the computed amounts and lines onto o.
func applyPricing(o *Order, p priced) {
	o.Currency = p.Currency
	o.VATInclusive = p.VATInclusive
	o.ItemsTotalMinor = p.ItemsTotal
	o.SubtotalMinor = p.Subtotal
	o.DiscountMinor = p.Discount
	o.ManualDiscountMinor = p.ManualDiscount
	o.VoucherDiscountMinor = p.VoucherDiscount
	o.DeliveryChargeMinor = p.Delivery
	o.TaxMinor = p.Tax
	o.TotalMinor = p.Total
	o.DeliveryZone = p.Zone
	o.VoucherCode = p.VoucherCode
	o.voucherFreeDelivery = p.FreeDelivery
	o.GiftProductID = p.GiftProductID
	lines := make([]Line, len(p.Lines))
	for i, l := range p.Lines {
		attrs := l.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		lines[i] = Line{ID: ids.New(), Position: i + 1, ProductID: l.ProductID, ParentProductID: l.ParentID, SKU: l.SKU, Name: l.Name, Attributes: attrs,
			Qty: l.Qty, Currency: p.Currency, UnitPriceMinor: l.UnitPrice, UnitCostMinor: l.UnitCost, DiscountMinor: l.Discount,
			OrderDiscountMinor: l.OrderDiscount, TaxRateBP: l.TaxRateBP, TaxRuleCode: l.TaxCode, TaxMinor: l.Tax,
			AmountMinor: l.Amount, LineTotalMinor: l.LineTotal, PriceRule: l.PriceRule, PreOrder: l.PreOrder,
			Tracked: l.Tracked, WarehouseID: l.WarehouseID, Note: l.Note}
	}
	o.Lines = lines
	o.syncPreOrder() // the pre-order lines, and an oversold import still awaiting its stock (BUG-1014)
	o.finalize()
}
