package connect

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Job handlers. Every job is tenant-scoped (the kill switch of module connect pauses it) and idempotent.

func (s *service) registerJobs() {
	q := s.d.Jobs
	q.Register(JobTick, s.runTick, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	q.Register(JobPullOrders, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		if err := s.resetIfFull(ctx, tid, j, "orders"); err != nil {
			return err
		}
		return s.PullOrders(ctx, tid, j.ConnectionID, j.Trigger)
	}), jobs.WithMaxAttempts(8), jobs.WithTimeout(5*time.Minute))
	q.Register(JobPushInventory, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		return s.PushInventory(ctx, tid, j.ConnectionID, j.Trigger, j.All)
	}), jobs.WithMaxAttempts(10), jobs.WithTimeout(5*time.Minute))
	q.Register(JobPullCatalog, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		if err := s.resetIfFull(ctx, tid, j, "catalog"); err != nil {
			return err
		}
		return s.PullCatalog(ctx, tid, j.ConnectionID, j.Trigger)
	}), jobs.WithMaxAttempts(6), jobs.WithTimeout(10*time.Minute))
	q.Register(JobPushCatalog, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		_, err := s.Publish(ctx, tid, j.ConnectionID, j.ProductIDs, j.Trigger)
		return err
	}), jobs.WithMaxAttempts(6), jobs.WithTimeout(10*time.Minute))
	q.Register(JobPullPayouts, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		if err := s.resetIfFull(ctx, tid, j, "payouts"); err != nil {
			return err
		}
		return s.PullPayouts(ctx, tid, j.ConnectionID, j.Trigger)
	}), jobs.WithMaxAttempts(6), jobs.WithTimeout(10*time.Minute))
	q.Register(JobRetryImports, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		_, err := s.RetryImports(ctx, tid, j.ConnectionID)
		return err
	}), jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	q.Register(JobRefreshToken, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		return s.RefreshNow(ctx, tid, j.ConnectionID)
	}), jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
	q.Register(JobProcessWebhook, s.runProcessWebhook, jobs.WithMaxAttempts(8), jobs.WithTimeout(2*time.Minute))
	q.Register(JobPushFulfillment, s.runPushFulfillment, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	q.Register(JobEnsureWebhooks, s.jobConn(func(ctx context.Context, tid uuid.UUID, j connJob) error {
		return s.EnsureWebhooks(ctx, tid, j.ConnectionID)
	}), jobs.WithMaxAttempts(5), jobs.WithTimeout(2*time.Minute))
	q.Register(JobPrivacy, s.runPrivacy, jobs.WithMaxAttempts(10), jobs.WithTimeout(10*time.Minute))
	s.registerPhase2Jobs() // phase2.go (P2g, P2h, P2m)
	q.Register(JobReadyToShip, s.runReadyToShip, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	q.Register(JobPlaceSourcing, s.sourcingJob(s.placeSourcing), jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	q.Register(JobTrackSourcing, s.sourcingJob(s.trackSourcing), jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
	q.Register(JobCatchUp, s.runCatchUp, jobs.WithMaxAttempts(5), jobs.WithTimeout(5*time.Minute))
	q.Register(JobPIIRetention, s.runPIIRetention, jobs.WithMaxAttempts(10), jobs.WithTimeout(10*time.Minute))
	q.Every(JobTick, 30*time.Second)
	q.Register(JobLandingSweep, s.runLandingSweep, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	q.Every(JobLandingSweep, landingSweepEach)
}

// resetIfFull empties the stream's cursor before every attempt of a full resync's run (connJob.Full; imports are
// idempotent, so a retried full scan only repeats work).
func (s *service) resetIfFull(ctx context.Context, tid uuid.UUID, j connJob, stream string) error {
	if !j.Full {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return resetCursors(ctx, tx, j.ConnectionID, []string{stream}) })
}

// jobConn adapts a per-connection handler: a skipped sync (paused, killed, toggled off) is done, not failed.
func (s *service) jobConn(fn func(ctx context.Context, tid uuid.UUID, j connJob) error) jobs.Handler {
	return func(ctx context.Context, j jobs.Job) error {
		if j.TenantID == nil {
			return jobs.Permanent(errors.New("connect: job without tenant"))
		}
		var in connJob
		if err := j.Decode(&in); err != nil || in.ConnectionID == uuid.Nil {
			return jobs.Permanent(errors.New("connect: bad job payload"))
		}
		if s.runStarted != nil {
			s.runStarted(ctx, *j.TenantID, j.Kind, in)
		}
		err := fn(ctx, *j.TenantID, in)
		if errors.Is(err, errSkip) {
			return nil
		}
		return err
	}
}

func (s *service) runProcessWebhook(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		InboxID uuid.UUID `json:"inbox_id"`
	}
	if err := j.Decode(&in); err != nil || in.InboxID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	err := s.ProcessWebhook(ctx, *j.TenantID, in.InboxID, j.IsLastAttempt())
	if errors.Is(err, errSkip) {
		return nil
	}
	return err
}

func (s *service) runPrivacy(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		RequestID uuid.UUID `json:"request_id"`
	}
	if err := j.Decode(&in); err != nil || in.RequestID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	err := s.ProcessPrivacy(ctx, *j.TenantID, in.RequestID)
	if errors.Is(err, errSkip) {
		return nil
	}
	return err
}

func (s *service) runPushFulfillment(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		OrderID  uuid.UUID `json:"order_id"`
		Courier  string    `json:"courier"`
		Tracking string    `json:"tracking"`
	}
	if err := j.Decode(&in); err != nil || in.OrderID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	err := s.PushFulfillment(ctx, *j.TenantID, in.OrderID, in.Courier, in.Tracking)
	if errors.Is(err, errSkip) {
		return nil
	}
	return err
}

