package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

type service struct {
	d  *module.Deps
	st store

	created     *prometheus.CounterVec
	transitions *prometheus.CounterVec
	autoCancel  *prometheus.CounterVec

	// beforeAutoCancel is a test seam (export_test.go): it runs after an
	// automatic cancellation (stale sweep, advance-fee expiry) chose an order
	// and before it is cancelled, so tests can interleave a concurrent change.
	beforeAutoCancel func(orderID uuid.UUID)
}

func (s *service) hookBeforeAutoCancel(id uuid.UUID) {
	if s.beforeAutoCancel != nil {
		s.beforeAutoCancel(id)
	}
}

func newService(d *module.Deps) *service {
	return &service{
		d:           d,
		created:     d.Metrics.Counter(ModuleID, "orders_created_total", "Orders created by channel", "channel"),
		transitions: d.Metrics.Counter(ModuleID, "order_transitions_total", "Order status transitions by target status", "to", "forced"),
		autoCancel:  d.Metrics.Counter(ModuleID, "stale_orders_cancelled_total", "Orders cancelled by the stale-order sweep", "kind"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// --- ports (resolved lazily at call time) ----------------------------------------

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "the product catalog (owlERP Stock) is not available")
	}
	return c, nil
}

func (s *service) inventory() (contracts.Inventory, error) {
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("inventory_unavailable", "stock reservations (owlERP Stock) are not available")
	}
	return inv, nil
}

// branches is optional: without stock's port every order belongs to the workspace's default branch
// (contracts.DefaultBranchID) and an explicit branch_id is taken as given.
func (s *service) branches() (contracts.Branches, bool) {
	b, err := ports.Get[contracts.Branches](s.d.Ports)
	return b, err == nil
}

// resolveBranch returns the branch an order is written under: the explicit one (400 unknown, 422 archived) or the
// workspace's default branch (public beta, track B1).
func (s *service) resolveBranch(ctx context.Context, tenantID uuid.UUID, id *uuid.UUID) (contracts.Branch, error) {
	br, ok := s.branches()
	if !ok {
		if id != nil {
			return contracts.Branch{ID: *id}, nil
		}
		return contracts.Branch{ID: contracts.DefaultBranchID(tenantID), IsDefault: true}, nil
	}
	if id == nil {
		return br.DefaultBranch(ctx, tenantID)
	}
	b, err := br.GetBranch(ctx, tenantID, *id)
	if err != nil {
		if apperr.IsNotFound(err) {
			return b, fieldErr("branch_id", "not_found", "branch not found")
		}
		return b, err
	}
	if b.ArchivedAt != nil {
		return b, contracts.ErrBranchArchived.WithMeta("field", "branch_id")
	}
	return b, nil
}

// shipFromBranch points lines that name no warehouse at the branch's default warehouse. Only for a branch other than
// the default one: default-branch orders keep stock's own fallback (the default warehouse first, then any
// warehouse that can serve the line, then a split), which is what single-outlet workspaces have always had.
func shipFromBranch(lines []lineRequest, b contracts.Branch) {
	if b.IsDefault || b.DefaultWarehouseID == nil {
		return
	}
	for i := range lines {
		if lines[i].WarehouseID == nil {
			wid := *b.DefaultWarehouseID
			lines[i].WarehouseID = &wid
		}
	}
}

// contacts is optional: without crm, orders keep their customer snapshot only.
func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

// vouchers is optional (owletly play is not a sales dependency).
func (s *service) vouchers(ctx context.Context, tenantID uuid.UUID) (contracts.Vouchers, error) {
	if !s.d.Flags.Enabled(ctx, tenantID, FlagVouchers) {
		return nil, errVouchersOff.WithMessage("vouchers are switched off for this workspace (flag %s)", FlagVouchers)
	}
	v, err := ports.Get[contracts.Vouchers](s.d.Ports)
	if err != nil {
		return nil, errVouchersOff.WithMessage("voucher codes need owlKEEPER Play, which is not installed")
	}
	return v, nil
}

// unitCoster is an optional extension of contracts.Catalog: when the stock
// module's catalog implements it, sales snapshots unit cost on each line at
// confirmation (pulse / margin reporting). Reported as a platform request.
type unitCoster interface {
	UnitCost(ctx context.Context, tenantID, productID uuid.UUID) (money.Amount, error)
}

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

// --- create ---------------------------------------------------------------------------

// createInput is the unified create request (HTTP and port).
type createInput struct {
	IdempotencyKey   string
	Channel          contracts.Channel
	ContactID        *uuid.UUID
	Customer         contracts.Customer
	ShippingAddress  contracts.Address
	Lines            []lineRequest
	Currency         string
	DeliveryOverride *int64
	ManualDiscount   int64
	PaymentMethod    string
	PrepaidMinor     int64
	Notes            string
	Source           Source
	VoucherCode      string
	ReservationRef   string
	Submit           bool
	// DeliveryMethod is "" / ship or pickup (merchant shipping with pickup on, BUG-0490); normalize resolves it into
	// pickup.
	DeliveryMethod string
	pickup         bool
	// BranchID is the branch the order is taken for; nil = the workspace's default branch (beta B1).
	BranchID *uuid.UUID
	// AllowNegative: a counter sale (channel pos with Source.POSSaleID) reserved past the stock on hand (B3); normalize
	// clears it on every other order.
	AllowNegative bool
	// PricedAt: a counter sale (channel pos with Source.POSSaleID) priced at the instant the till sold it (B4: an
	// offline sale replayed later; pos bounds it by the sale's session); normalize clears it on every other order.
	PricedAt *time.Time

	seed *seedMeta // demo data only
}

// counterPriceMaxAge is how far back a counter sale may be priced (CreateOrderInput.PricedAt): pos's
// max_offline_hours is at most 720 h, so this only catches a caller that does not bound it.
const counterPriceMaxAge = 30 * 24 * time.Hour

