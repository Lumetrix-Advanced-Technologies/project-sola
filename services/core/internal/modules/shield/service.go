package shield

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type metrics struct {
	assessments *prometheus.CounterVec
	score       *prometheus.HistogramVec
	duration    *prometheus.HistogramVec
	historyErr  *prometheus.CounterVec
	calls       *prometheus.CounterVec
	advance     *prometheus.CounterVec
	parcels     *prometheus.CounterVec
	webhooks    *prometheus.CounterVec
}

type service struct {
	d   *module.Deps
	st  store
	met metrics
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	if d.Metrics != nil {
		s.met = metrics{
			assessments: d.Metrics.Counter(ModuleID, "assessments_total", "SRS-2 assessments by decision and basis", "decision", "basis"),
			score: d.Metrics.Histogram(ModuleID, "score", "SRS-2 risk score distribution",
				[]float64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}),
			duration: d.Metrics.Histogram(ModuleID, "assess_duration_seconds", "Assessment latency including courier lookups",
				[]float64{.01, .025, .05, .1, .3, .5, 1, 2.5, 5}),
			historyErr: d.Metrics.Counter(ModuleID, "courier_history_errors_total", "Courier history lookups that failed", "provider"),
			calls:      d.Metrics.Counter(ModuleID, "voice_calls_total", "Voice confirmation call results", "outcome"),
			advance:    d.Metrics.Counter(ModuleID, "advance_fee_total", "Advance-fee lifecycle", "state"),
			parcels:    d.Metrics.Counter(ModuleID, "parcels_total", "Courier parcels by status reached", "status"),
			webhooks:   d.Metrics.Counter(ModuleID, "webhooks_total", "Provider webhooks", "kind", "result"),
		}
	}
	return s
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

// --- ports (resolved at call time) -----------------------------------------------------------

func (s *service) orders() (contracts.Orders, error) {
	o, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("orders_unavailable", "owlKEEPER Sales (contracts.Orders) is not available")
	}
	return o, nil
}

func (s *service) messenger() (contracts.Messenger, bool) {
	m, err := ports.Get[contracts.Messenger](s.d.Ports)
	return m, err == nil
}

func (s *service) links() (contracts.Links, bool) {
	l, err := ports.Get[contracts.Links](s.d.Ports)
	return l, err == nil
}

func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

// participation reports whether the tenant shares with and reads from the network.
func (s *service) participation(ctx context.Context, tenantID uuid.UUID, cfg Settings) bool {
	return cfg.NetworkParticipation && s.d.Flags.Enabled(ctx, tenantID, FlagNetworkSharing)
}

func (s *service) phoneKey(e164 string) string {
	return contracts.PhoneHMAC(s.d.Config.PIIPepper, e164)
}

// ---------------------------------------------------------------------------------------------
// assessment
// ---------------------------------------------------------------------------------------------

// assessRequest is what an assessment needs about an order.
type assessRequest struct {
	OrderID       uuid.UUID
	Number        string
	ContactID     *uuid.UUID
	Phone         string // any format; normalised here
	AmountMinor   int64  // due on delivery
	DueKnown      bool   // AmountMinor is an order's own Totals.Due: it caps the advance fee even at 0 (BUG-0198)
	TotalMinor    int64
	DeliveryMinor int64
	Currency      string
	Channel       contracts.Channel
	Address       contracts.Address
	Note          string
	Prepaid       bool
	PlacedAt      time.Time
	Trigger       string
	Origin        string     // where the order was taken (networkOrigin; P2v)
	BranchID      *uuid.UUID // the order's branch (orderBranch; nil: no order, BUG-1460)
}

func requestFromOrder(o contracts.OrderSnapshot, trigger string) assessRequest {
	placed := o.CreatedAt
	if o.ConfirmedAt != nil {
		placed = *o.ConfirmedAt
	}
	cur := o.Currency
	if cur == "" {
		cur = o.Totals.Total.Currency
	}
	return assessRequest{OrderID: o.ID, Number: o.Number, ContactID: o.ContactID, Phone: o.Customer.Phone,
		AmountMinor: o.Totals.Due.Minor, DueKnown: true, TotalMinor: o.Totals.Total.Minor, DeliveryMinor: o.Totals.Delivery.Minor, Currency: cur,
		Channel: o.Channel, Address: o.ShippingAddress, Note: o.Notes, Prepaid: o.IsPrepaid(), PlacedAt: placed, Trigger: trigger,
		Origin: networkOrigin(o), BranchID: orderBranch(o)}
}

