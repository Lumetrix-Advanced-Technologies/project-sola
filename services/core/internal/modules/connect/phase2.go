package connect

import (
	"context"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Wiring of the alpha's Phase 2 (2026-12-07; alpha-plan §5 P2g-P2n): routes, jobs, flags, ops actions and the event
// subscription the new files need. The behaviour lives in lastunit.go (P2g), settlement_reports.go (P2h),
// privacy_review.go (P2i), policies.go (P2j), woo_verify.go (P2k), channel_stock.go (P2l), autosource.go (P2m) and
// ops_decisions.go (P2n).

func (s *service) registerPhase2Jobs() {
	s.d.Jobs.Register(JobCancelLosing, s.runCancelLosing, jobs.WithMaxAttempts(8), jobs.WithTimeout(2*time.Minute))
}

func (m *Module) phase2Routes(r chi.Router) {
	read, manage := httpx.Require(PermRead), httpx.Require(PermManage)
	// P2g: the last unit and safety buffers
	r.With(read).Get("/last-unit", httpx.H(m.listLastUnit))
	r.With(manage).Post("/last-unit/{id}/approve", httpx.H(m.decideLastUnit(true)))
	r.With(manage).Post("/last-unit/{id}/keep", httpx.H(m.decideLastUnit(false)))
	r.With(read).Get("/products/{product_id}/safety-buffer", httpx.H(m.getSafetyBuffer))
	r.With(manage).Put("/products/{product_id}/safety-buffer", httpx.H(m.putSafetyBuffer))
	// P2h: settlement reports and the reconciliation queue
	r.With(manage).Post("/connections/{id}/settlements/import", httpx.H(m.importSettlementCSV))
	r.With(read).Get("/connections/{id}/settlements", httpx.H(m.listSettlementImports))
	r.With(manage).Post("/settlements/{id}/rerun", httpx.H(m.rerunSettlement))
	r.With(read).Get("/reconciliation", httpx.H(m.listReconciliation))
	r.With(manage).Post("/reconciliation/{id}/accept", httpx.H(m.resolveReconciliation("accept")))
	r.With(manage).Post("/reconciliation/{id}/ignore", httpx.H(m.resolveReconciliation("ignore")))
	r.With(manage).Post("/reconciliation/{id}/retry", httpx.H(m.resolveReconciliation("retry")))
	// P2k: "assist me"
	m.assistRoutes(r)
	// P2l: channel-held stock
	r.With(read).Get("/connections/{id}/channel-stock", httpx.H(m.getChannelStock))
	r.With(manage).Post("/connections/{id}/channel-stock/refresh", httpx.H(m.refreshChannelStock))
	r.With(manage).Put("/links/{id}/channel-stock", httpx.H(m.putChannelStock))
	r.With(read).Get("/links/{id}/channel-stock/history", httpx.H(m.channelStockHistory))
}

func phase2Flags() []module.FlagSpec {
	return []module.FlagSpec{
		{Key: FlagLastUnitAutoCancel, Default: true,
			Description: "Cancel the order that lost the last unit automatically on the channels listed in last_unit_auto_cancel (no seller penalty there). Off: every losing order waits for the owner's approval (NEW-10)."},
		{Key: FlagSettlementReports, Default: true,
			Description: "Pull gateways' settlement reports from adapters that offer them and book what matches (NEW-12). Off: reports come only from the owner's CSV imports."},
		{Key: FlagSourcingAutoOrder, Default: true,
			Description: "Place supplier orders automatically for the suppliers an owner trusts (auto_order_suppliers on its AliExpress connection), on the owner's own account; Owletly never pays a supplier. Off: every supplier order waits for the owner's confirmation (NEW-32)."},
	}
}

func phase2ActionSpecs() []module.ActionSpec {
	reason := map[string]any{"type": "string", "minLength": 3, "maxLength": 300}
	return []module.ActionSpec{
		{Key: ActionAllowAccountMove, Title: "Allow moving a connection to another account", Scope: module.ScopeTenant, Dangerous: true,
			Description: "NEW-35: for hours (default 24, at most 72) the owner's reconnect of this connection may sign in to ANOTHER account of the same platform (a store sold or re-registered). The connection keeps its id, listings, orders, payouts and books; the old account is kept as moved_from_account. Audited; the owner is told.",
			InputSchema: objectSchema([]any{"connection_id", "reason"}, map[string]any{"connection_id": uuidProp, "reason": reason,
				"hours": map[string]any{"type": "integer", "minimum": 1, "maximum": maxMoveHours}})},
		{Key: ActionListAssist, Title: "List 'assist me' requests", Scope: module.ScopeGlobal,
			Description: "NEW-22: merchants' requests for help connecting a shop, across workspaces (ids, platform, status, times; open the workspace's request with connect.handle_assist_request).",
			InputSchema: objectSchema(nil, map[string]any{"status": map[string]any{"type": "string", "enum": []any{"", assistOpen, assistInProgress, assistDone, assistCancelled}}})},
		{Key: ActionListReconciliation, Title: "List settlement reconciliation items", Scope: module.ScopeGlobal,
			Description: "NEW-12: settlement report lines Owletly could not book, across workspaces (ids, platform, reason, amounts in minor units, times; open by default). The workspace's owner or accountant accepts, ignores or retries them in the console.",
			InputSchema: objectSchema(nil, map[string]any{"status": map[string]any{"type": "string", "enum": []any{"", reconOpen, reconAccepted, reconIgnored, reconResolved}}})},
		{Key: ActionListDismissRequests, Title: "List owners' dismissal requests", Scope: module.ScopeGlobal,
			Description: "NEW-33: failed imports whose owner asked to dismiss them while the channel may already have paid the order out, across workspaces (ids, platform, order, who asked, why, when). Decide each with connect.dismiss_import.",
			InputSchema: objectSchema(nil, map[string]any{})},
		{Key: ActionHandleAssist, Title: "Work an 'assist me' request", Scope: module.ScopeTenant,
			Description: "NEW-22: move a merchant's request to in_progress, done or cancelled with a note the merchant sees (and is told). To connect a WooCommerce shop for them by hand, switch the workspace's woocommerce_shop_code setting off for the session.",
			InputSchema: objectSchema([]any{"request_id", "status", "note"}, map[string]any{"request_id": uuidProp,
				"status": map[string]any{"type": "string", "enum": []any{assistInProgress, assistDone, assistCancelled}},
				"note":   map[string]any{"type": "string", "minLength": 3, "maxLength": 1000}})},
	}
}

// phase2Action runs the Phase 2 ops actions (handled=false: not one of them).
func (m *Module) phase2Action(ctx context.Context, call module.ActionCall) (any, bool, error) {
	switch call.Key {
	case ActionAllowAccountMove, ActionListAssist, ActionHandleAssist, ActionListReconciliation, ActionListDismissRequests:
	default:
		return nil, false, nil
	}
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	var in struct {
		ConnectionID uuid.UUID `json:"connection_id"`
		RequestID    uuid.UUID `json:"request_id"`
		Reason       string    `json:"reason"`
		Hours        int       `json:"hours"`
		Status       string    `json:"status"`
		Note         string    `json:"note"`
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, true, apperr.Invalid("invalid input: " + err.Error())
	}
	switch call.Key {
	case ActionListAssist:
		rows, err := m.svc.opsAssistRows(ctx, in.Status)
		return map[string]any{"data": rows}, true, err
	case ActionListReconciliation:
		status := in.Status
		if status == "" {
			status = reconOpen
		}
		rows, err := m.svc.opsReconRows(ctx, status)
		return map[string]any{"data": rows}, true, err
	case ActionListDismissRequests:
		rows, err := m.svc.opsDismissRequests(ctx)
		return map[string]any{"data": rows}, true, err
	}
	if call.TenantID == nil {
		return nil, true, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	switch call.Key {
	case ActionAllowAccountMove:
		c, err := m.svc.AllowAccountMove(ctx, *call.TenantID, in.ConnectionID, in.Reason, in.Hours)
		return c, true, err
	default:
		v, err := m.svc.UpdateAssist(ctx, *call.TenantID, in.RequestID, in.Status, in.Note, true)
		return v, true, err
	}
}

func (m *Module) phase2Subscriptions() []events.Subscription {
	return []events.Subscription{{Name: "auto_sourcing", Types: []string{EvOrderReadyForDispatch}, Handler: m.svc.onOrderReadyForSourcing}}
}

// --- ops queues across workspaces (money review 2026-12-08) -----------------------------------------------------

const (
	ActionListReconciliation  = "connect.list_reconciliation_items"
	ActionListDismissRequests = "connect.list_dismiss_requests"
)

// OpsReconRow is a reconciliation item as ops sees it across workspaces (no report text).
type OpsReconRow struct {
	ID              uuid.UUID   `json:"id"`
	TenantID        uuid.UUID   `json:"tenant_id"`
	ConnectionID    uuid.UUID   `json:"connection_id"`
	Platform        string      `json:"platform"`
	ImportID        uuid.UUID   `json:"import_id"`
	ExternalOrderID string      `json:"external_order_id,omitempty"`
	Reason          string      `json:"reason" ts:"'already_settled' | 'amount_mismatch' | 'currency_mismatch' | 'no_order' | 'not_collected' | 'refund_unrecorded' | 'unknown_line'"`
	GrossMinor      int64       `json:"gross_minor"`
	FeeMinor        int64       `json:"fee_minor"`
	RefundMinor     int64       `json:"refund_minor"`
	ExpectedMinor   *int64      `json:"expected_minor,omitempty"`
	Currency        string      `json:"currency"`
	Status          reconStatus `json:"status"`
	Attempts        int         `json:"attempts"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// opsReconRows lists reconciliation items across workspaces (oldest first, at most 500).
func (s *service) opsReconRows(ctx context.Context, status string) ([]OpsReconRow, error) {
	out := []OpsReconRow{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, tenant_id, connection_id, platform, import_id, external_order_id, reason, gross_minor,
			fee_minor, refund_minor, expected_minor, currency, status, attempts, created_at, updated_at FROM connect.recon_rows($1, 500)`, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r OpsReconRow
			if err := rows.Scan(&r.ID, &r.TenantID, &r.ConnectionID, &r.Platform, &r.ImportID, &r.ExternalOrderID, &r.Reason, &r.GrossMinor,
				&r.FeeMinor, &r.RefundMinor, &r.ExpectedMinor, &r.Currency, &r.Status, &r.Attempts, &r.CreatedAt, &r.UpdatedAt); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// OpsDismissRequest is an owner's open request to dismiss a failed import only ops may dismiss (NEW-33).
type OpsDismissRequest struct {
	LinkID            uuid.UUID `json:"link_id"`
	TenantID          uuid.UUID `json:"tenant_id"`
	ConnectionID      uuid.UUID `json:"connection_id"`
	Platform          string    `json:"platform"`
	ExternalOrderID   string    `json:"external_order_id"`
	ExternalNumber    string    `json:"external_number,omitempty"`
	PlatformCollected bool      `json:"platform_collected"`
	RequestedAt       time.Time `json:"requested_at"`
	RequestedBy       string    `json:"requested_by"`
	Reason            string    `json:"reason"`
}

// opsDismissRequests lists open dismissal requests across workspaces (oldest first, at most 500).
func (s *service) opsDismissRequests(ctx context.Context) ([]OpsDismissRequest, error) {
	out := []OpsDismissRequest{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT link_id, tenant_id, connection_id, platform, external_order_id, external_number,
			platform_collected, requested_at, requested_by, request_reason FROM connect.dismiss_request_rows(500)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r OpsDismissRequest
			if err := rows.Scan(&r.LinkID, &r.TenantID, &r.ConnectionID, &r.Platform, &r.ExternalOrderID, &r.ExternalNumber,
				&r.PlatformCollected, &r.RequestedAt, &r.RequestedBy, &r.Reason); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