// pricedAt is the instant an order is priced at: now, or a counter sale's PricedAt when it is before now and not older
// than counterPriceMaxAge. create and quote price alike (a quote is the order as create would price it: pos compares a
// back-dated sale's price then and now through QuoteOrder, BUG-1343).
func (in createInput) pricedAt(now time.Time) time.Time {
	if in.PricedAt != nil && in.PricedAt.Before(now) && !in.PricedAt.Before(now.Add(-counterPriceMaxAge)) {
		return *in.PricedAt
	}
	return now
}

// normalize cleans and validates the input for the workspace (cfg: its delivery model decides how a phone is read, the
// country of an address that names none, and whether pickup exists).
func (in *createInput) normalize(cfg Settings) error {
	if err := cfg.delivery.unread; err != nil { // how to read the phone and the address is not known (BUG-0490)
		return err
	}
	if in.Channel == "" {
		in.Channel = contracts.ChannelManual
	}
	if !in.Channel.Valid() {
		return fieldErr("channel", "invalid", fmt.Sprintf("unknown channel %q", in.Channel))
	}
	if in.Channel == contracts.ChannelMarketplace { // only Orders.ImportOrder records channel orders (marketplace.go)
		return fieldErr("channel", "import_only", "marketplace orders are imported by Owletly connect")
	}
	in.Source.Marketplace = nil
	if in.Channel != contracts.ChannelPOS {
		in.Source.POSSaleID = nil
	}
	if in.Source.POSSaleID == nil {
		in.AllowNegative = false
		in.PricedAt = nil
	} else { // a counter sale (B3): handed over at the counter, never charged for delivery
		zero := int64(0)
		in.DeliveryOverride = &zero
	}
	in.Customer.Name = cleanText(in.Customer.Name, 200)
	in.Customer.Email = cleanText(in.Customer.Email, 200)
	in.ShippingAddress = normAddressFor(cfg, in.ShippingAddress)
	if p := strings.TrimSpace(in.Customer.Phone); p != "" {
		e164, err := normPhoneFor(cfg, in.ShippingAddress.Country, p, "customer.phone")
		if err != nil {
			return err
		}
		in.Customer.Phone = e164
	}
	pickup, err := pickupRequested(cfg, in.DeliveryMethod, "delivery_method")
	if err != nil {
		return err
	}
	in.pickup = pickup
	in.Notes = cleanText(in.Notes, 2000)
	in.IdempotencyKey = cleanText(in.IdempotencyKey, 200)
	in.ReservationRef = cleanText(in.ReservationRef, 200)
	in.VoucherCode = cleanText(in.VoucherCode, 64)
	if in.ManualDiscount < 0 {
		return fieldErr("discount_minor", "out_of_range", "discount must not be negative")
	}
	if in.PrepaidMinor < 0 {
		return fieldErr("prepaid_minor", "out_of_range", "prepaid amount must not be negative")
	}
	if in.DeliveryOverride != nil && *in.DeliveryOverride < 0 {
		return fieldErr("delivery_charge_override_minor", "out_of_range", "delivery charge must not be negative")
	}
	return nil
}

// resolveCustomer links/creates the crm contact and fills missing snapshot fields (a contact's default address naming no
// country is in the workspace's own, cfg; BUG-0490).
func (s *service) resolveCustomer(ctx context.Context, tenantID uuid.UUID, cfg Settings, in *createInput) error {
	crm, ok := s.contacts()
	if !ok {
		return nil
	}
	if in.ContactID != nil {
		c, err := crm.GetContact(ctx, tenantID, *in.ContactID)
		if err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Invalid("unknown contact", apperr.Field("contact_id", "not_found", "contact not found"))
			}
			return err
		}
		if in.Customer.Name == "" {
			in.Customer.Name = c.Name
		}
		if in.Customer.Phone == "" {
			in.Customer.Phone = c.Phone
		}
		if in.Customer.Email == "" {
			in.Customer.Email = c.Email
		}
		if in.ShippingAddress.IsZero() && c.DefaultAddress != nil {
			in.ShippingAddress = normAddressFor(cfg, *c.DefaultAddress)
		}
		return nil
	}
	if !strings.HasPrefix(in.Customer.Phone, "+880") {
		// no phone, or an international one (outside Bangladesh, BUG-0490): crm keys contacts by a Bangladeshi mobile
		// (contracts.NormalizePhone), so the order keeps the customer snapshot only
		return nil
	}
	var addr *contracts.Address
	if !in.ShippingAddress.IsZero() {
		a := in.ShippingAddress
		addr = &a
	}
	c, err := crm.UpsertByPhone(ctx, tenantID, contracts.UpsertContactInput{Phone: in.Customer.Phone, Name: in.Customer.Name,
		Email: in.Customer.Email, Address: addr, Source: in.Channel})
	if err != nil {
		s.d.Log.Warn("sales: contact upsert failed; order keeps the customer snapshot only", "err", err)
		return nil
	}
	in.ContactID = &c.ID
	if in.Customer.Name == "" {
		in.Customer.Name = c.Name
	}
	return nil
}

