package sales

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Reserving an imported order recorded without stock (added 2026-12-07 for connect, additive; P2g NEW-10). When two
// channels sold the last unit, the import that reached owletly second is recorded without a reservation (Oversold).
// If the deterministic tie-break (connect) makes it the winner, the other order is cancelled — releasing its unit —
// and connect asks sales to hold the freed stock for the winner at once, so no third channel takes it before
// dispatch. Idempotent: an order that already holds an active reservation is returned unchanged.

type marketplaceReservePort struct{ s *service }

var _ contracts.MarketplaceReservations = marketplaceReservePort{}

func (p marketplaceReservePort) ReserveImportedOrder(ctx context.Context, tenantID, orderID uuid.UUID) (contracts.OrderSnapshot, error) {
	s := p.s
	var o Order
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if o, err = s.st.getOrder(tctx, tx, orderID, true); err != nil {
			return err
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		if o.Source.Marketplace == nil {
			return apperr.Unprocessable("not_marketplace", "only orders imported from a sales channel are reserved this way")
		}
		if !o.Status.PreDispatch() {
			return apperr.Conflict("order_not_open", "the order is "+string(o.Status))
		}
		if o.ReservationRef != "" && (o.ReservationStatus == ResActive || o.ReservationStatus == ResAdopted) {
			return nil
		}
		lines := reserveLines(&o)
		if len(lines) == 0 {
			return nil
		}
		inv, err := s.inventory()
		if err != nil {
			return err
		}
		ref := fmt.Sprintf("%s:r%d", reservationRefFor(o.ID), o.Version+1)
		if err := db.Savepoint(tctx, tx, func() error {
			res, err := inv.Reserve(tctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: 0})
			if err == nil && res.Ref != "" {
				ref = res.Ref
			}
			return err
		}); err != nil {
			return err
		}
		o.ReservationRef, o.ReservationStatus, o.UpdatedAt = ref, ResActive, s.now()
		// stock is held now: only a line of its own makes it a pre-order (an oversold import was marked one; BUG-1014)
		o.syncPreOrder()
		if err := s.st.updateOrder(tctx, tx, &o); err != nil {
			return err
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.reserved", Resource: "sales.order", ResourceID: o.ID.String(),
			After: map[string]any{"reservation_ref": ref, "reason": "won the last unit"}, At: s.now()})
	})
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	full, err := s.get(ctx, tenantID, orderID)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&full, false, 0), nil
}
