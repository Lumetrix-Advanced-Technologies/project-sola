package shield

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// A booking whose outcome is unknown (BUG-1565): the courier's answer to a booking was lost after the request may have
// reached it (courier.BookingUnknown: a transport error once sent, a 5xx, a 2xx that could not be read), so the parcel
// may be booked. Booking the order again under the next ref could book it twice, and under the same ref a courier may
// refuse it (Steadfast: "invoice has already been taken") or book it twice. So the booking is recorded as a shipment
// that holds the order's place (booked, no tracking code, courier status booking_unknown, needs attention): nothing
// books the order past it. It is settled
//
//   - by the courier's own lookup by merchant ref (courier.ParcelFinder), which a settle job runs a minute later and
//     every booking of the order runs again (auto-dispatch, POST /v1/shield/shipments): the parcel found becomes the
//     shipment's (tracking, the order dispatched, shield.parcel.booked, with the COD it was booked with), or, when the
//     courier has none, the order is booked under the same ref for the COD due now. The settling write locks the row,
//     so one settlement wins; a parcel another settlement did not record is cancelled at the courier, and so is the
//     parcel of a settlement whose write failed when no settlement follows it (settlementFollows); one the courier
//     cannot cancel (Steadfast, Pathao) is noted on the booking for an operator (noteLiveParcel). The settle job
//     settles that booking only: once it is settled or cancelled the job books nothing;
//   - by an operator, where the lookup cannot tell (Pathao and RedX have none, so no settle job is queued for them;
//     Steadfast's answers the status but not the tracking code): after checking the courier's panel (and cancelling a
//     parcel found there), the operator cancels the shipment (POST /v1/shield/shipments/{id}/cancel), which clears its
//     needs_attention, and the order can be booked again.

// courierStatusBookingUnknown is the courier status of a booking whose outcome is unknown.
const courierStatusBookingUnknown = "booking_unknown"

// errSettled is bookParcel's answer to a settle job whose booking was settled or cancelled meanwhile.
var errSettled = errors.New("shield: the booking was settled meanwhile")

// bookingUnknown reports whether a shipment is a booking whose outcome is unknown.
func bookingUnknown(sh Shipment) bool {
	return sh.Status == ShipBooked && sh.TrackingCode == nil && sh.CourierStatus != nil && *sh.CourierStatus == courierStatusBookingUnknown
}

// recordUnknownBooking records a booking whose answer was lost, and the job that settles it where the courier has a
// lookup. Best effort: the caller answers the courier's outage either way; without the record, the order is booked
// again under the same ref.
func (s *service) recordUnknownBooking(ctx context.Context, tenantID uuid.UUID, sh Shipment, lookup bool) {
	ctx = context.WithoutCancel(ctx)
	now := s.now()
	cs := courierStatusBookingUnknown
	sh.ID, sh.Status, sh.CourierStatus, sh.NeedsAttention = ids.New(), ShipBooked, &cs, true
	sh.BookedAt, sh.CreatedAt, sh.UpdatedAt = now, now, now
	sh.Events = []ShipmentEvent{{Status: ShipBooked, CourierStatus: cs, At: now, Source: "booking",
		Note: "the courier's answer to the booking was lost: Owletly asks the courier before it books the order again"}}
	if actor := audit.ActorFrom(ctx); actor.Type != "" {
		a := actor.String()
		sh.BookedBy = &a
	}
	tid := tenantID
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if ex, err := s.st.activeShipment(ctx, tx, sh.OrderID); err != nil || ex != nil {
			return err // booked meanwhile
		}
		if err := s.st.insertShipment(ctx, tx, tenantID, sh); err != nil {
			return err
		}
		if lookup { // the job only books through a lookup now: the shipment holds the order's place
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobBookParcel, TenantID: &tid, RunAt: now.Add(time.Minute),
				Payload: jobs.MustJSON(bookJob{OrderID: sh.OrderID, Settles: sh.ID}), UniqueKey: "shield:settle:" + sh.ID.String()}); err != nil {
				return err
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.parcel.booking_unknown", Resource: "shield.shipment", ResourceID: sh.ID.String(),
			After: map[string]any{"order_id": sh.OrderID, "courier": sh.Courier, "merchant_ref": sh.MerchantRef}, At: now})
	})
	if err != nil {
		s.d.Log.Error("shield: a booking whose answer was lost could not be recorded", "tenant_id", tenantID, "order_id", sh.OrderID,
			"courier", sh.Courier, "merchant_ref", sh.MerchantRef, "err", err)
		return
	}
	inc(s.met.parcels, courierStatusBookingUnknown)
}

