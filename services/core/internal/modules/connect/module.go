// Package connect is owletly connect (ADR-0025, D-739..D-746): one cockpit over every store, marketplace and catalog
// a small business sells on. Shown as "owletly connect" → Apps & channels (owletly parent family).
//
// connect owns:
//   - connections (tenant ↔ platform account) and their credentials, sealed by platform/vault (never returned,
//     logged or published);
//   - the consent flows: OAuth 2.0 / 2.1 + PKCE through the commerce kind's Authorizer, the public callback
//     /public/v1/connect/oauth/callback (state hashed, single use, 15 minutes) and the simulator's TEST consent page;
//   - listing links (owletly product/variant ↔ channel variant) with per-link buffer, cap and pause, auto-matched by
//     SKU then barcode, with title proposals the owner confirms;
//   - the sync engine on SKIP LOCKED jobs (sync.go): orders pull + webhooks → contracts.Orders.ImportOrder,
//     debounced inventory push (owletly always leads stock), catalog push / pull, payouts → books through a clearing
//     account per connection, the oversell guard, rate-limit aware backoff, dead letters and replay;
//   - the webhook inbox /hooks/connect/{platform} (verify on the raw body, then a job pulls the object).
//
// It reaches stock, sales, crm (through sales) and books only through internal/contracts. Live adapters live in
// internal/integrations/commerce (one file per platform); every platform runs on the simulator by default.
//
// Extension points for the next engineers: meta.go (Meta connect), open_platform.go (outbound webhooks, MCP),
// listing_ai.go (AI listing writer); migrations 0002_* (open platform) and 0003_* (Meta) are reserved.
//
// Module doc: kb/architecture/modules/connect.md.
package connect

import (
	"context"
	"embed"
	"io/fs"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ModuleID is the module id (schema, URL prefix, event and permission namespace).
const ModuleID = "connect"

// Module is owletly connect.
type Module struct {
	d   *module.Deps
	svc *service
	op  *openPlatform // open_platform.go: outbound webhooks, MCP, listing writer
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

func publishedEvents() []string {
	return []string{contracts.EventConnectConnected, contracts.EventConnectDisconnected, contracts.EventConnectPaused,
		contracts.EventConnectResumed, contracts.EventConnectErrored, contracts.EventConnectOrderImport, contracts.EventConnectListingLink,
		contracts.EventConnectListingPause, contracts.EventConnectListingResum, contracts.EventConnectOversell,
		contracts.EventConnectSyncFailed, contracts.EventConnectPayout, contracts.EventConnectPayoutReversed, contracts.EventConnectPushFailed,
		contracts.EventConnectPrivacy, contracts.EventConnectSourcing, contracts.EventConnectShipmentReady, contracts.EventConnectListingDraftApproved}
}

func platformFlags(liveDefault bool) []module.FlagSpec {
	var out []module.FlagSpec
	for _, p := range commerce.Profiles() {
		out = append(out, module.FlagSpec{Key: flagKey(p.Platform), Default: liveDefault,
			Description: "Kill switch / live gate for " + p.Name + ": off = new connections are refused and every sync of its connections pauses (cursors kept). On by default in simulator mode; in live mode off until the platform's gate is cleared (" + p.LiveGate + ") and an operator switches it on."})
	}
	return out
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	integrations := []string{}
	for _, p := range commerce.PlatformNames() {
		integrations = append(integrations, "commerce."+p)
	}
	return module.Manifest{
		ID:      ModuleID,
		Product: "owletly",
		Name:    "Owletly connect",
		Tagline: "Apps & channels: every store, marketplace and catalog you sell on, run from one place",
		Color:   "#0E2E32", // the owletly product's colour, like identity, ops, payments and billing (D-662)
		Version: "0.6.0",
		Tier:    module.TierSuite,
		// stock, sales and books first: their ports are resolved lazily, but the demo seed needs their data
		DependsOn: []string{"identity", "stock", "sales", "books"},
		Permissions: append([]module.Permission{
			{Key: PermRead, Description: "See connected channels, listing links, sync runs, imported orders, payouts and oversell alerts"},
			{Key: PermManage, Description: "Connect and disconnect channels, change their settings, link and publish listings, sync now, source products"},
		}, m.openPlatformPermissions()...),
		Settings:     module.SettingsOf[Settings](settings.Include[openSettings]()),
		Flags:        append(append(platformFlags(true), openPlatformFlags()...), phase2Flags()...),
		Actions:      append(append(actionSpecs(), openPlatformActions()...), phase2ActionSpecs()...),
		Publishes:    append(publishedEvents(), openPlatformEvents()...),
		Consumes:     uniqueStrings(append(append(consumedEvents(), openPlatformConsumes()...), EvOrderReadyForDispatch)),
		Integrations: integrations,
		Metrics:      []string{},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.d = d
	m.svc = newService(d)
	if !d.Config.Simulated() { // live mode: every platform starts off until its gate is cleared (ADR-0025 §7)
		for _, f := range platformFlags(false) {
			d.Flags.Register(flags.Def{Key: f.Key, Module: ModuleID, Description: f.Description, Default: false})
		}
	}
	ports.ProvideAs[contracts.MetaApp](d.Ports, ModuleID, metaAppPort{s: m.svc})
	ports.ProvideAs[contracts.MetaCatalogReview](d.Ports, ModuleID, metaCatalogReviewPort{s: m.svc})
	ports.ProvideAs[contracts.ConnectOps](d.Ports, ModuleID, opsPort{s: m.svc})
	ports.ProvideAs[contracts.ListingTrainingSource](d.Ports, ModuleID, trainingPort{s: m.svc}) // ops: the training export (beta D5)
	ports.ProvideAs[contracts.ConnectPolicies](d.Ports, ModuleID, policiesPort{s: m.svc})
	m.svc.registerJobs()
	m.openPlatformInit(d)
	return nil
}

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription {
	return append(append(m.subscriptions(), m.openPlatformSubscriptions()...), m.phase2Subscriptions()...)
}

// Start implements module.Starter (the open platform's loops, when it has any).
func (m *Module) Start(ctx context.Context) error { return m.openPlatformStart(ctx) }

// uniqueStrings keeps the first occurrence of each value, in order: the sync engine and the open platform
// subscribe to some of the same event types, and the manifest lists each type once.
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