// orderBranch is the branch an order's shield rows are listed under (BUG-1460): the order's; uuid.Nil (a snapshot
// that names none, an event older than branches) is written as the workspace's default branch (rowBranch), as pulse
// does.
func orderBranch(o contracts.OrderSnapshot) *uuid.UUID {
	b := o.BranchID
	return &b
}

// rowBranch is the branch_id a row is written with: nil stays nil (no order), uuid.Nil is the default branch.
func rowBranch(tenantID uuid.UUID, b *uuid.UUID) *uuid.UUID {
	if b == nil || *b != uuid.Nil {
		return b
	}
	d := contracts.DefaultBranchID(tenantID)
	return &d
}

func requestFromInput(in contracts.AssessInput, trigger string, at time.Time) assessRequest {
	return assessRequest{OrderID: in.OrderID, ContactID: in.ContactID, Phone: in.Phone, AmountMinor: in.AmountMinor,
		TotalMinor: in.AmountMinor, Currency: in.Currency, Channel: in.Channel, Address: in.Address, Prepaid: in.IsPrepaid,
		PlacedAt: at, Trigger: trigger, Origin: originOfInput(in.Channel)}
}

// evidenceOverride replaces gathered inputs (what-if simulation).
type evidenceOverride struct {
	DnetW *float64 `json:"dnet_w,omitempty"`
	RnetW *float64 `json:"rnet_w,omitempty"`
	Dc    *int     `json:"dc,omitempty"`
	Rc    *int     `json:"rc,omitempty"`
	Dl    *int     `json:"dl,omitempty"`
	Rl    *int     `json:"rl,omitempty"`
	B     *int     `json:"b,omitempty"`
	V     *int     `json:"v,omitempty"`
	Q     *float64 `json:"q,omitempty"`
	// DevicePhones: the order's device placed orders with this many other phone numbers (srs-2.1, DEVICE_REUSE); a
	// what-if with it scores DEVICE_REUSE even where shield.device_reuse is off.
	DevicePhones *int `json:"device_phones,omitempty"`
}

