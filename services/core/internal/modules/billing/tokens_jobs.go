package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The token jobs other than the grants (tokens_tiers.go): expiry with breakage, the low-balance check, the reservation
// sweeper, and the metering of actions other modules publish as events (a full Shield check).

// --- expiry ---------------------------------------------------------------------------------------------------------------

// runTokensExpireJob is job billing.tokens_expire (hourly): a plan period's unused tokens roll over once (D-1131,
// tokens_rollover.go); buckets past their expiry close (their remaining tokens leave the balance; a paid bucket's
// remaining value becomes breakage revenue), and the owners hear 14 days before a pack expires and 3 days before a
// period's plan tokens end when over half are unused.
func (s *service) runTokensExpireJob(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System(JobTokensExpire))
	now := s.clock(ctx)
	var due, soon []uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if due, err = scanIDs(tx.Query(ctx, `SELECT DISTINCT tenant_id FROM billing.token_buckets WHERE state = 'open' AND expires_at <= $1
			ORDER BY tenant_id LIMIT 5000`, now)); err != nil {
			return err
		}
		soon, err = scanIDs(tx.Query(ctx, `SELECT DISTINCT tenant_id FROM billing.token_buckets WHERE state = 'open' AND tokens_left > 0
			AND ((source = 'pack' AND expires_at <= $1) OR (source = 'plan' AND expires_at <= $2)) AND expires_at > $3 ORDER BY tenant_id LIMIT 5000`,
			now.AddDate(0, 0, 14), now.AddDate(0, 0, 3), now))
		return err
	})
	if err != nil {
		return err
	}
	for _, tid := range due {
		if _, err := s.expireBuckets(ctx, tid); err != nil {
			s.d.Log.Warn("billing: token expiry", "tenant_id", tid, "err", err)
		}
	}
	for _, tid := range soon {
		if err := s.expiryReminders(ctx, tid); err != nil {
			s.d.Log.Warn("billing: token expiry reminders", "tenant_id", tid, "err", err)
		}
	}
	return nil
}

// expireBuckets closes the workspace's expired buckets after rolling plan tokens over; it returns the tokens that
// expired.
func (s *service) expireBuckets(ctx context.Context, tenantID uuid.UUID) (int64, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if op.cfg.Pricing.Buckets.PlanRollover.Enabled {
		// a plan that ended with its period carries nothing over: re-derive the tiers first (as the grant job does)
		if due, err := s.dueRolloverExists(ctx, tenantID, op.now); err != nil {
			return 0, err
		} else if due {
			if _, err := s.syncTiers(ctx, tenantID, false); err != nil {
				return 0, err
			}
		}
	}
	var expired int64
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		bs, err := s.st.dueToExpire(ctx, tx, tenantID, op.now)
		if err != nil {
			return err
		}
		if err := s.rollOver(ctx, tx, op, tenantID, bs); err != nil {
			return err
		}
		for _, b := range bs {
			left, value := b.TokensLeft, b.ValueLeftMinor
			b.TokensLeft, b.ValueLeftMinor, b.State = 0, 0, BucketExpired
			at := op.now
			b.ClosedAt = &at
			if err := s.st.updateBucket(ctx, tx, b, op.now); err != nil {
				return err
			}
			if left > 0 {
				id := b.ID
				if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerExpire,
					ActionID: b.ID.String(), BucketID: &id, Tokens: -left, ValueMinor: value, Currency: b.Currency, Source: b.Source,
					Actor: op.actor, Reason: "expired"}); err != nil {
					return err
				}
				expired += left
				ev := tokenBucketEvent(b, "expired")
				ev.Tokens = left
				if err := s.publish(ctx, tx, tenantID, EventTokensExpired, b.ID.String(), ev); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return expired, err
}

