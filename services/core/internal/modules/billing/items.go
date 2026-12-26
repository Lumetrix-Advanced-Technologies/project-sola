package billing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Subscription items: the modules a workspace pays for on the modular plan (catalog.go; P2a, P2c).
//
//   - Buying modules (a workspace that is trialing, on the free plan, cancelled or on no paid plan): a purchase
//     invoice with one line per module (subscribe); the modules start when it is paid.
//   - A workspace on a paid ladder plan (legacy) keeps its paid period: its modules are scheduled and start with the
//     next renewal, priced from the catalogue (the migration path off the ladder).
//   - Adding modules during a paid modular period ("like Claude's", P2-09): at once with a prorated charge — an
//     upgrade invoice for (new price − old price) × the rest of the period; the modules start when it is paid (at once
//     when nothing is due, for example a bundle making the new selection no dearer).
//   - Removing modules: at the end of the period (status removing, still entitled until then, not renewed).
//   - Free modules (owlEDU) are on unless the owner switches them off; switching costs nothing and applies at once.
//
// Entitlements of a modular workspace come from its items (active and removing) through the catalogue; enforcing them
// (flag billing.enforce_entitlements) only ever touches modules the catalogue or a plan governs, never platform
// modules, and a catalogue code it cannot resolve keeps its module on (fail-safe).

// ItemStatus is one of the item statuses below.
type ItemStatus = string

// Item statuses.
const (
	ItemActive    ItemStatus = "active"
	ItemRemoving  ItemStatus = "removing"  // entitled until RemoveAt (the period end), not renewed
	ItemScheduled ItemStatus = "scheduled" // starts with the next period (a ladder plan moving to modules)
)

// ItemSource is one of the item sources below.
type ItemSource = string

// Item sources.
const (
	SourceCheckout  ItemSource = "checkout"
	SourceUpgrade   ItemSource = "upgrade"
	SourceMigration ItemSource = "migration"
	SourceOperator  ItemSource = "operator"
	SourceProvider  ItemSource = "provider"
)

// Item is one module of a workspace's subscription.
type Item struct {
	ID              uuid.UUID  `json:"-"`
	Code            string     `json:"code"`
	Status          ItemStatus `json:"status"`
	UnitAmountMinor int64      `json:"unit_amount_minor"` // catalogue list price per interval when added
	Currency        string     `json:"currency"`
	Source          ItemSource `json:"source"`
	AddedAt         time.Time  `json:"added_at"`
	RemoveAt        *time.Time `json:"remove_at,omitempty"`
	// Quantity of an add-on bought in a number (extra seats, POS outlets; tiers_sale.go); 1 otherwise.
	Quantity int `json:"quantity,omitempty"`
}

// --- store ---------------------------------------------------------------------------------------------------------------

func (store) items(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]Item, error) {
	return db.AllOrEmpty(ctx, tx, func(row pgx.Row) (it Item, err error) {
		err = row.Scan(&it.ID, &it.Code, &it.Status, &it.UnitAmountMinor, &it.Currency, &it.Source, &it.AddedAt, &it.RemoveAt, &it.Quantity)
		return it, err
	}, `SELECT id, code, status, unit_amount_minor, currency, source, added_at, remove_at, quantity
		FROM billing.subscription_items WHERE tenant_id = $1 ORDER BY added_at, code`, tenantID)
}

// putItem inserts or updates the tenant's item for it.Code.
func (store) putItem(ctx context.Context, tx pgx.Tx, tenantID, subID uuid.UUID, it Item, now time.Time) error {
	if it.ID == uuid.Nil {
		it.ID = ids.New()
	}
	_, err := tx.Exec(ctx, `INSERT INTO billing.subscription_items (id, tenant_id, subscription_id, code, status, unit_amount_minor,
		currency, source, added_at, remove_at, created_at, updated_at, quantity) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12)
		ON CONFLICT (tenant_id, code) DO UPDATE SET subscription_id = EXCLUDED.subscription_id, status = EXCLUDED.status,
		unit_amount_minor = EXCLUDED.unit_amount_minor, currency = EXCLUDED.currency, source = EXCLUDED.source,
		added_at = EXCLUDED.added_at, remove_at = EXCLUDED.remove_at, updated_at = EXCLUDED.updated_at, quantity = EXCLUDED.quantity`,
		it.ID, tenantID, subID, it.Code, it.Status, it.UnitAmountMinor, it.Currency, it.Source, it.AddedAt, it.RemoveAt, now, min(max(it.Quantity, 1), 1000))
	return err
}

func (store) deleteItems(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, codes []string) error {
	_, err := tx.Exec(ctx, `DELETE FROM billing.subscription_items WHERE tenant_id = $1 AND code = ANY($2)`, tenantID, codes)
	return err
}

