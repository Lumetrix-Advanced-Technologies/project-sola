// Package stock is the "owletly stock" module: catalog (with seasonal / event pricing), branches, warehouses and
// locations, Odoo-style double-entry stock moves, race-safe reservations, lots/serials, reorder rules and
// purchase orders. It provides contracts.Catalog, contracts.Inventory, contracts.Branches and contracts.PurchaseOrders.
//
// Files: domain.go (types, validation) · pricing.go (pure pricing engine) · store*.go (SQL) ·
// service.go (catalog + pricing use-cases) · service_branch.go (branches) · service_inventory.go (warehouses, moves, reservations) ·
// transfers.go (branch transfers through transit) · branch_pricing.go (branch prices and branch promotions) ·
// service_purchase.go (reorder rules, purchase orders) · search.go (hybrid search, embeddings) ·
// jobs.go (TTL expiry, tenant tick chain, season alerts) · ports.go (contract adapters) ·
// events.go (subscriptions) · http.go (REST API /v1/stock) · seed.go (demo tenant).
// Design notes: kb/architecture/modules/stock.md.
package stock

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the stock module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

func num(min, max float64, desc string) map[string]any {
	return map[string]any{"type": "number", "minimum": min, "maximum": max, "description": desc}
}

func integer(min, max int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"default_warehouse_code": map[string]any{"type": "string", "pattern": "^[A-Z0-9][A-Z0-9_-]{0,31}$",
			"description": "Warehouse used when a reservation, PO or reorder rule names none (and created on tenant provisioning)."},
		"reservation_ttl_minutes": integer(0, 10080,
			"Hold time for reservations that ask for the default TTL (live-stream locks, carts). 0 = no expiry."),
		"allow_negative_stock": map[string]any{"type": "boolean",
			"description": "Allow moves and reservations beyond on-hand stock (quants may go negative)."},
		"low_stock_threshold": num(0, 1000000,
			"Available quantity under which products WITHOUT a reorder rule raise stock.reorder.triggered. 0 = off."),
		"season_alert_days_before": integer(0, 120,
			"Days before a seasonal product's season starts to publish stock.season.starting (re-engagement)."),
		"pricing_timezone": map[string]any{"type": "string", "minLength": 1, "maxLength": 64,
			"description": "IANA time zone for season months and business dates (unknown zones fall back to Asia/Dhaka)."},
		"search_vector_weight":         num(0, 1, "Weight of embedding (cosine) similarity in hybrid search; trigram gets 1 − w."),
		"search_min_similarity":        num(0, 1, "Minimum trigram score for a search hit."),
		"search_vector_min_similarity": num(0, 1, "Minimum cosine similarity for a vector-only search hit."),
		"event_price_rounding_minor": integer(1, 100000,
			"Percent-off event prices are rounded (half away from zero) to this many minor units (100 = ৳1)."),
		"tick_interval_minutes": integer(5, 1440,
			"How often the per-tenant sweep runs (overdue reservations, reorder rules, season alerts)."),
		"auto_return_on_refusal": map[string]any{"type": "boolean",
			"description": "Book dispatched goods back into stock when an order is refused or returned."},
		"restock_customer_returns": map[string]any{"type": "boolean",
			"description": "Book customer returns (sales.return.received with restock) back into stock, up to what was shipped."},
	},
}

var settingsDefaults = map[string]any{
	"default_warehouse_code":       "MAIN",
	"reservation_ttl_minutes":      30,
	"allow_negative_stock":         false,
	"low_stock_threshold":          5,
	"season_alert_days_before":     14,
	"pricing_timezone":             "Asia/Dhaka",
	"search_vector_weight":         0.5,
	"search_min_similarity":        0.15,
	"search_vector_min_similarity": 0.3,
	"event_price_rounding_minor":   100,
	"tick_interval_minutes":        60,
	"auto_return_on_refusal":       true,
	"restock_customer_returns":     true,
}

