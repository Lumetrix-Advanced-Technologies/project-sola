// Package try is the "owletly try" module: WebAR try-on assets and 3D / 360 product viewers, shared with
// customers through signed, expiring links.
//
// A merchant registers assets by URL (a .glb / .usdz model, a 360 image, a face / ear / wrist overlay) per
// product, then issues a share link to a customer in chat. The customer opens the link (/public/v1/try) and
// gets the product, its live price from owletly stock, the assets the page can show and an order button backed
// by owletly checkout. Every visit is recorded (views, AR launches, rotations, order-button taps, conversions) so
// the merchant can see which products win with try-on.
//
// Layout: module.go (manifest, init, actions, health) · domain.go (types, pure rules, validation) ·
// token.go (signed link tokens) · settings.go (manifest settings) · store.go (SQL) · service.go (assets,
// validation) · links.go (share links, maintenance) · experience.go (the public page and visit events) ·
// analytics.go · probe.go (SSRF-safe URL checks) · events.go (events + consumers) · jobs.go · http.go
// (/v1/try) · public.go (/public/v1/try) · seed.go.
// Module doc: kb/architecture/modules/try.md.
package try

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the try module.
type Module struct {
	deps   *module.Deps
	svc    *service
	prober Prober
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// NewWithProber returns the module with its asset URL checker replaced. Tests use it to run without a
// network; an air-gapped deployment can use it to plug in its own checker.
func NewWithProber(p Prober) module.Module { return &Module{prober: p} }

func objectSchema(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Actions.
const (
	ActionPurgeExpiredLinks = "try.purge_expired_links"
	ActionValidateAssets    = "try.validate_assets"
)

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "xr",
		Name:      "owlXR · Try-on & 3D",
		Tagline:   "WebAR try-on and 3D product viewers",
		Color:     "#5048E0",
		Version:   "0.2.0",
		Tier:      module.TierExtension,
		DependsOn: []string{"stock"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View try-on assets, share links, visits and the try-on funnel"},
			{Key: PermAssetManage, Description: "Register, edit, re-check and delete 3D / 360 / AR assets"},
			{Key: PermLinkManage, Description: "Create and revoke share links (a link is a bearer secret: whoever holds it can open the page)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagViewer3D, Default: true,
				Description: "Serve glb / usdz / 360 viewers to customers (the spec's try.3d_viewer: platform flag keys cannot start a segment with a digit). Off = pages show the product and the order button only."},
			{Key: FlagFaceAR, Default: false,
				Description: "Serve face, ear and wrist try-on overlays to customers (horizon: browser WebAR try-on). Off = overlay assets are kept but hidden."},
		},
		Actions: []module.ActionSpec{
			{Key: ActionPurgeExpiredLinks, Title: "Purge expired share links", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Deletes share links that expired or were revoked more than N days ago. The visits they produced are kept (they have their own retention). Use dry_run first.",
				InputSchema: objectSchema(nil, map[string]any{
					"older_than_days": map[string]any{"type": "integer", "minimum": 0, "maximum": 3650,
						"description": "Default: the expired_link_retention_days setting."},
					"dry_run": map[string]any{"type": "boolean", "default": false, "description": "Only count what would be deleted."},
				})},
			{Key: ActionValidateAssets, Title: "Validate asset URLs", Scope: module.ScopeTenant,
				Description: "HEAD-checks asset URLs (public https hosts only) and updates their status: ready, or failed with a reason. Runs as background jobs, a few at a time; failures publish try.asset.failed. Needs the probe_assets setting on.",
				InputSchema: objectSchema(nil, map[string]any{
					"product_id": map[string]any{"type": "string", "format": "uuid", "description": "Only this product's assets."},
					"statuses": map[string]any{"type": "array", "uniqueItems": true, "items": map[string]any{"type": "string", "enum": []any{StatusReady, StatusProcessing, StatusFailed}},
						"description": "Which assets to re-check (default: all statuses)."},
					"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 5000, "description": "At most this many assets (default 500), least recently checked first."},
					"dry_run": map[string]any{"type": "boolean", "default": false, "description": "Only count the matching assets."},
				})},
		},
		Publishes: publishedEvents(),
		Consumes:  consumedEvents(),
		Metrics: []string{"try_assets_probed_total", "try_share_links_created_total", "try_experiences_total",
			"try_events_total", "try_cta_links_total", "try_conversions_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service and registers the two job kinds. try provides no port
// (nobody calls it synchronously); stock's Catalog, checkout's Links and crm's Contacts are resolved lazily.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d, m.prober)
	d.Jobs.Register(JobValidateAsset, m.svc.runValidateJob, jobs.WithMaxAttempts(4), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobMaintenance, m.svc.runMaintenanceJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(2*time.Minute))
	return nil
}

// Routes implements module.Router (/v1/try).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// PublicRoutes implements module.PublicRouter (/public/v1/try).
func (m *Module) PublicRoutes(r chi.Router) { m.publicRoutes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: subRevokeOnArchive, Types: []string{eventProductArchived}, Handler: m.svc.onProductArchived},
		{Name: subMarkConverted, Types: []string{eventLinkCompleted}, Handler: m.svc.onLinkCompleted},
		{Name: subRepointContact, Types: []string{eventContactMerged}, Handler: m.svc.onContactMerged},
		{Name: subEraseContact, Types: []string{eventContactArchived}, Handler: m.svc.onContactArchived},
	}
}

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	tenantID := *call.TenantID
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	switch call.Key {
	case ActionPurgeExpiredLinks:
		var in struct {
			OlderThanDays *int `json:"older_than_days"`
			DryRun        bool `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		days := 0
		if in.OlderThanDays != nil {
			days = *in.OlderThanDays
		} else {
			cfg, err := m.svc.settings(ctx, tenantID)
			if err != nil {
				return nil, err
			}
			days = cfg.ExpiredLinkRetentionDays
		}
		res, err := m.svc.purgeExpiredLinks(ctx, tenantID, time.Duration(days)*24*time.Hour, in.DryRun)
		if err != nil {
			return nil, err
		}
		key := "deleted"
		if in.DryRun {
			key = "would_delete"
		}
		return map[string]any{key: res.LinksDeleted, "older_than_days": days, "cutoff": res.Cutoff, "dry_run": in.DryRun}, nil
	case ActionValidateAssets:
		var in struct {
			ProductID *uuid.UUID `json:"product_id"`
			Statuses  []string   `json:"statuses"`
			Limit     int        `json:"limit"`
			DryRun    bool       `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.queueValidation(ctx, tenantID, validationRequest{ProductID: in.ProductID, Statuses: in.Statuses, Limit: in.Limit, DryRun: in.DryRun})
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker: the database must answer; the page needs the catalog (stock) to
// show a product, and the order button needs checkout's links.
func (m *Module) Health(ctx context.Context) module.Health {
	details := map[string]any{}
	if err := m.deps.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	status := module.HealthOK
	has := func(name string, ok, needed bool) {
		details[name] = ok
		if needed && !ok {
			status = module.HealthDegraded
		}
	}
	has("catalog_port", ports.Has[contracts.Catalog](m.deps.Ports), true)
	has("links_port", ports.Has[contracts.Links](m.deps.Ports), false)
	has("contacts_port", ports.Has[contracts.Contacts](m.deps.Ports), false)
	return module.Health{Status: status, Details: details}
}
