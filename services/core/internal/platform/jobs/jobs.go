// Package jobs is Owletly's background job queue: a Postgres table
// (platform.jobs) consumed with SELECT ... FOR UPDATE SKIP LOCKED.
//
//	// in Init:
//	d.Jobs.Register("books.close_period", s.closePeriod, jobs.WithTimeout(2*time.Minute))
//	d.Jobs.Every("stock.expire_reservations", time.Minute)
//	// in a business transaction (atomic with your writes):
//	d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: "books.close_period", TenantID: &tid,
//	    Payload: jobs.MustJSON(closeInput{Month: "2026-11"}), UniqueKey: "close:2026-11:" + tid.String()})
//
// Semantics:
//   - Statuses: pending → running → done | failed (will retry) | dead (exhausted).
//   - UniqueKey dedupes while a job is pending/running/failed; Enqueue returns
//     the existing job's id. With Coalesce the request is not dropped: a
//     pending or retrying job takes the new payload and runs no later than
//     asked; a running job runs exactly once more after it finishes (the
//     owner's "Sync now" while a sync runs).
//   - Retries: exponential backoff base·2^(attempt-1) capped at max (default
//     2s … 1h). Return jobs.RetryAfter(err, d) to choose the delay or
//     jobs.Permanent(err) to dead-letter immediately.
//   - Every(kind, interval): exactly one active occurrence per kind across all
//     workers; the next occurrence is scheduled when one finishes (even if it died).
//   - Workers only claim kinds registered in their process.
//   - Handlers are at-least-once: make them idempotent.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// Statuses.
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusDead    = "dead"
)

// Defaults.
const (
	DefaultMaxAttempts = 10
	DefaultTimeout     = 5 * time.Minute
	defaultLease       = 15 * time.Minute
)

// Job is a unit of background work.
type Job struct {
	ID          uuid.UUID       `json:"id"`
	Kind        string          `json:"kind"`
	TenantID    *uuid.UUID      `json:"tenant_id"`
	Payload     json.RawMessage `json:"payload" ts:"?"`
	RunAt       time.Time       `json:"run_at"`
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"max_attempts"`
	UniqueKey   string          `json:"unique_key,omitempty"`
	// Coalesce (enqueue only, with UniqueKey): when a job with the key is already active the request is merged
	// into it instead of being dropped. Pending or failed (awaiting retry): the new payload replaces the old one
	// and run_at becomes the earlier of the two. Running: the payload is kept for one follow-up run, queued when
	// this run ends (done / dead) or carried by its retry (failed). Any number of requests during one run make
	// exactly one follow-up; the latest request's payload wins.
	Coalesce bool `json:"-"`
	// MergePayload (with Coalesce): the request's payload is merged into the one already queued key by key (JSON
	// object, top level: a key the request carries replaces the earlier value, a key it omits keeps it) instead of
	// replacing it. 2026-12-05 review: a full resync {"full":true} coalesced with a later plain "Sync now" {} lost
	// its flag; with omitempty flags the merge keeps the stronger request.
	MergePayload bool          `json:"-"`
	Status       string        `json:"status" ts:"JobStatus | (string & {})"`
	LastError    string        `json:"last_error,omitempty" ts:"string | null"`
	Every        time.Duration `json:"every,omitempty"`
	LockedBy     string        `json:"locked_by,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
	FinishedAt   *time.Time    `json:"finished_at,omitempty" ts:"null"`
}

// Decode unmarshals the payload into dst.
func (j Job) Decode(dst any) error {
	if len(j.Payload) == 0 {
		return nil
	}
	return json.Unmarshal(j.Payload, dst)
}

// IsLastAttempt reports whether a failure now would dead-letter the job.
func (j Job) IsLastAttempt() bool { return j.Attempts >= j.MaxAttempts }

// MustJSON marshals v for Job.Payload, panicking on error (static types).
func MustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("jobs: payload: %v", err))
	}
	return b
}

// Handler processes one job. Returning nil marks it done.
type Handler func(ctx context.Context, j Job) error

// Option configures a registered kind.
type Option func(*kindOpts)

type kindOpts struct {
	timeout     time.Duration
	maxAttempts int
}

// WithTimeout bounds each execution (default 5m).
func WithTimeout(d time.Duration) Option { return func(o *kindOpts) { o.timeout = d } }

