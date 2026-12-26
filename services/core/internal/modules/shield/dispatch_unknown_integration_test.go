package shield_test

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1565: a booking whose answer was lost (the request may have reached the courier) failed as an outage and left
// nothing behind, so the next booking was refused by Steadfast ("invoice has already been taken") or, under the
// next ref, booked the parcel twice. It is recorded as a booking whose outcome is unknown, which holds the order's place,
// and is settled by the courier's own lookup by merchant ref: the parcel the courier booked becomes the shipment's, or
// the order is booked under the same ref when the courier has none. Never twice.
func TestBookingWhoseAnswerWasLostIsSettledByTheCourier(t *testing.T) {
	for _, booked := range []bool{true, false} {
		name := map[bool]string{true: "the courier booked it", false: "the courier did not book it"}[booked]
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			sf := h.courierSim(t, "steadfast")
			o := h.newOrder(t, "+8801711000005", 150000, 6000)
			h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)

			sf.LoseBookingAnswers(booked)
			// the booking answers the courier's outage as it did before (a 500 internal, reported with F6)
			testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"), 500)
			v := h.view(t, o.ID)
			if len(v.Shipments) != 1 {
				t.Fatalf("the booking whose outcome is unknown is recorded: %+v", v.Shipments)
			}
			u := v.Shipments[0]
			if u.Status != shield.ShipBooked || u.TrackingCode != nil || u.CourierStatus == nil || *u.CourierStatus != "booking_unknown" ||
				!u.NeedsAttention || u.Attempt != 1 || strings.Contains(u.MerchantRef, "-R") {
				t.Fatalf("unknown booking %+v", u)
			}
			assertNothingBooked(t, h, o, contracts.StatusReadyForDispatch) // an unknown booking moves nothing

			h.advance(t, 2*time.Minute) // the settle job asks the courier by merchant ref
			sh := h.view(t, o.ID).Shipments
			if len(sh) != 1 || sh[0].ID != u.ID || sh[0].TrackingCode == nil || sh[0].NeedsAttention || sh[0].MerchantRef != u.MerchantRef ||
				sh[0].CourierStatus == nil || *sh[0].CourierStatus != courier.StatusPending {
				t.Fatalf("settled shipment %+v", sh)
			}
			parcels := sf.Parcels()
			if len(parcels) != 1 || parcels[0].TrackingID != *sh[0].TrackingCode || parcels[0].MerchantRef != u.MerchantRef {
				t.Fatalf("the courier has %d parcels: %+v", len(parcels), parcels)
			}
			snap, _ := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID)
			if snap.Status != contracts.StatusDispatched || snap.TrackingID != *sh[0].TrackingCode {
				t.Fatalf("the order follows the settled booking: %+v", snap)
			}
			if b := h.outbox(t, h.env.Tenant, shield.EvParcelBooked); len(b) != 1 || b[0]["tracking_id"] != *sh[0].TrackingCode {
				t.Fatalf("parcel.booked %+v", b)
			}
			// booking again (by hand) returns the settled parcel
			again := testkit.JSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}))
			if again.ID != u.ID || len(sf.Parcels()) != 1 {
				t.Fatalf("booking again: %+v, %d parcels", again, len(sf.Parcels()))
			}
		})
	}
}

