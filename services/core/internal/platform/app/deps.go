// Package app assembles owletly-core: it builds the platform services
// (module.Deps), initialises modules in topological order, registers their
// event subscriptions, builds the HTTP router and runs the api / worker
// roles. cmd/owletly-core, cmd/owletly and testkit all go through this package so
// production, the CLI and tests wire modules identically.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/cachesync"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// DepsOptions configure BuildDeps. Zero values get sensible defaults.
type DepsOptions struct {
	Config   config.Config
	DB       *db.DB
	Registry *module.Registry
	Clock    clock.Clock        // default clock.Real
	Log      *slog.Logger       // default slog.Default
	Cache    cache.Cache        // default in-memory
	NATS     *nats.Conn         // nil = in-process event delivery
	Metrics  *telemetry.Metrics // default telemetry.New()
	System   *sysinfo.Checker   // default sysinfo.New
	Hub      *integrations.Hub  // default integrations.FromConfig
	Vault    *vault.Vault       // default from Config.VaultKey / VaultOldKeys (OWLETLY_VAULT_KEY)
	// TTLs of the platform caches (0 = package defaults).
	SettingsTTL, FlagsTTL, TenancyTTL time.Duration
	// StoreClock drives the settings / flags / tenancy stores (cache expiry,
	// updated_at). Default Clock. testkit uses the real clock here so cache
	// TTLs elapse while business code sees a Fixed clock.
	StoreClock clock.Clock
	// Relay tunes the outbox relay (NATS is filled from the NATS field).
	Relay events.RelayOptions
}