// WithMaxAttempts sets the default max attempts for jobs of this kind.
func WithMaxAttempts(n int) Option { return func(o *kindOpts) { o.maxAttempts = n } }

type permanentErr struct{ err error }

func (p permanentErr) Error() string { return p.err.Error() }
func (p permanentErr) Unwrap() error { return p.err }

// Permanent marks err as non-retryable: the job goes straight to dead.
func Permanent(err error) error { return permanentErr{err} }

// IsPermanent reports whether err (or an error it wraps) was marked with Permanent.
func IsPermanent(err error) bool {
	var p permanentErr
	return errors.As(err, &p)
}

type retryAfterErr struct {
	err   error
	delay time.Duration
}

func (r retryAfterErr) Error() string { return r.err.Error() }
func (r retryAfterErr) Unwrap() error { return r.err }

// KilledRetryDelay is when a job paused by a kill switch (its handler
// returned 503 module_killed) runs again; the attempt is not counted.
const KilledRetryDelay = time.Minute

// RetryAfter asks for the next attempt after delay instead of the backoff.
func RetryAfter(err error, delay time.Duration) error { return retryAfterErr{err, delay} }

type kindEntry struct {
	h    Handler
	opts kindOpts
}

// Queue is the job queue + worker pool.
type Queue struct {
	db       *db.DB
	clk      clock.Clock
	log      *slog.Logger
	metrics  *telemetry.Metrics
	workerID string

	mu       sync.RWMutex
	paused   func(ctx context.Context, tenantID uuid.UUID, module string) (bool, error)
	kinds    map[string]kindEntry
	every    map[string]time.Duration
	base     time.Duration
	max      time.Duration
	poll     time.Duration
	wake     chan struct{}
	inflight sync.WaitGroup
}

// NewQueue builds a Queue. metrics may be nil.
func NewQueue(database *db.DB, clk clock.Clock, log *slog.Logger, metrics *telemetry.Metrics) *Queue {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	host, _ := os.Hostname()
	return &Queue{
		db: database, clk: clk, log: log, metrics: metrics,
		workerID: fmt.Sprintf("%s:%d:%s", host, os.Getpid(), ids.New().String()[24:]),
		kinds:    map[string]kindEntry{}, every: map[string]time.Duration{},
		base: 2 * time.Second, max: time.Hour, poll: time.Second, wake: make(chan struct{}, 1),
	}
}

// SetBackoff tunes retry backoff (base·2^(n-1), capped at max).
func (q *Queue) SetBackoff(base, max time.Duration) {
	q.mu.Lock()
	q.base, q.max = base, max
	q.mu.Unlock()
}

// SetPauseCheck makes workers hold the jobs of a killed module (kinds are "<module>.<name>"; the check gets the
// job's tenant, uuid.Nil for platform jobs): they are rescheduled after KilledRetryDelay without spending an
// attempt (kill switch runbook §2: "jobs of the module: workers skip its kinds"). The platform wires
// tenancy.Store.IsKilled (app.BuildDeps). Without it a killed module's jobs kept running (E2E suite).
func (q *Queue) SetPauseCheck(fn func(ctx context.Context, tenantID uuid.UUID, module string) (bool, error)) {
	q.mu.Lock()
	q.paused = fn
	q.mu.Unlock()
}

// SetPollInterval tunes how often idle workers poll (default 1s).
func (q *Queue) SetPollInterval(d time.Duration) {
	q.mu.Lock()
	q.poll = d
	q.mu.Unlock()
}

// Register binds a handler to kind. Kinds are "<module>.<name>".
func (q *Queue) Register(kind string, h Handler, opts ...Option) {
	o := kindOpts{timeout: DefaultTimeout, maxAttempts: DefaultMaxAttempts}
	for _, fn := range opts {
		fn(&o)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, dup := q.kinds[kind]; dup {
		panic("jobs: kind registered twice: " + kind)
	}
	q.kinds[kind] = kindEntry{h: h, opts: o}
}

// Every schedules kind to run periodically (global, TenantID nil). The kind
// must be registered with a handler. To do per-tenant work, fan out from the
// periodic job by enqueueing tenant jobs.
func (q *Queue) Every(kind string, interval time.Duration) {
	if interval < time.Second {
		interval = time.Second
	}
	q.mu.Lock()
	q.every[kind] = interval
	q.mu.Unlock()
}

// KindInfo describes a registered kind (ops).
type KindInfo struct {
	Kind        string        `json:"kind"`
	Every       time.Duration `json:"every,omitempty"`
	Timeout     time.Duration `json:"timeout"`
	MaxAttempts int           `json:"max_attempts"`
}

// Kinds lists registered kinds.
func (q *Queue) Kinds() []KindInfo {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]KindInfo, 0, len(q.kinds))
	for k, e := range q.kinds {
		out = append(out, KindInfo{Kind: k, Every: q.every[k], Timeout: e.opts.timeout, MaxAttempts: e.opts.maxAttempts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

func (q *Queue) kindNames() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]string, 0, len(q.kinds))
	for k := range q.kinds {
		out = append(out, k)
	}
	return out
}

