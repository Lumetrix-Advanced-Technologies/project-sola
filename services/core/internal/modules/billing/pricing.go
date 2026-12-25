package billing

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The v2 catalogue (ADR-0027, founders' D-1121 and D-1124 of 2026-12-11): products with tiers (Free start, Pay as you
// go, plans, add-ons), one prepaid ACTION TOKEN per workspace, the metered actions and their token costs, token packs and
// bundles of plan tiers. It is the global setting `pricing`, whose default is kb/product/pricing-v2.json (embedded as
// pricing_v2.json; TestPricingV2MatchesKB keeps the copy equal to the KB file). The founders APPROVED it on 2026-12-11
// (D-1130 to D-1136: plan tokens roll over once, packs last 365 days, an untouched pack is refundable within 3 business
// days, USD and AUD closer to foreign tools); an operator's price edit makes it a proposal again until approval is
// recorded. It is validated on every read: a broken catalogue answers 503 billing_settings_invalid instead of metering at
// a wrong price.
//
// Modules stay the entitlement unit: a tier lists the v1 catalogue modules it switches on (catalog.modules codes), and
// tokens pay for actions. The v1 catalogue (`catalog`) keeps the module definitions and the modular plan envelope.

//go:embed pricing_v2.json
var pricingV2JSON []byte

// Tier kinds.
const (
	TierFree  = "free"   // Free start: no fee; a one-time token grant per product
	TierPAYG  = "payg"   // Pay as you go: no fee; metered actions paid with packs
	TierPlan  = "plan"   // monthly fee, monthly tokens, seats and features
	TierAddOn = "add_on" // a priced extra (POS outlet)
)

// Bucket sources, in the default spending order.
const (
	SourceFreeStart = "free_start"
	SourceGrant     = "grant"
	SourcePlan      = "plan"
	SourcePack      = "pack"
)

// PricingSettings is the v2 catalogue (setting pricing). Documentation fields of pricing-v2.json are kept as they are.
type PricingSettings struct {
	Spec            string                     `json:"spec"`
	Version         int                        `json:"version"`
	Status          string                     `json:"status"` // proposal | approved
	ProposedBy      string                     `json:"proposed_by,omitempty"`
	ProposedOn      string                     `json:"proposed_on,omitempty"`
	ApprovedBy      string                     `json:"approved_by,omitempty"`
	ApprovedOn      string                     `json:"approved_on,omitempty"`
	Note            string                     `json:"note,omitempty"`
	Decisions       []string                   `json:"decisions,omitempty"`
	Currencies      map[string]PricingCurrency `json:"currencies"`
	CountryCurrency map[string]string          `json:"country_currency"`
	AnnualMonths    int                        `json:"annual_months"`
	Token           TokenUnit                  `json:"token"`
	Actions         []TokenAction              `json:"actions"`
	NeverMetered    []string                   `json:"never_metered,omitempty"`
	Autopilot       *AutopilotTerms            `json:"autopilot,omitempty"`
	Buckets         BucketRules                `json:"buckets"`
	BalanceNotices  BalanceNotices             `json:"balance_notices"`
	Modes           map[string]any             `json:"modes,omitempty"`
	Products        []Product                  `json:"products"`
	AddOns          []PricedAddOn              `json:"add_ons,omitempty"`
	SeatRule        string                     `json:"seat_rule,omitempty"`
	TokenRule       string                     `json:"token_rule,omitempty"`
	Bundles         []TierBundle               `json:"bundles"`
	BundleRule      string                     `json:"bundle_rule,omitempty"`
	Packs           []TokenPack                `json:"packs"`
	PackRule        string                     `json:"pack_rule,omitempty"`
	Upgrades        map[string]string          `json:"upgrades,omitempty"`
	Refunds         TokenRefundRules           `json:"refunds"`
	Ops             TokenOpsRules              `json:"ops"`
	Accounting      map[string]string          `json:"accounting,omitempty"`
	Invariants      []string                   `json:"invariants,omitempty"`
	Replaces        string                     `json:"replaces,omitempty"`
}

// AutopilotTerms are the owner-controlled autopilot's commercial terms (D-1681, decision 5 of the public beta plan;
// ADR-0030 §8): no token per autopilot action (a command it runs keeps its own channel cost, ADR-0027 §2), the approvals
// inbox on every plan, and acting on its own (mode act) on the plan tiers that list ActFeature, which are exactly
// ActTiers — the ERP tier and above, exactly autopilotActTiers in every catalogue validation accepts. pilot gates "act"
// on the owlERP tier billing's contracts.ProductTiers reports; TestAutopilotActTiersAgree (modules/all) keeps its tiers
// and these the same. Required: the default catalogue carries it, and a stored override keeps it unless it deletes the
// block (a null deletes a key when the settings layers merge), which validation refuses — without the block nothing
// would tie the act feature on the pricing page to the tiers pilot lets act.
type AutopilotTerms struct {
	Decision        string   `json:"decision,omitempty"`
	TokensPerAction int64    `json:"tokens_per_action"` // always 0 (D-1681)
	ApprovalsInbox  string   `json:"approvals_inbox"`   // AutopilotInboxEveryPlan
	ActFeature      string   `json:"act_feature"`
	ActTiers        []string `json:"act_tiers"`
	Rule            string   `json:"rule,omitempty"`
}

// AutopilotInboxEveryPlan: the approvals inbox is on every plan (D-1681).
const AutopilotInboxEveryPlan = "every_plan"

// AutopilotActFeature is the tier feature that sells acting on its own (the site's and the console's copy know it by
// this code). It is fixed: a catalogue naming another act feature could list this one on a tier below ERP unchecked.
const AutopilotActFeature = "autopilot_act"

// autopilotActTiers are the plan tiers on which D-1681 lets the autopilot act on its own: the ERP tier and above. A
// catalogue's autopilot terms must name exactly these (validateAutopilot), the default's and any stored override's
// alike, and pilot gates "act" on the same list (TestAutopilotActTiersAgree), so no catalogue the setting accepts can
// make the pricing page and the autopilot disagree. Changing them is a decision, then a change here and in pilot.
var autopilotActTiers = []string{"erp", "erp_pro"}

// AutopilotActTiers are the plan tiers on which the autopilot may act on its own (D-1681: the ERP tier and above).
func AutopilotActTiers() []string { return slices.Clone(autopilotActTiers) }

// PricingCurrency is one billing currency of the catalogue.
type PricingCurrency struct {
	MinorPerMajor int      `json:"minor_per_major"`
	TaxIncluded   string   `json:"tax_included,omitempty"`
	Rails         []string `json:"rails,omitempty"`
}

// TokenUnit describes the action token.
type TokenUnit struct {
	Name             string           `json:"name"`
	NameBN           string           `json:"name_bn,omitempty"`
	WhatItIs         string           `json:"what_it_is,omitempty"`
	ListPricePer1000 map[string]int64 `json:"list_price_per_1000"`
	ExplainBDT       string           `json:"explain_bdt,omitempty"`
}

// TokenAction is one metered action.
type TokenAction struct {
	Code       string          `json:"code"`
	Name       string          `json:"name"`
	Tokens     int64           `json:"tokens"`
	Unit       string          `json:"unit,omitempty"`
	Definition string          `json:"definition,omitempty"`
	Extra      *TokenExtraUnit `json:"extra,omitempty"`
	MeteredBy  []string        `json:"metered_by,omitempty"`
	Reserve    bool            `json:"reserve"`
	// ReserveTokens per unit held by Reserve (0 = Tokens).
	ReserveTokens int64 `json:"reserve_tokens,omitempty"`
	// CountryTokens are per-country costs of channel actions ("default" for every other country).
	CountryTokens    map[string]int64 `json:"country_tokens,omitempty"`
	Availability     string           `json:"availability,omitempty"` // "" or available | coming_soon (not metered yet)
	AvailabilityNote string           `json:"availability_note,omitempty"`
	// MeteredOnlyWithoutFeature: unmetered for a workspace whose tiers list this feature.
	MeteredOnlyWithoutFeature string         `json:"metered_only_without_feature,omitempty"`
	PassThrough               map[string]any `json:"pass_through,omitempty"`
	AtZero                    string         `json:"at_zero,omitempty"`
	// Supersedes: the cheaper action of a pair this one replaces for the same action id (ai_chat supersedes auto_reply,
	// founders' fix of 2026-12-12: a customer conversation is charged at the highest type used in it, never both). An
	// action id already charged the cheaper action pays only the difference; one already charged this action is never
	// charged the cheaper one.
	Supersedes string `json:"supersedes,omitempty"`
}

// TokenExtraUnit is an action's per-extra-unit cost (a call's minutes after the first two).
type TokenExtraUnit struct {
	Code   string `json:"code"`
	Tokens int64  `json:"tokens"`
	Unit   string `json:"unit,omitempty"`
}

// BucketRules are the token buckets' rules.
type BucketRules struct {
	ConsumptionOrder    []string `json:"consumption_order"`
	WithinSource        string   `json:"within_source,omitempty"`
	FreeStartExpiryDays int      `json:"free_start_expiry_days"`
	PlanExpiry          string   `json:"plan_expiry,omitempty"`
	// PlanRollover: unused plan tokens carry over once (D-1131, tokens_rollover.go).
	PlanRollover     PlanRollover `json:"plan_rollover"`
	PackExpiryDays   int          `json:"pack_expiry_days"`
	GrantExpiry      string       `json:"grant_expiry,omitempty"`
	YearlyPlansGrant string       `json:"yearly_plans_grant,omitempty"`
	Overdraft        string       `json:"overdraft,omitempty"`
	Transferable     bool         `json:"transferable"`
	CashRedeemable   bool         `json:"cash_redeemable"`
}

// PlanRollover is how unused plan tokens carry over (D-1131): once, into the following period, at most CapMonths of the
// allowance of the plan held when the period ends.
type PlanRollover struct {
	Enabled   bool   `json:"enabled"`
	CapMonths int    `json:"cap_months"`
	Rule      string `json:"rule,omitempty"`
}

// BalanceNotices are the low-balance rules (the operative values are the tokens settings; these are the catalogue's).
type BalanceNotices struct {
	LowWhen        string   `json:"low_when,omitempty"`
	LowPercent     int      `json:"low_percent"`
	LowFloorTokens int64    `json:"low_floor_tokens"`
	Notices        []string `json:"notices,omitempty"`
	Channels       []string `json:"channels,omitempty"`
	Charged        bool     `json:"charged"`
}

// Product is one product (owlKEEPER, owlERP, Owletly connect, owlLIVE, owlXR, owlEDU, POS) with its tiers.
type Product struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	Suite           string `json:"suite,omitempty"`
	Summary         string `json:"summary,omitempty"`
	RequiresProduct string `json:"requires_product,omitempty"`
	Availability    string `json:"availability,omitempty"`
	Note            string `json:"note,omitempty"`
	Tiers           []Tier `json:"tiers"`
}

