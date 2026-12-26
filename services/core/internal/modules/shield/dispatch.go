package shield

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Courier dispatch: booking (auto on sales.order.ready_for_dispatch when shield.auto_dispatch is on,
// or manual), tracking (courier webhooks + polling), and the order transitions that follow
// (dispatched → delivered | refused | returned). Delivered/returned parcels publish the fees books
// and pulse need (event-catalog §3.8).

type parcelBookedEvent struct {
	ParcelID       uuid.UUID `json:"parcel_id"`
	OrderID        uuid.UUID `json:"order_id"`
	Courier        string    `json:"courier"`
	TrackingID     string    `json:"tracking_id"`
	ConsignmentID  string    `json:"consignment_id"`
	CODAmountMinor int64     `json:"cod_amount_minor"`
	DeliveryFee    int64     `json:"delivery_fee_minor"`
	Currency       string    `json:"currency"`
	Source         string    `json:"source"`
}

type parcelStatusEvent struct {
	ParcelID   uuid.UUID `json:"parcel_id"`
	OrderID    uuid.UUID `json:"order_id"`
	Courier    string    `json:"courier"`
	TrackingID string    `json:"tracking_id"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	At         time.Time `json:"at"`
}

type parcelDeliveredEvent struct {
	ParcelID          uuid.UUID `json:"parcel_id"`
	OrderID           uuid.UUID `json:"order_id"`
	Courier           string    `json:"courier"`
	TrackingID        string    `json:"tracking_id"`
	CODAmountMinor    int64     `json:"cod_amount_minor"`
	CODCollectedMinor int64     `json:"cod_collected_minor"`
	DeliveryFeeMinor  int64     `json:"delivery_fee_minor"`
	Currency          string    `json:"currency"`
	DeliveredAt       time.Time `json:"delivered_at"`
}

type parcelReturnedEvent struct {
	ParcelID         uuid.UUID `json:"parcel_id"`
	OrderID          uuid.UUID `json:"order_id"`
	Courier          string    `json:"courier"`
	TrackingID       string    `json:"tracking_id"`
	ReturnFeeMinor   int64     `json:"return_fee_minor"`
	DeliveryFeeMinor int64     `json:"delivery_fee_minor"`
	Currency         string    `json:"currency"`
	ReturnedAt       time.Time `json:"returned_at"`
	Reason           string    `json:"reason"` // refused | undeliverable
}

type parcelSettledEvent struct {
	SettlementID     string    `json:"settlement_id"`
	ParcelID         uuid.UUID `json:"parcel_id"`
	OrderID          uuid.UUID `json:"order_id"`
	Courier          string    `json:"courier"`
	TrackingID       string    `json:"tracking_id"`
	Currency         string    `json:"currency"`
	CODAmountMinor   int64     `json:"cod_amount_minor"`
	DeliveryFeeMinor int64     `json:"delivery_fee_minor"`
	CODFeeMinor      int64     `json:"cod_fee_minor"`
	NetMinor         int64     `json:"net_minor"`
	SettledAt        time.Time `json:"settled_at"`
	BankRef          string    `json:"bank_ref,omitempty"`
}

type bookJob struct {
	OrderID uuid.UUID `json:"order_id"`
	Courier string    `json:"courier,omitempty"`
	Settles uuid.UUID `json:"settles,omitempty"` // the settle job of a booking whose outcome is unknown (BUG-1565)
}

type trackJob struct {
	ShipmentID uuid.UUID `json:"shipment_id"`
}

// BookInput books a parcel manually.
type BookInput struct {
	OrderID     uuid.UUID `json:"order_id" ts:"!"`
	Courier     string    `json:"courier" ts:"'pathao' | 'redx' | 'steadfast'"`
	WeightGrams int       `json:"weight_grams"`
	Note        string    `json:"note"`
}

// codDue is what the courier collects: total − the allocated advance (net of refunds) − the order's other
// payments. It starts from sales' due (total − paid) and corrects two things sales may not know yet:
//
//   - sales applies the advance asynchronously, so its paid_minor may lag behind it: never more than
//     total − allocated;
//   - an unallocated advance (late, duplicate, mismatching) that shield holds to refund is owed back to the shopper, so
//     the courier must not collect less for it. Sales leaves the held money it knows of out of paid_minor and reports
//     it as held (BUG-1009); until it has seen the hold (shield.advance_fee.paid), it still counts the capture in paid
//     (BUG-0199). The part sales has not left out yet (held − Totals.Held) is taken back out of paid, at most what paid
//     holds beyond the allocated advance (sales may not have counted the capture either). due is re-derived from paid,
//     as sales' due stops at 0 when the held money pushes paid above the total.
//
// Once sales has seen the hold the amount is exact, also with other payments and after shield refunded the held
// money first. One seconds-long window remains (shield.md §3 "COD amount"): while sales has seen the hold but not yet
// the capture (or neither), COD can be too high by at most the other payments.
func codDue(o contracts.OrderSnapshot, allocated, held int64) int64 {
	due := o.Totals.Due.Minor
	if pending := held - o.Totals.Held.Minor; pending > 0 {
		paid := o.Totals.Paid.Minor - min(pending, max(o.Totals.Paid.Minor-allocated, 0))
		due = max(due, o.Totals.Total.Minor-paid)
	}
	return max(min(due, o.Totals.Total.Minor-allocated), 0)
}

func merchantRef(o contracts.OrderSnapshot, attempt int) string {
	ref := o.Number
	if ref == "" {
		ref = o.ID.String()
	}
	if attempt > 1 {
		ref = fmt.Sprintf("%s-R%d", ref, attempt)
	}
	return ref
}

// bookParcel creates the courier parcel for an order (idempotent: an active shipment is returned as is, except a
// booking whose outcome is unknown, which it settles: dispatch_unknown.go, BUG-1565). settles names the booking a
// settle job settles: it books nothing else (errSettled once that booking is settled or cancelled), and it is settled
// with its own courier, whatever the courier now enabled.
func (s *service) bookParcel(ctx context.Context, tenantID uuid.UUID, in BookInput, source string, settles uuid.UUID) (Shipment, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Shipment{}, err
	}
	name := strings.TrimSpace(in.Courier)
	if name == "" {
		name = cfg.DefaultCourier
	}
	if settles == uuid.Nil && !contains(cfg.EnabledCouriers, name) {
		return Shipment{}, apperr.Invalid("invalid courier", apperr.Field("courier", "invalid", "courier must be one of "+strings.Join(cfg.EnabledCouriers, ", ")))
	}
	o, err := s.orderOf(ctx, tenantID, in.OrderID)
	if err != nil {
		return Shipment{}, err
	}
	var existing *Shipment
	attempt, advPaid, advHeld := 1, int64(0), int64(0)
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if existing, err = s.st.activeShipment(ctx, tx, o.ID); err != nil {
			return err
		}
		n, err := s.st.maxShipmentAttempt(ctx, tx, o.ID)
		if err != nil {
			return err
		}
		attempt = n + 1
		if p, err := s.st.paidAdvance(ctx, tx, o.ID); err != nil {
			return err
		} else if p != nil {
			advPaid = p.NetPaid() // a refunded advance is collected on delivery again
		}
		advHeld, err = s.st.heldAdvances(ctx, tx, o.ID)
		return err
	}); err != nil {
		return Shipment{}, err
	}
	unknown := existing != nil && bookingUnknown(*existing)
	switch {
	case settles != uuid.Nil && (!unknown || existing.ID != settles):
		return Shipment{}, errSettled
	case existing != nil && !unknown:
		return *existing, nil
	}
	if unknown {
		name, attempt = existing.Courier, existing.Attempt // settled where it was sent, under its ref
	}
	if channelFulfilled(o) { // Daraz logistics, Amazon FBA: the channel ships it (owletly connect ready-to-ship)
		return Shipment{}, errChannelFulfilled
	}
	switch o.Status {
	case contracts.StatusReadyForDispatch:
	case contracts.StatusDispatched: // re-booking after a cancelled parcel
	default:
		return Shipment{}, apperr.Conflict("not_ready_for_dispatch", fmt.Sprintf("the order is %s; only orders ready for dispatch can be booked", o.Status))
	}
	phone, err := contracts.NormalizePhone(o.Customer.Phone)
	if err != nil {
		return Shipment{}, apperr.Unprocessable("phone_required", "the order has no valid customer phone")
	}
	if unknown && !contains(cfg.EnabledCouriers, name) { // never asked, nor resolved (its credentials may be gone)
		if err := s.noteUnknownBooking(ctx, tenantID, *existing, "lookup", fmt.Sprintf("%s is no longer enabled, so Owletly does not ask it: "+
			"check the %s panel for %s, cancel the parcel there if it exists, then cancel the shipment here", name, name, existing.MerchantRef)); err != nil {
			return Shipment{}, err
		}
		return s.getShipment(ctx, tenantID, existing.ID)
	}
	prov, err := s.courierFor(tenantID, cfg, name)
	if err != nil {
		return Shipment{}, err
	}
	cod := codDue(o, advPaid, advHeld)
	desc := make([]string, 0, 3)
	for i, l := range o.Lines {
		if i == 3 {
			desc = append(desc, "…")
			break
		}
		desc = append(desc, l.Name)
	}
	weight := in.WeightGrams
	if weight <= 0 {
		weight = cfg.DefaultParcelWeightGrams
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = o.Notes
	}
	ref := merchantRef(o, attempt)
	req := courier.ParcelRequest{MerchantRef: ref, RecipientName: o.Customer.Name, RecipientPhone: phone,
		Address: o.ShippingAddress.String(), Area: o.ShippingAddress.Area, District: o.ShippingAddress.District, CODAmountMinor: cod,
		Currency: o.Currency, WeightGrams: weight, ItemDescription: strings.Join(desc, ", "), ItemQuantity: max(len(o.Lines), 1), Note: note}
	cur := o.Currency
	if cur == "" {
		cur = "BDT"
	}
	var parcel courier.Parcel
	if unknown {
		req.MerchantRef = existing.MerchantRef
		if parcel, cod, err = s.settleBooking(ctx, tenantID, prov, req, *existing); err != nil {
			return Shipment{}, err
		} else if parcel.TrackingID == "" { // still unknown: an operator settles it (settleBooking noted why)
			return s.getShipment(ctx, tenantID, existing.ID)
		}
	} else if parcel, err = prov.CreateParcel(ctx, req); err != nil {
		inc(s.met.parcels, "booking_failed")
		if courier.BookingUnknown(err) {
			_, lookup := prov.(courier.ParcelFinder)
			s.recordUnknownBooking(ctx, tenantID, Shipment{OrderID: o.ID, Attempt: attempt, Courier: name, MerchantRef: ref,
				CODAmountMinor: cod, Currency: cur, Source: source}, lookup)
		}
		return Shipment{}, err
	}
	now := s.now()
	actor := audit.ActorFrom(ctx)
	var bookedBy *string
	if actor.Type != "" {
		a := actor.String()
		bookedBy = &a
	}
	sh := Shipment{ID: ids.New(), OrderID: o.ID, Attempt: attempt, Courier: name, MerchantRef: req.MerchantRef, Status: ShipBooked,
		CODAmountMinor: cod, DeliveryFeeMinor: parcel.FeeMinor, ReturnFeeMinor: parcel.ReturnFeeMinor, Currency: cur,
		Events: []ShipmentEvent{{Status: ShipBooked, CourierStatus: orDefault(parcel.Status, courier.StatusPending), At: now, Source: "booking"}},
		Source: source, BookedBy: bookedBy, BookedAt: now, CreatedAt: now, UpdatedAt: now}
	if unknown { // the booking it settles: its row, its events, when it was sent
		sh.ID, sh.Source, sh.BookedBy, sh.BookedAt, sh.CreatedAt = existing.ID, existing.Source, existing.BookedBy, existing.BookedAt, existing.CreatedAt
		sh.Events = append(existing.Events, sh.Events...)
	}
	if parcel.TrackingID != "" {
		sh.TrackingCode = &parcel.TrackingID
	}
	if parcel.ConsignmentID != "" {
		sh.ConsignmentID = &parcel.ConsignmentID
	}
	cs := orDefault(parcel.Status, courier.StatusPending)
	sh.CourierStatus = &cs
	orphan := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		write, lost, err := s.claimBooking(ctx, tx, &sh, unknown, parcel.TrackingID)
		if orphan = lost; err != nil || !write {
			return err
		}
		if err := s.saveBooking(ctx, tx, tenantID, &sh, unknown, now); err != nil {
			return err
		}
		for _, r := range []string{parcel.TrackingID, parcel.ConsignmentID} { // courier-unique ids only (never the merchant ref)
			if err := s.st.routePut(ctx, tx, "courier", name, r, tenantID); err != nil {
				return err
			}
		}
		op, err := s.orders()
		if err != nil {
			return err
		}
		tctx := sysCtx(db.WithTx(ctx, tx))
		if err := op.AttachTracking(tctx, tenantID, o.ID, name, parcel.TrackingID); err != nil {
			return err
		}
		if cfg.DispatchOn == DispatchOnBooking && o.Status == contracts.StatusReadyForDispatch {
			if _, err := op.Transition(tctx, tenantID, o.ID, contracts.StatusDispatched, "shield: parcel booked with "+name+" "+parcel.TrackingID); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, tenantID, EvParcelBooked, o.ID.String(), parcelBookedEvent{ParcelID: sh.ID, OrderID: o.ID,
			Courier: name, TrackingID: parcel.TrackingID, ConsignmentID: parcel.ConsignmentID, CODAmountMinor: cod,
			DeliveryFee: parcel.FeeMinor, Currency: cur, Source: source}); err != nil {
			return err
		}
		if err := s.scheduleTrack(ctx, tx, tenantID, cfg, sh.ID, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.parcel.booked", Resource: "shield.shipment", ResourceID: sh.ID.String(),
			After: map[string]any{"order_id": o.ID, "courier": name, "tracking": parcel.TrackingID, "cod_amount_minor": cod, "source": source}, At: now})
	})
	if err != nil && (!unknown || !s.settlementFollows(ctx, tenantID, existing.ID, o.ID, parcel.TrackingID)) || orphan {
		// the order moved on between our read and the booking, or the booking this settles was settled or cancelled
		// meanwhile, or no settlement follows this failed one: take this parcel back (or, where the courier cannot, note it)
		if _, cerr := prov.CancelParcel(context.WithoutCancel(ctx), parcel.TrackingID); cerr != nil {
			booking := uuid.Nil // a new booking whose write failed has no row
			if unknown {
				booking = existing.ID
			}
			if cur, ok := s.noteLiveParcel(ctx, tenantID, booking, o.ID, name, parcel, req.MerchantRef, cerr); ok && orphan {
				sh = cur
			}
		}
	}
	if err != nil {
		return Shipment{}, err
	}
	if !orphan {
		inc(s.met.parcels, ShipBooked)
	}
	return sh, nil
}

func (s *service) scheduleTrack(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, shipmentID uuid.UUID, from time.Time) error {
	at := from.Add(time.Duration(cfg.TrackingPollMinutes) * time.Minute)
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobTrackParcel, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(trackJob{ShipmentID: shipmentID}),
		UniqueKey: fmt.Sprintf("shield:track:%s:%d", shipmentID, at.Unix()/60)})
	return err
}

// errChannelFulfilled refuses a courier booking for a marketplace order the channel ships itself.
var errChannelFulfilled = apperr.Conflict("channel_fulfilled", "this marketplace order is shipped by the channel's own logistics; mark it ready to ship in Owletly connect instead of booking a courier")

// channelFulfilled reports whether a marketplace channel ships the order itself (contracts.MarketplaceRef).
func channelFulfilled(o contracts.OrderSnapshot) bool {
	return o.Source.Marketplace != nil && o.Source.Marketplace.FulfilledByChannel
}

// counterSale reports an owlERP POS counter sale (contracts.OrderSource.POSSaleID): no parcel, no courier (B3).
func counterSale(o contracts.OrderSnapshot) bool {
	return o.Channel == contracts.ChannelPOS && o.Source.POSSaleID != nil
}

// runBookParcel is the auto-dispatch job (shield.book_parcel).
func (s *service) runBookParcel(ctx context.Context, j jobs.Job) error {
	var p bookJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad book job payload: %v", err))
	}
	ctx = sysCtx(ctx)
	_, err := s.bookParcel(ctx, *j.TenantID, BookInput{OrderID: p.OrderID, Courier: p.Courier}, "auto", p.Settles)
	switch {
	case err == nil, errors.Is(err, errSettled):
		return nil
	case apperr.HasCode(err, "not_ready_for_dispatch"), apperr.IsNotFound(err), apperr.HasCode(err, errChannelFulfilled.Code):
		return nil // cancelled or booked by hand meanwhile; or the channel ships it
	case apperr.From(err).Kind == apperr.KindInvalid, apperr.HasCode(err, "phone_required"), apperr.HasCode(err, "integration_not_configured"):
		s.d.Log.Warn("shield: auto-dispatch impossible; book the parcel by hand", "order", p.OrderID, "err", err)
		return jobs.Permanent(err)
	}
	return err
}

// runTrackParcel polls the courier (job shield.track_parcel, self-rescheduling while the parcel moves).
func (s *service) runTrackParcel(ctx context.Context, j jobs.Job) error {
	var p trackJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.ShipmentID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad track job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	sh, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Shipment, error) {
		return s.st.shipment(ctx, tx, p.ShipmentID, false)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if shipRank(sh.Status) >= 2 || sh.TrackingCode == nil {
		return nil
	}
	if s.now().Sub(sh.BookedAt) > time.Duration(cfg.TrackingMaxDays)*24*time.Hour {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE shield.shipments SET needs_attention=true, updated_at=$2 WHERE id=$1`, sh.ID, s.now())
			return err
		})
	}
	tr, terr := s.trackNow(ctx, tenantID, cfg, sh)
	if terr != nil {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			cur, err := s.st.shipment(ctx, tx, sh.ID, true)
			if err != nil {
				return err
			}
			cur.TrackFailures++
			if cur.TrackFailures >= cfg.TrackingMaxFailures {
				cur.NeedsAttention = true
			}
			if err := s.st.updateShipment(ctx, tx, &cur, s.now()); err != nil {
				return err
			}
			return s.scheduleTrack(ctx, tx, tenantID, cfg, sh.ID, s.now())
		})
	}
	return s.applyTracking(ctx, tenantID, cfg, sh.ID, tr, "poll", true)
}