// planUnusedBody is the notice of a plan bucket mostly unused near its end, with the catalogue's rollover rule (N-11: it
// promised a carry-over of one month's allowance even when the rule was off or its cap was another).
func planUnusedBody(b Bucket, r PlanRollover) string {
	ends := b.ExpiresAt.Format("2 January 2006")
	rule := "They end on " + ends + "."
	if r.Enabled {
		rule = fmt.Sprintf("While you keep a plan, unused plan tokens carry over once into the next period, up to %s, and then end; otherwise they end on %s.",
			rolloverAllowance(r.CapMonths), ends)
	}
	return fmt.Sprintf("%s of this period's %s plan tokens are unused. %s A smaller plan or Pay as you go may suit you better.",
		groupThousands(b.TokensLeft), groupThousands(b.TokensGranted), rule)
}

// expiryReminders tells the owners about a pack expiring within 14 days and about plan tokens expiring within 3 days with
// over half unused (one notice per bucket).
func (s *service) expiryReminders(ctx context.Context, tenantID uuid.UUID) error {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil || !op.cfg.Tokens.Notify {
		return err
	}
	owners := s.ownerIDs(ctx, tenantID)
	type mail struct{ key, title, body string }
	var mails []mail
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		bs, err := s.st.buckets(ctx, tx, tenantID, true, 200)
		if err != nil {
			return err
		}
		for _, b := range bs {
			if b.TokensLeft <= 0 || !b.ExpiresAt.After(op.now) {
				continue
			}
			var kind, title, body string
			switch {
			case b.Source == SourcePack && !b.ExpiresAt.After(op.now.AddDate(0, 0, 14)):
				kind, title = "pack_expiring", "Some action tokens expire soon"
				body = fmt.Sprintf("%s tokens of your %s pack expire on %s. They are spent before tokens that last longer.",
					groupThousands(b.TokensLeft), groupThousands(b.TokensGranted), b.ExpiresAt.Format("2 January 2006"))
			case b.isRollover() && !b.ExpiresAt.After(op.now.AddDate(0, 0, 3)):
				kind, title = "rollover_expiring", "Rolled-over plan tokens end soon"
				body = fmt.Sprintf("%s tokens carried over from your last plan period end on %s; rolled-over tokens do not roll over again. They are spent before this period's plan tokens.",
					groupThousands(b.TokensLeft), b.ExpiresAt.Format("2 January 2006"))
			case b.Source == SourcePlan && !b.ExpiresAt.After(op.now.AddDate(0, 0, 3)) && b.TokensLeft*2 > b.TokensGranted:
				kind, title = "plan_tokens_unused", "Your plan's tokens for this month are mostly unused"
				body = planUnusedBody(b, op.cfg.Pricing.Buckets.PlanRollover)
			default:
				continue
			}
			n, err := s.st.insertNotification(ctx, tx, tenantID, Notification{ID: ids.New(), Kind: kind, Severity: SeverityInfo, Title: title,
				Body: body, Recipients: owners, CreatedAt: op.now, dedupe: kind + ":" + b.ID.String()})
			if err != nil {
				return err
			}
			if n {
				mails = append(mails, mail{kind + ":" + b.ID.String(), title, body})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, m := range mails {
		s.emailOwners(ctx, tenantID, m.key, m.title, m.body)
	}
	return nil
}

// --- low balance ------------------------------------------------------------------------------------------------------------

// runTokensLowJob is job billing.tokens_low_check (hourly): every metered workspace with buckets whose balance is low or
// empty gets the notice once per level and newest bucket (the charge path sends it at once when a charge crosses).
func (s *service) runTokensLowJob(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System(JobTokensLow))
	var tenants []uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		tenants, err = scanIDs(tx.Query(ctx, `SELECT DISTINCT tenant_id FROM billing.token_buckets ORDER BY tenant_id LIMIT 20000`))
		return err
	})
	if err != nil {
		return err
	}
	for _, tid := range tenants {
		op, err := s.tokenOpFor(ctx, tid)
		if err != nil || op.mode == contracts.TokenModeOff {
			continue
		}
		b, err := s.balance(ctx, tid)
		if err != nil {
			s.d.Log.Warn("billing: token balance", "tenant_id", tid, "err", err)
			continue
		}
		switch {
		case b.Empty:
			s.balanceNotice(ctx, tid, op, b, "empty")
		case b.Low:
			s.balanceNotice(ctx, tid, op, b, "low")
		}
	}
	return nil
}

