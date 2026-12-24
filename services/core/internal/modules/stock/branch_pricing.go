package stock

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Branch prices and promotions (public beta, track B7; flag stock.branch_pricing). A branch price overrides a
// product's list price at one branch; a price event with branch_ids applies only to quotes for those branches. A quote
// is for a branch only when its caller names one (contracts.BranchQuoter: sales for counter sales and orders keyed in
// for a branch, the POS for its register); online channels name none and see the workspace's prices. With the flag
// off every quote is the workspace's: branch prices and branch-limited events are kept but never applied, and writing
// them is refused (403 feature_disabled).

// BranchPrice is a product's regular price at one branch.
type BranchPrice struct {
	ID         uuid.UUID `json:"id"`
	BranchID   uuid.UUID `json:"branch_id"`
	ProductID  uuid.UUID `json:"product_id"`
	SKU        string    `json:"sku"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
	Version    int       `json:"version"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// BranchPriceInput is PUT /branches/{id}/prices/{product_id}.
type BranchPriceInput struct {
	PriceMinor *int64 `json:"price_minor"`
	Version    *int   `json:"version,omitempty"` // optimistic locking of an existing price (0 / absent = any)
}

// BranchPriceFilter narrows GET /branch-prices.
type BranchPriceFilter struct {
	BranchID  *uuid.UUID
	ProductID *uuid.UUID
	BranchIDs []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch)
}

// pricingBranch is the branch a quote is priced for: branchID while branch pricing is on, else nil (the workspace's
// prices).
func (s *service) pricingBranch(ctx context.Context, tenantID uuid.UUID, branchID *uuid.UUID) *uuid.UUID {
	if branchID == nil || *branchID == uuid.Nil || !s.flag(ctx, tenantID, FlagBranchPricing) {
		return nil
	}
	id := *branchID
	return &id
}

// branchPriceIn is p's price in prices (nil when it has none, or one in another currency: a price recorded before a
// currency change never applies).
func branchPriceIn(prices map[uuid.UUID]BranchPrice, p Product) *int64 {
	bp, ok := prices[p.ID]
	if !ok || !strings.EqualFold(bp.Currency, p.Currency) {
		return nil
	}
	v := bp.PriceMinor
	return &v
}

func (s *service) ListBranchPrices(ctx context.Context, tenantID uuid.UUID, f BranchPriceFilter) ([]BranchPrice, error) {
	if err := s.requireFlag(ctx, tenantID, FlagBranchPricing, "branch prices"); err != nil {
		return nil, err
	}
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil {
		return nil, err
	}
	var out []BranchPrice
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listBranchPrices(ctx, tx, f)
		return err
	})
	return out, err
}

// SetBranchPrice creates or replaces the price of a product at a branch (the caller's branch: httpx.BranchScope).
func (s *service) SetBranchPrice(ctx context.Context, tenantID, branchID, productID uuid.UUID, in BranchPriceInput) (BranchPrice, error) {
	if err := s.requireFlag(ctx, tenantID, FlagBranchPricing, "branch prices"); err != nil {
		return BranchPrice{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branchID); err != nil {
		return BranchPrice{}, err
	}
	if in.PriceMinor == nil || *in.PriceMinor < 0 {
		return BranchPrice{}, apperr.Invalid("invalid branch price", apperr.Field("price_minor", "invalid", "price_minor is required and must be >= 0"))
	}
	var out BranchPrice
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.resolveBranch(ctx, tx, tenantID, &branchID); err != nil {
			return err
		}
		p, err := s.st.getProduct(ctx, tx, productID)
		if err != nil {
			return err
		}
		if p.ArchivedAt != nil {
			return apperr.Unprocessable("product_archived", p.SKU+" is archived")
		}
		// a template is never sold and its variants do not inherit a branch price (one per product): it would be stored
		// and apply nowhere (a service is sold, at a counter too, and takes one)
		if p.VariantCount > 0 {
			return contracts.ErrVariantRequired.WithMessage("%s has variants; set the price of a size/colour variant", p.SKU)
		}
		before, found, err := s.st.branchPriceForUpdate(ctx, tx, branchID, productID)
		if err != nil {
			return err
		}
		if in.Version != nil && *in.Version != 0 && (!found || before.Version != *in.Version) {
			return apperr.Conflict("version_conflict", "the branch price was changed by someone else; reload and retry")
		}
		now := s.now()
		out = BranchPrice{ID: newID(), BranchID: branchID, ProductID: p.ID, SKU: p.SKU, PriceMinor: *in.PriceMinor, Currency: p.Currency,
			UpdatedAt: now}
		change := "created"
		if found {
			change = "updated"
		}
		if err := s.st.upsertBranchPrice(ctx, tx, tenantID, &out); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, out.ID.String(), branchPriceEvt(out, change)); err != nil {
			return err
		}
		var prev any
		if found {
			prev = before
		}
		return s.audit(ctx, tx, tenantID, "stock.branch_price."+change, "stock.branch_price", out.ID.String(), prev, out)
	})
	return out, err
}