func (s *service) trackNow(ctx context.Context, tenantID uuid.UUID, cfg Settings, sh Shipment) (courier.Tracking, error) {
	prov, err := s.courierFor(tenantID, cfg, sh.Courier)
	if err != nil {
		return courier.Tracking{}, err
	}
	return prov.Track(ctx, *sh.TrackingCode)
}

// refreshShipment polls the courier now (API "refresh").
func (s *service) refreshShipment(ctx context.Context, tenantID, shipmentID uuid.UUID) (Shipment, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Shipment{}, err
	}
	sh, err := s.getShipment(ctx, tenantID, shipmentID)
	if err != nil || sh.TrackingCode == nil || shipRank(sh.Status) >= 2 {
		return sh, err
	}
	tr, err := s.trackNow(ctx, tenantID, cfg, sh)
	if err != nil {
		return Shipment{}, err
	}
	if err := s.applyTracking(ctx, tenantID, cfg, sh.ID, tr, "manual", false); err != nil {
		return Shipment{}, err
	}
	return s.getShipment(ctx, tenantID, shipmentID)
}

func (s *service) getShipment(ctx context.Context, tenantID, id uuid.UUID) (Shipment, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Shipment, error) {
		return s.st.shipment(ctx, tx, id, false)
	})
}

// applyTracking records a courier status (poll, webhook or manual refresh) and moves the order.
func (s *service) applyTracking(ctx context.Context, tenantID uuid.UUID, cfg Settings, shipmentID uuid.UUID, tr courier.Tracking, source string, reschedule bool) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sh, err := s.st.shipment(ctx, tx, shipmentID, true)
		if err != nil {
			return err
		}
		now := s.now()
		sh.LastTrackedAt, sh.TrackFailures = &now, 0
		from := sh.Status
		to := shipStatusFor(tr.Status)
		if shipRank(from) >= 2 || shipRank(to) < shipRank(from) || tr.Status == "" {
			// final already, or a stale/out-of-order update: keep the furthest state
			return s.st.updateShipment(ctx, tx, &sh, now)
		}
		known := map[string]bool{}
		for _, e := range sh.Events {
			known[e.CourierStatus+"|"+e.At.UTC().Format(time.RFC3339)] = true
		}
		for _, e := range tr.Events {
			k := e.Status + "|" + e.At.UTC().Format(time.RFC3339)
			if known[k] || e.Status == courier.StatusPending && len(sh.Events) > 0 {
				continue
			}
			known[k] = true
			sh.Events = append(sh.Events, ShipmentEvent{Status: shipStatusFor(e.Status), CourierStatus: e.Status, At: e.At.UTC(), Note: e.Note, Source: source})
		}
		if len(sh.Events) > 50 {
			sh.Events = sh.Events[len(sh.Events)-50:]
		}
		at := tr.UpdatedAt
		if at.IsZero() {
			at = now
		}
		cs := tr.Status
		sh.CourierStatus = &cs
		if tr.DeliveryFeeMinor > 0 {
			sh.DeliveryFeeMinor = tr.DeliveryFeeMinor
		}
		switch to {
		case ShipInTransit:
			if sh.PickedUpAt == nil {
				sh.PickedUpAt = &at
			}
		case ShipDelivered:
			sh.DeliveredAt = &at
			collected := tr.CODCollectedMinor
			if collected == 0 {
				collected = sh.CODAmountMinor
			}
			sh.CODCollectedMinor = &collected
		case ShipReturned:
			sh.ReturnedAt = &at
			if tr.ReturnFeeMinor > 0 {
				sh.ReturnFeeMinor = tr.ReturnFeeMinor
			}
			reason := orDefault(tr.Reason, "")
			if reason != "" {
				sh.ReturnReason = &reason
			}
		case ShipCancelled:
			sh.CancelledAt = &at
			sh.NeedsAttention = true // cancelled by the courier: the order needs a new parcel
		}
		sh.Status = to
		if err := s.st.updateShipment(ctx, tx, &sh, now); err != nil {
			return err
		}
		if reschedule && shipRank(to) < 2 {
			if err := s.scheduleTrack(ctx, tx, tenantID, cfg, sh.ID, now); err != nil {
				return err
			}
		}
		if to == from {
			return nil
		}
		inc(s.met.parcels, to)
		tracking := ""
		if sh.TrackingCode != nil {
			tracking = *sh.TrackingCode
		}
		if err := s.publish(ctx, tx, tenantID, EvParcelStatusChanged, sh.OrderID.String(), parcelStatusEvent{ParcelID: sh.ID, OrderID: sh.OrderID,
			Courier: sh.Courier, TrackingID: tracking, FromStatus: from, ToStatus: to, At: at}); err != nil {
			return err
		}
		return s.orderFollowsParcel(ctx, tx, tenantID, cfg, &sh, tracking)
	})
}

