package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Product tiers on sale (founders' D-1130 of 2026-12-11: the v2 prices are approved, ADR-0027 §3). A workspace buys the
// tiers of its products (plans, Pay as you go, add-ons such as extra seats) through the modular envelope it already has:
// the subscription's plan is "modules", its ITEMS carry the tiers (one item per tier, code tier_<tier>, an add-on with its
// quantity), its invoices one line per tier, and the v1 machinery — rail, period, renewal invoices, dunning, refunds, the
// card subscription — runs unchanged. Prices come from the v2 catalogue (setting pricing), never from the v1 module
// prices; entitlements are the tiers' modules; seats are the highest tier's plus extra seats (D-1134).
//
//   - Buying (no running paid selection: a trial, the free plan, a cancelled workspace): a purchase invoice for the
//     selection (subscribe), paid by bKash or Nagad in Bangladesh or by card elsewhere; the tiers start when it is paid.
//     Nothing to pay (Pay as you go only, or the pilot before charging, CF-24): they start at once.
//   - Changing tiers during a paid period ("like Claude's", P2-09): a selection that costs MORE starts at once with a
//     prorated charge for the difference (an upgrade invoice; at once when nothing is due); one that costs the same or
//     less starts with the next period (the running period keeps what was paid for). Fewer extra seats or outlets apply at
//     once (seat limits are warned about, never enforced: D-1315) and are billed less from the next period.
//   - A paid v1 module selection or a paying ladder plan moves to tiers at the end of its period (its price was paid).
//   - The pilot (D-1136) pays 50 % of the plan fee for 6 months once charging starts (catalog.pilot); token packs are
//     always at list price. The alpha plan is managed by Owletly and never buys (it charges nothing); in test mode only
//     sandbox money moves.
//   - Bangladeshi workspaces buy tiers by bKash or Nagad (the card contingency sells v1 modules only).
//
// Item codes are prefixed (tier_keeper): the catalogues share codes (connect, live are both a v1 module and a tier), and
// a prefix keeps every item, invoice line and card-subscription code unambiguous.

// tierItemPrefix marks an item, invoice line or card-subscription code that is a v2 tier (or a priced add-on).
const tierItemPrefix = "tier_"

// tierItemCode is the item code of a tier.
func tierItemCode(tier string) string { return tierItemPrefix + tier }

// tierOfItem is the tier an item code carries.
func tierOfItem(code string) (string, bool) {
	if !strings.HasPrefix(code, tierItemPrefix) {
		return "", false
	}
	return strings.TrimPrefix(code, tierItemPrefix), true
}

// anyTierItem reports whether codes carry tiers (a tier selection; mixed selections are refused where they are built).
func anyTierItem(codes []string) bool {
	return slices.ContainsFunc(codes, func(c string) bool { return strings.HasPrefix(c, tierItemPrefix) })
}

// allTierItems reports whether every code carries a tier.
func allTierItems(codes []string) bool {
	return !slices.ContainsFunc(codes, func(c string) bool { return !strings.HasPrefix(c, tierItemPrefix) })
}

// isAddOn reports whether code is a priced add-on outside the products (extra_seat).
func (p PricingSettings) isAddOn(code string) bool {
	return slices.ContainsFunc(p.AddOns, func(a PricedAddOn) bool { return a.Code == code })
}

// tierInput turns item codes and quantities into a tier quote's input (extra seats and outlets from their quantities).
func (p PricingSettings) tierInput(codes []string, qty map[string]int, currency, interval string, pilot bool) (TierQuoteInput, error) {
	in := TierQuoteInput{Currency: currency, Interval: interval, Pilot: pilot}
	for _, c := range codes {
		t, ok := tierOfItem(c)
		if !ok {
			return TierQuoteInput{}, apperr.Unprocessable("tiers_and_modules", "a selection holds product tiers or v1 modules, not both").WithMeta("code", c)
		}
		switch {
		case p.isAddOn(t):
			if t == "extra_seat" {
				in.ExtraSeats = max(qty[c], 1)
			}
		default:
			in.Tiers = append(in.Tiers, t)
			if tt, _, ok := p.tier(t); ok && tt.Kind == TierAddOn && qty[c] > 1 {
				in.Outlets = qty[c]
			}
		}
	}
	return in, nil
}

// itemQuote is a tier quote whose line codes are item codes (tier_…), with each line's quantity.
func itemQuote(q Quote, in TierQuoteInput) Quote {
	out := q
	out.Lines = make([]QuoteLine, len(q.Lines))
	for i, l := range q.Lines {
		l.Code = tierItemCode(l.Code)
		switch {
		case l.Code == tierItemCode("extra_seat"):
			l.Quantity = max(in.ExtraSeats, 1)
		case l.Kind == TierAddOn && in.Outlets > 1:
			l.Quantity = in.Outlets
		}
		out.Lines[i] = l
	}
	return out
}

// tierQuoteFor prices a tier selection (item codes) for a subscription at t (its currency, interval and pilot terms).
func (s Settings) tierQuoteFor(sub Subscription, codes []string, qty map[string]int, at time.Time) (Quote, TierQuoteDetail, error) {
	in, err := s.Pricing.tierInput(codes, qty, sub.Currency, orStr(sub.Interval, IntervalMonth), sub.pilotAt(at))
	if err != nil {
		return Quote{}, TierQuoteDetail{}, err
	}
	q, det, err := s.Pricing.quoteTiers(s.Catalog, in)
	if err != nil {
		return Quote{}, TierQuoteDetail{}, err
	}
	return itemQuote(q, in), det, nil
}

// quantities maps item codes to their quantities.
func quantities(items []Item) map[string]int {
	out := map[string]int{}
	for _, it := range items {
		out[it.Code] = max(it.Quantity, 1)
	}
	return out
}

// lineQuantities maps quote line codes to their quantities.
func lineQuantities(q Quote) map[string]int {
	out := map[string]int{}
	for _, l := range q.Lines {
		out[l.Code] = max(l.Quantity, 1)
	}
	return out
}

// tierEntitlements are what tier items give (never fails on a price): the tiers' modules (with owlERP's and owlEDU's Free
// start always held), seats = the highest tier's seats plus extra seats (D-1134), POS outlets = the outlets the plans include
// plus the outlets bought (track B9), the tiers' other limits (the highest).
func (p PricingSettings) tierEntitlements(codes []string, qty map[string]int) ([]string, map[string]int64) {
	held := map[string]string{} // product → tier
	extra := 0
	for _, c := range codes {
		t, ok := tierOfItem(c)
		if !ok {
			continue
		}
		if p.isAddOn(t) {
			if t == "extra_seat" {
				extra += max(qty[c], 1)
			}
			continue
		}
		if _, pr, ok := p.tier(t); ok {
			held[pr.Code] = t
		}
	}
	for _, base := range []string{"erp", "edu"} {
		if _, ok := held[base]; !ok {
			if pr, ok := p.product(base); ok {
				if t, ok := pr.tierOfKind(TierFree); ok {
					held[base] = t.Code
				}
			}
		}
	}
	mods := map[string]bool{}
	limits := tierLimits{}
	seats := 0
	for _, code := range held {
		t, _, ok := p.tier(code)
		if !ok {
			continue
		}
		for _, e := range t.Entitlements {
			mods[e] = true
		}
		seats = max(seats, seatsOf(t))
		limits.add(t, int64(max(qty[tierItemCode(code)], 1)))
	}
	out := limits.merged()
	out[LimitSeats] = int64(seats + extra)
	return sortedKeys(mods), out
}

// limitPOSOutletsIncluded is a plan tier's published "POS outlets included" (pricing v2: ERP Pro's 1). It is not a limit
// key of its own: tierLimits adds it to the outlets bought as the pos_outlets limit.
const limitPOSOutletsIncluded = "pos_outlets_included"

// tierLimits merges the limits of the tiers a selection holds, the same way for the quote and for the entitlements a
// purchase grants: the highest of each, except POS outlets (track B9), which add up: the outlets the plans include
// (pos_outlets_included) plus the outlets bought (the add-on's pos_outlets × its quantity, as D-1134 does for seats).
// A selection with neither has no outlet limit (unlimited).
type tierLimits struct {
	m       map[string]int64
	outlets int64
	counted bool
}

// add takes one held tier, bought qty times (only an add-on's quantity counts).
func (l *tierLimits) add(t Tier, qty int64) {
	if l.m == nil {
		l.m = map[string]int64{}
	}
	for k, v := range t.Limits {
		switch {
		case k == limitPOSOutletsIncluded: // the outlets a plan includes (ERP Pro: 1)
			l.outlets += v
			l.counted = true
		case k == LimitPOSOutlets && t.Kind == TierAddOn: // outlets bought, per outlet
			l.outlets += v * max(qty, 1)
			l.counted = true
		default:
			l.m[k] = max(l.m[k], v)
		}
	}
}

// merged is the limits as one map (pos_outlets set when a tier included or sold outlets).
func (l *tierLimits) merged() map[string]int64 {
	out := map[string]int64{}
	for k, v := range l.m {
		out[k] = v
	}
	if l.counted {
		out[LimitPOSOutlets] = l.outlets
	}
	return out
}

// itemListMinor is an item's list price per interval: a tier's (tierListMinor) or a v1 module's catalogue price.
func (s Settings) itemListMinor(code, currency, interval string, qty int) int64 {
	if _, ok := tierOfItem(code); ok {
		return s.tierListMinor(code, currency, interval, qty)
	}
	m, _ := s.Catalog.module(code)
	return m.Prices[currency] * s.Catalog.months(interval)
}

// tierListMinor is an item's list price per interval (its tier's price × months × quantity; 0 when unknown).
func (s Settings) tierListMinor(code, currency, interval string, qty int) int64 {
	t, ok := tierOfItem(code)
	if !ok {
		return 0
	}
	months := int64(1)
	if interval == IntervalYear {
		months = int64(max(s.Pricing.AnnualMonths, 1))
	}
	var price int64
	if tt, _, ok := s.Pricing.tier(t); ok {
		price = tt.Prices[currency]
	}
	for _, a := range s.Pricing.AddOns {
		if a.Code == t {
			price = a.Prices[currency]
		}
	}
	return price * months * int64(max(qty, 1))
}

// tierLines turns a tier quote into invoice lines for [start, end): every billed tier, also at no cost (a Pay as you go
// tier travels with the invoice, so paying it starts exactly the selection), with its units.
func tierLines(q Quote, cfg Settings, rail string, start, end time.Time, note string, keepZero bool) []InvoiceLine {
	loc := cfg.issuer(rail).location()
	period := fmt.Sprintf("%s – %s", start.In(loc).Format("2 Jan 2006"), end.In(loc).Format("2 Jan 2006"))
	var out []InvoiceLine
	for _, l := range q.Lines {
		if l.Kind == TierFree || (l.AmountMinor <= 0 && !keepZero) {
			continue
		}
		name := l.Name
		if l.Quantity > 1 {
			name = fmt.Sprintf("%s × %d", l.Name, l.Quantity)
		}
		desc := fmt.Sprintf("%s (%s)", name, period)
		if note != "" {
			desc = fmt.Sprintf("%s, %s (%s)", name, note, period)
		}
		out = append(out, InvoiceLine{Code: l.Code, ListAmountMinor: l.ListMinor, Description: desc, Quantity: 1, Units: l.Quantity,
			UnitAmountMinor: l.AmountMinor, AmountMinor: l.AmountMinor})
	}
	return out
}

// configureTiers is POST /v1/billing/subscription/modules with tiers (owner): buy or change product tiers.
func (s *service) configureTiers(ctx context.Context, cfg Settings, tenantID uuid.UUID, in ModulesInput) (ModulesResult, error) {
	if err := cfg.pricingErr(); err != nil {
		return ModulesResult{}, err
	}
	if cfg.Pricing.Status != CatalogApproved {
		return ModulesResult{}, apperr.Unprocessable("tiers_not_on_sale",
			"product tiers are quoted (POST /v1/billing/quote) but not sold until the founders approve their prices; choose modules, or buy a token pack").
			WithMeta("pricing_status", cfg.Pricing.Status)
	}
	if len(in.Modules) > 0 || len(in.SwitchOff) > 0 {
		return ModulesResult{}, apperr.Invalid("tiers or modules", apperr.Field("modules", "invalid", "choose product tiers or v1 modules, not both"))
	}
	modPlan, ok := cfg.modularPlan()
	if !ok {
		return ModulesResult{}, apperr.Unavailable("catalog_not_configured", "the modular plan is not configured (settings plans)")
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	if p, ok := cfg.plan(sub.PlanCode); ok && p.AdminOnly {
		// the alpha (and any plan an operator manages) charges nothing and never buys
		return ModulesResult{}, apperr.Conflict("plan_managed_by_owletly", "the "+p.Name+" plan is managed by the Owletly team and includes every module")
	}
	if isWalletRail(sub.Rail) && sub.Contingency == "" && strings.EqualFold(in.Provider, contracts.AccountStripe) {
		return ModulesResult{}, apperr.Unprocessable("tiers_by_card_not_offered", "pay product plans with bKash or Nagad")
	}
	if sub.unpaid() {
		return ModulesResult{}, apperr.Conflict("subscription_unpaid", "pay the open invoice before changing your plan")
	}
	if _, ok := modPlan.price(sub.Currency); !ok {
		return ModulesResult{}, apperr.Unprocessable("plan_not_available", "plans are not sold in "+sub.Currency)
	}
	now := s.now()
	paidModular := sub.modular() && sub.Status == StatusActive && !sub.CancelAtPeriodEnd
	interval := orStr(in.Interval, IntervalMonth)
	if paidModular {
		if in.Interval != "" && in.Interval != sub.Interval {
			return ModulesResult{}, apperr.Unprocessable("interval_change_at_renewal",
				"a paid selection keeps its billing interval until it renews; change the interval after the period ends")
		}
		interval = sub.Interval
	}
	tin := TierQuoteInput{Tiers: in.Tiers, Currency: sub.Currency, Interval: interval, Pilot: sub.pilotAt(now), ExtraSeats: in.ExtraSeats, Outlets: in.Outlets}
	raw, det, err := cfg.Pricing.quoteTiers(cfg.Catalog, tin)
	if err != nil {
		return ModulesResult{}, err
	}
	q := itemQuote(raw, tin)
	withDetail := func(res ModulesResult, err error) (ModulesResult, error) {
		if err == nil {
			res.Quote.Tiers = &det
		}
		return res, err
	}
	if sub.providerManaged() || sub.Contingency != "" || !isWalletRail(sub.Rail) {
		return withDetail(s.stripeSelection(ctx, cfg, sub, in, &q))
	}
	var items []Item
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		items, err = s.st.items(ctx, tx, tenantID)
		return err
	}); err != nil {
		return ModulesResult{}, err
	}
	chg := ModuleChange{Kind: ChangeNone, Added: []string{}, Removed: []string{}, Restored: []string{}, SwitchedOff: []string{}, SwitchedOn: []string{}}
	billed := codesOf(items, ItemActive, ItemRemoving)
	switch {
	case paidModular && len(billed) > 0 && allTierItems(billed):
		return withDetail(s.changeTiers(ctx, cfg, sub, items, q, chg, in.Provider))
	case paidModular:
		// a paid v1 module selection (or one already moving to tiers): tiers from the next period (its modules were paid
		// for this one)
		return withDetail(s.tiersAtPeriodEnd(ctx, cfg, sub, items, q, chg))
	case !sub.modular() && sub.Status == StatusActive && sub.AmountMinor > 0 && sub.PlanCode != cfg.FreePlan:
		return withDetail(s.scheduleModules(ctx, cfg, sub, q, sub.OptedOut, chg, SourceCheckout))
	case q.PriceMinor == 0: // Pay as you go only, or the pilot before charging (CF-24)
		return withDetail(s.startModules(ctx, cfg, sub, q, sub.OptedOut, chg, SourceCheckout))
	}
	if _, err := s.pickPayProvider(ctx, cfg, tenantID, sub.Rail, in.Provider, ""); err != nil {
		return ModulesResult{}, err
	}
	end := addInterval(now, interval)
	inv, err := s.modulesInvoice(ctx, cfg, sub, KindSubscribe, tierLines(q, cfg, sub.Rail, now, end, "", true), now, end, sub.OptedOut)
	if err != nil {
		return ModulesResult{}, err
	}
	pay, err := s.payInvoice(ctx, tenantID, inv.ID, in.Provider)
	if err != nil {
		return ModulesResult{}, err
	}
	chg.Kind, chg.Added, chg.RenewalMinor = ChangePurchase, q.Codes(), q.PriceMinor
	return withDetail(s.modulesResult(ctx, cfg, tenantID, q, chg, &pay.Invoice, pay.NextAction))
}