// validate checks what-if evidence: counts are non-negative, weighted outcomes too, and the address quality q
// is a share in [0, 1] (fraud-scoring §4). Field names are dotted ("evidence.q") like the request.
func (o *evidenceOverride) validate() error {
	if o == nil {
		return nil
	}
	var fes []apperr.FieldError
	for _, f := range []struct {
		name string
		v    *float64
	}{{"dnet_w", o.DnetW}, {"rnet_w", o.RnetW}} {
		if f.v != nil && (*f.v < 0 || math.IsNaN(*f.v) || math.IsInf(*f.v, 0)) {
			fes = append(fes, apperr.Field("evidence."+f.name, "out_of_range", "must be ≥ 0"))
		}
	}
	for _, f := range []struct {
		name string
		v    *int
	}{{"dc", o.Dc}, {"rc", o.Rc}, {"dl", o.Dl}, {"rl", o.Rl}, {"b", o.B}, {"v", o.V}, {"device_phones", o.DevicePhones}} {
		if f.v != nil && *f.v < 0 {
			fes = append(fes, apperr.Field("evidence."+f.name, "out_of_range", "must be ≥ 0"))
		}
	}
	if o.Q != nil && (*o.Q < 0 || *o.Q > 1 || math.IsNaN(*o.Q)) {
		fes = append(fes, apperr.Field("evidence.q", "out_of_range", "address quality is between 0 and 1"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid evidence", fes...)
	}
	return nil
}

// nestFields prefixes the field names of a validation error with parent ("low_threshold" →
// "settings.low_threshold") so they match the request body.
func nestFields(err error, parent string) error {
	ae, ok := apperr.As(err)
	if !ok || len(ae.Fields) == 0 {
		return err
	}
	out := *ae
	out.Fields = make([]apperr.FieldError, len(ae.Fields))
	for i, f := range ae.Fields {
		if f.Field == "" || f.Field == "$" || f.Field == parent {
			f.Field = parent
		} else if !strings.HasPrefix(f.Field, parent+".") {
			f.Field = parent + "." + f.Field
		}
		out.Fields[i] = f
	}
	return &out
}

func (o *evidenceOverride) apply(in *ScoreInputs) {
	if o == nil {
		return
	}
	if o.DnetW != nil {
		in.DnetW = *o.DnetW
	}
	if o.RnetW != nil {
		in.RnetW = *o.RnetW
	}
	if o.Dc != nil {
		in.Dc = *o.Dc
	}
	if o.Rc != nil {
		in.Rc = *o.Rc
	}
	if o.Dl != nil {
		in.Dl = *o.Dl
	}
	if o.Rl != nil {
		in.Rl = *o.Rl
	}
	if o.B != nil {
		in.B = *o.B
	}
	if o.V != nil {
		in.V = *o.V
	}
	if o.Q != nil {
		in.Q = *o.Q
	}
	if o.DevicePhones != nil {
		in.DeviceReuse, in.DevicePhones = true, *o.DevicePhones
	}
}

// evaluation is a scored but not yet persisted assessment.
type evaluation struct {
	Assessment    Assessment
	Result        ScoreResult
	Participation bool
	PhoneHMAC     string
	FeeMode       string
	// Origin and Network (P2v): where the order was taken and whether its placement may reach the network; Notice
	// (D-1686): the shopper fraud-check notice version it was taken under ("" none: never shared).
	Origin  string
	Notice  string
	Network bool
}

// evaluate gathers the inputs of fraud-scoring §3 and scores them (no writes
// except the courier-history cache).
func (s *service) evaluate(ctx context.Context, tenantID uuid.UUID, cfg Settings, req assessRequest, ov *evidenceOverride) (evaluation, error) {
	start := time.Now()
	asOf := s.now()
	var ev evaluation
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if cur == "" {
		cur = "BDT"
	}
	in := ScoreInputs{AmountMinor: req.AmountMinor, Currency: cur, Prepaid: req.Prepaid}
	part := s.participation(ctx, tenantID, cfg)
	ev.Participation = part
	ev.Origin = req.Origin
	if ev.Origin == "" {
		ev.Origin = originOfInput(req.Channel)
	}
	// DEVICE_REUSE (srs-2.1, device.go): the device code was collected under the order's notice, so a re-assessment
	// reads the notice too
	devOn := s.d.Flags.Enabled(ctx, tenantID, FlagDeviceReuse) || (ov != nil && ov.DevicePhones != nil)
	if req.OrderID != uuid.Nil && (req.Trigger == "order" || req.Trigger == "port" || devOn && ev.Origin == OriginOwletly) {
		n, err := s.noticeOf(ctx, tenantID, req.OrderID, ev.Origin, cfg)
		if err != nil {
			return evaluation{}, err
		}
		ev.Notice = n
	}
	ev.Network = networkEligible(ev.Origin, ev.Notice, cfg)
	dev := deviceSignals{Enabled: devOn, WindowHours: cfg.DeviceReuseWindowHours}
	if devOn && (ov == nil || ov.DevicePhones == nil) {
		k, at, err := s.deviceKeyOf(ctx, tenantID, req.OrderID, ev.Origin, ev.Notice)
		if err != nil {
			return evaluation{}, err // retried: checkout will be back
		}
		dev.key, dev.since, dev.Recorded = k, at, k != ""
	}

	e164, perr := contracts.NormalizePhone(req.Phone)
	phoneHMAC := ""
	if perr == nil {
		phoneHMAC = s.phoneKey(e164)
	}
	ev.PhoneHMAC = phoneHMAC

	// courier telemetry (§3.2) — outside any transaction: parallel calls with timeouts.
	var courierSnap map[string]any
	if phoneHMAC != "" && (ov == nil || ov.Dc == nil && ov.Rc == nil) {
		in.Dc, in.Rc, courierSnap, in.Degraded = s.courierHistory(ctx, tenantID, cfg, e164, phoneHMAC)
	}

	// address quality (§3.6)
	brainDistrict := ""
	if cfg.AddressBrainFallback && needsBrain(req.Address) && (ov == nil || ov.Q == nil) {
		brainDistrict = s.brainDistrict(ctx, req.Address)
	}
	aq := AssessAddress(req.Address, req.Note, brainDistrict)
	in.Q = aq.Q

	// tenant-local and network inputs (one read transaction)
	var net networkSignals
	ownV, firstOrder := 0, true
	if phoneHMAC != "" {
		err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			if in.Dl, in.Rl, err = s.st.localCounts(ctx, tx, phoneHMAC); err != nil {
				return err
			}
			window := time.Duration(cfg.VelocityWindowHours) * time.Hour
			if ownV, err = s.st.ownOrdersInWindow(ctx, tx, phoneHMAC, asOf.Add(-window), asOf, req.OrderID); err != nil {
				return err
			}
			earlier, err := s.st.hasEarlierOrder(ctx, tx, phoneHMAC, req.OrderID)
			if err != nil {
				return err
			}
			firstOrder = !earlier
			net, err = s.st.netSignals(ctx, tx, signalQuery{PhoneHMAC: phoneHMAC, Requester: contributorKey(s.d.Config.PIIPepper, tenantID),
				AsOf: asOf, ExcludeOrder: orderKey(s.d.Config.PIIPepper, req.OrderID), Participation: part}, cfg)
			if err != nil {
				return err
			}
			dev, err = s.deviceSignalsTx(ctx, tx, tenantID, cfg, dev, phoneHMAC, req.OrderID, asOf, part)
			return err
		})
		if err != nil {
			return ev, err
		}
	}
	in.DnetW, in.RnetW, in.B, in.V = net.DnetW, net.RnetW, net.BTotal, ownV+net.VOther
	in.DeviceReuse, in.DevicePhones = devOn, dev.Phones
	ov.apply(&in)

	res := Score(in, cfg)
	a := Assessment{ID: ids.New(), OrderID: req.OrderID, ContactID: req.ContactID, Trigger: req.Trigger, ModelVersion: modelVersion(in.DeviceReuse),
		Score: res.Score, Decision: res.Decision, DecisionBasis: res.DecisionBasis, Probability: res.Probability,
		Confidence: res.Confidence, Reasons: res.Reasons, AmountMinor: req.AmountMinor, Currency: cur, SettingsHash: cfg.Hash(),
		CreatedAt: asOf, phoneHMAC: phoneHMAC, placedAt: req.PlacedAt, branchID: req.BranchID, deviceHMAC: dev.key, deviceSince: dev.since}
	if a.placedAt.IsZero() {
		a.placedAt = asOf
	}
	snapshot := map[string]any{
		"as_of":          asOf,
		"phone_hmac":     phoneHMAC,
		"pepper_version": pepperVersion,
		"network": map[string]any{"dnet_w": in.DnetW, "rnet_w": in.RnetW, "k_other_merchants": net.KOther,
			"suppressed": net.Suppressed, "participation": part},
		"courier":           map[string]any{"dc": in.Dc, "rc": in.Rc, "providers": orEmpty(courierSnap)},
		"local":             map[string]any{"dl": in.Dl, "rl": in.Rl},
		"blacklist_reports": in.B,
		"velocity_24h":      in.V,
		"velocity":          map[string]any{"own": ownV, "network": net.VOther, "window_hours": cfg.VelocityWindowHours},
		"device":            dev, // counts only, never the pseudonym (srs-2.1)
		"order": map[string]any{"amount_minor": req.AmountMinor, "currency": cur, "prepaid": req.Prepaid, "first_order": firstOrder,
			"address_quality": aq.Q, "address_parser": aq.Parser, "address": aq, "channel": req.Channel,
			"total_minor": req.TotalMinor, "delivery_charge_minor": req.DeliveryMinor},
		"derived": map[string]any{"D": res.D, "R": res.R, "alpha": res.Alpha, "beta": res.Beta, "base": res.Base, "raw": res.Raw,
			"new_customer": res.NewCustomer},
		"settings_version": nil,
		"settings_hash":    a.SettingsHash,
	}
	if phoneHMAC == "" {
		snapshot["phone_error"] = "no valid customer phone: phone-keyed signals unavailable"
	}
	if ov != nil {
		snapshot["what_if"] = ov
	}
	ev.FeeMode = cfg.AdvanceFeeMode
	if res.Decision == contracts.DecisionAdvanceFee {
		due := req.AmountMinor // the amount due; a simulation or an assess call may leave it out
		if !req.DueKnown {
			due = dueOrUnknown(due)
		}
		fee := AdvanceFeeMinor(cfg, req.DeliveryMinor, req.TotalMinor, due)
		if fee > 0 {
			a.AdvanceFeeMinor = &fee
			snapshot["advance_fee"] = map[string]any{"amount_minor": fee, "currency": cur, "mode": cfg.AdvanceFeeMode}
		}
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return ev, err
	}
	a.Inputs = raw
	ev.Assessment, ev.Result = a, res
	if s.met.duration != nil {
		s.met.duration.WithLabelValues().Observe(time.Since(start).Seconds())
	}
	return ev, nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// brainDistrict asks owletly-brain (heuristic fallback when unconfigured) for the district of an address.
func (s *service) brainDistrict(ctx context.Context, a contracts.Address) string {
	if s.d.Integr == nil {
		return ""
	}
	bctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	u, err := s.d.Integr.Brain().Understand(bctx, brain.UnderstandRequest{Text: a.String(), Context: map[string]any{"purpose": "address_district"}})
	if err != nil {
		return ""
	}
	return u.Entities.District
}

type historyResult struct {
	provider string
	h        courier.History
	err      error
}

// courierHistory implements fraud-scoring §3.2: cached per tenant + phone_hmac,
// parallel lookups with a timeout; a failure contributes 0 and TELEMETRY_DEGRADED.
func (s *service) courierHistory(ctx context.Context, tenantID uuid.UUID, cfg Settings, e164, phoneHMAC string) (int, int, map[string]any, []DegradedProvider) {
	providers := cfg.HistoryProviders()
	snap := map[string]any{}
	if len(providers) == 0 {
		return 0, 0, snap, nil
	}
	var cached map[string]cachedHistory
	_ = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		cached, err = s.st.cachedHistories(ctx, tx, phoneHMAC)
		return err
	})
	now := s.now()
	ttl := time.Duration(cfg.CourierHistoryCacheTTLHours) * time.Hour
	dc, rc := 0, 0
	var todo []string
	for _, p := range providers {
		if h, ok := cached[p]; ok && ttl > 0 && now.Sub(h.FetchedAt) < ttl {
			dc += h.Delivered
			rc += h.Returned
			snap[p] = map[string]any{"delivered": h.Delivered, "returned": h.Returned, "cached": true}
			continue
		}
		todo = append(todo, p)
	}
	results := make([]historyResult, len(todo))
	var wg sync.WaitGroup
	timeout := time.Duration(cfg.CourierHistoryTimeoutMS) * time.Millisecond
	for i, p := range todo {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			results[i].provider = name
			prov, err := s.d.Integr.Courier(name, cfg.Credentials.Provider(name))
			if err != nil {
				results[i].err = err
				return
			}
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			type out struct {
				h   courier.History
				err error
			}
			ch := make(chan out, 1)
			go func() {
				h, err := prov.CustomerHistory(cctx, e164)
				ch <- out{h, err}
			}()
			select {
			case o := <-ch:
				results[i].h, results[i].err = o.h, o.err
			case <-cctx.Done():
				results[i].err = context.DeadlineExceeded
			}
		}(i, p)
	}
	wg.Wait()
	var degraded []DegradedProvider
	var fresh []cachedHistory
	for _, r := range results {
		switch {
		case r.err == nil:
			dc += r.h.Delivered
			rc += r.h.Returned
			snap[r.provider] = map[string]any{"delivered": r.h.Delivered, "returned": r.h.Returned, "cached": false}
			fresh = append(fresh, cachedHistory{Provider: r.provider, Delivered: r.h.Delivered, Returned: r.h.Returned,
				Cancelled: r.h.Cancelled, FetchedAt: now})
		case errors.Is(r.err, courier.ErrUnsupported):
			snap[r.provider] = map[string]any{"unsupported": true}
		case apperr.HasCode(r.err, "integration_not_configured"):
			snap[r.provider] = map[string]any{"not_configured": true} // not "configured for the tenant" (§3.2)
		default:
			detail := "unavailable"
			if errors.Is(r.err, context.DeadlineExceeded) {
				detail = "timeout"
			} else if errors.Is(r.err, ikit.ErrUnavailable) {
				detail = "provider error"
			}
			degraded = append(degraded, DegradedProvider{Provider: r.provider, Detail: detail})
			snap[r.provider] = map[string]any{"error": detail}
			inc(s.met.historyErr, r.provider)
			s.d.Log.Warn("shield: courier history lookup failed", "provider", r.provider, "err", r.err)
		}
	}
	if len(fresh) > 0 && ttl > 0 {
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			for _, h := range fresh {
				if err := s.st.putHistory(ctx, tx, tenantID, ids.New(), phoneHMAC, h); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			s.d.Log.Warn("shield: courier history cache write failed", "err", err)
		}
	}
	return dc, rc, snap, degraded
}

