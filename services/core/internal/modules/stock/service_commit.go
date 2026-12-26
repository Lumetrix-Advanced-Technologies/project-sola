package stock

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Release frees an active reservation. Released/expired → no-op; committed → 409; unknown → 404.
func (s *service) Release(ctx context.Context, tenantID uuid.UUID, ref, reason string) (Reservation, error) {
	if reason == "" {
		reason = "released"
	}
	return s.endActive(ctx, tenantID, ref, contracts.ReservationReleased, reason)
}

// ExpireReservation ends an active reservation as expired (reason ttl_elapsed) for the owner of its lifetime, as
// expireOne does at the TTL, but without waiting for stock's own clock (contracts.ReservationExpirer): live expires a
// lock's reservation when the lock's time is up, and both jobs are due at the same moment (BUG-0561: the end state
// used to depend on which ran first). Released/expired → no-op; committed → 409; unknown → 404.
func (s *service) ExpireReservation(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	return s.endActive(ctx, tenantID, ref, contracts.ReservationExpired, "ttl_elapsed")
}

// endActive ends the active reservation ref in state (released | expired) with reason. Released/expired → no-op
// (returned as they are); committed → 409 reservation_not_active; unknown → 404.
func (s *service) endActive(ctx context.Context, tenantID uuid.UUID, ref, state, reason string) (Reservation, error) {
	var out Reservation
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), true)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		switch r.State {
		case contracts.ReservationReleased, contracts.ReservationExpired:
			return nil
		case contracts.ReservationCommitted:
			return contracts.ErrReservationNotActive.WithMessage("reservation %q is committed (dispatched)", ref)
		}
		out, err = s.endReservation(ctx, tx, tenantID, r, state, reason)
		return err
	})
	return out, err
}

// endReservation releases the held quantities and sets the final state (released | expired).
func (s *service) endReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Reservation, state, reason string) (Reservation, error) {
	now := s.now()
	var pids []uuid.UUID
	deltas := map[uuid.UUID]qty.Qty{}
	for _, l := range r.Lines {
		if l.QuantID != nil {
			pids = append(pids, l.ProductID)
			deltas[*l.QuantID] = deltas[*l.QuantID].Sub(l.Qty)
		}
	}
	if len(pids) > 0 {
		// Lock EVERY quant of the products (a superset of the held ones), not just the held ones: callers release and
		// re-reserve in one transaction (sales re-reservation, live pinning), and the re-reserve then locks the
		// products' quants in other locations/warehouses too — taking those after the held ones would invert the
		// ascending lock order against a concurrent Reserve of the same product and deadlock.
		if err := s.st.lockProductQuants(ctx, tx, uniq(pids)); err != nil {
			return r, err
		}
		if err := s.st.addReserved(ctx, tx, deltas, now); err != nil {
			return r, err
		}
	}
	if err := s.st.setReservationState(ctx, tx, r.ID, state, reason, nil, now); err != nil {
		return r, err
	}
	typ := EvtReservationRelease
	if state == contracts.ReservationExpired {
		typ = EvtReservationExpired
		inc(s.expiredTotal)
	}
	if err := s.publish(ctx, tx, tenantID, typ, r.ID.String(), reservationStateEvent{ReservationID: r.ID, Ref: r.Ref, Reason: reason}); err != nil {
		return r, err
	}
	r.State, r.ReleaseReason, r.ReleasedAt, r.UpdatedAt = state, reason, &now, now
	return r, nil
}

// Commit turns an active reservation into done outgoing moves (internal → customer), one operation per
// warehouse, decrementing on-hand and reserved. Committed → no-op; released → 409 reservation_not_active;
// expired → 409 reservation_expired.
func (s *service) Commit(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Reservation{}, err
	}
	var out Reservation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), true)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		switch r.State {
		case contracts.ReservationCommitted:
			return nil
		case contracts.ReservationReleased:
			return contracts.ErrReservationNotActive.WithMessage("reservation %q was released", ref)
		case contracts.ReservationExpired:
			return contracts.ErrReservationExpired.WithMessage("reservation %q expired before it was committed", ref)
		}
		if r.AllowNegative { // reserved past the stock: the outgoing moves may take the quants below zero too
			cfg.AllowNegativeStock = true
		}
		out, err = s.commitLocked(ctx, tx, tenantID, cfg, r)
		return err
	})
	return out, err
}

