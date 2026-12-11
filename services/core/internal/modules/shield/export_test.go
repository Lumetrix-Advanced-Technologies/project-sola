package shield

import (
	"testing"

	"github.com/google/uuid"
)

// UseLegacyWalletRail makes the advance attempts shield creates for tenant use the DEPRECATED wallet kind until the
// returned stop function runs (or the test ends): it stands for attempts created before the move to online payments
// (ADR-0021 step 4, 2026-12-02) that are still in flight, so the legacy completion path stays tested.
func UseLegacyWalletRail(t testing.TB, tenant uuid.UUID) (stop func()) {
	t.Helper()
	legacyWalletRailForTest.Store(tenant, true)
	stop = func() { legacyWalletRailForTest.Delete(tenant) }
	t.Cleanup(stop)
	return stop
}

// OrderKey and ContributorKey expose the network's pseudonyms to the tests (P2v).
func OrderKey(pepper string, orderID uuid.UUID) string { return orderKey(pepper, orderID) }

// ContributorKey is the network pseudonym of a workspace.
func ContributorKey(pepper string, tenantID uuid.UUID) string {
	return contributorKey(pepper, tenantID)
}