// orderFollowsParcel moves the order after a parcel status change and publishes the money events.
func (s *service) orderFollowsParcel(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, sh *Shipment, tracking string) error {
	op, err := s.orders()
	if err != nil {
		return err
	}
	tctx := sysCtx(db.WithTx(ctx, tx))
	o, err := op.GetOrder(tctx, tenantID, sh.OrderID)
	if err != nil {
		return err
	}
	move := func(to contracts.OrderStatus, reason string) error {
		if o.Status == contracts.StatusReadyForDispatch && to != contracts.StatusDispatched {
			// dispatch_on = pickup and the pickup was never reported: dispatch first
			if o, err = op.Transition(tctx, tenantID, sh.OrderID, contracts.StatusDispatched, "shield: parcel with "+sh.Courier); err != nil {
				return err
			}
		}
		if o.Status == to || !contracts.CanTransition(o.Status, to) {
			return nil // moved elsewhere (manual) — the parcel record still tells the truth
		}
		if to == contracts.StatusDelivered {
			// the order records what the courier collected (BUG-1010): books posts it as the COD collection and
			// shield.parcel.settled credits the same amount, so the courier receivable nets to zero. Sales' own due could
			// differ: a held advance it had not left out yet, a partial collection.
			if od, perr := ports.Get[contracts.OrderDelivery](s.d.Ports); perr == nil {
				_, err := od.MarkDelivered(tctx, tenantID, sh.OrderID, sh.CODCollectedMinor, reason)
				return err
			}
		}
		_, err := op.Transition(tctx, tenantID, sh.OrderID, to, reason)
		return err
	}
	switch sh.Status {
	case ShipInTransit:
		if o.Status == contracts.StatusReadyForDispatch {
			return move(contracts.StatusDispatched, "shield: picked up by "+sh.Courier+" "+tracking)
		}
	case ShipDelivered:
		collected := int64(0)
		if sh.CODCollectedMinor != nil {
			collected = *sh.CODCollectedMinor
		}
		if err := s.publish(ctx, tx, tenantID, EvParcelDelivered, sh.OrderID.String(), parcelDeliveredEvent{ParcelID: sh.ID, OrderID: sh.OrderID,
			Courier: sh.Courier, TrackingID: tracking, CODAmountMinor: sh.CODAmountMinor, CODCollectedMinor: collected,
			DeliveryFeeMinor: sh.DeliveryFeeMinor, Currency: sh.Currency, DeliveredAt: *sh.DeliveredAt}); err != nil {
			return err
		}
		return move(contracts.StatusDelivered, "shield: delivered by "+sh.Courier+" "+tracking)
	case ShipReturned:
		reason := courier.ReasonRefused
		if sh.ReturnReason != nil {
			reason = *sh.ReturnReason
		} else if cfg.CourierReturnStatus == string(contracts.StatusReturned) {
			reason = courier.ReasonUndeliverable
		}
		if err := s.publish(ctx, tx, tenantID, EvParcelReturned, sh.OrderID.String(), parcelReturnedEvent{ParcelID: sh.ID, OrderID: sh.OrderID,
			Courier: sh.Courier, TrackingID: tracking, ReturnFeeMinor: sh.ReturnFeeMinor, DeliveryFeeMinor: sh.DeliveryFeeMinor,
			Currency: sh.Currency, ReturnedAt: *sh.ReturnedAt, Reason: reason}); err != nil {
			return err
		}
		if reason == courier.ReasonUndeliverable {
			return move(contracts.StatusReturned, "shield: returned by "+sh.Courier+" (undeliverable) "+tracking)
		}
		return move(contracts.StatusRefused, "shield: customer refused the parcel ("+sh.Courier+" "+tracking+")")
	}
	return nil
}

