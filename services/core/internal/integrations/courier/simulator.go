// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Simulator is a deterministic, thread-safe, inspectable courier.
//
// Conventions (by the LAST DIGIT of the recipient/customer phone):
//
//	CustomerHistory: 0-1 no history · 2-6 good (10+d delivered, d%2 returned)
//	                 7 mixed (6/4) · 8 poor (3/7) · 9 bad (2/8)
//	Track final status (≥36h after booking): 9 → returned (refused), else delivered.
//	Track timeline: <2h pending · <12h picked_up · <36h in_transit · then final.
//	Fees: ৳60 inside Dhaka, ৳120 elsewhere; return fee = delivery fee.
//	CancelParcel: only while pending (before pickup).
//
// Tracking ids are self-describing (SIM-<NAME4>-<booked unix base36>-<digit><zone><hash6>),
// so Track also answers for parcels booked by another process or before a
// restart (multi-process dev, seeded data): the timeline is recomputed from the
// id. The in-memory map only adds overrides and inspection (Parcels()).
//
// Overrides: SetHistory, SetStatus, FailWith, LoseBookingAnswers, FindStatusOnly, RefuseTakenRefs, Before, After.
type Simulator struct {
	name   string
	clk    clock.Clock
	secret string

	mu         sync.Mutex
	order      []string              // tracking ids in booking order
	parcels    map[string]*simParcel // tracking id -> parcel
	byRef      map[string]string     // merchant ref + recipient phone -> tracking id (see refKey)
	history    map[string]History    // phone -> override
	lookups    []string              // phones looked up (in order)
	failures   ikit.Failures         // op -> error
	lost       []bool                // the next bookings whose answer is lost (BookingUnknown): whether each was booked first
	statusOnly bool                  // FindParcel answers the status alone, as Steadfast's lookup does
	refuse     bool                  // CreateParcel refuses a merchant ref it booked, as Steadfast does
	before     map[string]func()     // op -> the step a test runs as the next op starts
	after      map[string]func()     // op -> the step a test runs as the next op returns
}

type simParcel struct {
	Parcel
	req       ParcelRequest
	override  string
	cancelled *time.Time
}

// NewSimulator builds a simulator for cfg.Name (default "simulator").
func NewSimulator(cfg ikit.Config) *Simulator {
	clk := cfg.ClockOrReal()
	name := cfg.NameOr(ikit.SimulatorName)
	return &Simulator{name: name, clk: clk, secret: cfg.WebhookSecret, parcels: map[string]*simParcel{},
		byRef: map[string]string{}, history: map[string]History{}, failures: map[string]error{}, before: map[string]func(){},
		after: map[string]func(){}}
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// FailWith makes op ("create", "track", "cancel", "history", "find") fail with err until cleared with nil.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures.Set(op, err)
}

// LoseBookingAnswers makes the next bookings fail as if the courier's answer was lost (BookingUnknown), one per value:
// true books the parcel before the answer is lost (a connection dropped after the courier booked it), false does not
// (a 5xx before it did).
func (s *Simulator) LoseBookingAnswers(booked ...bool) {
	s.mu.Lock()
	s.lost = append(s.lost, booked...)
	s.mu.Unlock()
}

// FindStatusOnly makes FindParcel answer as Steadfast's lookup does: the parcel's status, not its tracking id.
func (s *Simulator) FindStatusOnly(on bool) {
	s.mu.Lock()
	s.statusOnly = on
	s.mu.Unlock()
}

// RefuseTakenRefs makes CreateParcel refuse a merchant ref it already booked, as Steadfast does ("the invoice has
// already been taken"), instead of answering the parcel booked under it.
func (s *Simulator) RefuseTakenRefs(on bool) {
	s.mu.Lock()
	s.refuse = on
	s.mu.Unlock()
}

// Before runs f (once) as the next op ("create", "find") starts, before it books or looks: what a test interleaves
// with a booking or a lookup.
func (s *Simulator) Before(op string, f func()) {
	s.mu.Lock()
	s.before[op] = f
	s.mu.Unlock()
}

// After runs f (once) as the next op ("create", "find") returns, its answer made: what a test interleaves after a
// booking or a lookup.
func (s *Simulator) After(op string, f func()) {
	s.mu.Lock()
	s.after[op] = f
	s.mu.Unlock()
}

