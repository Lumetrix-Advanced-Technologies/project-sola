package billing

import (
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
)

// The public beta's track B1 shipped branches and warehouses to every workspace (stock.branches; nothing is gated by
// plan — D-1059: limits are counted and warned about), and track B3 shipped the point of sale (the pos module). The copy
// billing sells says exactly that (beta plan B1, "the entitlement fix"; B3): the legacy v1 module is the POS alone and
// available, switching the pos module, and promises nothing still to come; since track B4 the POS app sells offline and
// the copy says so; the
// ERP product sells branches and POS as shipped; and the "1 location" / "up to 3 locations" its tiers publish is a
// limit billing knows and stock counts — so what ERP Pro lists as `branches_and_warehouses` is more locations, not a
// feature the other tiers lack. The v2 POS outlet add-on stays coming soon until outlets are counted (B9).
func TestCatalogCopyMatchesWhatShipped(t *testing.T) {
	cfg := defaultSettings(t)
	pos, ok := cfg.Catalog.module("pos")
	if !ok || pos.Availability != ModuleAvailable || !slices.Equal(pos.Modules, []string{"pos"}) {
		t.Fatalf("the v1 POS module is available since B3 and switches the pos module: %+v", pos)
	}
	for _, name := range []string{pos.Name, pos.NameBN} {
		if strings.Contains(strings.ToLower(name), "branch") || strings.Contains(name, "শাখা") || strings.Contains(name, "&") {
			t.Errorf("the v1 POS module is the point of sale alone, branches being part of base: %q", name)
		}
	}
	if strings.Contains(pos.Description, "Phase 3") || !strings.Contains(pos.Description, "own accounts") ||
		strings.Contains(pos.Description, "several branches") || !strings.Contains(pos.Description, "keep selling offline") {
		t.Errorf("the POS description sells what shipped, offline selling included (B4), with counter payments recorded against the merchant's own accounts (D-1679): %q", pos.Description)
	}

	p := defaultPricing(t)
	erp, ok := p.product("erp")
	if !ok {
		t.Fatal("no erp product")
	}
	if strings.Contains(erp.Summary, "when") || !strings.Contains(erp.Summary, "branches") || !strings.Contains(erp.Summary, "owlERP POS") {
		t.Errorf("the ERP summary sells branches and owlERP POS as shipped: %q", erp.Summary)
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
	// the v2 POS product is the outlet add-on: coming soon until outlets are counted (B9), and its card on the same
	// pricing page as the ERP summary must not say POS itself is still to come; it says what POS does today, offline
	// selling included (B4)
	posP, ok := p.product("pos")
	if !ok || posP.Availability != ModuleComingSoon || strings.Contains(posP.Summary, "when they ship") || !strings.Contains(posP.Name, "outlets") ||
		strings.Contains(posP.Summary, "Phase 3") || !strings.Contains(posP.Summary, "keep selling offline") {
		t.Fatalf("the v2 POS outlet add-on stays coming soon and sells what POS does today: %+v", posP)
	}
	for _, tr := range posP.Tiers {
		if slices.Contains(tr.Features, "offline_sales") {
			t.Errorf("%s lists offline sales as an add-on feature: every POS outlet sells offline (B4), it is not sold apart", tr.Code)
		}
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
