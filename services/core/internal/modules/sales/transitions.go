package sales

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// transitionOpts tune transition.
type transitionOpts struct {
	Expected   *int         // optimistic lock: the version the caller saw
	Force      bool         // sales.force_transition: bypass the state machine (still audited & evented)
	Actor      *audit.Actor // default: the ctx actor
	Courier    string       // optional on → dispatched: courier + tracking recorded with the dispatch
	TrackingID string
	At         *time.Time // demo seed: backdated transition time
	Seeding    bool       // the call comes from the demo seed (SeedLive / SeedHold / seedQuiet apply only then)
	SeedLive   bool       // demo seed: this step of a seeded order publishes its event (see seedQuiet)
	SeedHold   bool       // demo seed: the seeded order is still open, so confirming it reserves stock
	// Guard re-checks, on the locked and loaded order, the condition an
	// automatic transition was chosen for (stale sweep, advance-fee expiry);
	// a non-nil error aborts the transition. Use errMovedOn for "no longer
	// applies" so callers can skip it quietly.
	Guard func(o *Order) error
	// Merchant marks a transition the merchant asked for through the API (POST /orders/{id}/transition). A
	// channel-fulfilled marketplace order (Daraz delivery, Amazon FBA) is never handed to a courier by the merchant:
	// → dispatched is refused with 409 channel_fulfilled (the channel's status sync moves it, through the Orders port).
	Merchant bool
	// CODCollected (→ delivered) is what the courier actually collected: shield's parcel (contracts.OrderDelivery,
	// BUG-1010). nil = the order's own due (total − paid).
	CODCollected *int64
}

// errMovedOn reports that an automatic transition no longer applies: the order
// changed (paid, verified, edited) after it was selected.
var errMovedOn = apperr.Conflict("order_moved_on", "the order changed since it was selected; nothing was done")

// transition moves an order to `to`, enforcing contracts.AllowedTransitions
// (unless forced) and running the side effects of the target status inside
// one transaction: stock (Reserve/Commit/Release), vouchers, return records,
// history, audit and the sales.order.<status> event. Moving to the current
// status is a no-op.
func (s *service) transition(ctx context.Context, tenantID, id uuid.UUID, to contracts.OrderStatus, reason string,
	opts transitionOpts) (Order, error) {
	if !to.Valid() {
		return Order{}, apperr.Invalid("unknown status", apperr.Field("to", "invalid", fmt.Sprintf("unknown order status %q", to)))
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	reason = cleanText(reason, 500)
	var o Order
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if o, err = s.st.getOrder(tctx, tx, id, true); err != nil {
			return err
		}
		if opts.Expected != nil && *opts.Expected != o.Version {
			return errVersionConflict.WithMeta("current_version", o.Version)
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		if opts.Guard != nil {
			if err := opts.Guard(&o); err != nil {
				return err
			}
		}
		// the seed's quiet history and stock rules apply to the seed's own steps only: a live transition of a
		// seeded order (shield, staff, workers) is evented and reserves like any other (UI review 2026-12-01:
		// shield moving a seeded order to advance_required published nothing, so crm's projection went stale)
		o.seeding = o.Seeded && opts.Seeding
		o.seedLive, o.seedHold = o.seeding && opts.SeedLive, o.seeding && opts.SeedHold
		o.courierCOD = opts.CODCollected
		if o.Status == to {
			return s.loadDetails(tctx, tx, &o, true) // idempotent no-op
		}
		if !opts.Force {
			if err := contracts.CheckTransition(o.Status, to); err != nil {
				return err
			}
			if err := merchantMayMove(&o, to, opts); err != nil {
				return err
			}
		}
		actor := audit.ActorFrom(ctx)
		if opts.Actor != nil {
			actor = *opts.Actor
		}
		if o.Status == contracts.StatusDraft && to == contracts.StatusPendingVerification && !opts.Force {
			mode := confirmKeepPrices
			if cfg.RepriceOnConfirm {
				mode = confirmRequote
			}
			if err := s.confirmTx(tctx, tx, tenantID, cfg, &o, orDefault(reason, "confirmed"), actor, mode, opts.At); err != nil {
				return err
			}
			return s.loadDetails(tctx, tx, &o, true)
		}
		now := s.now()
		if opts.At != nil {
			now = *opts.At
		}
		if to == contracts.StatusDispatched {
			if c, t := cleanText(opts.Courier, 60), cleanText(opts.TrackingID, 120); c != "" && t != "" {
				o.Courier, o.TrackingID = c, t
			}
		}
		if err := s.enter(tctx, tx, tenantID, cfg, &o, to, reason, actor, opts.Force, now); err != nil {
			return err
		}
		return s.loadDetails(tctx, tx, &o, true)
	})
	return o, err
}

