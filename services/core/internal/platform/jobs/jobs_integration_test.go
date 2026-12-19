package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// Coalesce: a request for a unique key whose job is pending or retrying is merged into it; one that arrives while
// the job runs is never dropped: exactly one follow-up run happens after it, with the latest request's payload.
func TestCoalescedRerun(t *testing.T) {
	ctx := context.Background()
	q, env := setup(t)
	type in struct {
		N int `json:"n"`
	}
	var seen []int
	var during func(n int)
	fail := false
	q.Register("test.sync", func(_ context.Context, j jobs.Job) error {
		var p in
		_ = j.Decode(&p)
		seen = append(seen, p.N)
		if during != nil {
			d := during
			during = nil
			d(p.N)
		}
		if fail {
			fail = false
			return errors.New("channel down")
		}
		return nil
	}, jobs.WithMaxAttempts(5))
	enqueue := func(n int, coalesce bool, at time.Time) uuid.UUID {
		t.Helper()
		id, err := q.Enqueue(ctx, jobs.Job{Kind: "test.sync", UniqueKey: "sync:1", Payload: jobs.MustJSON(in{N: n}), Coalesce: coalesce, RunAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := env.Clock.Now()

	// pending: merged (one job, the latest payload, the earlier run time)
	a := enqueue(1, false, now.Add(time.Hour))
	if b := enqueue(2, true, now); b != a {
		t.Fatalf("pending job not reused: %s vs %s", a, b)
	}
	if j := get(t, q, a); !j.RunAt.Equal(now) || string(j.Payload) != `{"n": 2}` && string(j.Payload) != `{"n":2}` {
		t.Fatalf("pending job not coalesced: run_at %v payload %s", j.RunAt, j.Payload)
	}
	env.RunJobs(t)
	if fmt.Sprint(seen) != "[2]" {
		t.Fatalf("runs: %v", seen)
	}

	// running: three requests during the run → exactly one follow-up, with the last payload; a plain enqueue
	// during the run is still dropped (unchanged behaviour)
	seen = nil
	enqueue(10, true, time.Time{})
	during = func(int) {
		enqueue(11, true, time.Time{})
		enqueue(12, false, time.Time{})
		enqueue(13, true, time.Time{})
	}
	if n := env.RunJobs(t); n != 2 {
		t.Fatalf("executions: %d, want the run and one follow-up", n)
	}
	if fmt.Sprint(seen) != "[10 13]" {
		t.Fatalf("runs: %v, want [10 13]", seen)
	}
	if env.RunJobs(t) != 0 {
		t.Fatal("more than one follow-up")
	}

	// running and failing: the retry is the follow-up (carries the payload, no extra job), after the backoff
	seen = nil
	fail = true
	id := enqueue(20, true, time.Time{})
	during = func(int) { enqueue(21, true, time.Time{}) }
	if n := env.RunJobs(t); n != 1 {
		t.Fatalf("executions before backoff: %d", n)
	}
	if j := get(t, q, id); j.Status != jobs.StatusFailed || !strings.Contains(string(j.Payload), "21") {
		t.Fatalf("retry does not carry the request: %+v %s", j, j.Payload)
	}
	// a request while it waits for the retry pulls it forward ("Sync now" on a retrying stream)
	if got := enqueue(22, true, time.Time{}); got != id {
		t.Fatalf("retrying job not reused: %s vs %s", got, id)
	}
	if n := env.RunJobs(t); n != 1 || fmt.Sprint(seen) != "[20 22]" {
		t.Fatalf("retry pulled forward: executions %d runs %v", n, seen)
	}
	if j := get(t, q, id); j.Status != jobs.StatusDone {
		t.Fatalf("after retry: %+v", j)
	}

	// MergePayload: requests are merged key by key, so a flag an earlier request set survives a later request that
	// omits it (2026-12-05 review: a full resync coalesced with a later plain "Sync now" lost full=true), pending
	// and running alike
	type flags struct {
		N    int  `json:"n"`
		Full bool `json:"full,omitempty"`
	}
	var fulls []bool
	q.Register("test.merge", func(_ context.Context, j jobs.Job) error {
		var p flags
		_ = j.Decode(&p)
		fulls = append(fulls, p.Full)
		if during != nil {
			d := during
			during = nil
			d(p.N)
		}
		return nil
	})
	merge := func(p flags) uuid.UUID {
		t.Helper()
		id, err := q.Enqueue(ctx, jobs.Job{Kind: "test.merge", UniqueKey: "merge:1", Payload: jobs.MustJSON(p), Coalesce: true, MergePayload: true})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	m1 := merge(flags{N: 1, Full: true})
	if m2 := merge(flags{N: 2}); m2 != m1 {
		t.Fatalf("pending merge not reused: %s %s", m1, m2)
	}
	if j := get(t, q, m1); !strings.Contains(string(j.Payload), `"full": true`) || !strings.Contains(string(j.Payload), `"n": 2`) {
		t.Fatalf("pending merge payload %s", j.Payload)
	}
	env.RunJobs(t)
	merge(flags{N: 3})
	during = func(int) {
		merge(flags{N: 4, Full: true})
		merge(flags{N: 5})
	}
	if n := env.RunJobs(t); n != 2 || fmt.Sprint(fulls) != "[true false true]" {
		t.Fatalf("running merge: executions %d fulls %v", n, fulls)
	}

	// a follow-up asked for later waits for its time
	seen = nil
	enqueue(30, true, time.Time{})
	during = func(int) { enqueue(31, true, env.Clock.Now().Add(time.Minute)) }
	if n := env.RunJobs(t); n != 1 {
		t.Fatalf("executions: %d", n)
	}
	env.Clock.Advance(time.Minute)
	if n := env.RunJobs(t); n != 1 || fmt.Sprint(seen) != "[30 31]" {
		t.Fatalf("delayed follow-up: %d %v", n, seen)
	}

	// a worker that crashed mid-run: the reaped retry carries the request
	seen = nil
	cid := enqueue(40, true, time.Time{})
	if _, err := env.DB.Pool().Exec(ctx, `UPDATE platform.jobs SET status='running', locked_at=$2, locked_by='gone' WHERE id=$1`, cid,
		env.Clock.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	enqueue(41, true, time.Time{})
	if n, err := q.ReapStale(ctx, 15*time.Minute); err != nil || n != 1 {
		t.Fatalf("reap: %d %v", n, err)
	}
	if n := env.RunJobs(t); n != 1 || fmt.Sprint(seen) != "[41]" {
		t.Fatalf("after reap: %d %v", n, seen)
	}
}

// BUG-1041: oldest_due_seconds counts every kind, so a row of a kind no worker runs (never claimed) pins it;
// oldest_due_registered_seconds counts only the kinds this queue's workers run, the rows claim would pick. Rows not yet
// due, running or finished count for neither.
func TestStatsOldestDueOfRegisteredKinds(t *testing.T) {
	ctx := context.Background()
	q, env := setup(t)
	base, err := q.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if base.OldestDueSeconds != 0 || base.OldestDueRegisteredSeconds != 0 {
		t.Fatalf("an empty queue has no due job: %+v", base)
	}
	q.Register("test.registered", func(context.Context, jobs.Job) error { return nil })
	now := env.Clock.Now()
	for _, j := range []jobs.Job{
		{Kind: "test.orphan", RunAt: now.Add(-time.Hour)},                        // a kind renamed or removed since it was queued
		{Kind: "test.registered", RunAt: now.Add(-10 * time.Second)},             // a backlog row a worker will claim
		{Kind: "test.registered", RunAt: now.Add(time.Minute)},                   // not due yet
		{Kind: "test.registered", RunAt: now.Add(-time.Hour), UniqueKey: "done"}, // finished below
	} {
		id, err := q.Enqueue(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if j.UniqueKey == "done" {
			if _, err := env.DB.Pool().Exec(ctx, `UPDATE platform.jobs SET status='done', finished_at=$2 WHERE id=$1`, id, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	st, err := q.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.OldestDueSeconds != 3600 || st.OldestDueRegisteredSeconds != 10 {
		t.Fatalf("oldest due %v s (want 3600, the orphan), of registered kinds %v s (want 10)", st.OldestDueSeconds, st.OldestDueRegisteredSeconds)
	}
	// the backlog drained: only the orphan is due, and the registered lag says so
	if n := env.RunJobs(t); n != 1 {
		t.Fatalf("ran %d jobs, want the due registered one", n)
	}
	if st, err = q.Stats(ctx); err != nil || st.OldestDueSeconds != 3600 || st.OldestDueRegisteredSeconds != 0 {
		t.Fatalf("after the backlog: %+v %v", st, err)
	}
}