// DeleteBranchPrice removes a product's price at a branch (archived, so tills see the change): the product's list
// price applies there again. Idempotent.
func (s *service) DeleteBranchPrice(ctx context.Context, tenantID, branchID, productID uuid.UUID) error {
	if err := s.requireFlag(ctx, tenantID, FlagBranchPricing, "branch prices"); err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branchID); err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		bp, found, err := s.st.branchPriceForUpdate(ctx, tx, branchID, productID)
		if err != nil || !found {
			return err
		}
		if err := s.st.archiveBranchPrice(ctx, tx, bp.ID, s.now()); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, bp.ID.String(), branchPriceEvt(bp, "deleted")); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.branch_price.deleted", "stock.branch_price", bp.ID.String(), bp, nil)
	})
}

func branchPriceEvt(bp BranchPrice, change string) priceRuleEvent {
	pid := bp.ProductID
	return priceRuleEvent{ProductID: &pid, RuleID: bp.ID, Kind: "branch_price", Change: change, Scope: ScopeProduct,
		BranchIDs: []uuid.UUID{bp.BranchID}}
}

// --- price events limited to branches -----------------------------------------------------------------------------

// checkEventBranches validates a price event's branches before it is written: workspace-wide events (no branches)
// are for callers who see every branch, branch-limited ones need the flag, live branches and every one of them in the
// caller's scope; a branch-limited event must not overlap another for the same target, priority and a shared
// branch (409 price_event_overlap; the EXCLUDE constraint covers workspace-wide events only). It takes the tenant's
// price-event lock first.
func (s *service) checkEventBranches(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, e PriceEvent) error {
	if err := checkEventWriter(ctx, e); err != nil {
		return err
	}
	scope := httpx.BranchScopeFrom(ctx)
	if len(e.BranchIDs) == 0 {
		return scope.RequireUnscoped("a price event for every branch")
	}
	if !s.flag(ctx, tenantID, FlagBranchPricing) {
		return s.requireFlag(ctx, tenantID, FlagBranchPricing, "branch promotions")
	}
	for _, id := range e.BranchIDs {
		if err := scope.Check(id); err != nil {
			return err
		}
		if _, err := s.resolveBranch(ctx, tx, tenantID, &id); err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Invalid("invalid price event", apperr.Field("branch_ids", "not_found", "branch "+id.String()+" not found"))
			}
			return err
		}
	}
	return s.checkBranchOverlap(ctx, tx, tenantID, e)
}

// checkBranchOverlap refuses a branch-limited event that overlaps another live one for the same scope target and
// priority at a shared branch (409 price_event_overlap), under the tenant's price-event lock.
func (s *service) checkBranchOverlap(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, e PriceEvent) error {
	if err := s.st.lockPriceEvents(ctx, tx, tenantID); err != nil {
		return err
	}
	code, err := s.st.branchEventOverlap(ctx, tx, e)
	if err != nil {
		return err
	}
	if code != "" {
		return apperr.Conflict("price_event_overlap", fmt.Sprintf(
			"event %s for the same scope and priority overlaps this period at one of these branches; change the dates, the priority or the branches", code))
	}
	return nil
}

// checkEventWriter is the permission to write e: stock.pricing.manage writes every price event; without it,
// stock.branch_price.manage (what a branch manager holds, B7) writes branch-limited ones, the promotions of a branch,
// and never a workspace-wide one (403 permission_denied naming stock.pricing.manage). The route lets either in;
// the branches themselves are the scope checks'. A call with no principal (seeding) is the route's to have refused.
func checkEventWriter(ctx context.Context, e PriceEvent) error {
	p, ok := httpx.PrincipalFrom(ctx)
	if !ok || p.Can(PermPricingManage) || (len(e.BranchIDs) > 0 && p.Can(PermBranchPrice)) {
		return nil
	}
	return httpx.Check(ctx, PermPricingManage)
}

