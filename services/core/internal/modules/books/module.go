// Package books is the "owletly books" module: double-entry ledger, chart of accounts, journals, taxes/VAT,
// invoices, credit notes, vendor bills, payments, bank reconciliation, FX and financial reports.
//
// Ledger invariants live in the database (migrations/0002_ledger.sql, ADR-0008): every entry balances at
// COMMIT (deferred constraint trigger), posted entries and lines are immutable (only posted → reversed through
// books.mark_entry_reversed), nothing posts into a locked period. Go validates the same rules first so callers
// get clean problem codes.
//
// Ports provided: contracts.Ledger, contracts.Invoicing, contracts.PaymentRefunds (connect, 2026-12-04), contracts.TaxRegimes (country-locked tax, tax.go),
// contracts.PaymentStatements (pos, public beta B5: the payments a statement line confirmed). Events: event catalog §3.6 (published) and §4
// (consumed). Module doc: kb/architecture/modules/books.md.
package books

import (
	"context"
	"embed"
	"fmt"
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
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the books module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// Actions (manifest).
const (
	ActionLockPeriod      = "books.lock_period"
	ActionReopenPeriod    = "books.reopen_period"
	ActionVerifyIntegrity = "books.verify_ledger_integrity"
	ActionRebuildCache    = "books.rebuild_report_cache"
	ActionProvision       = "books.provision_chart_of_accounts"
)

func dateSchema(desc string) map[string]any {
	return map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`, "description": desc}
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "erp",
		Name:      "owlERP · Books",
		Tagline:   "Double-entry books, VAT and financial reports",
		Color:     "#228041",
		Version:   "0.2.0",
		Tier:      module.TierCore,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View accounts, journals, entries, invoices, payments and statements"},
			{Key: PermJournalPost, Description: "Post and reverse manual journal entries"},
			{Key: PermInvoiceManage, Description: "Create, post and cancel invoices, credit notes and vendor bills"},
			{Key: PermPaymentManage, Description: "Record, allocate, refund and cancel payments; import and reconcile bank statements"},
			{Key: PermReportsRead, Description: "Run financial reports (trial balance, P&L, balance sheet, ledger, ageing, VAT)"},
			{Key: PermSettings, Description: "Manage the chart of accounts, taxes and exchange rates"},
			{Key: PermPeriodLock, Description: "Lock and reopen accounting periods"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagMultiCurrency, Description: "Allow documents and entries in foreign currencies (converted at books.fx_rates)", Default: false},
			{Key: FlagBankReconcilation, Description: "Bank/wallet statement import and reconciliation", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionLockPeriod, Title: "Lock accounting periods", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Hard-lock the books through a date: every period ending on or before it is locked and nothing can be posted on or before it.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"through_date"},
					"properties": map[string]any{"through_date": dateSchema("Last day to lock (YYYY-MM-DD, not in the future)")}}},
			{Key: ActionReopenPeriod, Title: "Reopen accounting periods", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Unlock every period from a date on and move the lock date back (audited; use for corrections only).",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"from_date", "reason"},
					"properties": map[string]any{"from_date": dateSchema("First day to reopen"),
						"reason": map[string]any{"type": "string", "minLength": 3, "maxLength": 500}}}},
			{Key: ActionVerifyIntegrity, Title: "Verify ledger integrity", Scope: module.ScopeTenant,
				Description: "Recompute Σ debit = Σ credit per entry and overall, check reversal links, the balance cache and invoice totals; report anomalies (never changes data).",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false,
					"properties": map[string]any{"from": dateSchema("Only entries on/after"), "to": dateSchema("Only entries on/before")}}},
			{Key: ActionRebuildCache, Title: "Rebuild report cache", Scope: module.ScopeTenant,
				Description: "Recompute books.account_balances from the journal lines and invalidate cached reports.",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false}},
			taxRateActionSpec(), // P2-11 scheduled statutory rate changes (taxrate_switch.go)
			{Key: ActionProvision, Title: "Provision chart of accounts", Scope: module.ScopeTenant,
				Description: "Create the books company and add any missing country-pack accounts, taxes and journals (never changes existing rows).",
				InputSchema: map[string]any{"type": "object", "additionalProperties": false,
					"properties": map[string]any{"company_name": map[string]any{"type": "string", "minLength": 1, "maxLength": 200}}}},
		},
		Publishes: []string{EventInvoiceIssued, EventInvoicePaid, EventCreditNoteIssued, EventPaymentRecorded, EventEntryPosted,
			EventEntryReversed, EventPostingRejected, EventPeriodClosed, EventPeriodReopened, EventFXRateUpdated},
		Consumes: append([]string{EvOrderDispatched, EvOrderDelivered, EvOrderRefused, EvOrderReturned, EvOrderCancelled, EvReturnRefunded, EvStockMoveDone,
			EvPurchaseReceived, EvAdvancePaid, EvAdvanceRefunded, EvAdvanceAllocated, EvParcelReturned, EvParcelSettled, EvCompanyCreated},
			paymentsEvents...),
		Metrics: []string{"books_entries_posted_total", "books_postings_rejected_total", "books_invoices_issued_total", "books_ledger_anomalies"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides the Ledger and Invoicing ports and registers jobs.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	p := &portImpl{s: m.svc}
	ports.ProvideAs[contracts.Ledger](d.Ports, ModuleID, p)
	ports.ProvideAs[contracts.Invoicing](d.Ports, ModuleID, p)
	ports.ProvideAs[contracts.PaymentRefunds](d.Ports, ModuleID, p)    // connect: a channel paid the buyer back (2026-12-04)
	ports.ProvideAs[contracts.OrderCredits](d.Ports, ModuleID, p)      // connect: a channel lowered an invoiced order (2026-12-05)
	ports.ProvideAs[contracts.PaymentStatements](d.Ports, ModuleID, p) // pos: counter receipts a statement confirmed (B5)
	ports.ProvideAs[contracts.TaxRegimes](d.Ports, ModuleID, taxPort{s: m.svc})
	if d.Jobs != nil {
		d.Jobs.Register(JobIntegrityDaily, m.svc.integrityJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
		// P2-11: notices and the switch of scheduled statutory rate changes (taxrate_switch.go)
		d.Jobs.Register(JobTaxRateSwitch, m.svc.runTaxRateSwitch, jobs.WithMaxAttempts(5), jobs.WithTimeout(10*time.Minute))
		d.Jobs.Every(JobTaxRateSwitch, time.Hour)
	}
	return nil
}

// Routes implements module.Router (/v1/books).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.subscriptions() }

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Key == ActionTaxRateChanges { // global
		var in struct {
			Run bool `json:"run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.taxRateChangesAction(ctx, in.Run)
	}
	if call.TenantID == nil {
		return nil, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "books actions are tenant-scoped"))
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionLockPeriod:
		var in struct {
			ThroughDate Date `json:"through_date"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.LockPeriod(ctx, tid, uuid.Nil, in.ThroughDate)
	case ActionReopenPeriod:
		var in struct {
			FromDate Date   `json:"from_date"`
			Reason   string `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.ReopenPeriod(ctx, tid, uuid.Nil, in.FromDate, in.Reason)
	case ActionVerifyIntegrity:
		var in struct {
			From Date `json:"from"`
			To   Date `json:"to"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.VerifyIntegrity(ctx, tid, in.From, in.To)
	case ActionRebuildCache:
		return m.svc.RebuildReportCache(ctx, tid)
	case ActionProvision:
		var in struct {
			CompanyName string `json:"company_name"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.Provision(ctx, tid, in.CompanyName)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker: ports registered, and the last integrity results.
func (m *Module) Health(ctx context.Context) module.Health {
	h := module.Health{Status: module.HealthOK, Details: map[string]any{}}
	if m.svc == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	h.Details["ledger_port"] = ports.Has[contracts.Ledger](m.deps.Ports)
	h.Details["invoicing_port"] = ports.Has[contracts.Invoicing](m.deps.Ports)
	h.Details["tax_regimes"] = taxpack.Builtin().Countries()
	h.Details["tax_data_version"] = taxpack.Version
	m.svc.mu.Lock()
	tenants, anomalies := len(m.svc.integrity), 0
	var last time.Time
	for _, r := range m.svc.integrity {
		anomalies += r.Anomalies
		if r.At.After(last) {
			last = r.At
		}
	}
	m.svc.mu.Unlock()
	h.Details["integrity_checked_tenants"] = tenants
	h.Details["integrity_anomalies"] = anomalies
	if !last.IsZero() {
		h.Details["integrity_last_run"] = last
	}
	if m.deps.DB != nil {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := m.deps.DB.Ping(pctx); err != nil {
			return module.Health{Status: module.HealthDown, Details: map[string]any{"db": err.Error()}}
		}
	}
	if anomalies > 0 {
		h.Status = module.HealthDegraded
		h.Details["hint"] = fmt.Sprintf("run %s and see kb/architecture/modules/books.md §9", ActionVerifyIntegrity)
	}
	return h
}

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
