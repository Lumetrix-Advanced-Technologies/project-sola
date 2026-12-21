package shield_test

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// P3-13 clean-up 2 (D-1098): health reports when the old wallet code may be removed (the SQL helper runs under the
// production roles' RLS rules).
func TestLegacyWalletRemovalInHealth(t *testing.T) {
	m := shield.New()
	_ = testkit.New(t, m)
	h := m.(module.HealthChecker).Health(context.Background())
	rm, ok := h.Details["legacy_wallet_removal"].(shield.LegacyWalletRemoval)
	if !ok || !rm.Removable || rm.Paid != 0 || rm.LastPaidAt != nil {
		t.Fatalf("health %+v", h.Details["legacy_wallet_removal"])
	}
}
