package shield_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1048: GET /v1/shield/stats said currency BDT whatever the workspace's currency, relabelled only by the latest
// assessed orders of the window, while its savings estimate is in the workspace's currency (savings_return_cost_minor):
// an Australian workspace's home page showed "About ৳… of return fees avoided". The stats name the workspace currency.
func TestStatsAreInTheWorkspaceCurrency(t *testing.T) {
	h := newHarness(t)
	stats := func() shield.Stats {
		t.Helper()
		rec := h.do(t, "GET", "/v1/shield/stats", nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[shield.Stats](t, rec)
	}
	// identity not reachable: the Taka (Bangladesh first)
	if st := stats(); st.Currency != "BDT" {
		t.Fatalf("without a workspace profile: currency %q", st.Currency)
	}
	// an order assessed in Taka, then the workspace is an Australian one
	o := h.newOrder(t, "+8801711000481", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, &fakeWorkspace{country: map[uuid.UUID]string{h.env.Tenant: "AU"}})
	st := stats()
	if st.Currency != "AUD" || st.Assessed != 1 {
		t.Fatalf("Australian workspace: currency %q, assessed %d", st.Currency, st.Assessed)
	}
	// the savings estimate is the workspace-currency setting × prevented refusals: same currency as the label
	if st.ReturnCostMinor <= 0 {
		t.Fatalf("return cost %d", st.ReturnCostMinor)
	}
}