// Tier is one tier of a product.
type Tier struct {
	Code                string            `json:"code"`
	Kind                string            `json:"kind"` // free | payg | plan | add_on
	Name                string            `json:"name"`
	Recommended         bool              `json:"recommended,omitempty"`
	Prices              map[string]int64  `json:"prices"`
	FreeStartTokens     int64             `json:"free_start_tokens,omitempty"`
	FreeStartEquivalent string            `json:"free_start_equivalent,omitempty"`
	TokensPerPeriod     int64             `json:"tokens_per_period"`
	Equivalent          string            `json:"equivalent,omitempty"`
	Seats               *int              `json:"seats"`
	Entitlements        []string          `json:"entitlements"`
	Features            []string          `json:"features,omitempty"`
	Limits              map[string]int64  `json:"limits,omitempty"`
	PriceExamplesBDT    map[string]string `json:"price_examples_bdt,omitempty"`
	Note                string            `json:"note,omitempty"`
	Optional            bool              `json:"optional,omitempty"`
	Per                 string            `json:"per,omitempty"`
	RequiresTier        []string          `json:"requires_tier,omitempty"`
}

// PricedAddOn is a priced extra outside the products (an extra seat).
type PricedAddOn struct {
	Code   string           `json:"code"`
	Name   string           `json:"name"`
	Per    string           `json:"per,omitempty"`
	Prices map[string]int64 `json:"prices"`
}