// BUG-1565: where the courier cannot tell (here its lookup is down; Pathao and RedX have none), the booking whose outcome
// is unknown stays: booking the order again books nothing (here the lookup's outage answers), and an operator settles
// it. Having checked
// the courier's panel, the operator cancels it, and the order is booked again under the next ref.
func TestBookingWhoseOutcomeIsUnknownIsSettledByAnOperator(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	o := h.newOrder(t, "+8801711000006", 150000, 6000)
	h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)
	sf.LoseBookingAnswers(false)
	sf.FailWith("find", ikit.Unavailable("steadfast", errors.New("HTTP 502")))

	testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"), 500)
	h.advance(t, 2*time.Minute)
	if rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "pathao"}, "warehouse"); rec.Code != 500 {
		t.Fatalf("booking again while the courier cannot tell: %d %s", rec.Code, rec.Body)
	}
	u := h.view(t, o.ID).Shipments
	if len(u) != 1 || u[0].TrackingCode != nil || u[0].Courier != "steadfast" || !u[0].NeedsAttention || len(sf.Parcels()) != 0 {
		t.Fatalf("still unknown, nothing booked: %+v, %d parcels", u, len(sf.Parcels()))
	}

	rec := h.do(t, "POST", "/v1/shield/shipments/"+u[0].ID.String()+"/cancel", map[string]any{"reason": "not in the Steadfast panel"}, "warehouse")
	if got := testkit.StatusJSON[shield.Shipment](t, rec, 200); got.Status != shield.ShipCancelled {
		t.Fatalf("the operator's cancel: %+v", got)
	}
	sf.FailWith("find", nil)
	rb := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"), 201)
	if rb.Attempt != 2 || !strings.HasSuffix(rb.MerchantRef, "-R2") || rb.TrackingCode == nil || len(sf.Parcels()) != 1 {
		t.Fatalf("booked again after the operator settled it: %+v, %d parcels", rb, len(sf.Parcels()))
	}
	if st := h.orders.status(o.ID); st != contracts.StatusDispatched {
		t.Fatalf("order %s", st)
	}
}

// BUG-1565 (review): Steadfast's lookup tells that it booked the parcel but not its tracking code. The settle job then
// leaves the booking to an operator and says why, once (the next settlements add nothing), and succeeds rather than
// retrying; the operator's cancel takes the shipment out of the attention queue.
func TestBookingTheCourierFindsWithoutItsTrackingCodeIsLeftToAnOperator(t *testing.T) {
	h, sf, o, _ := lostBooking(t, "+8801711000007", true)
	sf.FindStatusOnly(true)
	h.advance(t, 2*time.Minute)
	if n := testkit.PlatformScalar[int](t, h.env.DB, `SELECT count(*) FROM platform.jobs WHERE tenant_id = $1 AND unique_key LIKE 'shield:settle:%' AND status = 'done'`, h.env.Tenant); n != 1 {
		t.Fatalf("the settle job ends as done: %d", n)
	}
	again := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
	u := h.view(t, o.ID).Shipments
	if len(u) != 1 || u[0].ID != again.ID || u[0].TrackingCode != nil || u[0].CourierStatus == nil || *u[0].CourierStatus != "booking_unknown" || !u[0].NeedsAttention {
		t.Fatalf("still unknown: %+v", u)
	}
	ev := u[0].Events
	if len(ev) != 2 || ev[1].Source != "lookup" || !strings.Contains(ev[1].Note, "does not tell its tracking code") || !strings.Contains(ev[1].Note, u[0].MerchantRef) {
		t.Fatalf("the operator's note, once: %+v", ev)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch || len(h.outbox(t, h.env.Tenant, shield.EvParcelBooked)) != 0 || len(sf.Parcels()) != 1 {
		t.Fatalf("nothing moves: order %s, %d parcels", st, len(sf.Parcels()))
	}
	queue := func() int {
		rec := h.do(t, "GET", "/v1/shield/shipments?needs_attention=true", nil, "warehouse")
		return len(testkit.StatusJSON[httpx.Page[shield.Shipment]](t, rec, 200).Data)
	}
	if n := queue(); n != 1 {
		t.Fatalf("the attention queue lists the unknown booking: %d", n)
	}
	c := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments/"+u[0].ID.String()+"/cancel",
		map[string]any{"reason": "cancelled in the Steadfast panel"}, "warehouse"), 200)
	if c.Status != shield.ShipCancelled || c.NeedsAttention {
		t.Fatalf("the operator settled it: %+v", c)
	}
	if n := queue(); n != 0 {
		t.Fatalf("the settled booking leaves the attention queue: %d", n)
	}
}