func (s *service) commitLocked(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, r Reservation) (Reservation, error) {
	customers, err := s.virtualLocation(ctx, tx, tenantID, LocCodeCustomers)
	if err != nil {
		return r, err
	}
	pids := make([]uuid.UUID, 0, len(r.Lines))
	locIDs := map[uuid.UUID]bool{}
	for _, l := range r.Lines {
		pids = append(pids, l.ProductID)
		if l.LocationID != nil {
			locIDs[*l.LocationID] = true
		}
	}
	products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
	if err != nil {
		return r, err
	}
	locs := map[uuid.UUID]Location{}
	for id := range locIDs {
		l, err := s.st.getLocation(ctx, tx, id)
		if err != nil {
			return r, err
		}
		locs[id] = l
	}
	// the reserved quants are locked by applyMoves (one ascending pass over everything the commit touches)
	// one operation per warehouse
	var whOrder []uuid.UUID
	byWH := map[uuid.UUID][]plannedMove{}
	for _, l := range r.Lines {
		p := products[l.ProductID]
		if l.LocationID == nil {
			continue
		}
		mv := plannedMove{product: p, from: locs[*l.LocationID], to: customers, consumeReserved: l.QuantID != nil, quantID: l.QuantID,
			Move: Move{ProductID: p.ID, SKU: p.SKU, Qty: l.Qty, Kind: OpOutgoing, LotID: l.LotID, UnitCostMinor: p.CostMinor,
				Currency: p.Currency}}
		if _, ok := byWH[l.WarehouseID]; !ok {
			whOrder = append(whOrder, l.WarehouseID)
		}
		byWH[l.WarehouseID] = append(byWH[l.WarehouseID], mv)
	}
	var opIDs []uuid.UUID
	var firstMove *uuid.UUID
	var evts []moveCompletedEvent
	for _, wid := range whOrder {
		w := wid
		op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpOutgoing, Ref: r.Ref, WarehouseID: &w,
			ReservationID: &r.ID, IdemKey: fmt.Sprintf("commit:%s:%s", r.ID, wid), CreatedBy: "system:stock",
			deferEvents: &evts}, byWH[wid])
		if err != nil {
			return r, err
		}
		opIDs = append(opIDs, op.ID)
		if firstMove == nil && len(op.Moves) > 0 {
			id := op.Moves[0].ID
			firstMove = &id
		}
	}
	if err := s.publishMerged(ctx, tx, tenantID, evts); err != nil { // one valued move per reservation
		return r, err
	}
	now := s.now()
	var opID *uuid.UUID
	if len(opIDs) > 0 {
		opID = &opIDs[0]
	}
	if err := s.st.setReservationState(ctx, tx, r.ID, contracts.ReservationCommitted, "", opID, now); err != nil {
		return r, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtReservationCommit, r.ID.String(), reservationStateEvent{ReservationID: r.ID,
		Ref: r.Ref, MoveID: firstMove, OperationIDs: nonNil(opIDs)}); err != nil {
		return r, err
	}
	if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
		return r, err
	}
	r.State, r.CommittedOperationID, r.CommittedAt, r.UpdatedAt = contracts.ReservationCommitted, opID, &now, now
	return r, nil
}

// expireDue expires active reservations whose TTL elapsed (oldest first, at most limit). Each reservation is
// expired in its own transaction so one failure does not block the rest.
func (s *service) expireDue(ctx context.Context, tenantID uuid.UUID, limit int) (int, error) {
	var refs []string
	now := s.now()
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		refs, err = s.st.dueReservationRefs(ctx, tx, now, limit)
		return err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ref := range refs {
		ok, err := s.expireOne(ctx, tenantID, ref)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// expireOne expires ref if it is still active and due (idempotent).
func (s *service) expireOne(ctx context.Context, tenantID uuid.UUID, ref string) (bool, error) {
	expired := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, ref, true)
		if err != nil || !found {
			return err
		}
		if r.State != contracts.ReservationActive || r.ExpiresAt == nil || r.ExpiresAt.After(s.now()) {
			return nil
		}
		_, err = s.endReservation(ctx, tx, tenantID, r, contracts.ReservationExpired, "ttl_elapsed")
		expired = err == nil
		return err
	})
	return expired, err
}