// settleBooking asks the courier what became of a booking whose outcome is unknown: the parcel it booked under the
// ref, which collects the COD it was booked with, or a booking made now under the same ref when it has none, which
// collects req's (what is due now). A booking made now that fails is looked up once more: a concurrent settlement may
// have booked the ref first (Steadfast then refuses it: "the invoice has already been taken"), or the courier booked it
// before its answer was lost. A parcel without a tracking id leaves the booking to an operator: the courier cannot tell
// (no lookup), or tells that it booked the parcel but not its tracking code (Steadfast), or that the parcel is cancelled
// there; the last two the shipment's events then say. (A courier the merchant disabled since is not asked: bookParcel.)
func (s *service) settleBooking(ctx context.Context, tenantID uuid.UUID, prov courier.Provider, req courier.ParcelRequest, sh Shipment) (courier.Parcel, int64, error) {
	cod := sh.CODAmountMinor
	f, ok := prov.(courier.ParcelFinder)
	if !ok {
		return courier.Parcel{}, cod, nil
	}
	p, err := f.FindParcel(ctx, req)
	if errors.Is(err, courier.ErrNoParcel) { // never booked: book it now, under the same ref
		cod = req.CODAmountMinor
		var cerr error
		if p, cerr = prov.CreateParcel(ctx, req); cerr == nil {
			return p, cod, nil
		}
		if p, err = f.FindParcel(ctx, req); err != nil {
			return courier.Parcel{}, cod, cerr
		}
	}
	if err == nil && p.Status == courier.StatusCancelled { // never recorded as booked: an operator books the order again
		return courier.Parcel{}, cod, s.noteUnknownBooking(ctx, tenantID, sh, "lookup", fmt.Sprintf("%s parcel %s (%s) is cancelled there: "+
			"cancel the shipment here, then book again", sh.Courier, orDefault(p.TrackingID, "without a tracking code"), sh.MerchantRef))
	}
	if err != nil || p.TrackingID != "" {
		return p, cod, err
	}
	return courier.Parcel{}, cod, s.noteUnknownBooking(ctx, tenantID, sh, "lookup", fmt.Sprintf("%s booked %s (%s) but does not tell its "+
		"tracking code: check the %s panel, cancel the parcel there and here, then book again", sh.Courier, sh.MerchantRef, orDefault(p.Status, courier.StatusPending), sh.Courier))
}

// closeUnknownBooking closes a booking whose outcome is unknown when its order is cancelled. The courier's lookup
// tells: no parcel, and the shipment is cancelled; a parcel with its tracking id, and it is cancelled at the courier,
// then here. Otherwise (no lookup, the lookup down, a courier disabled since, a parcel without its tracking id or one the
// courier will not cancel) the shipment stays in the attention queue and its events say what to do: an operator
// cancels the parcel in the courier's panel, then the shipment here.
func (s *service) closeUnknownBooking(ctx context.Context, tenantID uuid.UUID, cfg Settings, sh Shipment, reason string) error {
	note := fmt.Sprintf("the order was cancelled while the outcome of its booking is unknown: check the %s panel for %s, "+
		"cancel the parcel there if it exists, then cancel the shipment here", sh.Courier, sh.MerchantRef)
	prov, err := s.courierFor(tenantID, cfg, sh.Courier)
	if f, ok := prov.(courier.ParcelFinder); err == nil && ok && contains(cfg.EnabledCouriers, sh.Courier) {
		var p courier.Parcel
		o, err := s.orderOf(ctx, tenantID, sh.OrderID)
		if err == nil {
			phone, _ := contracts.NormalizePhone(o.Customer.Phone) // what it was booked for (the simulator's ref key)
			p, err = f.FindParcel(ctx, courier.ParcelRequest{MerchantRef: sh.MerchantRef, RecipientPhone: phone})
		}
		switch {
		case errors.Is(err, courier.ErrNoParcel):
			_, err = s.cancelShipment(ctx, tenantID, sh.ID, reason)
			return err
		case err == nil && p.TrackingID != "":
			if _, err = prov.CancelParcel(ctx, p.TrackingID); err == nil {
				_, err = s.cancelShipment(ctx, tenantID, sh.ID, reason+": "+sh.Courier+" parcel "+p.TrackingID+" cancelled there")
				return err
			}
			note = fmt.Sprintf("the order was cancelled, but %s parcel %s (%s) could not be cancelled there: cancel it in the %s panel, "+
				"then the shipment here", sh.Courier, p.TrackingID, sh.MerchantRef, sh.Courier)
		}
	}
	return s.noteUnknownBooking(ctx, tenantID, sh, "order", note)
}