// then runs the step a test set to follow op (s.mu not held).
func (s *Simulator) then(op string) {
	s.mu.Lock()
	f := s.after[op]
	delete(s.after, op)
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// interleave runs the step a test set for op (s.mu held, and released while the step runs).
func (s *Simulator) interleave(op string) {
	if f := s.before[op]; f != nil {
		delete(s.before, op)
		s.mu.Unlock()
		f()
		s.mu.Lock()
	}
}

// SetHistory overrides CustomerHistory for phone.
func (s *Simulator) SetHistory(phone string, h History) {
	s.mu.Lock()
	s.history[phone] = h
	s.mu.Unlock()
}

// SetStatus forces a parcel's current status (the parcel must be known to this instance).
func (s *Simulator) SetStatus(trackingID, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.parcels[trackingID]
	if !ok {
		return apperr.NotFound("parcel", trackingID)
	}
	p.override = status
	return nil
}

// Parcels returns parcels booked through this instance, in booking order.
func (s *Simulator) Parcels() []Parcel {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Parcel, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.parcels[id].Parcel)
	}
	return out
}

// Lookups returns the phones passed to CustomerHistory, in order.
func (s *Simulator) Lookups() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lookups...)
}

func (s *Simulator) prefix() string {
	p := strings.ToUpper(s.name)
	if len(p) > 4 {
		p = p[:4]
	}
	return p
}

func isDhaka(district string) bool { return strings.EqualFold(strings.TrimSpace(district), "dhaka") }

// SimTrackingID is the self-describing tracking id the simulator named name
// assigns to a parcel for merchantRef booked at bookedAt (exported for seeders
// and tests that need ids the simulator can track without having booked them).
func SimTrackingID(name, merchantRef, phone, district string, bookedAt time.Time) string {
	p := strings.ToUpper(name)
	if len(p) > 4 {
		p = p[:4]
	}
	zone := "O"
	if isDhaka(district) {
		zone = "D"
	}
	sum := sha256.Sum256([]byte(name + "|" + merchantRef))
	return fmt.Sprintf("SIM-%s-%s-%d%s%s", p, strconv.FormatInt(bookedAt.Unix(), 36), ikit.LastDigit(phone), zone,
		strings.ToUpper(hex.EncodeToString(sum[:3])))
}

type decodedID struct {
	bookedAt time.Time
	digit    int
	dhaka    bool
}

func decodeTrackingID(id string) (decodedID, bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 4 || parts[0] != "SIM" || len(parts[3]) != 8 {
		return decodedID{}, false
	}
	secs, err := strconv.ParseInt(parts[2], 36, 64)
	if err != nil || secs <= 0 {
		return decodedID{}, false
	}
	d := parts[3][0]
	if d < '0' || d > '9' || (parts[3][1] != 'D' && parts[3][1] != 'O') {
		return decodedID{}, false
	}
	return decodedID{bookedAt: time.Unix(secs, 0).UTC(), digit: int(d - '0'), dhaka: parts[3][1] == 'D'}, true
}

func feeFor(dhaka bool) int64 {
	if dhaka {
		return 6000 // ৳60 inside Dhaka
	}
	return 12000 // ৳120 outside Dhaka
}

// CreateParcel implements Provider.
func (s *Simulator) CreateParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	defer s.then("create")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.interleave("create")
	if err := s.failures["create"]; err != nil {
		return Parcel{}, err
	}
	var fes []apperr.FieldError
	if strings.TrimSpace(req.MerchantRef) == "" {
		fes = append(fes, apperr.Field("merchant_ref", "required", "merchant_ref is required"))
	}
	if strings.TrimSpace(req.RecipientPhone) == "" {
		fes = append(fes, apperr.Field("recipient_phone", "required", "recipient_phone is required"))
	}
	if strings.TrimSpace(req.Address) == "" {
		fes = append(fes, apperr.Field("address", "required", "address is required"))
	}
	if req.CODAmountMinor < 0 {
		fes = append(fes, apperr.Field("cod_amount_minor", "invalid", "must be >= 0"))
	}
	if len(fes) > 0 {
		return Parcel{}, apperr.Invalid("invalid parcel", fes...)
	}
	lost, booked := len(s.lost) > 0, false
	if lost {
		booked, s.lost = s.lost[0], s.lost[1:]
		if !booked {
			return Parcel{}, reached{ikit.Unavailable(s.name, errors.New("HTTP 502"))}
		}
	}
	if tid, ok := s.byRef[refKey(req)]; ok {
		switch {
		case lost: // the courier answered the taken ref (its parcel, or a refusal), and the answer was lost
			return Parcel{}, s.cutOff()
		case s.refuse:
			return Parcel{}, apperr.Unprocessable("courier_rejected", s.name+": the invoice has already been taken")
		}
		return s.parcels[tid].Parcel, nil
	}
	now := s.clk.Now()
	tid := SimTrackingID(s.name, req.MerchantRef, req.RecipientPhone, req.District, now)
	fee := feeFor(isDhaka(req.District))
	cur := req.Currency
	if cur == "" {
		cur = "BDT"
	}
	p := &simParcel{req: req, Parcel: Parcel{Provider: s.name, MerchantRef: req.MerchantRef, TrackingID: tid,
		ConsignmentID: "C" + strings.TrimPrefix(tid, "SIM-"+s.prefix()+"-"), Status: StatusPending, FeeMinor: fee,
		ReturnFeeMinor: fee, Currency: cur, CreatedAt: now}}
	s.parcels[tid] = p
	s.byRef[refKey(req)] = tid
	s.order = append(s.order, tid)
	if lost {
		return Parcel{}, s.cutOff()
	}
	return p.Parcel, nil
}