func (store) deleteAllItems(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM billing.subscription_items WHERE tenant_id = $1`, tenantID)
	return tag.RowsAffected(), err
}

// codesOf lists item codes with one of statuses (all when none given), in item order.
func codesOf(items []Item, statuses ...string) []string {
	out := []string{}
	for _, it := range items {
		if len(statuses) == 0 || slices.Contains(statuses, it.Status) {
			out = append(out, it.Code)
		}
	}
	return out
}

func minus(a, b []string) []string {
	out := []string{}
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// --- entitlements ------------------------------------------------------------------------------------------------------

// entitledBy resolves catalogue codes to platform modules and limits WITHOUT pricing (entitlements must never fail on
// a price): core modules always, each code with what it requires, free modules unless switched off. A code the
// catalogue does not know (an operator removed it) keeps the platform module of the same id (fail-safe).
func (c CatalogSettings) entitledBy(codes []string, optedOut []string) ([]string, map[string]int64) {
	mods := map[string]bool{}
	limits := map[string]int64{}
	seen := map[string]bool{}
	var add func(code string)
	add = func(code string) {
		if seen[code] {
			return
		}
		seen[code] = true
		m, ok := c.module(code)
		if !ok {
			mods[code] = true
			return
		}
		for _, id := range m.Modules {
			mods[id] = true
		}
		for k, v := range m.Limits {
			limits[k] += v
		}
		for _, r := range m.Requires {
			add(r)
		}
	}
	for _, code := range c.coreCodes() {
		add(code)
	}
	for _, code := range codes {
		add(code)
	}
	for _, code := range c.freeCodes() {
		if !slices.Contains(optedOut, code) {
			add(code)
		}
	}
	out := make([]string, 0, len(mods))
	for id := range mods {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, limits
}

// freeModuleIDs are the platform modules of free catalogue modules the owner switched off.
func (c CatalogSettings) switchedOffModules(optedOut []string) []string {
	var out []string
	for _, code := range optedOut {
		if m, ok := c.module(code); ok && m.Kind == ModuleFree {
			out = append(out, m.Modules...)
		}
	}
	return out
}

// governed lists every platform module billing decides about: the catalogue's and the plans' modules. Other modules
// (new ones, notify, platform tier) are never switched by entitlements.
func (s Settings) governed() map[string]bool {
	out := map[string]bool{}
	for _, m := range s.Catalog.Modules {
		if m.Availability == ModuleComingSoon {
			continue
		}
		for _, id := range m.Modules {
			out[id] = true
		}
	}
	for _, p := range s.Plans {
		for _, id := range p.Entitlements.Modules {
			out[id] = true
		}
	}
	return out
}

// entitlementsWith is the subscription's entitlements given its items (modular plan) — or its plan's modules less the
// free modules switched off (every other plan).
func (s *service) entitlementsWith(cfg Settings, sub Subscription, items []Item) contracts.Entitlements {
	if !sub.modular() {
		e := s.entitlements(cfg, sub)
		if off := cfg.Catalog.switchedOffModules(sub.optedOut()); len(off) > 0 {
			e.Modules = slices.DeleteFunc(e.Modules, func(id string) bool { return slices.Contains(off, id) })
		}
		return e
	}
	codes := codesOf(items, ItemActive, ItemRemoving)
	if anyTierItem(codes) { // product tiers: their modules; seats from the highest tier plus extra seats (D-1134)
		tierMods, limits := cfg.Pricing.tierEntitlements(codes, quantities(items))
		mods, _ := cfg.Catalog.entitledBy(tierMods, sub.optedOut())
		return contracts.Entitlements{Plan: PlanModules, Status: sub.Status, Modules: mods, Limits: limits}
	}
	mods, limits := cfg.Catalog.entitledBy(codes, sub.optedOut())
	return contracts.Entitlements{Plan: PlanModules, Status: sub.Status, Modules: mods, Limits: limits}
}

// entitlementsOf reads the items when needed.
func (s *service) entitlementsOf(ctx context.Context, cfg Settings, sub Subscription) (contracts.Entitlements, error) {
	var items []Item
	if sub.modular() {
		err := s.d.DB.InTenantReadTx(ctx, sub.TenantID, func(tx pgx.Tx) error {
			var err error
			items, err = s.st.items(ctx, tx, sub.TenantID)
			return err
		})
		if err != nil {
			return contracts.Entitlements{}, err
		}
	}
	return s.entitlementsWith(cfg, sub, items), nil
}

// applyModules makes the workspace's enabled modules follow its entitlements inside the transition: with flag
// billing.enforce_entitlements on, every governed module (catalogue and plan modules, plus what they depend on); with
// it off, only the free modules the owner switches on or off (an owner's own choice, B-10). Platform-tier and
// protected modules are never touched; modules billing does not govern are left as they are (fail-safe).
func (t *txn) applyModules(sub Subscription) error {
	if t.s.d.Platform == nil || t.s.d.Platform.Registry == nil || t.s.d.Platform.Tenancy == nil {
		return nil
	}
	items, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return err
	}
	ent := t.s.entitlementsWith(t.cfg, sub, items)
	reg := t.s.d.Platform.Registry
	want := map[string]bool{}
	var add func(id string)
	add = func(id string) {
		if want[id] {
			return
		}
		want[id] = true
		if m, ok := reg.Get(id); ok {
			for _, dep := range m.Manifest().DependsOn {
				add(dep)
			}
		}
	}
	for _, id := range ent.Modules {
		add(id)
	}
	scope := t.cfg.governed()
	if !t.enforce { // only the owner's free-module choices
		scope = map[string]bool{}
		for _, code := range t.cfg.Catalog.freeCodes() {
			m, _ := t.cfg.Catalog.module(code)
			for _, id := range m.Modules {
				scope[id] = true
			}
		}
	}
	for _, m := range reg.Modules() {
		man := m.Manifest()
		if man.Tier == module.TierPlatform || slices.Contains(protectedModules, man.ID) || !scope[man.ID] {
			continue
		}
		if err := t.s.d.Platform.Tenancy.SetModuleEnabledTx(t.ctx, t.tx, t.tid, man.ID, want[man.ID], "billing:modules"); err != nil {
			return err
		}
	}
	return nil
}

// --- pricing helpers -------------------------------------------------------------------------------------------------------

// modularPlan is the catalogue's modular plan.
func (s Settings) modularPlan() (Plan, bool) {
	for _, p := range s.Plans {
		if p.Modular {
			return p, true
		}
	}
	return Plan{}, false
}

// priceOf prices billed codes for a subscription (its currency, interval, switched-off modules and pilot terms at t).
// items are the workspace's items: the modules it holds stay priceable when an operator paused or removed them
// (QuoteInput.Held).
func (s Settings) priceOf(sub Subscription, codes []string, at time.Time, items ...Item) (Quote, error) {
	if anyTierItem(codes) { // product tiers (tiers_sale.go): priced by the v2 catalogue with the items' quantities
		q, _, err := s.tierQuoteFor(sub, codes, quantities(items), at)
		return q, err
	}
	return s.Catalog.quote(QuoteInput{Modules: codes, SwitchOff: sub.optedOut(), Currency: sub.Currency,
		Interval: orStr(sub.Interval, IntervalMonth), Pilot: sub.pilotAt(at), Held: heldPrices(items)})
}

// heldPrices maps the modules a workspace holds (active, removing or scheduled items) to their stored price per
// interval.
func heldPrices(items []Item) map[string]int64 {
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]int64, len(items))
	for _, it := range items {
		out[it.Code] = it.UnitAmountMinor
	}
	return out
}

// renewalPriceOf is what the subscription renews at: active and scheduled items (removing ones end with the period).
// A price the catalogue cannot compute keeps the current amount (the renewal re-prices it).
func (s Settings) renewalPriceOf(sub Subscription, items []Item, at time.Time) int64 {
	q, err := s.priceOf(sub, codesOf(items, ItemActive, ItemScheduled), at, items...)
	if err != nil {
		return sub.AmountMinor
	}
	return q.PriceMinor
}

// prorate is delta × remaining / total, rounded half up (0 when nothing is due).
func prorate(delta int64, remaining, total time.Duration) int64 {
	if delta <= 0 || remaining <= 0 || total <= 0 {
		return 0
	}
	if remaining > total {
		remaining = total
	}
	rem, tot := int64(remaining/time.Second), int64(total/time.Second)
	if tot <= 0 {
		return 0
	}
	return (delta*rem + tot/2) / tot
}

// moduleLines turns quote lines into invoice lines (paid and core modules with an amount), described for [start, end).
func moduleLines(q Quote, cfg Settings, rail string, start, end time.Time, note string) []InvoiceLine {
	loc := cfg.issuer(rail).location()
	period := fmt.Sprintf("%s – %s", start.In(loc).Format("2 Jan 2006"), end.In(loc).Format("2 Jan 2006"))
	var out []InvoiceLine
	for _, l := range q.Lines {
		if l.Kind == ModuleFree || l.AmountMinor <= 0 {
			continue
		}
		desc := fmt.Sprintf("%s (%s)", l.Name, period)
		if note != "" {
			desc = fmt.Sprintf("%s, %s (%s)", l.Name, note, period)
		}
		out = append(out, InvoiceLine{Code: l.Code, ListAmountMinor: l.ListMinor, Description: desc, Quantity: 1, Units: l.Quantity,
			UnitAmountMinor: l.AmountMinor, AmountMinor: l.AmountMinor})
	}
	return out
}

// lineCodes lists the module codes billed by an invoice's lines.
func lineCodes(inv Invoice) []string {
	var out []string
	for _, l := range inv.Lines {
		if l.Code != "" && !slices.Contains(out, l.Code) {
			out = append(out, l.Code)
		}
	}
	return out
}

// intervalOfInvoice derives the billing interval of a per-module invoice from its period.
func intervalOfInvoice(inv Invoice) string {
	if !inv.PeriodEnd.Before(inv.PeriodStart.AddDate(0, 11, 0)) {
		return IntervalYear
	}
	return IntervalMonth
}

// --- the configurator ------------------------------------------------------------------------------------------------

// ModulesInput is POST /v1/billing/subscription/modules: the modules the workspace wants (the configurator sends the
// whole selection; core modules are always included and what a module requires is added).
type ModulesInput struct {
	Modules   []string `json:"modules" ts:"!"`
	SwitchOff []string `json:"switch_off"`
	// Interval: month | year, for a purchase (a paid modular subscription keeps its interval until it renews).
	Interval string `json:"interval" ts:"'month' | 'year'"`
	// Provider is the payer's choice for the invoice on the Bangladesh rail (bkash | nagad), or stripe (card) for a
	// Bangladeshi workspace paying by card under the card contingency while it is offered (contingency.go, cardModules).
	Provider   string           `json:"provider" ts:"'bkash' | 'nagad' | 'stripe'"`
	TaxProfile *TaxProfileInput `json:"tax_profile,omitempty"`
	// Tiers buys (or quotes) v2 product tiers instead of modules (ADR-0027; tiers_sale.go), with extra seats and outlets.
	Tiers      []string `json:"tiers,omitempty"`
	ExtraSeats int      `json:"extra_seats,omitempty"`
	Outlets    int      `json:"outlets,omitempty"`
}

// ModuleChangeKind is one of the change kinds below.
type ModuleChangeKind = string

// Change kinds.
const (
	ChangePurchase  ModuleChangeKind = "purchase"  // a purchase invoice for the selection (the modules start when it is paid)
	ChangeScheduled ModuleChangeKind = "scheduled" // a ladder plan moving to modules: the modules start with the next period
	ChangeImmediate ModuleChangeKind = "immediate" // applied at once (nothing to pay: pilot, free modules, no dearer selection)
	ChangeUpgrade   ModuleChangeKind = "upgrade"   // modules added with a prorated charge (they start when it is paid)
	ChangeNone      ModuleChangeKind = "none"
)

// ModuleChange describes what a configurator call did.
type ModuleChange struct {
	Kind ModuleChangeKind `json:"kind"`
	// Added start now (or when the upgrade or purchase invoice is paid); Removed end with the period (RemoveAt);
	// Restored were set to end and continue.
	Added       []string   `json:"added"`
	Removed     []string   `json:"removed"`
	Restored    []string   `json:"restored"`
	SwitchedOff []string   `json:"switched_off"`
	SwitchedOn  []string   `json:"switched_on"`
	RemoveAt    *time.Time `json:"remove_at,omitempty"`
	StartsAt    *time.Time `json:"starts_at,omitempty"`
	// ProratedMinor is the upgrade's charge for the rest of the period; RenewalMinor what the next period costs.
	ProratedMinor int64 `json:"prorated_minor"`
	RenewalMinor  int64 `json:"renewal_minor"`
}

// ModulesResult answers the configurator.
type ModulesResult struct {
	Subscription SubscriptionView `json:"subscription"`
	Quote        TaxedQuote       `json:"quote"`
	Change       ModuleChange     `json:"change"`
	Invoice      *Invoice         `json:"invoice,omitempty"`
	NextAction   NextAction       `json:"next_action"`
}

var errNotModular = errors.New("billing: subscription is not on the modular plan")

// configureModules is POST /v1/billing/subscription/modules (owner).
func (s *service) configureModules(ctx context.Context, tenantID uuid.UUID, in ModulesInput) (ModulesResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return ModulesResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return ModulesResult{}, err
	}
	if len(in.Tiers) > 0 || in.ExtraSeats > 0 { // v2 product tiers (tiers_sale.go; on sale once the founders approved them)
		return s.configureTiers(ctx, cfg, tenantID, in)
	}
	modPlan, ok := cfg.modularPlan()
	if !ok || len(cfg.Catalog.Modules) == 0 {
		return ModulesResult{}, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured (settings catalog)")
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	if p, ok := cfg.plan(sub.PlanCode); ok && p.AdminOnly {
		return ModulesResult{}, apperr.Conflict("plan_managed_by_owletly", "the "+p.Name+" plan is managed by the Owletly team and includes every module")
	}
	// the Bangladesh card contingency (contingency.go, cardModules): a Bangladeshi workspace on its own rail asking to pay
	// its modules by card moves to the card rail while the contingency is offered, exactly as a plan purchase does — also
	// while an invoice is unpaid (the card subscription supersedes it). While it is not offered the request takes the
	// usual path below (D-508: the card is not a provider of the Bangladesh rail).
	if st, card, err := s.cardRequest(ctx, cfg, sub, in.Provider); err != nil {
		return ModulesResult{}, err
	} else if _, sold := modPlan.price(cfg.cardCurrency()); card && sold {
		switch {
		case st.Offered:
			res, err := s.cardModules(ctx, cfg, sub, in, st)
			if !errors.Is(err, errFreeOnCard) {
				return res, err
			}
			in.Provider = "" // nothing to pay (the pilot before charging): the selection starts on the workspace's own rail
		case st.Switch && st.Gate.Blocked:
			return ModulesResult{}, s.errCardCounsel(sub.TenantID, "modules")
		}
	}
	if sub.unpaid() {
		return ModulesResult{}, apperr.Conflict("subscription_unpaid", "pay the open invoice before changing your modules")
	}
	if _, ok := modPlan.price(sub.Currency); !ok {
		return ModulesResult{}, apperr.Unprocessable("plan_not_available", "modules are not sold in "+sub.Currency)
	}
	if sub.providerManaged() || sub.Contingency != "" {
		return s.stripeModules(ctx, cfg, sub, in)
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
	probe := sub
	probe.Interval = interval
	var held map[string]int64
	if paidModular { // keeping a module the workspace already pays for is allowed even when an operator paused its sale
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			items, err := s.st.items(ctx, tx, tenantID)
			held = heldPrices(items)
			return err
		}); err != nil {
			return ModulesResult{}, err
		}
	}
	q, err := cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: sub.Currency, Interval: interval,
		Pilot: sub.pilotAt(now), Held: held})
	if err != nil {
		return ModulesResult{}, err
	}
	optedOut := strings.Join(q.SwitchedOff, ",")
	chg := ModuleChange{Kind: ChangeNone, Added: []string{}, Removed: []string{}, Restored: []string{},
		SwitchedOff: minus(q.SwitchedOff, sub.optedOut()), SwitchedOn: minus(sub.optedOut(), q.SwitchedOff)}
	if paidModular {
		return s.changeModules(ctx, cfg, sub, q, optedOut, chg, in.Provider)
	}
	// a paying ladder plan keeps its period: the modules start with the next renewal
	if !sub.modular() && sub.Status == StatusActive && sub.AmountMinor > 0 && sub.PlanCode != cfg.FreePlan {
		return s.scheduleModules(ctx, cfg, sub, q, optedOut, chg, SourceCheckout)
	}
	if q.PriceMinor == 0 { // the pilot before charging (CF-24): nothing to pay
		return s.startModules(ctx, cfg, sub, q, optedOut, chg, SourceCheckout)
	}
	if _, err := s.pickPayProvider(ctx, cfg, tenantID, sub.Rail, in.Provider, ""); err != nil {
		return ModulesResult{}, err
	}
	end := addInterval(now, interval)
	lines := moduleLines(q, cfg, sub.Rail, now, end, "")
	inv, err := s.modulesInvoice(ctx, cfg, sub, KindSubscribe, lines, now, end, optedOut)
	if err != nil {
		return ModulesResult{}, err
	}
	pay, err := s.payInvoice(ctx, tenantID, inv.ID, in.Provider)
	if err != nil {
		return ModulesResult{}, err
	}
	chg.Kind, chg.Added, chg.RenewalMinor = ChangePurchase, q.Codes(), q.PriceMinor
	return s.modulesResult(ctx, cfg, tenantID, q, chg, &pay.Invoice, pay.NextAction)
}

// modulesResult builds the answer (the subscription view after the change, the taxed quote of the selection).
func (s *service) modulesResult(ctx context.Context, cfg Settings, tenantID uuid.UUID, q Quote, chg ModuleChange, inv *Invoice,
	next NextAction) (ModulesResult, error) {
	cur, err := s.read(ctx, tenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	v, err := s.viewOf(ctx, cur)
	if err != nil {
		return ModulesResult{}, err
	}
	tq, err := s.tenantQuote(ctx, cfg, cur, q)
	if err != nil {
		return ModulesResult{}, err
	}
	return ModulesResult{Subscription: v, Quote: tq, Change: chg, Invoice: inv, NextAction: next}, nil
}

// modulesInvoice returns the open per-module invoice of kind for these lines: an identical open one (same lines, same
// tax treatment) is reused, every other open purchase or upgrade invoice is voided (superseded). The switched-off free
// modules are saved with it (an owner's choice, independent of payment).
func (s *service) modulesInvoice(ctx context.Context, cfg Settings, sub Subscription, kind string, lines []InvoiceLine,
	start, end time.Time, optedOut string) (Invoice, error) {
	var out Invoice
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		cur, err := t.sub()
		if err != nil {
			return err
		}
		if cur.OptedOut != optedOut {
			next := cur
			next.OptedOut = optedOut
			if cur, err = t.save(cur, next); err != nil {
				return err
			}
			if err := t.applyModules(cur); err != nil {
				return err
			}
		}
		dec, derr := t.decision(cur.Rail, cur.Currency, cur.Contingency != "")
		same := func(inv Invoice) bool {
			if derr != nil || inv.Kind != kind || inv.PlanCode != PlanModules || inv.Currency != cur.Currency ||
				inv.TaxStatus != dec.Snap.Status || inv.Tax.Code != dec.Code || inv.Tax.RateBps != dec.Snap.RateBps ||
				inv.Tax.Inclusive != dec.Snap.Inclusive || (inv.VDSWithheldMinor > 0) != dec.Withhold || len(inv.Lines) != len(lines) {
				return false
			}
			for i, l := range lines {
				if inv.Lines[i].Code != l.Code || inv.Lines[i].AmountMinor != l.AmountMinor {
					return false
				}
			}
			return kind != KindUpgrade || inv.PeriodEnd.Equal(end)
		}
		for _, k := range []string{KindSubscribe, KindUpgrade} {
			open, err := s.st.openInvoices(t.ctx, t.tx, t.tid, k)
			if err != nil {
				return err
			}
			for _, inv := range open {
				if out.ID == uuid.Nil && same(inv) {
					out = inv
					continue
				}
				if err := t.voidInvoice(inv, "superseded"); err != nil {
					return err
				}
			}
		}
		if out.ID != uuid.Nil {
			return nil
		}
		out, err = t.issueLines(cur, kind, PlanModules, lines, start, end, t.now, nil)
		if err != nil {
			return err
		}
		return t.audit("billing.invoice.issued", "billing.invoice", out.ID.String(), nil,
			map[string]any{"number": out.Number, "kind": kind, "modules": lineCodes(out), "amount_minor": out.AmountMinor, "currency": out.Currency})
	})
	return out, err
}

// startModules starts the modular plan now without payment (nothing is due: the pilot before charging, or an operator).
func (s *service) startModules(ctx context.Context, cfg Settings, sub Subscription, q Quote, optedOut string, chg ModuleChange,
	source string) (ModulesResult, error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		_, err = t.activateModules(prev, q.Codes(), q, optedOut, intervalOrMonth(q.Interval), source, "modules_started")
		return err
	})
	if err != nil {
		return ModulesResult{}, err
	}
	chg.Kind, chg.Added, chg.RenewalMinor = ChangeImmediate, q.Codes(), q.PriceMinor
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
}

func intervalOrMonth(i string) string { return orStr(i, IntervalMonth) }

// activateModules puts the subscription on the modular plan with exactly codes for a new period from now (a paid
// purchase, an operator, the pilot): items replaced, amount = the selection's price, status active.
func (t *txn) activateModules(prev Subscription, codes []string, q Quote, optedOut, interval, source, reason string) (Subscription, error) {
	if _, err := t.s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil {
		return Subscription{}, err
	}
	list, qty := map[string]int64{}, lineQuantities(q)
	for _, l := range q.Lines {
		list[l.Code] = l.ListMinor
	}
	for _, code := range codes {
		if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: code, Status: ItemActive, UnitAmountMinor: list[code],
			Currency: prev.Currency, Source: source, AddedAt: t.now, Quantity: qty[code]}, t.now); err != nil {
			return Subscription{}, err
		}
	}
	next := prev
	next.PlanCode, next.AmountMinor, next.Interval, next.OptedOut = PlanModules, q.PriceMinor, interval, optedOut
	next.Status, next.TrialEnd, next.PendingPlanCode, next.CancelAtPeriodEnd, next.CancelledAt = StatusActive, nil, "", false, nil
	next.CurrentPeriodStart, next.CurrentPeriodEnd = t.now, addInterval(t.now, interval)
	next.PastDueSince, next.GraceUntil = nil, nil
	switch {
	case prev.Status == StatusSuspended && prev.SuspendedByBilling:
		next.SuspendedAt, next.SuspendedByBilling = nil, false
	case prev.Status == StatusSuspended:
		next.Status = StatusSuspended // an operator suspension stays: billing never lifts it
	}
	saved, err := t.save(prev, next)
	if err != nil {
		return Subscription{}, err
	}
	if err := t.applyModules(saved); err != nil {
		return Subscription{}, err
	}
	if err := t.s.announce(t, prev, saved, reason); err != nil {
		return Subscription{}, err
	}
	return saved, t.audit("billing.subscription.modules_started", "billing.subscription", saved.ID.String(),
		map[string]any{"plan": prev.PlanCode, "status": prev.Status},
		map[string]any{"plan": saved.PlanCode, "modules": codes, "amount_minor": saved.AmountMinor, "currency": saved.Currency,
			"interval": saved.Interval, "switched_off": optedOut, "source": source})
}

// scheduleModules moves a paying ladder plan to modules at its next renewal.
func (s *service) scheduleModules(ctx context.Context, cfg Settings, sub Subscription, q Quote, optedOut string, chg ModuleChange,
	source string) (ModulesResult, error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		return t.scheduleItems(prev, q, optedOut, source)
	})
	if err != nil {
		return ModulesResult{}, err
	}
	at := sub.CurrentPeriodEnd
	chg.Kind, chg.Added, chg.StartsAt, chg.RenewalMinor = ChangeScheduled, q.Codes(), &at, q.PriceMinor
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
}

// scheduleItems writes the scheduled items and the pending modular plan (inside a transition).
func (t *txn) scheduleItems(prev Subscription, q Quote, optedOut, source string) error {
	if _, err := t.s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil {
		return err
	}
	for _, l := range q.Lines {
		if l.Kind == ModuleFree {
			continue
		}
		if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: l.Code, Status: ItemScheduled, UnitAmountMinor: l.ListMinor,
			Currency: prev.Currency, Source: source, AddedAt: prev.CurrentPeriodEnd, Quantity: l.Quantity}, t.now); err != nil {
			return err
		}
	}
	next := prev
	next.PendingPlanCode, next.CancelAtPeriodEnd, next.OptedOut = PlanModules, false, optedOut
	saved, err := t.save(prev, next)
	if err != nil {
		return err
	}
	if err := t.applyModules(saved); err != nil {
		return err
	}
	if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "modules_scheduled")); err != nil {
		return err
	}
	return t.audit("billing.subscription.modules_scheduled", "billing.subscription", saved.ID.String(),
		map[string]any{"plan": prev.PlanCode, "pending_plan": prev.PendingPlanCode},
		map[string]any{"pending_plan": PlanModules, "modules": q.Codes(), "starts_at": prev.CurrentPeriodEnd, "renewal_minor": q.PriceMinor,
			"source": source})
}

// changeModules changes a paid modular subscription: removals at the period end, restorations and free-module switches
// at once, additions at once with a prorated charge (an upgrade invoice; at once when nothing is due).
func (s *service) changeModules(ctx context.Context, cfg Settings, sub Subscription, q Quote, optedOut string, chg ModuleChange,
	provider string) (ModulesResult, error) {
	items, err := db.TenantRead(ctx, s.d.DB, sub.TenantID, func(tx pgx.Tx) ([]Item, error) {
		return s.st.items(ctx, tx, sub.TenantID)
	})
	if err != nil {
		return ModulesResult{}, err
	}
	now := s.now()
	want := q.Codes()
	billed := codesOf(items, ItemActive, ItemRemoving)
	chg.Added = minus(want, billed)
	chg.Removed = minus(codesOf(items, ItemActive), want)
	chg.Restored = minus(codesOf(items, ItemRemoving), minus(codesOf(items, ItemRemoving), want))
	oldQ, err := cfg.priceOf(sub, billed, sub.CurrentPeriodStart, items...)
	if err != nil {
		return ModulesResult{}, err
	}
	newQ, err := cfg.priceOf(sub, union(billed, chg.Added), sub.CurrentPeriodStart, items...)
	if err != nil {
		return ModulesResult{}, err
	}
	charge := prorate(newQ.PriceMinor-oldQ.PriceMinor, sub.CurrentPeriodEnd.Sub(now), sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart))
	addNow := len(chg.Added) > 0 && charge == 0
	if len(chg.Added) > 0 && charge > 0 {
		if _, err := s.pickPayProvider(ctx, cfg, sub.TenantID, sub.Rail, provider, ""); err != nil {
			return ModulesResult{}, err
		}
	}
	end := sub.CurrentPeriodEnd
	if len(chg.Removed) > 0 {
		chg.RemoveAt = &end
	}
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !prev.modular() || prev.Status != StatusActive {
			return errNotModular
		}
		cur, err := t.s.st.items(t.ctx, t.tx, t.tid)
		if err != nil {
			return err
		}
		byCode := map[string]Item{}
		for _, it := range cur {
			byCode[it.Code] = it
		}
		for _, code := range chg.Removed {
			it := byCode[code]
			it.Status, it.RemoveAt = ItemRemoving, &end
			if err := s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
				return err
			}
		}
		for _, code := range chg.Restored {
			it := byCode[code]
			it.Status, it.RemoveAt = ItemActive, nil
			if err := s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
				return err
			}
		}
		if addNow {
			for _, l := range newQ.Lines {
				if slices.Contains(chg.Added, l.Code) {
					if err := s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: l.Code, Status: ItemActive, UnitAmountMinor: l.ListMinor,
						Currency: prev.Currency, Source: SourceUpgrade, AddedAt: t.now}, t.now); err != nil {
						return err
					}
				}
			}
		}
		after, err := t.s.st.items(t.ctx, t.tx, t.tid)
		if err != nil {
			return err
		}
		next := prev
		next.OptedOut = optedOut
		next.AmountMinor = cfg.renewalPriceOf(next, after, next.CurrentPeriodEnd)
		chg.RenewalMinor = next.AmountMinor
		if next == prev && len(chg.Removed)+len(chg.Restored) == 0 && !addNow {
			return nil
		}
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if err := t.applyModules(saved); err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "modules_changed")); err != nil {
			return err
		}
		added := []string{}
		if addNow {
			added = chg.Added
		}
		return t.audit("billing.subscription.modules_changed", "billing.subscription", saved.ID.String(),
			map[string]any{"modules": billed, "switched_off": prev.OptedOut, "amount_minor": prev.AmountMinor},
			map[string]any{"added": added, "removing": chg.Removed, "remove_at": end, "restored": chg.Restored,
				"switched_off": saved.OptedOut, "renewal_minor": saved.AmountMinor})
	})
	if errors.Is(err, errNotModular) {
		return ModulesResult{}, apperr.Conflict("subscription_changed", "the subscription changed meanwhile; try again")
	}
	if err != nil {
		return ModulesResult{}, err
	}
	switch {
	case addNow, len(chg.Added) == 0:
		if len(chg.Added)+len(chg.Removed)+len(chg.Restored)+len(chg.SwitchedOff)+len(chg.SwitchedOn) > 0 {
			chg.Kind = ChangeImmediate
		}
		return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
	}
	// the prorated charge for the added modules, split over their lines by their share of the new price
	var weights []int64
	var lines []InvoiceLine
	added := Quote{Currency: q.Currency, Interval: q.Interval}
	for _, l := range newQ.Lines {
		if slices.Contains(chg.Added, l.Code) {
			added.Lines = append(added.Lines, l)
			weights = append(weights, max(l.AmountMinor, 1))
		}
	}
	for i, a := range allocate(charge, weights) {
		added.Lines[i].AmountMinor = a
	}
	lines = moduleLines(added, cfg, sub.Rail, now, end, "prorated")
	inv, err := s.modulesInvoice(ctx, cfg, sub, KindUpgrade, lines, now, end, optedOut)
	if err != nil {
		return ModulesResult{}, err
	}
	pay, err := s.payInvoice(ctx, sub.TenantID, inv.ID, provider)
	if err != nil {
		return ModulesResult{}, err
	}
	chg.Kind, chg.ProratedMinor = ChangeUpgrade, inv.AmountMinor
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, &pay.Invoice, pay.NextAction)
}

// VoidPeriodEnded voids an upgrade invoice whose period ended before it was paid (renewModules, applyInvoicePaid).
const VoidPeriodEnded = "period_ended"

// upgradeOutlived reports whether a per-module upgrade invoice charges for a period the subscription has left (it
// renewed meanwhile): paying it must not add modules to the new period, which was priced without them.
func upgradeOutlived(inv Invoice, sub Subscription) bool {
	return inv.PlanCode == PlanModules && inv.Kind == KindUpgrade && !inv.PeriodEnd.After(sub.CurrentPeriodStart)
}

// applyModulesPaid applies a paid per-module invoice inside applyInvoicePaid's transition: a purchase starts the modular
// plan with the invoice's modules for a new period; an upgrade adds its modules to the running period.
func (t *txn) applyModulesPaid(prev Subscription, inv Invoice) (Subscription, bool, error) {
	codes := lineCodes(inv)
	switch inv.Kind {
	case KindSubscribe:
		q := quoteOfInvoice(inv, func(string) string { return "" })
		saved, err := t.activateModules(prev, codes, q, prev.OptedOut, intervalOfInvoice(inv), SourceCheckout, "payment")
		return saved, true, err
	case KindUpgrade:
		if !prev.modular() || prev.Status == StatusCancelled {
			t.s.d.Log.Warn("billing: upgrade paid for a subscription no longer on modules; recorded, modules not added",
				"tenant_id", t.tid, "invoice", inv.Number)
			return prev, false, nil
		}
		if anyTierItem(codes) { // a tier upgrade: its lines are the whole new selection (tiers_sale.go)
			saved, err := t.replaceTierItems(prev, quoteOfInvoice(inv, func(string) string { return "" }), SourceUpgrade, "tiers_upgraded")
			return saved, false, err
		}
		for _, l := range inv.Lines {
			if l.Code == "" {
				continue
			}
			if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: l.Code, Status: ItemActive,
				UnitAmountMinor: orInt(l.ListAmountMinor, l.AmountMinor), Currency: prev.Currency, Source: SourceUpgrade, AddedAt: t.now}, t.now); err != nil {
				return Subscription{}, false, err
			}
		}
		items, err := t.s.st.items(t.ctx, t.tx, t.tid)
		if err != nil {
			return Subscription{}, false, err
		}
		next := prev
		next.AmountMinor = t.cfg.renewalPriceOf(prev, items, prev.CurrentPeriodEnd)
		saved := prev
		if next != prev {
			if saved, err = t.save(prev, next); err != nil {
				return Subscription{}, false, err
			}
		}
		if err := t.applyModules(saved); err != nil {
			return Subscription{}, false, err
		}
		if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "modules_upgraded")); err != nil {
			return Subscription{}, false, err
		}
		return saved, false, t.audit("billing.subscription.modules_upgraded", "billing.subscription", saved.ID.String(),
			map[string]any{"amount_minor": prev.AmountMinor}, map[string]any{"added": codes, "invoice": inv.Number, "renewal_minor": saved.AmountMinor})
	}
	return prev, false, nil
}

func orInt(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

// renewModules starts the next period of a modular subscription (or of a ladder plan whose modules were scheduled):
// removing items end, scheduled ones start, the period is priced from the catalogue (pilot terms by the period's start)
// and its renewal invoice issued, one line per module.
func (t *txn) renewModules(prev Subscription, start time.Time, reason string) error {
	items, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return err
	}
	if removing := codesOf(items, ItemRemoving); len(removing) > 0 {
		if err := t.s.st.deleteItems(t.ctx, t.tx, t.tid, removing); err != nil {
			return err
		}
	}
	for _, it := range items {
		if it.Status == ItemScheduled {
			it.Status, it.AddedAt = ItemActive, start
			if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
				return err
			}
		}
	}
	codes := codesOf(items, ItemActive, ItemScheduled)
	interval := orStr(prev.Interval, IntervalMonth)
	end := addInterval(start, interval)
	if !end.After(t.now) { // the sweep ran very late: bill a full period from now
		start, end = t.now, addInterval(t.now, interval)
	}
	// an upgrade still unpaid for the period that ends now charges for days that are over, and its modules are not in
	// the new period's price: it is voided (paid anyway, the money is refunded as a payment for a closed invoice)
	stale, err := t.s.st.openInvoices(t.ctx, t.tx, t.tid, KindUpgrade)
	if err != nil {
		return err
	}
	for _, inv := range stale {
		if inv.PlanCode == PlanModules && !inv.PeriodEnd.After(start) {
			if err := t.voidInvoice(inv, VoidPeriodEnded); err != nil {
				return err
			}
		}
	}
	probe := prev
	probe.Interval = interval
	q, err := t.cfg.priceOf(probe, codes, start, items...) // held modules renew even when paused or removed from sale
	if err != nil {
		return err
	}
	next := prev
	next.PlanCode, next.AmountMinor, next.Interval, next.PendingPlanCode = PlanModules, q.PriceMinor, interval, ""
	next.Status, next.TrialEnd = StatusActive, nil
	next.CurrentPeriodStart, next.CurrentPeriodEnd = start, end
	saved, err := t.save(prev, next)
	if err != nil {
		return err
	}
	if err := t.applyModules(saved); err != nil {
		return err
	}
	if err := t.s.announce(t, prev, saved, reason); err != nil {
		return err
	}
	if q.PriceMinor == 0 {
		return nil
	}
	due := start.Add(time.Duration(t.cfg.PaymentTermsDays) * 24 * time.Hour)
	inv, err := t.issueLines(saved, KindRenewal, PlanModules, moduleLines(q, t.cfg, saved.Rail, start, end, ""), start, end, due, nil)
	if err != nil {
		return err
	}
	id := inv.ID
	if err := t.notify("invoice_issued", SeverityInfo, "New invoice "+inv.Number,
		fmt.Sprintf("Invoice %s for your Owletly modules (%s) is due on %s. Pay it here: %s", inv.Number, inv.Amount().Format(),
			inv.DueAt.In(inv.LegalIssuer.location()).Format("2 Jan 2006"), t.s.payURL(t.cfg, inv)), &id, "invoice_issued:"+inv.ID.String()); err != nil {
		return err
	}
	return t.audit("billing.invoice.issued", "billing.invoice", inv.ID.String(), nil,
		map[string]any{"number": inv.Number, "amount_minor": inv.AmountMinor, "currency": inv.Currency, "modules": codes, "reason": reason})
}