// noteUnknownBooking tells the operator who settles a booking whose outcome is unknown what to do: note, in its
// events, once (not again while it is the last), and only while the booking is still unknown.
func (s *service) noteUnknownBooking(ctx context.Context, tenantID uuid.UUID, sh Shipment, source, note string) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.shipment(ctx, tx, sh.ID, true)
		if n := len(cur.Events); err != nil || !bookingUnknown(cur) || n > 0 && cur.Events[n-1].Note == note {
			return err
		}
		cur.Events = append(cur.Events, ShipmentEvent{Status: ShipBooked, CourierStatus: courierStatusBookingUnknown, At: s.now(), Note: note, Source: source})
		return s.st.updateShipment(ctx, tx, &cur, s.now())
	})
}

// noteLiveParcel records a parcel Owletly booked and could not take back at the courier (cerr: Steadfast and Pathao
// have no cancel API, or the courier refused): it collects its COD unless an operator cancels it in the courier's panel.
// The booking it was booked for (none for a new booking whose write failed) goes to the attention queue with a note,
// which no cancel clears: a booking still unknown records the parcel as its own, so a cancel that read it without the
// parcel starts again (cancelShipment), and a cancelled or settled booking keeps its own. The audit log keeps it either
// way. It answers the booking as it now stands, and whether there is one.
func (s *service) noteLiveParcel(ctx context.Context, tenantID, shipmentID, orderID uuid.UUID, name string, p courier.Parcel, ref string, cerr error) (Shipment, bool) {
	ctx = context.WithoutCancel(ctx)
	s.d.Log.Error("shield: a parcel Owletly booked could not be cancelled at the courier", "tenant_id", tenantID, "order_id", orderID,
		"courier", name, "tracking", p.TrackingID, "merchant_ref", ref, "err", cerr)
	var cur Shipment
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		if shipmentID == uuid.Nil {
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.parcel.not_cancelled", Resource: "sales.order", ResourceID: orderID.String(),
				After: map[string]any{"courier": name, "tracking": p.TrackingID, "merchant_ref": ref, "error": cerr.Error()}, At: now})
		}
		var err error
		if cur, err = s.st.shipment(ctx, tx, shipmentID, true); err != nil {
			return err
		}
		status := orDefault(p.Status, courier.StatusPending)
		if bookingUnknown(cur) { // the parcel is the booking's now: it is no longer unknown
			cur.TrackingCode, cur.CourierStatus = &p.TrackingID, &status
			if p.ConsignmentID != "" {
				cur.ConsignmentID = &p.ConsignmentID
			}
		}
		if err := s.leaveLiveParcel(ctx, tx, &cur, p.TrackingID, status, cerr, now); err != nil {
			return err
		}
		return s.st.updateShipment(ctx, tx, &cur, now)
	})
	if err != nil {
		s.d.Log.Error("shield: a parcel Owletly could not cancel at the courier could not be recorded", "tenant_id", tenantID,
			"order_id", orderID, "courier", name, "tracking", p.TrackingID, "merchant_ref", ref, "err", err)
		return Shipment{}, false
	}
	return cur, shipmentID != uuid.Nil
}

