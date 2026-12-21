package all

import (
	"strings"
	"testing"
)

// Every module wears its product's colour (D-662: owlERP green, owlKEEPER teal, owlLIVE blue, owlXR violet, owlEDU sky,
// owletly ink). owletly connect (product owletly) wore owlKEEPER's teal until 2026-12-04 (found by the E2E scenario
// TestOwletlyBrand once connect joined the module list).
func TestModulesWearTheirProductColour(t *testing.T) {
	want := map[string]string{"erp": "#228041", "keeper": "#239588", "live": "#2450D3", "xr": "#5048E0", "edu": "#1D85C4",
		"owletly": "#0E2E32"}
	for _, m := range Modules() {
		man := m.Manifest()
		c, ok := want[man.Product]
		if !ok {
			t.Errorf("module %s: unknown product %q", man.ID, man.Product)
			continue
		}
		if !strings.EqualFold(man.Color, c) {
			t.Errorf("module %s (product %s) colour %s, want %s", man.ID, man.Product, man.Color, c)
		}
	}
}
