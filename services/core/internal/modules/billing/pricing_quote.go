package billing

import (
	"slices"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Quotes of v2 tiers (ADR-0027 §3, "the configurator's quote extended to tiers"): a selection of product tiers priced
// per currency with the bundle and pilot discounts, the seats (the highest tier's, not summed, plus extra seats), the
// tokens (plans' monthly tokens summed; Free start's one-time tokens), the features and the module entitlements. The
// result is a v1 Quote (one line per tier; the tax is decided exactly as an invoice's) plus TierQuoteDetail. Tiers are
// sold (tiers_sale.go) while the catalogue is approved (since D-1130, 2026-12-11); a proposal is quoted, not sold.

// TierQuoteInput is a tier selection to price.
type TierQuoteInput struct {
	Tiers    []string `json:"tiers"`
	Currency string   `json:"currency"`
	Interval string   `json:"interval"` // month (default) | year (annual_months months; tokens still monthly)
	Pilot    bool     `json:"pilot,omitempty"`
	// ExtraSeats beyond the tiers' seats (add-on extra_seat).
	ExtraSeats int `json:"extra_seats,omitempty"`
	// Outlets of an add-on tier per outlet (POS); default 1.
	Outlets int `json:"outlets,omitempty"`
}

// TierQuoteDetail is what a tier selection gives.
type TierQuoteDetail struct {
	Tiers []string `json:"tiers"`
	// Products maps each product to its tier.
	Products map[string]string `json:"products"`
	// TokensPerPeriod: the plans' monthly tokens (one balance); FreeStartTokens: the one-time grants of the products.
	TokensPerPeriod int64 `json:"tokens_per_period"`
	FreeStartTokens int64 `json:"free_start_tokens"`
	// Seats: the highest tier's seats plus extra seats (not added up across products).
	Seats    int      `json:"seats"`
	Features []string `json:"features"`
	// Modules are the catalogue modules the tiers switch on (entitlements).
	Modules []string `json:"modules"`
	// Purchasable: the v2 catalogue is approved (status), so the tiers are sold; a proposal is only quoted.
	Purchasable bool                 `json:"purchasable"`
	Status      CatalogPricingStatus `json:"status"`
}

// errUnknownTier is the 400 for a tier the catalogue does not have.
func errUnknownTier(code string) error {
	return apperr.Invalid("unknown tier", apperr.Field("tiers", "unknown", "no tier "+code+" in the catalogue"))
}

// quoteTiers prices a tier selection (pure). Errors: 400 unknown tier; 422 one_tier_per_product, module_not_available
// (a coming-soon product), tier_requires (an add-on without the tier it needs), currency_not_offered.
func (p PricingSettings) quoteTiers(cat CatalogSettings, in TierQuoteInput) (Quote, TierQuoteDetail, error) {
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	interval := orStr(in.Interval, IntervalMonth)
	if interval != IntervalMonth && interval != IntervalYear {
		return Quote{}, TierQuoteDetail{}, apperr.Invalid("invalid interval", apperr.Field("interval", "invalid", "month or year"))
	}
	if _, ok := p.Currencies[cur]; !ok {
		return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("currency_not_offered", "tiers are not sold in "+orStr(cur, "this currency")).
			WithMeta("currency", cur).WithMeta("offered", p.currencyList())
	}
	if len(in.Tiers) > 30 || in.ExtraSeats < 0 || in.ExtraSeats > 1000 || in.Outlets < 0 || in.Outlets > 1000 {
		return Quote{}, TierQuoteDetail{}, apperr.Invalid("invalid selection", apperr.Field("tiers", "invalid", "at most 30 tiers, 1000 seats or outlets"))
	}
	months := int64(1)
	if interval == IntervalYear {
		months = int64(max(p.AnnualMonths, 1))
		if p.AnnualMonths <= 0 {
			months = 12
		}
	}
	type pick struct {
		t      Tier
		p      Product
		reason string
		by     string
	}
	picked := map[string]pick{} // product → tier
	for _, code := range in.Tiers {
		t, pr, ok := p.tier(code)
		if !ok {
			return Quote{}, TierQuoteDetail{}, errUnknownTier(code)
		}
		if prev, dup := picked[pr.Code]; dup && prev.t.Code != code {
			return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("one_tier_per_product",
				"choose one tier of "+pr.Name+" ("+prev.t.Code+" or "+code+")").WithMeta("product", pr.Code)
		}
		if pr.Availability == ModuleComingSoon {
			return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("module_not_available", pr.Name+" is coming soon").WithMeta("tier", code)
		}
		picked[pr.Code] = pick{t: t, p: pr, reason: ReasonSelected}
	}
	// a product another needs (owlLIVE needs owlKEEPER) joins on its Free start; owlERP (the base) and owlEDU always join
	for _, pk := range picked {
		if rp := pk.p.RequiresProduct; rp != "" {
			if _, ok := picked[rp]; !ok {
				if pr, ok := p.product(rp); ok {
					if t, ok := pr.tierOfKind(TierFree); ok {
						picked[rp] = pick{t: t, p: pr, reason: ReasonRequired, by: pk.t.Code}
					}
				}
			}
		}
	}
	for code, reason := range map[string]string{"erp": ReasonCore, "edu": ReasonFree} {
		if _, ok := picked[code]; ok {
			continue
		}
		if pr, ok := p.product(code); ok {
			if t, ok := pr.tierOfKind(TierFree); ok {
				picked[code] = pick{t: t, p: pr, reason: reason}
			}
		}
	}
	for _, pk := range picked {
		if len(pk.t.RequiresTier) > 0 && !slices.ContainsFunc(pk.t.RequiresTier, func(rt string) bool {
			_, rp, ok := p.tier(rt)
			return ok && picked[rp.Code].t.Code == rt
		}) {
			return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("tier_requires", pk.t.Name+" needs "+strings.Join(pk.t.RequiresTier, " or ")).
				WithMeta("tier", pk.t.Code).WithMeta("requires", pk.t.RequiresTier)
		}
	}
	q := Quote{Currency: cur, Interval: interval, Lines: []QuoteLine{}, SwitchedOff: []string{}, Limits: map[string]int64{}, CatalogStatus: p.Status}
	det := TierQuoteDetail{Tiers: []string{}, Products: map[string]string{}, Features: []string{}, Modules: []string{}, Status: p.Status,
		Purchasable: p.Status == CatalogApproved}
	entitled, features, mods := map[string]bool{}, map[string]bool{}, map[string]bool{}
	limits := tierLimits{} // as the purchase's entitlements will hold them (tierEntitlements)
	have := map[string]bool{}
	for _, pr := range p.Products { // catalogue order
		pk, ok := picked[pr.Code]
		if !ok {
			continue
		}
		t := pk.t
		price, ok := t.Prices[cur]
		if !ok {
			return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("currency_not_offered", t.Code+" has no price in "+cur).WithMeta("currency", cur)
		}
		qty := int64(1)
		if t.Kind == TierAddOn && in.Outlets > 0 {
			qty = int64(in.Outlets)
		}
		l := QuoteLine{Code: t.Code, Name: pr.Name + " · " + t.Name, Suite: pr.Code, Kind: t.Kind, Reason: pk.reason, RequiredBy: pk.by,
			ListMinor: price * months * qty}
		l.AmountMinor = l.ListMinor
		q.Lines = append(q.Lines, l)
		q.ListMinor += l.ListMinor
		have[t.Code] = true
		det.Tiers = append(det.Tiers, t.Code)
		det.Products[pr.Code] = t.Code
		det.TokensPerPeriod += t.TokensPerPeriod * qty
		if free, ok := pr.tierOfKind(TierFree); ok {
			det.FreeStartTokens += free.FreeStartTokens
		}
		if t.Seats != nil && *t.Seats > det.Seats {
			det.Seats = *t.Seats
		}
		for _, f := range t.Features {
			features[f] = true
		}
		for _, e := range t.Entitlements {
			mods[e] = true
			if m, ok := cat.module(e); ok && len(m.Modules) > 0 {
				for _, id := range m.Modules {
					entitled[id] = true
				}
			} else {
				entitled[e] = true
			}
		}
		limits.add(t, qty)
	}
	q.Limits = limits.merged()
	if in.ExtraSeats > 0 {
		for _, a := range p.AddOns {
			if a.Code != "extra_seat" {
				continue
			}
			price, ok := a.Prices[cur]
			if !ok {
				return Quote{}, TierQuoteDetail{}, apperr.Unprocessable("currency_not_offered", "extra seats have no price in "+cur)
			}
			l := QuoteLine{Code: a.Code, Name: a.Name, Suite: "seats", Kind: TierAddOn, Reason: ReasonSelected,
				ListMinor: price * months * int64(in.ExtraSeats)}
			l.AmountMinor = l.ListMinor
			q.Lines = append(q.Lines, l)
			q.ListMinor += l.ListMinor
			det.Seats += in.ExtraSeats
		}
	}
	// the bundle with the largest saving whose tiers are all selected
	var best *TierBundle
	var bestSaving int64
	for i := range p.Bundles {
		b := p.Bundles[i]
		bp, ok := b.Prices[cur]
		if !ok {
			continue
		}
		var sum int64
		all := true
		for _, code := range b.Tiers {
			t, _, ok := p.tier(code)
			if !ok || !have[code] {
				all = false
				break
			}
			sum += t.Prices[cur] * months
		}
		if all {
			if saving := sum - bp*months; saving > bestSaving {
				best, bestSaving = &p.Bundles[i], saving
			}
		}
	}
	if best != nil {
		var idx []int
		var weights []int64
		for i, l := range q.Lines {
			if slices.Contains(best.Tiers, l.Code) {
				idx = append(idx, i)
				weights = append(weights, l.ListMinor)
			}
		}
		price := best.Prices[cur] * months
		for j, a := range allocate(price, weights) {
			q.Lines[idx[j]].AmountMinor, q.Lines[idx[j]].Bundle = a, best.Code
		}
		q.Bundle = &QuoteBundle{Code: best.Code, Name: best.Name, ListMinor: price + bestSaving, PriceMinor: price, SavingMinor: bestSaving}
		q.BundleSavingMinor = bestSaving
	}
	var after int64
	for _, l := range q.Lines {
		after += l.AmountMinor
	}
	if in.Pilot && after > 0 {
		disc := after // the pilot is free until charging starts (CF-24), then discount_bps off
		if cat.Pilot.Charging {
			disc = roundBps(after, cat.Pilot.DiscountBps)
		}
		if disc > 0 {
			var idx []int
			var weights []int64
			for i, l := range q.Lines {
				if l.AmountMinor > 0 {
					idx = append(idx, i)
					weights = append(weights, l.AmountMinor)
				}
			}
			for j, d := range allocate(disc, weights) {
				q.Lines[idx[j]].AmountMinor -= d
			}
			q.PilotDiscountMinor = disc
		}
	}
	for _, l := range q.Lines {
		q.PriceMinor += l.AmountMinor
	}
	q.Entitled = sortedKeys(entitled)
	det.Features, det.Modules = sortedKeys(features), sortedKeys(mods)
	return q, det, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// --- the catalogue view of tokens (public and tenant) ---------------------------------------------------------------------

// TokenActionView is a metered action priced for one country.
type TokenActionView struct {
	Code         string `json:"code"`
	Name         string `json:"name"`
	Tokens       int64  `json:"tokens"` // for the country of the view
	Unit         string `json:"unit,omitempty"`
	Definition   string `json:"definition,omitempty"`
	Reserve      bool   `json:"reserve"`
	Availability string `json:"availability" ts:"'available' | 'coming_soon'"`
	AtZero       string `json:"at_zero,omitempty"`
	// IncludedWith: a feature that makes the action unmetered (full_shield, live_unlimited).
	IncludedWith string `json:"included_with,omitempty"`
	ExtraTokens  int64  `json:"extra_tokens,omitempty"`
	ExtraUnit    string `json:"extra_unit,omitempty"`
	// PriceMinor is the action's list price in the view's currency at the smallest pack (tokens × list per 1,000 / 1,000),
	// rounded half to even to whole minor units (N-10): abroad a few tokens cost a fraction of a cent (an auto-reply, 3
	// tokens at US$6 per 1,000, is 1.8 cents: 2; a WhatsApp update in the US, 0.6 cents: 1). PricePer1000Minor is exact.
	PriceMinor int64 `json:"price_minor"`
	// PricePer1000Minor is the list price of 1,000 such actions at the smallest pack (tokens × list per 1,000), exact:
	// an auto-reply in USD is 1800 (US$18 per 1,000, US$0.018 each). Show a single action's price from it.
	PricePer1000Minor int64 `json:"price_per_1000_minor" ts:"?"`
	// Supersedes: the cheaper action this one replaces for the same customer conversation (ai_chat → auto_reply): a
	// conversation is charged at the highest type used in it, never both (founders, 2026-12-12).
	Supersedes string `json:"supersedes,omitempty"`
}

// TierView is a tier priced in one currency.
type TierView struct {
	Code            string           `json:"code"`
	Kind            TierKind         `json:"kind"`
	Name            string           `json:"name"`
	Recommended     bool             `json:"recommended,omitempty"`
	MonthlyMinor    int64            `json:"monthly_minor"`
	YearlyMinor     int64            `json:"yearly_minor"`
	TokensPerPeriod int64            `json:"tokens_per_period"`
	FreeStartTokens int64            `json:"free_start_tokens,omitempty"`
	Equivalent      string           `json:"equivalent,omitempty"`
	Seats           *int             `json:"seats"`
	Entitlements    []string         `json:"entitlements"`
	Features        []string         `json:"features"`
	Limits          map[string]int64 `json:"limits,omitempty"`
	Per             string           `json:"per,omitempty"`
	RequiresTier    []string         `json:"requires_tier,omitempty"`
	// Current: the workspace holds it (tenant view only).
	Current bool `json:"current,omitempty"`
}

// ProductView is a product with its tiers.
type ProductView struct {
	Code            string     `json:"code"`
	Name            string     `json:"name"`
	Suite           string     `json:"suite,omitempty"`
	Summary         string     `json:"summary,omitempty"`
	Availability    string     `json:"availability" ts:"'available' | 'coming_soon'"`
	RequiresProduct string     `json:"requires_product,omitempty"`
	Tiers           []TierView `json:"tiers"`
}

// PackView is a token pack priced in one currency.
type PackView struct {
	Code       string `json:"code"`
	Tokens     int64  `json:"tokens"`
	PriceMinor int64  `json:"price_minor"`
	Per1000    int64  `json:"per_1000_minor"` // the price per 1,000 tokens, rounded half to even (fracMinor)
	ExpiryDays int    `json:"expiry_days"`
}

// TierBundleView is a bundle of plan tiers priced in one currency.
type TierBundleView struct {
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Tiers        []string `json:"tiers"`
	MonthlyMinor int64    `json:"monthly_minor"`
	ListMinor    int64    `json:"list_minor"`
	SavingMinor  int64    `json:"saving_minor"`
}

// TokenCatalogView is the v2 part of the catalogue views.
type TokenCatalogView struct {
	Status           string            `json:"status"` // proposal | approved
	TokenName        string            `json:"token_name"`
	TokenNameBN      string            `json:"token_name_bn,omitempty"`
	TokenWhat        string            `json:"token_what,omitempty"`
	ListPricePer1000 int64             `json:"list_price_per_1000_minor"`
	Actions          []TokenActionView `json:"actions"`
	NeverMetered     []string          `json:"never_metered"`
	Products         []ProductView     `json:"products"`
	Packs            []PackView        `json:"packs"`
	Bundles          []TierBundleView  `json:"bundles"`
	AnnualMonths     int               `json:"annual_months"`
	// PlanRollover: unused plan tokens carry over once (D-1131); PackRefundBusinessDays: an untouched pack is refundable on
	// request within this many business days (D-1133; 0: never). The pricing page states both from here (N-11).
	PlanRollover           PlanRollover `json:"plan_rollover"`
	PackRefundBusinessDays int          `json:"pack_refund_business_days"`
}

// fracMinor is minor × num / den in whole minor units, rounded half to even like all money (Contract §5, money.MulFrac):
// an action's price from the price per 1,000 tokens, a pack's price per 1,000 tokens (N-10). 0 on overflow.
func fracMinor(minor, num, den int64, currency string) int64 {
	m, err := money.New(minor, currency).MulFrac(num, den)
	if err != nil {
		return 0
	}
	return m.Minor
}

// tokenCatalog renders the v2 catalogue in one currency for one country (nil when it is not configured).
func (p PricingSettings) tokenCatalog(currency, country string, held map[string]bool) *TokenCatalogView {
	if len(p.Products) == 0 {
		return nil
	}
	months := int64(max(p.AnnualMonths, 1))
	v := &TokenCatalogView{Status: p.Status, TokenName: p.Token.Name, TokenNameBN: p.Token.NameBN, TokenWhat: p.Token.WhatItIs,
		ListPricePer1000: p.Token.ListPricePer1000[currency], Actions: []TokenActionView{}, NeverMetered: append([]string{}, p.NeverMetered...),
		Products: []ProductView{}, Packs: []PackView{}, Bundles: []TierBundleView{}, AnnualMonths: p.AnnualMonths,
		PlanRollover:           PlanRollover{Enabled: p.Buckets.PlanRollover.Enabled, CapMonths: p.Buckets.PlanRollover.CapMonths},
		PackRefundBusinessDays: p.Refunds.UnusedPackRefundBusinessDays}
	for _, a := range p.Actions {
		av := TokenActionView{Code: a.Code, Name: a.Name, Tokens: a.cost(country), Unit: a.Unit, Definition: a.Definition, Reserve: a.Reserve,
			Availability: orStr(a.Availability, ModuleAvailable), AtZero: a.AtZero, IncludedWith: a.MeteredOnlyWithoutFeature, Supersedes: a.Supersedes}
		av.PricePer1000Minor = av.Tokens * v.ListPricePer1000
		av.PriceMinor = fracMinor(v.ListPricePer1000, av.Tokens, 1000, currency)
		if a.Extra != nil {
			av.ExtraTokens, av.ExtraUnit = a.Extra.Tokens, a.Extra.Unit
		}
		v.Actions = append(v.Actions, av)
	}
	for _, pr := range p.Products {
		pv := ProductView{Code: pr.Code, Name: pr.Name, Suite: pr.Suite, Summary: pr.Summary, Availability: orStr(pr.Availability, ModuleAvailable),
			RequiresProduct: pr.RequiresProduct, Tiers: []TierView{}}
		for _, t := range pr.Tiers {
			pv.Tiers = append(pv.Tiers, TierView{Code: t.Code, Kind: t.Kind, Name: t.Name, Recommended: t.Recommended,
				MonthlyMinor: t.Prices[currency], YearlyMinor: t.Prices[currency] * months, TokensPerPeriod: t.TokensPerPeriod,
				FreeStartTokens: t.FreeStartTokens, Equivalent: orStr(t.Equivalent, t.FreeStartEquivalent), Seats: t.Seats,
				Entitlements: append([]string{}, t.Entitlements...), Features: append([]string{}, t.Features...), Limits: t.Limits, Per: t.Per,
				RequiresTier: t.RequiresTier, Current: held[t.Code]})
		}
		v.Products = append(v.Products, pv)
	}
	days := p.Buckets.PackExpiryDays
	for _, k := range p.Packs {
		price := k.Prices[currency]
		v.Packs = append(v.Packs, PackView{Code: k.Code, Tokens: k.Tokens, PriceMinor: price, Per1000: fracMinor(price, 1000, max(k.Tokens, 1), currency), ExpiryDays: days})
	}
	for _, b := range p.Bundles {
		var sum int64
		for _, code := range b.Tiers {
			if t, _, ok := p.tier(code); ok {
				sum += t.Prices[currency]
			}
		}
		price := b.Prices[currency]
		v.Bundles = append(v.Bundles, TierBundleView{Code: b.Code, Name: b.Name, Description: b.Description, Tiers: append([]string{}, b.Tiers...),
			MonthlyMinor: price, ListMinor: sum, SavingMinor: sum - price})
	}
	return v
}