// leaveLiveParcel puts sh, in tx, in the attention queue for the parcel trackingID (courier status status) the courier
// would not cancel (cerr), with a note (once) naming the parcel and its ref, and audits it; the caller writes sh.
func (s *service) leaveLiveParcel(ctx context.Context, tx pgx.Tx, sh *Shipment, trackingID, status string, cerr error, now time.Time) error {
	note := fmt.Sprintf("%s parcel %s (%s) is live there and Owletly could not cancel it: cancel it in the %s panel, "+
		"or it collects its COD", sh.Courier, trackingID, sh.MerchantRef, sh.Courier)
	sh.NeedsAttention = true
	if !slices.ContainsFunc(sh.Events, func(e ShipmentEvent) bool { return e.Note == note }) {
		sh.Events = append(sh.Events, ShipmentEvent{Status: sh.Status, CourierStatus: status, At: now, Note: note, Source: "booking"})
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.parcel.not_cancelled", Resource: "shield.shipment", ResourceID: sh.ID.String(),
		After: map[string]any{"order_id": sh.OrderID, "courier": sh.Courier, "tracking": trackingID, "merchant_ref": sh.MerchantRef, "error": cerr.Error()}, At: now})
}

// settlementFollows reports whether a settlement whose write failed leaves the parcel it holds (trackingID) to the next
// settlement: while the booking is still unknown and its order is not cancelled, or when a concurrent settlement
// recorded that parcel meanwhile. A cancelled order's booking is settled by nobody: its settle job books nothing, and
// its cancel may have asked the courier before this settlement booked the parcel, then cancel the shipment after this
// write rolled back. Then, or when it cannot tell, the parcel is taken back: one taken back by mistake is found
// cancelled by the next settlement, which leaves it to an operator; one left live collects a COD nobody records.
func (s *service) settlementFollows(ctx context.Context, tenantID, shipmentID, orderID uuid.UUID, trackingID string) bool {
	ctx = context.WithoutCancel(ctx)
	sh, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Shipment, error) { return s.st.shipment(ctx, tx, shipmentID, false) })
	switch {
	case err != nil:
		return false
	case !bookingUnknown(sh):
		return sh.TrackingCode != nil && *sh.TrackingCode == trackingID
	}
	o, err := s.orderOf(ctx, tenantID, orderID)
	return err == nil && o.Status != contracts.StatusCancelled
}

// claimBooking decides, in the booking's transaction, whether sh is written: not when a concurrent booking won (sh
// becomes it). A settlement locks the row of the booking it settles, so one settlement wins; the parcel of one that
// lost is an orphan to cancel at the courier unless it is the parcel the winner recorded.
func (s *service) claimBooking(ctx context.Context, tx pgx.Tx, sh *Shipment, settles bool, trackingID string) (write, orphan bool, err error) {
	if !settles {
		ex, err := s.st.activeShipment(ctx, tx, sh.OrderID)
		switch {
		case err != nil:
			return false, false, err
		case ex != nil:
			*sh = *ex // a concurrent booking won
			return false, false, nil
		}
		return true, false, nil
	}
	cur, err := s.st.shipment(ctx, tx, sh.ID, true)
	switch {
	case err != nil:
		return false, false, err
	case bookingUnknown(cur):
		return true, false, nil
	}
	*sh = cur // settled (or cancelled by an operator) meanwhile
	return false, cur.TrackingCode == nil || *cur.TrackingCode != trackingID, nil
}

// saveBooking writes a booked shipment: a new row, or the row of the booking whose outcome was unknown, now settled.
func (s *service) saveBooking(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sh *Shipment, settles bool, now time.Time) error {
	if !settles {
		return s.st.insertShipment(ctx, tx, tenantID, *sh)
	}
	if err := s.st.updateShipment(ctx, tx, sh, now); err != nil {
		return err
	}
	// a parcel booked now collects what is due now (updateShipment leaves the COD a booking was made with)
	_, err := tx.Exec(ctx, `UPDATE shield.shipments SET cod_amount_minor=$2 WHERE id=$1`, sh.ID, sh.CODAmountMinor)
	return err
}