// Enqueue inserts j in its own transaction. See EnqueueTx.
func (q *Queue) Enqueue(ctx context.Context, j Job) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		id, err = q.EnqueueTx(ctx, tx, j)
		return err
	})
	return id, err
}

// EnqueueTx inserts j inside the caller's transaction (tenant or platform),
// so the job exists iff the business change commits. With a UniqueKey that
// is already active, nothing is inserted and the existing id is returned.
func (q *Queue) EnqueueTx(ctx context.Context, tx pgx.Tx, j Job) (uuid.UUID, error) {
	if j.Kind == "" {
		return uuid.Nil, errors.New("jobs: kind required")
	}
	now := q.clk.Now()
	if j.ID == uuid.Nil {
		j.ID = ids.New()
	}
	if j.RunAt.IsZero() {
		j.RunAt = now
	}
	if j.MaxAttempts <= 0 {
		q.mu.RLock()
		if e, ok := q.kinds[j.Kind]; ok {
			j.MaxAttempts = e.opts.maxAttempts
		}
		q.mu.RUnlock()
		if j.MaxAttempts <= 0 {
			j.MaxAttempts = DefaultMaxAttempts
		}
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage(`{}`)
	}
	if j.TenantID == nil {
		if t := db.CurrentTenant(tx); t != uuid.Nil {
			j.TenantID = &t
		}
	}
	var uk *string
	if j.UniqueKey != "" {
		uk = &j.UniqueKey
	}
	var everyMS *int64
	if j.Every > 0 {
		ms := j.Every.Milliseconds()
		everyMS = &ms
	}
	var id uuid.UUID
	for attempt := 0; ; attempt++ {
		err := tx.QueryRow(ctx, `INSERT INTO platform.jobs
			(id, kind, tenant_id, payload, status, run_at, attempts, max_attempts, unique_key, every_ms, created_at, updated_at)
			VALUES ($1,$2,$3,$4,'pending',$5,0,$6,$7,$8,$9,$9)
			ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('pending','running','failed') DO NOTHING
			RETURNING id`,
			j.ID, j.Kind, j.TenantID, []byte(j.Payload), j.RunAt, j.MaxAttempts, uk, everyMS, now).Scan(&id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, fmt.Errorf("jobs: enqueue %s: %w", j.Kind, err)
		}
		if err == nil {
			q.signal()
			return id, nil
		}
		if !j.Coalesce || j.Every > 0 {
			// deduplicated: return the active job's id
			err = tx.QueryRow(ctx, `SELECT id FROM platform.jobs WHERE unique_key=$1 AND status IN ('pending','running','failed')`, j.UniqueKey).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return uuid.Nil, nil
			}
			return id, err
		}
		// coalesce into the active job (row lock: serialised with the worker's finish)
		var status string
		err = tx.QueryRow(ctx, `UPDATE platform.jobs SET
			payload       = CASE WHEN status = 'running' THEN payload
			                     WHEN $5 AND jsonb_typeof(payload) = 'object' AND jsonb_typeof($2::jsonb) = 'object' THEN payload || $2::jsonb
			                     ELSE $2 END,
			run_at        = CASE WHEN status = 'running' THEN run_at ELSE least(run_at, $3) END,
			rerun_payload = CASE WHEN status <> 'running' THEN rerun_payload
			                     WHEN $5 AND jsonb_typeof(coalesce(rerun_payload, payload)) = 'object' AND jsonb_typeof($2::jsonb) = 'object'
			                       THEN coalesce(rerun_payload, '{}'::jsonb) || $2::jsonb
			                     ELSE $2 END,
			rerun_at      = CASE WHEN status = 'running' THEN $3 ELSE rerun_at END,
			updated_at    = $4
			WHERE unique_key = $1 AND status IN ('pending','running','failed') RETURNING id, status`,
			j.UniqueKey, []byte(j.Payload), j.RunAt, now, j.MergePayload).Scan(&id, &status)
		if errors.Is(err, pgx.ErrNoRows) && attempt < 3 {
			continue // the active job finished in between: insert again
		}
		if err != nil {
			return uuid.Nil, fmt.Errorf("jobs: coalesce %s: %w", j.Kind, err)
		}
		if status != StatusRunning {
			q.signal()
		}
		return id, nil
	}
}

