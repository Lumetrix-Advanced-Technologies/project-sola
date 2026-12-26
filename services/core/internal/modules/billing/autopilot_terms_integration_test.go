package billing

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// A stored pricing override cannot sell "act" where the autopilot does not act (D-1681): the public catalogue shows
// autopilot_act on exactly ERP and ERP Pro; an override that deletes the autopilot's terms (a null, which removes the
// key when the layers merge) is invalid even with the default tiers, and so is one that also lists autopilot_act on
// Keeper. An invalid catalogue is never served: the public catalogue drops its token part and health reports it.
func TestAutopilotTermsOverride(t *testing.T) {
	h := newHarness(t)
	acting := func() []string {
		t.Helper()
		rec := h.do("GET", "/public/v1/billing/catalog?country=BD", "", nil)
		testkit.Status(t, rec, 200)
		var out []string
		for _, pr := range testkit.JSON[CatalogView](t, rec).Products {
			for _, tier := range pr.Tiers {
				if slices.Contains(tier.Features, AutopilotActFeature) {
					out = append(out, tier.Code)
				}
			}
		}
		return out
	}
	valid := func() bool {
		t.Helper()
		return h.mod.Health(h.ctx).Details["tokens"].(map[string]any)["catalog_valid"].(bool)
	}
	if got := acting(); !slices.Equal(got, AutopilotActTiers()) || !valid() {
		t.Fatalf("act on %v (valid %v)", got, valid())
	}

	// the terms deleted, the tiers as shipped
	h.setSettings(map[string]any{"pricing": map[string]any{"autopilot": nil}})
	if valid() {
		t.Fatal("a catalogue without the autopilot's terms is valid")
	}
	if got := acting(); len(got) > 0 {
		t.Fatalf("an invalid catalogue served: act on %v", got)
	}

	// the terms deleted and autopilot_act on Keeper, where pilot never acts
	p := defaultPricing(t)
	for i := range p.Products[0].Tiers {
		if p.Products[0].Tiers[i].Code == "keeper" {
			p.Products[0].Tiers[i].Features = append(slices.Clone(p.Products[0].Tiers[i].Features), AutopilotActFeature)
		}
	}
	raw, err := json.Marshal(p.Products)
	must.NoErr(t, err)
	var products []any
	must.NoErr(t, json.Unmarshal(raw, &products))
	h.setSettings(map[string]any{"pricing": map[string]any{"autopilot": nil, "products": products}})
	if valid() {
		t.Fatal("autopilot_act on Keeper without the autopilot's terms is valid")
	}
	if got := acting(); len(got) > 0 {
		t.Fatalf("an invalid catalogue served: act on %v", got)
	}

	// the override removed: the shipped terms again
	h.setSettings(map[string]any{"pricing": map[string]any{}})
	if got := acting(); !slices.Equal(got, AutopilotActTiers()) || !valid() {
		t.Fatalf("act on %v (valid %v)", got, valid())
	}
}
