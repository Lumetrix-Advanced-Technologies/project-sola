package pulse

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Job kinds.
const (
	JobAdsSync  = "pulse.ads_sync"  // per tenant, self-rescheduling every ads_sync_interval_minutes
	JobKPIFlush = "pulse.kpi_flush" // per tenant, debounced: recomputes the dirty days
)

// Feature flags.
const (
	FlagAdsSync         = "pulse.ads_sync"
	FlagProfitDashboard = "pulse.profit_dashboard"
)

type service struct {
	d  *module.Deps
	st store

	ignored      *prometheus.CounterVec
	projected    *prometheus.CounterVec
	attributions *prometheus.CounterVec
	syncRuns     *prometheus.CounterVec
	spendRows    *prometheus.CounterVec
	kpiDays      *prometheus.CounterVec
	alertsRaised *prometheus.CounterVec

	mu        sync.Mutex
	scheduled map[uuid.UUID]time.Time // tenant -> slot of the ads-sync chain we last ensured (throttle)
}

func newService(d *module.Deps) *service {
	m := d.Metrics
	return &service{d: d, scheduled: map[uuid.UUID]time.Time{},
		ignored:      m.Counter(ModuleID, "events_ignored_total", "Events pulse deliberately ignored.", "reason"),
		projected:    m.Counter(ModuleID, "orders_projected_total", "Order events projected into order economics.", "status"),
		attributions: m.Counter(ModuleID, "attributions_total", "Order attributions recorded or changed.", "model"),
		syncRuns:     m.Counter(ModuleID, "ads_sync_runs_total", "Meta ads sync runs.", "status"),
		spendRows:    m.Counter(ModuleID, "ads_spend_rows_total", "Ad spend rows ingested."),
		kpiDays:      m.Counter(ModuleID, "kpi_days_recomputed_total", "Daily KPI rows recomputed."),
		alertsRaised: m.Counter(ModuleID, "alerts_total", "Alerts raised.", "kind"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// settings are the tenant's effective settings with the zone its days are counted in (and the day-zone check:
// zone.go). Call it outside a transaction.
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	cfg, err := loadSettings(ctx, s.d, tenantID)
	if err != nil {
		return Settings{}, err
	}
	s.watchDayZone(ctx, tenantID, cfg.Zone())
	return cfg, nil
}

// --- facts → economics --------------------------------------------------------------------------

// mergeFacts folds one order event into the stored row. Inputs follow the order version (a stale event never
// overwrites newer amounts or status); timeline timestamps are facts: the event that entered a status sets that
// status's timestamp, and the funnel stage only moves forward.
func mergeFacts(r *econRow, f orderFacts) {
	fresh := f.Version >= r.OrderVersion
	if fresh {
		if f.Number != "" {
			r.Number = f.Number
		}
		if f.Channel != "" {
			r.Channel = f.Channel
		}
		if f.ContactID != nil {
			r.ContactID = f.ContactID
		}
		if f.Currency != "" {
			r.Currency = f.Currency
		}
		if f.PaymentMethod != "" {
			r.PaymentMethod = f.PaymentMethod
		}
		if f.DeliveryZone != "" {
			r.DeliveryZone = f.DeliveryZone
		}
		if f.Source != "" {
			r.Source = f.Source
		}
		r.TotalMinor, r.TaxMinor, r.DeliveryChargeMinor, r.DiscountMinor, r.PrepaidMinor =
			f.TotalMinor, f.TaxMinor, f.DeliveryChargeMinor, f.DiscountMinor, f.PrepaidMinor
		if len(f.Lines) > 0 || !f.LinesTruncated {
			r.Lines = f.Lines
			r.LinesCostMinor, r.LinesCostComplete = linesCost(f.Lines, f.LinesTruncated)
			if r.LinesCostComplete {
				r.CatalogCostMinor = nil
			}
		}
		if f.Status != "" {
			r.Status = f.Status
		}
		r.OrderVersion = f.Version
		r.Seeded = f.Seeded
	}
	// facts that are never wrong, whatever the version
	if f.BranchID != nil && *f.BranchID != uuid.Nil {
		r.BranchID = *f.BranchID
	}
	if f.AdRef != "" {
		r.AdRef = f.AdRef
	}
	if f.CampaignRef != "" {
		r.CampaignRef = f.CampaignRef
	}
	if f.PostID != "" {
		r.PostID = f.PostID
	}
	if f.ConversationID != nil {
		r.ConversationID = f.ConversationID
	}
	if f.ContactID != nil && r.ContactID == nil {
		r.ContactID = f.ContactID
	}
	if f.CODCollectedMinor != nil {
		r.CODCollectedMinor = f.CODCollectedMinor
	}
	if !f.CreatedAt.IsZero() && (r.CreatedAt.IsZero() || f.CreatedAt.Before(r.CreatedAt)) {
		r.CreatedAt = f.CreatedAt
	}
	if f.ConfirmedAt != nil {
		r.PlacedAt = f.ConfirmedAt
	}
	if f.Status == "" {
		return
	}
	if st, ok := StageOf(f.Status); ok && st > r.Stage {
		r.Stage = st
	}
	at := f.At
	switch f.Status {
	case "pending_verification":
		if f.ConfirmedAt == nil {
			r.PlacedAt = &at
		}
	case "voice_confirming", "advance_required":
		if r.PlacedAt == nil {
			r.PlacedAt = &at
		}
	case "ready_for_dispatch":
		r.VerifiedAt = &at
	case "dispatched":
		r.DispatchedAt = &at
	case "delivered":
		r.DeliveredAt = &at
	case "refused", "returned":
		r.FailedAt = &at
	case "cancelled":
		r.CancelledAt = &at
	}
}

// deriveTimeline fills the *_on columns: calendar days in loc, the workspace's zone (BUG-1043). A milestone the
// events never reported is estimated from the next known one so the order still lands on a sensible day (placed →
// created day; dispatched → delivered / returned day); the *_at columns keep only what was reported.
func deriveTimeline(r *econRow, loc *time.Location) {
	r.CreatedOn = clock.StartOfDayIn(r.CreatedAt, loc)
	first := func(ts ...*time.Time) *time.Time {
		for _, t := range ts {
			if t != nil && !t.IsZero() {
				return t
			}
		}
		return nil
	}
	created := r.CreatedAt
	r.PlacedOn, r.VerifiedOn, r.DispatchedOn, r.DeliveredOn, r.FailedOn, r.CancelledOn = nil, nil, nil, nil, nil, nil
	if r.Stage >= StagePlaced {
		r.PlacedOn = dayIn(loc, first(r.PlacedAt, &created))
	}
	if r.Stage >= StageVerified {
		r.VerifiedOn = dayIn(loc, first(r.VerifiedAt, r.DispatchedAt, r.DeliveredAt, r.FailedAt, r.PlacedAt, &created))
	}
	if r.Stage >= StageDispatched {
		r.DispatchedOn = dayIn(loc, first(r.DispatchedAt, r.DeliveredAt, r.FailedAt, &created))
	}
	if r.Status == "delivered" {
		r.DeliveredOn = dayIn(loc, first(r.DeliveredAt, &created))
	}
	if r.Status == "refused" || r.Status == "returned" {
		r.FailedOn = dayIn(loc, first(r.FailedAt, &created))
	}
	if r.Status == "cancelled" {
		r.CancelledOn = dayIn(loc, first(r.CancelledAt, &created))
	}
}

// timelineDays lists the KPI days an order currently contributes to.
func timelineDays(r econRow) []string {
	var out []string
	for _, d := range []*time.Time{r.PlacedOn, r.DispatchedOn, r.DeliveredOn, r.FailedOn, r.CancelledOn} {
		if d != nil {
			out = append(out, d.Format("2006-01-02"))
		}
	}
	return out
}

// econInputOf builds the pure-domain input from a stored order, its cost facts and stock cost.
func econInputOf(r econRow, c costRow, stock *int64) EconInput {
	onlineNet, onlineFees, onlineCovered := c.onlineTotals()
	return EconInput{
		Status: r.Status, Dispatched: r.Stage >= StageDispatched, Delivered: r.Status == "delivered",
		Failed:     r.Status == "refused" || r.Status == "returned",
		TotalMinor: r.TotalMinor, TaxMinor: r.TaxMinor, PrepaidMinor: r.PrepaidMinor, AdvancePaidMinor: c.advanceNet(),
		OnlineNetMinor: onlineNet, OnlineFeeMinor: onlineFees, OnlineFeeCoveredMinor: onlineCovered,
		CODCollectedMinor: r.CODCollectedMinor, Zone: r.DeliveryZone,
		LinesCostMinor: r.LinesCostMinor, LinesCostComplete: r.LinesCostComplete, HasLines: len(r.Lines) > 0,
		StockCostMinor: stock, CatalogCostMinor: r.CatalogCostMinor,
		ForwardFeeMinor: c.ForwardFeeMinor, ForwardFeeRank: c.ForwardFeeRank, ReturnFeeMinor: c.ReturnFeeMinor, CODFeeMinor: c.CODFeeMinor,
		AdAllocatedMinor: r.AdCostAllocatedMinor,
	}
}

// recompute derives the economics columns of r from its inputs.
func (s *service) recompute(ctx context.Context, tx pgx.Tx, r *econRow, cfg Settings) error {
	c, _, err := s.st.costs(ctx, tx, r.OrderID)
	if err != nil {
		return err
	}
	stock, err := s.st.stockCost(ctx, tx, r.OrderID)
	if err != nil {
		return err
	}
	applyEcon(r, ComputeEconomics(econInputOf(*r, c, stock), cfg))
	return nil
}

func applyEcon(r *econRow, e Econ) {
	r.RevenueExVATMinor, r.COGSMinor, r.ForwardShippingMinor, r.ReturnShippingMinor = e.RevenueExVAT, e.COGS, e.ForwardFee, e.ReturnFee
	r.CODFeeMinor, r.GatewayFeeMinor, r.PackagingMinor, r.AdCostAllocatedMinor = e.CODFee, e.GatewayFee, e.Packaging, e.AdAllocated
	r.NetProfitMinor, r.COGSSource, r.ShippingSource = e.NetProfit, e.COGSSource, e.ShippingSource
}

// --- the single write path of an order ----------------------------------------------------------

// mutateOrder is the only code that writes order_economics. Lock order (deadlock free, see store.go): order advisory
// lock, then the ad-cost groups the order leaves / joins (sorted), then rows; one order per transaction. Everything
// an order's net profit depends on is re-read after the locks, so concurrent events and allocations cannot overwrite
// one another.
//
//	change merges new facts into the row (isNew when pulse has not seen the order); createIfMissing false makes
//	the call a no-op for unknown orders (cost facts are stored apart and applied when the order arrives).
func (s *service) mutateOrder(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, cfg Settings, createIfMissing bool,
	change func(r *econRow, isNew bool) error) error {
	if err := s.st.lockOrder(ctx, tx, tenantID, orderID); err != nil {
		return err
	}
	r, found, err := s.st.order(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if !found {
		if !createIfMissing {
			return nil
		}
		now := s.now()
		r = econRow{ID: ids.New(), TenantID: tenantID, OrderID: orderID, Status: "draft", Currency: cfg.ReportingCurrency,
			BranchID:   contracts.DefaultBranchID(tenantID), // until a fact names the order's branch (beta B1)
			COGSSource: CogsNone, ShippingSource: ShipNone, LinesCostComplete: true, CreatedAt: now, UpdatedAt: now, Lines: []factLine{}}
	}
	oldDays := timelineDays(r)
	before, hadAttr, err := s.st.attribution(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if change != nil {
		if err := change(&r, !found); err != nil {
			return err
		}
	}
	deriveTimeline(&r, cfg.Zone())

	// attribution decision (read-only) so the groups can be locked before any row is written
	after, changed, err := s.decideAttribution(ctx, tx, tenantID, &r, before, hadAttr, cfg)
	if err != nil {
		return err
	}
	var groups []groupKey
	add := func(a *attrRow) {
		if a != nil && a.CampaignID != nil {
			g := groupKey{CampaignID: *a.CampaignID, Day: a.OrderOn.Format("2006-01-02")}
			if !slices.Contains(groups, g) {
				groups = append(groups, g)
			}
		}
	}
	if hadAttr {
		add(&before)
	}
	if after != nil {
		add(after)
	}
	slices.SortFunc(groups, func(a, b groupKey) int {
		if c := compareStrings(a.Day, b.Day); c != 0 {
			return c
		}
		return compareStrings(a.CampaignID.String(), b.CampaignID.String())
	})
	for _, g := range groups {
		if err := s.st.lockGroup(ctx, tx, tenantID, g.CampaignID, g.Day); err != nil {
			return err
		}
	}
	if found { // an allocation committed while we waited for the group lock
		var alloc int64
		if err := tx.QueryRow(ctx, `SELECT ad_cost_allocated_minor FROM pulse.order_economics WHERE order_id = $1`, orderID).Scan(&alloc); err != nil {
			return err
		}
		r.AdCostAllocatedMinor = alloc
	}
	if err := s.recompute(ctx, tx, &r, cfg); err != nil {
		return err
	}
	r.UpdatedAt = s.now()
	if err := s.st.saveOrder(ctx, tx, &r); err != nil {
		return err
	}
	if after != nil && changed {
		if err := s.st.saveAttribution(ctx, tx, after); err != nil {
			return err
		}
		s.attributions.WithLabelValues(after.Model).Inc()
		if err := s.publish(ctx, tx, tenantID, EvAttributionRecorded, orderID.String(), attributionPayload{OrderID: orderID, CampaignID: after.CampaignID,
			AdID: after.AdID, Model: after.Model, Weight: float64(after.WeightBP) / 10000, CampaignRef: after.CampaignRef, AdRef: after.AdRef}); err != nil {
			return err
		}
	}
	for _, g := range groups {
		if err := s.reallocate(ctx, tx, tenantID, g); err != nil {
			return err
		}
	}
	days := append(oldDays, timelineDays(r)...)
	return s.markDirty(ctx, tx, tenantID, days)
}

// compareStrings is strings.Compare without the import (stable ordering of lock keys).
func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// decideAttribution picks the ad an order is credited to (domain.ChooseAttribution over the order's own refs and
// the touches of its conversation / contact) and resolves it against the synced ads. changed is true when the
// stored attribution has to be (re)written. A nil result keeps whatever is stored.
func (s *service) decideAttribution(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r *econRow, before attrRow, hadAttr bool, cfg Settings) (*attrRow, bool, error) {
	window := cfg.AttributionWindow()
	var touches []Touch
	if r.ConversationID != nil || r.ContactID != nil {
		var err error
		touches, err = s.st.touchesFor(ctx, tx, r.ConversationID, r.ContactID, r.CreatedAt.Add(-window), r.CreatedAt.Add(touchGrace))
		if err != nil {
			return nil, false, err
		}
	}
	ref := OrderRef{OrderID: r.OrderID, ConversationID: r.ConversationID, ContactID: r.ContactID, AdRef: r.AdRef, CampaignRef: r.CampaignRef, CreatedAt: r.CreatedAt}
	choice, ok := ChooseAttribution(ref, touches, cfg.AttributionModel, window)
	if !ok {
		if hadAttr { // keep, but a moved order day must re-key the allocation group
			cur := before
			cur.OrderOn = attrDay(r)
			if !sameDay(cur.OrderOn, before.OrderOn) {
				cur.UpdatedAt = s.now()
				return &cur, true, nil
			}
			return &cur, false, nil
		}
		return nil, false, nil
	}
	adID, campID, err := s.st.resolveAd(ctx, tx, choice.AdRef)
	if err != nil {
		return nil, false, err
	}
	if choice.CampaignRef != "" {
		c, err := s.st.resolveCampaign(ctx, tx, choice.CampaignRef)
		if err != nil {
			return nil, false, err
		}
		if c != nil {
			campID = c
		}
	}
	now := s.now()
	a := attrRow{ID: ids.New(), TenantID: tenantID, OrderID: r.OrderID, ConversationID: choice.ConversationID, ContactID: r.ContactID,
		AdRef: choice.AdRef, CampaignRef: choice.CampaignRef, AdID: adID, CampaignID: campID, Model: choice.Model,
		TouchedAt: choice.TouchedAt, OrderOn: attrDay(r), WeightBP: 10000, CreatedAt: now, UpdatedAt: now}
	if hadAttr {
		a.ID, a.CreatedAt = before.ID, before.CreatedAt
		if before.Model == a.Model && before.AdRef == a.AdRef && before.CampaignRef == a.CampaignRef && eqUUID(before.AdID, a.AdID) &&
			eqUUID(before.CampaignID, a.CampaignID) && sameDay(before.OrderOn, a.OrderOn) && eqUUID(before.ConversationID, a.ConversationID) &&
			sameInstant(before.TouchedAt, a.TouchedAt) {
			return &before, false, nil
		}
	}
	return &a, true, nil
}

// attrDay is the Dhaka day an order's ad cost is allocated on: the day it was placed (created, for carts).
func attrDay(r *econRow) time.Time {
	if r.PlacedOn != nil {
		return *r.PlacedOn
	}
	return r.CreatedOn
}

// sameDay compares two calendar days (a date column reads back at UTC midnight, a Dhaka day at Dhaka midnight).
func sameDay(a, b time.Time) bool { return a.Format("2006-01-02") == b.Format("2006-01-02") }

// sameInstant compares timestamps at the precision the database keeps (microseconds).
func sameInstant(a, b time.Time) bool {
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d < 2*time.Microsecond
}

func eqUUID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// reallocate splits the campaign's spend of one day evenly across the live orders attributed to it that day
// ("spend of the attributed campaign / day ÷ attributed orders that day"); orders that never placed or were
// cancelled carry nothing, and spend on a day without live orders stays unallocated.
func (s *service) reallocate(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, g groupKey) error {
	orders, err := s.st.groupOrders(ctx, tx, g.CampaignID, g.Day)
	if err != nil {
		return err
	}
	spend, err := s.st.groupSpend(ctx, tx, g.CampaignID, g.Day)
	if err != nil {
		return err
	}
	live := 0
	for _, o := range orders {
		if o.Live {
			live++
		}
	}
	shares := AllocateEven(spend, live)
	now := s.now()
	i := 0
	for _, o := range orders {
		var amount int64
		if o.Live {
			amount = shares[i]
			i++
		}
		if _, err := s.st.setAllocation(ctx, tx, o.OrderID, amount, now); err != nil {
			return err
		}
	}
	return nil
}

// markDirty queues KPI days for recomputation and schedules the debounced flush.
func (s *service) markDirty(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, days []string) error {
	if len(days) == 0 {
		return nil
	}
	if err := s.st.markDirty(ctx, tx, tenantID, days, s.now()); err != nil {
		return err
	}
	return s.scheduleFlush(ctx, tx, tenantID)
}

// scheduleFlush enqueues the KPI flush job (at most one per tenant per 5-second bucket).
func (s *service) scheduleFlush(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobKPIFlush, TenantID: &tid,
		UniqueKey: fmt.Sprintf("%s:%s:%d", JobKPIFlush, tenantID, s.now().Unix()/5), Payload: jobs.MustJSON(map[string]any{})})
	return err
}

// --- applying events ----------------------------------------------------------------------------

// projectOrderEvent applies one order event.
func (s *service) projectOrderEvent(ctx context.Context, tenantID uuid.UUID, f orderFacts) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	f, err = toReporting(f, cfg)
	if err != nil {
		return err
	}
	var catalog *int64
	if _, complete := linesCost(f.Lines, f.LinesTruncated); !complete && f.Status == "delivered" {
		catalog = s.catalogCost(ctx, tenantID, f.Lines)
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.mutateOrder(ctx, tx, tenantID, f.OrderID, cfg, true, func(r *econRow, isNew bool) error {
			if isNew {
				r.CreatedAt = f.CreatedAt
				r.Currency = cfg.ReportingCurrency
			}
			mergeFacts(r, f)
			if catalog != nil && !r.LinesCostComplete {
				r.CatalogCostMinor = catalog
			}
			return nil
		})
	})
	if err == nil {
		s.projected.WithLabelValues(orDash(f.Status)).Inc()
		s.ensureAdsSync(ctx, tenantID, cfg)
	}
	return err
}

