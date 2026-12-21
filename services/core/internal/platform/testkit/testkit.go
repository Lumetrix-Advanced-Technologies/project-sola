// Package testkit makes module integration tests short:
//
//	func TestPostJournal(t *testing.T) {
//	    env := testkit.New(t, books.New())          // throw-away DB + migrations + Deps + Init + router + tenant
//	    rec := env.Do(t, "POST", "/v1/books/journals", env.Token(t, "accountant"), body)
//	    testkit.Status(t, rec, 201)
//	    env.Drain(t)                                 // deliver outbox events synchronously
//	    env.RunJobs(t)                               // run due jobs synchronously
//	}
//
// Building blocks (use them directly for finer control):
//
//   - NewDB(t, mods...): skips the test when OWLETLY_TEST_DATABASE_URL is unset;
//     otherwise creates database owletly_t_<random> (from template1, which has
//     the extensions), applies platform + the given modules' migrations as the
//     owner, and returns a runtime *db.DB whose connections run
//     SET ROLE owletly_app (RLS enforced). The database is dropped on cleanup
//     (set OWLETLY_TEST_KEEP_DB=1 to keep it for debugging).
//   - NewDeps(t, database, opts...): a full *module.Deps — in-process event
//     bus, job queue, settings/flags from the modules' manifests, memory
//     cache, a Fixed clock (2026-11-18 10:00 Asia/Dhaka), simulator
//     integrations, test config. Modules are NOT initialised (see InitModules).
//   - InitModules(t, deps): Init in dependency order + event subscriptions.
//   - NewTenant(t, database): a fresh active tenant with every module enabled.
//   - DrainOutbox(t, deps) / RunJobs(t, deps): synchronous delivery/execution.
//     Failed handlers are retried with backoff: advance the clock
//     (Clock(deps).Advance(time.Minute)) and drain again.
//
// Dependencies you did not pass to NewDB are not registered (DependsOn edges
// to them are ignored); fake their ports with ports.Provide / ports.Replace.
package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// Env vars.
const (
	EnvDatabaseURL = "OWLETLY_TEST_DATABASE_URL" // admin (owner/superuser) URL, e.g. postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable
	EnvKeepDB      = "OWLETLY_TEST_KEEP_DB"      // "1" keeps the throw-away database
	EnvVerbose     = "OWLETLY_TEST_VERBOSE"      // "1" logs platform output (default: silent)
)

// Epoch is the default Fixed clock time: 2026-11-18 10:00 Asia/Dhaka.
var Epoch = time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)

// registries remembers which modules NewDB migrated for a *db.DB, so NewDeps
// and NewTenant can default to them.
var registries sync.Map // *db.DB -> *module.Registry

// urls remembers each test database's owner URL.
var urls sync.Map // *db.DB -> string

// URL returns the OWNER connection URL of a database created by NewDB
// (superuser in dev: bypasses RLS). For migration tests and debugging only.
func URL(database *db.DB) string {
	v, _ := urls.Load(database)
	s, _ := v.(string)
	return s
}

