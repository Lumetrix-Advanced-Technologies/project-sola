// Owned by module stock. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ReservationState is one of the reservation statuses below.
type ReservationState = string

// Reservation statuses.
const (
	ReservationActive    ReservationState = "active"
	ReservationCommitted ReservationState = "committed" // turned into an outgoing stock move
	ReservationReleased  ReservationState = "released"
	ReservationExpired   ReservationState = "expired" // TTL elapsed (live-stream timed locks)
)

// ReserveDefaultTTL asks stock to apply the tenant's reservation_ttl_minutes
// setting (ReserveRequest.TTL 0 still means "no expiry").
const ReserveDefaultTTL time.Duration = -1

// ReserveLine is one product to hold.
type ReserveLine struct {
	ProductID   uuid.UUID  `json:"product_id"`
	WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"` // nil = stock chooses (default warehouse first)
	Qty         qty.Qty    `json:"qty"`
}

// ReserveRequest holds stock for an order/cart. Ref is the idempotency key
// (e.g. the order id or "live:<session>:<comment>"): reserving an existing
// active Ref returns the existing reservation. TTL 0 = no expiry.
type ReserveRequest struct {
	Ref   string        `json:"ref"`
	Lines []ReserveLine `json:"lines"`
	TTL   time.Duration `json:"ttl"`
	// AllowNegative holds what the stock cannot cover anyway (the quant goes below zero at the commit), as the tenant's
	// allow_negative_stock setting does for every reservation: a POS register that sells past its stock (owlERP POS,
	// pos.registers.allow_negative; the sale is flagged oversold to the manager, D-1680). Added 2026-12-25 by stock
	// (public beta, track B3; additive).
	AllowNegative bool `json:"allow_negative,omitempty"`
}

// ReservedLine is the resolved allocation.
type ReservedLine struct {
	ProductID   uuid.UUID `json:"product_id"`
	WarehouseID uuid.UUID `json:"warehouse_id"`
	Qty         qty.Qty   `json:"qty"`
}

// Reservation is a stock hold.
type Reservation struct {
	ID        uuid.UUID      `json:"id"`
	Ref       string         `json:"ref"`
	Status    string         `json:"status"`
	Lines     []ReservedLine `json:"lines"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// ErrInsufficientStock is the sentinel when a reservation cannot be met (422).
var ErrInsufficientStock = apperr.Unprocessable("insufficient_stock", "not enough stock available")

// ErrReservationNotFound is the sentinel for unknown refs (404).
var ErrReservationNotFound = apperr.NotFound("reservation", nil)

// ErrReservationNotActive is returned when an operation needs an active
// reservation (e.g. re-reserving a committed ref) (409).
var ErrReservationNotActive = apperr.Conflict("reservation_not_active", "reservation is not active")

// ErrReservationExpired is returned by Commit when the reservation's TTL elapsed before dispatch (409).
// Callers treating "not active" generically should accept both codes.
var ErrReservationExpired = apperr.Conflict("reservation_expired", "reservation expired before it was committed")

// Inventory is provided by stock.
type Inventory interface {
	// Reserve is all-or-nothing: either every line is held or ErrInsufficientStock.
	Reserve(ctx context.Context, tenantID uuid.UUID, req ReserveRequest) (Reservation, error)
	// Release frees an active reservation (idempotent).
	Release(ctx context.Context, tenantID uuid.UUID, ref string) error
	// Commit turns the reservation into an outgoing stock move (on dispatch). Idempotent.
	Commit(ctx context.Context, tenantID uuid.UUID, ref string) error
	// Available is on-hand minus reserved; warehouseID nil = all warehouses.
	Available(ctx context.Context, tenantID, productID uuid.UUID, warehouseID *uuid.UUID) (qty.Qty, error)

	// Added by stock (additive).

	// GetReservation returns the reservation for ref (any status) or ErrReservationNotFound.
	GetReservation(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error)

	// AvailableMany is Available for several products read in ONE snapshot (warehouseID nil = all warehouses);
	// unknown products are absent from the map. Added 2026-12-04 by stock for connect's inventory push (additive).
	AvailableMany(ctx context.Context, tenantID uuid.UUID, productIDs []uuid.UUID, warehouseID *uuid.UUID) (map[uuid.UUID]qty.Qty, error)
}

// ReservationExpirer is implemented by stock's Inventory (optional: callers type-assert it, so Inventory fakes keep
// compiling). ExpireReservation ends an ACTIVE reservation as expired (reason ttl_elapsed, event
// stock.reservation.expired) on behalf of the owner of its lifetime: a live lock whose time ran out ends exactly as
// stock's own TTL expiry would have ended it, whichever of the two runs first (BUG-0561: live's Release recorded
// "released" when it won that race). Released/expired → no-op; committed → ErrReservationNotActive; unknown →
// ErrReservationNotFound. Release stays the call for giving stock back early (staff release, cancellation, a pin's
// release-and-re-reserve).
type ReservationExpirer interface {
	ExpireReservation(ctx context.Context, tenantID uuid.UUID, ref string) error
}
