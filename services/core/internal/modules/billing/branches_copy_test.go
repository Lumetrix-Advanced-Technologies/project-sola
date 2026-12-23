package billing

import (
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
)

// The public beta's track B1 shipped branches and warehouses to every workspace (stock.branches; nothing is gated by
// plan — D-1059: limits are counted and warned about), while the point of sale is still to come (B3-B5). Until POS
// ships, the copy billing sells must say exactly that (beta plan B1, "the entitlement fix"): the legacy v1 module is
// the POS alone, the ERP product no longer promises branches "when they ship", and the "1 location" / "up to 3
// locations" its tiers publish is a limit billing knows and stock counts — so what ERP Pro lists as
// `branches_and_warehouses` is more locations, not a feature the other tiers lack.
func TestCatalogCopyMatchesWhatShipped(t *testing.T) {
	cfg := defaultSettings(t)
	pos, ok := cfg.Catalog.module("pos")
	if !ok || pos.Availability != ModuleComingSoon {
		t.Fatalf("the v1 POS module stays listed as coming soon until B3-B5: %+v", pos)
	}
	for _, name := range []string{pos.Name, pos.NameBN} {
		if strings.Contains(strings.ToLower(name), "branch") || strings.Contains(name, "শাখা") || strings.Contains(name, "&") {
			t.Errorf("the v1 POS module is the point of sale alone, branches being part of base: %q", name)
		}
	}
	if !strings.Contains(pos.Description, "Phase 3") || !strings.Contains(pos.Description, "own accounts") ||
		strings.Contains(pos.Description, "several branches") {
		t.Errorf("the POS description says it is to come and that counter payments are recorded against the merchant's own accounts (D-1679): %q", pos.Description)
	}

	p := defaultPricing(t)
	erp, ok := p.product("erp")
	if !ok {
		t.Fatal("no erp product")
	}
	if strings.Contains(erp.Summary, "when they ship") || !strings.Contains(erp.Summary, "branches") || !strings.Contains(erp.Summary, "POS when it ships") {
		t.Errorf("the ERP summary sells branches as shipped and POS as to come: %q", erp.Summary)
	}
	if len(erp.Tiers) == 0 {
		t.Fatal("erp has no tiers")
	}
	for _, tier := range erp.Tiers {
		if l, ok := tier.Limits[LimitLocations]; !ok || l < 1 {
			t.Errorf("tier %s publishes no locations limit (%v): branches are available to every tier and counted against it", tier.Code, tier.Limits)
		}
	}
	pro, _, ok := p.tier("erp_pro")
	if !ok || !slices.Contains(pro.Features, "branches_and_warehouses") || pro.Limits[LimitLocations] != 3 {
		t.Fatalf("ERP Pro sells up to 3 branches or warehouses (pricing.md §3.2): %+v", pro)
	}
	for _, code := range []string{"erp_free", "erp_payg", "erp"} {
		tier, _, ok := p.tier(code)
		if !ok || slices.Contains(tier.Features, "branches_and_warehouses") || tier.Limits[LimitLocations] != 1 {
			t.Fatalf("%s is a one-location tier: %+v", code, tier)
		}
	}
	posP, ok := p.product("pos")
	if !ok || posP.Availability != ModuleComingSoon || strings.Contains(posP.Summary, "when they ship") {
		t.Fatalf("the v2 POS product stays coming soon: %+v", posP)
	}

	// billing shows locations as a limit it knows (a point in time, like seats), counted by stock through
	// contracts.Branches (stock/usage.go; modules/all TestUsageCountersOnTheRealModules runs the real counter)
	if LimitLocations != contracts.LimitLocations {
		t.Fatalf("billing's limit key %q differs from the contract's %q", LimitLocations, contracts.LimitLocations)
	}
	if !slices.ContainsFunc(usageKeys, func(u struct{ key, label, period string }) bool { return u.key == LimitLocations && u.period == "now" }) {
		t.Fatalf("locations is not a point-in-time limit of billing's usage view: %+v", usageKeys)
	}
	// the legacy plan ladder never priced locations: it stays unlimited there (no limit invented for it)
	for _, code := range []string{"free", "closer", "shield", "books_stock", "growth", "scale"} {
		if plan, ok := cfg.plan(code); ok {
			if _, has := plan.Entitlements.Limits[LimitLocations]; has {
				t.Errorf("legacy plan %s publishes a locations limit it never sold", code)
			}
		}
	}
}