// BuildDeps constructs every platform service and registers each module's
// settings spec and flag definitions from its manifest. It does not call
// Module.Init (see InitModules).
func BuildDeps(o DepsOptions) (*module.Deps, error) {
	if o.DB == nil {
		return nil, errors.New("app: DepsOptions.DB is required")
	}
	if o.Registry == nil {
		return nil, errors.New("app: DepsOptions.Registry is required")
	}
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Cache == nil {
		o.Cache = cache.NewMemory(o.Clock)
	}
	if o.Metrics == nil {
		o.Metrics = telemetry.New()
	}
	if o.System == nil {
		o.System = sysinfo.New(sysinfo.Info{Version: o.Config.Version, Env: o.Config.Env})
	}
	if o.Hub == nil {
		o.Hub = integrations.FromConfig(o.Config, o.Clock, o.Log)
	}
	if o.StoreClock == nil {
		o.StoreClock = o.Clock
	}
	if o.Vault == nil {
		key := o.Config.VaultKey
		if key == "" && !o.Config.IsProd() {
			key = vault.DevKey // zero Config in tools/tests; config.Validate refuses this in prod
		}
		v, err := vault.New(key, o.Config.VaultOldKeys...)
		if err != nil {
			return nil, fmt.Errorf("app: vault: %w", err)
		}
		o.Vault = v
	}
	reg := o.Registry

	st := settings.NewStore(o.DB, o.StoreClock, o.SettingsTTL)
	fl := flags.NewStore(o.DB, o.StoreClock, o.Log, o.FlagsTTL)
	var errs []error
	for _, man := range reg.Manifests() {
		schema := man.Settings.Schema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		if err := st.Register(man.ID, schema, man.Settings.Defaults); err != nil {
			errs = append(errs, err)
		}
		for _, f := range man.Flags {
			fl.Register(flags.Def{Key: f.Key, Module: man.ID, Description: f.Description, Default: f.Default})
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	ttl := o.TenancyTTL
	if ttl <= 0 {
		ttl = tenancy.DefaultTTL
	}
	relayOpts := o.Relay
	relayOpts.NATS = o.NATS
	d := &module.Deps{
		DB:       o.DB,
		Bus:      events.NewOutboxBus(o.Clock),
		Jobs:     jobs.NewQueue(o.DB, o.Clock, o.Log, o.Metrics),
		Settings: st,
		Flags:    fl,
		Audit:    audit.NewLogger(o.DB, o.Clock),
		Ports:    ports.NewRegistry(),
		Integr:   o.Hub,
		Cache:    o.Cache,
		Log:      o.Log,
		Clock:    o.Clock,
		Config:   o.Config,
		Metrics:  o.Metrics,
		Vault:    o.Vault,
		Platform: &module.Platform{
			Tenancy:   tenancy.NewStore(o.DB, o.StoreClock, reg.IDs(), ttl),
			Incidents: incidents.NewStore(o.DB, o.Clock),
			Relay:     events.NewRelay(o.DB, o.Clock, o.Log, o.Metrics, relayOpts),
			Tokens:    auth.NewTokens(o.Config.JWTSecret, auth.DefaultTTL, o.Clock),
			Registry:  reg,
			System:    o.System,
		},
	}
	// A secret ring in use (beta E10, D-1687): the key ids and the pepper version, so a rotation is visible in the
	// start-up log (ids and versions only, never a secret). Silent for the plain secrets of the alpha.
	if ids := d.Platform.Tokens.KeyIDs(); len(ids) > 1 || ids[0] != "" || o.Config.PIIPepperVersion != 1 || len(o.Config.PIIPeppers) > 1 {
		o.Log.Info("app: secret rings", "jwt_key_ids", ids, "pii_pepper_version", o.Config.PIIPepperVersion, "pii_pepper_versions", len(o.Config.PIIPeppers))
	}
	// Kill switches pause a module's event consumers and jobs too, not only its HTTP routes (D-059).
	d.Platform.Relay.SetPauseCheck(d.Platform.Tenancy.IsKilled)
	d.Jobs.SetPauseCheck(d.Platform.Tenancy.IsKilled)
	// The api and the worker run apart in production: each tells the others when it changed settings, flags or the
	// tenancy guard's data, so a change holds everywhere at once (not after the caches' TTL; 2026-12-07).
	if o.NATS != nil {
		if _, err := cachesync.Wire(o.NATS, cachesync.Stores{Settings: st, Flags: fl, Tenancy: d.Platform.Tenancy}, o.Log); err != nil {
			return nil, fmt.Errorf("app: cache sync: %w", err)
		}
	}
	return d, nil
}

// InitModules calls Init on every module in topological order (each gets a
// Deps copy whose logger is tagged module=<id>) and registers Subscriber
// subscriptions with the relay as durable consumers "<module>__<name>".
func InitModules(ctx context.Context, d *module.Deps) error {
	for _, m := range d.Platform.Registry.Modules() {
		id := m.Manifest().ID
		if err := m.Init(ctx, d.ForModule(id)); err != nil {
			return fmt.Errorf("init module %s: %w", id, err)
		}
		if s, ok := m.(module.Subscriber); ok {
			if err := d.Platform.Relay.Subscribe(id, s.Subscriptions()...); err != nil {
				return fmt.Errorf("module %s subscriptions: %w", id, err)
			}
		}
	}
	return nil
}

// Authenticator returns the request authenticator: the one a module (identity)
// provided as a port, else a JWT-only fallback whose role permissions are
// computed from the registered manifests (module tests without identity).
func Authenticator(d *module.Deps) httpx.Authenticator {
	if a, err := ports.Get[httpx.Authenticator](d.Ports); err == nil {
		return a
	}
	return httpx.JWTAuthenticator{Tokens: d.Platform.Tokens, RBAC: rbac.Build(d.Platform.Registry.PermissionKeys())}
}

// Guard returns the module guard used by the router (/v1 ModuleGuard,
// /public and /hooks KillGuard, httpx.CheckModuleFor): the
// httpx.ModuleChecker a module provides as a port — ops' maintenance guard,
// which wraps the tenancy checks — else the tenancy store itself.
func Guard(d *module.Deps) httpx.ModuleChecker {
	if g, err := ports.Get[httpx.ModuleChecker](d.Ports); err == nil {
		return g
	}
	return d.Platform.Tenancy
}
