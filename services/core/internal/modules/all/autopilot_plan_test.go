package all

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/pilot"
)

// The autopilot acts on its own on the ERP tier and above (D-1681, public beta tasks C3 and C10): pilot gates "act" on
// the owlERP tier billing reports (contracts.ProductTiers), and billing's catalogue sells it as feature autopilot_act on
// its autopilot terms' act_tiers, which its validation holds to billing.AutopilotActTiers for the default catalogue and
// every stored override alike. The two lists are one rule and must stay equal, or the pricing page would promise what
// the autopilot refuses (or the other way round).
func TestAutopilotActTiersAgree(t *testing.T) {
	got, want := billing.AutopilotActTiers(), pilot.ActTiers()
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("billing's catalogue lets the autopilot act on %v, pilot on %v", got, want)
	}
}
