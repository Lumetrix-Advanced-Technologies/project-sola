package pulse

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// --- applying events ----------------------------------------------------------------------------

// projectOrderEvent applies one order event.
func (s *service) projectOrderEvent(ctx context.Context, tenantID uuid.UUID, f orderFacts) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	f, err = toReporting(f, cfg)
	if err != nil {
		return err
	}
	var catalog *int64
	if _, complete := linesCost(f.Lines, f.LinesTruncated); !complete && f.Status == "delivered" {
		catalog = s.catalogCost(ctx, tenantID, f.Lines)
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.mutateOrder(ctx, tx, tenantID, f.OrderID, cfg, true, func(r *econRow, isNew bool) error {
			if isNew {
				r.CreatedAt = f.CreatedAt
				r.Currency = cfg.ReportingCurrency
			}
			mergeFacts(r, f)
			if catalog != nil && !r.LinesCostComplete {
				r.CatalogCostMinor = catalog
			}
			return nil
		})
	})
	if err == nil {
		s.projected.WithLabelValues(orDash(f.Status)).Inc()
		s.ensureAdsSync(ctx, tenantID, cfg)
	}
	return err
}

func orDash(s string) string {
	if s == "" {
		return "amended"
	}
	return s
}

// toReporting converts an order's amounts into the reporting currency (BDT unless configured otherwise).
func toReporting(f orderFacts, cfg Settings) (orderFacts, error) {
	if f.Currency == "" || f.Currency == cfg.ReportingCurrency {
		f.Currency = cfg.ReportingCurrency
		return f, nil
	}
	conv := func(v int64) (int64, error) { return ConvertToBase(v, f.Currency, cfg.ReportingCurrency, cfg.FXRates) }
	var err error
	for _, p := range []*int64{&f.TotalMinor, &f.TaxMinor, &f.DeliveryChargeMinor, &f.DiscountMinor, &f.PrepaidMinor} {
		if *p, err = conv(*p); err != nil {
			return f, err
		}
	}
	if f.CODCollectedMinor != nil {
		v, err := conv(*f.CODCollectedMinor)
		if err != nil {
			return f, err
		}
		f.CODCollectedMinor = &v
	}
	lines := make([]factLine, len(f.Lines))
	for i, l := range f.Lines {
		if l.UnitCostMinor != nil {
			v, err := conv(*l.UnitCostMinor)
			if err != nil {
				return f, err
			}
			l.UnitCostMinor = &v
		}
		if l.LineTotal, err = conv(l.LineTotal); err != nil {
			return f, err
		}
		lines[i] = l
	}
	f.Lines = lines
	f.Currency = cfg.ReportingCurrency
	return f, nil
}

// catalogCost is the fallback cost of goods: Σ current moving-average unit cost x qty (nil when the catalog
// is unavailable or any product is unknown).
func (s *service) catalogCost(ctx context.Context, tenantID uuid.UUID, lines []factLine) *int64 {
	if len(lines) == 0 {
		return nil
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil
	}
	var total int64
	for _, l := range lines {
		var unit int64
		if l.UnitCostMinor != nil {
			unit = *l.UnitCostMinor
		} else {
			c, err := cat.UnitCost(ctx, tenantID, l.ProductID)
			if err != nil {
				return nil
			}
			unit = c.Minor
		}
		q, err := parseQty(l.Qty)
		if err != nil {
			return nil
		}
		total += mulQty(q, unit)
	}
	return &total
}

// costUpdate is what a shield event tells pulse about an order's cost.
type costUpdate struct {
	Courier         string
	ForwardFee      *int64
	ForwardRank     int
	ReturnFee       *int64
	CODFee          *int64
	CODCollected    *int64
	AdvancePaid     map[string]int64
	AdvanceRefunded map[string]int64
	Online          map[string]onlineFact // payments attempt id → cumulative report
}

// mergeCosts applies u to c: a better forward-fee source replaces a weaker one (never the reverse); fees are
// replaced by the latest report of the same rank; advances are keyed by advance-fee id (idempotent).
func mergeCosts(c *costRow, u costUpdate) {
	if u.Courier != "" {
		c.Courier = u.Courier
	}
	if u.ForwardFee != nil && u.ForwardRank >= c.ForwardFeeRank {
		v := *u.ForwardFee
		c.ForwardFeeMinor, c.ForwardFeeRank = &v, u.ForwardRank
	}
	if u.ReturnFee != nil {
		v := *u.ReturnFee
		c.ReturnFeeMinor = &v
	}
	if u.CODFee != nil {
		v := *u.CODFee
		c.CODFeeMinor = &v
	}
	if c.Advances == nil {
		c.Advances = map[string]int64{}
	}
	if c.AdvanceRefunds == nil {
		c.AdvanceRefunds = map[string]int64{}
	}
	for k, v := range u.AdvancePaid {
		c.Advances[k] = v
	}
	for k, v := range u.AdvanceRefunded {
		// refunded so far: it only grows, so a redelivered or late earlier refund never lowers it
		c.AdvanceRefunds[k] = max(c.AdvanceRefunds[k], v)
	}
	if c.Online == nil {
		c.Online = map[string]onlineFact{}
	}
	for k, v := range u.Online {
		cur := c.Online[k]
		if v.Provider != "" {
			cur.Provider = v.Provider
		}
		cur.Captured, cur.Refunded, cur.Lost = max(cur.Captured, v.Captured), max(cur.Refunded, v.Refunded), cur.Lost+v.Lost
		if v.Fee != nil {
			f := *v.Fee
			cur.Fee = &f
		}
		c.Online[k] = cur
	}
}

