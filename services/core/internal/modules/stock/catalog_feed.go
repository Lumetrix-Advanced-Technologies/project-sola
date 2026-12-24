package stock

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// The catalogue feed of a till (contracts.CatalogFeed; added 2026-12-25 for the POS app, public beta track B4): the
// sellable products with their price now and what the register's warehouse has available, then only what changed.
// A product row's updated_at is the cursor; a stock change shows as the quants' updated_at at the warehouse; a price
// event written, begun or ended (or a category changed, which moves category-scoped events) asks for a full sync,
// since it changes prices without touching the product rows.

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
	out := contracts.CatalogChanges{Items: []contracts.CatalogItem{}, Stock: map[uuid.UUID]qty.Qty{}}
	err = c.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := c.s.st.productsChanged(ctx, tx, req.Since, req.AfterUpdatedAt, req.AfterID, limit+1)
		if err != nil {
			return err
		}
		if len(ps) > limit {
			ps, out.More = ps[:limit], true
		}
		quotes, err := c.s.quoteMany(ctx, tx, cfg, ps, at)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(ps))
		for _, p := range ps {
			pids = append(pids, p.ID)
		}
		first := req.AfterUpdatedAt.IsZero() && req.AfterID == uuid.Nil
		if req.Since != nil && first {
			if out.PricingChanged, err = c.s.st.pricingChanged(ctx, tx, *req.Since, at); err != nil {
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
// written (archived included) or begun or ended in (since, at], or a category changed (category-scoped events follow
// the tree).
func (store) pricingChanged(ctx context.Context, tx pgx.Tx, since, at time.Time) (bool, error) {
	var changed bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock.price_events WHERE updated_at > $1
			OR (lower(period) > $1 AND lower(period) <= $2) OR (upper(period) > $1 AND upper(period) <= $2))
		OR EXISTS (SELECT 1 FROM stock.categories WHERE updated_at > $1)`, since, at).Scan(&changed)
	return changed, err
}