func orDash(s string) string {
	if s == "" {
		return "amended"
	}
	return s
}

// toReporting converts an order's amounts into the reporting currency (BDT unless configured otherwise).
func toReporting(f orderFacts, cfg Settings) (orderFacts, error) {
	if f.Currency == "" || f.Currency == cfg.ReportingCurrency {
		f.Currency = cfg.ReportingCurrency
		return f, nil
	}
	conv := func(v int64) (int64, error) { return ConvertToBase(v, f.Currency, cfg.ReportingCurrency, cfg.FXRates) }
	var err error
	for _, p := range []*int64{&f.TotalMinor, &f.TaxMinor, &f.DeliveryChargeMinor, &f.DiscountMinor, &f.PrepaidMinor} {
		if *p, err = conv(*p); err != nil {
			return f, err
		}
	}
	if f.CODCollectedMinor != nil {
		v, err := conv(*f.CODCollectedMinor)
		if err != nil {
			return f, err
		}
		f.CODCollectedMinor = &v
	}
	lines := make([]factLine, len(f.Lines))
	for i, l := range f.Lines {
		if l.UnitCostMinor != nil {
			v, err := conv(*l.UnitCostMinor)
			if err != nil {
				return f, err
			}
			l.UnitCostMinor = &v
		}
		if l.LineTotal, err = conv(l.LineTotal); err != nil {
			return f, err
		}
		lines[i] = l
	}
	f.Lines = lines
	f.Currency = cfg.ReportingCurrency
	return f, nil
}

