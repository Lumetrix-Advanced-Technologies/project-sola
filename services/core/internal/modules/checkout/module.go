// Package checkout is the "owletly checkout" module (product: owletly closer): signed, expiring public links and
// the public checkout API that turns a link into an order. It provides contracts.Links (issue, resolve and
// revoke links) to closer, live and shield, and consumes contracts.Orders, Catalog and Contacts.
//
// Layout: module.go (manifest, init, actions, health) · domain.go (types, pure rules, validation) ·
// districts.go (the 64 districts) · token.go (signed tokens) · settings.go (manifest settings) ·
// store.go (SQL) · service.go (links, expiry, revocation, stats) · public.go (the public checkout API) ·
// shop.go + shop_templates.go (the shop's details, policies and shoppers' consent on its pages, BUG-0600) ·
// http.go (/v1/checkout, /public/v1/checkout) · port.go (contracts.Links) · events.go · seed.go.
// Module doc: kb/architecture/modules/checkout.md.
package checkout

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the checkout module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

func objectSchema(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · Checkout",
		Tagline:   "Mobile checkout pages that convert",
		Color:     "#239588",
		Version:   "0.2.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"sales"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View checkout links, submissions and the checkout conversion funnel"},
			{Key: PermLinkManage, Description: "Create and revoke checkout links (a link is a bearer secret: whoever holds it can place the order)"},
			{Key: PermSettings, Description: "Change how your checkout pages present your shop: the small \"Powered by Owletly\" line, your shop's details and its terms, refund, privacy and delivery policies"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagVouchers, Description: "Let customers type an owlKEEPER Play voucher code on the checkout page (needs owlKEEPER Play and sales.vouchers)", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionRevokeLink, Title: "Revoke a link", Scope: module.ScopeTenant,
				Description: "Invalidates one checkout link immediately (e.g. it was posted publicly by mistake). A link that already produced an order cannot be revoked.",
				InputSchema: objectSchema([]any{"link_id"}, map[string]any{
					"link_id": map[string]any{"type": "string", "format": "uuid"},
					"reason":  map[string]any{"type": "string", "maxLength": 300},
				})},
			{Key: ActionPurge, Title: "Purge dead links", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Deletes links that expired or were revoked more than N days ago and never produced a submission. Links with a submission are kept as the dispute record. Use dry_run first.",
				InputSchema: objectSchema(nil, map[string]any{
					"older_than_days": map[string]any{"type": "integer", "minimum": 0, "maximum": 3650,
						"description": "Default: the purge_after_days setting (30 when that is 0)."},
					"dry_run": map[string]any{"type": "boolean", "default": false, "description": "Only count what would be deleted."},
				})},
		},
		Publishes: publishedEvents(),
		Consumes:  consumedEvents(),
		Metrics: []string{"checkout_links_issued_total", "checkout_link_opens_total", "checkout_submissions_total",
			"checkout_links_revoked_total", "checkout_links_expired_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides contracts.Links and contracts.ShopperNotices and
// registers the expiry sweep and the device pseudonym's retention.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.Links](d.Ports, ModuleID, linksPort{s: m.svc})
	ports.ProvideAs[contracts.ShopperNotices](d.Ports, ModuleID, linksPort{s: m.svc})
	d.Jobs.Register(JobExpire, m.svc.runExpireJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Register(JobForgetDeviceKeys, m.svc.runForgetDeviceKeys, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Every(JobForgetDeviceKeys, 24*time.Hour) // the device pseudonym's 30 days (beta D6)
	return nil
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
	case ActionRevokeLink:
		var in struct {
			LinkID uuid.UUID `json:"link_id"`
			Reason string    `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		reason := in.Reason
		if reason == "" {
			reason = "ops action"
		}
		l, err := m.svc.RevokeOne(ctx, tenantID, in.LinkID, reason)
		if err != nil {
			return nil, err
		}
		return map[string]any{"link_id": l.ID, "state": l.State(m.deps.Clock.Now()), "revoked_at": l.RevokedAt}, nil
	case ActionPurge:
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
			if days = cfg.PurgeAfterDays; days == 0 {
				days = 30
			}
		}
		n, err := m.svc.Purge(ctx, tenantID, days, in.DryRun)
		if err != nil {
			return nil, err
		}
		key := "deleted"
		if in.DryRun {
			key = "would_delete"
		}
		return map[string]any{key: n, "older_than_days": days, "dry_run": in.DryRun}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker: the database must answer, and the public page needs sales
// (orders) and stock (catalog) behind it; crm is optional. The expiry sweep's last run in this process is
// reported too (degraded when it failed).
func (m *Module) Health(ctx context.Context) module.Health {
	details := map[string]any{}
	if err := m.deps.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	status := module.HealthOK
	has := func(name string, ok bool, needed bool) {
		details[name] = ok
		if needed && !ok {
			status = module.HealthDegraded
		}
	}
	has("orders_port", ports.Has[contracts.Orders](m.deps.Ports), true)
	has("catalog_port", ports.Has[contracts.Catalog](m.deps.Ports), true)
	has("contacts_port", ports.Has[contracts.Contacts](m.deps.Ports), false)
	// the expiry sweep announces dead links (closer's nudge) and purges them; a failing last run is degraded
	sweep, ok := m.svc.sweep.health()
	details["expiry_sweep"] = sweep
	if !ok {
		status = module.HealthDegraded
	}
	return module.Health{Status: status, Details: details}
}