// assessmentEvent is the shield.assessment.completed payload (event-catalog §3.8, + additive fields).
type assessmentEvent struct {
	AssessmentID    uuid.UUID          `json:"assessment_id"`
	OrderID         uuid.UUID          `json:"order_id"`
	ContactID       *uuid.UUID         `json:"contact_id"`
	ModelVersion    string             `json:"model_version"`
	Score           int                `json:"score"`
	Decision        contracts.Decision `json:"decision"`
	DecisionBasis   string             `json:"decision_basis"`
	Probability     float64            `json:"probability"`
	Confidence      float64            `json:"confidence"`
	Reasons         []reasonCode       `json:"reasons"`
	SettingsVersion *int               `json:"settings_version"`
	SettingsHash    string             `json:"settings_hash"`
	Trigger         string             `json:"trigger"`
	AdvanceFeeMinor *int64             `json:"advance_fee_minor,omitempty"`
	Currency        string             `json:"currency"`
}

type reasonCode struct {
	Code   string `json:"code"`
	Points int    `json:"points"`
}

// persist stores an evaluation, records the order in the network velocity
// ledger (participating tenants) and publishes shield.assessment.completed — all in tx.
func (s *service) persist(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, ev evaluation) error {
	a := ev.Assessment
	if err := s.st.insertAssessment(ctx, tx, tenantID, a); err != nil {
		return err
	}
	if ev.PhoneHMAC != "" && (a.Trigger == "order" || a.Trigger == "port") && ev.Origin != "" {
		// P2v: the order's provenance; a platform channel's order never reaches the network ledger (D-746)
		eligible, err := s.st.putOrigin(ctx, tx, tenantID, a.OrderID, ev.Origin, ev.Notice, ev.Network, "assessment", s.now())
		if err != nil {
			return err
		}
		ev.Network = eligible
	}
	if ev.Participation && ev.Network && ev.PhoneHMAC != "" && (a.Trigger == "order" || a.Trigger == "port") {
		if _, err := s.st.netRecordOrder(ctx, tx, ids.New(), orderKey(s.d.Config.PIIPepper, a.OrderID), ev.PhoneHMAC,
			contributorKey(s.d.Config.PIIPepper, tenantID), a.placedAt); err != nil {
			return err
		}
		// DEVICE_REUSE (srs-2.1): the device sighting goes where the placement goes, under the same gate (device.go)
		if a.deviceHMAC != "" {
			if _, err := s.st.netRecordDevice(ctx, tx, ids.New(), orderKey(s.d.Config.PIIPepper, a.OrderID), a.deviceHMAC, ev.PhoneHMAC,
				contributorKey(s.d.Config.PIIPepper, tenantID), a.placedAt, a.deviceSince); err != nil {
				return err
			}
		}
	}
	rc := make([]reasonCode, len(a.Reasons))
	for i, r := range a.Reasons {
		rc[i] = reasonCode{Code: r.Code, Points: r.Points}
	}
	evt, err := events.New(tenantID, EvAssessmentCompleted, a.OrderID.String(), assessmentEvent{AssessmentID: a.ID, OrderID: a.OrderID,
		ContactID: a.ContactID, ModelVersion: a.ModelVersion, Score: a.Score, Decision: a.Decision, DecisionBasis: a.DecisionBasis,
		Probability: a.Probability, Confidence: a.Confidence, Reasons: rc, SettingsHash: a.SettingsHash, Trigger: a.Trigger,
		AdvanceFeeMinor: a.AdvanceFeeMinor, Currency: a.Currency})
	if err != nil {
		return err
	}
	evt.OccurredAt = a.CreatedAt
	if err := s.d.Bus.PublishTx(ctx, tx, evt); err != nil {
		return err
	}
	inc(s.met.assessments, string(a.Decision), a.DecisionBasis)
	if s.met.score != nil {
		s.met.score.WithLabelValues().Observe(float64(a.Score))
	}
	return nil
}

