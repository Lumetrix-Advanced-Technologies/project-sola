package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/migrate"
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
	// draining is set once ServeHTTP begins its shutdown: /readyz answers 503 "draining" (EDGE-11)
	draining atomic.Bool
	// listening, when set (tests), receives the bound address of each listener ("http", "admin") once they listen
	listening func(map[string]string)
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
	if err := CheckDatabaseRole(ctx, cfg, a.DB, a.Log); err != nil {
		return nil, err
	}
	// the epoch marker (ADR-0026 §1): in prod never live on a database that ran the simulators, never the simulators on
	// live data. The CLI is exempt: `owletly alpha status` and `alpha graduate` run the live configuration against the
	// alpha's database on purpose (kb/runbooks/alpha.md §10)
	if opts.Role != RoleCLI {
		if err := alpha.CheckDatabaseEpoch(ctx, cfg, a.DB, a.Log); err != nil {
			return nil, err
		}
	}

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
	if hub := a.Deps.Integr; hub != nil { // closed before the database (closers run last-in, first-out)
		a.closers = append(a.closers, func() {
			if err := hub.Close(); err != nil {
				a.Log.Warn("integrations: close", "err", err)
			}
		})
	}
	a.addProbes()
	ok = true
	return a, nil
}

// CheckDatabaseRole enforces the production role model (BUG-0015): with OWLETLY_ENV=prod the runtime pool must log in
// as a dedicated non-owner role (db.CheckRuntimeRole), or the process refuses to start. Dev and test keep the compose
// superuser with SET ROLE owletly_app (RLS still applies) and only log what the check would say at debug level.
func CheckDatabaseRole(ctx context.Context, cfg config.Config, d *db.DB, log *slog.Logger) error {
	rep, err := d.CheckRuntimeRole(ctx)
	if !cfg.IsProd() {
		if err != nil {
			log.Debug("database role check (enforced only with OWLETLY_ENV=prod)", "problems", rep.Problems)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("refusing to start with OWLETLY_ENV=prod: %w", err)
	}
	log.Info("database role check passed", "session_user", rep.SessionUser, "current_user", rep.CurrentUser)
	return nil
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
	// BUG-0657 (2026-12-05): a database a newer release has migrated makes this process an old one of a rolling
	// deploy: not ready (the load balancer drains it) and its worker stops (RunWorker)
	a.System.Add(sysinfo.Probe{Name: "schema", Critical: true, Check: func(ctx context.Context) error {
		ahead, err := a.SchemaAhead(ctx)
		if err != nil {
			return err
		}
		if len(ahead) > 0 {
			return errSchemaAhead(ahead)
		}
		return nil
	}})
}

// SchemaAhead lists the applied migrations this binary does not embed (migrate.Unknown): non-empty when a newer
// release has migrated the database (BUG-0657).
func (a *App) SchemaAhead(ctx context.Context) ([]string, error) {
	return db.PlatformRead(ctx, a.DB, func(tx pgx.Tx) ([]string, error) {
		return migrate.Unknown(ctx, tx, migrate.Sources(a.Registry.Modules()))
	})
}

func errSchemaAhead(ahead []string) error {
	list := ahead
	if len(list) > 5 {
		list = append(append([]string{}, list[:5]...), fmt.Sprintf("and %d more", len(ahead)-5))
	}
	return fmt.Errorf("the database schema is newer than this binary (%s): this is an old process of a rolling deploy; "+
		"stop it and start the new release (runbooks/connect.md §21)", strings.Join(list, ", "))
}

// schemaGuardInterval is how often a running worker re-checks for a newer schema (a migration applied by the next
// release while this worker runs).
var schemaGuardInterval = 30 * time.Second

// watchSchema returns an error (stopping the worker) as soon as the database schema is newer than this binary.
func (a *App) watchSchema(ctx context.Context) error {
	t := time.NewTicker(schemaGuardInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			ahead, err := a.SchemaAhead(ctx)
			if err != nil {
				if ctx.Err() == nil {
					a.Log.Warn("worker: schema check failed", "err", err)
				}
				continue
			}
			if len(ahead) > 0 {
				return errSchemaAhead(ahead)
			}
		}
	}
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
	var h http.Handler
	h = httpx.NewRouter(httpx.RouterConfig{
		Registry:    d.Platform.Registry,
		Authn:       Authenticator(d),
		Guard:       Guard(d),
		DB:          d.DB,
		Cache:       d.Cache,
		Clock:       d.Clock,
		Log:         d.Log,
		Metrics:     d.Metrics,
		CORSOrigins: d.Config.CORSOrigins,
		// the console's origins only: connect's consent-binding cookie on a cross-origin Start (connect.md §10)
		CORSCredentialOrigins: d.Config.CORSCredentialOrigins,
		OpsAllowedNets:        d.Config.OpsAllowedCIDRs,
		// the proxies whose forwarding header names the client (OWLETLY_TRUSTED_PROXIES, OWLETLY_CLIENT_IP_HEADER; EDGE-1)
		ClientIP: httpx.ClientIPConfig{TrustedProxies: d.Config.TrustedProxies, Header: d.Config.ClientIPHeader},
		Root: func(r chi.Router) {
			if root != nil {
				root(r)
			}
			moduleRootRoutes(d, r, func() http.Handler { return h })
		},
	})
	return h
}

