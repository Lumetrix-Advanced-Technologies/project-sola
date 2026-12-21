package connect

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Automatic supplier orders for trusted suppliers (P2m; NEW-32, D-1114; 2026-12-07). Optional and per supplier: the
// owner lists trusted suppliers on its AliExpress connection (PATCH /connections/{id} {"auto_order_suppliers":
// ["<supplier>"]}; the supplier is the product attribute "supplier" recorded when the offer was imported). When an
// owletly order is ready for dispatch, its lines that come from a trusted supplier's offers are drafted and confirmed
// at once; the place job then places the order on the MERCHANT'S OWN AliExpress account (the connection's
// credentials) where it waits for the merchant's payment. owletly never pays a supplier on a merchant's behalf
// (D-587): the commerce kind has no payment call for supplier orders, and the placed order's status stays "placed"
// until the supplier reports it paid. Every other supplier's order still waits for the owner's confirmation (as
// built). Kill switch: flag connect.sourcing_auto_order.

const (
	EvOrderReadyForDispatch = "sales.order.ready_for_dispatch"
	FlagSourcingAutoOrder   = "connect.sourcing_auto_order"
	autoSourcingActor       = "system:connect (trusted supplier)"
)

// onOrderReadyForSourcing drafts and confirms the supplier orders of trusted suppliers for an order ready to ship.
func (s *service) onOrderReadyForSourcing(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil || !s.d.Flags.Enabled(ctx, e.TenantID, FlagSourcingAutoOrder) {
		return nil
	}
	var p struct {
		OrderID uuid.UUID `json:"order_id"`
		Seeded  bool      `json:"seeded"`
	}
	if err := e.Decode(&p); err != nil || p.OrderID == uuid.Nil || p.Seeded {
		return nil
	}
	var conns []Connection
	if err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		all, err := listConns(ctx, tx, false)
		for _, c := range all {
			if c.Status == StatusActive && len(c.Settings.AutoOrderSuppliers) > 0 && slices.Contains(c.Capabilities, string(commerce.CapSourcing)) {
				conns = append(conns, c)
			}
		}
		return err
	}); err != nil || len(conns) == 0 {
		return err
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return err
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil
	}
	o, err := orders.GetOrder(ctx, e.TenantID, p.OrderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	ctx = audit.WithActor(ctx, audit.System("connect:auto_sourcing"))
	for _, c := range conns {
		var lines []SourcingLine
		for _, l := range o.Lines {
			prod, err := cat.GetProduct(ctx, e.TenantID, l.ProductID)
			if err != nil || prod.Attributes["supplier_offer"] == "" || (prod.Attributes["source"] != "" && prod.Attributes["source"] != c.Platform) {
				continue
			}
			sup := cleanText(prod.Attributes["supplier"], 80)
			if sup == "" || !slices.Contains(c.Settings.AutoOrderSuppliers, sup) {
				continue // not a trusted supplier: the owner confirms it (as built)
			}
			pid := l.ProductID
			lines = append(lines, SourcingLine{ProductID: &pid, OfferID: prod.Attributes["supplier_offer"], VariantID: prod.Attributes["supplier_variant"],
				Quantity: int(max(l.Qty.Whole(), 1)), Supplier: sup})
		}
		if len(lines) == 0 {
			continue
		}
		drafted, err := s.DraftSourcingOrders(ctx, e.TenantID, SourcingDraftInput{ConnectionID: c.ID, OrderID: o.ID, Lines: lines}, autoSourcingActor)
		if err != nil {
			if apperr.HasCode(err, "sourcing_unavailable") || apperr.HasCode(err, "order_not_open") {
				continue
			}
			return err
		}
		for _, d := range drafted {
			if d.Status != "draft" || !slices.Contains(c.Settings.AutoOrderSuppliers, d.Supplier) {
				continue
			}
			if err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET auto=true, updated_at=$2 WHERE id=$1`, d.ID, s.now())
				return err
			}); err != nil {
				return err
			}
			if _, err := s.ConfirmSourcingOrder(ctx, e.TenantID, d.ID, autoSourcingActor); err != nil {
				return err
			}
		}
	}
	return nil
}