// BUG-1565 (review): a booking settled by booking the order now collects what is due now (the shopper paid part of it
// meanwhile); a parcel the courier did book collects what it was booked with.
func TestSettledBookingCollectsTheCODOfItsParcel(t *testing.T) {
	for _, booked := range []bool{true, false} {
		name := map[bool]string{true: "found", false: "booked now"}[booked]
		t.Run(name, func(t *testing.T) {
			h, _, o, u := lostBooking(t, "+8801711000008", booked)
			before := u.CODAmountMinor

			h.orders.setPaid(o.ID, 50000)
			h.advance(t, 2*time.Minute)
			want := map[bool]int64{true: before, false: before - 50000}[booked]
			sh := h.view(t, o.ID).Shipments
			if len(sh) != 1 || sh[0].TrackingCode == nil || sh[0].CODAmountMinor != want {
				t.Fatalf("COD %+v, want %d (booked with %d)", sh, want, before)
			}
			if b := h.outbox(t, h.env.Tenant, shield.EvParcelBooked); len(b) != 1 || b[0]["cod_amount_minor"] != float64(want) {
				t.Fatalf("parcel.booked %+v, want COD %d", b, want)
			}
		})
	}
}

// BUG-1565 (review): settlements that overlap (the settle job, the auto-dispatch job's retries, a booking by hand)
// settle the booking once: the settling write locks the row, and the others answer the parcel it recorded. That holds
// whether the courier booked the parcel before its answer was lost or the settlements book it now under the ref, and
// whether the courier then answers a taken ref with its parcel (the simulator) or refuses it (Steadfast).
func TestOverlappingSettlementsSettleTheBookingOnce(t *testing.T) {
	for _, tc := range []struct {
		name           string
		booked, refuse bool
	}{{"found", true, false}, {"booked now", false, false}, {"booked now, a taken ref refused", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000009", tc.booked)
			sf.RefuseTakenRefs(tc.refuse)

			const n = 8
			tok := h.env.Token(t, "warehouse")
			codes, ids := make([]int, n), make([]shield.Shipment, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					rec := h.env.Do(t, "POST", "/v1/shield/shipments", tok, map[string]any{"order_id": o.ID})
					codes[i] = rec.Code
					_ = json.Unmarshal(rec.Body.Bytes(), &ids[i])
				}()
			}
			wg.Wait()
			p, _ := onlyParcel(t, h, sf)
			for i := range n {
				if codes[i] != 201 || ids[i].ID != u.ID || ids[i].TrackingCode == nil || *ids[i].TrackingCode != p.TrackingID {
					t.Fatalf("settlement %d: %d %+v", i, codes[i], ids[i])
				}
			}
			assertSettledOnce(t, h, sf, u)
		})
	}
}

// BUG-1565 (review): a settlement that books the ref after another settlement booked it is refused by Steadfast ("the
// invoice has already been taken"); it looks the ref up again and answers the parcel the other recorded, not a 422.
func TestSettlementRefusedAfterAnotherBookedTheRefAnswersThatParcel(t *testing.T) {
	h, sf, o, u := lostBooking(t, "+8801711000011", false)
	sf.RefuseTakenRefs(true)
	var other shield.Shipment
	sf.Before("create", func() { // the other settlement books the ref and records it between this one's lookup and booking
		other = testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
	})
	got := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
	if other.TrackingCode == nil || got.ID != u.ID || got.TrackingCode == nil || *got.TrackingCode != *other.TrackingCode || len(sf.Parcels()) != 1 {
		t.Fatalf("the refused settlement answers the other's parcel: %+v / %+v, %d parcels", got, other, len(sf.Parcels()))
	}
	assertSettledOnce(t, h, sf, u)
}