// TierBundle discounts a set of plan tiers.
type TierBundle struct {
	Code        string           `json:"code"`
	Name        string           `json:"name"`
	Tiers       []string         `json:"tiers"`
	Prices      map[string]int64 `json:"prices"`
	List        map[string]int64 `json:"list,omitempty"`
	Description string           `json:"description,omitempty"`
}

// TokenPack is a pack of prepaid tokens.
type TokenPack struct {
	Code   string           `json:"code"`
	Tokens int64            `json:"tokens"`
	Prices map[string]int64 `json:"prices"`
}

// TokenRefundRules are the refund rules of tokens.
type TokenRefundRules struct {
	UnusedTokens      string `json:"unused_tokens,omitempty"`
	DuplicatePayments string `json:"duplicate_payments,omitempty"`
	// UnusedPackRefundBusinessDays: an untouched pack is refunded on the owner's request within this many business days
	// of its purchase (D-1133; 0 = no such refund). Business days: businessdays.go.
	UnusedPackRefundBusinessDays int    `json:"unused_pack_refund_business_days"`
	UnusedPackRefund             string `json:"unused_pack_refund,omitempty"`
	// WeekendDays per country ("default" for the others): sun, mon, tue, wed, thu, fri, sat.
	WeekendDays map[string][]string `json:"weekend_days,omitempty"`
	// PublicHolidays per country (YYYY-MM-DD, the workspace's local dates): an operator-kept calendar; empty = none known.
	PublicHolidays        map[string][]string `json:"public_holidays,omitempty"`
	PlanDowngradeOrCancel string              `json:"plan_downgrade_or_cancel,omitempty"`
}

