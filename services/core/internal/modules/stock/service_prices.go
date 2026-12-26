package stock

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// ---------------------------------------------------------------------------
// pricing
// ---------------------------------------------------------------------------

// quoteHorizon bounds how far ahead upcoming events are loaded for Quote.ValidUntil.
const quoteHorizon = 400 * 24 * time.Hour

func toPricing(p Product, parents map[uuid.UUID]*uuid.UUID) pricingProduct {
	return pricingProduct{ID: p.ID, ParentID: p.ParentID, CategoryPath: categoryPath(parents, p.CategoryID),
		ListPriceMinor: p.ListPriceMinor, OffSeasonPriceMinor: p.OffSeasonPriceMinor, Currency: p.Currency,
		IsSeasonal: p.IsSeasonal, ActiveMonths: p.ActiveMonths, OffSeasonBehavior: p.OffSeasonBehavior, Archived: p.ArchivedAt != nil}
}

// quoteTx prices p at `at`, for branch when it is set (B7: the caller resolved it through pricingBranch, so it is nil
// while branch pricing is off).
func (s *service) quoteTx(ctx context.Context, tx pgx.Tx, cfg Settings, p Product, branch *uuid.UUID, at time.Time) (contracts.Quote, error) {
	parents, err := s.st.categoryParents(ctx, tx)
	if err != nil {
		return contracts.Quote{}, err
	}
	pp := toPricing(p, parents)
	evs, err := s.st.eventsForProduct(ctx, tx, p.ID, p.ParentID, pp.CategoryPath, at, quoteHorizon)
	if err != nil {
		return contracts.Quote{}, err
	}
	var bp *int64
	if branch != nil {
		prices, err := s.st.branchPriceMap(ctx, tx, *branch, []uuid.UUID{p.ID})
		if err != nil {
			return contracts.Quote{}, err
		}
		bp = branchPriceIn(prices, p)
	}
	return computeBranchQuote(pp, branch, bp, evs, at, cfg.location(), cfg.EventPriceRoundingMinor), nil
}

// QuotePrice prices a product at `at` (zero = now), for a branch when branchID is set and branch pricing is on (B7:
// the branch's price and the events limited to it; nil = the workspace's prices, as every online channel sees them).
func (s *service) QuotePrice(ctx context.Context, tenantID, productID uuid.UUID, branchID *uuid.UUID, at time.Time) (contracts.Quote, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.Quote{}, err
	}
	if at.IsZero() {
		at = s.now()
	}
	branch := s.pricingBranch(ctx, tenantID, branchID)
	var q contracts.Quote
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, productID)
		if err != nil {
			return err
		}
		q, err = s.quoteTx(ctx, tx, cfg, p, branch, at)
		return err
	})
	return q, err
}

// quoteMany prices many products at once (one events + categories load), for branch when it is set (resolved
// through pricingBranch).
func (s *service) quoteMany(ctx context.Context, tx pgx.Tx, cfg Settings, ps []Product, branch *uuid.UUID, at time.Time) (map[uuid.UUID]contracts.Quote, error) {
	out := make(map[uuid.UUID]contracts.Quote, len(ps))
	if len(ps) == 0 {
		return out, nil
	}
	parents, err := s.st.categoryParents(ctx, tx)
	if err != nil {
		return nil, err
	}
	evs, err := s.st.eventsInWindow(ctx, tx, at, at.Add(quoteHorizon))
	if err != nil {
		return nil, err
	}
	var prices map[uuid.UUID]BranchPrice
	if branch != nil {
		ids := make([]uuid.UUID, len(ps))
		for i, p := range ps {
			ids[i] = p.ID
		}
		if prices, err = s.st.branchPriceMap(ctx, tx, *branch, ids); err != nil {
			return nil, err
		}
	}
	loc := cfg.location()
	for _, p := range ps {
		out[p.ID] = computeBranchQuote(toPricing(p, parents), branch, branchPriceIn(prices, p), evs, at, loc, cfg.EventPriceRoundingMinor)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// price events
// ---------------------------------------------------------------------------

// ListPriceEvents lists price events; a branch-scoped caller (or ?branch_id) sees the workspace-wide ones and those
// limited to their branches (B7).
func (s *service) ListPriceEvents(ctx context.Context, tenantID uuid.UUID, f PriceEventFilter) ([]PriceEvent, error) {
	var out []PriceEvent
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil {
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listPriceEvents(ctx, tx, f)
		return err
	})
	return out, err
}

func (s *service) GetPriceEvent(ctx context.Context, tenantID, id uuid.UUID) (PriceEvent, error) {
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (PriceEvent, error) { return s.st.getPriceEvent(ctx, tx, id) })
	if err != nil {
		return out, err
	}
	return out, checkEventScope(ctx, out, false)
}

func priceEvt(e PriceEvent, change string) priceRuleEvent {
	from, to := e.StartsAt, e.EndsAt
	return priceRuleEvent{ProductID: e.ProductID, RuleID: e.ID, Kind: "event", EffectiveFrom: &from, EffectiveTo: &to,
		Change: change, Scope: e.Scope, CategoryID: e.CategoryID, Code: e.Code, BranchIDs: e.BranchIDs}
}

