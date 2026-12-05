package module

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Deps are the platform services handed to Module.Init (contract §4).
// The first block is exactly the contract; Platform holds extra services
// that only platform-tier modules (identity, ops) may use.
type Deps struct {
	DB       *db.DB            // pgxpool wrapper: InTenantTx / InTenantReadTx (§5)
	Bus      events.Bus        // PublishTx(ctx, tx, evt) writes to the outbox inside the caller's tx
	Jobs     *jobs.Queue       // EnqueueTx(ctx, tx, jobs.Job{...}); Register(kind, handler); Every(kind, interval)
	Settings *settings.Store   // Effective(ctx, tenantID, moduleID) (map), Decode(ctx, tenantID, moduleID, &dst)
	Flags    *flags.Store      // Enabled(ctx, tenantID, key) bool
	Audit    *audit.Logger     // Record(ctx, tx, audit.Entry{...})
	Ports    *ports.Registry   // ports.Provide[T](reg, impl) / ports.Get[T](reg) — §7
	Integr   *integrations.Hub // typed provider access — §8
	Cache    cache.Cache       // Redis or memory
	Log      *slog.Logger      // already tagged with module=<id> when handed to Init
	Clock    clock.Clock       // Now() — injectable for tests (Asia/Dhaka helpers in clock)
	Config   config.Config
	Metrics  *telemetry.Metrics
	// Vault seals third-party tokens and secrets (ADR-0025, D-745): Seal/Open bound to (tenant, purpose). Never log
	// or return what it opens.
	Vault *vault.Vault

	// Platform is for platform-tier modules (identity, ops) ONLY. Business
	// modules must not use it: cross-tenant access belongs to ops.
	Platform *Platform

	moduleID string // set by ForModule
}

// Platform bundles control-plane services used by identity and ops.
type Platform struct {
	Tenancy   *tenancy.Store   // tenants, module enablement, kill switches
	Incidents *incidents.Store // platform.incidents
	Relay     *events.Relay    // outbox status, recent events, dead letters, replay
	Tokens    *auth.Tokens     // JWT issue/verify
	Registry  *Registry        // every registered module (manifests, capabilities)
	System    *sysinfo.Checker // versions, uptime, dependency status
}

// ForModule returns a shallow copy of d whose Log is tagged with the module
// id (the platform calls this before each Init).
func (d *Deps) ForModule(id string) *Deps {
	c := *d
	c.moduleID = id
	if d.Log != nil {
		c.Log = d.Log.With("module", id)
	}
	return &c
}

// ModuleID is the module these Deps were handed to ("" before ForModule).
func (d *Deps) ModuleID() string { return d.moduleID }

// RefuseIfKilled returns 503 module_killed while a kill switch on this
// module is engaged globally or for tenantID (D-064). Provider modules call
// it first in the MUTATING methods of the ports they provide, so a killed
// module stops changing data even when another module calls it in-process
// (HTTP routes are already refused by the router's module guard). Read
// methods keep working. The platform's event relay and job queue treat a
// module_killed error as "paused": the delivery or job is retried after the
// switch is released and never dead-lettered for it.
func (d *Deps) RefuseIfKilled(ctx context.Context, tenantID uuid.UUID) error {
	if d.moduleID == "" || d.Platform == nil || d.Platform.Tenancy == nil {
		return nil
	}
	killed, err := d.Platform.Tenancy.IsKilled(ctx, tenantID, d.moduleID)
	if err != nil {
		return err
	}
	if killed {
		return apperr.Unavailable(CodeModuleKilled, fmt.Sprintf("module %s is temporarily disabled by operations", d.moduleID))
	}
	return nil
}

// CodeModuleKilled is the problem code of a killed module (router guard,
// RefuseIfKilled).
const CodeModuleKilled = "module_killed"
