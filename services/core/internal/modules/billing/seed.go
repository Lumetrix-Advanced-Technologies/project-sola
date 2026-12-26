package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

// SeedNamespace derives the demo subscription and invoice ids (idempotent seeding).
var SeedNamespace = uuid.MustParse("b1ae4a07-5e1d-5c3a-9a2b-62696c6c0000")

// seedHistory is how many paid invoices the demo workspace has.
const seedHistory = 3

// seedTiers are the v2 product tiers the demo workspace holds (ADR-0027 §3, on sale since D-1130): the products whose
// modules the demo seeds, so every module it shows is in its tiers — owlKEEPER Pro (inbox, checkout, shield and play's
// vouchers; 5 seats for its 4 staff), owlERP, owlCONNECT, owlLIVE and owlXR (try-on). owlEDU's Free start always joins.
var seedTiers = []string{"keeper_pro", "erp", "connect", "live", "xr"}

// seedLegacyPlan is the ladder plan the demo workspace falls back to while the v2 tiers are not on sale.
const seedLegacyPlan = "growth"

// Seed implements module.Seeder (tenant "Dhaka Threads Ltd."): the workspace holds the v2 product tiers seedTiers
// (plan "modules", one tier item each, N-08: never a ladder plan next to tiers), monthly, on the Bangladesh (bKash) rail,
// active and paid up, with three paid monthly invoices of one line per tier. The current period started ten days ago,
// so nothing renews, falls due or reaches dunning or suspension for about three weeks. A workspace that already has a
// subscription is left exactly as it is (the seeder never resets billing state), except a trial that only the
// identity.tenant.created consumer wrote (it can win the race on a fresh database): that one becomes the demo state.
// While the v2 catalogue is not approved the workspace is on the legacy Growth plan instead (as before 2026-12-12).
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	if err := s.seedTokens(ctx, d, tenantID); err != nil {
		return err
	}
	if cur, err := s.read(ctx, tenantID); err == nil && !untouchedTrial(cur) {
		return nil
	} else if err != nil && !apperr.IsNotFound(err) {
		return err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return err
	}
	rail, currency := railFor(prof.Pack)
	p, err := s.provider(ctx, cfg, rail)
	if err != nil {
		return err
	}
	is := cfg.issuer(rail)
	now := s.now()
	dayStart := func(t time.Time) time.Time {
		l := t.In(is.location())
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, is.location()).UTC()
	}
	start := dayStart(now.AddDate(0, 0, -10))
	sub := Subscription{ID: seed.ID(SeedNamespace, tenantID, "subscription"), TenantID: tenantID,
		Rail: rail, Collection: collectionFor(p.Capabilities()), Status: StatusActive, Currency: currency, Interval: IntervalMonth,
		CurrentPeriodStart: start, CreatedAt: start.AddDate(0, -seedHistory, 0), UpdatedAt: now, Version: 1}
	sel, err := s.seedSelection(cfg, sub)
	if err != nil {
		return err
	}
	sub.PlanCode, sub.AmountMinor, sub.Interval = sel.plan, sel.amountMinor, sel.interval
	sub.CurrentPeriodEnd = addInterval(start, sel.interval)
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		// the items go in before the subscription's consequences apply (save / syncTenant): with
		// billing.enforce_entitlements on, those switch the workspace's modules to what the items entitle, and with no
		// items yet the modular plan entitles only the core modules
		putItems := func() error {
			for _, it := range sel.items {
				if err := s.st.putItem(t.ctx, t.tx, tenantID, sub.ID, it, t.now); err != nil {
					return err
				}
			}
			return nil
		}
		cur, err := t.sub()
		switch {
		case err == nil:
			// identity.tenant.created was consumed first and started a trial: replace it if nothing happened yet
			open, err := s.st.listInvoices(t.ctx, t.tx, tenantID, false, time.Time{}, uuid.Nil, 1)
			if err != nil {
				return err
			}
			if !untouchedTrial(cur) || len(open) > 0 {
				return nil
			}
			sub.ID, sub.Version, sub.CreatedAt = cur.ID, cur.Version, cur.CreatedAt
			if _, err := s.st.deleteAllItems(t.ctx, t.tx, tenantID); err != nil {
				return err
			}
			if err := putItems(); err != nil {
				return err
			}
			if _, err := t.save(cur, sub); err != nil {
				return err
			}
			if t.enforce && cur.PlanCode == sub.PlanCode { // same plan label (a modular trial): save applied nothing
				if err := t.applyModules(sub); err != nil {
					return err
				}
			}
		case apperr.IsNotFound(err):
			if err := s.st.insertSubscription(t.ctx, t.tx, sub); err != nil { // first: the items reference it
				return err
			}
			if err := putItems(); err != nil {
				return err
			}
			if err := t.syncTenant(nil, sub); err != nil {
				return err
			}
		default:
			return err
		}
		for i := seedHistory; i >= 1; i-- {
			ps := start.AddDate(0, -i, 0)
			pe := addInterval(ps, sel.interval)
			if sel.interval == IntervalYear {
				ps, pe = start.AddDate(-i, 0, 0), start.AddDate(-i+1, 0, 0)
			}
			paid := ps.Add(26 * time.Hour)
			number, err := s.st.nextNumber(t.ctx, t.tx, cfg.prefix(rail), ps.In(is.location()).Year())
			if err != nil {
				return err
			}
			id := seed.ID(SeedNamespace, tenantID, "invoice", i)
			inv := Invoice{ID: id, TenantID: tenantID, SubscriptionID: sub.ID, Number: number, Rail: rail, Kind: KindRenewal,
				PlanCode: sel.plan, PeriodStart: ps, PeriodEnd: pe, AmountMinor: sel.amountMinor, Currency: currency,
				Lines:  sel.lines(cfg, rail, ps, pe),
				Status: InvoicePaid, IssuedAt: ps, DueAt: ps, PaidAt: &paid, LegalIssuer: is, Provider: rail,
				PaymentRef: fmt.Sprintf("seed:BK%08d", 41_000_000+i), PaymentAttempts: 1, CreatedAt: ps, UpdatedAt: paid}
			if err := s.st.insertInvoice(t.ctx, t.tx, inv); err != nil {
				return err
			}
		}
		return nil
	})
	if isUniqueViolation(err) {
		return nil // seeded concurrently
	}
	if err != nil {
		return err
	}
	// the token tiers follow the new subscription now (a trial's derived tiers would otherwise wait for the grant job)
	_, err = s.syncTiers(ctx, tenantID, false)
	return err
}

