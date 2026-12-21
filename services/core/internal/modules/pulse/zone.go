package pulse

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Business days in the workspace's own zone (D-024, BUG-1043).
//
// Every *_on column, KPI day and report range of pulse is a calendar day of the workspace's zone (tenant.timezone,
// read through contracts.Workspace; Asia/Dhaka for a Bangladeshi workspace). The days are stored, so pulse records
// in pulse.day_zones which zone a workspace's stored days are counted in. When that differs from the workspace's
// zone (rows stored before 2026-12-19 were Dhaka days for every workspace; ops may later correct a workspace's
// zone), the rezone job recomputes every stored day from its timestamps, re-splits the ad cost of the days orders
// moved between, and rebuilds the KPIs. A Dhaka workspace's rows never move.

// JobRezone recomputes a workspace's stored days in its zone (per tenant, deduplicated; see watchDayZone).
const JobRezone = "pulse.rezone"

// rezoneSweepAfter is when the rezone job runs once more: a process that cached the old zone (workspaceCurrencyTTL)
// may have written a few rows in it after the first run.
const rezoneSweepAfter = workspaceCurrencyTTL + time.Minute

type zoneCheck struct {
	zone string
	at   time.Time
}

var dayZoneChecks sync.Map // tenant id → zoneCheck: the zone last found equal to pulse.day_zones (throttle)

// dayZone is the zone the workspace's days are counted in (as Settings.Zone, without the settings).
func (s *service) dayZone(ctx context.Context, tenantID uuid.UUID) (*time.Location, error) {
	loc, err := workspaceDayZone(ctx, s.d, tenantID)
	if err != nil {
		return nil, err
	}
	s.watchDayZone(ctx, tenantID, loc)
	return loc, nil
}

// watchDayZone compares the workspace's zone with the zone its stored days are counted in (at most once per
// workspaceCurrencyTTL per workspace and process) and queues the rezone job when they differ. A workspace pulse has
// not stored anything for yet starts in its zone. Failures are logged and checked again on the next call: the
// caller's work never depends on it. Call it outside a transaction.
func (s *service) watchDayZone(ctx context.Context, tenantID uuid.UUID, loc *time.Location) {
	if tenantID == uuid.Nil || s.d.DB == nil {
		return
	}
	zone, now := clock.ZoneName(loc), s.now()
	if c, ok := dayZoneChecks.Load(tenantID); ok && c.(zoneCheck).zone == zone && now.Sub(c.(zoneCheck).at) < workspaceCurrencyTTL {
		return
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		stored, found, err := s.st.dayZone(ctx, tx)
		switch {
		case err != nil:
			return err
		case !found:
			return s.st.insertDayZone(ctx, tx, tenantID, zone, now)
		case stored == zone:
			return nil
		}
		s.d.Log.Info("pulse: workspace zone differs from its stored days; recomputing", "tenant_id", tenantID, "stored", stored, "zone", zone)
		return s.enqueueRezone(ctx, tx, tenantID, false, now)
	})
	if err != nil {
		s.d.Log.Warn("pulse: day zone check failed", "tenant_id", tenantID, "err", err)
		return
	}
	dayZoneChecks.Store(tenantID, zoneCheck{zone: zone, at: now})
}

type rezoneJob struct {
	Sweep bool `json:"sweep"` // the follow-up run (rezoneSweepAfter)
}

func (s *service) enqueueRezone(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sweep bool, at time.Time) error {
	tid := tenantID
	key := JobRezone + ":" + tenantID.String()
	if sweep {
		key += ":sweep"
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobRezone, TenantID: &tid, UniqueKey: key, RunAt: at,
		Payload: jobs.MustJSON(rezoneJob{Sweep: sweep})})
	return err
}

func (s *service) runRezone(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("pulse: %s without a tenant", JobRezone))
	}
	var p rezoneJob
	if err := j.Decode(&p); err != nil {
		return jobs.Permanent(err)
	}
	tid := *j.TenantID
	res, err := s.rezone(ctx, tid)
	if err != nil {
		return err
	}
	s.d.Log.Info("pulse: stored days recomputed in the workspace's zone", "tenant_id", tid, "zone", res.Zone, "orders", res.Orders,
		"sweep", p.Sweep)
	if p.Sweep {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return s.enqueueRezone(ctx, tx, tid, true, s.now().Add(rezoneSweepAfter))
	})
}

