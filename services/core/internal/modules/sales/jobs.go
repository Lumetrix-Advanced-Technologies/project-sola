package sales

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The stale-order sweep runs hourly PER TENANT as a self-rescheduling job
// chain: business modules cannot enumerate tenants (no InPlatformTx), and
// platform periodic jobs (Queue.Every) are global and lose TenantID when
// rescheduled (reported). Creating or confirming an order enqueues the sweep
// for the next hour slot (unique key per tenant and slot, so one job per
// tenant per hour); each run reschedules itself while the tenant still has
// orders that could go stale. Ops can also run it on demand
// (action sales.cancel_stale_orders).

const sweepBatch = 200

func sweepKey(tenantID uuid.UUID, slot time.Time) string {
	return fmt.Sprintf("%s:%s:%s", JobStaleSweep, tenantID, slot.UTC().Format("2006010215"))
}

// scheduleSweep enqueues the tenant's sweep for the next full hour (idempotent).
func (s *service) scheduleSweep(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	slot := s.now().Truncate(time.Hour).Add(time.Hour)
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobStaleSweep, TenantID: &tid, RunAt: slot,
		UniqueKey: sweepKey(tenantID, slot), Payload: jobs.MustJSON(map[string]any{})})
	return err
}

// SweepResult reports one stale-order sweep.
type SweepResult struct {
	DryRun          bool        `json:"dry_run"`
	UnverifiedHours int         `json:"unverified_hours"`
	DraftHours      int         `json:"draft_hours"`
	Candidates      int         `json:"candidates"`
	Cancelled       []string    `json:"cancelled"` // order numbers
	Failed          []string    `json:"failed,omitempty"`
	OrderIDs        []uuid.UUID `json:"order_ids"`
}

// sweepStale cancels orders unverified longer than auto_cancel_unverified_hours
// (statuses in auto_cancel_statuses) and drafts older than auto_cancel_draft_hours.
// Orders with any money paid are never auto-cancelled. overrideHours > 0
// replaces the unverified threshold (ops action).
func (s *service) sweepStale(ctx context.Context, tenantID uuid.UUID, dryRun bool, overrideHours int) (SweepResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return SweepResult{}, err
	}
	res := SweepResult{DryRun: dryRun, UnverifiedHours: cfg.AutoCancelUnverifiedHours, DraftHours: cfg.AutoCancelDraftHours,
		Cancelled: []string{}, OrderIDs: []uuid.UUID{}}
	if overrideHours > 0 {
		res.UnverifiedHours = overrideHours
	}
	now := s.now()
	statuses := cfg.AutoCancelStatuses
	if res.UnverifiedHours <= 0 {
		statuses = nil
	}
	var draftsBefore *time.Time
	if cfg.AutoCancelDraftHours > 0 {
		t := now.Add(-time.Duration(cfg.AutoCancelDraftHours) * time.Hour)
		draftsBefore = &t
	}
	if len(statuses) == 0 && draftsBefore == nil {
		return res, nil
	}
	confirmedBefore := now.Add(-time.Duration(res.UnverifiedHours) * time.Hour)
	var idsList []uuid.UUID
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		idsList, err = s.st.staleOrders(ctx, tx, statuses, confirmedBefore, draftsBefore, sweepBatch)
		return err
	})
	// stillStale re-checks the selection on the locked order: it may have been
	// paid, verified or edited since the list was read.
	stillStale := func(o *Order) error {
		switch {
		case o.PaidMinor > 0:
			return errMovedOn
		case o.Status == contracts.StatusDraft:
			if draftsBefore == nil || !o.CreatedAt.Before(*draftsBefore) {
				return errMovedOn
			}
		case slices.Contains(statuses, string(o.Status)):
			if o.ConfirmedAt == nil || !o.ConfirmedAt.Before(confirmedBefore) {
				return errMovedOn
			}
		default:
			return errMovedOn
		}
		return nil
	}
	if err != nil {
		return res, err
	}
	res.Candidates = len(idsList)
	res.OrderIDs = idsList
	if dryRun {
		return res, nil
	}
	sys := audit.System("sales.stale_sweep")
	for _, id := range idsList {
		o, err := s.get(ctx, tenantID, id)
		if err != nil {
			continue
		}
		kind, reason := "unverified", fmt.Sprintf("auto-cancelled: not verified within %d hours", res.UnverifiedHours)
		if o.Status == contracts.StatusDraft {
			kind, reason = "draft", fmt.Sprintf("auto-cancelled: draft abandoned for %d hours", cfg.AutoCancelDraftHours)
		}
		s.hookBeforeAutoCancel(id)
		if _, err := s.transition(ctx, tenantID, id, contracts.StatusCancelled, reason, transitionOpts{Actor: &sys, Guard: stillStale}); err != nil {
			if !apperr409(err) { // 409: moved on meanwhile (errMovedOn, version conflict, invalid transition)
				s.d.Log.Warn("sales: stale sweep could not cancel order", "order", id, "err", err)
				res.Failed = append(res.Failed, o.Number)
			}
			continue
		}
		s.autoCancel.WithLabelValues(kind).Inc()
		res.Cancelled = append(res.Cancelled, o.Number)
	}
	return res, nil
}