// catalogCost is the fallback cost of goods: Σ current moving-average unit cost x qty (nil when the catalog
// is unavailable or any product is unknown).
func (s *service) catalogCost(ctx context.Context, tenantID uuid.UUID, lines []factLine) *int64 {
	if len(lines) == 0 {
		return nil
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil
	}
	var total int64
	for _, l := range lines {
		var unit int64
		if l.UnitCostMinor != nil {
			unit = *l.UnitCostMinor
		} else {
			c, err := cat.UnitCost(ctx, tenantID, l.ProductID)
			if err != nil {
				return nil
			}
			unit = c.Minor
		}
		q, err := parseQty(l.Qty)
		if err != nil {
			return nil
		}
		total += mulQty(q, unit)
	}
	return &total
}

// costUpdate is what a shield event tells pulse about an order's cost.
type costUpdate struct {
	Courier         string
	ForwardFee      *int64
	ForwardRank     int
	ReturnFee       *int64
	CODFee          *int64
	CODCollected    *int64
	AdvancePaid     map[string]int64
	AdvanceRefunded map[string]int64
	Online          map[string]onlineFact // payments attempt id → cumulative report
}

// mergeCosts applies u to c: a better forward-fee source replaces a weaker one (never the reverse); fees are
// replaced by the latest report of the same rank; advances are keyed by advance-fee id (idempotent).
func mergeCosts(c *costRow, u costUpdate) {
	if u.Courier != "" {
		c.Courier = u.Courier
	}
	if u.ForwardFee != nil && u.ForwardRank >= c.ForwardFeeRank {
		v := *u.ForwardFee
		c.ForwardFeeMinor, c.ForwardFeeRank = &v, u.ForwardRank
	}
	if u.ReturnFee != nil {
		v := *u.ReturnFee
		c.ReturnFeeMinor = &v
	}
	if u.CODFee != nil {
		v := *u.CODFee
		c.CODFeeMinor = &v
	}
	if c.Advances == nil {
		c.Advances = map[string]int64{}
	}
	if c.AdvanceRefunds == nil {
		c.AdvanceRefunds = map[string]int64{}
	}
	for k, v := range u.AdvancePaid {
		c.Advances[k] = v
	}
	for k, v := range u.AdvanceRefunded {
		// refunded so far: it only grows, so a redelivered or late earlier refund never lowers it
		c.AdvanceRefunds[k] = max(c.AdvanceRefunds[k], v)
	}
	if c.Online == nil {
		c.Online = map[string]onlineFact{}
	}
	for k, v := range u.Online {
		cur := c.Online[k]
		if v.Provider != "" {
			cur.Provider = v.Provider
		}
		cur.Captured, cur.Refunded, cur.Lost = max(cur.Captured, v.Captured), max(cur.Refunded, v.Refunded), cur.Lost+v.Lost
		if v.Fee != nil {
			f := *v.Fee
			cur.Fee = &f
		}
		c.Online[k] = cur
	}
}

