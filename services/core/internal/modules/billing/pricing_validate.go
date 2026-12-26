package billing

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- validation (read time; 503 billing_settings_invalid) ------------------------------------------------------------

var tierKinds = []string{TierFree, TierPAYG, TierPlan, TierAddOn}

// validate checks the catalogue rules JSON Schema cannot express. modules are the v1 catalogue module codes the tiers
// may name as entitlements (nil = not checked). warnings are kept for health and the catalogue view.
func (p PricingSettings) validate(modules []string) (fes []apperr.FieldError, warnings []string) {
	if len(p.Products) == 0 && len(p.Actions) == 0 {
		return nil, nil // the v2 catalogue is not configured
	}
	bad := func(field, msg string, args ...any) {
		fes = append(fes, apperr.Field("pricing."+field, "invalid", fmt.Sprintf(msg, args...)))
	}
	switch p.Status {
	case CatalogProposal:
	case CatalogApproved:
		if strings.TrimSpace(p.ApprovedBy) == "" || strings.TrimSpace(p.ApprovedOn) == "" {
			bad("status", "an approved catalogue names who approved it and when (approved_by, approved_on)")
		}
	default:
		bad("status", "status must be proposal or approved")
	}
	curs := p.currencyList()
	if len(curs) == 0 {
		bad("currencies", "at least one currency is required")
	}
	pricedEverywhere := func(field string, prices map[string]int64) {
		for _, c := range curs {
			if _, ok := prices[c]; !ok {
				bad(field, "no price in %s (every currency of the catalogue needs one)", c)
			}
		}
		for c, v := range prices {
			if _, ok := p.Currencies[c]; !ok {
				bad(field, "price in %s, which is not a catalogue currency", c)
			}
			if v < 0 {
				bad(field, "a price is never negative")
			}
		}
	}
	pricedEverywhere("token.list_price_per_1000", p.Token.ListPricePer1000)

	// actions
	actions := map[string]bool{}
	features := map[string]bool{}
	for _, pr := range p.Products {
		for _, t := range pr.Tiers {
			for _, f := range t.Features {
				features[f] = true
			}
		}
	}
	for i, a := range p.Actions {
		f := fmt.Sprintf("actions[%d]", i)
		if !catalogCodeRe.MatchString(a.Code) {
			bad(f+".code", "action code %q must match %s", a.Code, catalogCodeRe)
		}
		if actions[a.Code] {
			bad(f+".code", "duplicate action %q", a.Code)
		}
		actions[a.Code] = true
		if a.Tokens <= 0 {
			bad(f+".tokens", "an action costs at least one token")
		}
		for cc, v := range a.CountryTokens {
			if v <= 0 {
				bad(f+".country_tokens."+cc, "a country cost is at least one token")
			}
		}
		if a.ReserveTokens < 0 {
			bad(f+".reserve_tokens", "never negative")
		}
		if a.Availability != "" && a.Availability != ModuleAvailable && a.Availability != ModuleComingSoon {
			bad(f+".availability", "available or coming_soon")
		}
		if a.Extra != nil {
			if !catalogCodeRe.MatchString(a.Extra.Code) || a.Extra.Tokens <= 0 {
				bad(f+".extra", "an extra unit needs a code and at least one token")
			}
			if actions[a.Extra.Code] {
				bad(f+".extra.code", "duplicate action %q", a.Extra.Code)
			}
			actions[a.Extra.Code] = true
		}
		if a.MeteredOnlyWithoutFeature != "" && !features[a.MeteredOnlyWithoutFeature] {
			bad(f+".metered_only_without_feature", "no tier lists feature %q", a.MeteredOnlyWithoutFeature)
		}
	}
	// supersedes (a customer conversation's pair, auto_reply < ai_chat): one level, one dearer action per cheaper one, and
	// never cheaper than what it replaces in any country (an upgrade charges the difference, never a refund)
	supersededBy := map[string]string{}
	for i, a := range p.Actions {
		if a.Supersedes == "" {
			continue
		}
		f := fmt.Sprintf("actions[%d].supersedes", i)
		l, ok := p.action(a.Supersedes)
		switch {
		case !ok || a.Supersedes == a.Code:
			bad(f, "unknown action %q", a.Supersedes)
			continue
		case l.Supersedes != "":
			bad(f, "%q supersedes %q itself: one level only", a.Supersedes, l.Supersedes)
		case supersededBy[a.Supersedes] != "":
			bad(f, "%q is already superseded by %q", a.Supersedes, supersededBy[a.Supersedes])
		case a.Extra != nil || l.Extra != nil:
			bad(f, "actions with an extra unit cannot form a pair")
		}
		supersededBy[a.Supersedes] = a.Code
		countries := map[string]bool{"": true}
		for cc := range a.CountryTokens {
			countries[cc] = true
		}
		for cc := range l.CountryTokens {
			countries[cc] = true
		}
		for cc := range countries {
			if l.cost(cc) > a.cost(cc) {
				bad(f, "%s costs %d tokens in %s, more than %s's %d", l.Code, l.cost(cc), orStr(cc, "the default country"), a.Code, a.cost(cc))
				break
			}
		}
	}

	// products and tiers
	products, tiers := map[string]bool{}, map[string]Tier{}
	for _, pr := range p.Products {
		products[pr.Code] = true
	}
	for i, pr := range p.Products {
		f := fmt.Sprintf("products[%d]", i)
		if !catalogCodeRe.MatchString(pr.Code) {
			bad(f+".code", "product code %q must match %s", pr.Code, catalogCodeRe)
		}
		if pr.RequiresProduct != "" && !products[pr.RequiresProduct] {
			bad(f+".requires_product", "unknown product %q", pr.RequiresProduct)
		}
		if len(pr.Tiers) == 0 {
			bad(f+".tiers", "a product needs at least one tier")
		}
		kinds := map[string]int{}
		for j, t := range pr.Tiers {
			tf := fmt.Sprintf("%s.tiers[%d]", f, j)
			if !catalogCodeRe.MatchString(t.Code) {
				bad(tf+".code", "tier code %q must match %s", t.Code, catalogCodeRe)
			}
			if _, dup := tiers[t.Code]; dup {
				bad(tf+".code", "duplicate tier %q", t.Code)
			}
			tiers[t.Code] = t
			if !slices.Contains(tierKinds, t.Kind) {
				bad(tf+".kind", "free, payg, plan or add_on")
			}
			kinds[t.Kind]++
			pricedEverywhere(tf+".prices", t.Prices)
			if t.Kind == TierFree || t.Kind == TierPAYG {
				for c, v := range t.Prices {
					if v != 0 {
						bad(tf+".prices."+c, "a %s tier has no fee", t.Kind)
					}
				}
			}
			if t.FreeStartTokens < 0 || t.TokensPerPeriod < 0 {
				bad(tf, "token counts are never negative")
			}
			if t.FreeStartTokens > 0 && t.Kind != TierFree {
				bad(tf+".free_start_tokens", "only a Free start tier grants free start tokens")
			}
			if t.TokensPerPeriod > 0 && t.Kind != TierPlan {
				bad(tf+".tokens_per_period", "only a plan grants tokens per period")
			}
			if t.Seats != nil && *t.Seats < 0 {
				bad(tf+".seats", "never negative")
			}
			for _, e := range t.Entitlements {
				if modules != nil && !slices.Contains(modules, e) {
					bad(tf+".entitlements", "unknown module %q (catalog.modules)", e)
				}
			}
			for code := range t.PriceExamplesBDT {
				if !actions[code] {
					bad(tf+".price_examples_bdt", "unknown action %q", code)
				}
			}
		}
		for _, k := range []string{TierFree, TierPAYG} {
			if kinds[k] > 1 {
				bad(f+".tiers", "at most one %s tier per product", k)
			}
		}
	}
	for code, t := range tiers {
		for _, rt := range t.RequiresTier {
			if _, ok := tiers[rt]; !ok {
				bad("tiers."+code+".requires_tier", "unknown tier %q", rt)
			}
		}
	}

	// packs
	packs := map[string]bool{}
	for i, k := range p.Packs {
		f := fmt.Sprintf("packs[%d]", i)
		if !catalogCodeRe.MatchString(k.Code) || packs[k.Code] {
			bad(f+".code", "pack codes are unique and match %s", catalogCodeRe)
		}
		packs[k.Code] = true
		if k.Tokens <= 0 {
			bad(f+".tokens", "a pack has at least one token")
		}
		pricedEverywhere(f+".prices", k.Prices)
		for c, v := range k.Prices {
			if v <= 0 {
				bad(f+".prices."+c, "a pack has a price")
			}
		}
	}

	// bundles: plan tiers, priced everywhere, never dearer than their tiers
	for i, b := range p.Bundles {
		f := fmt.Sprintf("bundles[%d]", i)
		if !catalogCodeRe.MatchString(b.Code) {
			bad(f+".code", "bundle code %q must match %s", b.Code, catalogCodeRe)
		}
		if len(b.Tiers) < 2 {
			bad(f+".tiers", "a bundle has at least two tiers")
		}
		pricedEverywhere(f+".prices", b.Prices)
		for _, c := range curs {
			var sum int64
			for _, code := range b.Tiers {
				t, ok := tiers[code]
				if !ok {
					bad(f+".tiers", "unknown tier %q", code)
					continue
				}
				if t.Kind != TierPlan {
					bad(f+".tiers", "tier %q is not a plan", code)
				}
				sum += t.Prices[c]
			}
			if v, ok := b.Prices[c]; ok && v > sum {
				bad(f+".prices."+c, "the bundle costs %d, more than its tiers' %d", v, sum)
			}
		}
	}

	// a plan's token must not cost more than the biggest pack's when the plan sells nothing but tokens (it would be a
	// worse deal than Pay as you go); a plan that also switches on modules or features is only warned about
	if big, ok := p.biggestPack(); ok {
		for _, pr := range p.Products {
			base, hasBase := pr.tierOfKind(TierPAYG)
			if !hasBase {
				base, hasBase = pr.tierOfKind(TierFree)
			}
			for _, t := range pr.Tiers {
				if t.Kind != TierPlan || t.TokensPerPeriod <= 0 {
					continue
				}
				for _, c := range curs {
					packPrice, planPrice := big.Prices[c], t.Prices[c]
					if packPrice <= 0 || planPrice <= 0 {
						continue
					}
					// planPrice / tokens > packPrice / packTokens, in integers
					if planPrice*big.Tokens <= packPrice*t.TokensPerPeriod {
						continue
					}
					onlyTokens := hasBase && len(minus(t.Entitlements, base.Entitlements)) == 0 && len(minus(t.Features, base.Features)) == 0 &&
						maps.Equal(t.Limits, base.Limits) && seatsOf(t) <= seatsOf(base)
					msg := fmt.Sprintf("plan %s's tokens cost more in %s than the biggest pack's (%s)", t.Code, c, big.Code)
					if onlyTokens {
						bad("products."+pr.Code+".tiers."+t.Code, "%s and it adds nothing else", msg)
					} else {
						warnings = append(warnings, msg+"; its fee also pays for modules and features")
					}
				}
			}
		}
	}

	// buckets and notices
	if order := p.Buckets.ConsumptionOrder; len(order) > 0 {
		want := []string{SourceFreeStart, SourceGrant, SourcePlan, SourcePack}
		got := slices.Clone(order)
		slices.Sort(got)
		w := slices.Clone(want)
		slices.Sort(w)
		if !slices.Equal(got, w) {
			bad("buckets.consumption_order", "a permutation of %s", strings.Join(want, ", "))
		}
	}
	if p.Buckets.Transferable || p.Buckets.CashRedeemable {
		bad("buckets", "tokens are never transferable or redeemable for cash (D-587)")
	}
	if p.BalanceNotices.LowPercent < 0 || p.BalanceNotices.LowPercent > 100 {
		bad("balance_notices.low_percent", "0..100")
	}
	if r := p.Buckets.PlanRollover; r.Enabled && (r.CapMonths < 1 || r.CapMonths > 12) {
		bad("buckets.plan_rollover.cap_months", "1..12 months of the plan's allowance")
	}
	if d := p.Refunds.UnusedPackRefundBusinessDays; d < 0 || d > 30 {
		bad("refunds.unused_pack_refund_business_days", "0..30")
	}
	for cc, days := range p.Refunds.WeekendDays {
		if cc != "default" && !countryRe.MatchString(cc) {
			bad("refunds.weekend_days", "%q is not a country code or default", cc)
		}
		if len(days) >= 7 {
			bad("refunds.weekend_days."+cc, "a week needs at least one business day")
		}
		for _, d := range days {
			if _, ok := weekdayNames[d]; !ok {
				bad("refunds.weekend_days."+cc, "%q is not a day (sun, mon, tue, wed, thu, fri, sat)", d)
			}
		}
	}
	for cc, dates := range p.Refunds.PublicHolidays {
		if !countryRe.MatchString(cc) {
			bad("refunds.public_holidays", "%q is not a country code", cc)
		}
		for _, d := range dates {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				bad("refunds.public_holidays."+cc, "%q is not a date (YYYY-MM-DD)", d)
			}
		}
	}
	if p.Ops.Grant.SecondApproverAboveTokens < 0 {
		bad("ops.grant.second_approver_above_tokens", "never negative")
	}
	p.validateAutopilot(tiers, bad)
	sort.Strings(warnings)
	return fes, warnings
}