func (s *service) CreatePriceEvent(ctx context.Context, tenantID uuid.UUID, in PriceEventInput) (PriceEvent, error) {
	now := s.now()
	e := PriceEvent{ID: newID(), Code: strings.ToLower(strings.TrimSpace(in.Code)), Name: strings.TrimSpace(in.Name),
		NameBN: strings.TrimSpace(in.NameBN), Kind: strings.ToLower(strings.TrimSpace(in.Kind)), StartsAt: in.StartsAt.UTC(),
		EndsAt: in.EndsAt.UTC(), PriceMinor: in.PriceMinor, PercentOffBPS: in.PercentOffBPS,
		Currency: strings.ToUpper(strings.TrimSpace(in.Currency)), Scope: strings.ToLower(strings.TrimSpace(in.Scope)),
		ProductID: in.ProductID, CategoryID: in.CategoryID, BranchIDs: normalizeBranchIDs(in.BranchIDs), Priority: in.Priority,
		Version: 1, CreatedAt: now, UpdatedAt: now}
	// an event without a currency is in the workspace's, or in its product's when it targets one: a fixed price in
	// another currency never applies (bestEvent), so a defaulted BDT silently did nothing for AUD products (BUG-0490)
	defaultCur := e.Currency == ""
	if defaultCur {
		cur, err := s.workspaceCurrency(ctx, tenantID)
		if err != nil {
			return PriceEvent{}, err
		}
		e.Currency = cur
	}
	if e.Scope == "" {
		switch {
		case e.ProductID != nil:
			e.Scope = ScopeProduct
		case e.CategoryID != nil:
			e.Scope = ScopeCategory
		default:
			e.Scope = ScopeAll
		}
	}
	if fes := validatePriceEvent(e); len(fes) > 0 {
		return e, apperr.Invalid("invalid price event", fes...)
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if e.ProductID != nil {
			p, err := s.st.getProduct(ctx, tx, *e.ProductID)
			if err != nil {
				return err
			}
			if defaultCur {
				e.Currency = p.Currency
			}
		}
		if e.CategoryID != nil {
			if _, err := s.st.getCategory(ctx, tx, *e.CategoryID); err != nil {
				return err
			}
		}
		if err := s.checkEventBranches(ctx, tx, tenantID, e); err != nil { // B7
			return err
		}
		if err := s.st.insertPriceEvent(ctx, tx, tenantID, e); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "created")); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.price_event.created", "stock.price_event", e.ID.String(), nil, e)
	})
	return e, err
}

func (s *service) UpdatePriceEvent(ctx context.Context, tenantID, id uuid.UUID, p PriceEventPatch) (PriceEvent, error) {
	var out PriceEvent
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getPriceEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.ArchivedAt != nil {
			return apperr.Unprocessable("price_event_deleted", "the price event was deleted")
		}
		if err := checkEventScope(ctx, before, true); err != nil { // B7: the caller's branches only
			return err
		}
		e := before
		if p.Name != nil {
			e.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBN != nil {
			e.NameBN = strings.TrimSpace(*p.NameBN)
		}
		if p.Kind != nil {
			e.Kind = strings.ToLower(strings.TrimSpace(*p.Kind))
		}
		if p.StartsAt != nil {
			e.StartsAt = p.StartsAt.UTC()
		}
		if p.EndsAt != nil {
			e.EndsAt = p.EndsAt.UTC()
		}
		if p.PriceMinor != nil {
			e.PriceMinor, e.PercentOffBPS = p.PriceMinor, nil
		}
		if p.PercentOffBPS != nil {
			e.PercentOffBPS, e.PriceMinor = p.PercentOffBPS, nil
		}
		if p.Priority != nil {
			e.Priority = *p.Priority
		}
		if p.BranchIDs != nil {
			e.BranchIDs = normalizeBranchIDs(*p.BranchIDs)
		}
		if fes := validatePriceEvent(e); len(fes) > 0 {
			return apperr.Invalid("invalid price event", fes...)
		}
		// the branches, the dates or the priority may have changed: the overlap of a branch-limited event is checked
		// again (a workspace-wide one is the EXCLUDE constraint's); an edit that keeps the branches as they were never
		// needs the flag, so a branch promotion can still be renamed or ended while branch pricing is off
		switch {
		case p.BranchIDs != nil:
			if err := s.checkEventBranches(ctx, tx, tenantID, e); err != nil {
				return err
			}
		case len(e.BranchIDs) > 0:
			if err := s.checkBranchOverlap(ctx, tx, tenantID, e); err != nil {
				return err
			}
		}
		e.UpdatedAt = s.now()
		expect := 0
		if p.Version != nil {
			expect = *p.Version
		}
		if err := s.st.updatePriceEvent(ctx, tx, e, expect); err != nil {
			return err
		}
		e.Version = before.Version + 1
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "updated")); err != nil {
			return err
		}
		out = e
		return s.audit(ctx, tx, tenantID, "stock.price_event.updated", "stock.price_event", e.ID.String(), before, e)
	})
	return out, err
}

func (s *service) DeletePriceEvent(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		e, err := s.st.getPriceEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if e.ArchivedAt != nil {
			return nil
		}
		if err := checkEventScope(ctx, e, true); err != nil { // B7
			return err
		}
		now := s.now()
		e.ArchivedAt, e.UpdatedAt = &now, now
		if err := s.st.updatePriceEvent(ctx, tx, e, 0); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "deleted")); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.price_event.deleted", "stock.price_event", e.ID.String(), e, nil)
	})
}