// TokenOpsRules are the operators' grant and adjustment rules.
type TokenOpsRules struct {
	Grant struct {
		Action                    string   `json:"action,omitempty"`
		Fields                    []string `json:"fields,omitempty"`
		Kinds                     []string `json:"kinds"`
		ReasonRequired            bool     `json:"reason_required"`
		SecondApproverAboveTokens int64    `json:"second_approver_above_tokens"`
	} `json:"grant"`
	Adjust struct {
		Action string   `json:"action,omitempty"`
		Fields []string `json:"fields,omitempty"`
		Note   string   `json:"note,omitempty"`
	} `json:"adjust"`
	Alpha string `json:"alpha,omitempty"`
	Pilot string `json:"pilot,omitempty"`
}

// --- lookups ---------------------------------------------------------------------------------------------------------

// action returns the action with code (an extra unit code returns a synthetic action with the extra's cost).
func (p PricingSettings) action(code string) (TokenAction, bool) {
	for _, a := range p.Actions {
		if a.Code == code {
			return a, true
		}
	}
	return TokenAction{}, false
}

// tier returns a tier and its product.
func (p PricingSettings) tier(code string) (Tier, Product, bool) {
	for _, pr := range p.Products {
		for _, t := range pr.Tiers {
			if t.Code == code {
				return t, pr, true
			}
		}
	}
	return Tier{}, Product{}, false
}

// product returns the product with code.
func (p PricingSettings) product(code string) (Product, bool) {
	for _, pr := range p.Products {
		if pr.Code == code {
			return pr, true
		}
	}
	return Product{}, false
}

// tierOfKind returns the product's first tier of kind.
func (pr Product) tierOfKind(kind string) (Tier, bool) {
	for _, t := range pr.Tiers {
		if t.Kind == kind {
			return t, true
		}
	}
	return Tier{}, false
}

// pack returns the pack with code.
func (p PricingSettings) pack(code string) (TokenPack, bool) {
	for _, k := range p.Packs {
		if k.Code == code {
			return k, true
		}
	}
	return TokenPack{}, false
}

// biggestPack is the pack with the most tokens (the cheapest per token).
func (p PricingSettings) biggestPack() (TokenPack, bool) {
	var best TokenPack
	for _, k := range p.Packs {
		if k.Tokens > best.Tokens {
			best = k
		}
	}
	return best, best.Tokens > 0
}

