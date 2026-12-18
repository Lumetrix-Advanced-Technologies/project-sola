package stock

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Background work is PER TENANT and self-scheduling (business modules cannot enumerate tenants, and
// Queue.Every jobs are global):
//
//   - stock.expire_reservation — one job per reservation with a TTL, due at expires_at (precise expiry);
//   - stock.tenant_tick        — a chain per tenant (every tick_interval_minutes): sweeps overdue reservations
//     (belt and braces), runs reorder rules / low-stock checks and season-start alerts, then reschedules itself.
//     Started by tenant provisioning, warehouse/product creation and the seeder; unique per tenant and slot;
//   - stock.reorder_check      — debounced (1 min) per tenant after stock-decreasing operations;
//   - stock.embed_product      — (re)computes one product embedding through owletly-brain (coalesced per product).

func (s *service) tickInterval(ctx context.Context, tenantID uuid.UUID) time.Duration {
	if cfg, err := s.settings(ctx, tenantID); err == nil && cfg.TickIntervalMinutes > 0 {
		return time.Duration(cfg.TickIntervalMinutes) * time.Minute
	}
	return time.Hour
}

func tickKey(tenantID uuid.UUID, slot time.Time) string {
	return fmt.Sprintf("%s:%s:%d", JobTenantTick, tenantID, slot.Unix())
}

// scheduleTick starts the tenant's tick chain unless one is alive (stock.tenant_state.tick_next_at is recent).
// A chain whose next run is overdue by more than two intervals is considered dead and restarted.
// delay 0 = one interval from now.
func (s *service) scheduleTick(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, delay time.Duration) error {
	interval := s.tickInterval(ctx, tenantID)
	if delay <= 0 {
		delay = interval
	}
	now := s.now()
	slot := now.Add(delay).Truncate(time.Minute)
	started, err := s.st.claimTick(ctx, tx, tenantID, slot, now.Add(-2*interval-15*time.Minute))
	if err != nil || !started {
		return err
	}
	return s.enqueue(ctx, tx, tenantID, jobs.Job{Kind: JobTenantTick, RunAt: slot, UniqueKey: tickKey(tenantID, slot),
		Payload: jobs.MustJSON(map[string]any{})})
}

// scheduleReorderCheck debounces a reorder/low-stock check one minute after a stock decrease.
func (s *service) scheduleReorderCheck(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	return s.enqueue(ctx, tx, tenantID, jobs.Job{Kind: JobRunReorder, RunAt: s.now().Add(time.Minute),
		UniqueKey: fmt.Sprintf("%s:%s", JobRunReorder, tenantID), Payload: jobs.MustJSON(map[string]any{})})
}

// scheduleEmbed (re)computes a product embedding in the background: one job per product, coalesced. A pending job
// simply runs later; an edit committed while the job runs (it read the product text at its start) gets exactly one
// follow-up run that reads the new text. BUG-0120: without Coalesce that request was dropped, the embedding stayed
// computed from the old text and nothing re-embedded it (the tick does not, the reindex is a manual ops action).
func (s *service) scheduleEmbed(ctx context.Context, tx pgx.Tx, tenantID, productID uuid.UUID) error {
	return s.enqueue(ctx, tx, tenantID, jobs.Job{Kind: JobEmbedProduct, UniqueKey: fmt.Sprintf("%s:%s", JobEmbedProduct, productID),
		Coalesce: true, Payload: jobs.MustJSON(map[string]any{"product_id": productID})})
}

func tenantOf(j jobs.Job) (uuid.UUID, error) {
	if j.TenantID == nil || *j.TenantID == uuid.Nil {
		return uuid.Nil, jobs.Permanent(fmt.Errorf("stock: job %s without tenant", j.Kind))
	}
	return *j.TenantID, nil
}

// jobExpireReservation expires one reservation at its TTL.
func (s *service) jobExpireReservation(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	var p struct {
		Ref string `json:"ref"`
	}
	if err := j.Decode(&p); err != nil || p.Ref == "" {
		return jobs.Permanent(fmt.Errorf("stock: bad expire payload: %v", err))
	}
	_, err = s.expireOne(ctx, tid, p.Ref)
	return err
}

// TickResult reports one tenant tick (also returned by the ops actions).
type TickResult struct {
	Expired int           `json:"expired"`
	Reorder ReorderResult `json:"reorder"`
	Season  SeasonResult  `json:"season"`
}

// tick runs the periodic sweeps of one tenant.
func (s *service) tick(ctx context.Context, tenantID uuid.UUID) (TickResult, error) {
	var res TickResult
	var err error
	if res.Expired, err = s.expireDue(ctx, tenantID, 1000); err != nil {
		return res, err
	}
	if res.Reorder, err = s.RunReorder(ctx, tenantID); err != nil {
		return res, err
	}
	res.Season, err = s.RunSeasonAlerts(ctx, tenantID)
	return res, err
}

// jobTenantTick runs the tick and schedules the next one (the chain survives handler failures because the
// next slot is enqueued first). The successor is enqueued only when the chain has no future run recorded yet: a
// retry of a failed tick (or a stray duplicate chain) finds tick_next_at in the future and does not fork the chain —
// each retry used to compute a new slot, i.e. a new unique key, and add a parallel chain.
func (s *service) jobTenantTick(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		now := s.now()
		next, err := s.st.lockTickState(ctx, tx, tid)
		if err != nil {
			return err
		}
		if next != nil && next.After(now) {
			return nil // the successor is already scheduled
		}
		slot := now.Add(s.tickInterval(ctx, tid)).Truncate(time.Minute)
		if err := s.st.setTick(ctx, tx, tid, slot, now); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, tid, jobs.Job{Kind: JobTenantTick, RunAt: slot, UniqueKey: tickKey(tid, slot),
			Payload: jobs.MustJSON(map[string]any{})})
	}); err != nil {
		return err
	}
	res, err := s.tick(ctx, tid)
	if err != nil {
		return err
	}
	if res.Expired+res.Reorder.Triggered+res.Season.Alerted > 0 {
		s.d.Log.Info("stock tick", "tenant", tid, "expired", res.Expired, "reorder_triggered", res.Reorder.Triggered,
			"season_alerts", res.Season.Alerted)
	}
	return nil
}

