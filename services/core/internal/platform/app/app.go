package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/nats-io/nats.go"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// Process roles (cmd/owletly-core --role).
const (
	RoleAll    = "all"    // api + worker
	RoleAPI    = "api"    // HTTP only
	RoleWorker = "worker" // outbox relay + job workers + event consumers + module Starters
	RoleCLI    = "cli"    // cmd/owletly (no background loops)
)

// ValidRole reports whether r is all|api|worker.
func ValidRole(r string) bool { return r == RoleAll || r == RoleAPI || r == RoleWorker }

// Options configure New.
type Options struct {
	Modules []module.Module
	Role    string       // default RoleAll
	Log     *slog.Logger // default NewLogger(cfg)
	Clock   clock.Clock  // default clock.Real
}

// App is a wired owletly-core process.
type App struct {
	Config   config.Config
	Role     string
	Log      *slog.Logger
	Clock    clock.Clock
	DB       *db.DB
	Registry *module.Registry
	Deps     *module.Deps
	Metrics  *telemetry.Metrics
	System   *sysinfo.Checker
	Cache    cache.Cache
	NATS     *nats.Conn

	handler http.Handler
	closers []func()
	inited  bool
}

// New connects to Postgres (runtime pool, SET ROLE owletly_app), NATS and Redis
// (when configured; otherwise in-process bus and memory cache), and builds
// module.Deps. Call Init next.
func New(ctx context.Context, cfg config.Config, opts Options) (*App, error) {
	if opts.Role == "" {
		opts.Role = RoleAll
	}
	if opts.Log == nil {
		opts.Log = NewLogger(cfg)
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real{}
	}
	reg, err := module.NewRegistry(opts.Modules...)
	if err != nil {
		return nil, err
	}
	a := &App{Config: cfg, Role: opts.Role, Log: opts.Log, Clock: opts.Clock, Registry: reg}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()

	maxConns := int32(10)
	if opts.Role == RoleCLI {
		maxConns = 4
	}
	a.DB, err = db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: maxConns, AppName: "owletly-core:" + opts.Role, Log: a.Log})
	if err != nil {
		return nil, err
	}
	a.closers = append(a.closers, a.DB.Close)

	if cfg.NATSURL != "" && opts.Role != RoleCLI {
		nc, err := nats.Connect(cfg.NATSURL, nats.Name("owletly-core:"+opts.Role), nats.MaxReconnects(-1),
			nats.ReconnectWait(2*time.Second), nats.Timeout(5*time.Second))
		if err != nil {
			return nil, fmt.Errorf("nats: %w", err)
		}
		a.NATS = nc
		a.closers = append(a.closers, func() { _ = nc.Drain() })
	}

	if cfg.RedisURL != "" {
		rc, err := cache.NewRedis(ctx, cfg.RedisURL)
		if err != nil {
			return nil, fmt.Errorf("redis: %w", err)
		}
		a.Cache = rc
		a.closers = append(a.closers, func() { _ = rc.Close() })
	} else {
		a.Cache = cache.NewMemory(a.Clock)
	}

	a.Metrics = telemetry.New()
	a.System = sysinfo.New(sysinfo.Info{Version: cfg.Version, Env: cfg.Env, Role: opts.Role})
	a.Deps, err = BuildDeps(DepsOptions{Config: cfg, DB: a.DB, Registry: reg, Clock: a.Clock, Log: a.Log,
		Cache: a.Cache, NATS: a.NATS, Metrics: a.Metrics, System: a.System})
	if err != nil {
		return nil, err
	}
	a.addProbes()
	ok = true
	return a, nil
}

func (a *App) addProbes() {
	a.System.Add(sysinfo.Probe{Name: "postgres", Critical: true, Check: a.DB.Ping})
	natsProbe := sysinfo.Probe{Name: "nats", Critical: true}
	if a.NATS != nil {
		nc := a.NATS
		natsProbe.Check = func(context.Context) error {
			if s := nc.Status(); s != nats.CONNECTED {
				return fmt.Errorf("nats status %s", s)
			}
			return nil
		}
	}
	a.System.Add(natsProbe)
	redisProbe := sysinfo.Probe{Name: "redis", Critical: true}
	if rc, ok := a.Cache.(*cache.Redis); ok {
		redisProbe.Check = rc.Ping
	}
	a.System.Add(redisProbe)
	brainProbe := sysinfo.Probe{Name: "brain", Critical: false}
	if a.Config.BrainURL != "" {
		b := a.Deps.Integr.Brain()
		brainProbe.Check = func(ctx context.Context) error {
			err := b.Health(ctx)
			if errors.Is(err, brain.ErrNotConfigured) {
				return nil
			}
			return err
		}
	}
	a.System.Add(brainProbe)
}