func (s *service) create(ctx context.Context, tenantID uuid.UUID, in createInput) (Order, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	if err := in.normalize(cfg); err != nil {
		return Order{}, err
	}
	if in.IdempotencyKey != "" {
		if o, ok, err := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err != nil || ok {
			return o, err
		}
	}
	// the branch first (B2): a refused order must change nothing, and resolveCustomer creates or updates a crm contact
	branch, err := s.resolveBranch(ctx, tenantID, in.BranchID)
	if err != nil {
		return Order{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branch.ID); err != nil { // an order is taken for one of the caller's branches
		return Order{}, err
	}
	if err := s.resolveCustomer(ctx, tenantID, cfg, &in); err != nil {
		return Order{}, err
	}
	shipFromBranch(in.Lines, branch)
	now := s.now()
	if in.seed != nil {
		now = in.seed.CreatedAt
	}
	// a counter sale priced as the till sold it: never ahead of now, never further back than counterPriceMaxAge (pos
	// bounds it tighter by its max_offline_hours; an older instant is priced now)
	pricedAt := in.pricedAt(now)
	p, err := s.price(ctx, tenantID, cfg, priceRequest{Currency: in.Currency, Lines: in.Lines, ManualDiscount: in.ManualDiscount,
		DeliveryOverride: in.DeliveryOverride, District: in.ShippingAddress.District, Pickup: in.pickup, VoucherCode: in.VoucherCode,
		ContactID: in.ContactID, Paid: in.PrepaidMinor, At: pricedAt, Branch: pricingBranch(in.Channel, branch.ID)})
	if err != nil {
		return Order{}, err
	}
	if in.PrepaidMinor > p.Total && p.Total > 0 {
		return Order{}, fieldErr("prepaid_minor", "exceeds_total", "prepaid amount exceeds the order total")
	}
	o := Order{ID: ids.New(), Status: contracts.StatusDraft, Channel: in.Channel, BranchID: branch.ID, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, PaymentProvider: normPaymentProvider(in.PaymentMethod), Notes: in.Notes,
		Source: in.Source, ReservationStatus: ResNone, DeliveryChargeOverrideMinor: in.DeliveryOverride,
		CreatedAt: now, UpdatedAt: now, Version: 1, idempotencyKey: in.IdempotencyKey}
	if in.seed != nil {
		o.ID, o.Seeded = in.seed.ID, true
	}
	applyPricing(&o, p)
	o.PaidMinor, o.AdvancePaidMinor = in.PrepaidMinor, in.PrepaidMinor
	o.PaymentMethod = derivePaymentMethod(in.PaymentMethod, o.PaidMinor, o.TotalMinor)
	if in.ReservationRef != "" {
		o.ReservationRef, o.ReservationStatus = in.ReservationRef, ResAdopted
	}
	o.allowNegative = in.AllowNegative
	// a first-party order is consented when the workspace is opted in as it is taken (beta D5; asked before the
	// transaction: closer reads its flag and the owner's consent row in closer.training_consents)
	if contracts.OrderProvenance(o.Channel, o.Source.contract()) == contracts.ProvenanceOwletly {
		o.trainingOptIn = s.trainingOptIn(ctx, tenantID)
	}
	o.finalize()

	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if in.IdempotencyKey != "" { // re-check inside the tx (a concurrent create may have won)
			if _, taken, err := s.st.getOrderByIdempotencyKey(tctx, tx, in.IdempotencyKey); err != nil || taken {
				if err == nil {
					err = errIdempotencyTaken
				}
				return err
			}
		}
		year := clock.InDhaka(now).Year()
		n, err := s.st.allocNumber(tctx, tx, tenantID, seriesName(cfg.OrderPrefix, year), now)
		if err != nil {
			return err
		}
		o.Number = formatNumber(seriesName(cfg.OrderPrefix, year), n, cfg.NumberDigits)
		if err := s.st.insertOrder(tctx, tx, tenantID, &o); err != nil {
			return err
		}
		if err := s.st.replaceLines(tctx, tx, tenantID, o.ID, o.Lines, now); err != nil {
			return err
		}
		if in.PrepaidMinor > 0 {
			if _, err := s.st.insertPayment(tctx, tx, tenantID, paymentRow{OrderID: o.ID, Kind: "prepaid",
				DedupeKey: "prepaid:" + o.ID.String(), Method: o.PaymentProvider, AmountMinor: in.PrepaidMinor,
				Currency: o.Currency, ReceivedAt: now}, now); err != nil {
				return err
			}
		}
		actor := audit.ActorFrom(ctx)
		h := StatusChange{ID: ids.New(), ToStatus: contracts.StatusDraft, Reason: "created", ActorType: actor.Type,
			ActorID: actor.ID, ActorName: actor.Name, At: now}
		if err := s.st.insertHistory(tctx, tx, tenantID, o.ID, h); err != nil {
			return err
		}
		o.History = []StatusChange{h}
		if in.seed == nil || in.seed.EmitEvents {
			if err := s.publishOrderEvent(tctx, tx, tenantID, EventOrderCreated, &o, nil, "created", actor, now, nil); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.created", Resource: "sales.order",
			ResourceID: o.ID.String(), After: auditOrder(o), At: now}); err != nil {
			return err
		}
		if err := s.scheduleSweep(tctx, tx, tenantID); err != nil {
			return err
		}
		if in.Submit {
			return s.confirmTx(tctx, tx, tenantID, cfg, &o, "submitted", actor, confirmJustPriced, nil)
		}
		return nil
	})
	if errors.Is(err, errIdempotencyTaken) {
		if existing, ok, err2 := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err2 == nil && ok {
			return existing, nil
		}
		return Order{}, apperr.Conflict("idempotency_conflict", "an order with this idempotency key is being created")
	}
	if err != nil {
		return Order{}, err
	}
	s.created.WithLabelValues(string(o.Channel)).Inc()
	return o, nil
}

func (s *service) byIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (Order, bool, error) {
	var o Order
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, ok, err = s.st.getOrderByIdempotencyKey(ctx, tx, key)
		if err != nil || !ok {
			return err
		}
		return s.loadDetails(ctx, tx, &o, true)
	})
	return o, ok, err
}

