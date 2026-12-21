package sales

import (
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// SetBeforeAutoCancel installs the test seam that runs between an automatic
// cancellation choosing an order and cancelling it (stale sweep, advance-fee
// expiry). Test-only: this file is compiled only by `go test`.
func SetBeforeAutoCancel(m module.Module, fn func(orderID uuid.UUID)) {
	m.(*Module).svc.beforeAutoCancel = fn
}
