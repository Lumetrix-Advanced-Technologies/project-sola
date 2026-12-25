package billing

import (
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The autopilot's metering and plan (public beta task C10, D-1681; ADR-0030 §8): no token per autopilot action and no
// metered action of its own (a command it runs keeps its channel cost), the approvals inbox on every plan, and acting on
// its own exactly on the ERP and ERP Pro plans, which list autopilot_act (ERP Pro's former line "approvals" is gone:
// the inbox is no plan feature, it is on every plan); the public copy says so. A catalogue that breaks the rule is
// refused, with or without the autopilot's terms: the tiers listing autopilot_act are checked either way, and a
// catalogue without the terms (an override deleting the block) is refused too.
func TestAutopilotTermsD1681(t *testing.T) {
	p := defaultPricing(t)
	ap := p.Autopilot
	if ap == nil || ap.Decision != "D-1681" || ap.TokensPerAction != 0 || ap.ApprovalsInbox != AutopilotInboxEveryPlan ||
		ap.ActFeature != AutopilotActFeature || AutopilotActFeature != "autopilot_act" || !slices.Equal(ap.ActTiers, []string{"erp", "erp_pro"}) {
		t.Fatalf("autopilot terms %+v", ap)
	}
	if !slices.Contains(p.Decisions, "D-1681") {
		t.Fatalf("decisions %v", p.Decisions)
	}
	for _, pr := range p.Products {
		for _, tier := range pr.Tiers {
			acts := slices.Contains(tier.Features, "autopilot_act")
			if acts != slices.Contains(ap.ActTiers, tier.Code) {
				t.Errorf("tier %s: autopilot_act %v", tier.Code, acts)
			}
			if slices.Contains(tier.Features, "approvals") {
				t.Errorf("tier %s still sells the approvals inbox as a feature; it is on every plan", tier.Code)
			}
		}
	}
	for _, a := range p.Actions {
		if slices.Contains(a.MeteredBy, "pilot") || strings.Contains(a.Code, "pilot") || strings.Contains(a.Code, "autopilot") {
			t.Errorf("a metered action of the autopilot: %+v", a)
		}
	}
	if !slices.ContainsFunc(p.NeverMetered, func(s string) bool { return strings.Contains(s, "autopilot") && strings.Contains(s, "costs only what") }) {
		t.Errorf("never_metered does not name the autopilot: %v", p.NeverMetered)
	}
	if got := AutopilotActTiers(); !slices.Equal(got, ap.ActTiers) {
		t.Errorf("AutopilotActTiers() = %v", got)
	}
	// the public catalogue view carries the feature on the plans that act
	for _, cur := range []string{"BDT", "USD", "AUD"} {
		v := p.tokenCatalog(cur, "", nil)
		if v == nil {
			t.Fatalf("no token catalogue view in %s", cur)
		}
		for _, pr := range v.Products {
			for _, tier := range pr.Tiers {
				if slices.Contains(tier.Features, "autopilot_act") != slices.Contains(ap.ActTiers, tier.Code) {
					t.Errorf("%s view: tier %s features %v", cur, tier.Code, tier.Features)
				}
			}
		}
	}

	mods := catalogCodes(defaultCatalog(t))
	for name, c := range map[string]struct {
		mutate func(p *PricingSettings)
		field  string
	}{
		"a token per action":      {func(p *PricingSettings) { p.Autopilot.TokensPerAction = 5 }, "pricing.autopilot.tokens_per_action"},
		"the inbox on some plans": {func(p *PricingSettings) { p.Autopilot.ApprovalsInbox = "erp_pro" }, "pricing.autopilot.approvals_inbox"},
		"act below the ERP tier": {func(p *PricingSettings) {
			p.Autopilot.ActTiers = append(p.Autopilot.ActTiers, "erp_payg")
		}, "pricing.autopilot.act_tiers"},
		// a narrower list is a valid tier list but not D-1681: ERP would lose act on the page while pilot still acts
		"act on ERP Pro only": {func(p *PricingSettings) {
			p.Autopilot.ActTiers = []string{"erp_pro"}
			for i := range p.Products[1].Tiers {
				if p.Products[1].Tiers[i].Code == "erp" {
					p.Products[1].Tiers[i].Features = slices.DeleteFunc(slices.Clone(p.Products[1].Tiers[i].Features), func(f string) bool { return f == "autopilot_act" })
				}
			}
		}, "pricing.autopilot.act_tiers"},
		"act on another product's plan": {func(p *PricingSettings) {
			p.Autopilot.ActTiers = append(p.Autopilot.ActTiers, "keeper")
		}, "pricing.autopilot.act_tiers"},
		"an act tier without the feature": {func(p *PricingSettings) {
			for i := range p.Products[1].Tiers {
				if p.Products[1].Tiers[i].Code == "erp" {
					p.Products[1].Tiers[i].Features = slices.DeleteFunc(slices.Clone(p.Products[1].Tiers[i].Features), func(f string) bool { return f == "autopilot_act" })
				}
			}
		}, "pricing.autopilot.act_tiers"},
		"the feature on a tier that may not act": {func(p *PricingSettings) {
			p.Products[0].Tiers[3].Features = append(slices.Clone(p.Products[0].Tiers[3].Features), "autopilot_act")
		}, "pricing.autopilot.act_tiers"},
		"an action metered by the autopilot": {func(p *PricingSettings) {
			p.Actions[0].MeteredBy = append(slices.Clone(p.Actions[0].MeteredBy), "pilot")
		}, "pricing.actions[0].metered_by"},
		// another act feature would leave autopilot_act, the code the pricing pages show, unchecked
		"another act feature": {func(p *PricingSettings) { p.Autopilot.ActFeature = "autopilot_acts" }, "pricing.autopilot.act_feature"},
		"another act feature, autopilot_act on Keeper": {func(p *PricingSettings) {
			p.Autopilot.ActFeature = "autopilot_acts"
			p.Products[0].Tiers[2].Features = append(slices.Clone(p.Products[0].Tiers[2].Features), "autopilot_act")
		}, "pricing.autopilot.act_tiers"},
		// no terms at all (an override deleting the block with a null): the tiers are still checked, and the block is
		// required
		"no terms": {func(p *PricingSettings) { p.Autopilot = nil }, "pricing.autopilot"},
		"no terms, autopilot_act on Keeper": {func(p *PricingSettings) {
			p.Autopilot = nil
			p.Products[0].Tiers[2].Features = append(slices.Clone(p.Products[0].Tiers[2].Features), "autopilot_act")
		}, "pricing.autopilot.act_tiers"},
		"no terms, autopilot_act on ERP pay as you go": {func(p *PricingSettings) {
			p.Autopilot = nil
			p.Products[1].Tiers[1].Features = append(slices.Clone(p.Products[1].Tiers[1].Features), "autopilot_act")
		}, "pricing.autopilot.act_tiers"},
		"no terms, autopilot_act off ERP": {func(p *PricingSettings) {
			p.Autopilot = nil
			p.Products[1].Tiers[2].Features = slices.DeleteFunc(slices.Clone(p.Products[1].Tiers[2].Features), func(f string) bool { return f == "autopilot_act" })
		}, "pricing.autopilot.act_tiers"},
		"no terms, no ERP Pro tier": {func(p *PricingSettings) {
			p.Autopilot = nil
			p.Products[1].Tiers = slices.DeleteFunc(slices.Clone(p.Products[1].Tiers), func(t Tier) bool { return t.Code == "erp_pro" })
		}, "pricing.autopilot.act_tiers"},
	} {
		t.Run(name, func(t *testing.T) {
			p := defaultPricing(t)
			c.mutate(&p)
			fes, _ := p.validate(mods)
			if !slices.ContainsFunc(fes, func(f apperr.FieldError) bool { return f.Field == c.field }) {
				t.Fatalf("want an error on %s, got %+v", c.field, fes)
			}
		})
	}
	// the same tiers in another order, or named twice, are the same rule
	same := defaultPricing(t)
	same.Autopilot.ActTiers = []string{"erp_pro", "erp", "erp"}
	if fes, _ := same.validate(mods); len(fes) > 0 {
		t.Fatalf("the act tiers reordered: %+v", fes)
	}
}