// seedPlan is what the demo workspace is subscribed to: the plan, its price per interval, the subscription items and
// one period's invoice lines.
type seedPlan struct {
	plan        string
	amountMinor int64
	interval    string
	items       []Item
	lines       func(cfg Settings, rail string, start, end time.Time) []InvoiceLine
}

// seedSelection prices the demo workspace's subscription: the v2 tiers seedTiers on the modular plan, monthly, from the
// v2 catalogue (bundles and pilot terms as for any buyer); the legacy ladder plan while the tiers are not on sale.
func (s *service) seedSelection(cfg Settings, sub Subscription) (seedPlan, error) {
	if _, ok := cfg.modularPlan(); ok && cfg.pricingErr() == nil && cfg.Pricing.Status == CatalogApproved {
		codes := make([]string, len(seedTiers))
		for i, t := range seedTiers {
			codes[i] = tierItemCode(t)
		}
		q, _, err := cfg.tierQuoteFor(sub, codes, nil, sub.CurrentPeriodStart)
		if err != nil {
			return seedPlan{}, fmt.Errorf("billing seed: pricing the demo tiers: %w", err)
		}
		var items []Item
		for _, l := range q.Lines {
			if l.Kind == TierFree || l.Code == "" {
				continue
			}
			items = append(items, Item{Code: l.Code, Status: ItemActive, UnitAmountMinor: l.ListMinor, Currency: sub.Currency,
				Source: SourceCheckout, AddedAt: sub.CreatedAt, Quantity: max(l.Quantity, 1)})
		}
		return seedPlan{plan: PlanModules, amountMinor: q.PriceMinor, interval: q.Interval, items: items,
			lines: func(cfg Settings, rail string, start, end time.Time) []InvoiceLine {
				return tierLines(q, cfg, rail, start, end, "", false)
			}}, nil
	}
	s.d.Log.Warn("billing seed: the v2 tiers are not on sale; the demo workspace is on the legacy ladder plan", "plan", seedLegacyPlan,
		"pricing_status", cfg.Pricing.Status)
	plan, ok := cfg.plan(seedLegacyPlan)
	if !ok {
		plan, _ = cfg.plan(cfg.TrialPlan)
	}
	price, ok := plan.price(sub.Currency)
	if !ok {
		return seedPlan{}, fmt.Errorf("billing seed: plan %s has no %s price", plan.Code, sub.Currency)
	}
	return seedPlan{plan: plan.Code, amountMinor: price.AmountMinor, interval: price.Interval,
		lines: func(cfg Settings, rail string, start, end time.Time) []InvoiceLine {
			loc := cfg.issuer(rail).location()
			desc := fmt.Sprintf("%s (%s – %s)", plan.Name, start.In(loc).Format("2 Jan 2006"), end.In(loc).Format("2 Jan 2006"))
			return []InvoiceLine{{Description: desc, Quantity: 1, UnitAmountMinor: price.AmountMinor, AmountMinor: price.AmountMinor}}
		}}, nil
}

// untouchedTrial is a subscription only the trial start ever wrote.
func untouchedTrial(s Subscription) bool {
	return s.Status == StatusTrialing && s.Version == 1 && s.ProviderCustomerID == "" && s.ProviderSubscriptionID == ""
}

// seedTokens puts the demo workspace's action-token meter in shadow mode (ADR-0027: metered and shown, never refused) unless
// an operator already set its tokens settings, so the console shows a balance, tiers and use. Idempotent; the tiers and
// grants follow on the first metered call (or the hourly grant job).
func (s *service) seedTokens(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	cur, err := d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	if _, set := cur["tokens"]; set {
		return nil
	}
	cur["tokens"] = map[string]any{"mode": "shadow"}
	_, err = d.Settings.Set(ctx, &tenantID, ModuleID, cur, "seed")
	return err
}