func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// EnsureSchedules makes sure every Every() kind has one active occurrence.
func (q *Queue) EnsureSchedules(ctx context.Context) error {
	q.mu.RLock()
	every := make(map[string]time.Duration, len(q.every))
	for k, v := range q.every {
		every[k] = v
	}
	q.mu.RUnlock()
	for kind, iv := range every {
		if _, err := q.Enqueue(ctx, Job{Kind: kind, UniqueKey: "every:" + kind, Every: iv, RunAt: q.clk.Now()}); err != nil {
			return err
		}
	}
	return nil
}

const jobCols = `id, kind, tenant_id, payload, status, run_at, attempts, max_attempts, coalesce(unique_key,''),
	coalesce(every_ms,0), coalesce(last_error,''), coalesce(locked_by,''), created_at, updated_at, finished_at`

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	var payload []byte
	var everyMS int64
	err := row.Scan(&j.ID, &j.Kind, &j.TenantID, &payload, &j.Status, &j.RunAt, &j.Attempts, &j.MaxAttempts,
		&j.UniqueKey, &everyMS, &j.LastError, &j.LockedBy, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	j.Payload = payload
	j.Every = time.Duration(everyMS) * time.Millisecond
	return j, err
}

// claim marks up to n due jobs of the given kinds as running.
func (q *Queue) claim(ctx context.Context, kinds []string, n int) ([]Job, error) {
	if n <= 0 || len(kinds) == 0 {
		return nil, nil
	}
	now := q.clk.Now()
	var out []Job
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE platform.jobs j
			SET status='running', attempts=j.attempts+1, locked_by=$1, locked_at=$2, updated_at=$2
			WHERE j.id IN (
				SELECT id FROM platform.jobs
				WHERE status IN ('pending','failed') AND run_at <= $2 AND kind = ANY($3)
				ORDER BY run_at, id LIMIT $4 FOR UPDATE SKIP LOCKED)
			RETURNING `+jobCols, q.workerID, now, kinds, n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	sort.Slice(out, func(i, k int) bool { return out[i].RunAt.Before(out[k].RunAt) })
	return out, err
}

func (q *Queue) backoff(attempt int) time.Duration {
	q.mu.RLock()
	base, max := q.base, q.max
	q.mu.RUnlock()
	d := base
	for i := 1; i < attempt && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	return d
}

// execute runs one claimed job and records the outcome.
func (q *Queue) execute(ctx context.Context, j Job) {
	q.mu.RLock()
	e, ok := q.kinds[j.Kind]
	paused := q.paused
	q.mu.RUnlock()
	var herr error
	switch {
	case !ok:
		herr = Permanent(fmt.Errorf("no handler registered for kind %q", j.Kind))
	case paused != nil:
		tid := uuid.Nil
		if j.TenantID != nil {
			tid = *j.TenantID
		}
		module, _, _ := strings.Cut(j.Kind, ".")
		killed, err := paused(ctx, tid, module)
		switch {
		case err != nil:
			herr = err
		case killed:
			herr = apperr.Unavailable("module_killed", "module "+module+" is paused by a kill switch")
		default:
			herr = q.call(ctx, e, j)
		}
	default:
		herr = q.call(ctx, e, j)
	}
	if err := q.finish(context.WithoutCancel(ctx), j, herr); err != nil {
		q.log.Error("jobs: finish failed", "job", j.ID, "kind", j.Kind, "err", err)
	}
}

func (q *Queue) call(ctx context.Context, e kindEntry, j Job) (err error) {
	hctx, cancel := context.WithTimeout(ctx, e.opts.timeout)
	defer cancel()
	hctx = audit.WithActor(hctx, audit.System("job:"+j.Kind))
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return e.h(hctx, j)
}

func (q *Queue) finish(ctx context.Context, j Job, herr error) error {
	now := q.clk.Now()
	status := StatusDone
	var lastErr *string
	runAt := j.RunAt
	refund := 0 // attempts given back (paused by a kill switch)
	if herr != nil {
		msg := herr.Error()
		if len(msg) > 4000 {
			msg = msg[:4000]
		}
		lastErr = &msg
		var perm permanentErr
		var ra retryAfterErr
		switch {
		case apperr.HasCode(herr, "module_killed") && !errors.As(herr, &perm):
			// a kill switch is engaged on a module this job needs (D-064): pause
			// without spending the attempt budget; resume after the release
			status = StatusFailed
			runAt = now.Add(KilledRetryDelay)
			refund = 1
		case errors.As(herr, &perm) || j.Attempts >= j.MaxAttempts:
			status = StatusDead
		case errors.As(herr, &ra):
			status = StatusFailed
			runAt = now.Add(ra.delay)
		default:
			status = StatusFailed
			runAt = now.Add(q.backoff(j.Attempts))
		}
		q.log.Warn("jobs: handler failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "status", status, "err", herr)
	}
	if q.metrics != nil {
		q.metrics.Jobs.WithLabelValues(j.Kind, status).Inc()
	}
	return q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var finished *time.Time
		if status == StatusDone || status == StatusDead {
			finished = &now
		}
		// a coalesced request made while this run was running (Job.Coalesce): read it under the row lock
		var rerun []byte
		var rerunAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT rerun_payload, rerun_at FROM platform.jobs WHERE id=$1 AND status='running' FOR UPDATE`, j.ID).
			Scan(&rerun, &rerunAt); errors.Is(err, pgx.ErrNoRows) {
			return nil // reaped or cancelled meanwhile
		} else if err != nil {
			return err
		}
		retryCarries := rerun != nil && status == StatusFailed // the retry reads fresh state: it is the follow-up
		tag, err := tx.Exec(ctx, `UPDATE platform.jobs SET status=$2, last_error=$3, run_at=$4, finished_at=$5,
			locked_by=NULL, locked_at=NULL, updated_at=$6, attempts=greatest(attempts-$7, 0),
			payload = CASE WHEN $8 THEN rerun_payload ELSE payload END, rerun_payload=NULL, rerun_at=NULL
			WHERE id=$1 AND status='running'`,
			j.ID, status, lastErr, runAt, finished, now, refund, retryCarries)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // reaped or cancelled meanwhile
		}
		if j.Every > 0 && (status == StatusDone || status == StatusDead) {
			_, err = q.EnqueueTx(ctx, tx, Job{Kind: j.Kind, UniqueKey: j.UniqueKey, Every: j.Every,
				RunAt: now.Add(j.Every), MaxAttempts: j.MaxAttempts, Payload: j.Payload})
			return err
		}
		if rerun != nil && !retryCarries && j.UniqueKey != "" {
			at := now
			if rerunAt != nil && rerunAt.After(now) {
				at = *rerunAt
			}
			_, err = q.EnqueueTx(ctx, tx, Job{Kind: j.Kind, TenantID: j.TenantID, UniqueKey: j.UniqueKey, RunAt: at,
				MaxAttempts: j.MaxAttempts, Payload: rerun, Coalesce: true})
		}
		return err
	})
}