// RezoneResult reports one rezone run.
type RezoneResult struct {
	Zone   string `json:"zone"`
	Orders int    `json:"orders"`
}

// firstDay and lastDay bound "every stored day" for the order and allocation-group queries.
const firstDay, lastDay = "0001-01-01", "9999-12-31"

// rezone recomputes every stored day of the workspace in its zone (read fresh, not from the cache) and records it:
// the conversations' and carts' days in SQL, every order through mutateOrder (its timeline, the allocation group it
// moves to and from, one order per transaction like an event handler), then the ad cost of every group and every
// KPI day. Idempotent: the days are derived from the stored timestamps.
func (s *service) rezone(ctx context.Context, tenantID uuid.UUID) (RezoneResult, error) {
	forgetWorkspace(tenantID)
	dayZoneChecks.Delete(tenantID)
	cfg, err := loadSettings(ctx, s.d, tenantID)
	if err != nil {
		return RezoneResult{}, err
	}
	zone := clock.ZoneName(cfg.Zone())
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.rezoneFunnel(ctx, tx, zone); err != nil {
			return err
		}
		return s.st.markStoredDaysDirty(ctx, tx, tenantID, s.now())
	}); err != nil {
		return RezoneResult{}, err
	}
	n, err := s.rebuildOrders(ctx, tenantID, cfg, firstDay, lastDay)
	if err != nil {
		return RezoneResult{}, err
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.resplitGroups(ctx, tx, tenantID, firstDay, lastDay); err != nil {
			return err
		}
		if err := s.st.markStoredDaysDirty(ctx, tx, tenantID, s.now()); err != nil {
			return err
		}
		if err := s.scheduleFlush(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.st.setDayZone(ctx, tx, tenantID, zone, s.now())
	}); err != nil {
		return RezoneResult{}, err
	}
	if _, err := s.flushKPIs(ctx, tenantID); err != nil {
		return RezoneResult{}, err
	}
	dayZoneChecks.Store(tenantID, zoneCheck{zone: zone, at: s.now()})
	return RezoneResult{Zone: zone, Orders: n}, nil
}

// --- store ---------------------------------------------------------------------------------------

// dayZone is the zone the tenant's stored days are counted in (found false before pulse stored anything).
func (store) dayZone(ctx context.Context, tx pgx.Tx) (string, bool, error) {
	var z string
	err := tx.QueryRow(ctx, `SELECT timezone FROM pulse.day_zones`).Scan(&z)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return z, err == nil, err
}

func (store) insertDayZone(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, zone string, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.day_zones (tenant_id, timezone, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id) DO NOTHING`, tenantID, zone, at)
	return err
}

func (store) setDayZone(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, zone string, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.day_zones (tenant_id, timezone, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id) DO UPDATE SET timezone = EXCLUDED.timezone, updated_at = EXCLUDED.updated_at`, tenantID, zone, at)
	return err
}

// rezoneFunnel recomputes the conversations' and carts' days in zone.
func (store) rezoneFunnel(ctx context.Context, tx pgx.Tx, zone string) error {
	if _, err := tx.Exec(ctx, `UPDATE pulse.conversations SET started_on = (started_at AT TIME ZONE $1::text)::date
		WHERE started_on <> (started_at AT TIME ZONE $1::text)::date`, zone); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE pulse.carts SET issued_on = (issued_at AT TIME ZONE $1::text)::date
		WHERE issued_on <> (issued_at AT TIME ZONE $1::text)::date`, zone)
	return err
}

// markStoredDaysDirty queues every day the tenant has a KPI row, a conversation or a cart on (orders mark their own
// days when they are re-derived): the days that lost figures are recomputed as well as the ones that gained them.
func (store) markStoredDaysDirty(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.kpi_dirty (tenant_id, date, marked_at)
		SELECT $1, d, $2 FROM (SELECT date AS d FROM pulse.daily_kpis UNION SELECT started_on FROM pulse.conversations
		  UNION SELECT issued_on FROM pulse.carts) days
		ON CONFLICT (tenant_id, date) DO NOTHING`, tenantID, at)
	return err
}