func (s *service) jobReorderCheck(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	_, err = s.RunReorder(ctx, tid)
	return err
}

func (s *service) jobEmbedProduct(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	var p struct {
		ProductID uuid.UUID `json:"product_id"`
	}
	if err := j.Decode(&p); err != nil || p.ProductID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("stock: bad embed payload: %v", err))
	}
	_, err = s.embedProducts(ctx, tid, []uuid.UUID{p.ProductID}, false)
	if err != nil {
		return jobs.RetryAfter(err, time.Minute)
	}
	return nil
}

// ---------------------------------------------------------------------------
// season alerts
// ---------------------------------------------------------------------------

// seasonStartingEvent is the payload of stock.season.starting (closer re-engagement broadcasts).
type seasonStartingEvent struct {
	ProductID      uuid.UUID  `json:"product_id"`
	SKU            string     `json:"sku"`
	CategoryID     *uuid.UUID `json:"category_id"`
	SeasonStartsOn string     `json:"season_starts_on"` // YYYY-MM-DD, tenant time zone
	SeasonEndsOn   string     `json:"season_ends_on"`
	ActiveMonths   []int      `json:"active_months"`
	DaysUntil      int        `json:"days_until"`
	ListPriceMinor int64      `json:"list_price_minor"`
	Currency       string     `json:"currency"`
	VariantCount   int        `json:"variant_count"`
	Codes          []string   `json:"codes"`
}

// SeasonResult reports a season-alert run.
type SeasonResult struct {
	Checked int      `json:"checked"`
	Alerted int      `json:"alerted"`
	SKUs    []string `json:"skus"`
}

// seasonAlertDue reports whether a product whose season starts at start (local midnight) should be announced
// now: within daysBefore days, and not already started more than a day ago.
func seasonAlertDue(start, now time.Time, daysBefore int) (int, bool) {
	days := daysBetween(now, start)
	return days, days >= 0 && days <= daysBefore
}

// daysBetween counts calendar days from a's local date to b's local date (b's location).
func daysBetween(a, b time.Time) int {
	la := a.In(b.Location())
	da := time.Date(la.Year(), la.Month(), la.Day(), 0, 0, 0, 0, time.UTC)
	db := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)
	return int(db.Sub(da).Hours() / 24)
}

// RunSeasonAlerts publishes stock.season.starting once per product and season start, for seasonal products
// whose season starts within season_alert_days_before days (tenant time zone).
func (s *service) RunSeasonAlerts(ctx context.Context, tenantID uuid.UUID) (SeasonResult, error) {
	res := SeasonResult{SKUs: []string{}}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return res, err
	}
	loc := cfg.location()
	now := s.now()
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := s.st.seasonalTemplates(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range ps {
			pp := pricingProduct{IsSeasonal: p.IsSeasonal, ActiveMonths: p.ActiveMonths}
			if !pp.seasonal() {
				continue
			}
			res.Checked++
			start, ok := nextSeasonStart(p.ActiveMonths, now, loc)
			if !ok {
				continue
			}
			days, due := seasonAlertDue(start, now, cfg.SeasonAlertDaysBefore)
			if !due {
				continue
			}
			startsOn := start.Format("2006-01-02")
			fresh, err := s.st.insertSeasonAlert(ctx, tx, tenantID, p.ID, startsOn, now)
			if err != nil {
				return err
			}
			if !fresh {
				continue
			}
			evt := seasonStartingEvent{ProductID: p.ID, SKU: p.SKU, CategoryID: p.CategoryID, SeasonStartsOn: startsOn,
				SeasonEndsOn: seasonEndFrom(p.ActiveMonths, start).Format("2006-01-02"), ActiveMonths: p.ActiveMonths,
				DaysUntil: days, ListPriceMinor: p.ListPriceMinor, Currency: p.Currency, VariantCount: p.VariantCount,
				Codes: p.Codes}
			if err := s.publish(ctx, tx, tenantID, EvtSeasonStarting, p.ID.String(), evt); err != nil {
				return err
			}
			res.Alerted++
			res.SKUs = append(res.SKUs, p.SKU)
		}
		return nil
	})
	return res, err
}