func (s *service) runCatchUp(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		ConnectionID uuid.UUID `json:"connection_id"`
		Kind         string    `json:"kind"`
	}
	if err := j.Decode(&in); err != nil || in.ConnectionID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	err := s.CatchUp(ctx, *j.TenantID, in.ConnectionID, in.Kind)
	if errors.Is(err, errSkip) {
		return nil
	}
	return err
}

// catchUp queues the due work of every live connection (fulfillments owed to channels, sourcing orders to place).
func (s *service) catchUp(ctx context.Context, now time.Time) {
	var due []catchUpRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		due, err = catchUpDue(ctx, tx, now, 500)
		return err
	}); err != nil {
		s.d.Log.Warn("connect: catch-up sweep failed", "code", apperr.From(err).Code)
		return
	}
	for _, d := range due {
		if s.d.RefuseIfKilled(ctx, d.TenantID) != nil {
			continue
		}
		if err := s.d.DB.InTenantTx(ctx, d.TenantID, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, d.TenantID, JobCatchUp, map[string]any{"connection_id": d.ConnectionID, "kind": d.Kind},
				"connect:catchup:"+d.Kind+":"+d.ConnectionID.String(), time.Time{})
		}); err != nil {
			s.d.Log.Warn("connect: catch-up not queued", "connection", d.ConnectionID, "kind", d.Kind, "code", apperr.From(err).Code)
		}
	}
}

// RefreshNow renews a connection's token (tick: expiring soon).
func (s *service) RefreshNow(ctx context.Context, tid, connID uuid.UUID) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if c.Status == StatusDisconnected {
		return errSkip
	}
	cr, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (credRow, error) {
		return getCred(ctx, tx, c.ID)
	})
	if err != nil {
		return errSkip
	}
	g, err := s.openGrant(tid, c, cr)
	if err != nil || g.RefreshToken == "" {
		return err
	}
	r := s.startRun(tid, c, RunRefresh, TriggerSchedule)
	_, err = s.refresh(ctx, tid, c, g)
	if err == nil {
		r.ItemsOK = 1
	}
	return s.finish(ctx, r, err, nil)
}

// --- the tick: periodic sweeps across tenants (SECURITY DEFINER connect.due_connections) ---------------------------

