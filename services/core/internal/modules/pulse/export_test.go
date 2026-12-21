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

// ForgetWorkspaceCaches drops the cached workspace profile and day-zone check of a tenant (a test changes the
// workspace's zone, as ops would, without waiting for workspaceCurrencyTTL; BUG-1043).
func ForgetWorkspaceCaches(tenantID uuid.UUID) {
	forgetWorkspace(tenantID)
	dayZoneChecks.Delete(tenantID)
}