// ErrChannelFulfilled refuses the merchant's hand-to-courier (→ dispatched) of an order the channel delivers itself.
var ErrChannelFulfilled = apperr.Conflict("channel_fulfilled",
	"the channel delivers this order itself: mark it packed in Apps & channels (ready to ship); it moves to dispatched when the channel ships it")

// errChannelDelivers / errChannelTracks refuse the merchant's "Mark delivered" and "Add tracking" on an order the
// channel delivers itself (2026-12-05 review): the channel reports both (its status sync moves the order to delivered
// and attaches the channel's carrier and tracking number through the Orders port); a hand-entered delivery or
// tracking would contradict what the channel later reports.
var (
	errChannelDelivers = apperr.Conflict("channel_fulfilled",
		"the channel delivers this order itself and reports the delivery: it moves to delivered when the channel says so")
	errChannelTracks = apperr.Conflict("channel_fulfilled",
		"the channel delivers this order itself: its carrier and tracking number come from the channel (ready to ship in Apps & channels)")
)

// merchantMayMove refuses what only the channel may do to a channel-fulfilled marketplace order: hand it to a courier
// (→ dispatched) or mark it delivered.
func merchantMayMove(o *Order, to contracts.OrderStatus, opts transitionOpts) error {
	mp := o.Source.Marketplace
	if !opts.Merchant || mp == nil || !mp.FulfilledByChannel {
		return nil
	}
	switch to {
	case contracts.StatusDispatched:
		return ErrChannelFulfilled.WithMeta("platform", mp.Platform)
	case contracts.StatusDelivered:
		return errChannelDelivers.WithMeta("platform", mp.Platform)
	}
	return nil
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// enter runs the side effects of entering `to` and records the transition.
func (s *service) enter(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order, to contracts.OrderStatus,
	reason string, actor audit.Actor, forced bool, now time.Time) error {
	if o.ConfirmedAt == nil && to != contracts.StatusDraft && to != contracts.StatusCancelled {
		o.ConfirmedAt = &now // forced out of draft
	}
	var extra eventExtras
	if forced && o.DispatchedAt == nil && o.ReservationStatus != ResCommitted &&
		(to == contracts.StatusDelivered || to == contracts.StatusRefused || to == contracts.StatusReturned) {
		// a forced jump past dispatch (repairing a stuck order): the goods left the
		// warehouse, so settle the hold as dispatch would have; otherwise it stays
		// reserved until its TTL (or forever with TTL 0) and on-hand never drops.
		// stock's return_on_refusal then books refused/returned goods back.
		if err := s.commitReservation(ctx, tx, tenantID, o, true); err != nil {
			return err
		}
	}
	switch to {
	case contracts.StatusReadyForDispatch:
		o.ReadyAt = &now
	case contracts.StatusDispatched:
		if err := s.commitReservation(ctx, tx, tenantID, o, forced); err != nil {
			return err
		}
		o.DispatchedAt = &now
		extra.DispatchedAt = &now
	case contracts.StatusDelivered:
		o.DeliveredAt = &now
		switch {
		case o.platformCollected(): // a channel collects its own (marketplace.go)
		case o.courierCOD != nil:
			// what the courier collected, as shield's parcel says (BUG-1010): books posts it as the COD collection and
			// shield.parcel.settled credits the same amount, so the courier receivable nets to zero — sales' own due
			// may differ (a held advance it had not left out yet, a partial collection)
			o.CODCollectedMinor = min(max(*o.courierCOD, 0), o.TotalMinor)
		default:
			if due := max(o.TotalMinor-o.PaidMinor, 0); due > 0 {
				o.CODCollectedMinor = due
			}
		}
		extra.DeliveredAt = &now
		extra.CODCollectedMinor = &o.CODCollectedMinor
	case contracts.StatusRefused:
		o.RefusedAt = &now
		extra.RefusedAt = &now
		extra.RefusalReason = &reason
	case contracts.StatusReturned:
		o.ReturnedAt = &now
		extra.ReturnedAt = &now
		extra.ReturnReason = &reason
		if err := s.courierReturn(ctx, tx, tenantID, cfg, o, reason, now); err != nil {
			return err
		}
	case contracts.StatusCancelled:
		if o.ReservationStatus != ResCommitted {
			if err := s.releaseReservation(ctx, tx, tenantID, o); err != nil {
				return err
			}
		}
		if o.VoucherRedeemed && o.DispatchedAt == nil {
			if vs, err := s.vouchers(ctx, tenantID); err == nil {
				err = savepoint(ctx, tx, func() error { return vs.Release(ctx, tenantID, o.VoucherCode, o.ID) })
				if err != nil {
					s.d.Log.Warn("sales: voucher release failed on cancel", "order", o.ID, "err", err)
				} else {
					o.VoucherRedeemed = false
				}
			}
		}
		o.CancelledAt = &now
		o.CancelReason = orDefault(reason, "cancelled")
		by := actor.Type
		extra.CancelledAt = &now
		extra.CancelledBy = &by
		r := o.CancelReason
		extra.CancelReason = &r
	}
	return s.applyTransition(ctx, tx, tenantID, o, to, reason, actor, forced, now, &extra)
}

// applyTransition persists the status change, history row, audit entry and event.
func (s *service) applyTransition(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order, to contracts.OrderStatus,
	reason string, actor audit.Actor, forced bool, now time.Time, extras ...*eventExtras) error {
	from := o.Status
	o.Status = to
	o.StatusReason = reason
	o.UpdatedAt = now
	if to.Terminal() && o.erasureRequestedAt != nil && o.PIIErasedAt == nil {
		// the customer asked to be erased while the order was in flight: it is done now,
		// before the event is built (so it carries no phone key either)
		if err := s.erasePII(ctx, tx, o, now); err != nil {
			return err
		}
	}
	o.finalize()
	if err := s.st.updateOrder(ctx, tx, o); err != nil {
		return err
	}
	f := from
	h := StatusChange{ID: ids.New(), FromStatus: &f, ToStatus: to, Reason: reason, ActorType: actor.Type, ActorID: actor.ID,
		ActorName: actor.Name, Forced: forced, At: now}
	if err := s.st.insertHistory(ctx, tx, tenantID, o.ID, h); err != nil {
		return err
	}
	var extra *eventExtras
	if len(extras) > 0 {
		extra = extras[0]
	}
	if extra == nil {
		extra = &eventExtras{}
	}
	extra.Forced = forced
	if !(o.seeding && !o.seedLive && s.seedQuiet(to)) {
		if err := s.publishOrderEvent(ctx, tx, tenantID, to.EventType(), o, &from, reason, actor, now, extra); err != nil {
			return err
		}
	}
	action := "sales.order." + string(to)
	if forced {
		action = "sales.order.force_transition"
	}
	if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: "sales.order", ResourceID: o.ID.String(),
		Before: map[string]any{"status": from, "version": o.Version - 1},
		After:  map[string]any{"status": to, "reason": reason, "forced": forced, "number": o.Number, "version": o.Version},
		At:     now}); err != nil {
		return err
	}
	s.transitions.WithLabelValues(string(to), strconv.FormatBool(forced)).Inc()
	return nil
}

