package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// SeedNamespace derives the demo subscription and invoice ids (idempotent seeding).
var SeedNamespace = uuid.MustParse("b1ae4a07-5e1d-5c3a-9a2b-62696c6c0000")

// seedHistory is how many paid invoices the demo workspace has.
const seedHistory = 3

// Seed implements module.Seeder (tenant "Dhaka Threads Ltd."): the workspace is on owletly suite: Growth, on the
// Bangladesh (bKash) rail, active and paid up, with three paid monthly invoices. The current period started ten
// days ago, so nothing renews, falls due or reaches dunning or suspension for about three weeks. A workspace that
// already has a subscription is left exactly as it is (the seeder never resets billing state), except a trial that
// only the identity.tenant.created consumer wrote (it can win the race on a fresh database): that one becomes the
// demo state.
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
	plan, ok := cfg.plan("growth")
	if !ok {
		plan, _ = cfg.plan(cfg.TrialPlan)
	}
	price, ok := plan.price(currency)
	if !ok {
		return fmt.Errorf("billing seed: plan %s has no %s price", plan.Code, currency)
	}
	is := cfg.issuer(rail)
	now := s.now()
	dayStart := func(t time.Time) time.Time {
		l := t.In(is.location())
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, is.location()).UTC()
	}
	start := dayStart(now.AddDate(0, 0, -10))
	sub := Subscription{ID: uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":subscription")), TenantID: tenantID,
		PlanCode: plan.Code, Rail: rail, Collection: collectionFor(p.Capabilities()), Status: StatusActive, Currency: currency,
		AmountMinor: price.AmountMinor, Interval: price.Interval, CurrentPeriodStart: start,
		CurrentPeriodEnd: addInterval(start, price.Interval), CreatedAt: start.AddDate(0, -seedHistory, 0), UpdatedAt: now, Version: 1}
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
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
			if _, err := t.save(cur, sub); err != nil {
				return err
			}
		case apperr.IsNotFound(err):
			if err := s.st.insertSubscription(t.ctx, t.tx, sub); err != nil {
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
			pe := addInterval(ps, price.Interval)
			if price.Interval == IntervalYear {
				ps, pe = start.AddDate(-i, 0, 0), start.AddDate(-i+1, 0, 0)
			}
			paid := ps.Add(26 * time.Hour)
			number, err := s.st.nextNumber(t.ctx, t.tx, cfg.prefix(rail), ps.In(is.location()).Year())
			if err != nil {
				return err
			}
			id := uuid.NewSHA1(SeedNamespace, []byte(fmt.Sprintf("%s:invoice:%d", tenantID, i)))
			desc := fmt.Sprintf("%s (%s – %s)", plan.Name, ps.In(is.location()).Format("2 Jan 2006"), pe.In(is.location()).Format("2 Jan 2006"))
			inv := Invoice{ID: id, TenantID: tenantID, SubscriptionID: sub.ID, Number: number, Rail: rail, Kind: KindRenewal,
				PlanCode: plan.Code, PeriodStart: ps, PeriodEnd: pe, AmountMinor: price.AmountMinor, Currency: currency,
				Lines:  []InvoiceLine{{Description: desc, Quantity: 1, UnitAmountMinor: price.AmountMinor, AmountMinor: price.AmountMinor}},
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
	return err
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