func (s *service) runTick(ctx context.Context, _ jobs.Job) error {
	now := s.now()
	gcfg, err := s.settings(ctx, uuid.Nil)
	if err != nil {
		return err
	}
	type sweep struct {
		kind, job, unique string
		cutoff            time.Time
	}
	sweeps := []sweep{
		{kind: "orders", job: JobPullOrders, unique: "orders"},
		{kind: "payouts", job: JobPullPayouts, unique: "payouts"},
		{kind: "reconcile", job: JobPushInventory, unique: "reconcile"},
		{kind: "refresh", job: JobRefreshToken, unique: "refresh", cutoff: now.Add(time.Duration(gcfg.TokenRefreshSkewMinutes) * time.Minute)},
	}
	for _, sw := range sweeps {
		var due []dueRow
		if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			due, err = dueConnections(ctx, tx, sw.kind, now, sw.cutoff, 500)
			return err
		}); err != nil {
			return err
		}
		for _, d := range due {
			if s.d.RefuseIfKilled(ctx, d.TenantID) != nil {
				continue
			}
			tid := d.TenantID
			payload := connJob{ConnectionID: d.ConnectionID, Trigger: TriggerSchedule}
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				if sw.kind == "reconcile" {
					cfg, err := s.settings(ctx, tid)
					if err != nil {
						return err
					}
					if err := setNextPoll(ctx, tx, d.ConnectionID, "next_reconcile_at", now.Add(time.Duration(cfg.InventoryReconcileMinutes)*time.Minute)); err != nil {
						return err
					}
					payload.All = true
				}
				return s.enqueue(ctx, tx, tid, sw.job, payload, "connect:"+sw.unique+":"+d.ConnectionID.String(), time.Time{})
			}); err != nil {
				s.d.Log.Warn("connect: tick could not enqueue", "kind", sw.kind, "connection", d.ConnectionID, "code", apperr.From(err).Code)
			}
		}
	}
	s.catchUp(ctx, now)
	s.retentionSweep(ctx, now)
	s.simulatorAutoOrders(ctx, now)
	s.prune(ctx, now)
	return nil
}

// simulatorAutoOrders applies simulator_auto_order_minutes to every simulated connection (simulator mode only).
func (s *service) simulatorAutoOrders(ctx context.Context, now time.Time) {
	if !s.d.Integr.Simulated() {
		return
	}
	var due []dueRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		due, err = dueConnections(ctx, tx, "simulator", now, now, 500)
		return err
	}); err != nil {
		return
	}
	for _, d := range due {
		cfg, err := s.settings(ctx, d.TenantID)
		if err != nil || cfg.SimulatorAutoOrderMinutes <= 0 { // 0 leaves per-connection choices (simulate API) alone
			continue
		}
		c, err := s.getConnection(ctx, d.TenantID, d.ConnectionID)
		if err != nil {
			continue
		}
		p, err := s.provider(ctx, d.TenantID, c)
		if err != nil {
			continue
		}
		if ctl, ok := commerce.AsSimControl(p); ok {
			ctl.SetAutoOrders(time.Duration(cfg.SimulatorAutoOrderMinutes) * time.Minute)
		}
	}
}

// prune drops processed webhook bodies past retention and old runs / processed inbox rows.
func (s *service) prune(ctx context.Context, now time.Time) {
	var due []dueRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		due, err = dueConnections(ctx, tx, "prune", now, now, 5000)
		return err
	}); err != nil {
		return
	}
	seen := map[uuid.UUID]bool{}
	for _, d := range due {
		if seen[d.TenantID] {
			continue
		}
		seen[d.TenantID] = true
		if s.d.RefuseIfKilled(ctx, d.TenantID) == nil {
			s.webhookSweep(ctx, d.TenantID, now) // callback_base_url changed, or a registration to retry
		}
		cfg, err := s.settings(ctx, d.TenantID)
		if err != nil {
			continue
		}
		bodyCut := now.Add(-time.Duration(cfg.WebhookBodyRetentionHours) * time.Hour)
		runCut := now.AddDate(0, 0, -cfg.RunRetentionDays)
		_ = s.d.DB.InTenantTx(ctx, d.TenantID, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE connect.webhook_inbox SET body = NULL WHERE body IS NOT NULL AND received_at < $1`, bodyCut); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM connect.webhook_inbox WHERE status IN ('processed','ignored') AND received_at < $1`, runCut); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM connect.sync_runs WHERE started_at < $1`, runCut); err != nil {
				return err
			}
			if err := expirePending(ctx, tx, now.Add(-confirmWindow)); err != nil { // unanswered grants (consent.go)
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM connect.oauth_states WHERE expires_at < $1`, now.Add(-24*time.Hour))
			return err
		})
	}
}