// validateAutopilot checks the autopilot's terms (D-1681) against the tiers: no token per action and no metered action
// of the autopilot's own, the inbox on every plan, and "act" exactly on autopilotActTiers, which are plan tiers of
// owlERP (the ERP tier and above) and the only tiers listing AutopilotActFeature. The tiers are checked whether or not
// the terms are there, so no catalogue validation accepts sells "act" on a tier where pilot refuses it, or leaves it off
// one where pilot acts.
func (p PricingSettings) validateAutopilot(tiers map[string]Tier, bad func(field, msg string, args ...any)) {
	for i, a := range p.Actions {
		if slices.Contains(a.MeteredBy, "pilot") {
			bad(fmt.Sprintf("actions[%d].metered_by", i), "the autopilot meters no action of its own (D-1681): a command it runs keeps its own cost")
		}
	}
	for _, code := range autopilotActTiers {
		t, pr, ok := p.tier(code)
		switch {
		case !ok:
			bad("autopilot.act_tiers", "unknown tier %q: the autopilot acts on %s (D-1681)", code, strings.Join(autopilotActTiers, " and "))
		case pr.Code != "erp" || t.Kind != TierPlan:
			bad("autopilot.act_tiers", "%q is not a plan tier of owlERP: act is on the ERP tier and above (D-1681)", code)
		case !slices.Contains(t.Features, AutopilotActFeature):
			bad("autopilot.act_tiers", "tier %q does not list feature %q", code, AutopilotActFeature)
		}
	}
	codes := make([]string, 0, len(tiers))
	for code := range tiers {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		if slices.Contains(tiers[code].Features, AutopilotActFeature) && !slices.Contains(autopilotActTiers, code) {
			bad("autopilot.act_tiers", "tier %q lists %q but is not one of the tiers that may act (D-1681: %s)", code, AutopilotActFeature,
				strings.Join(autopilotActTiers, " and "))
		}
	}
	ap := p.Autopilot
	if ap == nil {
		bad("autopilot", "the autopilot's terms are required (D-1681): no token per action, the inbox on every plan, act on %s",
			strings.Join(autopilotActTiers, " and "))
		return
	}
	if ap.TokensPerAction != 0 {
		bad("autopilot.tokens_per_action", "D-1681: no token per autopilot action (0)")
	}
	if ap.ApprovalsInbox != AutopilotInboxEveryPlan {
		bad("autopilot.approvals_inbox", "D-1681: the approvals inbox is on every plan (%s)", AutopilotInboxEveryPlan)
	}
	if ap.ActFeature != AutopilotActFeature {
		bad("autopilot.act_feature", "the act feature is %q (the code the pricing pages know)", AutopilotActFeature)
	}
	for _, code := range ap.ActTiers {
		if _, _, ok := p.tier(code); !ok {
			bad("autopilot.act_tiers", "unknown tier %q", code)
		}
	}
	if got := slices.Compact(slices.Sorted(slices.Values(ap.ActTiers))); !slices.Equal(got, autopilotActTiers) {
		bad("autopilot.act_tiers", "D-1681: the autopilot acts on exactly %s (the ERP tier and above), the tiers it gates act on; "+
			"a catalogue cannot narrow or widen them", strings.Join(autopilotActTiers, " and "))
	}
}

// seatsOf is a tier's seats (0 when unset).
func seatsOf(t Tier) int {
	if t.Seats == nil {
		return 0
	}
	return *t.Seats
}