// applyCostUpdate stores shield's cost facts and re-derives the order (when pulse already knows it; otherwise the
// facts wait in order_costs until the order's own events arrive).
func (s *service) applyCostUpdate(ctx context.Context, tenantID, orderID uuid.UUID, u costUpdate, at time.Time) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockOrder(ctx, tx, tenantID, orderID); err != nil {
			return err
		}
		c, ok, err := s.st.costs(ctx, tx, orderID)
		if err != nil {
			return err
		}
		if !ok {
			c = costRow{ID: ids.New(), TenantID: tenantID, OrderID: orderID}
		}
		mergeCosts(&c, u)
		c.UpdatedAt = s.now()
		if err := s.st.saveCosts(ctx, tx, &c); err != nil {
			return err
		}
		return s.mutateOrder(ctx, tx, tenantID, orderID, cfg, false, func(r *econRow, _ bool) error {
			if u.CODCollected != nil {
				r.CODCollectedMinor = u.CODCollected
			}
			return nil
		})
	})
}

// applyStockMove records one stock operation of an order and re-derives its cost of goods.
func (s *service) applyStockMove(ctx context.Context, tenantID uuid.UUID, m stockMove) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockOrder(ctx, tx, tenantID, m.OrderID); err != nil {
			return err
		}
		if err := s.st.saveStockMove(ctx, tx, tenantID, m); err != nil {
			return err
		}
		return s.mutateOrder(ctx, tx, tenantID, m.OrderID, cfg, false, nil)
	})
}

