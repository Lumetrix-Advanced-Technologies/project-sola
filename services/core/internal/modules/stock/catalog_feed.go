package stock

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// The catalogue feed of a till (contracts.CatalogFeed; added 2026-12-25 for the POS app, public beta track B4): the
// sellable products with their price now (at the register's branch: its branch prices and promotions, B7) and what
// the register's warehouse has available, then only what changed.
// A product row's updated_at is the cursor; a stock change shows as the quants' updated_at at the warehouse; a price
// event written, begun or ended (or a category changed, which moves category-scoped events, or branch pricing switched
// on or off, stock.pricing_state) asks for a full sync, since it changes prices without touching the product rows.

var _ contracts.CatalogFeed = catalogPort{}

const (
	feedDefaultLimit = 200
	feedMaxLimit     = 500
)

// CatalogChanges implements contracts.CatalogFeed.
func (c catalogPort) CatalogChanges(ctx context.Context, tenantID uuid.UUID, req contracts.CatalogChangesRequest) (contracts.CatalogChanges, error) {
	cfg, err := c.s.settings(ctx, tenantID)
	if err != nil {
		return contracts.CatalogChanges{}, err
	}
	at := req.At
	if at.IsZero() {
		at = c.s.now()
	}
	limit := req.Limit
	if limit <= 0 {
		limit = feedDefaultLimit
	}
	limit = min(limit, feedMaxLimit)
	branch := c.s.pricingBranch(ctx, tenantID, req.BranchID) // B7: the register's branch prices
	first := req.AfterUpdatedAt.IsZero() && req.AfterID == uuid.Nil
	if first { // every sync records the branch-pricing state it serves, so a delta after a switch resyncs
		if err := c.s.noteBranchPricing(ctx, tenantID); err != nil {
			return contracts.CatalogChanges{}, err
		}
	}
	out := contracts.CatalogChanges{Items: []contracts.CatalogItem{}, Stock: map[uuid.UUID]qty.Qty{}}
	err = c.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := c.s.st.productsChanged(ctx, tx, req.Since, req.AfterUpdatedAt, req.AfterID, limit+1)
		if err != nil {
			return err
		}
		if len(ps) > limit {
			ps, out.More = ps[:limit], true
		}
		quotes, err := c.s.quoteMany(ctx, tx, cfg, ps, branch, at)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(ps))
		for _, p := range ps {
			pids = append(pids, p.ID)
		}
		if req.Since != nil && first {
			if out.PricingChanged, err = c.s.st.pricingChanged(ctx, tx, *req.Since, at, branch); err != nil {
				return err
			}
			moved, err := c.s.st.stockMovedAt(ctx, tx, req.WarehouseID, *req.Since)
			if err != nil {
				return err
			}
			pids = append(pids, moved...)
		}
		avail, err := c.s.st.availableAt(ctx, tx, req.WarehouseID, pids)
		if err != nil {
			return err
		}
		for _, p := range ps {
			item := contracts.CatalogItem{Product: p.toContract(), UpdatedAt: p.UpdatedAt, Sellable: p.ArchivedAt == nil && p.VariantCount == 0,
				Quote: quotes[p.ID]}
			if p.Type != TypeService {
				item.Available = avail[p.ID]
			}
			out.Items = append(out.Items, item)
		}
		if req.Since != nil && first {
			inPage := make(map[uuid.UUID]bool, len(ps))
			for _, p := range ps {
				inPage[p.ID] = true
			}
			for _, id := range pids[len(ps):] {
				if !inPage[id] {
					out.Stock[id] = avail[id]
				}
			}
		}
		return nil
	})
	return out, err
}