func objSchema(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props}
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "erp",
		Name:      "owlERP · Stock",
		Tagline:   "Catalog, warehouses and stock you can trust",
		Color:     "#228041",
		Version:   "0.1.0",
		Tier:      module.TierCore,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View the catalog, prices, stock levels, moves, reservations and purchase orders"},
			{Key: PermProductManage, Description: "Create and edit products, variants, live codes and categories; bulk import"},
			{Key: PermPricingManage, Description: "Create and edit festival / flash / season price events, and set the catalogue's workspace prices (list price, season rules, category)"},
			{Key: PermMoveManage, Description: "Warehouses, locations, lots, transfers, adjustments, write-offs and reservations"},
			{Key: PermPurchase, Description: "Reorder rules and purchase orders (create, send, receive, cancel)"},
			{Key: PermBranchPrice, Description: "Set and remove a product's price at a branch, and the price events limited to branches (within the caller's branches)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults},
		Flags: []module.FlagSpec{
			{Key: FlagLotsSerials, Description: "Lot / serial number tracking (lot codes required on incoming stock of tracked products)", Default: false},
			{Key: FlagPurchaseOrders, Description: "Purchase orders and automatic draft POs from reorder rules", Default: true},
			{Key: FlagVectorSearch, Description: "Hybrid search: add embedding similarity (owletly-brain) to trigram search", Default: true},
			{Key: FlagTransfers, Description: "Branch transfers through transit: request, dispatch, receive with a count (short counts written off)", Default: false},
			{Key: FlagBranchPricing, Description: "Branch prices and promotions limited to branches (counter and branch orders; online channels keep the workspace's prices)", Default: false},
		},
		Actions: []module.ActionSpec{
			{Key: ActionExpireReservations, Title: "Expire overdue reservations", Scope: module.ScopeTenant,
				Description: "Releases every active reservation whose TTL elapsed (publishes stock.reservation.expired).",
				InputSchema: objSchema(map[string]any{"limit": integer(1, 10000, "maximum reservations to expire")})},
			{Key: ActionReindexEmbeddings, Title: "Re-index search embeddings", Scope: module.ScopeTenant,
				Description: "Recomputes product embeddings through owletly-brain (only changed products unless force).",
				InputSchema: objSchema(map[string]any{"force": map[string]any{"type": "boolean"}})},
			{Key: ActionRunReorderRules, Title: "Run reorder rules now", Scope: module.ScopeTenant,
				Description: "Evaluates reorder rules and the low-stock threshold; creates draft POs and stock.reorder.triggered.",
				InputSchema: objSchema(map[string]any{})},
			{Key: ActionRecomputeQuants, Title: "Recompute quants from moves", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Rebuilds on-hand and reserved quantities from done moves and active reservations; reports every drift. Use dry_run to only report.",
				InputSchema: objSchema(map[string]any{"dry_run": map[string]any{"type": "boolean"}})},
			{Key: ActionRunSeasonAlerts, Title: "Run season-start alerts now", Scope: module.ScopeTenant,
				Description: "Publishes stock.season.starting for seasonal products starting within season_alert_days_before.",
				InputSchema: objSchema(map[string]any{})},
			{Key: ActionRunTick, Title: "Run the tenant sweep now", Scope: module.ScopeTenant,
				Description: "Runs expiry, reorder and season sweeps now and restarts the tenant's periodic sweep if it stopped.",
				InputSchema: objSchema(map[string]any{})},
			{Key: ActionProvision, Title: "Provision default branch and warehouse", Scope: module.ScopeTenant,
				Description: "Creates the default branch, its warehouse and the standard locations when the workspace has none (idempotent).",
				InputSchema: objSchema(map[string]any{})},
		},
		Publishes: []string{EvtProductCreated, EvtProductUpdated, EvtProductArchived, EvtPriceRuleChanged,
			EvtReservationCreated, EvtReservationCommit, EvtReservationRelease, EvtReservationExpired, EvtMoveCompleted,
			EvtReorderTriggered, EvtPOCreated, EvtPOReceived, EvtSeasonStarting, EvtBranchCreated, EvtBranchUpdated,
			EvtTransferDispatched, EvtTransferReceived},
		Consumes: []string{EvtIdentityTenantCreated, EvtOpsTenantCreated, EvtOrderCancelled, EvtOrderRefused, EvtOrderReturned,
			EvtReturnReceived},
		Integrations: []string{"brain.embed"},
		Metrics: []string{"stock_reservations_total", "stock_reserve_seconds", "stock_moves_done_total", "stock_searches_total",
			"stock_embeddings_total", "stock_reservations_expired_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, registers jobs and provides the Catalog and Inventory ports.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	d.Jobs.Register(JobExpireReservation, m.svc.jobExpireReservation, jobs.WithMaxAttempts(20), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobTenantTick, m.svc.jobTenantTick, jobs.WithMaxAttempts(5), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobRunReorder, m.svc.jobReorderCheck, jobs.WithMaxAttempts(5), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobEmbedProduct, m.svc.jobEmbedProduct, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	ports.ProvideAs[contracts.Catalog](d.Ports, ModuleID, catalogPort{s: m.svc})
	ports.ProvideAs[contracts.Inventory](d.Ports, ModuleID, inventoryPort{s: m.svc})
	ports.ProvideAs[contracts.ProductTaxRates](d.Ports, ModuleID, taxRatePort{s: m.svc})       // books' tax-rate switch (P2-11)
	ports.ProvideAs[contracts.Branches](d.Ports, ModuleID, branchesPort{s: m.svc})             // the branch dimension (beta B1)
	ports.ProvideAs[contracts.PurchaseOrders](d.Ports, ModuleID, purchaseOrdersPort{s: m.svc}) // pilot's reorder rule (beta C9)
	return nil
}

// Routes implements module.Router (mounted at /v1/stock).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.subscriptions() }

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.Invalid("tenant_id is required for stock actions")
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionExpireReservations:
		var in struct {
			Limit int `json:"limit"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.Limit <= 0 {
			in.Limit = 1000
		}
		n, err := m.svc.expireDue(ctx, tid, in.Limit)
		return map[string]any{"expired": n}, err
	case ActionReindexEmbeddings:
		var in struct {
			Force bool `json:"force"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.ReindexEmbeddings(ctx, tid, in.Force)
	case ActionRunReorderRules:
		return m.svc.RunReorder(ctx, tid)
	case ActionRecomputeQuants:
		var in struct {
			DryRun bool `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.RecomputeQuants(ctx, tid, in.DryRun)
	case ActionRunSeasonAlerts:
		return m.svc.RunSeasonAlerts(ctx, tid)
	case ActionRunTick:
		res, err := m.svc.tick(ctx, tid)
		if err != nil {
			return res, err
		}
		err = m.deps.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return m.svc.scheduleTick(ctx, tx, tid, 0) })
		return res, err
	case ActionProvision:
		if err := m.svc.provisionTenant(ctx, tid); err != nil {
			return nil, err
		}
		return m.svc.ListWarehouses(ctx, tid, false)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker. Stock tables are tenant-scoped (forced RLS) and Health has no tenant,
// so it reports infrastructure: database, the embedding service (advisory: search degrades to trigram) and
// dead stock jobs.
func (m *Module) Health(ctx context.Context) module.Health {
	d := m.deps
	if d == nil || m.svc == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	details := map[string]any{
		"catalog_port":   ports.Has[contracts.Catalog](d.Ports),
		"inventory_port": ports.Has[contracts.Inventory](d.Ports),
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.DB.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["db"] = "ok"
	status := module.HealthOK
	if d.Integr != nil && d.Integr.Brain() != nil {
		if err := d.Integr.Brain().Health(pctx); err != nil {
			details["brain"] = "unreachable: hybrid search falls back to trigram / local embeddings"
		} else {
			details["brain"] = "ok"
		}
	}
	if st, err := d.Jobs.Stats(pctx); err == nil {
		dead := 0
		for _, k := range st.ByKind {
			switch k.Kind {
			case JobExpireReservation, JobTenantTick, JobRunReorder, JobEmbedProduct:
				dead += k.Dead
				details["jobs_"+k.Kind] = map[string]int{"pending": k.Pending, "failed": k.Failed, "dead": k.Dead}
			}
		}
		if dead > 0 {
			status = module.HealthDegraded
			details["note"] = "dead stock jobs: check ops jobs (reservation expiry may be late; the tenant sweep is the fallback)"
		}
	}
	return module.Health{Status: status, Details: details}
}

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