// sameSelection reports whether items (active and removing) are exactly the wanted codes and quantities.
func sameSelection(items []Item, want []string, qty map[string]int) bool {
	held := codesOf(items, ItemActive, ItemRemoving)
	if len(held) != len(want) || len(minus(want, held)) > 0 {
		return false
	}
	have := quantities(items)
	for _, c := range want {
		if have[c] != max(qty[c], 1) {
			return false
		}
	}
	return true
}

// changeTiers changes a paid tier selection: dearer at once with a prorated charge, otherwise from the next period.
func (s *service) changeTiers(ctx context.Context, cfg Settings, sub Subscription, items []Item, q Quote, chg ModuleChange, provider string) (ModulesResult, error) {
	now := s.now()
	want, wantQty := q.Codes(), lineQuantities(q)
	billed := codesOf(items, ItemActive, ItemRemoving)
	oldQ, _, err := cfg.tierQuoteFor(sub, billed, quantities(items), sub.CurrentPeriodStart)
	if err != nil {
		return ModulesResult{}, err
	}
	newQ, _, err := cfg.tierQuoteFor(sub, want, wantQty, sub.CurrentPeriodStart)
	if err != nil {
		return ModulesResult{}, err
	}
	have := quantities(items)
	for _, c := range want {
		if !slices.Contains(billed, c) || have[c] != wantQty[c] {
			chg.Added = append(chg.Added, c)
		}
	}
	chg.Removed = minus(billed, want)
	end := sub.CurrentPeriodEnd
	charge := prorate(newQ.PriceMinor-oldQ.PriceMinor, end.Sub(now), end.Sub(sub.CurrentPeriodStart))
	if newQ.PriceMinor > oldQ.PriceMinor && charge > 0 {
		if _, err := s.pickPayProvider(ctx, cfg, sub.TenantID, sub.Rail, provider, ""); err != nil {
			return ModulesResult{}, err
		}
		// the prorated charge over the new or changed tiers, by their share of the new price; the rest travel at no cost
		up := Quote{Currency: q.Currency, Interval: q.Interval}
		var idx []int
		var weights []int64
		for _, l := range newQ.Lines {
			if l.Kind == TierFree {
				continue
			}
			if slices.Contains(chg.Added, l.Code) {
				idx = append(idx, len(up.Lines))
				weights = append(weights, max(l.AmountMinor, 1))
			}
			l.AmountMinor = 0
			up.Lines = append(up.Lines, l)
		}
		if len(idx) == 0 { // only a removal made it dearer (a bundle lost): charge it on every line
			for i := range up.Lines {
				idx, weights = append(idx, i), append(weights, max(up.Lines[i].ListMinor, 1))
			}
		}
		for j, a := range allocate(charge, weights) {
			up.Lines[idx[j]].AmountMinor = a
		}
		inv, err := s.modulesInvoice(ctx, cfg, sub, KindUpgrade, tierLines(up, cfg, sub.Rail, now, end, "prorated", true), now, end, sub.OptedOut)
		if err != nil {
			return ModulesResult{}, err
		}
		pay, err := s.payInvoice(ctx, sub.TenantID, inv.ID, provider)
		if err != nil {
			return ModulesResult{}, err
		}
		chg.Kind, chg.ProratedMinor, chg.RenewalMinor = ChangeUpgrade, inv.AmountMinor, newQ.PriceMinor
		return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, &pay.Invoice, pay.NextAction)
	}
	atOnce := newQ.PriceMinor > oldQ.PriceMinor // dearer, but nothing left to charge (the period is ending)
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !prev.modular() || prev.Status != StatusActive {
			return errNotModular
		}
		if atOnce {
			_, err := t.replaceTierItems(prev, newQ, SourceUpgrade, "tiers_changed")
			return err
		}
		return t.tiersFromNextPeriod(prev, newQ)
	})
	if err != nil {
		if err == errNotModular {
			return ModulesResult{}, apperr.Conflict("subscription_changed", "the subscription changed meanwhile; try again")
		}
		return ModulesResult{}, err
	}
	switch {
	case atOnce:
		chg.Kind = ChangeImmediate
	case len(chg.Added)+len(chg.Removed) > 0:
		chg.Kind, chg.RemoveAt, chg.StartsAt = ChangeScheduled, &end, &end
	}
	chg.RenewalMinor = newQ.PriceMinor
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
}

