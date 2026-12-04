package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

func setup(t *testing.T) (*jobs.Queue, *testkit.Env) {
	env := testkit.New(t)
	return env.Deps.Jobs, env
}

func get(t *testing.T, q *jobs.Queue, id uuid.UUID) jobs.Job {
	t.Helper()
	j, err := q.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestJobRetryBackoffAndDead(t *testing.T) {
	ctx := context.Background()
	q, env := setup(t)
	var calls atomic.Int32
	q.Register("test.flaky", func(context.Context, jobs.Job) error {
		calls.Add(1)
		return errors.New("boom")
	}, jobs.WithMaxAttempts(3))

	id, err := q.Enqueue(ctx, jobs.Job{Kind: "test.flaky", Payload: jobs.MustJSON(map[string]int{"n": 1})})
	if err != nil {
		t.Fatal(err)
	}
	env.RunJobs(t)
	j := get(t, q, id)
	if j.Status != jobs.StatusFailed || j.Attempts != 1 || j.LastError != "boom" {
		t.Fatalf("after 1st run: %+v", j)
	}
	if want := env.Clock.Now().Add(time.Second); !j.RunAt.Equal(want) {
		t.Fatalf("run_at = %v, want %v (backoff base 1s)", j.RunAt, want)
	}
	if env.RunJobs(t) != 0 {
		t.Fatal("job ran before backoff elapsed")
	}
	env.Clock.Advance(time.Second)
	env.RunJobs(t)
	j = get(t, q, id)
	if j.Attempts != 2 || !j.RunAt.Equal(env.Clock.Now().Add(2*time.Second)) {
		t.Fatalf("after 2nd run (exponential backoff): %+v", j)
	}
	env.Clock.Advance(2 * time.Second)
	env.RunJobs(t)
	j = get(t, q, id)
	if j.Status != jobs.StatusDead || j.Attempts != 3 || j.FinishedAt == nil {
		t.Fatalf("after max attempts: %+v", j)
	}
	if calls.Load() != 3 {
		t.Fatalf("handler called %d times, want 3", calls.Load())
	}

	// Retry from ops resets the job.
	if _, err := q.Retry(ctx, id); err != nil {
		t.Fatal(err)
	}
	if j = get(t, q, id); j.Status != jobs.StatusPending {
		t.Fatalf("after Retry: %+v", j)
	}
	env.RunJobs(t)
	if calls.Load() != 4 {
		t.Fatal("retried job did not run")
	}

	stats, err := q.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.ByStatus[jobs.StatusFailed] != 1 {
		t.Fatalf("stats = %+v", stats.ByStatus)
	}
	list, err := q.List(ctx, jobs.Filter{Kind: "test.", Limit: 10})
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v err %v", list, err)
	}
}

