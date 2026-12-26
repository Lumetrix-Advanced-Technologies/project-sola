package billing

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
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