// applyCostUpdate stores shield's cost facts and re-derives the order (when pulse already knows it; otherwise the
// facts wait in order_costs until the order's own events arrive).
func (s *service) applyCostUpdate(ctx context.Context, tenantID, orderID uuid.UUID, u costUpdate, at time.Time) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockOrder(ctx, tx, tenantID, orderID); err != nil {
			return err
		}
		c, ok, err := s.st.costs(ctx, tx, orderID)
		if err != nil {
			return err
		}
		if !ok {
			c = costRow{ID: ids.New(), TenantID: tenantID, OrderID: orderID}
		}
		mergeCosts(&c, u)
		c.UpdatedAt = s.now()
		if err := s.st.saveCosts(ctx, tx, &c); err != nil {
			return err
		}
		return s.mutateOrder(ctx, tx, tenantID, orderID, cfg, false, func(r *econRow, _ bool) error {
			if u.CODCollected != nil {
				r.CODCollectedMinor = u.CODCollected
			}
			return nil
		})
	})
}

// applyStockMove records one stock operation of an order and re-derives its cost of goods.
func (s *service) applyStockMove(ctx context.Context, tenantID uuid.UUID, m stockMove) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockOrder(ctx, tx, tenantID, m.OrderID); err != nil {
			return err
		}
		if err := s.st.saveStockMove(ctx, tx, tenantID, m); err != nil {
			return err
		}
		return s.mutateOrder(ctx, tx, tenantID, m.OrderID, cfg, false, nil)
	})
}

// recordConversation stores a conversation (funnel top) and, for ad conversations, the touch that can earn orders.
func (s *service) recordConversation(ctx context.Context, tenantID uuid.UUID, c conversation, touch bool) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var orders []uuid.UUID
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertConversation(ctx, tx, tenantID, c, cfg.Zone()); err != nil {
			return err
		}
		if err := s.markDirty(ctx, tx, tenantID, []string{dayOf(c.StartedAt, cfg.Zone())}); err != nil {
			return err
		}
		if !touch {
			return nil
		}
		t := touchRow{ConversationID: c.ConversationID, ContactID: c.ContactID, Channel: c.Channel, AdRef: c.AdRef,
			CampaignRef: c.CampaignRef, Source: "ad", TouchedAt: c.StartedAt}
		if err := s.st.insertTouch(ctx, tx, tenantID, t); err != nil {
			return err
		}
		// the orders the new touch could earn (events race: the touch may arrive after the order)
		var err error
		orders, err = s.st.ordersForTouch(ctx, tx, c.ConversationID, c.ContactID, c.StartedAt.Add(-touchGrace), c.StartedAt.Add(cfg.AttributionWindow()), 50)
		return err
	}); err != nil {
		return err
	}
	// re-evaluated once the touch is committed, one order per transaction (a redelivery repeats this idempotently)
	return s.mutateEach(ctx, tenantID, cfg, orders)
}

// mutateEach re-derives orders one transaction each, so no transaction holds the locks of two orders and every
// transaction takes its locks in the global order (store.go; BUG-0113). It stops at the first error.
func (s *service) mutateEach(ctx context.Context, tenantID uuid.UUID, cfg Settings, orders []uuid.UUID) error {
	for _, id := range orders {
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			return s.mutateOrder(ctx, tx, tenantID, id, cfg, false, nil)
		}); err != nil {
			return err
		}
	}
	return nil
}

// linkOrderConversation records which conversation produced an order (closer.conversation.closed, outcome ordered).
func (s *service) linkOrderConversation(ctx context.Context, tenantID, orderID, conversationID uuid.UUID) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.mutateOrder(ctx, tx, tenantID, orderID, cfg, false, func(r *econRow, _ bool) error {
			if r.ConversationID == nil {
				r.ConversationID = &conversationID
			}
			return nil
		})
	})
}

// recordCart stores a checkout link (funnel step between conversation and order).
func (s *service) recordCart(ctx context.Context, tenantID uuid.UUID, c cart) error {
	loc, err := s.dayZone(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertCart(ctx, tx, tenantID, c, loc); err != nil {
			return err
		}
		return s.markDirty(ctx, tx, tenantID, []string{dayOf(c.IssuedAt, loc)})
	})
}