// publish writes one shield event in tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	evt.OccurredAt = s.now()
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// Assess implements contracts.Risk (scores, persists and publishes; it does
// not drive the verification state machine, which follows sales events).
func (s *service) Assess(ctx context.Context, tenantID uuid.UUID, in contracts.AssessInput) (contracts.Assessment, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return contracts.Assessment{}, err
	}
	if in.OrderID == uuid.Nil {
		return contracts.Assessment{}, apperr.Invalid("invalid input", apperr.Field("order_id", "required", "order_id is required"))
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.Assessment{}, err
	}
	req := requestFromInput(in, "port", s.now())
	req.BranchID = s.portBranch(ctx, tenantID, in.OrderID)
	ev, err := s.evaluate(ctx, tenantID, cfg, req, nil)
	if err != nil {
		return contracts.Assessment{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { return s.persist(ctx, tx, tenantID, ev) })
	if err != nil {
		return contracts.Assessment{}, err
	}
	return ev.Assessment.Contract(), nil
}

// portBranch is the branch a "port" assessment is written with (BUG-1460 review): its order's, read through sales as
// the caller, so a branch-scoped reader sees it at once rather than after the next hourly labelling pass. Best effort:
// an order sales cannot hand over yet (not committed, not found, outside the caller's scope, sales absent) leaves it
// nil, for the labelling pass (branch.go) to label from the order later.
func (s *service) portBranch(ctx context.Context, tenantID, orderID uuid.UUID) *uuid.UUID {
	o, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return nil
	}
	return orderBranch(o)
}