// courierWebhook applies a verified courier status webhook. Unsigned updates are hints:
// the authoritative state is pulled with Track before acting (D-057).
func (s *service) courierWebhook(ctx context.Context, tenantID uuid.UUID, provider string, up courier.StatusUpdate) error {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var sh Shipment
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if up.TrackingID != "" { // the courier's own id is authoritative: never fall back to another parcel's merchant ref
			sh, err = s.st.shipmentByRef(ctx, tx, provider, up.TrackingID)
		} else {
			sh, err = s.st.shipmentByRef(ctx, tx, provider, up.MerchantRef)
		}
		return err
	})
	if err != nil {
		return err
	}
	var tr courier.Tracking
	if up.Signed {
		tr = courier.Tracking{TrackingID: up.TrackingID, Status: up.Status, UpdatedAt: up.At, Reason: up.Reason,
			CODCollectedMinor: up.CODCollectedMinor, Events: []courier.TrackEvent{{Status: up.Status, At: up.At, Note: "webhook"}}}
	} else {
		if sh.TrackingCode == nil {
			return apperr.Unprocessable("not_trackable", "the parcel has no tracking code")
		}
		if tr, err = s.trackNow(ctx, tenantID, cfg, sh); err != nil {
			return err
		}
	}
	inc(s.met.webhooks, "courier", "applied")
	return s.applyTracking(ctx, tenantID, cfg, sh.ID, tr, "webhook", false)
}