// rootRouter is implemented by a module that serves a route outside /v1, /public and /hooks, authenticating it
// itself (connect's MCP server at /mcp, ADR-0025 §6). self returns the finished router so the route can call the
// module APIs in process.
type rootRouter interface {
	RootRoutes(r chi.Router, self func() http.Handler)
}

func moduleRootRoutes(d *module.Deps, r chi.Router, self func() http.Handler) {
	if d.Platform == nil || d.Platform.Registry == nil {
		return
	}
	for _, m := range d.Platform.Registry.Modules() {
		if rr, ok := m.(rootRouter); ok {
			rr.RootRoutes(r, self)
		}
	}
}

// Root registers /healthz (liveness) on the public listener, and /readyz (dependencies) and /metrics there too unless
// OWLETLY_ADMIN_ADDR gives them a listener of their own (AdminHandler; hosting-topology.md EDGE-5).
func (a *App) Root(r chi.Router) {
	r.Get("/healthz", a.healthz)
	if a.Config.AdminAddr == "" {
		r.Get("/readyz", a.readyz)
		r.Method(http.MethodGet, "/metrics", a.Metrics.Handler())
	}
}

// AdminHandler serves the admin listener (OWLETLY_ADMIN_ADDR): /healthz, /readyz and /metrics, and nothing else, so a
// front end that forwards to the public listener (a load balancer, a second edge) cannot expose the metrics or the
// dependency report.
func (a *App) AdminHandler() http.Handler {
	r := chi.NewRouter()
	r.NotFound(httpx.NotFoundHandler)
	r.MethodNotAllowed(httpx.MethodNotAllowedHandler)
	r.Get("/healthz", a.healthz)
	r.Get("/readyz", a.readyz)
	r.Method(http.MethodGet, "/metrics", a.Metrics.Handler())
	return r
}

func (a *App) healthz(w http.ResponseWriter, _ *http.Request) {
	_ = httpx.OK(w, map[string]any{"status": "ok", "service": "owletly-core", "version": a.Config.Version, "role": a.Role})
}

// StatusDraining is /readyz's status while the process drains before its shutdown (EDGE-11).
const StatusDraining = "draining"

