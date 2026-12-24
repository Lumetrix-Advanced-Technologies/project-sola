// Package pos is owlERP POS (public beta, track B3): registers per branch, cash sessions from the opening float to the
// counted cash, counter sales idempotent on the till's client_id, cash paid in and out, and counter returns.
//
// A counter sale is a sales order rung up through contracts.Orders — channel pos, the register's branch, every line
// from the register's warehouse, source.pos_sale_id — and walked to delivered at once, so stock, COGS, revenue and
// VAT post exactly as for every order. Counter payments are record-only (D-587, D-1679): the cashier takes them on the
// merchant's own QR, number or card terminal and records the method and reference against the till and the order;
// Owletly never initiates, holds or settles one, and this package imports no payment or wallet integration
// (TestPosCallsNoPaymentAPI). The merchant's own statement import in books confirms the receipts (the POS day, day.go). Returns go through sales' returns (contracts.OrderReturns) with the
// till's refund paid out through books (contracts.PaymentRefunds).
//
// Layout: domain.go (types, errors, the pure money rules) · settings.go · service.go (registers, sessions, cash
// movements, report) · sell.go (sales and returns) · day.go (the POS day, contracts.POSDays) · receipt.go · http.go
// (/v1/pos) · seed.go · store.go (SQL).
// Module doc: kb/architecture/modules/pos.md.
package pos

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the pos module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "erp",
		Name:      "owlERP · POS",
		Tagline:   "Counter sales per branch, cash sessions and returns",
		Color:     "#228041",
		Version:   "0.1.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"identity", "stock", "sales", "books", "crm"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View registers, sessions, counter sales, receipts and session reports (of your branches)"},
			{Key: PermSell, Description: "Ring up counter sales and look customers up by phone"},
			{Key: PermReturn, Description: "Take a sale back at the counter and pay the refund back the way the customer paid"},
			{Key: PermRegisterManage, Description: "Create, change and archive registers (receipt header and footer, payment methods, selling past the stock)"},
			{Key: PermSessionManage, Description: "Open a session with its float, record cash paid in or out, count the till and close it (the cash over or short is posted to the books)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagNagadCounter, Description: "Record Nagad payments taken on the merchant's own Nagad number at the counter (built, off until decision 3 of the alpha plan, D-1679)", Default: false},
		},
		Publishes: []string{EventSaleRecorded, EventSessionClosed, EventSessionRestated},
		Metrics:   []string{"pos_sales_recorded_total", "pos_sessions_closed_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service and provides contracts.POSDays (ops' tenant page, B5); it resolves
// stock's, sales', books' and crm's ports at call time.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.POSDays](d.Ports, ModuleID, posDays{s: m.svc})
	return nil
}

// Routes implements module.Router (mounted at /v1/pos).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Health implements module.HealthChecker: database reachability and the ports a sale needs.
func (m *Module) Health(ctx context.Context) module.Health {
	d := m.deps
	if d == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	details := map[string]any{
		"branches":     ports.Has[contracts.Branches](d.Ports),
		"orders":       ports.Has[contracts.Orders](d.Ports),
		"returns":      ports.Has[contracts.OrderReturns](d.Ports),
		"invoicing":    ports.Has[contracts.Invoicing](d.Ports),
		"refunds":      ports.Has[contracts.PaymentRefunds](d.Ports),
		"ledger":       ports.Has[contracts.Ledger](d.Ports),
		"inventory":    ports.Has[contracts.Inventory](d.Ports),
		"catalog":      ports.Has[contracts.Catalog](d.Ports),
		"contacts":     ports.Has[contracts.Contacts](d.Ports),
		"workspace":    ports.Has[contracts.Workspace](d.Ports),
		"pricing":      ports.Has[contracts.CounterPricing](d.Ports),    // the POS app's offline catalogue (B4)
		"statements":   ports.Has[contracts.PaymentStatements](d.Ports), // the POS day's confirmed receipts (B5)
		"nagad_note":   "merchant_nagad is recorded only with the flag pos.nagad_counter (off, D-1679)",
		"payment_note": "counter payments are recorded, never initiated (D-587)",
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.DB.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["db"] = "ok"
	for _, k := range []string{"branches", "orders", "invoicing", "inventory", "catalog"} {
		if !details[k].(bool) {
			details["note"] = "a port a counter sale needs is missing (" + k + "): registers cannot sell"
			return module.Health{Status: module.HealthDegraded, Details: details}
		}
	}
	return module.Health{Status: module.HealthOK, Details: details}
}

// Seed implements module.Seeder (demo workspace "Dhaka Threads Ltd."): a register per branch and, on the first, a
// closed session with two counter sales.
func (m *Module) Seed(ctx context.Context, _ *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