// --- reservations ---------------------------------------------------------------------------------------------------------

// runTokensSweepJob is the reservation sweeper (every 5 minutes): holds past their expiry are released.
func (s *service) runTokensSweepJob(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System(JobTokensSweep))
	now := s.clock(ctx)
	var tenants []uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		tenants, err = scanIDs(tx.Query(ctx, `SELECT DISTINCT tenant_id FROM billing.token_reservations WHERE state = 'held' AND expires_at <= $1
			ORDER BY tenant_id LIMIT 5000`, now))
		return err
	})
	if err != nil {
		return err
	}
	for _, tid := range tenants {
		if _, err := s.sweepHolds(ctx, tid); err != nil {
			s.d.Log.Warn("billing: token reservation sweep", "tenant_id", tid, "err", err)
		}
	}
	return nil
}

// sweepHolds releases the workspace's expired holds; it returns how many.
func (s *service) sweepHolds(ctx context.Context, tenantID uuid.UUID) (int, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		rs, err := s.st.expiredHolds(ctx, tx, tenantID, op.now)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if err := s.freeHold(ctx, tx, op, r, ResExpired, "expired"); err != nil {
				return err
			}
			n++
		}
		if n > 0 {
			return s.repayDebts(ctx, tx, tenantID, op)
		}
		return nil
	})
	return n, err
}

// --- metering from events -----------------------------------------------------------------------------------------------------

// eventShieldAssessed is shield's event for every risk assessment (the full Shield check).
const eventShieldAssessed = "shield.assessment.completed"

// Tier features of the Shield check (kb/product/pricing-v2.json).
const (
	featureFullShield         = "full_shield"           // the full check included (plans)
	featureFullShieldPerCheck = "full_shield_per_check" // the full check sold per order (Pay as you go)
)

// onShieldAssessed meters the full Shield check (action shield_full_check) after the fact; the check already ran and the
// order is never blocked. Every order gets the basic check, which is never metered (ADR-0027 §2). The full check is what
// Shield does beyond it for one order: verification routing (a confirmation) or the advance-fee gate (review 2026-12-11):
//
//   - only an assessment that routed the order (decision voice_confirm or advance_fee) is metered; an order Shield
//     approves at once is the basic check's outcome;
//   - once per ORDER (action id order:<order id>): a re-assessment of the same order (amended, reassessed, redelivered) is
//     never charged again;
//   - only for a workspace whose tiers sell the full check per order (full_shield_per_check: Pay as you go); plans with
//     full_shield include it (the catalogue's metered_only_without_feature), and Free start tiers sell no full check, so
//     they are never charged for Shield's routing;
//   - in enforce mode a balance that cannot pay leaves the check unmetered (never a debt).
func (s *service) onShieldAssessed(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	var p struct {
		AssessmentID uuid.UUID `json:"assessment_id"`
		OrderID      uuid.UUID `json:"order_id"`
		Decision     string    `json:"decision"`
		Trigger      string    `json:"trigger"`
	}
	if err := json.Unmarshal(e.Data, &p); err != nil || p.OrderID == uuid.Nil || p.Trigger == "seed" {
		return nil
	}
	if p.Decision != string(contracts.DecisionVoiceConfirm) && p.Decision != string(contracts.DecisionAdvanceFee) {
		return nil // the basic check: approved at once
	}
	ctx = audit.WithActor(ctx, audit.System("billing.meter.shield"))
	sold, err := s.fullCheckSoldPerOrder(ctx, e.TenantID)
	if err != nil {
		s.d.Log.Warn("billing: shield check tiers (the check is not metered)", "tenant_id", e.TenantID, "err", err)
		return nil
	}
	if !sold {
		return nil
	}
	_, err = s.charge(ctx, e.TenantID, contracts.TokenCharge{Action: contracts.ActionShieldFullCheck, ActionID: "order:" + p.OrderID.String()})
	if err != nil && contracts.IsTokensExhausted(err) {
		return nil
	}
	if err != nil {
		s.d.Log.Warn("billing: meter a shield check", "tenant_id", e.TenantID, "err", err)
	}
	return nil // metering never fails the consumer (fail open: charge queues its own retry)
}