// BUG-1565 (review): a settlement whose write fails (here the order cannot move to dispatched for a moment) leaves the
// parcel it found to the next settlement: it never cancels the courier's parcel of the booking, which is still unknown.
func TestSettlementWhoseWriteFailsKeepsTheParcelItFound(t *testing.T) {
	h, sf, o, u := lostBooking(t, "+8801711000012", true)
	sf.Before("find", func() { h.orders.setStatus(o.ID, contracts.StatusPendingVerification) })
	if rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"); rec.Code < 400 {
		t.Fatalf("the settlement's write fails: %d %s", rec.Code, rec.Body)
	}
	p, tr := onlyParcel(t, h, sf)
	if tr.Status == courier.StatusCancelled {
		t.Fatalf("the parcel found is kept: %+v", tr)
	}
	if sh := h.view(t, o.ID).Shipments; len(sh) != 1 || sh[0].TrackingCode != nil || !sh[0].NeedsAttention {
		t.Fatalf("still unknown: %+v", sh)
	}

	h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)
	got := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
	if got.ID != u.ID || got.TrackingCode == nil || *got.TrackingCode != p.TrackingID || got.CourierStatus == nil || *got.CourierStatus != courier.StatusPending {
		t.Fatalf("the next settlement records the live parcel: %+v", got)
	}
	assertSettledOnce(t, h, sf, u)
}

