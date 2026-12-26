package live

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// JobSweepExpired is the periodic safety net behind the per-claim expiry job: it finds tenants with locked
// claims past their expiry (SECURITY DEFINER live.due_claim_tenants, no row data leaves the function) and runs
// the tenant sweep for each.
const JobSweepExpired = "live.sweep_expired"

// sweepInterval is how often the safety net runs (the per-claim job is the primary path).
const sweepInterval = time.Minute

// routingScope is the sentinel tenant for tenant-less calls to live's SECURITY DEFINER functions (it owns no data).
var routingScope = uuid.MustParse("11fe0000-0000-5000-8000-0000000011fe")

func (s *service) registerJobs() {
	s.d.Jobs.Register(JobProcessComment, s.runProcessComment, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	s.d.Jobs.Register(JobReply, s.runReply, jobs.WithMaxAttempts(6), jobs.WithTimeout(45*time.Second))
	s.d.Jobs.Register(JobExpireClaim, s.runExpireClaim, jobs.WithMaxAttempts(10), jobs.WithTimeout(time.Minute))
	s.d.Jobs.Register(JobSweepExpired, s.runSweep, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	s.d.Jobs.Every(JobSweepExpired, sweepInterval)
}

func tenantOf(j jobs.Job) (uuid.UUID, error) {
	if j.TenantID == nil || *j.TenantID == uuid.Nil {
		return uuid.Nil, jobs.Permanent(apperr.BadRequest("invalid_payload", j.Kind+" needs a tenant"))
	}
	return *j.TenantID, nil
}

// transient maps "a provider module is not there (yet)" to a delayed retry instead of a fast backoff.
func transient(err error) error {
	if err == nil {
		return nil
	}
	e := apperr.From(err)
	if e.Kind == apperr.KindUnavailable {
		return jobs.RetryAfter(err, 30*time.Second)
	}
	return err
}

func (s *service) runProcessComment(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	var p struct {
		CommentID uuid.UUID `json:"comment_id"`
	}
	if err := j.Decode(&p); err != nil || p.CommentID == uuid.Nil {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "comment_id required"))
	}
	_, err = s.processComment(ctx, tid, p.CommentID, processOpts{})
	if apperr.IsNotFound(err) {
		return nil
	}
	if apperr.HasCode(err, "retry") {
		return jobs.RetryAfter(err, time.Second)
	}
	return transient(err)
}

func (s *service) runExpireClaim(ctx context.Context, j jobs.Job) error {
	tid, err := tenantOf(j)
	if err != nil {
		return err
	}
	var p struct {
		ClaimID uuid.UUID `json:"claim_id"`
	}
	if err := j.Decode(&p); err != nil || p.ClaimID == uuid.Nil {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "claim_id required"))
	}
	_, err = s.expireClaim(ctx, tid, p.ClaimID)
	return transient(err)
}

func (s *service) runSweep(ctx context.Context, _ jobs.Job) error {
	tenants, err := db.TenantRead(ctx, s.d.DB, routingScope, func(tx pgx.Tx) ([]uuid.UUID, error) {
		return s.st.dueClaimTenants(ctx, tx, s.now(), 500)
	})
	if err != nil {
		return err
	}
	for _, tid := range tenants {
		if _, err := s.sweepExpired(ctx, tid, nil); err != nil {
			s.d.Log.Warn("live: expiry sweep failed", "tenant_id", tid, "code", apperr.From(err).Code)
		}
	}
	return nil
}
