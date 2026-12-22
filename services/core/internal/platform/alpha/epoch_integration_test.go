package alpha_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func ownerOf(t *testing.T, database *db.DB) *db.DB {
	t.Helper()
	owner, err := db.Open(context.Background(), testkit.URL(database), db.Options{Admin: true, MaxConns: 2, AppName: "epoch-test-owner", Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	return owner
}

// ADR-0026 §1 (confirmation test named there): the epoch marker is written once by the first migrate and never moved
// by a second one; a production process in live mode refuses to start on a database that ran the simulators.
func TestLiveModeRefusesSimulatorEpochDatabase(t *testing.T) {
	ctx := context.Background()
	// the live configuration `owletly alpha status` runs with before graduation; the testkit's plain runner writes no marker
	env := testkit.NewWith(t, []module.Module{identity.New()},
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env, c.IntegrationsMode = config.EnvProd, config.ModeLive })})
	database := env.DB
	owner := ownerOf(t, database)

	e, err := alpha.ReadEpoch(ctx, database)
	if err != nil || e != nil {
		t.Fatalf("a freshly migrated test database has a marker: %+v %v", e, err)
	}
	alphaCfg := config.Default()
	alphaCfg.Env, alphaCfg.Alpha, alphaCfg.Version = config.EnvProd, true, "v0.7.3"
	born := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	// the first migrate of the alpha writes the simulator epoch
	e, err = alpha.WriteEpoch(ctx, owner.Pool(), alphaCfg, born)
	if err != nil || e == nil || e.Mode != alpha.EpochSimulator || !e.CreatedAt.Equal(born) || e.Version != "v0.7.3" || e.LiveAt != nil {
		t.Fatalf("first write: %+v %v", e, err)
	}
	// a second migrate (even one that runs live, by mistake) leaves the marker as it is
	liveCfg := config.Default()
	liveCfg.Env, liveCfg.IntegrationsMode, liveCfg.Version = config.EnvProd, config.ModeLive, "v0.8.0"
	e, err = alpha.WriteEpoch(ctx, owner.Pool(), liveCfg, born.Add(24*time.Hour))
	if err != nil || e.Mode != alpha.EpochSimulator || !e.CreatedAt.Equal(born) || e.Version != "v0.7.3" {
		t.Fatalf("second write moved the marker: %+v %v", e, err)
	}
	if got, err := alpha.ReadEpochOwner(ctx, owner.Pool()); err != nil || got.Mode != alpha.EpochSimulator {
		t.Fatalf("owner read: %+v %v", got, err)
	}

	// owletly-core in live mode (every role but the CLI goes through this) refuses the alpha's database
	err = alpha.CheckDatabaseEpoch(ctx, liveCfg, database, testkit.Logger())
	if !errors.Is(err, alpha.ErrEpochMismatch) || !strings.Contains(err.Error(), "refusing to start") ||
		!strings.Contains(err.Error(), "alpha-go-live-checklist.md §10 step 6") {
		t.Fatalf("live on a simulator epoch: %v", err)
	}
	// the alpha itself, and dev and test, run on
	if err := alpha.CheckDatabaseEpoch(ctx, alphaCfg, database, testkit.Logger()); err != nil {
		t.Fatalf("the alpha on its own epoch: %v", err)
	}
	devLive := config.Default()
	devLive.IntegrationsMode = config.ModeLive
	if err := alpha.CheckDatabaseEpoch(ctx, devLive, database, testkit.Logger()); err != nil {
		t.Fatalf("dev in live mode on a simulator epoch: %v", err)
	}
	// `owletly alpha status` with the live configuration reports the epoch and passes db.epoch (graduation flips it)
	rep, err := alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{IncludeUnflagged: true})
	if err != nil || rep.Epoch == nil || rep.Epoch.Mode != alpha.EpochSimulator {
		t.Fatalf("status: %v %+v", err, rep.Epoch)
	}
	if g := gate(rep.Gates, "db.epoch"); g == nil || !g.OK || !strings.Contains(g.Detail, "simulator epoch") {
		t.Fatalf("db.epoch gate: %+v", g)
	}
}

// ADR-0026 §1: a live database (born live by the fresh data plane's first migrate) refuses the simulators in prod,
// while dev and test may run the simulators on it; a database without a marker blocks the db.epoch gate.
func TestSimulatorModeRefusesLiveEpochInProd(t *testing.T) {
	ctx := context.Background()
	env := testkit.NewWith(t, []module.Module{identity.New()},
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env, c.IntegrationsMode = config.EnvProd, config.ModeLive })})
	database := env.DB
	owner := ownerOf(t, database)

	// no marker: the gate blocks and names the fix, the start-up check only warns
	rep, err := alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{IncludeUnflagged: true})
	if !errors.Is(err, alpha.ErrBlocked) || rep.Epoch != nil || !strings.Contains(err.Error(), "db.epoch") || !strings.Contains(err.Error(), "owletly migrate up") {
		t.Fatalf("status without a marker: %v %+v", err, rep.Epoch)
	}
	if err := alpha.CheckDatabaseEpoch(ctx, env.Deps.Config, database, testkit.Logger()); err != nil {
		t.Fatalf("start without a marker: %v", err)
	}

	liveCfg := config.Default()
	liveCfg.Env, liveCfg.IntegrationsMode, liveCfg.Version = config.EnvProd, config.ModeLive, "v0.8.0"
	born := time.Date(2027, 5, 20, 6, 0, 0, 0, time.UTC)
	if e, err := alpha.WriteEpoch(ctx, owner.Pool(), liveCfg, born); err != nil || e.Mode != alpha.EpochLive || e.LiveAt != nil {
		t.Fatalf("born live: %+v %v", e, err)
	}
	alphaCfg := config.Default()
	alphaCfg.Env, alphaCfg.Alpha = config.EnvProd, true
	err = alpha.CheckDatabaseEpoch(ctx, alphaCfg, database, testkit.Logger())
	if !errors.Is(err, alpha.ErrEpochMismatch) || !strings.Contains(err.Error(), "refusing OWLETLY_INTEGRATIONS_MODE=simulator on a live database") {
		t.Fatalf("the simulators on a live epoch in prod: %v", err)
	}
	if err := alpha.CheckDatabaseEpoch(ctx, liveCfg, database, testkit.Logger()); err != nil {
		t.Fatalf("live on live: %v", err)
	}
	if err := alpha.CheckDatabaseEpoch(ctx, config.Default(), database, testkit.Logger()); err != nil {
		t.Fatalf("dev simulator on a live epoch: %v", err)
	}
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{IncludeUnflagged: true})
	if err != nil || rep.Epoch == nil || rep.Epoch.Mode != alpha.EpochLive {
		t.Fatalf("status on the live epoch: %v %+v", err, rep.Epoch)
	}
	if g := gate(rep.Gates, "db.epoch"); g == nil || !g.OK || !strings.Contains(g.Detail, "live epoch, created 2027-05-20T06:00:00Z by v0.8.0") {
		t.Fatalf("db.epoch gate: %+v", g)
	}
}

func gate(gates []module.LiveGate, key string) *module.LiveGate {
	for i := range gates {
		if gates[i].Key == key {
			return &gates[i]
		}
	}
	return nil
}
