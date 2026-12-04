package stock

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Consumed event types (event-catalog §4).
const (
	EvtIdentityTenantCreated = "identity.tenant.created"
	EvtOpsTenantCreated      = "ops.tenant.created"
	EvtOrderCancelled        = "sales.order.cancelled"
	EvtOrderRefused          = "sales.order.refused"
	EvtOrderReturned         = "sales.order.returned"
)

func (m *Module) subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "provision_tenant", Types: []string{EvtIdentityTenantCreated, EvtOpsTenantCreated}, Handler: m.svc.onTenantCreated},
		{Name: "release_or_rereserve", Types: []string{EvtOrderCancelled}, Handler: m.svc.onOrderCancelled},
		{Name: "return_on_refusal", Types: []string{EvtOrderRefused, EvtOrderReturned}, Handler: m.svc.onOrderReturned},
		{Name: "restock_return", Types: []string{EvtReturnReceived}, Handler: m.svc.onReturnReceived},
	}
}

// onTenantCreated provisions the default warehouse, its stock location and the virtual locations (idempotent).
func (s *service) onTenantCreated(ctx context.Context, e events.Event) error {
	tid := e.TenantID
	var data struct {
		TenantID *uuid.UUID `json:"tenant_id"`
	}
	if err := e.Decode(&data); err != nil {
		return events.Permanent(err)
	}
	if tid == uuid.Nil && data.TenantID != nil {
		tid = *data.TenantID
	}
	if tid == uuid.Nil {
		return events.Permanent(fmt.Errorf("stock: %s without tenant", e.Type))
	}
	return s.provisionTenant(ctx, tid)
}

// orderEventData is the slice of a sales.order.* payload stock needs.
type orderEventData struct {
	OrderID        uuid.UUID `json:"order_id"`
	ReservationRef *string   `json:"reservation_ref"`
	RefusalReason  *string   `json:"refusal_reason"`
	ReturnReason   *string   `json:"return_reason"`
	Reason         *string   `json:"reason"` // sales.order.returned / cancelled carry "reason" (event catalog §3.5)
	CancelReason   *string   `json:"cancel_reason"`
}

// onOrderCancelled releases the order's reservation if sales has not already (belt and braces; the primary path
// is the Inventory port). Committed / unknown reservations are left alone.
func (s *service) onOrderCancelled(ctx context.Context, e events.Event) error {
	var d orderEventData
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	if d.ReservationRef == nil || strings.TrimSpace(*d.ReservationRef) == "" {
		return nil
	}
	_, err := s.Release(ctx, e.TenantID, *d.ReservationRef, "order_cancelled")
	if err != nil && (apperr.IsNotFound(err) || apperr.HasCode(err, "reservation_not_active")) {
		return nil
	}
	return err
}

// onOrderReturned books the dispatched goods back into stock when the customer refused or returned the parcel
// (setting auto_return_on_refusal), once per reservation.
func (s *service) onOrderReturned(ctx context.Context, e events.Event) error {
	var d orderEventData
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	if d.ReservationRef == nil || strings.TrimSpace(*d.ReservationRef) == "" {
		return nil
	}
	cfg, err := s.settings(ctx, e.TenantID)
	if err != nil {
		return err
	}
	if !cfg.AutoReturnOnRefusal {
		return nil
	}
	reason := strings.TrimPrefix(e.Type, "sales.order.")
	for _, r := range []*string{d.RefusalReason, d.ReturnReason, d.Reason} {
		if r != nil && strings.TrimSpace(*r) != "" {
			reason += ": " + strings.TrimSpace(*r)
			break
		}
	}
	reason = truncateRunes(reason, 2000) // operations.note ≤ 2000 characters
	_, err = s.returnReservation(ctx, e.TenantID, *d.ReservationRef, reason)
	return err
}
