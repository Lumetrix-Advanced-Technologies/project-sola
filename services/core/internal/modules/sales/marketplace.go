package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Marketplace orders (owletly connect, ADR-0025 §2, D-741; added 2026-12-04). A channel (Shopify, Daraz, Amazon, ...)
// leads orders: connect imports each one through contracts.Orders.ImportOrder. Rules:
//
//   - Idempotent per (connection, external order id): idempotency key "marketplace:<connection>:<external id>" and
//     the unique index orders_marketplace_uidx (migration 0006). A second import returns the first order.
//   - Prices are kept as sold on the channel (no catalog re-quote, no price_changed, off-season and inactive
//     products accepted: the channel already sold them); tax rates still follow the workspace's country lock.
//   - Channel "marketplace", source.marketplace set; payment provider = the platform. Channel-collected orders are
//     "prepaid" (never cash on delivery for the merchant's courier): the money arrives in the platform's payout.
//   - The order skips COD verification (the channel verified the buyer) and lands in ready_for_dispatch with its
//     stock reserved WITHOUT expiry (a channel order holds its stock until it ships or is cancelled).
//   - Oversell: when stock cannot be reserved the order is still recorded (the channel sold it), with no
//     reservation, and the result lists its stock-tracked products in Oversold (connect pauses the listings). It is
//     marked HasPreOrder (no stock to ship yet) until ReserveImportedOrder holds its stock (BUG-1014).

func marketplaceKey(ref contracts.MarketplaceRef) string {
	return "marketplace:" + ref.ConnectionID.String() + ":" + ref.ExternalOrderID
}

