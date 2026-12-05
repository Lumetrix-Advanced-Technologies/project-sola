package app_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// BUG-0657 (2026-12-05): during a rolling deploy an old worker re-saved sales orders with its older structs and
// stripped source.marketplace. Once the next release has migrated the database, an old process is not ready
// (readiness probe "schema") and its worker neither starts nor keeps consuming jobs and events.
func TestOldProcessStepsAsideWhenTheSchemaIsNewer(t *testing.T) {
	ctx := context.Background()
	mods := []module.Module{identity.New(), testmod.New()}
	database := testkit.NewDB(t, mods...)
	cfg := config.Default()
	cfg.Env, cfg.DatabaseURL, cfg.KBDir = config.EnvTest, testkit.URL(database), ""
	a, err := app.New(ctx, cfg, app.Options{Modules: mods, Role: app.RoleWorker, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if rep := a.System.Check(ctx); rep.Components["schema"].Status != "ok" || rep.Status == sysinfo.StatusDown {
		t.Fatalf("readiness of a current binary %+v", rep)
	}
	defer app.SetSchemaGuardInterval(50 * time.Millisecond)()
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- a.RunWorker(wctx) }()
	time.Sleep(150 * time.Millisecond) // the worker runs: relay, jobs, guard

	// the next release migrates the database while this (old) worker runs
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO platform.schema_migrations (module, version, name, checksum, applied_at, duration_ms)
		VALUES ('identity', 99, 'next_release', '', now(), 1)`); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "newer than this binary") || !strings.Contains(err.Error(), "identity 0099_next_release") {
			t.Fatalf("worker stopped with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the old worker kept running after the schema moved ahead")
	}
	if rep := a.System.Check(ctx); rep.Components["schema"].Status == "ok" || rep.Status != sysinfo.StatusDown {
		t.Fatalf("an old process reports ready: %+v", rep)
	}
	// and an old worker does not start at all
	if err := a.RunWorker(ctx); err == nil || !strings.Contains(err.Error(), "refusing to start") {
		t.Fatalf("an old worker started: %v", err)
	}
}
