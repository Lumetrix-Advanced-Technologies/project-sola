package live

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Event consumers. Delivery is at-least-once and unordered (event catalog §1), so every handler is idempotent
// (state checks on the claim row, taken FOR UPDATE) and tolerates the order cancelled → pending_verification.

func (s *service) subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "convert_lock", Types: []string{EvOrderPendingVerification}, Handler: s.onOrderPending},
		{Name: "cancel_lock", Types: []string{EvOrderCancelled}, Handler: s.onOrderCancelled},
		{Name: "sync_lock", Types: []string{EvReservationExpired, EvReservationReleased}, Handler: s.onReservationEnded},
		{Name: "repoint_contact", Types: []string{EvContactMerged}, Handler: s.onContactMerged},
	}
}

// orderEvent is the part of sales' OrderEvent (event catalog §3.5) live reads.
type orderEvent struct {
	OrderID        uuid.UUID  `json:"order_id"`
	Number         string     `json:"number"`
	ContactID      *uuid.UUID `json:"contact_id"`
	Currency       string     `json:"currency"`
	TotalMinor     int64      `json:"total_minor"`
	ReservationRef *string    `json:"reservation_ref"`
	ConfirmedAt    *time.Time `json:"confirmed_at"`
	Seeded         bool       `json:"seeded"`
	Lines          []struct {
		ProductID uuid.UUID  `json:"product_id"`
		VariantID *uuid.UUID `json:"variant_id"`
	} `json:"lines"`
	Snapshot struct {
		Source contracts.OrderSource `json:"source"`
		Status contracts.OrderStatus `json:"status"`
	} `json:"snapshot"`
}

func decodeOrPermanent(e events.Event, dst any) error {
	if err := e.Decode(dst); err != nil {
		return events.Permanent(err)
	}
	return nil
}

