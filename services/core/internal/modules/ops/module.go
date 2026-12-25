// Package ops is the "owletly ops" module: the operations control plane
// (contract §11, ADR-0014). It is platform tier: its Routes are mounted at
// /ops/v1 (not /v1/ops) behind RequireAuth + RequirePlatformAdmin, it may use
// d.Platform (tenancy, incidents, relay, registry, system) and
// db.InPlatformTx, and it renders/controls every other module generically
// from its manifest:
//
//   - modules: manifests, health matrix, settings (JSON-Schema validated,
//     secrets masked and round-trip safe), flags, actions (via
//     Registry.Invoke), kill switches (auto draft incidents), events, jobs,
//     metrics;
//   - tenants: create (+ owner through identity's API), suspend/reactivate,
//     module enablement with dependency checks, usage;
//   - jobs, outbox, dead letters and replay, recent events, audit log,
//     incidents (timeline, resolve), knowledge base (traversal-safe),
//     integrations (masked credential presence), system and metrics;
//   - global maintenance mode through Guard, the platform guard hook
//     (guard.go).
//
// Every mutation is audited with before/after (secrets masked) and publishes
// its ops.* event inside the same transaction.
package ops

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the ops module.
type Module struct {
	deps *module.Deps
	svc  *service

	allPerms  rbac.Set // every ops permission (platform admins)
	readPerms rbac.Set // ops.*.read only (read_only_operators)
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:          ModuleID,
		Product:     "owletly",
		Name:        "Owletly ops",
		Tagline:     "Operations control plane",
		Color:       "#0E2E32",
		Version:     "1.0.0",
		Tier:        module.TierPlatform,
		DependsOn:   []string{"identity"},
		Permissions: permissions,
		Settings:    module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults},
		Flags: []module.FlagSpec{
			{Key: FlagTenantDataViewEvents, Description: "Publish ops.tenant_data.viewed for audited operator reads of tenant data (the audit row is always written while audit_tenant_data_reads is on)", Default: true},
			{Key: FlagIncidentTimelineSync, Description: "Append kill-switch engage/release notes to the linked incident's timeline", Default: true},
			{Key: FlagTenantCreation, Description: "Allow creating tenants from the ops console (POST /ops/v1/tenants)", Default: true},
		},
		Actions:   actionSpecs,
		Publishes: publishedEvents,
		Metrics:   metricNames,
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides the
// maintenance guard (httpx.ModuleChecker port), decorates the request
// authenticator with maintenance mode and registers the retention job.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	if d.Platform == nil || d.Platform.Registry == nil || d.Platform.Tenancy == nil || d.Platform.Relay == nil || d.Platform.System == nil {
		return errors.New("ops: platform services missing from Deps")
	}
	m.deps = d
	m.svc = newService(d)
	m.svc.owners = &identityBridge{reg: d.Platform.Registry, timeout: func() time.Duration {
		return time.Duration(m.svc.settings(context.Background()).OwnerProvisioningTimeout) * time.Millisecond
	}}
	keys := make([]string, 0, len(permissions))
	for _, p := range permissions {
		keys = append(keys, p.Key)
	}
	perms := rbac.Build(keys)
	m.allPerms, m.readPerms = perms.Role(rbac.Admin), perms.Role(rbac.Viewer)

	guard := &Guard{inner: d.Platform.Tenancy, svc: m.svc}
	m.svc.guard = guard
	ports.ProvideAs[httpx.ModuleChecker](d.Ports, ModuleID, guard)
	ports.ProvideAs[contracts.Incidents](d.Ports, ModuleID, incidentsPort{s: m.svc}) // modules open incidents (pilot's anomaly stop, C7)
	if err := ports.Decorate(d.Ports, ModuleID, func(inner httpx.Authenticator) httpx.Authenticator {
		return maintenanceAuthenticator{inner: inner, guard: guard}
	}); err != nil {
		// No identity module (module tests): mirror app.Authenticator's JWT fallback.
		fallback := httpx.JWTAuthenticator{Tokens: d.Platform.Tokens, RBAC: rbac.Build(d.Platform.Registry.PermissionKeys())}
		ports.ProvideAs[httpx.Authenticator](d.Ports, ModuleID, maintenanceAuthenticator{inner: fallback, guard: guard})
	}

	d.Jobs.Register(JobAuditRetention, m.svc.runAuditRetentionJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Every(JobAuditRetention, 24*time.Hour)
	d.Jobs.Register(JobFinishTenantCreation, m.svc.runFinishTenantCreationJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
	return nil
}

// Guard returns the maintenance guard (the platform guard hook). app.Guard
// resolves the httpx.ModuleChecker port ops provides as RouterConfig.Guard.
func (m *Module) Guard() httpx.ModuleChecker { return m.svc.guard }

// Routes implements module.Router (mounted at /ops/v1, platform admins only).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health {
	s := m.svc
	st := s.settings(ctx)
	details := map[string]any{"maintenance_mode": st.MaintenanceMode, "maintenance_active": st.maintenanceActive(s.now()),
		"guard_wired": s.guard.wired.Load()}
	var killSwitches, openIncidents, drafts int64
	err := m.deps.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.kill_switches`).Scan(&killSwitches); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.incidents WHERE status <> 'resolved'`).Scan(&openIncidents); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM ops.incident_meta WHERE draft`).Scan(&drafts)
	})
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": err.Error()}}
	}
	details["kill_switches"], details["open_incidents"], details["draft_incidents"] = killSwitches, openIncidents, drafts
	status := module.HealthOK
	if _, kerr := s.kb.rootDir(); kerr != nil {
		details["kb_available"] = false
		status = module.HealthDegraded
	} else {
		details["kb_available"] = true
	}
	return module.Health{Status: status, Details: details}
}