// seedQuiet reports whether a seeded (demo) order skips publishing this
// status event: historic workflow steps would otherwise make shield assess,
// book parcels and closer message customers for orders that are long done.
// Outcome facts (dispatched, delivered, refused, returned, cancelled) are
// still published so books, shield and pulse can build history.
func (s *service) seedQuiet(to contracts.OrderStatus) bool {
	switch to {
	case contracts.StatusDispatched, contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned,
		contracts.StatusCancelled:
		return false
	}
	return true
}

// courierReturn records the parcel that came back (order → returned) as a received return.
func (s *service) courierReturn(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order, reason string, now time.Time) error {
	r := Return{ID: ids.New(), OrderID: o.ID, OrderNumber: o.Number, State: ReturnReceived, Origin: ReturnOriginCourier,
		Reason: orDefault(reason, "returned by courier"), Restock: cfg.RestockCourierReturns, Currency: o.Currency,
		RequestedAt: now, ReceivedAt: &now, CreatedAt: now, UpdatedAt: now}
	for _, l := range o.Lines {
		r.Lines = append(r.Lines, ReturnLine{ID: ids.New(), OrderLineID: l.ID, ProductID: l.ProductID, SKU: l.SKU, Name: l.Name, Qty: l.Qty})
	}
	year := clock.InDhaka(now).Year()
	n, err := s.st.allocNumber(ctx, tx, tenantID, seriesName(cfg.ReturnPrefix, year), now)
	if err != nil {
		return err
	}
	r.Number = formatNumber(seriesName(cfg.ReturnPrefix, year), n, cfg.NumberDigits)
	return s.st.insertReturn(ctx, tx, tenantID, &r)
}

