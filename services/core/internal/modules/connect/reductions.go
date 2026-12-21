package connect

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// A channel that lowers an order after it was imported (2026-12-05 review, money lens): items it cancelled while the
// rest still ships (Daraz drops them from the order's lines and total), an order edited or partly refunded on it
// (Shopify / WooCommerce / Whop report what they paid back, ExternalOrder.Refunded). Before, only full refunds and
// cancellations were applied: a cancelled item stayed reserved and was committed at dispatch (on-hand down, COGS
// booked), and the sale, its invoice, the recorded payment and the clearing account kept the old total — a partial
// refund's money stayed in the clearing account for good.
//
// What the channel still owes for the order is owed = min(total now, total imported − refunded so far); what it took
// off is reduced = total imported − owed. The part not applied yet (reduced − order_links.reduced_minor) is applied:
//
//  1. money   the recorded channel payment is refunded by it (books PaymentRefunds: Dr customer advances or the
//             receivable / Cr the connection's clearing account), idempotently per cumulative reduction; a later
//             payout's refund line (or its lower sale line) then clears the clearing account
//  2. revenue before dispatch the sales order is lowered (MarketplaceOrderReducer: cancelled lines leave and their
//             stock is released, the rest becomes discount); after dispatch its invoice is credited (books
//             OrderCredits; retried by the status sync until the dispatch has invoiced it)
//  3. the link records the cumulative reduction (reduced_minor); the clearing view counts total − fee − reduced
//
// A channel that raises an order is not followed (never seen in practice); cancelled and refunded orders take the
// full path (status sync, refundChannelMoney).

// channelPaid reports whether the channel collected the order's money (paid, or paid and partly refunded since).
func channelPaid(o commerce.ExternalOrder) bool {
	return o.PlatformCollected && (o.PaymentStatus == commerce.PaymentPaid || o.PaymentStatus == commerce.PaymentPartRef)
}

// channelOwed is what the channel still owes for an order imported at total (see above).
func channelOwed(total int64, o commerce.ExternalOrder) int64 {
	owed := total - max(o.Refunded.Minor, 0)
	if o.Total.Minor > 0 {
		owed = min(owed, o.Total.Minor)
	}
	return max(owed, 0)
}

func (s *service) applyChannelReduction(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) error {
	if o.Status == commerce.OrderCancelled || o.Status == commerce.OrderRefunded || o.PaymentStatus == commerce.PaymentRefunded {
		return nil
	}
	var link OrderLink
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, ok, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false)
		return err
	}); err != nil || !ok || link.OrderID == nil || link.TotalMinor <= 0 {
		return err
	}
	if link.Currency != "" && o.Currency != "" && !strings.EqualFold(link.Currency, o.Currency) {
		return nil
	}
	owed := channelOwed(link.TotalMinor, o)
	reduced := link.TotalMinor - owed
	if reduced <= link.ReducedMinor {
		return nil
	}
	delta := reduced - link.ReducedMinor
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return err
	}
	cur, err := orders.GetOrder(ctx, tid, *link.OrderID)
	if err != nil {
		return err
	}
	switch cur.Status {
	case contracts.StatusCancelled, contracts.StatusReturned, contracts.StatusRefused:
		return nil // closed without a sale: credited in full and its money refunded by the full path
	}
	amount := func(v int64) money.Amount { return money.New(v, orDefault(link.Currency, o.Currency)) }
	reason := cleanText(fmt.Sprintf("lowered by %s on %s (order %s)", amount(delta).Format(), c.Platform, orDefault(o.Number, o.ExternalID)), 300)
	at := orTime(o.UpdatedAt, s.now())
	pref := linkPaymentRef(c, link)
	key := fmt.Sprintf("%s:reduced:%d", pref, reduced)
	if len(key) > 200 {
		key = fmt.Sprintf("reduced:%s:%d", digestHex([]byte(pref))[:40], reduced)
	}
	// 1. money: the channel no longer owes what it took off
	if link.PlatformCollected && link.PaymentRecorded {
		if rf, err := ports.Get[contracts.PaymentRefunds](s.d.Ports); err == nil {
			if _, err := rf.RefundRecordedPayment(ctx, tid, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: pref,
				Amount: amount(delta), RefundReference: key, RefundedAt: at, Reason: reason}); err != nil && !apperr.IsNotFound(err) {
				return err
			}
		}
	}
	// 2. revenue: the order before dispatch, its invoice after
	if cur.Status.PreDispatch() {
		if red, err := ports.Get[contracts.MarketplaceOrderReducer](s.d.Ports); err == nil {
			if _, err := red.ReduceImportedOrder(ctx, tid, *link.OrderID, contracts.ReduceImportInput{Lines: s.liveLines(ctx, tid, c, o),
				Total: amount(owed), Reason: reason}); err != nil {
				return err
			}
		}
	} else if cr, err := ports.Get[contracts.OrderCredits](s.d.Ports); err == nil {
		if _, err := cr.CreditOrder(ctx, tid, contracts.OrderCreditInput{OrderID: *link.OrderID, Amount: amount(delta), Reference: key,
			Reason: reason, CreditedAt: at}); err != nil {
			return err
		}
	}
	// 3. recorded (cumulative)
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET reduced_minor=$2, updated_at=$3 WHERE id=$1 AND reduced_minor < $2`,
			link.ID, reduced, now)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.audit(ctx, tx, "connect.order.reduced", "connect.order_link", link.ID.String(),
			map[string]any{"reduced_minor": link.ReducedMinor},
			map[string]any{"reduced_minor": reduced, "owed_minor": owed, "order_id": link.OrderID, "platform": c.Platform,
				"before_dispatch": cur.Status.PreDispatch()})
	})
}

// liveLines maps the channel's current lines to owletly products (linked listings only; read-only). nil when a line
// cannot be mapped: the order's lines then stay and only its total follows the channel.
func (s *service) liveLines(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) []contracts.ReduceLine {
	out := make([]contracts.ReduceLine, 0, len(o.Lines))
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		for _, l := range o.Lines {
			link, ok, err := linkByVariant(ctx, tx, c.ID, l.ExternalVariantID)
			if err != nil {
				return err
			}
			if !ok || link.Status != LinkLinked || link.ProductID == nil || l.Quantity <= 0 {
				return errSkip
			}
			out = append(out, contracts.ReduceLine{ProductID: *link.ProductID, Qty: qty.Int(l.Quantity)})
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}
