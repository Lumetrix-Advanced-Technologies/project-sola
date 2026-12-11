// Owned by module connect. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// ConnectPolicies answers the merchant's per-connection switches that other modules must honour (added 2026-12-07,
// P2j). Resolve it lazily (ports.Get at call time); when connect is not installed the answer is the safe default.
type ConnectPolicies interface {
	// AutoCourierBooking reports whether the merchant switched on automatic courier booking for the orders imported
	// through that connection (NEW-20, D-1077: off by default, so no courier is booked or charged unexpectedly). An
	// unknown or disconnected connection answers false.
	AutoCourierBooking(ctx context.Context, tenantID, connectionID uuid.UUID) (bool, error)
}
