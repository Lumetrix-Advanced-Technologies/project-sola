// Package play is the "owletly play" module: in-chat gamification — spin-the-wheel and scratch-card
// campaigns, signed public game links, and vouchers redeemable at checkout.
//
// Fairness is server-side and auditable: one transaction holding the campaign row lock decides the
// outcome with crypto/rand over the prizes that still have stock and fit the budgets, and stores the
// candidate table and the roll with the play (see engine.go, domain.go DrawPrize). The client only
// animates to the result.
//
// play PROVIDES contracts.Vouchers (Validate / Redeem / Release plus game-link and voucher lookups for
// closer); it consumes sales order events (release a voucher when its order is cancelled, record the
// exact applied discount) and crm contact events (re-point on merge, erase on data-subject erasure).
package play

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Action keys.
const (
	ActionPauseAll   = "play.pause_all_campaigns"
	ActionExpire     = "play.expire_vouchers"
	ActionSimulation = "play.simulate_distribution"
)

// Module is the play module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

var uuidPattern = "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · Vouchers & games",
		Tagline:   "In-chat games, scratch cards and vouchers",
		Color:     "#239588",
		Version:   "0.2.0",
		Tier:      module.TierExtension,
		DependsOn: []string{"crm"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View game campaigns, plays, vouchers and stats (voucher codes are masked)"},
			{Key: PermManage, Description: "Create and run campaigns, edit prizes, issue game links, see and void voucher codes"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagSpinWheel, Description: "Spin-the-wheel games can be activated and played", Default: true},
			{Key: FlagScratchCard, Description: "Scratch-card games can be activated and played", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionPauseAll, Title: "Pause all campaigns",
				Description: "Pauses every active campaign of the workspace at once (e.g. a prize was mispriced). Customers see \"inactive\"; vouchers already issued keep working.",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
			{Key: ActionExpire, Title: "Run the voucher expiry sweep",
				Description: "Announces (play.voucher.expired, once each) the vouchers whose expiry has passed. Vouchers already stop working at expiry; this only notifies consumers and settles stats.",
				Scope:       module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"campaign_id": map[string]any{"type": "string", "pattern": uuidPattern, "description": "Limit the sweep to one campaign"},
					"dry_run":     map[string]any{"type": "boolean", "default": false, "description": "Count without announcing"},
				}}},
			{Key: ActionSimulation, Title: "Simulate prize distribution",
				Description: "Monte-Carlo fairness check: draws n plays against the campaign's current prize table with the production selection code and compares the empirical distribution with the configured weights. Writes nothing.",
				Scope:       module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"campaign_id"}, "properties": map[string]any{
					"campaign_id":    map[string]any{"type": "string", "pattern": uuidPattern},
					"n":              map[string]any{"type": "integer", "minimum": 1, "maximum": maxSimulationN, "default": 10000},
					"respect_limits": map[string]any{"type": "boolean", "default": false, "description": "Deplete stock and budgets as the simulated plays are awarded"},
				}}},
		},
		Publishes: publishedEvents(),
		Consumes:  consumedEvents(),
		Metrics:   []string{"play_games_played_total", "play_vouchers_issued_total", "play_vouchers_redeemed_total", "play_plays_rejected_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides contracts.Vouchers and registers the sweep job.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.Vouchers](d.Ports, ModuleID, vouchersPort{s: m.svc})
	d.Jobs.Register(JobTick, m.svc.runTickJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(2*time.Minute))
	return nil
}

// Routes implements module.Router (/v1/play).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// PublicRoutes implements module.PublicRouter (/public/v1/play).
func (m *Module) PublicRoutes(r chi.Router) { m.publicRoutes(r) }

// RunAction implements module.ActionRunner (inputs are already schema-validated, confirmation enforced and
// the call audited by the platform).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil || *call.TenantID == uuid.Nil {
		return nil, apperr.BadRequest("tenant_required", "play actions are tenant-scoped")
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionPauseAll:
		paused, err := m.svc.pauseAll(ctx, tid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"paused": len(paused), "campaign_ids": paused}, nil
	case ActionExpire:
		var in struct {
			CampaignID *uuid.UUID `json:"campaign_id"`
			DryRun     bool       `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.sweepExpired(ctx, tid, in.CampaignID, in.DryRun)
	case ActionSimulation:
		var in struct {
			CampaignID    uuid.UUID `json:"campaign_id"`
			N             int       `json:"n"`
			RespectLimits bool      `json:"respect_limits"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.N == 0 {
			in.N = 10000
		}
		return m.svc.Simulate(ctx, tid, in.CampaignID, in.N, in.RespectLimits)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker. Health has no tenant (tables are under forced RLS), so it
// reports infrastructure and the ports play depends on.
func (m *Module) Health(ctx context.Context) module.Health {
	d := m.deps
	if d == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	details := map[string]any{
		"contacts": ports.Has[contracts.Contacts](d.Ports),
		"catalog":  ports.Has[contracts.Catalog](d.Ports),
		"vouchers": ports.Has[contracts.Vouchers](d.Ports),
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.DB.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["db"] = "ok"
	if !details["contacts"].(bool) {
		details["note"] = "owlKEEPER contacts port missing: links cannot be issued to customers"
		return module.Health{Status: module.HealthDegraded, Details: details}
	}
	return module.Health{Status: module.HealthOK, Details: details}
}

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