func (s *service) importOrder(ctx context.Context, tenantID uuid.UUID, in contracts.ImportOrderInput) (contracts.ImportOrderResult, error) {
	ref := in.Source
	ref.Platform = strings.ToLower(cleanText(ref.Platform, 40))
	ref.ExternalOrderID = cleanText(ref.ExternalOrderID, 150)
	ref.ExternalNumber = cleanText(ref.ExternalNumber, 80)
	ref.PaymentMethod = strings.ToLower(cleanText(ref.PaymentMethod, 40))
	if ref.NoticeVersion = cleanText(ref.NoticeVersion, 32); !contracts.KnownShopperNotice(ref.NoticeVersion) {
		ref.NoticeVersion = "" // the channel's text: only a version the shopper pages have shown is evidence (D-1686)
	}
	ref.ShippingTaxMinor = 0 // computed below, never taken from the caller
	ref.ChannelRemittedTaxMinor = max(ref.ChannelRemittedTaxMinor, 0)
	if !in.TaxRemittedByChannel {
		ref.ChannelRemittedTaxMinor = 0
	}
	var fes []apperr.FieldError
	if ref.ConnectionID == uuid.Nil {
		fes = append(fes, apperr.Field("source.connection_id", "required", "the connection is required"))
	}
	if ref.Platform == "" {
		fes = append(fes, apperr.Field("source.platform", "required", "the platform is required"))
	}
	if ref.ExternalOrderID == "" {
		fes = append(fes, apperr.Field("source.external_order_id", "required", "the channel's order id is required"))
	}
	if len(in.Lines) == 0 {
		fes = append(fes, apperr.Field("lines", "required", "an order needs at least one line"))
	}
	for i, l := range in.Lines {
		f := fmt.Sprintf("lines[%d]", i)
		if l.ProductID == uuid.Nil {
			fes = append(fes, apperr.Field(f+".product_id", "required", "product_id is required"))
		}
		if l.Qty.Raw() <= 0 {
			fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
		}
		if l.UnitPrice.Minor < 0 || l.Discount.Minor < 0 {
			fes = append(fes, apperr.Field(f+".unit_price", "invalid", "amounts must not be negative"))
		}
	}
	if in.DeliveryFee.Minor < 0 || in.Discount.Minor < 0 {
		fes = append(fes, apperr.Field("delivery_fee", "invalid", "amounts must not be negative"))
	}
	if in.TaxRemittedByChannel && in.Tax.Minor != 0 {
		fes = append(fes, apperr.Field("tax", "invalid", "an order whose tax the channel remits carries no tax of its own"))
	}
	if len(fes) > 0 {
		return contracts.ImportOrderResult{}, apperr.Invalid("invalid marketplace order", fes...)
	}
	key := marketplaceKey(ref)
	if o, ok, err := s.byIdempotencyKey(ctx, tenantID, key); err != nil || ok {
		return contracts.ImportOrderResult{Order: toSnapshot(&o, false, 0)}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	// no order currency: the one its lines' prices name (every line must then agree), else the workspace's; never an
	// assumed BDT (BUG-0490: AUD lines were stored as taka)
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	for _, l := range in.Lines {
		if cur != "" {
			break
		}
		cur = strings.ToUpper(strings.TrimSpace(l.UnitPrice.Currency))
	}
	if cur == "" {
		if cur, err = s.workspaceCurrency(ctx, tenantID); err != nil {
			return contracts.ImportOrderResult{}, err
		}
	}
	lines, err := s.resolveImportLines(ctx, tenantID, cfg, cur, in.Lines)
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	pcfg := cfg.pricing()
	if in.Tax.Minor < 0 || (in.Tax.Minor > 0 && in.Tax.Currency != "" && !strings.EqualFold(in.Tax.Currency, cur)) {
		return contracts.ImportOrderResult{}, apperr.Unprocessable("invalid_tax", "the channel's tax must be positive and in the order currency")
	}
	delivery := in.DeliveryFee.Minor
	if in.TaxRemittedByChannel {
		// the channel collects and remits the tax (marketplace facilitator): none of it is the workspace's, and the
		// workspace's own rates do not apply to a sale the channel taxes (2026-12-05 review: Amazon US sales tax was
		// booked as the merchant's VAT output)
		zero := int64(0)
		for i := range lines {
			lines[i].TaxOverride, lines[i].TaxRateBP, lines[i].TaxCode = &zero, 0, ChannelRemittedTaxCode
		}
		pcfg.VATInclusive = false
	} else if in.Tax.Minor == 0 {
		// the channel reported no tax: its prices are what the buyer paid, so any workspace tax is inside them, never
		// added on top (2026-12-05 review: in a tax-exclusive workspace a BDT 1,000 Daraz order became 1,150 while the
		// channel paid 1,000, leaving AR open and the clearing view claiming 150 Daraz never owed)
		pcfg.VATInclusive = true
	}
	if in.Tax.Minor > 0 { // the channel's own tax, kept as charged (the order total equals the channel's)
		inclusive := in.TaxInclusive
		if net := sumAmounts(lines); inclusive && in.Tax.Minor > net-min(in.Discount.Minor, net) {
			// The inclusive tax does not fit in the items: (part of) it was charged inside the shipping price — free
			// or fully discounted items, or small lines with a taxed shipping (2026-12-05, BUG-0696). Sales has no
			// taxed shipping, so the order is kept tax-EXCLUSIVE: the whole tax on top of the lines and the shipping
			// net of it. The total and the tax are exactly the channel's; the items' own share of the tax (at most
			// the items amount) shows in the items instead of the shipping — the documented channel-tax adjustment,
			// recorded as source.marketplace.shipping_tax_minor.
			if delivery < in.Tax.Minor {
				return contracts.ImportOrderResult{}, apperr.Unprocessable("invalid_tax",
					"the channel's tax is larger than both the items and the shipping it was charged on")
			}
			delivery -= in.Tax.Minor
			ref.ShippingTaxMinor = in.Tax.Minor
			inclusive = false
		}
		if err := allocateChannelTax(lines, in.Tax.Minor, inclusive, cur); err != nil {
			return contracts.ImportOrderResult{}, err
		}
		pcfg.VATInclusive = inclusive
	}
	for name, a := range map[string]money.Amount{"delivery_fee": in.DeliveryFee, "discount": in.Discount} {
		if a.Minor != 0 && a.Currency != "" && !strings.EqualFold(a.Currency, cur) {
			return contracts.ImportOrderResult{}, apperr.Unprocessable("currency_mismatch", name+" is not in the order currency")
		}
	}
	// customer: crm by phone when the channel shared one (minimised: name / email / address only otherwise)
	// the address and phone as the workspace reads them (BUG-0490): outside Bangladesh an address naming no country is
	// the workspace's own and a phone is kept in E.164; in Bangladesh, as before
	ci := createInput{Channel: contracts.ChannelMarketplace, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: normAddressFor(cfg, in.ShippingAddress)}
	ci.Customer.Name = cleanText(ci.Customer.Name, 200)
	ci.Customer.Email = cleanText(ci.Customer.Email, 200)
	if p := strings.TrimSpace(ci.Customer.Phone); p != "" {
		if e164, err := normPhoneFor(cfg, ci.ShippingAddress.Country, p, "customer.phone"); err == nil {
			ci.Customer.Phone = e164
		} else {
			ci.Customer.Phone = "" // a foreign / malformed phone is not kept (the channel keeps the buyer relationship)
		}
	}
	if err := s.resolveCustomer(ctx, tenantID, cfg, &ci); err != nil {
		return contracts.ImportOrderResult{}, err
	}
	now := s.now()
	discount := min(in.Discount.Minor, sumAmounts(lines))
	pr, err := computePricing(pricingInput{Currency: cur, Lines: lines, ManualDiscount: discount, DeliveryOverride: &delivery,
		District: ci.ShippingAddress.District, Settings: pcfg})
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	requested := ref.Platform
	if !ref.PlatformCollected {
		requested = PayCOD // the merchant's courier collects (e.g. a WooCommerce COD order)
	}
	branch, err := s.resolveBranch(ctx, tenantID, nil) // channel orders belong to the default branch (the channel is not an outlet)
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	o := Order{ID: ids.New(), Status: contracts.StatusDraft, Channel: contracts.ChannelMarketplace, BranchID: branch.ID, ContactID: ci.ContactID,
		Customer: ci.Customer, ShippingAddress: ci.ShippingAddress, PaymentProvider: normPaymentProvider(ref.Platform),
		Notes: cleanText(in.Notes, 2000), Source: Source{Marketplace: &ref}, ReservationStatus: ResNone,
		DeliveryChargeOverrideMinor: &delivery, CreatedAt: now, UpdatedAt: now, Version: 1, idempotencyKey: key}
	applyPricing(&o, priced{pricing: pr})
	var pay *paymentRow
	if p := in.Payment; p != nil && p.Amount.Minor > 0 {
		if p.Amount.Currency != "" && !strings.EqualFold(p.Amount.Currency, o.Currency) {
			return contracts.ImportOrderResult{}, apperr.Unprocessable("currency_mismatch", "the channel payment is not in the order currency")
		}
		kind := p.Kind
		if kind == "" {
			kind = contracts.OrderPaymentPrepaid
		}
		dk := cleanText(p.DedupeKey, 200)
		if dk == "" {
			dk = key + ":collected"
		}
		amt := min(p.Amount.Minor, o.TotalMinor)
		at := p.ReceivedAt
		if at.IsZero() {
			at = now
		}
		pay = &paymentRow{OrderID: o.ID, Kind: kind, DedupeKey: dk, Method: orDefaultStr(cleanText(p.Method, 40), ref.Platform),
			Reference: cleanText(p.Reference, 200), AmountMinor: amt, Currency: o.Currency, ReceivedAt: at}
		o.PaidMinor, o.AdvancePaidMinor = amt, amt
	}
	o.PaymentMethod = derivePaymentMethod(requested, o.PaidMinor, o.TotalMinor)
	o.finalize()

	var oversold []uuid.UUID
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if _, taken, err := s.st.getOrderByIdempotencyKey(tctx, tx, key); err != nil || taken {
			if err == nil {
				err = errIdempotencyTaken
			}
			return err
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
		if pay != nil {
			if _, err := s.st.insertPayment(tctx, tx, tenantID, *pay, now); err != nil {
				return err
			}
		}
		actor := audit.ActorFrom(ctx)
		reason := "imported from " + ref.Platform
		h := StatusChange{ID: ids.New(), ToStatus: contracts.StatusDraft, Reason: reason, ActorType: actor.Type,
			ActorID: actor.ID, ActorName: actor.Name, At: now}
		if err := s.st.insertHistory(tctx, tx, tenantID, o.ID, h); err != nil {
			return err
		}
		if err := s.publishOrderEvent(tctx, tx, tenantID, EventOrderCreated, &o, nil, reason, actor, now, nil); err != nil {
			return err
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.imported", Resource: "sales.order",
			ResourceID: o.ID.String(), After: map[string]any{"number": o.Number, "platform": ref.Platform,
				"connection_id": ref.ConnectionID, "external_order_id": ref.ExternalOrderID, "total_minor": o.TotalMinor}, At: now}); err != nil {
			return err
		}
		// stock: held without expiry until the channel ships or cancels; an oversell is recorded, not refused
		if lines := reserveLines(&o); len(lines) > 0 {
			inv, err := s.inventory()
			if err != nil {
				return err
			}
			rref := reservationRefFor(o.ID)
			rerr := savepoint(tctx, tx, func() error {
				res, err := inv.Reserve(tctx, tenantID, contracts.ReserveRequest{Ref: rref, Lines: lines, TTL: 0})
				if err == nil && res.Ref != "" {
					rref = res.Ref
				}
				return err
			})
			switch {
			case rerr == nil:
				o.ReservationRef, o.ReservationStatus = rref, ResActive
			case apperr.HasCode(rerr, contracts.ErrInsufficientStock.Code):
				seen := map[uuid.UUID]bool{}
				for _, l := range lines {
					if !seen[l.ProductID] {
						seen[l.ProductID] = true
						oversold = append(oversold, l.ProductID)
					}
				}
				s.d.Log.Warn("sales: marketplace order oversold; recorded without a reservation", "order", o.Number,
					"platform", ref.Platform, "products", len(oversold))
			default:
				return rerr
			}
		}
		o.ConfirmedAt = &now
		// an oversold import holds no stock to ship it: shield's ready-to-ship check counts it as a pre-order
		// (Bangladesh: at most 10 % of the goods in advance, DCOG ৩.২.১০) until a reservation is won (BUG-1014)
		o.syncPreOrder()
		if err := s.enter(tctx, tx, tenantID, cfg, &o, contracts.StatusPendingVerification, reason, actor, false, now); err != nil {
			return err
		}
		// a cash-on-delivery order the merchant ships is checked like any COD order (shield), unless verification
		// would never come (auto-approve); channel-prepaid and channel-fulfilled orders were verified by the channel
		if cfg.MarketplaceCODVerification && !ref.PlatformCollected && !ref.FulfilledByChannel {
			auto, err := s.autoApprove(tctx, tx, cfg)
			if err != nil {
				return err
			}
			if !auto {
				return nil
			}
		}
		return s.enter(tctx, tx, tenantID, cfg, &o, contracts.StatusReadyForDispatch, "verified by "+ref.Platform,
			audit.System("sales"), false, now)
	})
	if errors.Is(err, errIdempotencyTaken) {
		if existing, ok, err2 := s.byIdempotencyKey(ctx, tenantID, key); err2 == nil && ok {
			return contracts.ImportOrderResult{Order: toSnapshot(&existing, false, 0)}, nil
		}
		return contracts.ImportOrderResult{}, apperr.Conflict("idempotency_conflict", "this marketplace order is being imported")
	}
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	s.created.WithLabelValues(string(o.Channel)).Inc()
	full, err := s.get(ctx, tenantID, o.ID)
	if err != nil {
		return contracts.ImportOrderResult{}, err
	}
	return contracts.ImportOrderResult{Order: toSnapshot(&full, false, 0), Created: true, Oversold: oversold}, nil
}