// cancelShipment cancels a parcel before pickup: at the courier, then here. A booking whose outcome is unknown that
// a settlement records meanwhile (it gains its tracking code between the read and the lock, BUG-1565) is cancelled
// again from the start, so its parcel is cancelled at the courier too (a booked row gains its tracking code once), or,
// where the courier cannot cancel it, left in the attention queue with a note.
func (s *service) cancelShipment(ctx context.Context, tenantID, shipmentID uuid.UUID, reason string) (Shipment, error) {
	sh, err := s.cancelShipmentOnce(ctx, tenantID, shipmentID, reason, false)
	if errors.Is(err, errSettledMeanwhile) {
		sh, err = s.cancelShipmentOnce(ctx, tenantID, shipmentID, reason, true)
	}
	return sh, err
}

// errSettledMeanwhile is cancelShipmentOnce's answer for a shipment whose tracking code changed after it was read.
var errSettledMeanwhile = errors.New("shield: the shipment was settled while it was cancelled")

// again is the run that follows a settlement: the parcel it recorded is one nobody saw, so where the courier cannot
// cancel it (Steadfast and Pathao have no cancel API) the cancelled shipment stays in the attention queue, with a note.
func (s *service) cancelShipmentOnce(ctx context.Context, tenantID, shipmentID uuid.UUID, reason string, again bool) (Shipment, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Shipment{}, err
	}
	sh, err := s.getShipment(ctx, tenantID, shipmentID)
	if err != nil {
		return Shipment{}, err
	}
	if sh.Status == ShipCancelled {
		return sh, nil
	}
	if sh.Status != ShipBooked {
		return Shipment{}, apperr.Unprocessable("parcel_not_cancellable", fmt.Sprintf("the parcel is %s; only parcels awaiting pickup can be cancelled", sh.Status))
	}
	var live error // the courier could not cancel the parcel a settlement recorded meanwhile
	if sh.TrackingCode != nil {
		prov, err := s.courierFor(tenantID, cfg, sh.Courier)
		if err != nil {
			return Shipment{}, err
		}
		if _, err := prov.CancelParcel(ctx, *sh.TrackingCode); err != nil && !isUnsupported(err) {
			return Shipment{}, err
		} else if again {
			live = err
		}
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.shipment(ctx, tx, shipmentID, true)
		if err != nil {
			return err
		}
		if cur.Status == ShipCancelled {
			sh = cur
			return nil
		}
		if cur.TrackingCode != nil && (sh.TrackingCode == nil || *sh.TrackingCode != *cur.TrackingCode) {
			return errSettledMeanwhile // its parcel was not cancelled at the courier
		}
		if bookingUnknown(cur) {
			cur.NeedsAttention = false // settled: by an operator, or by the order's cancel (no parcel, or one taken back)
		}
		now := s.now()
		from := cur.Status
		cur.Status, cur.CancelledAt = ShipCancelled, &now
		cs := courier.StatusCancelled
		cur.CourierStatus = &cs
		cur.Events = append(cur.Events, ShipmentEvent{Status: ShipCancelled, CourierStatus: cs, At: now, Note: reason, Source: "manual"})
		if live != nil {
			if err := s.leaveLiveParcel(ctx, tx, &cur, *sh.TrackingCode, orDefault(deref(sh.CourierStatus), courier.StatusPending), live, now); err != nil {
				return err
			}
		}
		if err := s.st.updateShipment(ctx, tx, &cur, now); err != nil {
			return err
		}
		tracking := ""
		if cur.TrackingCode != nil {
			tracking = *cur.TrackingCode
		}
		if err := s.publish(ctx, tx, tenantID, EvParcelStatusChanged, cur.OrderID.String(), parcelStatusEvent{ParcelID: cur.ID, OrderID: cur.OrderID,
			Courier: cur.Courier, TrackingID: tracking, FromStatus: from, ToStatus: ShipCancelled, At: now}); err != nil {
			return err
		}
		inc(s.met.parcels, ShipCancelled)
		sh = cur
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.parcel.cancelled", Resource: "shield.shipment", ResourceID: cur.ID.String(),
			After: map[string]any{"reason": reason}, At: now})
	})
	return sh, err
}

// courierUnresolvedForTest makes courierFor fail for the tenant it holds (key uuid.UUID, value the courier's name), as
// a live adapter does whose credentials were removed: the simulators need none. Production never sets it.
var courierUnresolvedForTest sync.Map

// courierFor resolves a tenant's courier adapter with its credentials.
func (s *service) courierFor(tenantID uuid.UUID, cfg Settings, name string) (courier.Provider, error) {
	if v, ok := courierUnresolvedForTest.Load(tenantID); ok && v == name {
		return nil, ikit.NotConfigured("courier."+name, "no credentials")
	}
	return s.d.Integr.Courier(name, cfg.Credentials.Provider(name))
}

func isUnsupported(err error) bool {
	return err != nil && (err == courier.ErrUnsupported || strings.Contains(err.Error(), courier.ErrUnsupported.Error()))
}