// Run starts concurrency workers and blocks until ctx is cancelled, then
// waits (up to drain) for in-flight jobs. Only registered kinds are claimed.
func (q *Queue) Run(ctx context.Context, concurrency int, drain time.Duration) error {
	if concurrency < 1 {
		concurrency = 1
	}
	if err := q.EnsureSchedules(ctx); err != nil {
		q.log.Error("jobs: ensure schedules", "err", err)
	}
	sem := make(chan struct{}, concurrency)
	reap := time.NewTicker(30 * time.Second)
	defer reap.Stop()
	// handlers keep running during drain even after ctx is cancelled
	hctx, hcancel := context.WithCancel(context.WithoutCancel(ctx))
	defer hcancel()
	for {
		if ctx.Err() != nil {
			break
		}
		free := concurrency - len(sem)
		var claimed []Job
		if free > 0 {
			var err error
			claimed, err = q.claim(ctx, q.kindNames(), free)
			if err != nil && ctx.Err() == nil {
				q.log.Error("jobs: claim", "err", err)
			}
		}
		for _, j := range claimed {
			sem <- struct{}{}
			q.inflight.Add(1)
			go func(j Job) {
				defer func() { <-sem; q.inflight.Done() }()
				q.execute(hctx, j)
			}(j)
		}
		if len(claimed) == free && free > 0 {
			continue // likely more work
		}
		q.mu.RLock()
		poll := q.poll
		q.mu.RUnlock()
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-time.After(poll):
		case <-reap.C:
			if n, err := q.ReapStale(ctx, defaultLease); err != nil {
				q.log.Error("jobs: reap", "err", err)
			} else if n > 0 {
				q.log.Warn("jobs: reaped stale running jobs", "count", n)
			}
		}
	}
	done := make(chan struct{})
	go func() { q.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(drain):
		hcancel()
		q.log.Warn("jobs: drain timeout; cancelled in-flight jobs")
		<-done
	}
	return nil
}

