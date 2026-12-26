package connect

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The AI listing writer as a job (follow-up, 2026-12-04). Writing drafts for several products, or with an LLM, can take
// minutes: POST /listing-drafts/generate answers 202 {data: [], job} and a background job writes product by product,
// saving progress after each (a retried job resumes; a product that fails is recorded and the others go on). One
// product with the deterministic writer (no LLM) stays synchronous: 201 {data: drafts}, as before.
//
//	GET /v1/connect/listing-jobs           the workspace's recent jobs
//	GET /v1/connect/listing-jobs/{id}      one job's progress

// JobGenerateListings is the background kind.
const JobGenerateListings = "connect.generate_listings"

// ListingJobStatus is one of the listing job statuses below.
type ListingJobStatus = string

// Listing job statuses.
const (
	ListingJobQueued    ListingJobStatus = "queued"
	ListingJobRunning   ListingJobStatus = "running"
	ListingJobSucceeded ListingJobStatus = "succeeded"
	ListingJobPartial   ListingJobStatus = "partial" // some products failed (errors)
	ListingJobFailed    ListingJobStatus = "failed"  // every product failed, or the writer was switched off
)

// ListingJob is one background generation.
type ListingJob struct {
	ID            uuid.UUID         `json:"id"`
	Status        ListingJobStatus  `json:"status"`
	ProductIDs    []uuid.UUID       `json:"product_ids"`
	ConnectionIDs []uuid.UUID       `json:"connection_ids"`
	Languages     []string          `json:"languages" ts:"('bn' | 'en')[]"`
	Tone          string            `json:"tone,omitempty"`
	Total         int               `json:"total"`  // products
	Done          int               `json:"done"`   // products finished (written or failed)
	Failed        int               `json:"failed"` // products that failed
	Drafts        int               `json:"drafts"` // drafts written
	Progress      float64           `json:"progress"`
	Errors        []ListingJobError `json:"errors"`
	Provider      string            `json:"provider,omitempty"`
	CreatedBy     string            `json:"created_by"`
	CreatedAt     time.Time         `json:"created_at"`
	StartedAt     *time.Time        `json:"started_at,omitempty"`
	FinishedAt    *time.Time        `json:"finished_at,omitempty"`

	doneIDs []uuid.UUID
}

// ListingJobError is one product the job could not write.
type ListingJobError struct {
	ProductID uuid.UUID `json:"product_id" ts:"?"`
	Code      string    `json:"code"`
	Message   string    `json:"message"`
}

// generateAsJob decides between the synchronous path (one product, no LLM, not asked for a job) and a job.
func generateAsJob(products int, async, llm bool) bool { return async || products > 1 || llm }

// writerUsesLLM reports whether the listing writer drafts with an LLM (owletly-brain's /readyz).
func (s *service) writerUsesLLM(ctx context.Context) bool {
	if p, ok := s.writer().(interface{ ListingLLM(context.Context) bool }); ok {
		return p.ListingLLM(ctx)
	}
	return false
}

const listingJobCols = `id, status, product_ids, connection_ids, languages, tone, total, done, failed, drafts, done_product_ids, errors,
	provider, created_by, created_at, started_at, finished_at`

func scanListingJob(row pgx.Row) (ListingJob, error) {
	var j ListingJob
	var errs []byte
	err := row.Scan(&j.ID, &j.Status, &j.ProductIDs, &j.ConnectionIDs, &j.Languages, &j.Tone, &j.Total, &j.Done, &j.Failed, &j.Drafts,
		&j.doneIDs, &errs, &j.Provider, &j.CreatedBy, &j.CreatedAt, &j.StartedAt, &j.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, apperr.NotFound("listing_job", nil)
	}
	if err != nil {
		return j, err
	}
	_ = json.Unmarshal(errs, &j.Errors)
	if j.Errors == nil {
		j.Errors = []ListingJobError{}
	}
	if j.Total > 0 {
		j.Progress = float64(j.Done) / float64(j.Total)
	}
	return j, nil
}