// tiersFromNextPeriod makes a tier selection that costs the same or less start with the next period: held tiers not
// wanted end with the period (removing), wanted tiers not held start with it (scheduled), wanted ones that were ending
// are kept (restored); fewer extra seats or outlets apply at once.
func (t *txn) tiersFromNextPeriod(prev Subscription, q Quote) error {
	items, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return err
	}
	want, qty := q.Codes(), lineQuantities(q)
	list := map[string]int64{}
	for _, l := range q.Lines {
		list[l.Code] = l.ListMinor
	}
	end := prev.CurrentPeriodEnd
	byCode := map[string]Item{}
	for _, it := range items {
		byCode[it.Code] = it
	}
	for _, it := range items {
		switch {
		case it.Status == ItemScheduled && !slices.Contains(want, it.Code):
			if err := t.s.st.deleteItems(t.ctx, t.tx, t.tid, []string{it.Code}); err != nil {
				return err
			}
		case it.Status != ItemScheduled && !slices.Contains(want, it.Code):
			it.Status, it.RemoveAt = ItemRemoving, &end
			if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
				return err
			}
		}
	}
	for _, code := range want {
		it, ok := byCode[code]
		switch {
		case !ok:
			it = Item{Code: code, Status: ItemScheduled, UnitAmountMinor: list[code], Currency: prev.Currency, Source: SourceCheckout,
				AddedAt: end, Quantity: qty[code]}
		case it.Status == ItemRemoving:
			it.Status, it.RemoveAt = ItemActive, nil
		}
		if qty[code] != max(it.Quantity, 1) {
			it.Quantity, it.UnitAmountMinor = qty[code], list[code]
		}
		if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
			return err
		}
	}
	after, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return err
	}
	next := prev
	next.AmountMinor = t.cfg.renewalPriceOf(prev, after, prev.CurrentPeriodEnd)
	saved := prev
	if next != prev {
		if saved, err = t.save(prev, next); err != nil {
			return err
		}
	}
	if err := t.applyModules(saved); err != nil {
		return err
	}
	if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "tiers_scheduled")); err != nil {
		return err
	}
	return t.audit("billing.subscription.tiers_scheduled", "billing.subscription", saved.ID.String(),
		map[string]any{"items": codesOf(items, ItemActive, ItemRemoving), "amount_minor": prev.AmountMinor},
		map[string]any{"tiers": want, "starts_at": end, "renewal_minor": saved.AmountMinor})
}