// Init initialises every module (topological order), registers event
// subscriptions and builds the HTTP handler.
func (a *App) Init(ctx context.Context) error {
	if a.inited {
		return nil
	}
	if err := InitModules(ctx, a.Deps); err != nil {
		return err
	}
	registerMaintenance(a.Deps)
	a.handler = NewHandler(a.Deps, a.Root)
	a.inited = true
	return nil
}

// NewHandler builds the full HTTP router for d (module mounts + middleware).
// root registers extra root routes (may be nil).
func NewHandler(d *module.Deps, root func(chi.Router)) http.Handler {
	return httpx.NewRouter(httpx.RouterConfig{
		Registry:    d.Platform.Registry,
		Authn:       Authenticator(d),
		Guard:       Guard(d),
		DB:          d.DB,
		Cache:       d.Cache,
		Clock:       d.Clock,
		Log:         d.Log,
		Metrics:     d.Metrics,
		CORSOrigins: d.Config.CORSOrigins,
		Root:        root,
	})
}

// Handler returns the HTTP handler (after Init).
func (a *App) Handler() http.Handler { return a.handler }

// Root registers /healthz (liveness), /readyz (dependencies) and /metrics.
func (a *App) Root(r chi.Router) {
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.OK(w, map[string]any{"status": "ok", "service": "owletly-core", "version": a.Config.Version, "role": a.Role})
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		rep := a.System.Check(r.Context())
		status := http.StatusOK
		if rep.Status == sysinfo.StatusDown {
			status = http.StatusServiceUnavailable
		}
		_ = httpx.JSON(w, status, rep)
	})
	r.Method(http.MethodGet, "/metrics", a.Metrics.Handler())
}

// ServeHTTP runs the HTTP server until ctx is cancelled, then shuts down
// gracefully within Config.ShutdownTimeout.
func (a *App) ServeHTTP(ctx context.Context) error {
	if !a.inited {
		return errors.New("app: Init must be called before ServeHTTP")
	}
	srv := &http.Server{
		Addr:              a.Config.HTTPAddr,
		Handler:           a.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() {
		a.Log.Info("http: listening", "addr", a.Config.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
		close(errc)
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.Config.ShutdownTimeout)
	defer cancel()
	a.Log.Info("http: shutting down")
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	return nil
}

// RunWorker runs the outbox relay, the job workers and every module Starter
// until ctx is cancelled; then it drains in-flight jobs (ShutdownTimeout).
func (a *App) RunWorker(ctx context.Context) error {
	if !a.inited {
		return errors.New("app: Init must be called before RunWorker")
	}
	var wg sync.WaitGroup
	errc := make(chan error, 8)
	run := func(name string, fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				a.Log.Error("worker: component stopped", "component", name, "err", err)
				errc <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}
	run("relay", a.Deps.Platform.Relay.Run)
	run("jobs", func(ctx context.Context) error {
		return a.Deps.Jobs.Run(ctx, a.Config.WorkerConcurrency, a.Config.ShutdownTimeout)
	})
	for _, m := range a.Registry.Modules() {
		if s, ok := m.(module.Starter); ok {
			id := m.Manifest().ID
			run("module:"+id, s.Start)
		}
	}
	a.Log.Info("worker: started", "relay_mode", a.Deps.Platform.Relay.Mode(), "concurrency", a.Config.WorkerConcurrency)
	var first error
	select {
	case <-ctx.Done():
	case first = <-errc:
	}
	wg.Wait()
	return first
}

// Close releases connections (idempotent).
func (a *App) Close() {
	for i := len(a.closers) - 1; i >= 0; i-- {
		a.closers[i]()
	}
	a.closers = nil
}

// NewLogger builds the process logger from OWLETLY_LOG_LEVEL / OWLETLY_LOG_FORMAT.
func NewLogger(cfg config.Config) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	ho := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if strings.ToLower(cfg.LogFormat) == "text" {
		h = slog.NewTextHandler(os.Stderr, ho)
	} else {
		h = slog.NewJSONHandler(os.Stderr, ho)
	}
	return slog.New(h).With("service", "owletly-core")
}

// maintenance job kind: prunes expired idempotency keys, old published
// outbox rows and old finished jobs.
const maintenanceKind = "platform.maintenance"

func registerMaintenance(d *module.Deps) {
	d.Jobs.Register(maintenanceKind, func(ctx context.Context, _ jobs.Job) error {
		now := d.Clock.Now()
		keys, err := httpx.PruneIdempotencyKeys(ctx, d.DB, now)
		if err != nil {
			return err
		}
		outbox, err := d.Platform.Relay.Prune(ctx, 7*24*time.Hour)
		if err != nil {
			return err
		}
		done, err := d.Jobs.Prune(ctx, 14*24*time.Hour)
		if err != nil {
			return err
		}
		d.Log.Info("maintenance: pruned", "idempotency_keys", keys, "outbox", outbox, "jobs", done)
		return nil
	}, jobs.WithMaxAttempts(3))
	d.Jobs.Every(maintenanceKind, time.Hour)
}
