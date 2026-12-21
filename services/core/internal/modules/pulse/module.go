// Package pulse is owletly pulse: ad attribution (Meta) and net realised profit for conversation-driven,
// cash-on-delivery commerce. It answers the question every COD seller asks and no ad dashboard can: "after
// refusals, returns, courier fees, COD fees, packaging and ad spend, how much did we actually keep?"
//
// pulse is self-contained: it reads no other module's tables and calls no other module for the numbers it
// reports. Everything arrives as events (sales orders, shield courier fees and advance payments, stock cost,
// closer conversations and ad touches, checkout links) plus the Meta Marketing API (integration kind ads, owned
// here). It projects them into order_economics, attributes orders to ads, allocates ad cost, and rolls the result
// up into daily KPIs. Design and formulas: kb/architecture/modules/pulse.md.
package pulse

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ModuleID is the module id (schema, URL prefix, event and permission namespace).
const ModuleID = "pulse"

// Permissions.
const (
	PermRead           = "pulse.read"
	PermSettingsManage = "pulse.settings.manage"
)

// Action keys.
const (
	ActionSyncAds          = "pulse.sync_ads_now"
	ActionRebuildEconomics = "pulse.rebuild_economics"
	ActionRecomputeKPIs    = "pulse.recompute_kpis"
)

// Module is the pulse module.
type Module struct {
	d   *module.Deps
	svc *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

const datePattern = `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`

func dateProp(desc string) map[string]any {
	return map[string]any{"type": "string", "pattern": datePattern, "description": desc}
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "erp",
		Name:      "owlERP · Profit",
		Tagline:   "Ad attribution and net realized profit",
		Color:     "#228041",
		Version:   "0.2.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"sales", "books"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "Read ad performance, funnel, KPIs, alerts and the economics of every order"},
			{Key: PermSettingsManage, Description: "Connect ad accounts, edit pulse settings and secrets, trigger syncs"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema(), Defaults: DefaultSettings()},
		Flags: []module.FlagSpec{
			{Key: FlagAdsSync, Description: "Sync ad spend from Meta on a schedule and on demand; off pauses every sync of the workspace", Default: true},
			{Key: FlagProfitDashboard, Description: "Serve profit figures (net profit, cost of goods, per-order economics); off shows marketing metrics only", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionSyncAds, Title: "Sync ads now", Scope: module.ScopeTenant,
				Description: "Pull campaigns and daily spend from Meta for every connected ad account (or one) and re-split ad cost over the orders. Re-reads the last N days.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"ad_account_id": map[string]any{"type": "string", "pattern": `^[0-9a-fA-F-]{36}$`, "description": "pulse ad account id; default: all connected accounts"},
					"days":          map[string]any{"type": "integer", "minimum": 1, "maximum": 365, "description": "re-read this many days (default: since the last sync)"}}}},
			{Key: ActionRebuildEconomics, Title: "Rebuild order economics", Scope: module.ScopeTenant,
				Description: "Re-derive the economics of every order created in the range from its stored facts and the current settings (cost model, attribution), re-split ad cost, and recompute the KPIs. Use after changing cod_fee_bps, packaging, shipping estimates or the attribution model.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"from": dateProp("first day, in the workspace's time zone (default: 90 days ago)"),
					"to":   dateProp("last day, in the workspace's time zone (default: today)")}}},
			{Key: ActionRecomputeKPIs, Title: "Recompute KPIs", Scope: module.ScopeTenant,
				Description: "Rebuild the daily KPI rows of the range from the order economics, carts, conversations and ad spend, and re-evaluate the alerts.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"from": dateProp("first day, in the workspace's time zone (default: 90 days ago)"),
					"to":   dateProp("last day, in the workspace's time zone (default: today)")}}},
		},
		Publishes:    publishedEvents(),
		Consumes:     consumedEvents(),
		Integrations: []string{"ads.meta"},
		Metrics: []string{"pulse_orders_projected_total", "pulse_attributions_total", "pulse_ads_sync_runs_total", "pulse_ads_spend_rows_total",
			"pulse_kpi_days_recomputed_total", "pulse_alerts_total", "pulse_events_ignored_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.d = d
	m.svc = newService(d)
	d.Jobs.Register(JobAdsSync, m.svc.runAdsSync, jobs.WithMaxAttempts(4), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobKPIFlush, m.svc.runKPIFlush, jobs.WithMaxAttempts(6), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Register(JobRezone, m.svc.runRezone, jobs.WithMaxAttempts(8), jobs.WithTimeout(30*time.Minute)) // BUG-1043
	return nil
}

// Routes implements module.Router (/v1/pulse).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.svc.subscriptions() }

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health {
	h := module.Health{Status: module.HealthOK, Details: map[string]any{
		"integrations_mode": m.d.Integr.Mode(),
		"ads_adapters":      ads.Names(),
	}}
	if err := m.d.DB.Ping(ctx); err != nil {
		h.Status, h.Details["db"] = module.HealthDown, err.Error()
		return h
	}
	h.Details["db"] = "ok"
	if !m.d.Integr.Simulated() {
		if _, ok := ads.Lookup(ads.MetaName); !ok {
			h.Status, h.Details["meta_adapter"] = module.HealthDegraded, "not registered"
		}
	}
	return h
}