// recordConversation stores a conversation (funnel top) and, for ad conversations, the touch that can earn orders.
func (s *service) recordConversation(ctx context.Context, tenantID uuid.UUID, c conversation, touch bool) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var orders []uuid.UUID
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertConversation(ctx, tx, tenantID, c, cfg.Zone()); err != nil {
			return err
		}
		if err := s.markDirty(ctx, tx, tenantID, []string{dayOf(c.StartedAt, cfg.Zone())}); err != nil {
			return err
		}
		if !touch {
			return nil
		}
		t := touchRow{ConversationID: c.ConversationID, ContactID: c.ContactID, Channel: c.Channel, AdRef: c.AdRef,
			CampaignRef: c.CampaignRef, Source: "ad", TouchedAt: c.StartedAt}
		if err := s.st.insertTouch(ctx, tx, tenantID, t); err != nil {
			return err
		}
		// the orders the new touch could earn (events race: the touch may arrive after the order)
		var err error
		orders, err = s.st.ordersForTouch(ctx, tx, c.ConversationID, c.ContactID, c.StartedAt.Add(-touchGrace), c.StartedAt.Add(cfg.AttributionWindow()), 50)
		return err
	}); err != nil {
		return err
	}
	// re-evaluated once the touch is committed, one order per transaction (a redelivery repeats this idempotently)
	return s.mutateEach(ctx, tenantID, cfg, orders)
}