// checkEventScope is the branch scope of an existing event: a workspace-wide one is for callers who see every branch,
// a branch-limited one needs all its branches in scope (reads need one of them).
func checkEventScope(ctx context.Context, e PriceEvent, write bool) error {
	if write {
		if err := checkEventWriter(ctx, e); err != nil {
			return err
		}
	}
	scope := httpx.BranchScopeFrom(ctx)
	if scope.Unscoped() {
		return nil
	}
	if len(e.BranchIDs) == 0 {
		if write {
			return scope.RequireUnscoped("a price event for every branch")
		}
		return nil // everyone reads the workspace's prices
	}
	for _, id := range e.BranchIDs {
		if write {
			if err := scope.Check(id); err != nil {
				return err
			}
		} else if scope.Allows(id) {
			return nil
		}
	}
	if write {
		return nil
	}
	return scope.Check(e.BranchIDs[0])
}

// --- store ----------------------------------------------------------------------------------------------------------

const branchPriceCols = `bp.id, bp.branch_id, bp.product_id, p.sku, bp.price_minor, bp.currency, bp.version, bp.created_at, bp.updated_at`

const branchPriceFrom = ` FROM stock.branch_prices bp JOIN stock.products p ON p.tenant_id = bp.tenant_id AND p.id = bp.product_id`

func scanBranchPrice(row pgx.Row) (BranchPrice, error) {
	var b BranchPrice
	err := row.Scan(&b.ID, &b.BranchID, &b.ProductID, &b.SKU, &b.PriceMinor, &b.Currency, &b.Version, &b.CreatedAt, &b.UpdatedAt)
	b.Currency = strings.TrimSpace(b.Currency)
	return b, err
}

func (store) listBranchPrices(ctx context.Context, tx pgx.Tx, f BranchPriceFilter) ([]BranchPrice, error) {
	where := []string{"bp.archived_at IS NULL"}
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.BranchIDs != nil {
		where = append(where, "bp.branch_id = ANY("+arg(f.BranchIDs)+")")
	} else if f.BranchID != nil {
		where = append(where, "bp.branch_id = "+arg(*f.BranchID))
	}
	if f.ProductID != nil {
		where = append(where, "bp.product_id = "+arg(*f.ProductID))
	}
	rows, err := tx.Query(ctx, `SELECT `+branchPriceCols+branchPriceFrom+` WHERE `+strings.Join(where, " AND ")+
		` ORDER BY p.sku, bp.branch_id LIMIT 1000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BranchPrice{}
	for rows.Next() {
		b, err := scanBranchPrice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// branchPriceMap returns the live prices of the products at branch, by product.
func (store) branchPriceMap(ctx context.Context, tx pgx.Tx, branchID uuid.UUID, productIDs []uuid.UUID) (map[uuid.UUID]BranchPrice, error) {
	out := map[uuid.UUID]BranchPrice{}
	if len(productIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+branchPriceCols+branchPriceFrom+`
		WHERE bp.archived_at IS NULL AND bp.branch_id = $1 AND bp.product_id = ANY($2)`, branchID, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		b, err := scanBranchPrice(rows)
		if err != nil {
			return nil, err
		}
		out[b.ProductID] = b
	}
	return out, rows.Err()
}

// branchPriceForUpdate returns the live price of a product at a branch, row-locked (found=false when none).
func (store) branchPriceForUpdate(ctx context.Context, tx pgx.Tx, branchID, productID uuid.UUID) (BranchPrice, bool, error) {
	b, err := scanBranchPrice(tx.QueryRow(ctx, `SELECT `+branchPriceCols+branchPriceFrom+`
		WHERE bp.branch_id = $1 AND bp.product_id = $2 AND bp.archived_at IS NULL FOR UPDATE OF bp`, branchID, productID))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, false, nil
	}
	return b, err == nil, err
}

// upsertBranchPrice writes the branch's price of the product, reviving an archived row (one row per branch × product),
// and fills b's id, version and created_at from the stored row.
func (store) upsertBranchPrice(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, b *BranchPrice) error {
	err := tx.QueryRow(ctx, `INSERT INTO stock.branch_prices (id, tenant_id, branch_id, product_id, price_minor, currency, version,
		created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,1,$7,$7)
		ON CONFLICT (tenant_id, branch_id, product_id) DO UPDATE SET price_minor = EXCLUDED.price_minor,
		  currency = EXCLUDED.currency, version = stock.branch_prices.version + 1, updated_at = EXCLUDED.updated_at, archived_at = NULL
		RETURNING id, version, created_at`,
		b.ID, tenantID, b.BranchID, b.ProductID, b.PriceMinor, b.Currency, b.UpdatedAt).Scan(&b.ID, &b.Version, &b.CreatedAt)
	return mapErr(err)
}

func (store) archiveBranchPrice(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.branch_prices SET archived_at = $2, updated_at = $2, version = version + 1 WHERE id = $1`, id, now)
	return err
}
