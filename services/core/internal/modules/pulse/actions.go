package pulse

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
)

type pgxTx = pgx.Tx

// RunAction implements module.ActionRunner. The platform has validated the input against the manifest schema,
// enforced Confirm and audited the call.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "pulse actions run per workspace"))
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionSyncAds:
		var in struct {
			AdAccountID *uuid.UUID `json:"ad_account_id"`
			Days        int        `json:"days"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.Invalid("invalid input: " + err.Error())
		}
		if !m.svc.adsEnabled(ctx, tid) {
			return nil, apperr.Unprocessable("feature_disabled", "ads sync is turned off for this workspace (flag pulse.ads_sync)")
		}
		res, err := m.svc.syncAll(ctx, tid, TriggerAction, in.AdAccountID, in.Days)
		if err != nil {
			return nil, err
		}
		ok, failed := 0, 0
		for _, r := range res {
			if r.Status == "ok" {
				ok++
			} else {
				failed++
			}
		}
		return map[string]any{"accounts": len(res), "ok": ok, "failed": failed, "results": res}, nil
	case ActionRebuildEconomics:
		r, err := m.actionRange(ctx, tid, call)
		if err != nil {
			return nil, err
		}
		return m.svc.rebuildEconomics(ctx, tid, r)
	case ActionRecomputeKPIs:
		r, err := m.actionRange(ctx, tid, call)
		if err != nil {
			return nil, err
		}
		return m.svc.recomputeAll(ctx, tid, r)
	}
	return nil, apperr.NotFound("action", call.Key)
}

type rangeInput struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RebuildResult reports pulse.rebuild_economics.
type RebuildResult struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Orders     int    `json:"orders"`
	KPIDays    int    `json:"kpi_days"`
	DurationMS int64  `json:"duration_ms"`
}

const rebuildBatch = 100

// rebuildEconomics re-derives every order created in r from its stored facts and the current settings (cost
// model, attribution model and window), re-splits the ad cost of the affected days, then recomputes the KPIs.
// Orders are processed one per transaction, so a large range never holds one long lock and no transaction holds
// the group locks of two orders (BUG-0113).
func (s *service) rebuildEconomics(ctx context.Context, tenantID uuid.UUID, r DateRange) (RebuildResult, error) {
	start := time.Now()
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return RebuildResult{}, err
	}
	res := RebuildResult{From: r.FromDate(), To: r.ToDate()}
	if res.Orders, err = s.rebuildOrders(ctx, tenantID, cfg, r.FromDate(), r.ToDate()); err != nil {
		return res, err
	}
	// ad spend may have changed since the allocations were made: re-split every group of the range too
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.resplitGroups(ctx, tx, tenantID, r.FromDate(), r.ToDate()); err != nil {
			return err
		}
		return s.markDirty(ctx, tx, tenantID, r.Dates())
	}); err != nil {
		return res, err
	}
	if _, err := s.flushKPIs(ctx, tenantID); err != nil {
		return res, err
	}
	res.KPIDays = r.Days()
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

// rebuildOrders re-derives every order created on a day in [from, to] (YYYY-MM-DD) through mutateOrder, one order
// per transaction, and returns how many it re-derived.
func (s *service) rebuildOrders(ctx context.Context, tenantID uuid.UUID, cfg Settings, from, to string) (int, error) {
	n := 0
	var afterAt *time.Time
	var afterID *uuid.UUID
	for {
		var batch []uuid.UUID
		var lastAt time.Time
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT order_id, created_at FROM pulse.order_economics
				WHERE created_on BETWEEN $1::date AND $2::date AND ($3::timestamptz IS NULL OR (created_at, order_id) > ($3, $4::uuid))
				ORDER BY created_at, order_id LIMIT $5`, from, to, afterAt, afterID, rebuildBatch)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id, &lastAt); err != nil {
					return err
				}
				batch = append(batch, id)
			}
			return rows.Err()
		}); err != nil {
			return n, err
		}
		if len(batch) == 0 {
			return n, nil
		}
		if err := s.mutateEach(ctx, tenantID, cfg, batch); err != nil {
			return n, err
		}
		n += len(batch)
		last := batch[len(batch)-1]
		afterAt, afterID = &lastAt, &last
		if len(batch) < rebuildBatch {
			return n, nil
		}
	}
}

// resplitGroups re-splits the ad cost of every (campaign, day) group with attributed orders in [from, to], taking
// the group locks in the global order (store.go).
func (s *service) resplitGroups(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, from, to string) error {
	groups, err := s.st.attributedGroups(ctx, tx, from, to)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if err := s.st.lockGroup(ctx, tx, tenantID, g.CampaignID, g.Day); err != nil {
			return err
		}
		if err := s.reallocate(ctx, tx, tenantID, g); err != nil {
			return err
		}
	}
	return nil
}

// RecomputeResult reports pulse.recompute_kpis.
type RecomputeResult struct {
	From         string `json:"from"`
	To           string `json:"to"`
	Days         int    `json:"days"`
	AlertsRaised int    `json:"alerts_raised"`
}

// recomputeAll rebuilds the KPI rows of the range and re-evaluates the alerts.
func (s *service) recomputeAll(ctx context.Context, tenantID uuid.UUID, r DateRange) (RecomputeResult, error) {
	n, err := s.recomputeKPIs(ctx, tenantID, r)
	if err != nil {
		return RecomputeResult{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return RecomputeResult{}, err
	}
	raised, err := s.evaluateAlerts(ctx, tenantID, cfg)
	return RecomputeResult{From: r.FromDate(), To: r.ToDate(), Days: n, AlertsRaised: raised}, err
}

// actionRange is the date range of a rebuild action's input: from and to as workspace days, the 90 days to to when
// from is left out.
func (m *Module) actionRange(ctx context.Context, tid uuid.UUID, call module.ActionCall) (DateRange, error) {
	var in rangeInput
	if err := call.DecodeInput(&in); err != nil {
		return DateRange{}, apperr.Invalid("invalid input: " + err.Error())
	}
	loc, err := m.svc.dayZone(ctx, tid)
	if err != nil {
		return DateRange{}, err
	}
	r, err := ParseRange(in.From, in.To, m.d.Clock.Now(), loc)
	if err != nil {
		return DateRange{}, err
	}
	if in.From == "" {
		r.From = r.To.AddDate(0, 0, -89)
	}
	return r, nil
}