// cancel is the convenience wrapper used by HTTP and the stale sweep.
func (s *service) cancel(ctx context.Context, tenantID, id uuid.UUID, reason string, expected *int) (Order, error) {
	return s.transition(ctx, tenantID, id, contracts.StatusCancelled, orDefault(reason, "cancelled"), transitionOpts{Expected: expected})
}

// attachTracking records the courier and tracking id (emits sales.order.tracking_attached).
// attachTracking records the courier and tracking number. merchant: the merchant asked through the API (POST
// /orders/{id}/tracking), refused on a channel-fulfilled marketplace order (the channel's tracking comes through the
// Orders port, merchant false).
func (s *service) attachTracking(ctx context.Context, tenantID, id uuid.UUID, courier, trackingID string, merchant bool) (Order, error) {
	courier, trackingID = cleanText(courier, 60), cleanText(trackingID, 120)
	if courier == "" || trackingID == "" {
		var fes []apperr.FieldError
		if courier == "" {
			fes = append(fes, apperr.Field("courier", "required", "courier is required"))
		}
		if trackingID == "" {
			fes = append(fes, apperr.Field("tracking_id", "required", "tracking id is required"))
		}
		return Order{}, apperr.Invalid("tracking incomplete", fes...)
	}
	var o Order
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if o, err = s.st.getOrder(tctx, tx, id, true); err != nil {
			return err
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		switch o.Status {
		case contracts.StatusDraft, contracts.StatusCancelled, contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned:
			return apperr.Unprocessable("tracking_not_allowed", fmt.Sprintf("cannot attach tracking to a %s order", o.Status))
		}
		if mp := o.Source.Marketplace; merchant && mp != nil && mp.FulfilledByChannel {
			return errChannelTracks.WithMeta("platform", mp.Platform)
		}
		if o.Courier == courier && o.TrackingID == trackingID {
			return s.loadDetails(tctx, tx, &o, true)
		}
		now := s.now()
		o.Courier, o.TrackingID, o.UpdatedAt = courier, trackingID, now
		if err := s.st.updateOrder(tctx, tx, &o); err != nil {
			return err
		}
		actor := audit.ActorFrom(ctx)
		if err := s.publishOrderEvent(tctx, tx, tenantID, EventOrderTrackingAttach, &o, nil, "tracking attached", actor, now, nil); err != nil {
			return err
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: EventOrderTrackingAttach, Resource: "sales.order",
			ResourceID: o.ID.String(), After: map[string]any{"courier": courier, "tracking_id": trackingID}, At: now}); err != nil {
			return err
		}
		return s.loadDetails(tctx, tx, &o, true)
	})
	return o, err
}

// remainingReturnable returns, per order line, how much can still be returned.
func remainingReturnable(lines []Line, returned map[uuid.UUID]qty.Qty) map[uuid.UUID]qty.Qty {
	out := make(map[uuid.UUID]qty.Qty, len(lines))
	for _, l := range lines {
		out[l.ID] = l.Qty.Sub(returned[l.ID])
	}
	return out
}
