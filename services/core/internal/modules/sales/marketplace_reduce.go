package sales

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// reducerPort implements contracts.MarketplaceOrderReducer (added 2026-12-05 for connect, money review): a channel
// lowered an imported order before it was dispatched — items cancelled on the channel (a Daraz item cancelled while
// the rest still ships), an order edited or partly refunded on the channel. Before, connect only synced the status:
// the cancelled items stayed reserved and were committed (on-hand down, COGS booked) at dispatch, and the order,
// its invoice and the clearing account kept the channel's old total.
type reducerPort struct{ s *service }

var _ contracts.MarketplaceOrderReducer = reducerPort{}

func (p reducerPort) ReduceImportedOrder(ctx context.Context, tenantID, orderID uuid.UUID, in contracts.ReduceImportInput) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	if in.Total.Minor < 0 {
		return contracts.OrderSnapshot{}, apperr.Invalid("invalid reduction", apperr.Field("total", "invalid", "the total must not be negative"))
	}
	for i, l := range in.Lines {
		if l.ProductID == uuid.Nil || l.Qty.Raw() < 0 {
			return contracts.OrderSnapshot{}, apperr.Invalid("invalid reduction", apperr.Field(fmt.Sprintf("lines[%d]", i), "invalid", "a product and a quantity of 0 or more"))
		}
	}
	o, err := p.s.reduceImported(ctx, tenantID, orderID, in)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

// reduceImported lowers a not yet dispatched marketplace order to the channel's live lines and total (see the port).
func (s *service) reduceImported(ctx context.Context, tenantID, id uuid.UUID, in contracts.ReduceImportInput) (Order, error) {
	reason := orDefault(cleanText(in.Reason, 300), "lowered on the sales channel")
	return s.mutate(ctx, tenantID, id, nil, reason, func(tctx context.Context, tx pgx.Tx, cfg Settings, o *Order) ([]string, error) {
		if o.Source.Marketplace == nil {
			return nil, apperr.Unprocessable("not_marketplace", "only orders imported from a sales channel are lowered by it")
		}
		if !o.Status.PreDispatch() {
			return nil, errNotEditable
		}
		cur := o.Currency
		if c := strings.TrimSpace(in.Total.Currency); in.Total.Minor > 0 && c != "" && !strings.EqualFold(c, cur) {
			return nil, apperr.Unprocessable("currency_mismatch", "the channel's total is not in the order currency")
		}
		lines := storedLineInputs(o.Lines, nil)
		linesChanged := false
		// the channel's own tax stays as charged (in proportion when a line shrinks); every other line is priced again
		// at its rate, as at import
		var live map[uuid.UUID]qty.Qty
		if in.Lines != nil {
			live = map[uuid.UUID]qty.Qty{}
			for _, l := range in.Lines {
				live[l.ProductID] += l.Qty
			}
		}
		kept := make([]priceLineInput, 0, len(lines))
		for i, l := range lines {
			stored := o.Lines[i]
			q := l.Qty
			if live != nil {
				want := max(live[l.ProductID], 0)
				q = min(q, want)
				live[l.ProductID] = want - q
			}
			channelTax := stored.TaxRuleCode == ChannelTaxCode || stored.TaxRuleCode == ChannelRemittedTaxCode
			if q.Raw() <= 0 {
				linesChanged = true
				continue
			}
			tax := stored.TaxMinor
			if q != l.Qty {
				linesChanged = true
				frac := func(v int64) int64 {
					a, err := money.New(v, cur).MulFrac(q.Raw(), l.Qty.Raw())
					if err != nil {
						return v
					}
					return a.Minor
				}
				l.Discount, tax, l.Qty = frac(l.Discount), frac(tax), q
			}
			if channelTax {
				t := tax
				l.TaxOverride = &t
			}
			kept = append(kept, l)
		}
		if len(kept) == 0 {
			return nil, apperr.Unprocessable("order_empty", "the channel cancelled every line of the order: cancel it instead")
		}
		pcfg := cfg.pricing()
		pcfg.VATInclusive = o.VATInclusive
		price := func(discount int64) (pricing, error) {
			ls := append([]priceLineInput(nil), kept...)
			return computePricing(pricingInput{Currency: cur, Lines: ls, ManualDiscount: min(discount, sumAmounts(ls)),
				DeliveryOverride: o.DeliveryChargeOverrideMinor, District: o.ShippingAddress.District, Paid: o.PaidMinor, Settings: pcfg})
		}
		discount := o.ManualDiscountMinor
		pr, err := price(discount)
		if err != nil {
			return nil, err
		}
		totalChanged := false
		if in.Total.Minor > 0 && pr.Total > in.Total.Minor {
			// what the channel took off beyond the cancelled items (a partial refund, an order discount) is a discount
			if p2, err := price(discount + pr.Total - in.Total.Minor); err == nil && p2.Total < pr.Total {
				pr, totalChanged = p2, true
			}
		}
		if !linesChanged && !totalChanged {
			return nil, nil
		}
		applyPricing(o, priced{pricing: pr})
		changed := []string{"total"}
		if linesChanged {
			changed = []string{"lines", "total"}
			// the stock of the removed quantities is released: the reservation is made again (no expiry, as at import)
			if o.ReservationStatus == ResActive || o.ReservationStatus == ResAdopted {
				if err := s.releaseReservation(tctx, tx, tenantID, o); err != nil {
					return nil, err
				}
				o.ReservationRef, o.ReservationStatus = "", ResNone
				if rl := reserveLines(o); len(rl) > 0 {
					inv, err := s.inventory()
					if err != nil {
						return nil, err
					}
					ref := fmt.Sprintf("%s:r%d", reservationRefFor(o.ID), o.Version+1)
					rerr := db.Savepoint(tctx, tx, func() error {
						res, err := inv.Reserve(tctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: rl, TTL: 0})
						if err == nil && res.Ref != "" {
							ref = res.Ref
						}
						return err
					})
					switch {
					case rerr == nil:
						o.ReservationRef, o.ReservationStatus = ref, ResActive
					case apperr.HasCode(rerr, contracts.ErrInsufficientStock.Code):
						// left without stock: mutate marks it awaiting its stock (HasPreOrder, BUG-1014)
						s.d.Log.Warn("sales: reduced marketplace order could not be reserved again", "order", o.Number)
					default:
						return nil, rerr
					}
				}
			}
		}
		return changed, nil
	})
}