func TestJobPermanentRetryAfterUniqueAndPeriodic(t *testing.T) {
	ctx := context.Background()
	q, env := setup(t)
	q.Register("test.perm", func(context.Context, jobs.Job) error { return jobs.Permanent(errors.New("bad input")) })
	var later atomic.Int32
	q.Register("test.later", func(context.Context, jobs.Job) error {
		if later.Add(1) == 1 {
			return jobs.RetryAfter(errors.New("rate limited"), 30*time.Second)
		}
		return nil
	})
	var ticks atomic.Int32
	q.Register("test.tick", func(context.Context, jobs.Job) error { ticks.Add(1); return nil })
	q.Every("test.tick", time.Minute)

	permID, _ := q.Enqueue(ctx, jobs.Job{Kind: "test.perm"})
	laterID, _ := q.Enqueue(ctx, jobs.Job{Kind: "test.later"})
	env.RunJobs(t)
	if j := get(t, q, permID); j.Status != jobs.StatusDead || j.Attempts != 1 {
		t.Fatalf("permanent: %+v", j)
	}
	if j := get(t, q, laterID); j.Status != jobs.StatusFailed || !j.RunAt.Equal(env.Clock.Now().Add(30*time.Second)) {
		t.Fatalf("retry-after: %+v", j)
	}
	env.Clock.Advance(30 * time.Second)
	env.RunJobs(t)
	if j := get(t, q, laterID); j.Status != jobs.StatusDone {
		t.Fatalf("retry-after second run: %+v", j)
	}

	// UniqueKey dedupes while active.
	a, _ := q.Enqueue(ctx, jobs.Job{Kind: "test.later", UniqueKey: "k1", RunAt: env.Clock.Now().Add(time.Hour)})
	b, _ := q.Enqueue(ctx, jobs.Job{Kind: "test.later", UniqueKey: "k1"})
	if a != b {
		t.Fatalf("unique key not deduped: %s vs %s", a, b)
	}

	// Every: one occurrence now, the next one interval later.
	if err := q.EnsureSchedules(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.EnsureSchedules(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
	env.RunJobs(t, "test.tick")
	if ticks.Load() != 1 {
		t.Fatalf("ticks = %d, want 1", ticks.Load())
	}
	if env.RunJobs(t, "test.tick") != 0 {
		t.Fatal("periodic job re-ran before its interval")
	}
	env.Clock.Advance(time.Minute)
	env.RunJobs(t, "test.tick")
	if ticks.Load() != 2 {
		t.Fatalf("ticks = %d, want 2", ticks.Load())
	}
}

// D-064: a job whose handler hit a killed module's port is paused (retried
// after KilledRetryDelay without spending its attempt budget), never dead.
func TestJobPausedByKillSwitchKeepsAttempts(t *testing.T) {
	ctx := context.Background()
	q, env := setup(t)
	var runs atomic.Int32
	q.Register("test.killed", func(context.Context, jobs.Job) error {
		if runs.Add(1) <= 3 {
			return fmt.Errorf("reserve: %w", apperr.Unavailable("module_killed", "module stock is temporarily disabled by operations"))
		}
		return nil
	}, jobs.WithMaxAttempts(1))
	id, _ := q.Enqueue(ctx, jobs.Job{Kind: "test.killed"})
	for i := 0; i < 3; i++ {
		env.RunJobs(t)
		j := get(t, q, id)
		if j.Status != jobs.StatusFailed || j.Attempts != 0 || !j.RunAt.Equal(env.Clock.Now().Add(jobs.KilledRetryDelay)) {
			t.Fatalf("run %d: %+v", i+1, j)
		}
		env.Clock.Advance(jobs.KilledRetryDelay)
	}
	env.RunJobs(t)
	if j := get(t, q, id); j.Status != jobs.StatusDone || j.Attempts != 1 {
		t.Fatalf("after release: %+v", j)
	}
}

func TestEnqueueTxIsAtomicWithBusinessWrite(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	mod.FailJobs = 1
	env := testkit.New(t, mod)
	if _, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "panjabi"}); err != nil {
		t.Fatal(err)
	}
	list, err := env.Deps.Jobs.List(ctx, jobs.Filter{Kind: testmod.JobRecount})
	if err != nil || len(list) != 1 || list[0].TenantID == nil || *list[0].TenantID != env.Tenant {
		t.Fatalf("job not enqueued with tenant: %+v err %v", list, err)
	}
	env.RunJobs(t)
	env.Clock.Advance(time.Second)
	env.RunJobs(t)
	if mod.JobRuns != 2 {
		t.Fatalf("job runs = %d, want 2 (1 failure + 1 success)", mod.JobRuns)
	}
}

func TestWorkerPoolGracefulShutdown(t *testing.T) {
	q, _ := setup(t)
	q.SetPollInterval(10 * time.Millisecond)
	started := make(chan struct{})
	var finished atomic.Bool
	q.Register("test.slow", func(ctx context.Context, _ jobs.Job) error {
		close(started)
		time.Sleep(200 * time.Millisecond)
		finished.Store(true)
		return nil
	})
	if _, err := q.Enqueue(context.Background(), jobs.Job{Kind: "test.slow"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- q.Run(ctx, 2, 5*time.Second) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never claimed the job")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !finished.Load() {
		t.Fatal("Run returned before the in-flight job finished")
	}
}