// cutOff is a booking's answer lost after the courier made it.
func (s *Simulator) cutOff() error {
	return reached{ikit.Unavailable(s.name, errors.New("the answer was cut off: unexpected EOF"))}
}

// FindParcel implements ParcelFinder: the parcel booked under req's merchant ref and recipient phone (refKey).
func (s *Simulator) FindParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	defer s.then("find")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.interleave("find")
	if err := s.failures["find"]; err != nil {
		return Parcel{}, err
	}
	tid, ok := s.byRef[refKey(req)]
	if !ok {
		return Parcel{}, ErrNoParcel
	}
	p := s.parcels[tid].Parcel
	if s.statusOnly {
		p = Parcel{Provider: p.Provider, MerchantRef: p.MerchantRef, Status: p.Status, Currency: p.Currency}
	}
	return p, nil
}

// refKey is the booking idempotency key. A live courier deduplicates merchant refs per merchant
// account; the simulator is one instance shared by every tenant of the process and tenants number
// orders alike ("SO-2026-000001"), so the recipient phone joins the key — otherwise tenant B's
// booking would return tenant A's parcel.
func refKey(req ParcelRequest) string {
	return req.MerchantRef + "|" + strings.TrimSpace(req.RecipientPhone)
}

// timeline computes the simulated tracking of a parcel booked at bookedAt.
func (s *Simulator) timeline(tid string, bookedAt time.Time, digit int, fee, cod int64, override string, cancelled *time.Time) Tracking {
	steps := []TrackEvent{{Status: StatusPending, At: bookedAt, Note: "booked"}}
	now := s.clk.Now()
	tr := Tracking{TrackingID: tid}
	if cancelled != nil {
		steps = append(steps, TrackEvent{Status: StatusCancelled, At: *cancelled, Note: "cancelled by merchant"})
	} else {
		el := now.Sub(bookedAt)
		if el >= 2*time.Hour {
			steps = append(steps, TrackEvent{Status: StatusPickedUp, At: bookedAt.Add(2 * time.Hour), Note: "picked up from merchant"})
		}
		if el >= 12*time.Hour {
			steps = append(steps, TrackEvent{Status: StatusInTransit, At: bookedAt.Add(12 * time.Hour), Note: "out for delivery"})
		}
		if el >= 36*time.Hour {
			if digit == 9 {
				steps = append(steps, TrackEvent{Status: StatusReturned, At: bookedAt.Add(36 * time.Hour), Note: "customer refused at the door"})
				tr.Reason, tr.ReturnFeeMinor = ReasonRefused, fee
			} else {
				steps = append(steps, TrackEvent{Status: StatusDelivered, At: bookedAt.Add(36 * time.Hour), Note: "delivered, COD collected"})
				tr.CODCollectedMinor = cod
			}
			tr.DeliveryFeeMinor = fee
		}
		if override != "" {
			steps = append(steps, TrackEvent{Status: override, At: now, Note: "simulator override"})
			switch override {
			case StatusReturned:
				tr.Reason, tr.ReturnFeeMinor, tr.CODCollectedMinor = ReasonRefused, fee, 0
			case StatusDelivered:
				tr.CODCollectedMinor, tr.Reason, tr.ReturnFeeMinor = cod, "", 0
			}
			tr.DeliveryFeeMinor = fee
		}
	}
	last := steps[len(steps)-1]
	tr.Status, tr.UpdatedAt, tr.Events = last.Status, last.At, steps
	return tr
}

// Track implements Provider.
func (s *Simulator) Track(ctx context.Context, trackingID string) (Tracking, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["track"]; err != nil {
		return Tracking{}, err
	}
	if p, ok := s.parcels[trackingID]; ok {
		tr := s.timeline(trackingID, p.CreatedAt, ikit.LastDigit(p.req.RecipientPhone), p.FeeMinor, p.req.CODAmountMinor, p.override, p.cancelled)
		p.Status = tr.Status
		return tr, nil
	}
	d, ok := decodeTrackingID(trackingID)
	if !ok {
		return Tracking{}, apperr.NotFound("parcel", trackingID)
	}
	// Booked elsewhere (other process / before a restart): the COD amount is unknown here.
	return s.timeline(trackingID, d.bookedAt, d.digit, feeFor(d.dhaka), 0, "", nil), nil
}

