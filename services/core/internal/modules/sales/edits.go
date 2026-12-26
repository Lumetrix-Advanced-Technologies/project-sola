package sales

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
)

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