// RunDue synchronously runs every due job of the given kinds (all registered
// kinds when none given) until none are due. Used by tests (testkit.RunJobs)
// and the CLI. Returns the number of executions.
func (q *Queue) RunDue(ctx context.Context, kinds ...string) (int, error) {
	if len(kinds) == 0 {
		kinds = q.kindNames()
	}
	total := 0
	for i := 0; i < 10000; i++ {
		claimed, err := q.claim(ctx, kinds, 50)
		if err != nil {
			return total, err
		}
		if len(claimed) == 0 {
			return total, nil
		}
		for _, j := range claimed {
			q.execute(ctx, j)
			total++
		}
	}
	return total, errors.New("jobs: RunDue did not quiesce (job loop?)")
}

// ReapStale returns running jobs whose lease expired (crashed worker) to failed.
func (q *Queue) ReapStale(ctx context.Context, lease time.Duration) (int64, error) {
	now := q.clk.Now()
	var n int64
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// a coalesced request made during the lost run is folded into its retry (the retry is the follow-up)
		tag, err := tx.Exec(ctx, `UPDATE platform.jobs SET status='failed', run_at=$1, locked_by=NULL, locked_at=NULL,
			last_error='lease expired (worker crashed or timed out)', updated_at=$1,
			payload=coalesce(rerun_payload, payload), rerun_payload=NULL, rerun_at=NULL
			WHERE status='running' AND locked_at < $2`, now, now.Add(-lease))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// Get loads one job.
func (q *Queue) Get(ctx context.Context, id uuid.UUID) (Job, error) {
	var j Job
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `SELECT `+jobCols+` FROM platform.jobs WHERE id=$1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("job", id)
		}
		return err
	})
	return j, err
}

// Retry resets a failed/dead job to run now with a fresh attempt budget.
func (q *Queue) Retry(ctx context.Context, id uuid.UUID) (Job, error) {
	now := q.clk.Now()
	var j Job
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `UPDATE platform.jobs SET status='pending', attempts=0, run_at=$2,
			finished_at=NULL, updated_at=$2 WHERE id=$1 AND status IN ('failed','dead') RETURNING `+jobCols, id, now))
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.Get(ctx, id); gerr != nil {
				return gerr
			}
			return apperr.Conflict("job_not_retryable", "only failed or dead jobs can be retried")
		}
		if err != nil && apperr.IsConflict(err) {
			return apperr.Conflict("job_duplicate_active", "another job with the same unique key is active")
		}
		return err
	})
	if err == nil {
		q.signal()
	}
	return j, err
}

// Cancel dead-letters a pending/failed job with reason.
func (q *Queue) Cancel(ctx context.Context, id uuid.UUID, reason string) (Job, error) {
	now := q.clk.Now()
	var j Job
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `UPDATE platform.jobs SET status='dead', last_error=$3, finished_at=$2, updated_at=$2
			WHERE id=$1 AND status IN ('pending','failed') RETURNING `+jobCols, id, now, "cancelled: "+reason))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("job_not_cancellable", "only pending or failed jobs can be cancelled")
		}
		return err
	})
	return j, err
}

// Filter narrows List.
type Filter struct {
	Status   string
	Kind     string // exact, or prefix ending with "." / "*"
	TenantID *uuid.UUID
	Limit    int
	Before   uuid.UUID // keyset cursor: ids lower than this (newest first)
}

// List returns jobs newest first.
func (q *Queue) List(ctx context.Context, f Filter) ([]Job, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	kind, prefix := f.Kind, ""
	if strings.HasSuffix(kind, "*") || strings.HasSuffix(kind, ".") {
		prefix, kind = strings.TrimSuffix(kind, "*"), ""
	}
	var out []Job
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+jobCols+` FROM platform.jobs
			WHERE ($1 = '' OR status = $1) AND ($2 = '' OR kind = $2) AND ($3 = '' OR kind LIKE $3 || '%')
			  AND ($4::uuid IS NULL OR tenant_id = $4) AND ($5::uuid = '00000000-0000-0000-0000-000000000000' OR id < $5)
			ORDER BY id DESC LIMIT $6`, f.Status, kind, prefix, f.TenantID, f.Before, f.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, err
}

// KindStats aggregates one kind.
type KindStats struct {
	Kind    string `json:"kind"`
	Pending int    `json:"pending"`
	Running int    `json:"running"`
	Failed  int    `json:"failed"`
	Dead    int    `json:"dead"`
	Done    int    `json:"done"`
}

// Stats is a queue overview.
type Stats struct {
	ByStatus map[string]int `json:"by_status"`
	ByKind   []KindStats    `json:"by_kind"`
	// OldestDueSeconds is how long the oldest due row (pending or failed, run_at passed) of any kind has waited: rows
	// of a kind no worker runs count too (the ops Jobs page and the vmalert rule should see them).
	OldestDueSeconds float64 `json:"oldest_due_seconds"`
	// OldestDueRegisteredSeconds is the same for the kinds this process's workers run (RegisteredKinds), the rows a
	// worker will claim: how far behind the queue is. 0 when none is due or none is registered. Added 2026-12-18
	// (BUG-1041) for the e2e harness's wait for the backlog, which an older row of an unregistered kind would pin.
	OldestDueRegisteredSeconds float64    `json:"oldest_due_registered_seconds" ts:"?"`
	RegisteredKinds            []KindInfo `json:"registered_kinds"`
}

// Stats summarises the queue for ops.
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	st := Stats{ByStatus: map[string]int{}, RegisteredKinds: q.Kinds()}
	now := q.clk.Now()
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, status, count(*) FROM platform.jobs GROUP BY kind, status ORDER BY kind`)
		if err != nil {
			return err
		}
		byKind := map[string]*KindStats{}
		var order []string
		for rows.Next() {
			var k, s string
			var n int
			if err := rows.Scan(&k, &s, &n); err != nil {
				rows.Close()
				return err
			}
			st.ByStatus[s] += n
			ks, ok := byKind[k]
			if !ok {
				ks = &KindStats{Kind: k}
				byKind[k] = ks
				order = append(order, k)
			}
			switch s {
			case StatusPending:
				ks.Pending = n
			case StatusRunning:
				ks.Running = n
			case StatusFailed:
				ks.Failed = n
			case StatusDead:
				ks.Dead = n
			case StatusDone:
				ks.Done = n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, k := range order {
			st.ByKind = append(st.ByKind, *byKind[k])
		}
		var oldest *time.Time
		if err := tx.QueryRow(ctx, `SELECT min(run_at) FROM platform.jobs WHERE status IN ('pending','failed') AND run_at <= $1`, now).Scan(&oldest); err != nil {
			return err
		}
		if oldest != nil {
			st.OldestDueSeconds = now.Sub(*oldest).Seconds()
		}
		// the rows claim would pick (its predicate), so an unclaimable older row does not hide how far behind it is
		if kinds := q.kindNames(); len(kinds) > 0 {
			var oldestReg *time.Time
			if err := tx.QueryRow(ctx, `SELECT min(run_at) FROM platform.jobs WHERE status IN ('pending','failed') AND run_at <= $1
				AND kind = ANY($2)`, now, kinds).Scan(&oldestReg); err != nil {
				return err
			}
			if oldestReg != nil {
				st.OldestDueRegisteredSeconds = now.Sub(*oldestReg).Seconds()
			}
		}
		return nil
	})
	return st, err
}

// Prune deletes done/dead jobs finished before now-olderThan.
func (q *Queue) Prune(ctx context.Context, olderThan time.Duration) (int64, error) {
	var n int64
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.jobs WHERE status IN ('done','dead') AND finished_at < $1`, q.clk.Now().Add(-olderThan))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}