// productsChanged lists products in (updated_at, id) order after the cursor: with since, every product whose row
// changed after it (archived ones and templates included, so a till drops them); without, the sellable ones only
// (live, not a template that has live variants).
func (store) productsChanged(ctx context.Context, tx pgx.Tx, since *time.Time, afterUpdated time.Time, afterID uuid.UUID, limit int) ([]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productCols+productFrom+`
		WHERE ($1::timestamptz IS NOT NULL OR (p.archived_at IS NULL
		       AND NOT EXISTS (SELECT 1 FROM stock.products v WHERE v.tenant_id = p.tenant_id AND v.parent_id = p.id AND v.archived_at IS NULL)))
		  AND ($1::timestamptz IS NULL OR p.updated_at > $1)
		  AND (p.updated_at, p.id) > ($2::timestamptz, $3::uuid)
		ORDER BY p.updated_at, p.id LIMIT $4`, since, afterUpdated, afterID, limit)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

// stockMovedAt lists the products whose quants in the warehouse's internal locations changed after since (a move, a
// reservation held, committed or released).
func (store) stockMovedAt(ctx context.Context, tx pgx.Tx, warehouseID uuid.UUID, since time.Time) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT q.product_id FROM stock.quants q
		JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id AND l.kind = 'internal'
		WHERE l.warehouse_id = $1 AND q.updated_at > $2 ORDER BY q.product_id`, warehouseID, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// availableAt is on hand − reserved of each product in the warehouse's internal locations (absent = nothing there: 0).
func (store) availableAt(ctx context.Context, tx pgx.Tx, warehouseID uuid.UUID, productIDs []uuid.UUID) (map[uuid.UUID]qty.Qty, error) {
	out := make(map[uuid.UUID]qty.Qty, len(productIDs))
	if len(productIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT q.product_id, sum(q.qty - q.reserved_qty) FROM stock.quants q
		JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id AND l.kind = 'internal'
		WHERE l.warehouse_id = $1 AND q.product_id = ANY($2) GROUP BY q.product_id`, warehouseID, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var q qty.Qty
		if err := rows.Scan(&id, &q); err != nil {
			return nil, err
		}
		out[id] = q
	}
	return out, rows.Err()
}

// pricingChanged reports whether prices may have moved after since without a product row changing: a price event
// written (archived included) or begun or ended in (since, at], a category changed (category-scoped events follow
// the tree), branch pricing switched on or off (B7, stock.pricing_state), or, for a branch's feed, one of the
// branch's prices set or removed (B7; removed ones are archived).
func (store) pricingChanged(ctx context.Context, tx pgx.Tx, since, at time.Time, branch *uuid.UUID) (bool, error) {
	var changed bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock.price_events WHERE updated_at > $1
			OR (lower(period) > $1 AND lower(period) <= $2) OR (upper(period) > $1 AND upper(period) <= $2))
		OR EXISTS (SELECT 1 FROM stock.categories WHERE updated_at > $1)
		OR EXISTS (SELECT 1 FROM stock.pricing_state WHERE changed_at > $1)
		OR ($3::uuid IS NOT NULL AND EXISTS (SELECT 1 FROM stock.branch_prices WHERE branch_id = $3 AND updated_at > $1))`,
		since, at, branch).Scan(&changed)
	return changed, err
}

// noteBranchPricing records the branch-pricing state the feed serves now (flag stock.branch_pricing): when it differs
// from the recorded one, changed_at moves to now, which pricingChanged reports to every delta since an earlier time
// (the flag lives in platform.feature_flags, whose overrides can be cleared or set globally, so the feed watches the
// state it serves, not the flag's rows). The first observation of a workspace records no change. It writes only when
// the state moved.
func (s *service) noteBranchPricing(ctx context.Context, tenantID uuid.UUID) error {
	on := s.flag(ctx, tenantID, FlagBranchPricing)
	var recorded *bool
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var v bool
		err := tx.QueryRow(ctx, `SELECT branch_pricing FROM stock.pricing_state`).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		recorded = &v
		return err
	}); err != nil {
		return err
	}
	if recorded != nil && *recorded == on {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO stock.pricing_state AS ps (tenant_id, branch_pricing) VALUES ($1, $2)
			ON CONFLICT (tenant_id) DO UPDATE SET branch_pricing = EXCLUDED.branch_pricing, changed_at = $3
			WHERE ps.branch_pricing IS DISTINCT FROM EXCLUDED.branch_pricing`, tenantID, on, s.now())
		return err
	})
}