// runSweepJob is the JobStaleSweep handler.
func (s *service) runSweepJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("sales: %s needs a tenant", JobStaleSweep))
	}
	tenantID := *j.TenantID
	if _, err := s.sweepStale(ctx, tenantID, false, 0); err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		more, err := s.st.hasOpenForSweep(ctx, tx)
		if err != nil || !more {
			return err
		}
		next := s.now().Truncate(time.Hour).Add(time.Hour)
		tid := tenantID
		_, err = s.d.Jobs.EnqueueTx(db.WithTx(ctx, tx), tx, jobs.Job{Kind: JobStaleSweep, TenantID: &tid, RunAt: next,
			UniqueKey: sweepKey(tenantID, next), Payload: jobs.MustJSON(map[string]any{})})
		return err
	})
}

// Stats is the dashboard payload (GET /v1/sales/stats). Its windows are the workspace's business days and its money
// the workspace's operating currency (BUG-1025): orders in another currency (a USD marketplace order in an AUD shop)
// are listed per currency in Window.OtherCurrencies, never added to the workspace's figures.
type Stats struct {
	Today          Window         `json:"today"`
	Last7Days      Window         `json:"last_7_days"`
	Last30Days     Window         `json:"last_30_days"`
	OpenByStatus   []StatusCount  `json:"open_by_status"`
	Currency       string         `json:"currency"` // the workspace's operating currency: every window figure is in it
	GeneratedAt    time.Time      `json:"generated_at"`
	Timezone       string         `json:"timezone" ts:"?"` // IANA zone the business days are counted in (the workspace's)
	BusinessDate   string         `json:"business_date"`   // today in Timezone, YYYY-MM-DD
	DeliveryCharge DeliveryCharge `json:"delivery_charge"` // by the workspace's model (shipping.go, BUG-0490)
	// BranchIDs are the branches the figures cover (public beta B2): the ?branch_id asked for, else a branch-scoped
	// caller's branches; absent for the whole workspace.
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

// stats is GET /stats: the dashboard of the whole workspace, of one branch (branchID) or — for a branch-scoped
// caller — of their branches only (httpx.BranchScope.Narrow; a branch outside the scope is 403 branch_forbidden).
func (s *service) stats(ctx context.Context, tenantID uuid.UUID, branchID *uuid.UUID) (Stats, error) {
	branches, err := httpx.BranchScopeFrom(ctx).Narrow(branchID) // B2: a cashier's dashboard is their branch's
	if err != nil {
		return Stats{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Stats{}, err
	}
	cur, zone, loc := s.statsFrame(ctx, tenantID)
	now := s.now()
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	tomorrow := today.AddDate(0, 0, 1) // AddDate keeps local midnight across a daylight-saving change
	st := Stats{Currency: cur, GeneratedAt: now, Timezone: zone, BusinessDate: local.Format("2006-01-02"), BranchIDs: branches}
	st.DeliveryCharge = deliveryChargeOf(cfg)
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if st.Today, err = s.st.window(ctx, tx, today, tomorrow, cur, branches); err != nil {
			return err
		}
		if st.Last7Days, err = s.st.window(ctx, tx, today.AddDate(0, 0, -6), tomorrow, cur, branches); err != nil {
			return err
		}
		if st.Last30Days, err = s.st.window(ctx, tx, today.AddDate(0, 0, -29), tomorrow, cur, branches); err != nil {
			return err
		}
		st.OpenByStatus, err = s.st.openByStatus(ctx, tx, branches)
		return err
	})
	return st, err
}

// statsFrame is the dashboard's currency and business-day zone: the workspace's own (contracts.Workspace profile;
// BUG-1025, the stats were BDT and Dhaka days for every workspace). BDT and Asia/Dhaka where no module provides the
// port or the profile names none. While the profile cannot be read the dashboard still answers (as its delivery note
// does, BUG-0490) in BDT and Dhaka days, and says so in currency and timezone: its figures stay in one currency, the
// workspace's own orders listed apart as other currencies, rather than guessed.
func (s *service) statsFrame(ctx context.Context, tenantID uuid.UUID) (currency, zone string, loc *time.Location) {
	currency, zone, loc = money.DefaultCurrency, dhakaZone, clock.Dhaka
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return currency, zone, loc
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("sales: workspace profile unavailable; stats in BDT and Dhaka days", "tenant_id", tenantID, "err", err)
		return currency, zone, loc
	}
	if c := strings.ToUpper(strings.TrimSpace(p.Currency)); len(c) == 3 && strings.Trim(c, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		currency = c
	}
	if tz := strings.TrimSpace(p.Timezone); tz != "" && tz != dhakaZone {
		l, err := time.LoadLocation(tz)
		if err != nil {
			s.d.Log.Warn("sales: workspace timezone unknown; stats in Dhaka days", "tenant_id", tenantID, "timezone", tz, "err", err)
			return currency, zone, loc
		}
		zone, loc = tz, l
	}
	return currency, zone, loc
}

// dhakaZone is clock.Dhaka's IANA name (clock.Dhaka may be a fixed +06:00 zone named "BST" without the tz database).
const dhakaZone = "Asia/Dhaka"