// quote prices an order without saving anything.
func (s *service) quote(ctx context.Context, tenantID uuid.UUID, in createInput) (Order, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	if err := in.normalize(cfg); err != nil {
		return Order{}, err
	}
	now := s.now()
	// the branch the order would be taken for, refused as create refuses it (B2; review fix of B7: a CTG manager's quote
	// without branch_id was priced at MAIN, showing MAIN's branch prices and promotions); a counter or branch order is
	// priced there, as create prices it (B7)
	branch, err := s.resolveBranch(ctx, tenantID, in.BranchID)
	if err != nil {
		return Order{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branch.ID); err != nil {
		return Order{}, err
	}
	at := pricingBranch(in.Channel, branch.ID)
	p, err := s.price(ctx, tenantID, cfg, priceRequest{Currency: in.Currency, Lines: in.Lines, ManualDiscount: in.ManualDiscount,
		DeliveryOverride: in.DeliveryOverride, District: in.ShippingAddress.District, Pickup: in.pickup, VoucherCode: in.VoucherCode,
		ContactID: in.ContactID, Paid: in.PrepaidMinor, At: in.pricedAt(now), Branch: at})
	if err != nil {
		return Order{}, err
	}
	o := Order{Status: contracts.StatusDraft, Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, Source: in.Source, ReservationStatus: ResNone,
		DeliveryChargeOverrideMinor: in.DeliveryOverride, CreatedAt: now, UpdatedAt: now}
	applyPricing(&o, p)
	o.PaidMinor = in.PrepaidMinor
	o.PaymentMethod = derivePaymentMethod(in.PaymentMethod, o.PaidMinor, o.TotalMinor)
	o.finalize()
	return o, nil
}

// --- reads ------------------------------------------------------------------------------

func (s *service) loadDetails(ctx context.Context, tx pgx.Tx, o *Order, history bool) error {
	lines, err := s.st.linesOf(ctx, tx, []uuid.UUID{o.ID})
	if err != nil {
		return err
	}
	o.Lines = lines[o.ID]
	if history {
		if o.History, err = s.st.historyOf(ctx, tx, o.ID); err != nil {
			return err
		}
	}
	o.finalize()
	return nil
}

func (s *service) get(ctx context.Context, tenantID, id uuid.UUID) (Order, error) {
	var o Order
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if o, err = s.st.getOrder(ctx, tx, id, false); err != nil {
			return err
		}
		return s.loadDetails(ctx, tx, &o, true)
	})
	return o, err
}

func (s *service) getByNumber(ctx context.Context, tenantID uuid.UUID, number string) (Order, error) {
	var o Order
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if o, err = s.st.getOrderByNumber(ctx, tx, number); err != nil {
			return err
		}
		return s.loadDetails(ctx, tx, &o, false)
	})
	return o, err
}

func (s *service) list(ctx context.Context, tenantID uuid.UUID, f orderFilter) ([]Order, error) {
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil { // B2: the caller's branches
		return nil, err
	}
	if q := strings.TrimSpace(f.Q); q != "" && f.QPhone == "" && strings.ContainsAny(q, "0123456789") {
		// a phone typed as the workspace reads it (outside Bangladesh: E.164 in its own country, BUG-0490); Bangladesh, and
		// a workspace whose model cannot be read, search as before (the store reads q as a Bangladeshi mobile)
		if cfg, err := s.settings(ctx, tenantID); err == nil && cfg.delivery.unread == nil && cfg.delivery.international() {
			if p, err := normPhoneFor(cfg, "", q, "q"); err == nil {
				f.QPhone = p
			}
		}
	}
	var out []Order
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listOrders(ctx, tx, f); err != nil {
			return err
		}
		oids := make([]uuid.UUID, len(out))
		for i := range out {
			oids[i] = out[i].ID
		}
		lines, err := s.st.linesOf(ctx, tx, oids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Lines = lines[out[i].ID]
			out[i].finalize()
		}
		return nil
	})
	return out, err
}

// --- edits ------------------------------------------------------------------------------

// orderPatch is a partial update of a not-yet-dispatched order.
type orderPatch struct {
	Customer           *contracts.Customer
	ShippingAddress    *contracts.Address
	Notes              *string
	DiscountMinor      *int64
	DeliveryOverride   *int64
	ClearDeliveryOverr bool
	VoucherCode        *string // draft only; "" removes
	PaymentMethod      *string // draft only
	Channel            *contracts.Channel
	DeliveryMethod     *string // ship | pickup (merchant shipping with pickup on; pre-dispatch)
	ExpectedVersion    *int
	Reason             string // why (amended event reason / audit), e.g. "address corrected on the voice call"
	reprice            bool   // recalculate action: re-quote catalog prices (drafts), re-apply settings (all)
}

// mutate runs fn on a locked, fully loaded order and persists it. fn returns
// the "changed" kinds (for sales.order.amended) and whether anything changed.
func (s *service) mutate(ctx context.Context, tenantID, id uuid.UUID, expected *int, reason string,
	fn func(tctx context.Context, tx pgx.Tx, cfg Settings, o *Order) ([]string, error)) (Order, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	var o Order
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if o, err = s.st.getOrder(tctx, tx, id, true); err != nil {
			return err
		}
		if expected != nil && *expected != o.Version {
			return errVersionConflict.WithMeta("current_version", o.Version)
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		before := o.TotalMinor
		changed, err := fn(tctx, tx, cfg, &o)
		if err != nil {
			return err
		}
		if len(changed) == 0 {
			return s.loadDetails(tctx, tx, &o, true)
		}
		now := s.now()
		o.UpdatedAt = now
		// after fn: a re-reservation it made (or failed to make) counts, not only the re-price (BUG-1014)
		o.syncPreOrder()
		o.finalize()
		if err := s.st.updateOrder(tctx, tx, &o); err != nil {
			return err
		}
		if err := s.st.replaceLines(tctx, tx, tenantID, o.ID, o.Lines, now); err != nil {
			return err
		}
		actor := audit.ActorFrom(ctx)
		why := orDefault(cleanText(reason, 500), strings.Join(changed, ","))
		if o.Status != contracts.StatusDraft {
			extra := &eventExtras{Changed: changed, TotalBeforeMinor: &before, TotalAfterMinor: &o.TotalMinor}
			if err := s.publishOrderEvent(tctx, tx, tenantID, EventOrderAmended, &o, nil, why, actor, now, extra); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.amended", Resource: "sales.order",
			ResourceID: o.ID.String(), Before: map[string]any{"total_minor": before},
			After: map[string]any{"changed": changed, "reason": why, "total_minor": o.TotalMinor, "version": o.Version}, At: now}); err != nil {
			return err
		}
		return s.loadDetails(tctx, tx, &o, true)
	})
	return o, err
}