// mutateEach re-derives orders one transaction each, so no transaction holds the locks of two orders and every
// transaction takes its locks in the global order (store.go; BUG-0113). It stops at the first error.
func (s *service) mutateEach(ctx context.Context, tenantID uuid.UUID, cfg Settings, orders []uuid.UUID) error {
	for _, id := range orders {
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			return s.mutateOrder(ctx, tx, tenantID, id, cfg, false, nil)
		}); err != nil {
			return err
		}
	}
	return nil
}

// linkOrderConversation records which conversation produced an order (closer.conversation.closed, outcome ordered).
func (s *service) linkOrderConversation(ctx context.Context, tenantID, orderID, conversationID uuid.UUID) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.mutateOrder(ctx, tx, tenantID, orderID, cfg, false, func(r *econRow, _ bool) error {
			if r.ConversationID == nil {
				r.ConversationID = &conversationID
			}
			return nil
		})
	})
}

// recordCart stores a checkout link (funnel step between conversation and order).
func (s *service) recordCart(ctx context.Context, tenantID uuid.UUID, c cart) error {
	loc, err := s.dayZone(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertCart(ctx, tx, tenantID, c, loc); err != nil {
			return err
		}
		return s.markDirty(ctx, tx, tenantID, []string{dayOf(c.IssuedAt, loc)})
	})
}