// GetReservation returns a reservation by ref.
func (s *service) GetReservationByRef(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	var out Reservation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), false)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		return nil
	})
	return out, err
}

func (s *service) GetReservation(ctx context.Context, tenantID, id uuid.UUID) (Reservation, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Reservation, error) {
		return s.st.reservationByID(ctx, tx, id, false)
	})
}

func (s *service) ListReservations(ctx context.Context, tenantID uuid.UUID, f ReservationFilter, after *opCursor, limit int) ([]Reservation, error) {
	var out []Reservation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listReservations(ctx, tx, f, after, limit); err != nil {
			return err
		}
		ids := make([]uuid.UUID, 0, len(out))
		for _, r := range out {
			ids = append(ids, r.ID)
		}
		lines, err := s.st.linesFor(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Lines = nonNil(lines[out[i].ID])
		}
		return nil
	})
	return out, err
}

// returnReservation books the goods of a committed reservation back into stock (customer → the location they
// left from) at the outgoing cost, once per reservation (sales.order.refused / returned).
func (s *service) returnReservation(ctx context.Context, tenantID uuid.UUID, ref, reason string) (*Operation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out *Operation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, ref, true)
		if err != nil || !found {
			return err
		}
		if r.State != contracts.ReservationCommitted || r.ReturnedOperationID != nil {
			return nil
		}
		outgoing, err := s.st.listMoves(ctx, tx, MoveFilter{Ref: r.Ref, Kind: OpOutgoing, State: StateDone}, nil, 1000)
		if err != nil {
			return err
		}
		customers, err := s.virtualLocation(ctx, tx, tenantID, LocCodeCustomers)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(outgoing))
		for _, m := range outgoing {
			pids = append(pids, m.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
		if err != nil {
			return err
		}
		var whOrder []uuid.UUID
		byWH := map[uuid.UUID][]plannedMove{}
		for _, m := range outgoing {
			if m.FromLocationID == customers.ID {
				continue
			}
			to, err := s.st.getLocation(ctx, tx, m.FromLocationID)
			if err != nil {
				return err
			}
			if to.ArchivedAt != nil && to.WarehouseID != nil {
				if to, err = s.st.primaryLocation(ctx, tx, *to.WarehouseID); err != nil {
					return err
				}
			}
			wid := deref(to.WarehouseID, uuid.Nil)
			if _, ok := byWH[wid]; !ok {
				whOrder = append(whOrder, wid)
			}
			byWH[wid] = append(byWH[wid], plannedMove{product: products[m.ProductID], from: customers, to: to,
				Move: Move{ProductID: m.ProductID, SKU: m.SKU, Qty: m.Qty, Kind: OpReturn, LotID: m.LotID,
					UnitCostMinor: m.UnitCostMinor, Currency: m.Currency}})
		}
		var first *uuid.UUID
		var evts []moveCompletedEvent
		for _, wid := range whOrder {
			w := wid
			op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpReturn, Ref: r.Ref, Note: reason, WarehouseID: &w,
				ReservationID: &r.ID, IdemKey: fmt.Sprintf("return:%s:%s", r.ID, wid), CreatedBy: "system:stock",
				deferEvents: &evts}, byWH[wid])
			if err != nil {
				return err
			}
			if first == nil {
				first = &op.ID
				out = &op
			}
		}
		if first == nil {
			return nil
		}
		if err := s.publishMerged(ctx, tx, tenantID, evts); err != nil {
			return err
		}
		return s.st.setReservationReturned(ctx, tx, r.ID, *first, s.now())
	})
	return out, err
}
