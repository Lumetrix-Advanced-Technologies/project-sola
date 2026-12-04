// Package live is the "owletly live" module: Facebook / Instagram live selling. Viewers comment a product code
// ("A12 M 2ta"); live parses the comment, locks the stock for a few minutes (Inventory.Reserve), finds or creates
// the viewer in crm, issues a private checkout link (Links.IssueOrderLink) and sends it as a Meta private reply
// (Messenger.ReplyToComment). The checkout order adopts the lock's reservation, so stock is held exactly once
// from the comment to dispatch; an unconverted lock expires and its stock goes back on sale. The live console
// follows a session over Server-Sent Events. See kb/architecture/modules/live.md.
package live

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
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the live module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

var sessionIDInput = map[string]any{"type": "object", "additionalProperties": false, "required": []any{"session_id"},
	"properties": map[string]any{"session_id": map[string]any{"type": "string", "format": "uuid"}}}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "live",
		Name:      "owlLIVE · Live selling",
		Tagline:   "Live-stream selling with timed stock locks",
		Color:     "#2450D3",
		Version:   "0.2.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"stock", "sales", "checkout", "closer"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View live sessions, comments, claims, stats and the live console stream"},
			{Key: PermSessionManage, Description: "Create, start and end live sessions, feature products, claim or release stock locks, simulate comments"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults},
		Flags: []module.FlagSpec{
			{Key: FlagAutoClaim, Description: "Lock stock automatically from claim comments (off: comments are classified and staff claim them by hand)", Default: true},
			{Key: FlagPublicReplies, Description: "Allow public replies under claim comments (also needs the reply_publicly setting)", Default: false},
		},
		Actions: []module.ActionSpec{
			{Key: ActionEndSession, Title: "End live session", Scope: module.ScopeTenant, Dangerous: true,
				Description: "End a live (or cancel a scheduled) session and freeze its stats; release_locked also releases every claim still holding stock.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"session_id"},
					"properties": map[string]any{
						"session_id":     map[string]any{"type": "string", "format": "uuid"},
						"release_locked": map[string]any{"type": "boolean", "description": "release claims still locked (default: the release_on_end setting)"},
					}}},
			{Key: ActionReleaseExpiredClaim, Title: "Release expired claims", Scope: module.ScopeTenant,
				Description: "Expire every locked claim past its expiry (+ grace) and give the stock back; claims whose order adopted the lock are converted instead. Optional session_id narrows it.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false,
					"properties": map[string]any{"session_id": map[string]any{"type": "string", "format": "uuid"}}}},
			{Key: ActionReplayComments, Title: "Replay session comments", Scope: module.ScopeTenant,
				Description: "Re-parse the session's comments that produced no claim (after fixing the code pattern or featured products). On a live session they are processed again (locks, replies to comments never answered); otherwise only re-classified.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"session_id"},
					"properties": map[string]any{
						"session_id": map[string]any{"type": "string", "format": "uuid"},
						"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 5000},
					}}},
		},
		Publishes:    []string{EvSessionStarted, EvSessionEnded, EvLockCreated, EvLockConverted, EvLockExpired, EvLockReleased},
		Consumes:     []string{EvOrderPendingVerification, EvOrderCancelled, EvReservationExpired, EvReservationReleased, EvContactMerged},
		Integrations: []string{"channel.messenger", "channel.instagram"},
		Metrics: []string{"live_comments_total", "live_claims_total", "live_replies_total", "live_webhooks_total",
			"live_stream_connections", "live_lock_latency_seconds"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module. live provides no port: other modules see it through its events.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	m.svc.registerJobs()
	return nil
}

// Routes implements module.Router (/v1/live).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Hooks implements module.HookRouter (/hooks/live).
func (m *Module) Hooks(r chi.Router) { m.hooks(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.svc.subscriptions() }

// RunAction implements module.ActionRunner (input already validated against the schema, audited by the platform).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.BadRequest("tenant_required", "live actions are tenant-scoped")
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionEndSession:
		var in struct {
			SessionID     uuid.UUID `json:"session_id"`
			ReleaseLocked *bool     `json:"release_locked"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.EndSession(ctx, tid, in.SessionID, in.ReleaseLocked)
	case ActionReleaseExpiredClaim:
		var in struct {
			SessionID *uuid.UUID `json:"session_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.sweepExpired(ctx, tid, in.SessionID)
	case ActionReplayComments:
		var in struct {
			SessionID uuid.UUID `json:"session_id"`
			Limit     int       `json:"limit"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.replay(ctx, tid, in.SessionID, in.Limit)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker: provider ports, the expiry pipeline (locked claims overdue by more
// than 10 minutes mean the expiry job is not running) and the comment pipeline (comments pending > 10 minutes).
func (m *Module) Health(ctx context.Context) module.Health {
	s := m.svc
	details := map[string]any{"stream_connections": s.bus.connections()}
	status := module.HealthOK
	need := func(name string, ok bool, critical bool) {
		details[name] = ok
		if !ok {
			if critical {
				status = module.HealthDown
			} else if status == module.HealthOK {
				status = module.HealthDegraded
			}
		}
	}
	_, err := ports.Get[contracts.Catalog](s.d.Ports)
	need("catalog_port", err == nil, true)
	_, err = ports.Get[contracts.Inventory](s.d.Ports)
	need("inventory_port", err == nil, true)
	_, ok := s.links()
	need("links_port", ok, false)
	_, ok = s.messenger()
	need("messenger_port", ok, false)
	_, ok = s.contacts()
	need("contacts_port", ok, false)
	_, ok = s.orders()
	need("orders_port", ok, false)
	_, public := func() (contracts.Messenger, bool) {
		mm, ok := s.messenger()
		if !ok {
			return nil, false
		}
		_, ok = mm.(publicCommentReplier)
		return mm, ok
	}()
	details["public_replies_supported"] = public

	var h healthCounts
	if err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		var err error
		h, err = s.st.healthCounts(ctx, tx, s.now().Add(-10*time.Minute))
		return err
	}); err != nil {
		details["db_error"] = apperr.From(err).Code
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["live_sessions"], details["locked_claims"] = h.LiveSessions, h.LockedClaims
	details["overdue_claims"], details["stale_pending_comments"] = h.OverdueClaims, h.PendingComments
	if (h.OverdueClaims > 0 || h.PendingComments > 0) && status == module.HealthOK {
		status = module.HealthDegraded
	}
	return module.Health{Status: status, Details: details}
}

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	return s.seed(ctx, tenantID)
}