// Logger returns a silent logger (or a text logger to stderr when OWLETLY_TEST_VERBOSE=1).
func Logger() *slog.Logger {
	if os.Getenv(EnvVerbose) == "1" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Registry builds a registry of mods that tolerates missing dependencies.
func Registry(t testing.TB, mods ...module.Module) *module.Registry {
	t.Helper()
	reg, err := module.NewRegistryWith(module.Options{IgnoreMissingDeps: true}, mods...)
	if err != nil {
		t.Fatalf("testkit: registry: %v", err)
	}
	return reg
}

func randomSuffix() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// AdminURL returns OWLETLY_TEST_DATABASE_URL or skips the test.
func AdminURL(t testing.TB) string {
	t.Helper()
	u := strings.TrimSpace(os.Getenv(EnvDatabaseURL))
	if u == "" {
		t.Skip("testkit: " + EnvDatabaseURL + " not set; skipping integration test")
	}
	return u
}

// NewDB creates an isolated, migrated database (see package doc).
func NewDB(t testing.TB, mods ...module.Module) *db.DB {
	t.Helper()
	admin := AdminURL(t)
	reg := Registry(t, mods...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	name := "owletly_t_" + randomSuffix()
	if err := adminExec(ctx, admin, `CREATE DATABASE `+pgx.Identifier{name}.Sanitize()+` TEMPLATE template1`); err != nil {
		t.Fatalf("testkit: create database: %v", err)
	}
	keep := os.Getenv(EnvKeepDB) == "1"
	t.Cleanup(func() {
		if keep {
			t.Logf("testkit: kept database %s", name)
			return
		}
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		if err := adminExec(cctx, admin, `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()+` WITH (FORCE)`); err != nil {
			t.Logf("testkit: drop database %s: %v", name, err)
		}
	})
	dbURL, err := withDatabase(admin, name)
	if err != nil {
		t.Fatalf("testkit: %v", err)
	}
	log := Logger()
	owner, err := db.Open(ctx, dbURL, db.Options{Admin: true, MaxConns: 2, AppName: "testkit-migrate", Log: log})
	if err != nil {
		t.Fatalf("testkit: open owner pool: %v", err)
	}
	_, err = migrate.New(owner.Pool(), log).Up(ctx, migrate.Sources(reg.Modules()))
	owner.Close()
	if err != nil {
		t.Fatalf("testkit: migrate: %v", err)
	}
	database, err := db.Open(ctx, dbURL, db.Options{MaxConns: 8, AppName: "testkit", Log: log})
	if err != nil {
		t.Fatalf("testkit: open runtime pool: %v", err)
	}
	// Registered after the DROP cleanup, so it runs first (LIFO).
	t.Cleanup(func() {
		registries.Delete(database)
		urls.Delete(database)
		database.Close()
	})
	registries.Store(database, reg)
	urls.Store(database, dbURL)
	return database
}

// withDatabase swaps the database name in a postgres URL.
func withDatabase(admin, name string) (string, error) {
	u, err := url.Parse(admin)
	if err != nil {
		return "", errors.New("OWLETLY_TEST_DATABASE_URL is not a URL")
	}
	u.Path = "/" + name
	return u.String(), nil
}

func adminExec(ctx context.Context, admin, sql string) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		var conn *pgx.Conn
		conn, err = pgx.Connect(ctx, admin)
		if err != nil {
			return err
		}
		_, err = conn.Exec(ctx, sql)
		_ = conn.Close(ctx)
		var pg *pgconn.PgError
		// 55006 object_in_use: template1 briefly busy when packages create DBs in parallel.
		if err == nil || !errors.As(err, &pg) || pg.Code != "55006" {
			return err
		}
		time.Sleep(time.Duration(200*(attempt+1)) * time.Millisecond)
	}
	return err
}

// --- Deps --------------------------------------------------------------------------

type options struct {
	reg     *module.Registry
	clk     *clock.Fixed
	cfg     func(*config.Config)
	cache   cache.Cache
	modules []module.Module
	mode    string // integrations hub mode ("" = simulator)
}

// Option customises NewDeps / New.
type Option func(*options)

// WithClock uses c instead of a Fixed clock at Epoch.
func WithClock(c *clock.Fixed) Option { return func(o *options) { o.clk = c } }

// WithConfig mutates the test config (e.g. SeedPassword, CORSOrigins).
func WithConfig(fn func(*config.Config)) Option { return func(o *options) { o.cfg = fn } }

// WithIntegrationsMode builds the integrations hub in mode (config.ModeSimulator by default; config.ModeLive for
// tests of live-only refusals such as the TEST tools answering 404, D-851). The config's IntegrationsMode follows.
func WithIntegrationsMode(mode string) Option { return func(o *options) { o.mode = mode } }

// WithCache replaces the memory cache.
func WithCache(c cache.Cache) Option { return func(o *options) { o.cache = c } }

// WithModules overrides the module set (default: the modules given to NewDB).
func WithModules(mods ...module.Module) Option { return func(o *options) { o.modules = mods } }

// Config returns the configuration used by NewDeps.
func Config() config.Config {
	c := config.Default()
	c.Env = config.EnvTest
	c.DatabaseURL = "postgres://testkit"
	c.LogFormat = "text"
	return c
}

// NewDeps builds a full *module.Deps for database (see package doc).
func NewDeps(t testing.TB, database *db.DB, opts ...Option) *module.Deps {
	t.Helper()
	o := options{}
	for _, fn := range opts {
		fn(&o)
	}
	if o.modules != nil {
		o.reg = Registry(t, o.modules...)
	} else if r, ok := registries.Load(database); ok {
		o.reg = r.(*module.Registry)
	} else {
		o.reg = Registry(t)
	}
	if o.clk == nil {
		o.clk = clock.NewFixed(Epoch)
	}
	cfg := Config()
	if o.cfg != nil {
		o.cfg(&cfg)
	}
	log := Logger()
	mode := config.ModeSimulator
	if o.mode != "" {
		mode, cfg.IntegrationsMode = o.mode, o.mode
	}
	hub := integrations.NewHub(integrations.Options{Mode: mode, WebhookSecret: cfg.LinkSecret, Clock: o.clk, Log: log})
	d, err := app.BuildDeps(app.DepsOptions{
		Config: cfg, DB: database, Registry: o.reg, Clock: o.clk, Log: log, Cache: o.cache, Hub: hub,
		SettingsTTL: time.Millisecond, FlagsTTL: time.Millisecond, TenancyTTL: time.Millisecond, StoreClock: clock.Real{},
		Relay: events.RelayOptions{BackoffBase: time.Second, BackoffMax: time.Minute},
	})
	if err != nil {
		t.Fatalf("testkit: deps: %v", err)
	}
	d.Jobs.SetBackoff(time.Second, time.Minute)
	return d
}

// Clock returns the Fixed clock of deps built by NewDeps.
func Clock(d *module.Deps) *clock.Fixed {
	c, ok := d.Clock.(*clock.Fixed)
	if !ok {
		panic("testkit: deps clock is not *clock.Fixed")
	}
	return c
}

// InitModules runs Init for every registered module (dependency order) and
// registers their event subscriptions.
func InitModules(t testing.TB, d *module.Deps) {
	t.Helper()
	if err := app.InitModules(context.Background(), d); err != nil {
		t.Fatalf("testkit: init modules: %v", err)
	}
}

// NewTenant creates an active tenant with every module of database's
// registry enabled and returns its id.
func NewTenant(t testing.TB, database *db.DB) uuid.UUID {
	t.Helper()
	var mods []string
	if r, ok := registries.Load(database); ok {
		mods = r.(*module.Registry).IDs()
	}
	st := tenancy.NewStore(database, clock.Real{}, mods, time.Millisecond)
	suffix := randomSuffix()
	tn, err := st.CreateTenant(context.Background(), tenancy.NewTenant{Slug: "t-" + suffix, Name: "Test Tenant " + suffix})
	if err != nil {
		t.Fatalf("testkit: new tenant: %v", err)
	}
	return tn.ID
}

// DrainOutbox delivers every due outbox event to the registered subscriptions
// (in-process) and returns how many rows were processed.
func DrainOutbox(t testing.TB, d *module.Deps) int {
	t.Helper()
	n, err := d.Platform.Relay.Drain(context.Background())
	if err != nil {
		t.Fatalf("testkit: drain outbox: %v", err)
	}
	return n
}

// RunJobs runs every due job (registered kinds) synchronously and returns how
// many executions happened.
func RunJobs(t testing.TB, d *module.Deps, kinds ...string) int {
	t.Helper()
	n, err := d.Jobs.RunDue(context.Background(), kinds...)
	if err != nil {
		t.Fatalf("testkit: run jobs: %v", err)
	}
	return n
}