// repriceStored re-runs pricing on the order's saved lines with the current settings.
func (s *service) repriceStored(ctx context.Context, tenantID uuid.UUID, cfg Settings, o *Order, voucherCode string) error {
	sv := &storedVoucher{Code: o.VoucherCode, Discount: o.VoucherDiscountMinor, FreeDelivery: o.voucherFreeDelivery, Gift: o.GiftProductID}
	lines := storedLineInputs(o.Lines, o.GiftProductID) // the voucher re-adds its gift line
	if !strings.EqualFold(voucherCode, o.VoucherCode) {
		sv = nil // a new code is validated afresh
	}
	p, err := s.priceResolved(ctx, tenantID, cfg, lines, o.Currency, priceRequest{ManualDiscount: o.ManualDiscountMinor,
		DeliveryOverride: o.DeliveryChargeOverrideMinor, District: o.ShippingAddress.District, Pickup: o.pickup(), VoucherCode: voucherCode,
		ContactID: o.ContactID, Paid: o.PaidMinor}, sv)
	if err != nil {
		return err
	}
	applyPricing(o, p)
	return nil
}

func (s *service) update(ctx context.Context, tenantID, id uuid.UUID, p orderPatch) (Order, error) {
	return s.mutate(ctx, tenantID, id, p.ExpectedVersion, p.Reason, func(tctx context.Context, tx pgx.Tx, cfg Settings, o *Order) ([]string, error) {
		if !o.Status.PreDispatch() {
			return nil, errNotEditable
		}
		draft := o.Status == contracts.StatusDraft
		var changed []string
		reprice := p.reprice
		if err := cfg.delivery.unread; err != nil && (p.Customer != nil || p.ShippingAddress != nil || p.DeliveryMethod != nil) {
			return nil, err // the phone, the address and the delivery are read by the workspace's model (BUG-0490)
		}
		if p.Customer != nil {
			c := *p.Customer
			c.Name, c.Email = cleanText(c.Name, 200), cleanText(c.Email, 200)
			if ph := strings.TrimSpace(c.Phone); ph != "" {
				addrCountry := o.ShippingAddress.Country
				if p.ShippingAddress != nil && strings.TrimSpace(p.ShippingAddress.Country) != "" {
					addrCountry = p.ShippingAddress.Country
				}
				e164, err := normPhoneFor(cfg, addrCountry, ph, "customer.phone")
				if err != nil {
					return nil, err
				}
				c.Phone = e164
			}
			if !draft && c.Phone == "" && cfg.delivery.phoneRequired() {
				return nil, fieldErr("customer.phone", "required", "a confirmed order needs a phone number")
			}
			if c != o.Customer {
				o.Customer = c
				changed = append(changed, "customer")
			}
		}
		if p.DeliveryMethod != nil {
			pickup, err := pickupRequested(cfg, *p.DeliveryMethod, "delivery_method")
			if err != nil {
				return nil, err
			}
			if pickup != o.pickup() {
				o.DeliveryZone = ZoneShipping // re-priced below: the zone follows the method
				if pickup {
					o.DeliveryZone = ZonePickup
				}
				changed = append(changed, "delivery_method")
				reprice = true
			}
		}
		if p.ShippingAddress != nil {
			a := normAddressFor(cfg, *p.ShippingAddress)
			if !draft && !o.pickup() {
				if err := a.Validate("shipping_address"); err != nil {
					return nil, err
				}
			}
			if a != o.ShippingAddress {
				o.ShippingAddress = a
				changed = append(changed, "address")
				reprice = true
			}
		}
		if p.DeliveryMethod != nil && p.ShippingAddress == nil && !draft && !o.pickup() {
			// a confirmed order that is shipped again needs where to
			if err := o.ShippingAddress.Validate("shipping_address"); err != nil {
				return nil, err
			}
		}
		if p.Notes != nil && cleanText(*p.Notes, 2000) != o.Notes {
			o.Notes = cleanText(*p.Notes, 2000)
			changed = append(changed, "notes")
		}
		if p.DiscountMinor != nil && *p.DiscountMinor != o.ManualDiscountMinor {
			if *p.DiscountMinor < 0 {
				return nil, fieldErr("discount_minor", "out_of_range", "discount must not be negative")
			}
			if *p.DiscountMinor > 0 && !cfg.AllowManualDiscounts {
				return nil, apperr.Unprocessable("manual_discounts_disabled", "manual discounts are disabled for this workspace")
			}
			o.ManualDiscountMinor = *p.DiscountMinor
			changed = append(changed, "discount")
			reprice = true
		}
		if p.ClearDeliveryOverr && o.DeliveryChargeOverrideMinor != nil {
			o.DeliveryChargeOverrideMinor = nil
			changed = append(changed, "delivery")
			reprice = true
		} else if p.DeliveryOverride != nil && (o.DeliveryChargeOverrideMinor == nil || *o.DeliveryChargeOverrideMinor != *p.DeliveryOverride) {
			if *p.DeliveryOverride < 0 {
				return nil, fieldErr("delivery_charge_override_minor", "out_of_range", "delivery charge must not be negative")
			}
			v := *p.DeliveryOverride
			o.DeliveryChargeOverrideMinor = &v
			changed = append(changed, "delivery")
			reprice = true
		}
		voucher := o.VoucherCode
		if p.VoucherCode != nil && !strings.EqualFold(strings.TrimSpace(*p.VoucherCode), o.VoucherCode) {
			if !draft {
				return nil, errNotDraft.WithMessage("vouchers can only be changed while the order is a draft")
			}
			voucher = cleanText(*p.VoucherCode, 64)
			changed = append(changed, "voucher")
			reprice = true
		}
		if p.Channel != nil && *p.Channel != o.Channel {
			if !draft {
				return nil, errNotDraft.WithMessage("the channel can only be changed while the order is a draft")
			}
			if !p.Channel.Valid() {
				return nil, fieldErr("channel", "invalid", fmt.Sprintf("unknown channel %q", *p.Channel))
			}
			o.Channel = *p.Channel
			changed = append(changed, "channel")
		}
		if p.PaymentMethod != nil {
			if !draft {
				return nil, errNotDraft.WithMessage("the payment method can only be changed while the order is a draft")
			}
			prov := normPaymentProvider(*p.PaymentMethod)
			pm := derivePaymentMethod(*p.PaymentMethod, o.PaidMinor, o.TotalMinor)
			if pm != o.PaymentMethod || prov != o.PaymentProvider {
				o.PaymentMethod, o.PaymentProvider = pm, prov
				changed = append(changed, "payment")
			}
		}
		if reprice {
			fpBefore := pricingFingerprint(o)
			if p.reprice && draft {
				// recalculate: re-quote catalog prices for drafts
				reqs := make([]lineRequest, 0, len(o.Lines))
				for _, l := range storedLineInputs(o.Lines, o.GiftProductID) {
					reqs = append(reqs, lineRequest{ProductID: l.ProductID, Qty: l.Qty, DiscountMinor: l.Discount,
						WarehouseID: l.WarehouseID, Note: l.Note})
				}
				pr, err := s.price(tctx, tenantID, cfg, priceRequest{Currency: o.Currency, Lines: reqs,
					ManualDiscount: o.ManualDiscountMinor, DeliveryOverride: o.DeliveryChargeOverrideMinor,
					District: o.ShippingAddress.District, Pickup: o.pickup(), VoucherCode: voucher, ContactID: o.ContactID, Paid: o.PaidMinor,
					Branch: pricingBranch(o.Channel, o.BranchID)})
				if err != nil {
					return nil, err
				}
				applyPricing(o, pr)
			} else if err := s.repriceStored(tctx, tenantID, cfg, o, voucher); err != nil {
				return nil, err
			}
			if !draft {
				o.PaymentMethod = derivePaymentMethod(o.PaymentMethod, o.PaidMinor, o.TotalMinor)
			}
			if p.reprice && len(changed) == 0 && pricingFingerprint(o) != fpBefore {
				changed = append(changed, "recalculated")
			}
		}
		return changed, nil
	})
}

