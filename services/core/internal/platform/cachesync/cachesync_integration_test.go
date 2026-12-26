package cachesync_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/patihash/owletly/core/internal/platform/cachesync"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// process is one owletly-core process's caches (an hour's TTL: only an announcement can refresh them in this test).
type process struct {
	st *settings.Store
	fl *flags.Store
	tn *tenancy.Store
}

func newProcess(t *testing.T, database *db.DB, url string, wire bool) process {
	t.Helper()
	p := process{st: settings.NewStore(database, clock.Real{}, time.Hour), fl: flags.NewStore(database, clock.Real{}, nil, time.Hour),
		tn: tenancy.NewStore(database, clock.Real{}, []string{"probe"}, time.Hour)}
	must.NoErr(t, p.st.Register("probe", map[string]any{"type": "object"}, map[string]any{"policy": "auto"}))
	p.fl.Register(flags.Def{Key: "probe.beta", Module: "probe", Default: false})
	if !wire {
		return p
	}
	nc, err := nats.Connect(url)
	must.NoErr(t, err)
	t.Cleanup(nc.Close)
	stop, err := cachesync.Wire(nc, cachesync.Stores{Settings: p.st, Flags: p.fl, Tenancy: p.tn}, nil)
	must.NoErr(t, err)
	t.Cleanup(stop)
	must.NoErr(t, nc.Flush())
	return p
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("the other process still serves the old %s", what)
}

// The API writes, the worker reads: an owner's settings change, an operator's flag and kill switch reach the worker's
// caches at once (production runs api and worker apart; rehearsal of 2026-12-07).
func TestAnotherProcessSeesWritesAtOnce(t *testing.T) {
	url := os.Getenv("OWLETLY_TEST_NATS_URL")
	if url == "" {
		t.Skip("OWLETLY_TEST_NATS_URL not set")
	}
	ctx := context.Background()
	database := testkit.NewDB(t)
	api, worker := newProcess(t, database, url, true), newProcess(t, database, url, true)
	tenant := uuid.New()

	// the worker has read (and cached) everything once
	if v, _ := worker.st.Effective(ctx, tenant, "probe"); v["policy"] != "auto" {
		t.Fatalf("default policy %v", v)
	}
	if worker.fl.Enabled(ctx, tenant, "probe.beta") {
		t.Fatal("flag on by default")
	}
	if killed, _ := worker.tn.IsKilled(ctx, tenant, "probe"); killed {
		t.Fatal("killed by default")
	}

	_, err := api.st.Set(ctx, nil, "probe", map[string]any{"policy": "voice"}, "test")
	must.NoErr(t, err)
	eventually(t, "settings", func() bool { v, _ := worker.st.Effective(ctx, tenant, "probe"); return v["policy"] == "voice" })

	must.NoErr(t, api.fl.Set(ctx, nil, "probe.beta", true, "test"))
	eventually(t, "flag", func() bool { return worker.fl.Enabled(ctx, tenant, "probe.beta") })

	_, err = api.tn.Kill(ctx, "probe", nil, "test", "test")
	must.NoErr(t, err)
	eventually(t, "kill switch", func() bool { k, _ := worker.tn.IsKilled(ctx, tenant, "probe"); return k })

	// a process that is not wired keeps its cache for the TTL (what every process did before 2026-12-07)
	lone := newProcess(t, database, url, false)
	if v, _ := lone.st.Effective(ctx, tenant, "probe"); v["policy"] != "voice" {
		t.Fatalf("lone read %v", v)
	}
	_, err = api.st.Set(ctx, nil, "probe", map[string]any{"policy": "advance"}, "test")
	must.NoErr(t, err)
	eventually(t, "settings (wired worker)", func() bool { v, _ := worker.st.Effective(ctx, tenant, "probe"); return v["policy"] == "advance" })
	if v, _ := lone.st.Effective(ctx, tenant, "probe"); v["policy"] != "voice" {
		t.Fatalf("an unwired process refreshed without an announcement: %v", v)
	}
}
