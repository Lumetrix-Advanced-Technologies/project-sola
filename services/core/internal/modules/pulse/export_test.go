package pulse

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ObserveLocks calls f for every advisory lock request pulse makes (orderID is uuid.Nil for an ad-cost group lock),
// in the order each transaction makes them, until the returned stop func runs (BUG-0113 lock-order tests).
func ObserveLocks(f func(tx pgx.Tx, orderID, campaignID uuid.UUID, day string)) (stop func()) {
	lockObserver.Store(&f)
	return func() { lockObserver.Store(nil) }
}