// updateLines replaces the lines of a not-yet-dispatched order (re-quoting
// prices); confirmed orders are re-reserved and emit sales.order.amended.
func (s *service) updateLines(ctx context.Context, tenantID, id uuid.UUID, lines []lineRequest, expected *int) (Order, error) {
	return s.mutate(ctx, tenantID, id, expected, "lines changed", func(tctx context.Context, tx pgx.Tx, cfg Settings, o *Order) ([]string, error) {
		if !o.Status.PreDispatch() {
			return nil, errNotEditable
		}
		if o.Status != contracts.StatusDraft && len(lines) == 0 {
			return nil, fieldErr("lines", "required", "a confirmed order needs at least one line")
		}
		var sv *storedVoucher
		if o.VoucherRedeemed { // play rejects re-validating a voucher this order already redeemed: keep its terms
			sv = &storedVoucher{Code: o.VoucherCode, Discount: o.VoucherDiscountMinor, FreeDelivery: o.voucherFreeDelivery, Gift: o.GiftProductID}
		}
		if branch, err := s.resolveBranch(tctx, tenantID, &o.BranchID); err == nil { // new lines ship from the order's branch
			shipFromBranch(lines, branch)
		}
		pr, err := s.priceWith(tctx, tenantID, cfg, priceRequest{Currency: o.Currency, Lines: lines, ManualDiscount: o.ManualDiscountMinor,
			DeliveryOverride: o.DeliveryChargeOverrideMinor, District: o.ShippingAddress.District, Pickup: o.pickup(), VoucherCode: o.VoucherCode,
			ContactID: o.ContactID, Paid: o.PaidMinor, Branch: pricingBranch(o.Channel, o.BranchID)}, sv)
		if err != nil {
			return nil, err
		}
		applyPricing(o, pr)
		if o.Status != contracts.StatusDraft {
			o.PaymentMethod = derivePaymentMethod(o.PaymentMethod, o.PaidMinor, o.TotalMinor)
			if err := s.rereserve(tctx, tx, tenantID, cfg, o); err != nil {
				return nil, err
			}
		}
		return []string{"lines"}, nil
	})
}

// --- confirm (draft → pending_verification) ---------------------------------------

// confirmPricing says how confirmTx treats the draft's prices.
type confirmPricing int

const (
	confirmKeepPrices confirmPricing = iota // keep the agreed unit prices; refresh unit costs (reprice_on_confirm = false)
	confirmRequote                          // re-quote prices (and costs) from the catalog (reprice_on_confirm = true)
	confirmJustPriced                       // priced a moment ago in the same transaction (create with submit)
)

