package billing

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Product tiers of a workspace (ADR-0027 §3) and the grants they bring: the Free start's one-time tokens per product,
// a plan's monthly tokens (no rollover; yearly plans also grant monthly), the alpha's monthly grant.
//
// Tiers are DERIVED from the subscription. A workspace that bought product tiers (tiers_sale.go; on sale since the
// founders approved the v2 prices on 2026-12-11) holds exactly its tier items (source purchase, or pilot). A v1
// subscription (modules or a ladder plan) keeps its fee and its module entitlements and is mapped: a paying workspace (or
// a pilot, or the alpha) holds the plan tier of each product its modules belong to; any other workspace the products'
// Free start tiers. Every workspace holds owlERP (the base core) and owlEDU. Derived tiers follow the subscription (the
// hourly grant job and every payment re-derive them); a tier set by an operator is never overwritten.

// moduleProducts maps the v1 catalogue modules onto the v2 products.
var moduleProducts = map[string]string{"base": "erp", "shield": "erp", "pulse": "erp", "checkout": "keeper", "closer": "keeper",
	"play": "keeper", "connect": "connect", "live": "live", "try": "xr", "edu": "edu", "pos": "pos"}

// ensureTiers derives the workspace's tiers the first time (an existing workspace migrates on first use); tiers derived
// earlier, while the workspace was not metered, get the grants they owe (grantOwed). Called on metered paths only.
//
// The per-process cache (tiersKnown) holds until the workspace's next plan period end: a period that rolled over while
// metering was paused (advancePlans moves it without granting) is granted by the first metered call after it (review
// 2026-12-11). A tier change drops the cache (forgetTiers).
func (s *service) ensureTiers(ctx context.Context, tenantID uuid.UUID) error {
	now := s.clock(ctx)
	if v, ok := s.tiersKnown.Load(tenantID); ok {
		if until, _ := v.(time.Time); now.Before(until) {
			return nil
		}
	}
	has := false
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing.workspace_tiers WHERE tenant_id=$1)`, tenantID).Scan(&has)
	}); err != nil {
		return err
	}
	if !has {
		if _, err := s.syncTiers(ctx, tenantID, false); err != nil {
			return err
		}
	} else if err := s.grantOwed(ctx, tenantID); err != nil {
		return err
	}
	until := now.AddDate(100, 0, 0)
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var next *time.Time
		err := tx.QueryRow(ctx, `SELECT min(period_end) FROM billing.workspace_tiers WHERE tenant_id=$1 AND kind='plan' AND period_end > $2`,
			tenantID, now).Scan(&next)
		if next != nil {
			until = *next
		}
		return err
	}); err != nil {
		return err
	}
	s.tiersKnown.Store(tenantID, until)
	return nil
}

// forgetTiers drops the workspace from ensureTiers' cache (its tiers changed: the next metered call checks the grants
// owed, whatever the mode was when they changed).
func (s *service) forgetTiers(tenantID uuid.UUID) { s.tiersKnown.Delete(tenantID) }

// grantOwed grants what tiers derived while the workspace was not metered (tokens.mode off: the hourly job maps every
// workspace) owe it now that it is: each product's Free start and the running period's plan tokens ("grants start when
// metering does"). Idempotent (one Free start per product, one plan bucket per tier and period); once per workspace and
// process (ensureTiers' cache).
func (s *service) grantOwed(ctx context.Context, tenantID uuid.UUID) error {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil || op.mode == contracts.TokenModeOff {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		tiers, err := s.st.tiers(ctx, tx, tenantID, false)
		if err != nil {
			return err
		}
		for _, wt := range tiers {
			if err := s.grantFreeStart(ctx, tx, op, tenantID, wt.Product); err != nil {
				return err
			}
			if wt.Kind == TierPlan && wt.PeriodEnd != nil && wt.PeriodEnd.After(op.now) {
				if err := s.grantPlanPeriod(ctx, tx, op, tenantID, wt); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// heldModules lists the v1 catalogue modules a subscription gives (items of a modular one; otherwise every catalogue
// module whose platform modules its plan entitles), with the core and the free modules not switched off.
func (s *service) heldModules(cfg Settings, sub Subscription, items []Item) []string {
	held := []string{}
	if sub.modular() {
		held = append(held, codesOf(items, ItemActive, ItemRemoving)...)
		held = append(held, cfg.Catalog.coreCodes()...)
		for _, f := range cfg.Catalog.freeCodes() {
			if !slices.Contains(sub.optedOut(), f) {
				held = append(held, f)
			}
		}
	} else {
		ent := s.entitlementsWith(cfg, sub, nil)
		for _, m := range cfg.Catalog.Modules {
			if len(m.Modules) > 0 && !slices.ContainsFunc(m.Modules, func(id string) bool { return !ent.HasModule(id) }) {
				held = append(held, m.Code)
			}
		}
	}
	slices.Sort(held)
	return slices.Compact(held)
}

// paying reports whether the workspace pays for (or is given) plans: the alpha, a pilot, or a paid-up or dunning
// subscription with a price.
func paying(sub Subscription, now time.Time) bool {
	switch {
	case sub.PlanCode == PlanAlpha:
		return true
	case sub.Status == StatusCancelled || sub.Status == StatusTrialing:
		return false
	case sub.pilotAt(now):
		return true
	}
	return (sub.Status == StatusActive || sub.Status == StatusPastDue || sub.Status == StatusGrace || sub.Status == StatusSuspended) && sub.AmountMinor > 0
}

// deriveTiers maps a v1 subscription onto v2 tiers (pure).
func deriveTiers(pr PricingSettings, sub Subscription, held []string, now time.Time) []WorkspaceTier {
	byProduct := map[string][]string{"erp": nil, "edu": nil}
	for _, code := range held {
		if p, ok := moduleProducts[code]; ok {
			byProduct[p] = append(byProduct[p], code)
		}
	}
	pay := paying(sub, now)
	source := TierSourceDefault
	switch {
	case sub.PlanCode == PlanAlpha:
		source = TierSourceAlpha
	case sub.pilotAt(now) && sub.Status != StatusCancelled:
		source = TierSourcePilot
	case pay:
		source = TierSourceMigration
	}
	codes := make([]string, 0, len(byProduct))
	for p := range byProduct {
		codes = append(codes, p)
	}
	sort.Strings(codes)
	var out []WorkspaceTier
	for _, code := range codes {
		p, ok := pr.product(code)
		if !ok {
			continue
		}
		var t Tier
		switch {
		case p.Availability == ModuleComingSoon:
			continue // POS: nothing to hold until it ships
		case sub.PlanCode == PlanAlpha:
			t, ok = topPlan(p)
		case pay:
			t, ok = planCovering(p, byProduct[code])
		default:
			ok = false
		}
		if !ok {
			if t, ok = p.tierOfKind(TierFree); !ok {
				if t, ok = p.tierOfKind(TierPAYG); !ok {
					continue
				}
			}
		}
		wt := WorkspaceTier{ID: ids.New(), TenantID: sub.TenantID, Product: p.Code, Tier: t.Code, Kind: t.Kind, Quantity: 1, Source: source,
			StartedAt: now, CreatedAt: now, UpdatedAt: now}
		if t.Kind != TierPlan && source != TierSourceAlpha {
			wt.Source = TierSourceDefault
		}
		out = append(out, wt)
	}
	return out
}

// tiersFromItems are the tiers a workspace that bought product tiers holds (pure): its tier items (active, or ending with
// the period), with owlERP's and owlEDU's Free start, and the Free start of a product a held one needs (owlLIVE needs
// owlKEEPER); a cancelled subscription holds only the Free start tiers.
func tiersFromItems(pr PricingSettings, sub Subscription, items []Item, now time.Time) []WorkspaceTier {
	source := TierSourcePurchase
	if sub.pilotAt(now) && sub.Status != StatusCancelled {
		source = TierSourcePilot
	}
	held := map[string]WorkspaceTier{}
	add := func(t Tier, p Product, qty int, src string) {
		held[p.Code] = WorkspaceTier{ID: ids.New(), TenantID: sub.TenantID, Product: p.Code, Tier: t.Code, Kind: t.Kind, Quantity: max(qty, 1),
			Source: src, StartedAt: now, CreatedAt: now, UpdatedAt: now}
	}
	if sub.Status != StatusCancelled {
		for _, it := range items {
			if it.Status != ItemActive && it.Status != ItemRemoving {
				continue
			}
			code, ok := tierOfItem(it.Code)
			if !ok {
				continue
			}
			t, p, ok := pr.tier(code)
			if !ok || p.Availability == ModuleComingSoon {
				continue
			}
			qty := 1
			if t.Kind == TierAddOn {
				qty = max(it.Quantity, 1)
			}
			add(t, p, qty, source)
		}
	}
	need := []string{"erp", "edu"}
	for _, wt := range held {
		if p, ok := pr.product(wt.Product); ok && p.RequiresProduct != "" {
			need = append(need, p.RequiresProduct)
		}
	}
	for _, code := range need {
		if _, ok := held[code]; ok {
			continue
		}
		if p, ok := pr.product(code); ok {
			if t, ok := p.tierOfKind(TierFree); ok {
				add(t, p, 1, TierSourceDefault)
			}
		}
	}
	codes := make([]string, 0, len(held))
	for c := range held {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	out := make([]WorkspaceTier, 0, len(codes))
	for _, c := range codes {
		out = append(out, held[c])
	}
	return out
}

// withDroppedProducts adds to a derived tier set the products the workspace held but the subscription no longer gives (a
// tier or module removed at the period end, a cancellation): such a product falls back to its Free start tier (its plan
// tokens stop with the period), unless an operator set it.
func withDroppedProducts(pr PricingSettings, existing, want []WorkspaceTier, now time.Time) []WorkspaceTier {
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w.Product] = true
	}
	for _, ex := range existing {
		if wanted[ex.Product] || ex.Source == TierSourceOperator || ex.Kind == TierFree {
			continue
		}
		p, ok := pr.product(ex.Product)
		if !ok {
			continue
		}
		if t, ok := p.tierOfKind(TierFree); ok {
			want = append(want, WorkspaceTier{ID: ids.New(), TenantID: ex.TenantID, Product: p.Code, Tier: t.Code, Kind: t.Kind, Quantity: 1,
				Source: TierSourceDefault, StartedAt: now, CreatedAt: now, UpdatedAt: now})
		}
	}
	return want
}

// topPlan is a product's dearest plan tier (the alpha holds it).
func topPlan(p Product) (Tier, bool) {
	var best Tier
	found := false
	for _, t := range p.Tiers {
		if t.Kind == TierPlan && (!found || t.Prices["BDT"] > best.Prices["BDT"]) {
			best, found = t, true
		}
	}
	return best, found
}

// planCovering is the cheapest plan tier entitling every held module of the product (else the dearest plan).
func planCovering(p Product, held []string) (Tier, bool) {
	var plans []Tier
	for _, t := range p.Tiers {
		if t.Kind == TierPlan {
			plans = append(plans, t)
		}
	}
	if len(plans) == 0 {
		return Tier{}, false
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Prices["BDT"] < plans[j].Prices["BDT"] })
	for _, t := range plans {
		if len(minus(held, t.Entitlements)) == 0 {
			return t, true
		}
	}
	return plans[len(plans)-1], true
}

// productTiers is contracts.ProductTiers: the tiers syncTiers would derive now (product → tier), without writing
// anything, with a tier an operator set kept as applyTiers keeps it. A workspace without a subscription row holds the
// Free start tiers (deriveTiers of a subscription that pays nothing).
func (s *service) productTiers(ctx context.Context, tenantID uuid.UUID) (map[string]string, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	tc, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	sub, err := s.read(ctx, tenantID)
	if apperr.IsNotFound(err) {
		sub, err = Subscription{TenantID: tenantID}, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.clock(ctx)
	var items []Item
	var stored []WorkspaceTier
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if sub.modular() {
			if items, err = s.st.items(ctx, tx, tenantID); err != nil {
				return err
			}
		}
		stored, err = s.st.tiers(ctx, tx, tenantID, false)
		return err
	}); err != nil {
		return nil, err
	}
	var want []WorkspaceTier
	if sub.modular() && anyTierItem(codesOf(items, ItemActive, ItemRemoving)) {
		want = tiersFromItems(tc.Pricing, sub, items, now)
	} else {
		want = deriveTiers(tc.Pricing, sub, s.heldModules(cfg, sub, items), now)
	}
	out := map[string]string{}
	for _, w := range withDroppedProducts(tc.Pricing, stored, want, now) {
		out[w.Product] = w.Tier
	}
	for _, t := range stored {
		if t.Source == TierSourceOperator {
			out[t.Product] = t.Tier
		}
	}
	return out, nil
}

// TierChange is one product's tier change made by a sync or an operator.
type TierChange struct {
	Product string `json:"product"`
	From    string `json:"from,omitempty"`
	To      string `json:"to"`
	TopUp   int64  `json:"top_up_tokens,omitempty"`
}

// syncTiers re-derives the workspace's tiers from its v1 subscription and applies the changes (grants included).
// dryRun reports without writing.
func (s *service) syncTiers(ctx context.Context, tenantID uuid.UUID, dryRun bool) ([]TierChange, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var changes []TierChange
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		items, err := s.st.items(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		var want []WorkspaceTier
		if sub.modular() && anyTierItem(codesOf(items, ItemActive, ItemRemoving)) {
			want = tiersFromItems(op.cfg.Pricing, sub, items, op.now)
		} else {
			want = deriveTiers(op.cfg.Pricing, sub, s.heldModules(cfg, sub, items), op.now)
		}
		existing, err := s.st.tiers(ctx, tx, tenantID, false)
		if err != nil {
			return err
		}
		want = withDroppedProducts(op.cfg.Pricing, existing, want, op.now)
		if changes, err = s.applyTiers(ctx, tx, tenantID, op, want, false, dryRun); err != nil || dryRun {
			return err
		}
		// derived tiers carry when they were last derived (changed or not), so the grant job's resync set drains: a
		// subscription write that changes no tier is re-derived once (review 2026-12-11)
		_, err = tx.Exec(ctx, `UPDATE billing.workspace_tiers SET updated_at = greatest($2::timestamptz,
				(SELECT s.updated_at FROM billing.subscriptions s WHERE s.tenant_id = $1))
			WHERE tenant_id = $1 AND source IN ('default', 'migration', 'purchase', 'pilot', 'alpha')`, tenantID, op.now)
		return err
	})
	if err == nil && len(changes) > 0 && !dryRun {
		s.forgetTiers(tenantID)
	}
	return changes, err
}

// tokenOpFor is a token operation context for system work (grants, jobs, ops actions).
func (s *service) tokenOpFor(ctx context.Context, tenantID uuid.UUID) (tokenOp, error) {
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return tokenOp{}, err
	}
	op := tokenOp{cfg: cfg, actor: actorString(ctx), now: s.clock(ctx)}
	op.mode, op.reason = s.tokenMode(ctx, tenantID, cfg.Tokens)
	return op, nil
}

// applyTiers writes the wanted tiers (one per product). Derived changes (operator=false) never replace a tier an
// operator set or a workspace bought. A product started for the first time gets its Free start tokens; a plan started
// now gets its period's tokens; a plan upgraded within its period gets the prorated difference (rounded up); a
// downgrade keeps the period's tokens and grants the new plan's from the next period.
func (s *service) applyTiers(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp, want []WorkspaceTier, operator, dryRun bool) ([]TierChange, error) {
	existing, err := s.st.tiers(ctx, tx, tenantID, true)
	if err != nil {
		return nil, err
	}
	cur := map[string]WorkspaceTier{}
	for _, t := range existing {
		cur[t.Product] = t
	}
	var changes []TierChange
	for _, w := range want {
		ex, had := cur[w.Product]
		if had && !operator && ex.Source == TierSourceOperator {
			continue
		}
		if had && ex.Tier == w.Tier && ex.Quantity == w.Quantity && (ex.Source == w.Source || !operator) {
			continue
		}
		ch := TierChange{Product: w.Product, To: w.Tier}
		if had {
			ch.From = ex.Tier
		}
		newT, _, _ := op.cfg.Pricing.tier(w.Tier)
		w.TenantID = tenantID
		if had {
			w.ID, w.CreatedAt = ex.ID, ex.CreatedAt
		}
		w.UpdatedAt = op.now
		var topUp int64
		running := false // a plan change inside the old plan's running period
		if newT.Kind == TierPlan {
			oldT, _, _ := op.cfg.Pricing.tier(ex.Tier)
			if had && ex.Kind == TierPlan && ex.PeriodEnd != nil && ex.PeriodEnd.After(op.now) {
				// within a running period: keep it; an upgrade tops up the prorated difference
				running = true
				w.PeriodStart, w.PeriodEnd, w.StartedAt = ex.PeriodStart, ex.PeriodEnd, ex.StartedAt
				if diff := newT.TokensPerPeriod*int64(w.Quantity) - oldT.TokensPerPeriod*int64(ex.Quantity); diff > 0 {
					topUp = prorateUp(diff, ex.PeriodEnd.Sub(op.now), ex.PeriodEnd.Sub(*ex.PeriodStart))
				}
			} else {
				start, end := op.now, op.now.AddDate(0, 1, 0)
				w.PeriodStart, w.PeriodEnd, w.StartedAt = &start, &end, op.now
			}
		} else {
			w.PeriodStart, w.PeriodEnd = nil, nil
			if had {
				w.StartedAt = ex.StartedAt
			}
		}
		if dryRun {
			ch.TopUp = topUp
			changes = append(changes, ch)
			continue
		}
		if err := s.st.upsertTier(ctx, tx, w); err != nil {
			return nil, err
		}
		if op.mode != contracts.TokenModeOff { // grants start when metering does
			if !had {
				if err := s.grantFreeStart(ctx, tx, op, tenantID, w.Product); err != nil {
					return nil, err
				}
			}
			switch {
			case newT.Kind != TierPlan:
			case topUp > 0:
				// once per tier and period (the plan index): moving down and up again inside a period tops up nothing more
				ok, err := s.grantBucket(ctx, tx, op, Bucket{ID: ids.New(), TenantID: tenantID, Source: SourcePlan, Product: w.Product, Tier: w.Tier,
					PeriodStart: w.PeriodStart, PeriodEnd: w.PeriodEnd, TokensGranted: topUp, ExpiresAt: *w.PeriodEnd,
					DedupeKey: "upgrade:" + w.Tier + ":" + w.PeriodStart.UTC().Format(time.RFC3339), Reason: "upgrade from " + ch.From})
				if err != nil {
					return nil, err
				}
				if !ok {
					topUp = 0
				}
			case running:
				// a downgrade (or a move to a plan with as many tokens) keeps the running period's tokens and grants
				// nothing: the new plan's tokens start with the next period (advancePlans; ADR-0027 §7)
			default:
				if err := s.grantPlanPeriod(ctx, tx, op, tenantID, w); err != nil {
					return nil, err
				}
			}
		}
		ch.TopUp = topUp
		changes = append(changes, ch)
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.tier_changed", Resource: "billing.workspace_tier",
			ResourceID: w.Product, Before: map[string]any{"tier": ch.From}, After: map[string]any{"tier": w.Tier, "source": w.Source, "top_up_tokens": topUp}}); err != nil {
			return nil, err
		}
	}
	return changes, nil
}

// prorateUp is amount × rest / period rounded up (P2-09: an upgrade's prorated top-up).
func prorateUp(amount int64, rest, period time.Duration) int64 {
	if period <= 0 || rest <= 0 {
		return 0
	}
	if rest >= period {
		return amount
	}
	n := amount * int64(rest/time.Second)
	d := int64(period / time.Second)
	if d == 0 {
		return amount
	}
	return (n + d - 1) / d
}

// grantFreeStart grants a product's Free start tokens once per workspace.
func (s *service) grantFreeStart(ctx context.Context, tx pgx.Tx, op tokenOp, tenantID uuid.UUID, product string) error {
	p, ok := op.cfg.Pricing.product(product)
	if !ok {
		return nil
	}
	free, ok := p.tierOfKind(TierFree)
	if !ok || free.FreeStartTokens <= 0 {
		return nil
	}
	days := op.cfg.Pricing.Buckets.FreeStartExpiryDays
	if days <= 0 {
		days = 90
	}
	_, err := s.grantBucket(ctx, tx, op, Bucket{ID: ids.New(), TenantID: tenantID, Source: SourceFreeStart, Product: product, Tier: free.Code,
		TokensGranted: free.FreeStartTokens, ExpiresAt: op.now.AddDate(0, 0, days), Reason: "Free start", CreatedBy: "system:free_start"})
	return err
}

// grantPlanPeriod grants a plan tier's tokens for its current period: once per PRODUCT and period (a plan changed inside
// a period, whichever way, never brings a second period grant: an upgrade's top-up is applyTiers'), and once per tier
// and period (the plan index).
func (s *service) grantPlanPeriod(ctx context.Context, tx pgx.Tx, op tokenOp, tenantID uuid.UUID, wt WorkspaceTier) error {
	t, _, ok := op.cfg.Pricing.tier(wt.Tier)
	if !ok || t.Kind != TierPlan || t.TokensPerPeriod <= 0 || wt.PeriodStart == nil || wt.PeriodEnd == nil {
		return nil
	}
	if granted, err := s.st.planPeriodGranted(ctx, tx, tenantID, wt.Product, *wt.PeriodStart); err != nil || granted {
		return err
	}
	_, err := s.grantBucket(ctx, tx, op, Bucket{ID: ids.New(), TenantID: tenantID, Source: SourcePlan, Product: wt.Product, Tier: wt.Tier,
		PeriodStart: wt.PeriodStart, PeriodEnd: wt.PeriodEnd, TokensGranted: t.TokensPerPeriod * int64(max(wt.Quantity, 1)),
		ExpiresAt: *wt.PeriodEnd, Reason: "plan " + t.Name, CreatedBy: "system:plan_period"})
	return err
}

// setTiers is the ops action billing.set_tiers: the workspace holds these tiers now (one per product; source operator).
func (s *service) setTiers(ctx context.Context, tenantID uuid.UUID, codes []string, reason string) ([]TierChange, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var want []WorkspaceTier
	seen := map[string]string{}
	for _, c := range codes {
		t, p, ok := op.cfg.Pricing.tier(c)
		if !ok {
			return nil, apperr.Invalid("unknown tier", apperr.Field("tiers", "unknown", "no tier "+c+" in the catalogue"))
		}
		if prev, dup := seen[p.Code]; dup {
			return nil, apperr.Unprocessable("one_tier_per_product", "a workspace holds one tier per product ("+prev+" and "+c+")")
		}
		seen[p.Code] = c
		want = append(want, WorkspaceTier{ID: ids.New(), Product: p.Code, Tier: t.Code, Kind: t.Kind, Quantity: 1, Source: TierSourceOperator,
			StartedAt: op.now, CreatedAt: op.now})
	}
	var changes []TierChange
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		var err error
		if changes, err = s.applyTiers(ctx, tx, tenantID, op, want, true, false); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.tiers_set", Resource: "billing.workspace_tier",
			ResourceID: tenantID.String(), After: map[string]any{"tiers": codes, "reason": reason, "changes": changes}})
	})
	if err == nil {
		s.forgetTiers(tenantID) // the next metered call checks the grants owed (ensureTiers), whatever the mode was now
	}
	return changes, err
}

// --- the grant job ------------------------------------------------------------------------------------------------------

// runTokensGrantJob is job billing.tokens_grant_period: workspaces without tiers (or whose subscription changed since,
// or whose pilot window ended) are re-derived; plan periods that ended are re-derived first (a plan the subscription no
// longer pays for ends with its period), then start their next period with its tokens; alpha workspaces get their
// monthly grant. One workspace's failure never stops the others.
func (s *service) runTokensGrantJob(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System(JobTokensGrant))
	resync, due, alpha, err := s.tokenJobTenants(ctx, s.clock(ctx))
	if err != nil {
		return err
	}
	for _, tid := range resync {
		if _, err := s.syncTiers(ctx, tid, false); err != nil {
			s.d.Log.Warn("billing: token tiers sync", "tenant_id", tid, "err", err)
		}
	}
	for _, tid := range due {
		if !slices.Contains(resync, tid) {
			if _, err := s.syncTiers(ctx, tid, false); err != nil {
				s.d.Log.Warn("billing: token tiers sync before a new period", "tenant_id", tid, "err", err)
				continue // never grant a period the subscription may no longer pay for
			}
		}
		if err := s.advancePlans(ctx, tid); err != nil {
			s.d.Log.Warn("billing: plan token period", "tenant_id", tid, "err", err)
		}
	}
	for _, tid := range alpha {
		if err := s.grantAlpha(ctx, tid); err != nil {
			s.d.Log.Warn("billing: alpha token grant", "tenant_id", tid, "err", err)
		}
	}
	return nil
}

// tokenJobTenants selects the grant job's workspaces: resync (no tiers yet; the subscription changed since its tiers were
// last derived; a pilot window that ended while it still holds pilot tiers), due (a plan period ended) and alpha.
func (s *service) tokenJobTenants(ctx context.Context, now time.Time) (resync, due, alpha []uuid.UUID, err error) {
	err = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if resync, err = scanIDs(tx.Query(ctx, `SELECT s.tenant_id FROM billing.subscriptions s
			WHERE NOT EXISTS (SELECT 1 FROM billing.workspace_tiers t WHERE t.tenant_id = s.tenant_id)
			   OR s.updated_at > (SELECT max(t.updated_at) FROM billing.workspace_tiers t WHERE t.tenant_id = s.tenant_id
			                       AND t.source IN ('default', 'migration', 'purchase', 'pilot', 'alpha'))
			   OR (s.pilot_until <= $1 AND EXISTS (SELECT 1 FROM billing.workspace_tiers t WHERE t.tenant_id = s.tenant_id AND t.source = 'pilot'))
			ORDER BY s.tenant_id LIMIT 5000`, now)); err != nil {
			return err
		}
		if due, err = scanIDs(tx.Query(ctx, `SELECT DISTINCT tenant_id FROM billing.workspace_tiers WHERE kind = 'plan' AND period_end <= $1
			ORDER BY tenant_id LIMIT 5000`, now)); err != nil {
			return err
		}
		alpha, err = scanIDs(tx.Query(ctx, `SELECT tenant_id FROM billing.subscriptions WHERE plan_code = $1 AND status <> 'cancelled'
			ORDER BY tenant_id`, PlanAlpha))
		return err
	})
	return resync, due, alpha, err
}

func scanIDs(rows pgx.Rows, err error) ([]uuid.UUID, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// advancePlans starts the next period of every plan tier whose period ended (monthly; a period missed by far restarts
// now) and grants its tokens.
func (s *service) advancePlans(ctx context.Context, tenantID uuid.UUID) error {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		tiers, err := s.st.tiers(ctx, tx, tenantID, true)
		if err != nil {
			return err
		}
		for _, wt := range tiers {
			if wt.Kind != TierPlan || wt.PeriodEnd == nil || wt.PeriodEnd.After(op.now) {
				continue
			}
			start, end := *wt.PeriodEnd, wt.PeriodEnd.AddDate(0, 1, 0)
			for i := 0; !end.After(op.now) && i < 13; i++ {
				start, end = end, end.AddDate(0, 1, 0)
			}
			if !end.After(op.now) {
				start, end = op.now, op.now.AddDate(0, 1, 0)
			}
			wt.PeriodStart, wt.PeriodEnd, wt.UpdatedAt = &start, &end, op.now
			if err := s.st.upsertTier(ctx, tx, wt); err != nil {
				return err
			}
			if op.mode != contracts.TokenModeOff {
				if err := s.grantPlanPeriod(ctx, tx, op, tenantID, wt); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// grantAlpha gives an alpha workspace its monthly grant (kind alpha, never invoiced) while it is metered: once per
// calendar month (UTC), expiring at the month's end.
func (s *service) grantAlpha(ctx context.Context, tenantID uuid.UUID) error {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil || op.mode == contracts.TokenModeOff || op.cfg.Tokens.AlphaMonthlyTokens <= 0 {
		return err
	}
	if err := s.ensureTiers(ctx, tenantID); err != nil {
		return err
	}
	u := op.now.UTC()
	start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := s.grantBucket(ctx, tx, op, Bucket{ID: ids.New(), TenantID: tenantID, Source: SourceGrant, GrantKind: "alpha",
			TokensGranted: op.cfg.Tokens.AlphaMonthlyTokens, ExpiresAt: start.AddDate(0, 1, 0), Reason: "alpha monthly grant (A-27)",
			DedupeKey: "alpha:" + start.Format("2006-01"), CreatedBy: "system:alpha_grant"})
		return err
	})
}