// tiersAtPeriodEnd moves a paid v1 module selection to tiers with the next period: its modules end with the period, the
// tiers are scheduled.
func (s *service) tiersAtPeriodEnd(ctx context.Context, cfg Settings, sub Subscription, _ []Item, q Quote, chg ModuleChange) (ModulesResult, error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !prev.modular() || prev.Status != StatusActive {
			return errNotModular
		}
		return t.tiersFromNextPeriod(prev, q)
	})
	if err == errNotModular {
		return ModulesResult{}, apperr.Conflict("subscription_changed", "the subscription changed meanwhile; try again")
	}
	if err != nil {
		return ModulesResult{}, err
	}
	end := sub.CurrentPeriodEnd
	chg.Kind, chg.Added, chg.StartsAt, chg.RenewalMinor = ChangeScheduled, q.Codes(), &end, q.PriceMinor
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
}

// replaceTierItems makes the items exactly a tier selection in the running period (a paid upgrade): every other item
// ends now (the upgrade's charge credited what was left of it).
func (t *txn) replaceTierItems(prev Subscription, q Quote, source, reason string) (Subscription, error) {
	if _, err := t.s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil {
		return Subscription{}, err
	}
	for _, l := range q.Lines {
		if l.Kind == TierFree || l.Code == "" {
			continue
		}
		if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: l.Code, Status: ItemActive, UnitAmountMinor: l.ListMinor,
			Currency: prev.Currency, Source: source, AddedAt: t.now, Quantity: max(l.Quantity, 1)}, t.now); err != nil {
			return Subscription{}, err
		}
	}
	items, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return Subscription{}, err
	}
	next := prev
	next.AmountMinor = t.cfg.renewalPriceOf(prev, items, prev.CurrentPeriodEnd)
	saved := prev
	if next != prev {
		if saved, err = t.save(prev, next); err != nil {
			return Subscription{}, err
		}
	}
	if err := t.applyModules(saved); err != nil {
		return Subscription{}, err
	}
	if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, reason)); err != nil {
		return Subscription{}, err
	}
	return saved, t.audit("billing.subscription.tiers_changed", "billing.subscription", saved.ID.String(),
		map[string]any{"amount_minor": prev.AmountMinor}, map[string]any{"tiers": q.Codes(), "renewal_minor": saved.AmountMinor, "reason": reason})
}

// quoteOfInvoice rebuilds a quote from a paid invoice's lines (codes, list prices, amounts, units).
func quoteOfInvoice(inv Invoice, kind func(code string) string) Quote {
	q := Quote{Currency: inv.Currency, PriceMinor: inv.priceMinor()}
	for _, l := range inv.Lines {
		q.Lines = append(q.Lines, QuoteLine{Code: l.Code, Kind: kind(l.Code), ListMinor: orInt(l.ListAmountMinor, l.AmountMinor),
			AmountMinor: l.AmountMinor, Quantity: max(l.Units, 1)})
	}
	return q
}