// ChannelTaxCode labels the tax lines of a marketplace order whose tax the channel charged (contracts.TaxLine.Code).
const ChannelTaxCode = "CHANNEL"

// ChannelRemittedTaxCode labels the (untaxed) lines of a marketplace order whose tax the channel collects and remits
// itself (ImportOrderInput.TaxRemittedByChannel).
const ChannelRemittedTaxCode = "CHANNEL_REMITTED"

// allocateChannelTax spreads the channel's tax over the lines proportionally to their amounts (after line
// discounts) and labels them with the effective rate; the largest remainder goes to the largest lines.
func allocateChannelTax(lines []priceLineInput, tax int64, inclusive bool, cur string) error {
	weights := make([]int64, len(lines))
	total := int64(0)
	for i, l := range lines {
		g, err := money.New(l.UnitPrice, cur).MulQty(l.Qty)
		if err != nil {
			return apperr.Unprocessable("amount_overflow", "line amount is too large").Wrap(err)
		}
		weights[i] = max(g.Minor-l.Discount, 0)
		total += weights[i]
	}
	if total <= 0 {
		// Nothing to spread it over (free or fully discounted items, the channel taxed only the shipping): on a
		// tax-exclusive order the first line carries the whole tax at an unknown rate (0 bp), so the order total
		// stays the channel's. Inclusive amounts cannot hold it (ImportOrder moves it out of the shipping first).
		if inclusive || len(lines) == 0 {
			return apperr.Unprocessable("invalid_tax", "the channel charged tax on an order without amounts")
		}
		for i := range lines {
			t := int64(0)
			if i == 0 {
				t = tax
			}
			lines[i].TaxOverride, lines[i].TaxRateBP, lines[i].TaxCode = &t, 0, ChannelTaxCode
		}
		return nil
	}
	parts, err := money.New(tax, cur).Allocate(weights...)
	if err != nil {
		return apperr.Unprocessable("invalid_tax", "cannot allocate the channel's tax").Wrap(err)
	}
	for i := range lines {
		t := parts[i].Minor
		base := weights[i]
		if inclusive {
			base -= t
		}
		bp := int64(0)
		if base > 0 {
			bp = min((t*10000+base/2)/base, 10000)
		}
		lines[i].TaxOverride, lines[i].TaxRateBP, lines[i].TaxCode = &t, bp, ChannelTaxCode
	}
	return nil
}

