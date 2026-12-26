package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// BUG-0905: before the first scenario the suite waits until owletly-core's job queue has caught up, and never fails
// the run on it. Hermetic (a stub of GET /ops/v1/jobs/stats and a fake clock): these run under a plain go test, with
// no stack and no OWLETLY_E2E_BASE_URL.

// fakeQueue serves GET /ops/v1/jobs/stats; lag gives oldest_due_seconds for the n-th poll (from 1) at the fake time.
type fakeQueue struct {
	mu     sync.Mutex
	start  time.Time
	clock  time.Time
	polls  int
	status int
	orphan bool // a pending row of a kind no worker runs
	lag    func(poll int, elapsed time.Duration) float64
	// regLag gives oldest_due_registered_seconds (BUG-1041); nil: a binary from before 2026-12-18 that has no such field
	regLag func(poll int, elapsed time.Duration) float64
	// pending gives the pending rows of the registered kind (nil: 3)
	pending func(poll int) int
	badAuth int // requests without the operator's bearer token, or not to the stats route
}

func (q *fakeQueue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.Method != http.MethodGet || r.URL.Path != "/ops/v1/jobs/stats" || r.Header.Get("Authorization") != "Bearer ops-token" {
		q.badAuth++
		http.Error(w, `{"code":"unexpected"}`, http.StatusTeapot)
		return
	}
	q.polls++
	if q.status != http.StatusOK {
		http.Error(w, `{"code":"forbidden"}`, q.status)
		return
	}
	lag := q.lag(q.polls, q.clock.Sub(q.start))
	reg := 3
	if q.pending != nil {
		reg = q.pending(q.polls)
	}
	kinds := fmt.Sprintf(`{"kind":"connect.pull_catalog","pending":%d,"running":0,"failed":0,"dead":0,"done":10}`, reg)
	pending := reg
	if q.orphan {
		kinds += `,{"kind":"connect.pull_catalog_v0","pending":1,"running":0,"failed":0,"dead":0,"done":0}`
		pending++
	}
	regField := ""
	if q.regLag != nil {
		regField = fmt.Sprintf(`"oldest_due_registered_seconds":%g,`, q.regLag(q.polls, q.clock.Sub(q.start)))
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"by_status":{"pending":%d,"done":10},"by_kind":[%s],"oldest_due_seconds":%g,%s`+
		`"registered_kinds":[{"kind":"connect.pull_catalog","timeout":60000000000,"max_attempts":5}]}`, pending, kinds, lag, regField)
}

func (q *fakeQueue) now() time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.clock
}

func (q *fakeQueue) sleep(d time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.clock = q.clock.Add(d)
}

func TestSettleJobsWaitsForTheBacklog(t *testing.T) {
	constant := func(lag float64) func(int, time.Duration) float64 {
		return func(int, time.Duration) float64 { return lag }
	}
	// the oldest due job is never claimed: its lag grows with the clock
	stuck := func(_ int, elapsed time.Duration) float64 { return 300 + elapsed.Seconds() }
	draining := func(p int, _ time.Duration) float64 { return []float64{300, 40, 0}[min(p, 3)-1] }
	cases := []struct {
		name      string
		status    int
		orphan    bool
		lag       func(int, time.Duration) float64
		regLag    func(int, time.Duration) float64
		pending   func(int) int
		bound     time.Duration
		wantOK    bool
		wantPolls int
		wantNote  string // "" = no line at all
	}{
		{name: "drains", status: 200, lag: draining,
			bound: 120 * time.Second, wantOK: true, wantPolls: 3, wantNote: "waited 2s for owletly-core's job backlog to drain"},
		{name: "caught_up_at_once", status: 200, lag: constant(settleLag), bound: 120 * time.Second, wantOK: true, wantPolls: 1},
		{name: "gives_up_at_the_bound", status: 200, lag: constant(300), bound: 10 * time.Second, wantPolls: 11,
			wantNote: "did not drain within 10s (the oldest due job waiting 300 s, 3 jobs pending in all)"},
		{name: "busy_workers_are_waited_for", status: 200, lag: stuck, bound: 30 * time.Second, wantPolls: 31,
			wantNote: "did not drain within 30s"},
		{name: "rows_no_worker_runs_are_not_waited_for", status: 200, orphan: true, lag: stuck, bound: 120 * time.Second,
			wantPolls: 16, wantNote: "has not moved for 15s and no worker runs connect.pull_catalog_v0 (1)"},
		{name: "a_moving_queue_with_orphans_is_waited_for", status: 200, orphan: true, lag: constant(300), bound: 30 * time.Second,
			wantPolls: 31, wantNote: "did not drain within 30s"},
		{name: "look_once_with_a_zero_bound", status: 200, lag: constant(300), bound: 0, wantPolls: 1, wantNote: "did not drain within 0s"},
		// BUG-1041: the stats' lag of the registered kinds leaves the orphan out. An orphan older than the backlog pins
		// oldest_due_seconds, and the registered backlog is still waited for while it drains
		{name: "an_orphan_older_than_a_draining_backlog_is_waited_for", status: 200, orphan: true, lag: stuck, regLag: draining,
			bound: 120 * time.Second, wantOK: true, wantPolls: 3, wantNote: "waited 2s for owletly-core's job backlog to drain"},
		{name: "an_orphan_older_than_a_slow_backlog_is_waited_for_to_the_bound", status: 200, orphan: true, lag: stuck,
			regLag: constant(300), bound: 30 * time.Second, wantPolls: 31,
			wantNote: "did not drain within 30s (the oldest due job waiting 300 s, 4 jobs pending in all): asynchronous waits may time " +
				"out (OWLETLY_E2E_SETTLE_SECONDS); no worker runs connect.pull_catalog_v0 (1)"},
		{name: "only_an_orphan_due_is_caught_up", status: 200, orphan: true, lag: stuck, regLag: constant(0),
			bound: 120 * time.Second, wantOK: true, wantPolls: 1},
		{name: "a_stuck_registered_job_is_waited_for_without_orphans", status: 200, lag: stuck, regLag: stuck,
			bound: 20 * time.Second, wantPolls: 21, wantNote: "did not drain within 20s (the oldest due job waiting 320 s"},
		// a binary without the field: a batch sharing one run_at drains with oldest_due_seconds pinned by the orphan, and
		// the falling pending count keeps the wait going; once it stops falling the wait gives up after 15 s
		{name: "an_old_binary_waits_while_the_pending_count_falls", status: 200, orphan: true, lag: stuck,
			pending: func(p int) int { return max(20-p, 0) }, bound: 120 * time.Second, wantPolls: 35,
			wantNote: "the queue has not moved for 15s and no worker runs connect.pull_catalog_v0 (1)"},
		{name: "forbidden", status: 403, lag: constant(0), bound: 120 * time.Second, wantPolls: 1, wantNote: "answered 403"},
		{name: "no_such_route", status: 404, lag: constant(0), bound: 120 * time.Second, wantPolls: 1, wantNote: "answered 404"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
			q := &fakeQueue{start: start, clock: start, status: tc.status, orphan: tc.orphan, lag: tc.lag, regLag: tc.regLag,
				pending: tc.pending}
			srv := httptest.NewServer(q)
			defer srv.Close()
			e := &Env{Cfg: Config{BaseURL: srv.URL}, RunID: "unit"}
			e.Ops = &Client{env: e, Name: "ops", Token: "ops-token"}

			ok, note := waitSettled(e.jobStats, q.now, q.sleep, tc.bound, settleLag)
			q.mu.Lock()
			polls, bad := q.polls, q.badAuth
			q.mu.Unlock()
			if bad != 0 {
				t.Fatalf("%d requests were not the operator's GET /ops/v1/jobs/stats", bad)
			}
			if ok != tc.wantOK || polls != tc.wantPolls {
				t.Fatalf("waitSettled = %v after %d polls, want %v after %d (note %q)", ok, polls, tc.wantOK, tc.wantPolls, note)
			}
			if tc.wantNote == "" && note != "" || !strings.Contains(note, tc.wantNote) {
				t.Fatalf("note %q, want it to say %q", note, tc.wantNote)
			}
		})
	}
}

func TestSettleJobsTransportErrorDoesNotFailTheRun(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens any more
	e := &Env{Cfg: Config{BaseURL: url}, RunID: "unit"}
	e.Ops = &Client{env: e, Name: "ops", Token: "ops-token"}
	ok, note := waitSettled(e.jobStats, time.Now, func(time.Duration) { t.Fatal("slept after a transport error") }, time.Minute, settleLag)
	if ok || !strings.Contains(note, "the job backlog is not checked") {
		t.Fatalf("waitSettled = %v, %q; want false and a line saying the backlog was not checked", ok, note)
	}
}

// The environment every scenario starts from is only handed out once the backlog has drained: newEnv polls the
// stats after the stack check and before the merchants sign in (a stub stack; one real one-second wait).
func TestNewEnvWaitsForTheJobBacklog(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	stats := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /readyz":
			fmt.Fprint(w, `{"status":"ok"}`)
		case "POST /public/v1/identity/auth/login":
			var in struct{ Email string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			calls = append(calls, "login "+in.Email)
			fmt.Fprintf(w, `{"access_token":"tok-%s","tenant":{"id":"tenant-1"}}`, in.Email)
		case "GET /ops/v1/system":
			calls = append(calls, "system")
			fmt.Fprint(w, `{"integrations_mode":"simulator","env":"dev"}`)
		case "GET /ops/v1/jobs/stats":
			stats++
			calls = append(calls, "stats")
			lag := 0
			if stats == 1 {
				lag = 467 // the backlog after a long downtime
			}
			fmt.Fprintf(w, `{"by_status":{"pending":%d},"by_kind":[],"oldest_due_seconds":%d,"registered_kinds":[]}`, lag, lag)
		case "GET /v1/stock/warehouses":
			calls = append(calls, "warehouses")
			fmt.Fprint(w, `{"data":[{"id":"wh-1","is_default":true}]}`)
		default:
			http.Error(w, `{"code":"not_found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	// BUG-1042: the stub's wait is this test's, not the stack's: its "e2e: …" line goes to the test, never to stderr,
	// where make e2e (-run '.') printed it into every live run as if the real backlog had been waited for
	var notes bytes.Buffer
	e, err := newEnv(Config{BaseURL: srv.URL, OpsEmail: "ops@e2e.test", OwnerEmail: "owner@e2e.test",
		AccountantEmail: "accounts@e2e.test", Timeout: time.Second, Settle: time.Minute, Notes: &notes})
	must.NoErr(t, err)
	mu.Lock()
	defer mu.Unlock()
	want := "login ops@e2e.test, system, stats, stats, login owner@e2e.test, login accounts@e2e.test, warehouses"
	if got := strings.Join(calls, ", "); got != want {
		t.Fatalf("newEnv called\n  %s\nwant\n  %s", got, want)
	}
	if e.Warehouse != "wh-1" || e.TenantID != "tenant-1" {
		t.Fatalf("newEnv: warehouse %q, tenant %q", e.Warehouse, e.TenantID)
	}
	if !regexp.MustCompile(`^e2e: waited \d+s for owletly-core's job backlog to drain\n$`).Match(notes.Bytes()) {
		t.Fatalf("newEnv wrote %q, want the one line saying how long it waited for the backlog", notes.String())
	}
}

// BUG-1042: a live run (loadConfig sets no Notes) prints the harness's lines to stderr.
func TestNotesGoToStderrByDefault(t *testing.T) {
	var buf bytes.Buffer
	if c, _ := loadConfig(); c.Notes != nil || c.notes() != os.Stderr {
		t.Fatalf("a live run's notes go to %v, want os.Stderr", c.notes())
	}
	if (Config{Notes: &buf}).notes() != &buf {
		t.Fatal("Config.Notes is not used")
	}
}

func TestSettledAndOrphanKinds(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"oldest_due_seconds":0}`, true},
		{`{"oldest_due_seconds":5}`, true},
		{`{"oldest_due_seconds":5.01}`, false},
		{`{"oldest_due_seconds":467}`, false},
		{`{}`, true}, // an empty queue has no oldest due job
		// BUG-1041: the lag of the kinds the workers run, when the stats carry it with those kinds
		{`{"oldest_due_seconds":3600,"oldest_due_registered_seconds":2,"registered_kinds":[{"kind":"a"}]}`, true},
		{`{"oldest_due_seconds":3600,"oldest_due_registered_seconds":0,"registered_kinds":[{"kind":"a"}]}`, true},
		{`{"oldest_due_seconds":0,"oldest_due_registered_seconds":467,"registered_kinds":[{"kind":"a"}]}`, false},
		// no registered kinds to go by (0 says nothing): every kind
		{`{"oldest_due_seconds":3600,"oldest_due_registered_seconds":0,"registered_kinds":[]}`, false},
	} {
		if got := settled(parseJ([]byte(tc.body)), settleLag); got != tc.want {
			t.Errorf("settled(%s) = %v, want %v", tc.body, got, tc.want)
		}
	}
	stats := parseJ([]byte(`{"by_kind":[{"kind":"a","pending":2},{"kind":"gone","pending":0,"failed":1},{"kind":"old","done":4}],` +
		`"registered_kinds":[{"kind":"a"}]}`))
	if got := strings.Join(orphanKinds(stats), "; "); got != "gone (1)" {
		t.Errorf("orphanKinds = %q, want %q (done rows are not due)", got, "gone (1)")
	}
	if got := orphanKinds(parseJ([]byte(`{"by_kind":[{"kind":"a","pending":2}],"registered_kinds":[]}`))); got != nil {
		t.Errorf("orphanKinds without registered kinds = %v, want none (nothing to compare with)", got)
	}
}

func TestSettleSecondsSetting(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want time.Duration
	}{{"", 120 * time.Second}, {"45", 45 * time.Second}, {"0", 0}, {"-3", 120 * time.Second}, {"soon", 120 * time.Second}} {
		t.Setenv("OWLETLY_E2E_SETTLE_SECONDS", tc.env)
		if c, _ := loadConfig(); c.Settle != tc.want {
			t.Errorf("OWLETLY_E2E_SETTLE_SECONDS=%q: Settle = %s, want %s", tc.env, c.Settle, tc.want)
		}
	}
}