// BUG-1565 (review): an order cancelled while its booking's outcome is unknown closes the booking by the courier's
// lookup: no parcel, and the shipment is cancelled; a parcel, and it is cancelled at the courier, then the shipment.
// Where that cannot be done (the lookup down, a lookup that answers without the tracking code as Steadfast's does, a
// parcel the courier will not cancel) the shipment stays in the attention queue with a note for the operator; before,
// the cancel silently closed it and left the parcel live.
func TestCancelledOrderClosesItsUnknownBooking(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		booked, closed, statusOnly bool
		fail                       string // the courier operation that fails
		note                       string // what the operator is told (when not closed)
	}{
		{name: "the courier has no parcel", closed: true},
		{name: "the courier booked it", booked: true, closed: true},
		{name: "the lookup is down", booked: true, fail: "find", note: "the order was cancelled while the outcome of its booking is unknown"},
		{name: "the lookup tells the status alone", booked: true, statusOnly: true, note: "the order was cancelled while the outcome of its booking is unknown"},
		{name: "the courier will not cancel it", booked: true, fail: "cancel", note: "could not be cancelled there"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000013", tc.booked)
			sf.FindStatusOnly(tc.statusOnly)
			if tc.fail != "" {
				sf.FailWith(tc.fail, ikit.Unavailable("steadfast", errors.New("HTTP 502")))
			}
			h.orders.setStatus(o.ID, contracts.StatusCancelled)
			h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
			h.advance(t, 2*time.Minute) // the settle job books nothing for a cancelled order

			sh := h.view(t, o.ID).Shipments
			if len(sh) != 1 || sh[0].ID != u.ID {
				t.Fatalf("shipments %+v", sh)
			}
			parcels := sf.Parcels()
			if len(parcels) != map[bool]int{true: 1, false: 0}[tc.booked] || len(h.outbox(t, h.env.Tenant, shield.EvParcelBooked)) != 0 {
				t.Fatalf("nothing is booked: %d parcels", len(parcels))
			}
			queued := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.shipments WHERE id = $1 AND needs_attention`, u.ID)
			if tc.closed {
				if sh[0].Status != shield.ShipCancelled || queued != 0 {
					t.Fatalf("the booking is closed: %+v (attention %d)", sh[0], queued)
				}
				if tc.booked {
					tr, err := sf.Track(h.ctx, parcels[0].TrackingID)
					if err != nil || tr.Status != courier.StatusCancelled || !strings.Contains(sh[0].Events[len(sh[0].Events)-1].Note, parcels[0].TrackingID) {
						t.Fatalf("the parcel is cancelled at the courier: %+v %v / %+v", tr, err, sh[0].Events)
					}
				}
				return
			}
			ev := sh[0].Events[len(sh[0].Events)-1]
			if sh[0].Status != shield.ShipBooked || sh[0].TrackingCode != nil || queued != 1 || ev.Source != "order" || !strings.Contains(ev.Note, tc.note) {
				t.Fatalf("left to an operator: %+v (attention %d)", sh[0], queued)
			}
			if tr, err := sf.Track(h.ctx, parcels[0].TrackingID); err != nil || tr.Status == courier.StatusCancelled {
				t.Fatalf("the parcel is the operator's to cancel: %+v %v", tr, err)
			}
		})
	}
}

// BUG-1565 (review): a courier the merchant disabled since the booking whose outcome is unknown is never asked: the
// booking is left to an operator, with a note, whether a booking by hand or the settle job settles it (the settle job
// ended as a permanent failure before, at the enabled-courier check, with no note), and whether or not its adapter
// still resolves (its credentials may be removed with it: before, that failure answered first).
func TestUnknownBookingWithADisabledCourierIsLeftToAnOperator(t *testing.T) {
	for _, byHand := range []bool{true, false} {
		t.Run(map[bool]string{true: "a booking by hand", false: "the settle job"}[byHand], func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000014", true)
			h.setSettings(t, h.env.Tenant, map[string]any{"enabled_couriers": []string{"pathao", "redx"}, "default_courier": "pathao"})
			shield.UnresolveCourierForTest(t, h.env.Tenant, "steadfast") // and its credentials removed (fourth review)
			sf.Before("find", func() { t.Error("the disabled courier is asked") })
			sf.Before("create", func() { t.Error("the disabled courier books") })

			if byHand {
				testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "pathao"}, "warehouse"), 201)
			} else {
				h.advance(t, 2*time.Minute)
				if n := testkit.PlatformScalar[int](t, h.env.DB, `SELECT count(*) FROM platform.jobs WHERE tenant_id = $1 AND unique_key LIKE 'shield:settle:%' AND status = 'done'`, h.env.Tenant); n != 1 {
					t.Fatalf("the settle job ends as done: %d", n)
				}
			}
			got := h.view(t, o.ID).Shipments
			if len(got) != 1 {
				t.Fatalf("shipments %+v", got)
			}
			ev := got[0].Events[len(got[0].Events)-1]
			if got[0].ID != u.ID || got[0].Courier != "steadfast" || got[0].TrackingCode != nil || !got[0].NeedsAttention || !strings.Contains(ev.Note, "steadfast is no longer enabled") {
				t.Fatalf("left to an operator: %+v", got[0])
			}
			if len(sf.Parcels()) != 1 || len(h.outbox(t, h.env.Tenant, shield.EvParcelBooked)) != 0 {
				t.Fatalf("nothing is booked: %d parcels", len(sf.Parcels()))
			}
		})
	}
}

// BUG-1565 (third review): a parcel the courier's lookup finds cancelled there (cancelled in its panel, or taken back
// by a settlement that could not tell whether another follows) is never recorded as booked: the booking is left to an
// operator, with a note.
func TestUnknownBookingWhoseParcelIsCancelledAtTheCourierIsLeftToAnOperator(t *testing.T) {
	h, sf, o, u := lostBooking(t, "+8801711000017", true)
	p, _ := onlyParcel(t, h, sf)
	if _, err := sf.CancelParcel(h.ctx, p.TrackingID); err != nil {
		t.Fatal(err)
	}
	h.advance(t, 2*time.Minute)
	sh := h.view(t, o.ID).Shipments
	if len(sh) != 1 || sh[0].ID != u.ID || sh[0].TrackingCode != nil || !sh[0].NeedsAttention ||
		!strings.Contains(sh[0].Events[len(sh[0].Events)-1].Note, p.TrackingID+" ("+u.MerchantRef+") is cancelled there") {
		t.Fatalf("left to an operator: %+v", sh)
	}
	assertNothingBooked(t, h, o, contracts.StatusReadyForDispatch)
}

// BUG-1565 (third review, A): the order is cancelled while a settlement books the ref its courier had no parcel under.
// The cancel's lookup answers before the parcel exists, so the cancel finds nothing, and it cancels the shipment after
// the settlement's write failed (a cancelled order is not dispatched). No settlement follows a cancelled order, so the
// failed settlement takes back the parcel it booked; before, the parcel stayed live with its COD, the order and the
// shipment cancelled and nobody told. Where the courier cannot cancel it (Steadfast, Pathao: fourth review), the
// cancelled shipment records the parcel and stays in the attention queue with a note.
func TestSettlementBookingTheRefOfACancelledOrderTakesItsParcelBack(t *testing.T) {
	for _, noCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "the courier cancels it", true: "the courier cannot cancel it"}[noCancel], func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000015", false)
			if noCancel {
				sf.FailWith("cancel", courier.ErrUnsupported)
			}
			m := findShield(t, h)
			looked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			letGo := sync.OnceFunc(func() { close(release) })
			t.Cleanup(letGo)
			sf.Before("create", func() { // the settlement found no parcel and books one now: the order is cancelled meanwhile
				h.orders.setStatus(o.ID, contracts.StatusCancelled)
				sf.After("find", func() { close(looked); <-release }) // the cancel's lookup answered (no parcel); it waits
				go func() { done <- shield.AbortOnCancelForTest(m, h.env.Tenant, o.ID, "customer changed their mind") }()
				<-looked
			})
			if rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"); rec.Code != 409 {
				t.Fatalf("the settlement's write fails: %d %s", rec.Code, rec.Body)
			}
			letGo() // the cancel cancels the shipment once the settlement's write rolled back
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			h.advance(t, 2*time.Minute) // the settle job books nothing for the cancelled booking

			sh := h.view(t, o.ID).Shipments
			p, tr := onlyParcel(t, h, sf)
			if len(sh) != 1 || sh[0].ID != u.ID || sh[0].Status != shield.ShipCancelled {
				t.Fatalf("the cancel stands: %+v", sh)
			}
			if noCancel {
				if sh[0].TrackingCode == nil || *sh[0].TrackingCode != p.TrackingID || tr.Status == courier.StatusCancelled {
					t.Fatalf("the live parcel is recorded on the cancelled shipment: %+v / %+v", sh[0], tr)
				}
				assertLiveParcelNoted(t, h, sh[0], p)
			} else if sh[0].TrackingCode != nil || sh[0].NeedsAttention || tr.Status != courier.StatusCancelled {
				t.Fatalf("the parcel the failed settlement booked is taken back: %+v / %+v", sh[0], tr)
			}
			assertNothingBooked(t, h, o, contracts.StatusCancelled)
		})
	}
}

// BUG-1565 (third review, B): an operator cancels a booking whose outcome is unknown while a settlement records the
// parcel it found: the cancel reads the shipment without its tracking code, and the settlement commits between that
// read and the cancel's lock. The cancel then cancels the parcel at the courier too; before, it cancelled the shipment
// alone and left the parcel live with its COD. Where the courier cannot cancel it (Steadfast, Pathao: fourth review),
// the cancelled shipment stays in the attention queue with a note, since the operator never saw that parcel. (The step
// runs inside the settlement's transaction, where no courier call is made, so the fake sales' AttachTracking drives
// it rather than the simulator.)
func TestBookingSettledWhileItIsCancelledIsCancelledAtTheCourier(t *testing.T) {
	for _, noCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "the courier cancels it", true: "the courier cannot cancel it"}[noCancel], func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000016", true)
			if noCancel {
				sf.FailWith("cancel", courier.ErrUnsupported)
			}
			tok := h.env.Token(t, "warehouse")
			cancel := make(chan *httptest.ResponseRecorder, 1)
			h.orders.beforeAttach(func() { // the settlement holds the shipment's row: the cancel reads it, then waits for it
				go func() {
					cancel <- h.env.Do(t, "POST", "/v1/shield/shipments/"+u.ID.String()+"/cancel", tok, map[string]any{"reason": "booked again by phone"})
				}()
				waitForRowLock(t, h)
			})
			got := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
			c := testkit.StatusJSON[shield.Shipment](t, <-cancel, 200)
			p, tr := onlyParcel(t, h, sf)
			if got.TrackingCode == nil || *got.TrackingCode != p.TrackingID || c.ID != u.ID || c.Status != shield.ShipCancelled ||
				c.TrackingCode == nil || *c.TrackingCode != p.TrackingID {
				t.Fatalf("settled, then cancelled: %+v / %+v", got, c)
			}
			if noCancel {
				if tr.Status == courier.StatusCancelled {
					t.Fatalf("the courier cannot cancel it: %+v", tr)
				}
				assertLiveParcelNoted(t, h, c, p)
			} else if tr.Status != courier.StatusCancelled || c.NeedsAttention {
				t.Fatalf("the settled parcel is cancelled at the courier: %+v / %+v", tr, c)
			}
		})
	}
}

// waitForRowLock waits until a request of the test waits for a shield.shipments row that another transaction holds
// (the waiter holds the row's tuple lock and waits for the holder's transaction).
func waitForRowLock(t *testing.T, h *harness) {
	t.Helper()
	for range 500 {
		if testkit.PlatformScalar[int](t, h.env.DB, `SELECT count(*) FROM pg_locks w JOIN pg_locks r ON r.pid = w.pid
			WHERE NOT w.granted AND r.locktype = 'tuple' AND r.relation = 'shield.shipments'::regclass`) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no request waits for the shipment's row")
}

// BUG-1565 (review): an operator who cancels the booking while a settlement asks the courier settles it: the settlement
// writes nothing over the cancelled shipment and takes back the parcel it found, or, where the courier cannot cancel
// it (Steadfast, Pathao: fourth review), puts the cancelled shipment back in the attention queue with a note.
func TestBookingCancelledWhileItIsSettledStaysCancelled(t *testing.T) {
	for _, noCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "the courier cancels it", true: "the courier cannot cancel it"}[noCancel], func(t *testing.T) {
			h, sf, o, u := lostBooking(t, "+8801711000010", true)
			if noCancel {
				sf.FailWith("cancel", courier.ErrUnsupported)
			}
			sf.Before("find", func() {
				testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments/"+u.ID.String()+"/cancel", map[string]any{"reason": "booked again by phone"}, "warehouse"), 200)
			})
			got := testkit.StatusJSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}, "warehouse"), 201)
			sh := h.view(t, o.ID).Shipments
			if got.ID != u.ID || got.Status != shield.ShipCancelled || got.NeedsAttention != noCancel || len(sh) != 1 ||
				sh[0].Status != shield.ShipCancelled || sh[0].TrackingCode != nil {
				t.Fatalf("the operator's cancel stands: %+v / %+v", got, sh)
			}
			p, tr := onlyParcel(t, h, sf)
			if noCancel {
				if tr.Status == courier.StatusCancelled {
					t.Fatalf("the courier cannot cancel it: %+v", tr)
				}
				assertLiveParcelNoted(t, h, sh[0], p)
			} else if tr.Status != courier.StatusCancelled || sh[0].NeedsAttention {
				t.Fatalf("the parcel found is taken back: %+v / %+v", tr, sh[0])
			}
			assertNothingBooked(t, h, o, contracts.StatusReadyForDispatch)
		})
	}
}

// BUG-1565 (fourth review): a new booking whose write fails (the order moved on between the read and the booking) takes
// its parcel back; where the courier cannot cancel it, no shipment holds it, so the audit log names the parcel and
// its ref under the order (before, a warning in the log was all).
func TestBookingWhoseWriteFailsTakesItsParcelBack(t *testing.T) {
	for _, noCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "the courier cancels it", true: "the courier cannot cancel it"}[noCancel], func(t *testing.T) {
			h := newHarness(t)
			sf := h.courierSim(t, "steadfast")
			if noCancel {
				sf.FailWith("cancel", courier.ErrUnsupported)
			}
			o := h.newOrder(t, "+8801711000018", 150000, 6000)
			h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)
			sf.After("create", func() { h.orders.setStatus(o.ID, contracts.StatusPendingVerification) })
			if rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"); rec.Code < 400 {
				t.Fatalf("the booking's write fails: %d %s", rec.Code, rec.Body)
			}
			p, tr := onlyParcel(t, h, sf)
			audited := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM platform.audit_log WHERE action = 'shield.parcel.not_cancelled'
				AND resource = 'sales.order' AND resource_id = $1 AND after->>'tracking' = $2 AND after->>'merchant_ref' = $3`, o.ID.String(), p.TrackingID, p.MerchantRef)
			shipments := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.shipments WHERE order_id = $1`, o.ID)
			if shipments != 0 || (tr.Status == courier.StatusCancelled) == noCancel || audited != map[bool]int{true: 1}[noCancel] {
				t.Fatalf("taken back or audited: %+v, audited %d", tr, audited)
			}
		})
	}
}

// lostBooking books an order with Steadfast whose answer is lost (booked: whether the courier booked the parcel first)
// and returns the booking whose outcome is unknown.
func lostBooking(t *testing.T, phone string, booked bool) (*harness, *courier.Simulator, contracts.OrderSnapshot, shield.Shipment) {
	t.Helper()
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	o := h.newOrder(t, phone, 150000, 6000)
	h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)
	sf.LoseBookingAnswers(booked)
	testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"), 500)
	return h, sf, o, h.view(t, o.ID).Shipments[0]
}

// assertSettledOnce checks the booking u was settled once: one shield.parcel.booked, one audit row, and the parcel the
// courier holds never taken back.
func assertSettledOnce(t *testing.T, h *harness, sf *courier.Simulator, u shield.Shipment) {
	t.Helper()
	if b := h.outbox(t, h.env.Tenant, shield.EvParcelBooked); len(b) != 1 {
		t.Fatalf("parcel.booked %d times", len(b))
	}
	if a := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM platform.audit_log WHERE action = 'shield.parcel.booked' AND resource_id = $1`, u.ID.String()); a != 1 {
		t.Fatalf("audited %d times", a)
	}
	if _, tr := onlyParcel(t, h, sf); tr.Status == courier.StatusCancelled {
		t.Fatalf("the recorded parcel is never taken back: %+v", tr)
	}
}