// platformCollected reports whether a marketplace channel collects this order's money (it is never cash on delivery
// for the merchant's courier, even before the channel's payment is recorded).
func (o *Order) platformCollected() bool {
	return o.Source.Marketplace != nil && o.Source.Marketplace.PlatformCollected
}

func sumAmounts(ls []priceLineInput) int64 {
	t := int64(0)
	for _, l := range ls {
		g, err := money.New(l.UnitPrice, "").MulQty(l.Qty)
		if err == nil {
			t += g.Minor - l.Discount
		}
	}
	return max(t, 0)
}

func orDefaultStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// resolveImportLines prices lines at the channel's prices: products must exist and be sellable leaves (a template
// with variants is refused: connect links variants), tax follows the workspace's country lock.
func (s *service) resolveImportLines(ctx context.Context, tenantID uuid.UUID, cfg Settings, cur string, in []contracts.ImportLine) ([]priceLineInput, error) {
	if len(in) > cfg.MaxLinesPerOrder && cfg.MaxLinesPerOrder > 0 {
		return nil, fieldErr("lines", "too_many", fmt.Sprintf("an order can have at most %d lines", cfg.MaxLinesPerOrder))
	}
	cat, err := s.catalog()
	if err != nil {
		return nil, err
	}
	coster, _ := cat.(unitCoster)
	out := make([]priceLineInput, 0, len(in))
	for i, l := range in {
		f := fmt.Sprintf("lines[%d]", i)
		p, err := cat.GetProduct(ctx, tenantID, l.ProductID)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil, apperr.Invalid("unknown product", apperr.Field(f+".product_id", "not_found", "product not found"))
			}
			return nil, err
		}
		if p.VariantCount > 0 {
			return nil, contracts.ErrVariantRequired.WithMessage("%s (%s) comes in variants; link the variant", p.Name, p.SKU).
				WithMeta("product_id", p.ID).WithMeta("line", i)
		}
		pc := strings.ToUpper(orDefaultStr(l.UnitPrice.Currency, cur))
		if cur != "" && pc != "" && pc != cur {
			return nil, apperr.Unprocessable("currency_mismatch", fmt.Sprintf("%s is sold in %s but the order is in %s", p.SKU, pc, cur))
		}
		rate := p.TaxRateBP
		if rate <= 0 {
			rate = cfg.DefaultTaxBPS
		}
		if cfg.tax.Forbidden {
			rate = 0
		}
		if err := cfg.tax.checkRate(rate, p.SKU, f+".product_id"); err != nil {
			return nil, apperr.From(err).WithMeta("product_id", p.ID).WithMeta("line", i)
		}
		pl := priceLineInput{ProductID: p.ID, ParentID: p.ParentID, SKU: p.SKU, Name: p.Name, Attributes: p.Attributes, Qty: l.Qty,
			UnitPrice: l.UnitPrice.Minor, Discount: l.Discount.Minor, TaxRateBP: rate, PriceRule: "marketplace",
			Tracked: p.Tracked && !l.ChannelHeld, WarehouseID: l.WarehouseID, Note: cleanText(l.Note, 500)} // channel-held stock (FBA / FBD) never reserves the merchant's own (P2l)
		if coster != nil {
			if c, err := coster.UnitCost(ctx, tenantID, p.ID); err == nil && c.Minor >= 0 {
				v := c.Minor
				pl.UnitCost = &v
			}
		}
		out = append(out, pl)
	}
	return out, nil
}