// Simulate is the what-if assessment (nothing persisted except the courier cache).
func (s *service) Simulate(ctx context.Context, tenantID uuid.UUID, in contracts.AssessInput) (contracts.Assessment, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.Assessment{}, err
	}
	ev, err := s.evaluate(ctx, tenantID, cfg, requestFromInput(in, "port", s.now()), nil)
	if err != nil {
		return contracts.Assessment{}, err
	}
	return ev.Assessment.Contract(), nil
}

// LatestAssessment implements contracts.Risk.
func (s *service) LatestAssessment(ctx context.Context, tenantID, orderID uuid.UUID) (contracts.Assessment, error) {
	var a Assessment
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		a, err = s.st.latestAssessment(ctx, tx, orderID)
		return err
	})
	if err != nil {
		return contracts.Assessment{}, err
	}
	return a.Contract(), nil
}

// simulateRequest is the body of POST /v1/shield/simulate and the shield.simulate_score action.
type simulateRequest struct {
	Phone       string             `json:"phone"`
	AmountMinor int64              `json:"amount_minor"`
	TotalMinor  int64              `json:"total_minor"`
	DeliveryFee int64              `json:"delivery_charge_minor"`
	Currency    string             `json:"currency"`
	District    string             `json:"district"`
	Address     *contracts.Address `json:"address"`
	Note        string             `json:"note"`
	Prepaid     bool               `json:"prepaid"`
	Channel     contracts.Channel  `json:"channel"`
	Evidence    *evidenceOverride  `json:"evidence"`
	Settings    map[string]any     `json:"settings"`
}

