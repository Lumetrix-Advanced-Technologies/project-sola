package connect_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func opsResync(tid, conn uuid.UUID) module.ActionCall {
	in, _ := json.Marshal(map[string]any{"connection_id": conn, "streams": []string{"orders"}})
	return module.ActionCall{Key: "connect.resync_connection", TenantID: &tid, Input: in, Actor: audit.System("test")}
}

// "Sync now" (and the ops resync) while the same stream's job is running or waiting for a retry is never dropped
// (follow-up, 2026-12-04): a running pull runs exactly once more after it ends, however many times the owner clicked;
// a retrying one runs now; a full resync asked during a run still starts its follow-up from an empty cursor.
func TestResyncWhileRunningQueuesOneFollowUp(t *testing.T) {
	m := connect.New()
	w := newWorldWith(t, m)
	conn := w.connectPlatform("shopify")
	w.settle()

	var runs []connect.RunStart
	var during func()
	connect.SetRunStarted(m, func(_ context.Context, _ uuid.UUID, r connect.RunStart) {
		if r.ConnectionID != conn || r.Kind != "connect.pull_orders" {
			return
		}
		runs = append(runs, r)
		if during != nil {
			d := during
			during = nil
			d()
		}
	})
	syncNow := func(body map[string]any) {
		t.Helper()
		rec := w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", body, 202)
		if q := testkit.JSON[map[string][]string](t, rec)["queued"]; len(q) != 1 || q[0] != "orders" {
			t.Fatalf("queued %v", q)
		}
	}
	ordersRuns := func() int {
		t.Helper()
		n := 0
		for _, r := range testkit.JSON[struct {
			Data []struct {
				Kind    string `json:"kind"`
				Trigger string `json:"trigger"`
			} `json:"data"`
		}](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/runs", nil, 200)).Data {
			if r.Kind == "orders_pull" && r.Trigger == "manual" {
				n++
			}
		}
		return n
	}
	before := ordersRuns()

	// the owner clicks "Sync now" three times while the pull runs (the third one a full resync): one follow-up, full
	syncNow(map[string]any{"streams": []string{"orders"}})
	during = func() {
		syncNow(map[string]any{"streams": []string{"orders"}})
		syncNow(map[string]any{"streams": []string{"orders"}})
		syncNow(map[string]any{"streams": []string{"orders"}, "full": true})
	}
	w.settle()
	if len(runs) != 2 {
		t.Fatalf("pull runs: %d (%+v), want the running pull and exactly one follow-up", len(runs), runs)
	}
	if runs[0].Full || !runs[1].Full || runs[1].Trigger != "manual" {
		t.Fatalf("the follow-up does not carry the latest request: %+v", runs)
	}
	if got := ordersRuns() - before; got != 2 {
		t.Fatalf("recorded manual order runs: %d, want 2", got)
	}

	// a pull waiting for its retry (backoff) runs now when the owner asks, instead of the request being dropped
	runs = nil
	syncNow(map[string]any{"streams": []string{"orders"}})
	if _, err := w.env.DB.Pool().Exec(w.ctx, `UPDATE platform.jobs SET status='failed', attempts=1, run_at=$2
		WHERE unique_key=$1 AND status='pending'`, "connect:orders:"+conn.String(), w.env.Clock.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if len(runs) != 0 {
		t.Fatalf("a retrying job ran before its backoff: %+v", runs)
	}
	syncNow(map[string]any{"streams": []string{"orders"}})
	w.settle()
	if len(runs) != 1 {
		t.Fatalf("Sync now on a retrying pull: %d runs, want 1 now", len(runs))
	}
	var active int
	if err := w.env.DB.Pool().QueryRow(w.ctx, `SELECT count(*) FROM platform.jobs WHERE unique_key=$1 AND status IN ('pending','running','failed')`,
		"connect:orders:"+conn.String()).Scan(&active); err != nil || active != 0 {
		t.Fatalf("left an active orders job: %d %v", active, err)
	}

	// the ops action takes the same path
	runs = nil
	syncNow(map[string]any{"streams": []string{"orders"}})
	during = func() {
		if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, opsResync(w.tid, conn), nil); err != nil {
			t.Fatal(err)
		}
	}
	w.settle()
	if len(runs) != 2 || runs[1].Trigger != "ops" {
		t.Fatalf("ops resync during a run: %+v", runs)
	}
}