func (a *App) readyz(w http.ResponseWriter, r *http.Request) {
	if a.draining.Load() {
		// out of rotation first: a load balancer stops sending new requests while the listener still answers
		_ = httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{"status": StatusDraining, "service": "owletly-core",
			"version": a.Config.Version, "role": a.Role})
		return
	}
	rep := a.System.Check(r.Context())
	status := http.StatusOK
	if rep.Status == sysinfo.StatusDown {
		status = http.StatusServiceUnavailable
	}
	_ = httpx.JSON(w, status, rep)
}

// Draining reports whether the process has begun its shutdown: /readyz answers 503 "draining" (EDGE-11).
func (a *App) Draining() bool { return a.draining.Load() }

func (a *App) newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
	}
}

// ServeHTTP runs the HTTP server (and the admin listener, OWLETLY_ADMIN_ADDR) until ctx is cancelled. Then it drains:
// /readyz answers 503 "draining" and kept-alive connections close after their current request, for
// Config.DrainDelay while requests are still served, so a load balancer takes the process out of rotation first
// (EDGE-11); then both servers shut down gracefully within Config.ShutdownTimeout.
func (a *App) ServeHTTP(ctx context.Context) error {
	if !a.inited {
		return errors.New("app: Init must be called before ServeHTTP")
	}
	type served struct {
		name string
		srv  *http.Server
		ln   net.Listener
	}
	var servers []served
	closeAll := func() {
		for _, s := range servers {
			_ = s.ln.Close()
		}
	}
	listen := func(name, addr string, h http.Handler) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			closeAll()
			return fmt.Errorf("%s listener: %w", name, err)
		}
		servers = append(servers, served{name: name, srv: a.newServer(addr, h), ln: ln})
		return nil
	}
	if err := listen("http", a.Config.HTTPAddr, a.handler); err != nil {
		return err
	}
	if a.Config.AdminAddr != "" {
		if err := listen("admin", a.Config.AdminAddr, a.AdminHandler()); err != nil {
			return err
		}
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		a.Log.Info(s.name+": listening", "addr", s.ln.Addr().String())
		go func() {
			if err := s.srv.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("%s: %w", s.name, err)
			}
		}()
	}
	if a.listening != nil {
		addrs := map[string]string{}
		for _, s := range servers {
			addrs[s.name] = s.ln.Addr().String()
		}
		a.listening(addrs)
	}
	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
	}
	a.draining.Store(true)
	for _, s := range servers {
		s.srv.SetKeepAlivesEnabled(false)
	}
	if serveErr == nil && a.Config.DrainDelay > 0 {
		a.Log.Info("http: draining before shutdown", "delay", a.Config.DrainDelay.String())
		t := time.NewTimer(a.Config.DrainDelay)
		select {
		case <-t.C:
		case serveErr = <-errc: // a listener failed while draining: stop now
			t.Stop()
		}
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.Config.ShutdownTimeout)
	defer cancel()
	a.Log.Info("http: shutting down")
	errs := []error{serveErr}
	for _, s := range servers {
		if err := s.srv.Shutdown(sctx); err != nil {
			errs = append(errs, fmt.Errorf("%s shutdown: %w", s.name, err))
		}
	}
	return errors.Join(errs...)
}

// RunWorker runs the outbox relay, the job workers and every module Starter
// until ctx is cancelled; then it drains in-flight jobs (ShutdownTimeout).
func (a *App) RunWorker(ctx context.Context) error {
	if !a.inited {
		return errors.New("app: Init must be called before RunWorker")
	}
	// BUG-0657: an old worker of a rolling deploy must not consume jobs or events once the next release migrated the
	// database (it would re-save rows with its older structs): refuse to start, and stop when it happens
	if ahead, err := a.SchemaAhead(ctx); err != nil {
		return fmt.Errorf("worker: schema check: %w", err)
	} else if len(ahead) > 0 {
		return fmt.Errorf("worker: refusing to start: %w", errSchemaAhead(ahead))
	}
	// one component failing stops the others (before, the worker waited for the caller's cancellation)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
	run("schema_guard", a.watchSchema)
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
		cancel()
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
