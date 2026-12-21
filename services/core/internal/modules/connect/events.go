package connect

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Consumed events: stock changes drive the debounced inventory push; sales dispatches push tracking back to the
// channel; product edits re-publish listings of connections whose catalog owletly leads.
const (
	EvReservationCreated  = "stock.reservation.created"
	EvReservationReleased = "stock.reservation.released"
	EvReservationExpired  = "stock.reservation.expired"
	EvMoveCompleted       = "stock.move.completed"
	EvProductUpdated      = "stock.product.updated"
	EvOrderDispatched     = "sales.order.dispatched"
	EvOrderTracking       = "sales.order.tracking_attached"
)

func consumedEvents() []string {
	return []string{EvReservationCreated, EvReservationReleased, EvReservationExpired, EvMoveCompleted, EvProductUpdated,
		EvOrderDispatched, EvOrderTracking}
}

func (m *Module) subscriptions() []events.Subscription {
	s := m.svc
	return []events.Subscription{
		{Name: "stock_changed", Types: []string{EvReservationCreated, EvReservationReleased, EvReservationExpired, EvMoveCompleted},
			Handler: s.onStockChanged},
		{Name: "product_updated", Types: []string{EvProductUpdated}, Handler: s.onProductUpdated},
		{Name: "order_shipped", Types: []string{EvOrderDispatched, EvOrderTracking}, Handler: s.onOrderShipped},
	}
}

type stockEvent struct {
	Ref   string `json:"ref"`
	Lines []struct {
		ProductID uuid.UUID  `json:"product_id"`
		VariantID *uuid.UUID `json:"variant_id"`
	} `json:"lines"`
}

// hasLinks reports cheaply whether the tenant has any linked listing (most tenants have none).
func (s *service) hasLinks(ctx context.Context, tid uuid.UUID) (bool, error) {
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.listing_links WHERE status = 'linked')`).Scan(&ok)
	})
	return ok, err
}

func (s *service) onStockChanged(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	if ok, err := s.hasLinks(ctx, e.TenantID); err != nil || !ok {
		return err
	}
	var d stockEvent
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	var pids []uuid.UUID
	for _, l := range d.Lines {
		pids = append(pids, l.ProductID)
		if l.VariantID != nil {
			pids = append(pids, *l.VariantID)
		}
	}
	if len(pids) == 0 && strings.TrimSpace(d.Ref) != "" && (e.Type == EvReservationReleased || e.Type == EvReservationExpired) {
		inv, err := ports.Get[contracts.Inventory](s.d.Ports)
		if err != nil {
			return nil
		}
		r, err := inv.GetReservation(ctx, e.TenantID, d.Ref)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		for _, l := range r.Lines {
			pids = append(pids, l.ProductID)
		}
	}
	return s.ProductsChanged(ctx, e.TenantID, pids)
}

func (s *service) onProductUpdated(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	var d struct {
		ProductID uuid.UUID `json:"product_id"`
		ID        uuid.UUID `json:"id"`
	}
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	pid := d.ProductID
	if pid == uuid.Nil {
		pid = d.ID
	}
	if pid == uuid.Nil {
		if id, err := uuid.Parse(e.Subject); err == nil {
			pid = id
		}
	}
	if pid == uuid.Nil {
		return nil
	}
	// re-publish on connections that lead from owletly and already list the product (price / title changes)
	var conns []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT l.connection_id FROM connect.listing_links l JOIN connect.connections c ON c.id = l.connection_id
			WHERE l.product_id = $1 AND l.status = 'linked' AND c.status = 'active' AND coalesce(c.settings->>'catalog_source','owletly') = 'owletly'
			  AND coalesce((c.settings->'sync'->>'catalog')::boolean, false) AND 'catalog.write' = ANY(c.capabilities)`, pid)
		if err != nil {
			return err
		}
		conns, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil || len(conns) == 0 {
		return err
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		for _, cid := range conns {
			if err := s.enqueue(ctx, tx, e.TenantID, JobPushCatalog, connJob{ConnectionID: cid, Trigger: TriggerEvent, ProductIDs: []uuid.UUID{pid}},
				"connect:publish:"+cid.String()+":"+pid.String(), s.now().Add(s.catalogDebounce())); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *service) catalogDebounce() time.Duration { return 30 * time.Second }

func (s *service) onOrderShipped(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	var d struct {
		OrderID    uuid.UUID         `json:"order_id"`
		Channel    contracts.Channel `json:"channel"`
		Courier    *string           `json:"courier"`
		TrackingID *string           `json:"tracking_id"`
	}
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	if d.Channel != contracts.ChannelMarketplace || d.OrderID == uuid.Nil || d.TrackingID == nil || *d.TrackingID == "" {
		return nil
	}
	courier := ""
	if d.Courier != nil {
		courier = *d.Courier
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		// owed to the channel until pushed: a skipped or failed push is caught up by the tick (PushFulfillment)
		due, err := markFulfillmentDue(ctx, tx, d.OrderID, s.now())
		if err != nil || !due {
			return err // not a channel order owletly ships (or already pushed)
		}
		return s.enqueue(ctx, tx, e.TenantID, JobPushFulfillment, map[string]any{"order_id": d.OrderID, "courier": courier, "tracking": *d.TrackingID},
			"connect:fulfil:"+d.OrderID.String(), s.now())
	})
}