// StartListingJob validates the request like the synchronous path (so mistakes are answered at once), records the job
// and queues it.
func (s *service) StartListingJob(ctx context.Context, tid uuid.UUID, in GenerateInput, actor string) (ListingJob, error) {
	plan, err := s.planGenerate(ctx, tid, in)
	if err != nil {
		return ListingJob{}, err
	}
	for _, pid := range plan.products { // unknown products are a 404 now, not a failed job later
		if _, _, _, err := s.productFacts(ctx, tid, pid); err != nil {
			return ListingJob{}, err
		}
	}
	now := s.now()
	id := ids.New()
	var job ListingJob
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO connect.listing_jobs (id, tenant_id, product_ids, connection_ids, languages, tone, total,
			created_by, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,left($8,200),$9,$9)`,
			id, tid, plan.products, plan.cids, plan.langs, plan.tone, len(plan.products), actor, now); err != nil {
			return err
		}
		if err := s.enqueue(ctx, tx, tid, JobGenerateListings, map[string]any{"job_id": id}, "connect:listing_job:"+id.String(), time.Time{}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_job.started", Resource: "connect.listing_job", ResourceID: id.String(),
			After: map[string]any{"products": len(plan.products), "connections": plan.cids, "languages": plan.langs}}); err != nil {
			return err
		}
		var err error
		job, err = scanListingJob(tx.QueryRow(ctx, `SELECT `+listingJobCols+` FROM connect.listing_jobs WHERE id=$1`, id))
		return err
	})
	return job, err
}

// runListingJob writes the job's products one by one, saving progress after each.
func (s *service) runListingJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: listing job without tenant"))
	}
	tid := *j.TenantID
	var in struct {
		JobID uuid.UUID `json:"job_id"`
	}
	if err := j.Decode(&in); err != nil || in.JobID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad listing job payload"))
	}
	job, err := s.getListingJob(ctx, tid, in.JobID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if job.Status != ListingJobQueued && job.Status != ListingJobRunning {
		return nil // finished
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.listing_jobs SET status='running', started_at=coalesce(started_at,$2), updated_at=$2 WHERE id=$1`, job.ID, s.now())
		return err
	}); err != nil {
		return err
	}
	plan, err := s.planGenerate(ctx, tid, GenerateInput{ProductIDs: job.ProductIDs, ConnectionIDs: job.ConnectionIDs, Languages: job.Languages, Tone: job.Tone})
	if err != nil {
		if apperr.From(err).Status() >= 500 {
			return err // transient: retried
		}
		return s.finishListingJob(ctx, tid, job.ID, ListingJobFailed, &ListingJobError{Code: apperr.From(err).Code, Message: apperr.From(err).Message})
	}
	actor := job.CreatedBy
	for _, pid := range job.ProductIDs {
		if slices.Contains(job.doneIDs, pid) {
			continue // done by an earlier attempt
		}
		ds, provider, gerr := s.generateProduct(audit.WithActor(ctx, audit.System("job:"+JobGenerateListings)), tid, plan, pid, actor)
		if gerr != nil && apperr.From(gerr).Status() >= 500 && !j.IsLastAttempt() {
			return gerr // transient (database, brain timeouts are already a fallback): the retry resumes here
		}
		var perr *ListingJobError
		if gerr != nil {
			ae := apperr.From(gerr)
			perr = &ListingJobError{ProductID: pid, Code: ae.Code, Message: ae.Message}
		}
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			errs := []byte(`[]`)
			if perr != nil {
				errs, _ = json.Marshal([]ListingJobError{*perr})
			}
			_, err := tx.Exec(ctx, `UPDATE connect.listing_jobs SET done=done+1, failed=failed+$3, drafts=drafts+$4,
				done_product_ids=array_append(done_product_ids, $2), errors=errors || $5::jsonb,
				provider=CASE WHEN $6 = '' THEN provider ELSE $6 END, updated_at=$7 WHERE id=$1`,
				job.ID, pid, boolInt(perr != nil), len(ds), errs, provider, s.now())
			return err
		}); err != nil {
			return err
		}
	}
	job, err = s.getListingJob(ctx, tid, job.ID)
	if err != nil {
		return err
	}
	status := ListingJobSucceeded
	switch {
	case job.Failed == job.Total:
		status = ListingJobFailed
	case job.Failed > 0:
		status = ListingJobPartial
	}
	return s.finishListingJob(ctx, tid, job.ID, status, nil)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *service) finishListingJob(ctx context.Context, tid, id uuid.UUID, status string, jobErr *ListingJobError) error {
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		errs := []byte(`[]`)
		if jobErr != nil {
			errs, _ = json.Marshal([]ListingJobError{*jobErr})
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_jobs SET status=$2, errors=errors || $3::jsonb, finished_at=$4, updated_at=$4 WHERE id=$1`,
			id, status, errs, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_job.finished", Resource: "connect.listing_job", ResourceID: id.String(),
			After: map[string]any{"status": status}})
	})
}

func (s *service) getListingJob(ctx context.Context, tid, id uuid.UUID) (ListingJob, error) {
	return db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (ListingJob, error) {
		return scanListingJob(tx.QueryRow(ctx, `SELECT `+listingJobCols+` FROM connect.listing_jobs WHERE id=$1`, id))
	})
}

func (s *service) listListingJobs(ctx context.Context, tid uuid.UUID, status string) ([]ListingJob, error) {
	out := []ListingJob{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+listingJobCols+` FROM connect.listing_jobs WHERE ($1 = '' OR status = $1)
			ORDER BY created_at DESC, id DESC LIMIT 20`, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanListingJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, err
}

// --- routes ---------------------------------------------------------------------------------------------------------

func (m *Module) listListingJobs(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	st := r.URL.Query().Get("status")
	switch st {
	case "", ListingJobQueued, ListingJobRunning, ListingJobSucceeded, ListingJobPartial, ListingJobFailed:
	default:
		return apperr.Invalid("invalid status", apperr.Field("status", "invalid", "queued, running, succeeded, partial or failed"))
	}
	v, err := m.svc.listListingJobs(r.Context(), tid, st)
	return httpx.Reply(w, httpx.ListOf(v), err)
}

func (m *Module) getListingJobRoute(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	j, err := m.svc.getListingJob(r.Context(), tid, id)
	return httpx.Reply(w, j, err)
}