// confirmTx validates, (re)prices, redeems the voucher, reserves stock and moves
// a draft to pending_verification — all inside the caller's transaction (port
// calls join it via db.WithTx, so a failure leaves nothing behind).
func (s *service) confirmTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order, reason string,
	actor audit.Actor, pricingMode confirmPricing, at *time.Time) error {
	reprice := pricingMode == confirmRequote
	if o.Status != contracts.StatusDraft {
		return contracts.CheckTransition(o.Status, contracts.StatusPendingVerification)
	}
	if len(o.Lines) == 0 {
		return apperr.Unprocessable("order_empty", "add at least one line before confirming")
	}
	// outside Bangladesh the phone is optional (BUG-0490); a counter sale is paid and handed over at once (B3)
	if o.Customer.Phone == "" && cfg.delivery.phoneRequired() && !o.counterSale() {
		return apperr.Invalid("phone required", apperr.Field("customer.phone", "required", "a phone number is required to confirm a COD order"))
	}
	if !o.pickup() && !o.counterSale() { // a pickup order is collected, a counter sale handed over: no shipping address
		if err := o.ShippingAddress.Validate("shipping_address"); err != nil {
			return err
		}
	}
	if reprice && !o.seeding {
		reqs := make([]lineRequest, 0, len(o.Lines))
		for _, l := range storedLineInputs(o.Lines, o.GiftProductID) {
			reqs = append(reqs, lineRequest{ProductID: l.ProductID, Qty: l.Qty, DiscountMinor: l.Discount, WarehouseID: l.WarehouseID, Note: l.Note})
		}
		sv := &storedVoucher{Code: o.VoucherCode, Discount: o.VoucherDiscountMinor, FreeDelivery: o.voucherFreeDelivery, Gift: o.GiftProductID}
		lines, cur, err := s.resolveLines(ctx, tenantID, cfg, priceRequest{Currency: o.Currency, Lines: reqs,
			Branch: pricingBranch(o.Channel, o.BranchID)})
		if err != nil {
			return err
		}
		if pricesChanged(storedLineInputs(o.Lines, o.GiftProductID), lines) {
			sv = nil // a percent voucher's discount depends on the prices: validate it afresh
		}
		pr, err := s.priceResolved(ctx, tenantID, cfg, lines, cur, priceRequest{ManualDiscount: o.ManualDiscountMinor,
			DeliveryOverride: o.DeliveryChargeOverrideMinor, District: o.ShippingAddress.District, Pickup: o.pickup(), VoucherCode: o.VoucherCode,
			ContactID: o.ContactID, Paid: o.PaidMinor}, sv)
		if err != nil {
			return err
		}
		applyPricing(o, pr)
		if err := s.st.replaceLines(ctx, tx, tenantID, o.ID, o.Lines, s.now()); err != nil {
			return err
		}
	} else if pricingMode == confirmKeepPrices && !o.seeding {
		// spec: unit cost is taken from the catalog at confirmation, even when prices are kept
		if changed, err := s.refreshUnitCosts(ctx, tenantID, o); err != nil {
			return err
		} else if changed {
			if err := s.st.replaceLines(ctx, tx, tenantID, o.ID, o.Lines, s.now()); err != nil {
				return err
			}
		}
	}
	if o.VoucherCode != "" && !o.VoucherRedeemed {
		vs, err := s.vouchers(ctx, tenantID)
		if err != nil {
			return err
		}
		if err := vs.Redeem(ctx, tenantID, o.VoucherCode, o.ID); err != nil {
			return voucherError(err)
		}
		o.VoucherRedeemed = true
	}
	switch {
	case o.ReservationStatus == ResAdopted:
		// a live lock (or another hold) already reserves the stock
	case o.seeding && !o.seedHold:
		// demo history: stock levels are seeded as they are today; never reserve for the past
	case o.seeding:
		if err := savepoint(ctx, tx, func() error { return s.reserve(ctx, tenantID, cfg, o, reservationRefFor(o.ID)) }); err != nil {
			s.d.Log.Info("sales seed: open demo order left without a reservation", "order", o.Number, "err", err)
			o.ReservationRef, o.ReservationStatus = "", ResNone
		}
	default:
		if err := s.reserve(ctx, tenantID, cfg, o, reservationRefFor(o.ID)); err != nil {
			return err
		}
	}
	o.PaymentMethod = derivePaymentMethod(o.PaymentMethod, o.PaidMinor, o.TotalMinor)
	now := s.now()
	if at != nil {
		now = *at
	}
	o.ConfirmedAt = &now
	if err := s.applyTransition(ctx, tx, tenantID, o, contracts.StatusPendingVerification, reason, actor, false, now); err != nil {
		return err
	}
	approve, err := s.autoApprove(ctx, tx, cfg)
	if err != nil {
		return err
	}
	why := "auto_approved"
	if o.counterSale() { // paid and handed over at the counter (B3): nothing to verify, whatever verification_mode says
		approve, why = true, "counter_sale"
	}
	if !o.seeding && approve { // the seeder drives demo statuses explicitly
		if err := s.applyTransition(ctx, tx, tenantID, o, contracts.StatusReadyForDispatch, why, audit.System("sales"), false, now); err != nil {
			return err
		}
	}
	return s.scheduleSweep(ctx, tx, tenantID)
}

// refreshUnitCosts re-reads every line's unit cost from the catalog (COGS /
// margin snapshot at confirmation). A cost the catalog cannot give keeps the
// previous snapshot. Reports whether any line changed.
func (s *service) refreshUnitCosts(ctx context.Context, tenantID uuid.UUID, o *Order) (bool, error) {
	cat, err := s.catalog()
	if err != nil {
		return false, err
	}
	coster, ok := cat.(unitCoster)
	if !ok {
		return false, nil
	}
	changed := false
	for i := range o.Lines {
		c, err := coster.UnitCost(ctx, tenantID, o.Lines[i].ProductID)
		if err != nil || c.Minor < 0 || (c.Currency != "" && !strings.EqualFold(c.Currency, o.Currency)) {
			continue
		}
		if cur := o.Lines[i].UnitCostMinor; cur == nil || *cur != c.Minor {
			v := c.Minor
			o.Lines[i].UnitCostMinor = &v
			changed = true
		}
	}
	return changed, nil
}

// autoApprove reports whether a just-confirmed order skips verification:
// always in auto_approve mode; in shield mode when no module provides
// contracts.Risk or shield is disabled for the tenant (otherwise orders would
// wait for a verifier that never comes and be auto-cancelled). Business
// modules may not read platform enablement (module.Deps.Platform), so sales
// mirrors it from ops.module.enabled/disabled events (sales.peer_modules);
// no record = enabled. A KILLED shield does not auto-approve: its consumers
// resume when the switch is released.
func (s *service) autoApprove(ctx context.Context, tx pgx.Tx, cfg Settings) (bool, error) {
	switch cfg.VerificationMode {
	case VerifyAutoApprove:
		return true, nil
	case VerifyShield:
		if !ports.Has[contracts.Risk](s.d.Ports) {
			return true, nil
		}
		on, err := s.st.peerModuleEnabled(ctx, tx, "shield")
		if err != nil {
			return false, err
		}
		return !on, nil
	}
	return false, nil
}