// assertNothingBooked checks the order is still want and no shield.parcel.booked was published.
func assertNothingBooked(t *testing.T, h *harness, o contracts.OrderSnapshot, want contracts.OrderStatus) {
	t.Helper()
	if st, b := h.orders.status(o.ID), h.outbox(t, h.env.Tenant, shield.EvParcelBooked); st != want || len(b) != 0 {
		t.Fatalf("nothing is booked: order %s, parcel.booked %+v", st, b)
	}
}

// assertLiveParcelNoted checks sh is in the attention queue for the parcel p the courier could not cancel, with a
// note naming it and its ref, and audited once.
func assertLiveParcelNoted(t *testing.T, h *harness, sh shield.Shipment, p courier.Parcel) {
	t.Helper()
	want := p.TrackingID + " (" + sh.MerchantRef + ") is live there and Owletly could not cancel it"
	noted := slices.ContainsFunc(sh.Events, func(e shield.ShipmentEvent) bool { return strings.Contains(e.Note, want) })
	queued := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.shipments WHERE id = $1 AND needs_attention`, sh.ID)
	audited := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM platform.audit_log WHERE action = 'shield.parcel.not_cancelled'
		AND resource_id = $1 AND after->>'tracking' = $2`, sh.ID.String(), p.TrackingID)
	if !sh.NeedsAttention || !noted || queued != 1 || audited != 1 {
		t.Fatalf("the live parcel %s is noted for an operator (queued %d, audited %d): %+v", p.TrackingID, queued, audited, sh)
	}
}

// onlyParcel returns the one parcel the courier holds, and its tracking.
func onlyParcel(t *testing.T, h *harness, sf *courier.Simulator) (courier.Parcel, courier.Tracking) {
	t.Helper()
	parcels := sf.Parcels()
	if len(parcels) != 1 {
		t.Fatalf("%d parcels", len(parcels))
	}
	tr, err := sf.Track(h.ctx, parcels[0].TrackingID)
	if err != nil {
		t.Fatal(err)
	}
	return parcels[0], tr
}