// onOrderPending converts the claims an order was placed for (live__convert_lock).
//
//   - The order adopted the claim's reservation (reservation_ref "live:<comment_id>", the checkout path): the
//     claim becomes ordered and the reservation is pinned (TTL removed) so the lock can never lapse under the
//     order; stock is held exactly once, by the same reservation, from the comment to dispatch.
//   - The order was taken for the live session some other way (staff order with source.live_session_id and
//     its own reservation "order:<id>"): the viewer's open claims of the ordered products become ordered and
//     their live reservations are released in the same transaction, so stock is never held twice.
func (s *service) onOrderPending(ctx context.Context, e events.Event) error {
	var o orderEvent
	if err := decodeOrPermanent(e, &o); err != nil {
		return err
	}
	if o.OrderID == uuid.Nil || o.Seeded {
		return nil
	}
	ref := ""
	if o.ReservationRef != nil {
		ref = *o.ReservationRef
	}
	sessionID := o.Snapshot.Source.LiveSessionID
	if !IsLiveRef(ref) && (sessionID == nil || o.ContactID == nil) {
		return nil // not a live order
	}
	total := money.New(o.TotalMinor, o.Currency)
	// the order may already be cancelled (cancelled delivered first): never pin a lock for a dead order
	cancelled := false
	if orders, ok := s.orders(); ok {
		if cur, err := orders.GetOrder(ctx, e.TenantID, o.OrderID); err == nil {
			cancelled = cur.Status == contracts.StatusCancelled
			total = cur.Totals.Total
		}
	}
	var touched []uuid.UUID
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if IsLiveRef(ref) {
			c, ok, err := s.st.claimByRef(ctx, tx, ref, true)
			if err != nil || !ok {
				return err
			}
			touched = append(touched, c.SessionID)
			if cancelled {
				return s.cancelTx(ctx, tx, &c, o.OrderID, o.Number)
			}
			return s.convertTx(tctx, tx, e.TenantID, &c, o.OrderID, o.Number, total, o.ConfirmedAt, "adopted")
		}
		claims, err := s.st.sessionClaimsForContacts(ctx, tx, *sessionID, []uuid.UUID{*o.ContactID})
		if err != nil {
			return err
		}
		products := map[uuid.UUID]bool{}
		for _, l := range o.Lines {
			products[l.ProductID] = true
			if l.VariantID != nil {
				products[*l.VariantID] = true
			}
		}
		inv, ierr := s.inventory()
		for i := range claims {
			c := &claims[i]
			if !products[c.ProductID] {
				continue
			}
			touched = append(touched, c.SessionID)
			if cancelled {
				if err := s.cancelTx(ctx, tx, c, o.OrderID, o.Number); err != nil {
					return err
				}
				continue
			}
			if c.Status == ClaimLocked && ierr == nil {
				// the order holds its own reservation: drop the claim's hold in the same transaction
				rerr := db.Savepoint(tctx, tx, func() error { return inv.Release(tctx, e.TenantID, c.ReservationRef) })
				if rerr != nil && !apperr.IsNotFound(rerr) && !apperr.HasCode(rerr, "reservation_not_active") {
					return rerr
				}
				c.Status = ClaimReleased // convertTx moves released → ordered without pinning
			}
			if err := s.convertTx(tctx, tx, e.TenantID, c, o.OrderID, o.Number, total, o.ConfirmedAt, "session_order"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, sid := range touched {
		s.bus.notify(e.TenantID, sid)
	}
	return nil
}

// cancelTx marks a claim whose order was cancelled (sales released the adopted reservation itself).
func (s *service) cancelTx(ctx context.Context, tx pgx.Tx, c *Claim, orderID uuid.UUID, number string) error {
	if c.Status == ClaimCancelled {
		return nil
	}
	if c.Status == ClaimLocked {
		// an order adopted the lock and was cancelled before live heard of it: the stock went back with it
		c.Status = ClaimReleased
	}
	if !CanTransitionClaim(c.Status, ClaimCancelled) {
		return nil
	}
	now := s.now()
	oid := orderID
	c.Status, c.CancelledAt, c.CheckoutURL, c.UpdatedAt = ClaimCancelled, &now, "", now
	if c.OrderID == nil {
		c.OrderID, c.OrderNumber = &oid, number
	}
	inc(s.m.claims, ClaimCancelled)
	return s.st.updateClaim(ctx, tx, *c)
}

// onOrderCancelled marks the claims of a cancelled order (live__cancel_lock).
func (s *service) onOrderCancelled(ctx context.Context, e events.Event) error {
	var o orderEvent
	if err := decodeOrPermanent(e, &o); err != nil {
		return err
	}
	if o.OrderID == uuid.Nil {
		return nil
	}
	var touched []uuid.UUID
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		claims, err := s.st.claimsOfOrder(ctx, tx, o.OrderID)
		if err != nil {
			return err
		}
		if len(claims) == 0 && o.ReservationRef != nil && IsLiveRef(*o.ReservationRef) {
			// cancelled before the conversion arrived: the claim still says locked
			c, ok, err := s.st.claimByRef(ctx, tx, *o.ReservationRef, true)
			if err != nil {
				return err
			}
			if ok {
				claims = append(claims, c)
			}
		}
		for i := range claims {
			touched = append(touched, claims[i].SessionID)
			if err := s.cancelTx(ctx, tx, &claims[i], o.OrderID, o.Number); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, sid := range touched {
		s.bus.notify(e.TenantID, sid)
	}
	return nil
}

// onReservationEnded keeps a claim in step with its reservation when stock ended it (live__sync_lock): stock's
// own TTL sweep expired it, or someone released it outside live.
func (s *service) onReservationEnded(ctx context.Context, e events.Event) error {
	var p struct {
		Ref    string `json:"ref"`
		Reason string `json:"reason"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	if !IsLiveRef(p.Ref) {
		return nil
	}
	var sessionID uuid.UUID
	ended := ""
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		c, ok, err := s.st.claimByRef(ctx, tx, p.Ref, true)
		if err != nil || !ok {
			return err
		}
		sessionID = c.SessionID
		if c.Status != ClaimLocked {
			return nil // live ended it itself (or it converted; a pin re-reserves under the same ref)
		}
		// the pin of a conversion releases and re-reserves the ref in one transaction: an active reservation
		// under the ref means the stock is still held, whatever this (older) event says
		if inv, err := s.inventory(); err == nil {
			if r, err := inv.GetReservation(tctx, e.TenantID, p.Ref); err == nil && r.Status == contracts.ReservationActive {
				return nil
			}
		}
		if o, ok := s.adoptingOrder(tctx, e.TenantID, c); ok {
			return s.convertTx(tctx, tx, e.TenantID, &c, o.ID, o.Number, o.Totals.Total, o.ConfirmedAt, "stock_event")
		}
		now := s.now()
		if e.Type == EvReservationExpired {
			c.Status, c.ExpiredAt, c.CheckoutURL, c.UpdatedAt = ClaimExpired, &now, "", now
			if err := s.st.updateClaim(ctx, tx, c); err != nil {
				return err
			}
			ended = ClaimExpired
			return s.publish(ctx, tx, e.TenantID, EvLockExpired, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
				SessionID: c.SessionID, Reason: "reservation_expired"})
		}
		reason := "reservation_released"
		if p.Reason != "" {
			reason = cleanText("stock:"+p.Reason, 200)
		}
		c.Status, c.ReleasedAt, c.ReleasedBy, c.ReleaseReason, c.CheckoutURL, c.UpdatedAt = ClaimReleased, &now, "stock", reason, "", now
		if err := s.st.updateClaim(ctx, tx, c); err != nil {
			return err
		}
		ended = ClaimReleased
		return s.publish(ctx, tx, e.TenantID, EvLockReleased, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
			By: "stock", SessionID: c.SessionID, Reason: reason})
	})
	if err != nil {
		return err
	}
	if ended != "" {
		inc(s.m.claims, ended)
	}
	if sessionID != uuid.Nil {
		s.bus.notify(e.TenantID, sessionID)
	}
	return nil
}

// onContactMerged repoints claims and comments to the surviving contact (live__repoint_contact).
func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var p struct {
		WinnerID  uuid.UUID   `json:"winner_id"`
		MergedIDs []uuid.UUID `json:"merged_ids"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	if p.WinnerID == uuid.Nil || len(p.MergedIDs) == 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, p.WinnerID, p.MergedIDs, s.now())
		return err
	})
}