// currencyList is the catalogue's currencies, sorted.
func (p PricingSettings) currencyList() []string {
	out := make([]string, 0, len(p.Currencies))
	for c := range p.Currencies {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// comingSoon reports whether an action is listed but not metered yet.
func (a TokenAction) comingSoon() bool { return a.Availability == ModuleComingSoon }

// pair returns the conversation pair (the cheaper action and the one that supersedes it) action code belongs to.
func (p PricingSettings) pair(code string) (lower, higher TokenAction, ok bool) {
	a, found := p.action(code)
	if !found {
		return TokenAction{}, TokenAction{}, false
	}
	if a.Supersedes != "" {
		l, ok := p.action(a.Supersedes)
		return l, a, ok
	}
	for _, h := range p.Actions {
		if h.Supersedes == code {
			return a, h, true
		}
	}
	return TokenAction{}, TokenAction{}, false
}

// supersedePairs lists the catalogue's pairs as two parallel slices (cheaper, dearer) for SQL.
func (p PricingSettings) supersedePairs() (lower, higher []string) {
	lower, higher = []string{}, []string{}
	for _, a := range p.Actions {
		if a.Supersedes != "" {
			lower, higher = append(lower, a.Supersedes), append(higher, a.Code)
		}
	}
	return lower, higher
}

// cost is the tokens of one unit of the action for a workspace in country (channel actions cost per country).
func (a TokenAction) cost(country string) int64 {
	if len(a.CountryTokens) > 0 {
		if v, ok := a.CountryTokens[strings.ToUpper(country)]; ok {
			return v
		}
		if v, ok := a.CountryTokens["default"]; ok {
			return v
		}
	}
	return a.Tokens
}

// holdPerUnit is the tokens a reservation holds per unit.
func (a TokenAction) holdPerUnit(country string) int64 {
	c := a.cost(country)
	if a.ReserveTokens > c {
		return a.ReserveTokens
	}
	return c
}

// sourceRank is a bucket source's place in the spending order.
func (p PricingSettings) sourceRank(source string) int {
	order := p.Buckets.ConsumptionOrder
	if len(order) == 0 {
		order = []string{SourceFreeStart, SourceGrant, SourcePlan, SourcePack}
	}
	if i := slices.Index(order, source); i >= 0 {
		return i
	}
	return len(order)
}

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

// --- defaults and schema -----------------------------------------------------------------------------------------------

// pricingDefaults is kb/product/pricing-v2.json (the analyst's PROPOSAL of 2026-12-11), decoded once.
func pricingDefaults() map[string]any {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(pricingV2JSON))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		panic("billing: pricing_v2.json: " + err.Error())
	}
	return normalizeNumbers(m).(map[string]any)
}

// normalizeNumbers turns json.Number into int64 (integers) or float64 so the settings store sees plain values.
func normalizeNumbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = normalizeNumbers(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = normalizeNumbers(e)
		}
		return x
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	}
	return v
}