// CancelParcel implements Provider (only before pickup).
func (s *Simulator) CancelParcel(ctx context.Context, trackingID string) (Tracking, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["cancel"]; err != nil {
		return Tracking{}, err
	}
	p, ok := s.parcels[trackingID]
	var bookedAt time.Time
	digit, fee := 0, int64(0)
	if ok {
		bookedAt, digit, fee = p.CreatedAt, ikit.LastDigit(p.req.RecipientPhone), p.FeeMinor
	} else {
		d, dok := decodeTrackingID(trackingID)
		if !dok {
			return Tracking{}, apperr.NotFound("parcel", trackingID)
		}
		bookedAt, digit, fee = d.bookedAt, d.digit, feeFor(d.dhaka)
		p = &simParcel{Parcel: Parcel{Provider: s.name, TrackingID: trackingID, CreatedAt: bookedAt, FeeMinor: fee}}
		s.parcels[trackingID] = p
		s.order = append(s.order, trackingID)
	}
	if p.cancelled != nil {
		return s.timeline(trackingID, bookedAt, digit, fee, 0, "", p.cancelled), nil
	}
	cur := s.timeline(trackingID, bookedAt, digit, fee, 0, p.override, nil)
	if cur.Status != StatusPending {
		return Tracking{}, apperr.Unprocessable("parcel_not_cancellable", fmt.Sprintf("parcel is %s; only parcels awaiting pickup can be cancelled", cur.Status))
	}
	now := s.clk.Now()
	p.cancelled = &now
	p.Status = StatusCancelled
	return s.timeline(trackingID, bookedAt, digit, fee, 0, "", p.cancelled), nil
}

// CustomerHistory implements Provider.
func (s *Simulator) CustomerHistory(ctx context.Context, phone string) (History, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups = append(s.lookups, phone)
	if err := s.failures["history"]; err != nil {
		return History{}, err
	}
	now := s.clk.Now()
	if h, ok := s.history[phone]; ok {
		h.Provider, h.Phone, h.FetchedAt = s.name, phone, now
		if h.Total == 0 {
			h.Total = h.Delivered + h.Returned + h.Cancelled
		}
		return h, nil
	}
	d := ikit.LastDigit(phone)
	var del, ret int
	switch {
	case d <= 1:
	case d <= 6:
		del, ret = 10+d, d%2
	case d == 7:
		del, ret = 6, 4
	case d == 8:
		del, ret = 3, 7
	default:
		del, ret = 2, 8
	}
	return History{Provider: s.name, Phone: phone, Total: del + ret, Delivered: del, Returned: ret, FetchedAt: now}, nil
}

type webhookBody struct {
	TrackingID        string    `json:"tracking_id"`
	MerchantRef       string    `json:"merchant_ref"`
	Status            string    `json:"status"`
	At                time.Time `json:"at"`
	CODCollectedMinor int64     `json:"cod_collected_minor,omitempty"`
	Reason            string    `json:"reason,omitempty"`
}

// StatusWebhook builds a signed webhook for a parcel moving to status, as the
// courier would POST it to /hooks/shield/courier/<name> (exercise the real hook path).
func (s *Simulator) StatusWebhook(trackingID, status string) ([]byte, http.Header, error) {
	s.mu.Lock()
	p, ok := s.parcels[trackingID]
	s.mu.Unlock()
	wb := webhookBody{TrackingID: trackingID, Status: status, At: s.clk.Now()}
	switch {
	case ok:
		wb.MerchantRef = p.MerchantRef
		if status == StatusDelivered {
			wb.CODCollectedMinor = p.req.CODAmountMinor
		}
	default:
		if _, dok := decodeTrackingID(trackingID); !dok {
			return nil, nil, apperr.NotFound("parcel", trackingID)
		}
	}
	if status == StatusReturned {
		wb.Reason = ReasonRefused
	}
	body, h := ikit.SignedJSON(s.secret, wb)
	return body, h, nil
}

// ParseStatusWebhook implements Provider (verifies X-Owletly-Signature when a secret is configured).
func (s *Simulator) ParseStatusWebhook(body []byte, h http.Header) (StatusUpdate, error) {
	var wb webhookBody
	signed, err := ikit.ParseSigned(s.secret, body, h, &wb)
	if err != nil {
		return StatusUpdate{}, err
	}
	if wb.TrackingID == "" || wb.Status == "" {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", "tracking_id and status are required")
	}
	return StatusUpdate{TrackingID: wb.TrackingID, MerchantRef: wb.MerchantRef, Status: wb.Status, At: wb.At,
		CODCollectedMinor: wb.CODCollectedMinor, Reason: wb.Reason, Signed: signed}, nil
}

// AsSimulator returns p as *Simulator (tests).
func AsSimulator(p Provider) (*Simulator, error) { return ikit.AsSimulator[*Simulator]("courier", p) }