// fullCheckSoldPerOrder reports whether the workspace is metered and its tiers sell the full Shield check per order
// (full_shield_per_check; a tier with full_shield includes it, which charge reports as included).
func (s *service) fullCheckSoldPerOrder(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil || op.mode == contracts.TokenModeOff {
		return false, err
	}
	if err := s.ensureTiers(ctx, tenantID); err != nil {
		return false, err
	}
	var feats map[string]bool
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		feats, err = s.tierFeatures(ctx, tx, tenantID, op.cfg.Pricing)
		return err
	})
	return feats[featureFullShieldPerCheck] || feats[featureFullShield], err
}

// eventLiveStarted is owlLIVE's event when a selling session starts.
const eventLiveStarted = "live.session.started"

// onLiveStarted meters an owlLIVE session (action live_session, id = the session) once it has started: tiers with
// live_unlimited are not metered; the workspace's first metered session of a calendar month (UTC) is free (the
// catalogue's "one session a month is free", recorded as a settled reservation of zero tokens); any other session is
// charged as a STARTED action: never refused (a running session is never stopped); in enforce mode a shortfall is a
// debt taken from the next tokens added. Refusing a NEW session at zero is owlLIVE's boundary (it would Reserve before
// starting; until it does, the event meters it). A metering failure never fails the consumer.
func (s *service) onLiveStarted(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	var p struct {
		SessionID uuid.UUID `json:"session_id"`
	}
	if err := json.Unmarshal(e.Data, &p); err != nil || p.SessionID == uuid.Nil {
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System("billing.meter.live"))
	id := "live:" + p.SessionID.String()
	free, err := s.freeLiveSession(ctx, e.TenantID, id)
	if err != nil {
		s.d.Log.Warn("billing: the month's free live session (the session is not metered)", "tenant_id", e.TenantID, "err", err)
		return nil
	}
	if free {
		return nil
	}
	if _, err := s.charge(ctx, e.TenantID, contracts.TokenCharge{Action: contracts.ActionLiveSession, ActionID: id, Started: true}); err != nil {
		s.d.Log.Warn("billing: meter a live session", "tenant_id", e.TenantID, "err", err)
	}
	return nil
}

// freeLiveSession reports whether the live session actionID is the workspace's free one this month, recording it when
// it is (a settled reservation of zero tokens: no tokens move, nothing is recognised). A workspace that is not metered
// (mode off, paused, included) uses no free session.
func (s *service) freeLiveSession(ctx context.Context, tenantID uuid.UUID, actionID string) (bool, error) {
	op, err := s.prepare(ctx, tenantID, contracts.ActionLiveSession)
	if err != nil || op.reason != "" {
		return false, err
	}
	free := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			return err
		}
		if _, err := s.st.reservation(ctx, tx, tenantID, contracts.ActionLiveSession, actionID, false); err == nil {
			free = true // a redelivery of the month's free session
			return nil
		} else if !apperr.IsNotFound(err) {
			return err
		}
		month := time.Date(op.now.Year(), op.now.Month(), 1, 0, 0, 0, 0, time.UTC)
		var n int64
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM billing.token_reservations WHERE tenant_id = $1 AND action = $2 AND created_at >= $3)
			+ (SELECT count(DISTINCT action_id) FROM billing.token_ledger WHERE tenant_id = $1 AND action = $2 AND at >= $3
			   AND kind IN ('consume', 'settle', 'debt', 'would_refuse'))`, tenantID, contracts.ActionLiveSession, month).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		zero := int64(0)
		r := Reservation{ID: ids.New(), TenantID: tenantID, Action: contracts.ActionLiveSession, ActionID: actionID, Units: 1, Tokens: 0,
			Mode: op.mode, State: ResSettled, ExpiresAt: op.now, CreatedAt: op.now}
		if err := s.st.insertReservation(ctx, tx, r); err != nil {
			return err
		}
		r.SettledTokens = &zero
		free = true
		return s.st.updateReservation(ctx, tx, r, op.now)
	})
	return free, err
}