// simulation is the what-if response: the full assessment plus the inputs used.
type simulation struct {
	Assessment    contracts.Assessment  `json:"assessment"`
	Derived       ScoreResult           `json:"derived"`
	AdvanceFee    *contracts.AdvanceFee `json:"advance_fee"`
	Persisted     bool                  `json:"persisted"`
	SettingsDelta map[string]any        `json:"settings_overrides,omitempty"`
}

func (s *service) simulate(ctx context.Context, tenantID uuid.UUID, in simulateRequest) (simulation, error) {
	if in.AmountMinor < 0 {
		return simulation{}, apperr.Invalid("invalid input", apperr.Field("amount_minor", "invalid", "must be ≥ 0"))
	}
	if err := in.Evidence.validate(); err != nil {
		return simulation{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return simulation{}, err
	}
	if len(in.Settings) > 0 {
		eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
		if err != nil {
			return simulation{}, err
		}
		for k, v := range in.Settings {
			if k == "credentials" {
				return simulation{}, apperr.Invalid("invalid settings", apperr.Field("settings.credentials", "not_allowed", "credentials cannot be simulated"))
			}
			eff[k] = v
		}
		// the platform-wide keys (x-global-only: network_notice_version) are not the workspace's to change: a what-if
		// naming one is refused, and the rest is validated as a workspace layer without them
		if sp, ok := s.d.Settings.Spec(ModuleID); ok {
			for _, p := range sp.GlobalOnly {
				if _, asked := in.Settings[p]; asked {
					return simulation{}, apperr.Invalid("invalid settings", apperr.Field("settings."+p, "not_allowed",
						p+" is platform-wide and cannot be simulated"))
				}
				delete(eff, p)
			}
		}
		tid := tenantID
		if err := s.d.Settings.Validate(ctx, &tid, ModuleID, eff); err != nil {
			return simulation{}, nestFields(err, "settings")
		}
		b, _ := json.Marshal(eff)
		var c2 Settings
		if err := json.Unmarshal(b, &c2); err != nil {
			return simulation{}, apperr.Invalid("invalid settings: " + err.Error())
		}
		if err := c2.Validate(); err != nil {
			return simulation{}, nestFields(err, "settings")
		}
		c2.NetworkNoticeVersion = cfg.NetworkNoticeVersion
		// What-if settings may narrow network access, never widen it: a workspace that does not
		// share with the network must not read it through a simulation (give-to-get, §3.1/§12).
		c2.NetworkParticipation = c2.NetworkParticipation && cfg.NetworkParticipation
		cfg = c2
	}
	addr := contracts.Address{District: in.District, Country: "BD"}
	if in.Address != nil {
		addr = *in.Address
		if addr.District == "" {
			addr.District = in.District
		}
	}
	total := in.TotalMinor
	if total == 0 {
		total = in.AmountMinor
	}
	phone := in.Phone
	if phone != "" {
		if _, err := contracts.NormalizePhone(phone); err != nil {
			return simulation{}, err
		}
	}
	req := assessRequest{OrderID: ids.New(), Phone: phone, AmountMinor: in.AmountMinor, TotalMinor: total, DeliveryMinor: in.DeliveryFee,
		Currency: in.Currency, Channel: in.Channel, Address: addr, Note: in.Note, Prepaid: in.Prepaid, PlacedAt: s.now(), Trigger: "port"}
	ev, err := s.evaluate(ctx, tenantID, cfg, req, in.Evidence)
	if err != nil {
		return simulation{}, err
	}
	out := simulation{Assessment: ev.Assessment.Contract(), Derived: ev.Result, SettingsDelta: in.Settings}
	out.Assessment.OrderID = uuid.Nil
	out.AdvanceFee = out.Assessment.AdvanceFee
	return out, nil
}

// orderOf loads an order through the Orders port.
func (s *service) orderOf(ctx context.Context, tenantID, orderID uuid.UUID) (contracts.OrderSnapshot, error) {
	o, err := s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return o.GetOrder(ctx, tenantID, orderID)
}

// reassess re-scores an order and records the result (trigger reassess/amended).
// While a voice confirmation is still pending, an escalation to advance_fee is applied. An open advance is re-checked
// against the order as it is now (BUG-1014): an amendment that adds a pre-order line or lowers the total must not
// leave the shopper paying more than the not-ready cap or the amount due.
func (s *service) reassess(ctx context.Context, tenantID, orderID uuid.UUID, trigger string) (Assessment, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Assessment{}, err
	}
	o, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return Assessment{}, err
	}
	if !o.Status.PreDispatch() || o.Status == contracts.StatusDraft {
		return Assessment{}, apperr.Unprocessable("order_not_assessable", fmt.Sprintf("a %s order is not re-assessed", o.Status))
	}
	ev, err := s.evaluate(ctx, tenantID, cfg, requestFromOrder(o, trigger), nil)
	if err != nil {
		return Assessment{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.persist(ctx, tx, tenantID, ev); err != nil {
			return err
		}
		return s.escalateOnReassess(ctx, tx, tenantID, cfg, o, ev.Assessment)
	})
	if err != nil {
		return ev.Assessment, err
	}
	return ev.Assessment, s.recheckOpenAdvance(ctx, tenantID, cfg, orderID)
}

