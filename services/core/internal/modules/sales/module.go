// Package sales is the "owletly sales" module (product: owletly closer): quotes,
// orders, the binding order state machine (contract §7), returns and the
// sales dashboard. It provides contracts.Orders.
//
// Layout: domain.go (types, constants, errors) · settings.go (manifest
// settings) · pricing.go (pure pricing) · service.go (create/quote/edit/
// confirm) · transitions.go (state machine side effects) · returns.go ·
// events.go (payloads + consumers) · jobs.go (stale sweep, stats) ·
// port.go (contracts.Orders) · http.go (/v1/sales) · seed.go (demo data) ·
// store.go (SQL). Module doc: kb/architecture/modules/sales.md.
package sales

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the sales module.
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

// statusEnum lists every order status (JSON Schema enum).
func statusEnum() []any {
	out := make([]any, len(contracts.OrderStatuses))
	for i, s := range contracts.OrderStatuses {
		out[i] = string(s)
	}
	return out
}

// publishedEvents is Manifest.Publishes: one sales.order.<status> per status
// entered (D-047) plus created/amended/tracking_attached and the return events.
func publishedEvents() []string {
	out := []string{EventOrderCreated}
	for _, s := range contracts.OrderStatuses {
		if s == contracts.StatusDraft {
			continue // a draft is "created", never re-entered
		}
		out = append(out, s.EventType())
	}
	return append(out, EventOrderAmended, EventOrderTrackingAttach,
		EventReturnRequested, EventReturnReceived, EventReturnRefunded, EventReturnRejected)
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · Sales",
		Tagline:   "Quote to order to invoice",
		Color:     "#239588",
		Version:   "0.2.0",
		Tier:      module.TierCore,
		DependsOn: []string{"stock", "books", "crm"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View orders, returns and the sales dashboard"},
			{Key: PermOrderManage, Description: "Create, price, edit, confirm and cancel orders"},
			{Key: PermOrderTransition, Description: "Move orders through the lifecycle (verify, dispatch, deliver, refuse) and attach tracking"},
			{Key: PermReturnManage, Description: "Create and process returns (receive, refund, reject)"},
			{Key: PermSettings, Description: "Set how your shop charges shipping outside Bangladesh (flat rate, free-shipping threshold, pickup, countries)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagReturns, Description: "Customer returns (RMA) on delivered orders", Default: true},
			{Key: FlagVouchers, Description: "Accept owlKEEPER Play voucher codes on orders (needs owlKEEPER Play)", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionCancelStale, Title: "Cancel stale orders",
				Description: "Cancels orders still unverified after auto_cancel_unverified_hours and abandoned drafts (never orders with money paid). Also runs hourly per workspace.",
				Scope:       module.ScopeTenant,
				InputSchema: objectSchema(nil, map[string]any{
					"dry_run":          map[string]any{"type": "boolean", "default": false, "description": "Only list what would be cancelled"},
					"older_than_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 8760, "description": "Override auto_cancel_unverified_hours for this run"},
				})},
			{Key: ActionRecalculate, Title: "Recalculate an order",
				Description: "Re-prices a draft from the catalog, or re-applies current delivery/VAT settings to a not-yet-dispatched order. Emits sales.order.amended when totals change.",
				Scope:       module.ScopeTenant,
				InputSchema: objectSchema([]any{"order_id"}, map[string]any{
					"order_id": map[string]any{"type": "string", "format": "uuid"},
				})},
			{Key: ActionForceTransition, Title: "Force an order status",
				Description: "Moves an order to any status, bypassing the state machine (stock side effects are best effort). Audited and evented like a normal transition. Use to repair stuck orders.",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: objectSchema([]any{"order_id", "to", "reason"}, map[string]any{
					"order_id": map[string]any{"type": "string", "format": "uuid"},
					"to":       map[string]any{"type": "string", "enum": statusEnum()},
					"reason":   map[string]any{"type": "string", "minLength": 3, "maxLength": 500},
				})},
		},
		Publishes: publishedEvents(),
		Consumes: append([]string{EvBooksInvoiceIssued, EvBooksPaymentRecorded, EvShieldAdvancePaid, EvShieldAdvanceAllocate, EvShieldAdvanceExpired, EvShieldParcelStatus,
			EvShieldAssessment, EvStockReservationExpir, EvCRMContactMerged, EvCRMContactArchived, EvOpsModuleEnabled, EvOpsModuleDisabled},
			paymentEvents...),
		Metrics: []string{"sales_orders_created_total", "sales_order_transitions_total", "sales_stale_orders_cancelled_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides contracts.Orders
// and registers the stale-order sweep job.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.Orders](d.Ports, ModuleID, ordersPort{s: m.svc})
	ports.ProvideAs[contracts.OrderRedaction](d.Ports, ModuleID, redactionPort{s: m.svc})
	ports.ProvideAs[contracts.MarketplaceOrderReducer](d.Ports, ModuleID, reducerPort{s: m.svc})            // connect: a channel lowered an order (2026-12-05)
	ports.ProvideAs[contracts.MarketplaceReservations](d.Ports, ModuleID, marketplaceReservePort{s: m.svc}) // connect: the last unit's tie-break winner (P2g)
	ports.ProvideAs[contracts.OrderDelivery](d.Ports, ModuleID, ordersPort{s: m.svc})                       // shield: the parcel's COD at delivery (BUG-1010)
	ports.ProvideAs[contracts.Shipping](d.Ports, ModuleID, shippingPort{s: m.svc})                          // checkout: the delivery policy (BUG-0490)
	ports.ProvideAs[contracts.OrderReturns](d.Ports, ModuleID, returnsPort{s: m.svc})                       // pos: returns at the counter (B3)
	ports.ProvideAs[contracts.CounterPricing](d.Ports, ModuleID, ordersPort{s: m.svc})                      // pos: a till prices offline (B4)
	ports.ProvideAs[contracts.OrderTrainingSource](d.Ports, ModuleID, trainingPort{s: m.svc})               // ops: the training export (D5)
	d.Jobs.Register(JobStaleSweep, m.svc.runSweepJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobRefundOnline, m.svc.runRefundOnlineJob, jobs.WithMaxAttempts(refundOnlineAttempts), jobs.WithTimeout(2*time.Minute))
	return nil
}

// Routes implements module.Router (mounted at /v1/sales).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.subscriptions() }

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "sales actions are tenant-scoped"))
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionCancelStale:
		var in struct {
			DryRun         bool `json:"dry_run"`
			OlderThanHours int  `json:"older_than_hours"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.sweepStale(ctx, tid, in.DryRun, in.OlderThanHours)
	case ActionRecalculate:
		var in struct {
			OrderID uuid.UUID `json:"order_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.recalculate(ctx, tid, in.OrderID)
	case ActionForceTransition:
		var in struct {
			OrderID uuid.UUID             `json:"order_id"`
			To      contracts.OrderStatus `json:"to"`
			Reason  string                `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		o, err := m.svc.transition(ctx, tid, in.OrderID, in.To, in.Reason, transitionOpts{Force: true})
		if err != nil {
			return nil, err
		}
		return map[string]any{"order_id": o.ID, "number": o.Number, "status": o.Status, "version": o.Version}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker. Health has no tenant, and sales
// tables are tenant-scoped (forced RLS), so it reports infrastructure and
// port availability rather than tenant counts.
func (m *Module) Health(ctx context.Context) module.Health {
	d := m.deps
	if d == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	details := map[string]any{
		"catalog":   ports.Has[contracts.Catalog](d.Ports),
		"inventory": ports.Has[contracts.Inventory](d.Ports),
		"contacts":  ports.Has[contracts.Contacts](d.Ports),
		"vouchers":  ports.Has[contracts.Vouchers](d.Ports),
		"risk":      ports.Has[contracts.Risk](d.Ports),
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.DB.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["db"] = "ok"
	if !details["catalog"].(bool) || !details["inventory"].(bool) {
		details["note"] = "owlERP Stock ports missing: orders cannot be priced or reserved"
		return module.Health{Status: module.HealthDegraded, Details: details}
	}
	return module.Health{Status: module.HealthOK, Details: details}
}

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