// reserveLines are the lines that hold stock (tracked, not pre-order).
func reserveLines(o *Order) []contracts.ReserveLine {
	var out []contracts.ReserveLine
	for _, l := range o.Lines {
		if !l.Tracked || l.PreOrder {
			continue
		}
		out = append(out, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: l.WarehouseID, Qty: l.Qty})
	}
	return out
}

// reserve holds stock for the order under ref (no-op when nothing is stock-tracked).
func (s *service) reserve(ctx context.Context, tenantID uuid.UUID, cfg Settings, o *Order, ref string) error {
	lines := reserveLines(o)
	if len(lines) == 0 {
		o.ReservationRef, o.ReservationStatus = "", ResNone
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	res, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: cfg.reservationTTL(),
		AllowNegative: o.allowNegative && o.counterSale()})
	if err != nil {
		return err
	}
	if res.Ref != "" {
		ref = res.Ref
	}
	o.ReservationRef, o.ReservationStatus = ref, ResActive
	return nil
}

// rereserve swaps the reservation of a confirmed order after its lines changed.
func (s *service) rereserve(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order) error {
	if err := s.releaseReservation(ctx, tx, tenantID, o); err != nil {
		return err
	}
	return s.reserve(ctx, tenantID, cfg, o, fmt.Sprintf("%s:r%d", reservationRefFor(o.ID), o.Version+1))
}

// releaseReservation frees the order's reservation (idempotent; a reservation
// already gone is fine). The call runs in a savepoint so a failed provider
// statement cannot poison the business transaction.
func (s *service) releaseReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order) error {
	if o.ReservationRef == "" || (o.ReservationStatus != ResActive && o.ReservationStatus != ResAdopted && o.ReservationStatus != ResExpired) {
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	err = savepoint(ctx, tx, func() error { return inv.Release(ctx, tenantID, o.ReservationRef) })
	if err != nil && !apperr.IsNotFound(err) {
		return err
	}
	o.ReservationStatus = ResReleased
	return nil
}

// commitReservation turns the reservation into an outgoing move at dispatch;
// an expired/missing reservation is re-created (TTL 0) and committed.
func (s *service) commitReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order, forced bool) error {
	if o.Seeded && o.ReservationStatus == ResNone {
		return nil // demo history: no stock effects (see seed.go)
	}
	lines := reserveLines(o)
	if len(lines) == 0 && o.ReservationRef == "" {
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	if o.ReservationRef != "" && (o.ReservationStatus == ResActive || o.ReservationStatus == ResAdopted) {
		err = savepoint(ctx, tx, func() error { return inv.Commit(ctx, tenantID, o.ReservationRef) })
		if err == nil {
			o.ReservationStatus = ResCommitted
			return nil
		}
		if !apperr.IsNotFound(err) && !apperr.HasCode(err, "reservation_expired") && !apperr.HasCode(err, "reservation_not_active") {
			return err
		}
	}
	if o.ReservationStatus == ResCommitted {
		return nil
	}
	if len(lines) == 0 {
		return nil
	}
	ref := fmt.Sprintf("%s:d%d", reservationRefFor(o.ID), o.Version+1)
	err = savepoint(ctx, tx, func() error {
		if _, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines}); err != nil {
			return err
		}
		return inv.Commit(ctx, tenantID, ref)
	})
	if err != nil {
		if forced {
			s.d.Log.Warn("sales: forced dispatch without stock commit", "order", o.ID, "err", err)
			return nil
		}
		return err
	}
	o.ReservationRef, o.ReservationStatus = ref, ResCommitted
	return nil
}

// savepoint runs fn inside a SAVEPOINT of tx; on error it rolls back to the
// savepoint (keeping tx usable) and returns fn's error.
func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := db.Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// auditOrder is the PII-free audit representation of an order.
func auditOrder(o Order) map[string]any {
	return map[string]any{"number": o.Number, "status": o.Status, "channel": o.Channel, "total_minor": o.TotalMinor,
		"currency": o.Currency, "lines": len(o.Lines), "version": o.Version}
}

// pricingFingerprint summarises everything pricing can change on an order
// (used to tell whether a recalculation changed anything).
func pricingFingerprint(o *Order) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%d|%d|%d|%d|%s", o.SubtotalMinor, o.DiscountMinor, o.TaxMinor, o.DeliveryChargeMinor, o.TotalMinor,
		o.ItemsTotalMinor, o.DeliveryZone)
	for _, l := range o.Lines {
		fmt.Fprintf(&b, "|%s:%s:%d:%d:%d:%d", l.ProductID, l.Qty, l.UnitPriceMinor, l.TaxRateBP, l.TaxMinor, l.LineTotalMinor)
	}
	return b.String()
}

// RecalcResult is the result of the sales.recalculate_order action.
type RecalcResult struct {
	OrderID          uuid.UUID             `json:"order_id"`
	Number           string                `json:"number"`
	Status           contracts.OrderStatus `json:"status"`
	Changed          bool                  `json:"changed"`
	TotalBeforeMinor int64                 `json:"total_before_minor"`
	TotalAfterMinor  int64                 `json:"total_after_minor"`
	Version          int                   `json:"version"`
}

// recalculate re-prices a draft from the catalog, or re-applies the current
// delivery/VAT settings to a confirmed, not-yet-dispatched order (stored unit
// prices are kept: the customer agreed to them). Dispatched and closed orders
// are invoiced and cannot change.
func (s *service) recalculate(ctx context.Context, tenantID, id uuid.UUID) (RecalcResult, error) {
	before, err := s.get(ctx, tenantID, id)
	if err != nil {
		return RecalcResult{}, err
	}
	if !before.Status.PreDispatch() {
		return RecalcResult{}, errNotEditable
	}
	o, err := s.update(ctx, tenantID, id, orderPatch{reprice: true, Reason: "recalculated"})
	if err != nil {
		return RecalcResult{}, err
	}
	return RecalcResult{OrderID: o.ID, Number: o.Number, Status: o.Status, Changed: o.Version != before.Version,
		TotalBeforeMinor: before.TotalMinor, TotalAfterMinor: o.TotalMinor, Version: o.Version}, nil
}