// CustomerRisk implements contracts.Risk: the SRS-2 view of a phone for a typical COD order
// (no amount, complete address, not prepaid). Nothing is stored.
func (s *service) CustomerRisk(ctx context.Context, tenantID uuid.UUID, phone string) (contracts.CustomerRisk, error) {
	if _, err := contracts.NormalizePhone(phone); err != nil {
		return contracts.CustomerRisk{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.CustomerRisk{}, err
	}
	q := 1.0
	ev, err := s.evaluate(ctx, tenantID, cfg, assessRequest{OrderID: ids.New(), Phone: phone, Currency: "BDT", PlacedAt: s.now(), Trigger: "port"},
		&evidenceOverride{Q: &q})
	if err != nil {
		return contracts.CustomerRisk{}, err
	}
	var in struct {
		Local struct {
			Dl int `json:"dl"`
			Rl int `json:"rl"`
		} `json:"local"`
		B int `json:"blacklist_reports"`
	}
	_ = json.Unmarshal(ev.Assessment.Inputs, &in)
	return contracts.CustomerRisk{Score: ev.Result.Score, Decision: ev.Result.Decision, Probability: ev.Result.Probability,
		Confidence: ev.Result.Confidence, NewCustomer: ev.Result.NewCustomer, DeliveredWithYou: in.Local.Dl, RefusedWithYou: in.Local.Rl,
		BlacklistReports: in.B, Reasons: ev.Result.Reasons}, nil
}
