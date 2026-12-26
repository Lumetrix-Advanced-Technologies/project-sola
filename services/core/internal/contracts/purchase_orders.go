// Owned by module stock. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// PurchaseOrderState is one of the constants below.
type PurchaseOrderState = string

// Purchase order states (stock.purchase_orders.state).
const (
	POStateDraft     PurchaseOrderState = "draft"
	POStateSent      PurchaseOrderState = "sent"
	POStateReceived  PurchaseOrderState = "received"
	POStateCancelled PurchaseOrderState = "cancelled"
)

// POOriginReorder marks a purchase order stock's reorder rules drafted (the other origin is "manual").
const POOriginReorder = "reorder"

// PurchaseOrderSnapshot is a purchase order as stock holds it, without its lines. BranchID is the branch of the
// warehouse it is received into (warehouses.branch_id, NOT NULL since stock 0003), so a PO always belongs to a branch.
type PurchaseOrderSnapshot struct {
	ID          uuid.UUID `json:"id"`
	Number      string    `json:"number"`
	State       string    `json:"state"`
	Origin      string    `json:"origin"`
	WarehouseID uuid.UUID `json:"warehouse_id"`
	BranchID    uuid.UUID `json:"branch_id"`
	Currency    string    `json:"currency"`
	TotalMinor  int64     `json:"total_minor"`
}

// ErrPurchaseOrderNotFound is the sentinel for unknown purchase order ids (404).
var ErrPurchaseOrderNotFound = apperr.NotFound("purchase_order", nil)

// PurchaseOrders is provided by stock (public beta, track C9 review, 2026-12-25; additive): a read of one purchase
// order in the tenant's own transaction. pilot's reorder rule weighs a reorder PO in its own branch through it, never
// from the event's copy.
type PurchaseOrders interface {
	// GetPurchaseOrder returns the purchase order, or ErrPurchaseOrderNotFound (another workspace's id included).
	GetPurchaseOrder(ctx context.Context, tenantID, id uuid.UUID) (PurchaseOrderSnapshot, error)
}
