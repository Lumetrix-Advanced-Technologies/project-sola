package play

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// JobTick is the per-tenant, time-driven sweep. Business modules cannot enumerate tenants, so (like the
// sales stale sweep) it is a self-rescheduling job chain: activating a campaign, editing its window and
// issuing a voucher enqueue it for the next full hour (and for the exact start / end / expiry instant when
// that is sooner); each run reschedules itself while the tenant still has time-driven work.
//
// A run does three things, all idempotent:
//  1. opens the window of active campaigns whose starts_at has passed (play.campaign.started);
//  2. ends active/paused campaigns whose ends_at has passed (play.campaign.ended);
//  3. announces expired vouchers once (play.voucher.expired).
//
// None of this gates behaviour — a campaign past ends_at is already unplayable and a voucher past
// expires_at is already unusable; the tick only records and announces it.
const JobTick = "play.tick"

// TickResult reports one sweep.
type TickResult struct {
	Started int  `json:"campaigns_started"`
	Ended   int  `json:"campaigns_ended"`
	Expired int  `json:"vouchers_expired"`
	Resched bool `json:"rescheduled"`
}

func (s *service) runTickJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("play: %s needs a tenant", JobTick))
	}
	_, err := s.tick(ctx, *j.TenantID)
	return err
}

// tick runs one sweep for a tenant.
func (s *service) tick(ctx context.Context, tenantID uuid.UUID) (TickResult, error) {
	ctx = audit.WithActor(ctx, audit.System("play.tick"))
	var res TickResult
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		starts, err := s.st.campaignsToStart(ctx, tx, now)
		if err != nil {
			return err
		}
		for _, c := range starts {
			if err := s.st.markCampaignStarted(ctx, tx, c.ID, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, EventCampaignStarted, c.ID, campaignEvent{CampaignID: c.ID, Kind: kindEvent(c.Kind),
				GameKind: c.Kind, Name: c.Name}); err != nil {
				return err
			}
			res.Started++
		}
		ends, err := s.st.campaignsToEnd(ctx, tx, now)
		if err != nil {
			return err
		}
		for _, c := range ends {
			if err := s.st.setCampaignStatus(ctx, tx, c.ID, StatusEnded, nil, &now, now); err != nil {
				return err
			}
			if c.StartedAt != nil { // pairs with play.campaign.started: a campaign that never opened is not announced
				if err := s.publish(ctx, tx, tenantID, EventCampaignEnded, c.ID, campaignEvent{CampaignID: c.ID, Kind: kindEvent(c.Kind),
					GameKind: c.Kind, Name: c.Name, PlaysCount: c.PlaysCount, AwardsCount: c.AwardsCount, SpentMinor: c.SpentMinor,
					Currency: c.Currency}); err != nil {
					return err
				}
			}
			if err := s.auditTx(ctx, tx, "play.campaign.end", "play.campaign", c.ID, map[string]any{"status": c.Status},
				map[string]any{"status": StatusEnded, "reason": "ends_at passed"}); err != nil {
				return err
			}
			res.Ended++
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	exp, err := s.sweepExpired(ctx, tenantID, nil, false)
	if err != nil {
		return res, err
	}
	res.Expired = exp.Expired

	// keep the chain alive while there is time-driven work left
	pending, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (bool, error) {
		return s.st.tickPending(ctx, tx)
	})
	if err != nil {
		return res, err
	}
	if pending {
		err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { return s.scheduleTick(ctx, tx, tenantID) })
		res.Resched = err == nil
	}
	return res, err
}