// pricingSchema is the JSON Schema of setting pricing: the operative fields are typed; the documentation fields are
// free text (they are shown, never computed with).
func pricingSchema() map[string]any {
	str := func(n int) map[string]any { return map[string]any{"type": "string", "maxLength": n} }
	optStr := func(n int) map[string]any { return map[string]any{"type": []any{"string", "null"}, "maxLength": n} }
	code := map[string]any{"type": "string", "pattern": catalogCodeRe.String()}
	codes := map[string]any{"type": "array", "uniqueItems": true, "maxItems": 60, "items": code}
	texts := map[string]any{"type": "array", "maxItems": 60, "items": str(500)}
	priceMap := map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
		"additionalProperties": map[string]any{"type": "integer", "minimum": 0, "maximum": 100_000_000_000},
		"description":          "Price per currency in minor units (paisa, cents), tax-inclusive."}
	nonNeg := map[string]any{"type": "integer", "minimum": 0, "maximum": 1_000_000_000}
	freeObj := map[string]any{"type": "object", "maxProperties": 40}
	action := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "name", "tokens"},
		"properties": map[string]any{
			"code": code, "name": str(80), "tokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 1_000_000},
			"unit": str(120), "definition": str(1000),
			"extra": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "tokens"},
				"properties": map[string]any{"code": code, "tokens": map[string]any{"type": "integer", "minimum": 1}, "unit": str(120)}},
			"metered_by": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9]{1,30}$"}},
			"reserve":    map[string]any{"type": "boolean"}, "reserve_tokens": nonNeg,
			"country_tokens": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^([A-Z]{2}|default)$"},
				"additionalProperties": map[string]any{"type": "integer", "minimum": 1, "maximum": 1_000_000}},
			"availability":                 map[string]any{"type": "string", "enum": []any{ModuleAvailable, ModuleComingSoon}},
			"availability_note":            str(500),
			"metered_only_without_feature": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9_]{1,40}$"},
			"pass_through":                 freeObj, "at_zero": str(500),
			"supersedes": map[string]any{"type": "string", "pattern": catalogCodeRe.String(),
				"description": "The cheaper action this one replaces for the same action id (ai_chat supersedes auto_reply: a customer conversation is charged at the highest type used, never both)."},
		}}
	tier := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "kind", "name", "prices", "entitlements"},
		"properties": map[string]any{
			"code": code, "kind": map[string]any{"type": "string", "enum": []any{TierFree, TierPAYG, TierPlan, TierAddOn}},
			"name": str(80), "recommended": map[string]any{"type": "boolean"}, "prices": priceMap,
			"free_start_tokens": nonNeg, "free_start_equivalent": str(200), "tokens_per_period": nonNeg, "equivalent": str(300),
			"seats":        map[string]any{"type": []any{"integer", "null"}, "minimum": 0, "maximum": 10_000},
			"entitlements": codes,
			"features":     map[string]any{"type": "array", "uniqueItems": true, "maxItems": 60, "items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9_]{1,40}$"}},
			"limits": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[a-z][a-z0-9_]{1,40}$"},
				"additionalProperties": map[string]any{"type": "integer", "minimum": 0}},
			"price_examples_bdt": map[string]any{"type": "object", "additionalProperties": str(40)},
			"note":               str(500), "optional": map[string]any{"type": "boolean"}, "per": str(40), "requires_tier": codes,
		}}
	product := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "name", "tiers"},
		"properties": map[string]any{
			"code": code, "name": str(80), "suite": str(40), "summary": str(500), "requires_product": code,
			"availability": map[string]any{"type": "string", "enum": []any{ModuleAvailable, ModuleComingSoon}}, "note": str(500),
			"tiers": map[string]any{"type": "array", "minItems": 1, "maxItems": 12, "items": tier},
		}}
	bundle := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "name", "tiers", "prices"},
		"properties": map[string]any{"code": code, "name": str(80), "tiers": codes, "prices": priceMap, "list": priceMap, "description": str(500)}}
	pack := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "tokens", "prices"},
		"properties": map[string]any{"code": code, "tokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 100_000_000}, "prices": priceMap}}
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Action tokens (ADR-0027): products and tiers, metered actions and their token costs, token packs and bundles. Default: kb/product/pricing-v2.json, approved by the founders on 2026-12-11. A price edit is a proposal until status is approved again (approved_by, approved_on).",
		"properties": map[string]any{
			"spec": str(60), "version": map[string]any{"type": "integer", "minimum": 1},
			"status":      map[string]any{"type": "string", "enum": []any{CatalogProposal, CatalogApproved}},
			"proposed_by": optStr(200), "proposed_on": optStr(20), "approved_by": optStr(200),
			"approved_on": map[string]any{"type": []any{"string", "null"}, "pattern": "^$|^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
			"note":        str(2000), "decisions": map[string]any{"type": "array", "maxItems": 100, "items": str(20)},
			"currencies": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
				"additionalProperties": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"minor_per_major"},
					"properties": map[string]any{"minor_per_major": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000},
						"tax_included": str(300), "rails": map[string]any{"type": "array", "maxItems": 10, "items": str(20)}}}},
			"country_currency": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"}},
			"annual_months":    intRange(1, 12, "A yearly plan costs this many months (tokens still arrive monthly)."),
			"token": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"name", "list_price_per_1000"},
				"properties": map[string]any{"name": str(60), "name_bn": str(60), "what_it_is": str(1000), "list_price_per_1000": priceMap, "explain_bdt": str(300)}},
			"actions":       map[string]any{"type": "array", "maxItems": 60, "items": action},
			"never_metered": texts,
			"autopilot": map[string]any{"type": "object", "additionalProperties": false,
				"required":    []any{"tokens_per_action", "approvals_inbox", "act_feature", "act_tiers"},
				"description": "The autopilot's terms (D-1681): no token per action, the approvals inbox on every plan, act on the tiers listing act_feature.",
				"properties": map[string]any{"decision": str(20),
					"tokens_per_action": map[string]any{"type": "integer", "const": 0, "description": "D-1681: the autopilot adds no token; a command keeps its own cost."},
					"approvals_inbox":   map[string]any{"type": "string", "enum": []any{AutopilotInboxEveryPlan}},
					"act_feature":       map[string]any{"type": "string", "const": AutopilotActFeature},
					"act_tiers":         codes, "rule": str(1500)}},
			"buckets": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"consumption_order":      map[string]any{"type": "array", "uniqueItems": true, "maxItems": 4, "items": map[string]any{"type": "string", "enum": []any{SourceFreeStart, SourceGrant, SourcePlan, SourcePack}}},
				"within_source":          str(300),
				"free_start_expiry_days": intRange(1, 3650, "Free start tokens expire after this many days."),
				"plan_expiry":            str(300),
				"plan_rollover": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"enabled":    map[string]any{"type": "boolean", "description": "Unused plan tokens carry over once into the following period (D-1131)."},
					"cap_months": intRange(1, 12, "At most this many months of the allowance of the plan held carry over."),
					"rule":       str(1500)}},
				"pack_expiry_days": intRange(1, 3650, "Pack tokens expire after this many days."),
				"grant_expiry":     str(300), "yearly_plans_grant": str(300), "overdraft": str(500),
				"transferable": map[string]any{"type": "boolean", "const": false}, "cash_redeemable": map[string]any{"type": "boolean", "const": false},
			}},
			"balance_notices": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"low_when": str(500), "low_percent": intRange(0, 100, ""), "low_floor_tokens": nonNeg,
				"notices": texts, "channels": texts, "charged": map[string]any{"type": "boolean"},
			}},
			"modes":     freeObj,
			"products":  map[string]any{"type": "array", "maxItems": 30, "items": product},
			"add_ons":   map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"code", "name", "prices"}, "properties": map[string]any{"code": code, "name": str(80), "per": str(40), "prices": priceMap}}},
			"seat_rule": str(500), "token_rule": str(500),
			"bundles":     map[string]any{"type": "array", "maxItems": 20, "items": bundle},
			"bundle_rule": str(500),
			"packs":       map[string]any{"type": "array", "maxItems": 20, "items": pack},
			"pack_rule":   str(500),
			"upgrades":    map[string]any{"type": "object", "additionalProperties": str(1000)},
			"refunds": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"unused_tokens": str(1000), "duplicate_payments": str(1000),
				"unused_pack_refund_business_days": intRange(0, 30, "An untouched pack is refunded on request within this many business days of its purchase (D-1133); 0 = never."),
				"unused_pack_refund":               str(1500),
				"weekend_days": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^([A-Z]{2}|default)$"},
					"additionalProperties": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 6,
						"items": map[string]any{"type": "string", "enum": []any{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}}},
				"public_holidays": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{2}$"},
					"description": "Public holidays per country (YYYY-MM-DD) that are not business days for the pack refund window.",
					"additionalProperties": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 60,
						"items": map[string]any{"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"}}},
				"plan_downgrade_or_cancel": str(1000),
			}},
			"ops": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"grant": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"action": str(80), "fields": texts, "kinds": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 20, "items": code},
					"reason_required": map[string]any{"type": "boolean"}, "second_approver_above_tokens": nonNeg}},
				"adjust": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"action": str(80), "fields": texts, "note": str(500)}},
				"alpha": str(500), "pilot": str(500),
			}},
			"accounting": map[string]any{"type": "object", "additionalProperties": str(1000)},
			"invariants": texts,
			"replaces":   str(1000),
		}}
}
