package stock

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------
// reorder rules
// ---------------------------------------------------------------------------

const reorderCols = `id, product_id, warehouse_id, min_qty, max_qty, multiple_qty, vendor_contact_id, vendor_name, active,
	triggered, last_triggered_at, created_at, updated_at`

func scanReorder(row pgx.Row) (ReorderRule, error) {
	var r ReorderRule
	err := row.Scan(&r.ID, &r.ProductID, &r.WarehouseID, &r.MinQty, &r.MaxQty, &r.MultipleQty, &r.VendorContactID, &r.VendorName,
		&r.Active, &r.Triggered, &r.LastTriggeredAt, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (store) listReorderRules(ctx context.Context, tx pgx.Tx, productID, warehouseID *uuid.UUID, activeOnly bool) ([]ReorderRule, error) {
	where := []string{"true"}
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if productID != nil {
		where = append(where, "product_id = "+arg(*productID))
	}
	if warehouseID != nil {
		where = append(where, "warehouse_id = "+arg(*warehouseID))
	}
	if activeOnly {
		where = append(where, "active")
	}
	rows, err := tx.Query(ctx, `SELECT `+reorderCols+` FROM stock.reorder_rules WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at, id LIMIT 2000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReorderRule{}
	for rows.Next() {
		r, err := scanReorder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) getReorderRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (ReorderRule, error) {
	q := `SELECT ` + reorderCols + ` FROM stock.reorder_rules WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	r, err := scanReorder(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, apperr.NotFound("reorder rule", id)
	}
	return r, err
}

func (store) insertReorderRule(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r ReorderRule) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.reorder_rules (id, tenant_id, product_id, warehouse_id, min_qty, max_qty, multiple_qty,
		vendor_contact_id, vendor_name, active, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5::numeric,$6::numeric,$7::numeric,$8,$9,$10,$11,$11)`,
		r.ID, tenantID, r.ProductID, r.WarehouseID, r.MinQty, r.MaxQty, r.MultipleQty, r.VendorContactID, r.VendorName, r.Active, r.CreatedAt)
	return mapErr(err)
}

func (store) updateReorderRule(ctx context.Context, tx pgx.Tx, r ReorderRule) error {
	_, err := tx.Exec(ctx, `UPDATE stock.reorder_rules SET min_qty = $2::numeric, max_qty = $3::numeric, multiple_qty = $4::numeric,
		vendor_contact_id = $5, vendor_name = $6, active = $7, triggered = $8, last_triggered_at = $9, updated_at = $10 WHERE id = $1`,
		r.ID, r.MinQty, r.MaxQty, r.MultipleQty, r.VendorContactID, r.VendorName, r.Active, r.Triggered, r.LastTriggeredAt, r.UpdatedAt)
	return mapErr(err)
}

func (store) deleteReorderRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM stock.reorder_rules WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound("reorder rule", id)
	}
	return err
}

// forecastRow is the replenishment view of one product in one warehouse.
type forecastRow struct {
	ProductID   uuid.UUID
	WarehouseID uuid.UUID
	OnHand      qty.Qty
	Reserved    qty.Qty
	Incoming    qty.Qty
}

// forecast is available + incoming: what will be free once open POs arrive.
func (f forecastRow) forecast() qty.Qty { return f.OnHand.Sub(f.Reserved).Add(f.Incoming) }

// forecasts returns on-hand / reserved / incoming for every stockable, active product × warehouse that has stock,
// an open PO or a reorder rule.
func (store) forecasts(ctx context.Context, tx pgx.Tx) ([]forecastRow, error) {
	rows, err := tx.Query(ctx, `WITH lvl AS (
			SELECT q.product_id, loc.warehouse_id, sum(q.qty) AS on_hand, sum(q.reserved_qty) AS reserved
			FROM stock.quants q JOIN stock.locations loc ON loc.tenant_id = q.tenant_id AND loc.id = q.location_id
			WHERE loc.kind = 'internal' GROUP BY 1, 2
		), inc AS (
			SELECT l.product_id, po.warehouse_id, sum(greatest(l.qty - l.qty_received, 0)) AS incoming
			FROM stock.purchase_order_lines l
			JOIN stock.purchase_orders po ON po.tenant_id = l.tenant_id AND po.id = l.purchase_order_id
			WHERE po.state IN ('draft', 'sent') GROUP BY 1, 2
		), keys AS (
			SELECT product_id, warehouse_id FROM lvl UNION SELECT product_id, warehouse_id FROM inc
			UNION SELECT product_id, warehouse_id FROM stock.reorder_rules WHERE active
		)
		SELECT k.product_id, k.warehouse_id, coalesce(lvl.on_hand, 0), coalesce(lvl.reserved, 0), coalesce(inc.incoming, 0)
		FROM keys k
		JOIN stock.products p ON p.id = k.product_id AND p.type = 'stockable' AND p.archived_at IS NULL
		JOIN stock.warehouses w ON w.id = k.warehouse_id AND w.archived_at IS NULL
		LEFT JOIN lvl ON lvl.product_id = k.product_id AND lvl.warehouse_id = k.warehouse_id
		LEFT JOIN inc ON inc.product_id = k.product_id AND inc.warehouse_id = k.warehouse_id
		WHERE NOT EXISTS (SELECT 1 FROM stock.products v WHERE v.parent_id = p.id AND v.archived_at IS NULL)
		ORDER BY k.product_id, k.warehouse_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []forecastRow
	for rows.Next() {
		var f forecastRow
		if err := rows.Scan(&f.ProductID, &f.WarehouseID, &f.OnHand, &f.Reserved, &f.Incoming); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (store) lowStockFlags(ctx context.Context, tx pgx.Tx) (map[[2]uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT product_id, warehouse_id FROM stock.low_stock_flags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]uuid.UUID]bool{}
	for rows.Next() {
		var p, w uuid.UUID
		if err := rows.Scan(&p, &w); err != nil {
			return nil, err
		}
		out[[2]uuid.UUID{p, w}] = true
	}
	return out, rows.Err()
}

// setLowStockFlag raises (on) or clears the low-stock flag; changed=false when it already was in that state —
// including when a concurrent run raised it first (the INSERT waits for that run and then does nothing).
func (store) setLowStockFlag(ctx context.Context, tx pgx.Tx, tenantID, productID, warehouseID uuid.UUID, on bool, now time.Time) (bool, error) {
	if on {
		tag, err := tx.Exec(ctx, `INSERT INTO stock.low_stock_flags (tenant_id, product_id, warehouse_id, flagged_at)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, tenantID, productID, warehouseID, now)
		return err == nil && tag.RowsAffected() == 1, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM stock.low_stock_flags WHERE product_id = $1 AND warehouse_id = $2`, productID, warehouseID)
	return err == nil && tag.RowsAffected() == 1, err
}

// claimReorderTrigger marks an armed rule as fired; false when it is not armed (any more) — e.g. a concurrent run
// (tick, reorder_check job, ops action, HTTP) fired it first: the UPDATE waits for that run's row lock and then
// re-checks "NOT triggered". Only the triggered columns are written, never a stale snapshot of the rule.
func (store) claimReorderTrigger(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE stock.reorder_rules SET triggered = true, last_triggered_at = $2, updated_at = $2
		WHERE id = $1 AND active AND NOT triggered`, id, now)
	return err == nil && tag.RowsAffected() == 1, err
}

// rearmReorderRule clears the fired flag once the forecast is back at or above min.
func (store) rearmReorderRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.reorder_rules SET triggered = false, updated_at = $2 WHERE id = $1 AND triggered`, id, now)
	return err
}

// ---------------------------------------------------------------------------
// purchase orders
// ---------------------------------------------------------------------------

const poCols = `id, number, state, vendor_contact_id, vendor_name, warehouse_id, currency, total_minor,
	to_char(expected_on, 'YYYY-MM-DD'), origin, note, version, created_at, updated_at, sent_at, received_at, cancelled_at`

func scanPO(row pgx.Row) (PurchaseOrder, error) {
	var p PurchaseOrder
	err := row.Scan(&p.ID, &p.Number, &p.State, &p.VendorContactID, &p.VendorName, &p.WarehouseID, &p.Currency, &p.TotalMinor,
		&p.ExpectedOn, &p.Origin, &p.Note, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.SentAt, &p.ReceivedAt, &p.CancelledAt)
	p.Currency = strings.TrimSpace(p.Currency)
	return p, err
}

// poHeader reads a purchase order without its lines (pgx.ErrNoRows when it is not there or not the tenant's).
func (store) poHeader(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (PurchaseOrder, error) {
	q := `SELECT ` + poCols + ` FROM stock.purchase_orders WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPO(tx.QueryRow(ctx, q, id))
}

func (st store) getPO(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (PurchaseOrder, error) {
	p, err := st.poHeader(ctx, tx, id, forUpdate)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.NotFound("purchase order", id)
	}
	if err != nil {
		return p, err
	}
	p.Lines, err = st.poLines(ctx, tx, id)
	return p, err
}

func (store) poLines(ctx context.Context, tx pgx.Tx, poID uuid.UUID) ([]PurchaseOrderLine, error) {
	rows, err := tx.Query(ctx, `SELECT l.id, l.line_no, l.product_id, p.sku, l.qty, l.qty_received, l.unit_cost_minor
		FROM stock.purchase_order_lines l JOIN stock.products p ON p.tenant_id = l.tenant_id AND p.id = l.product_id
		WHERE l.purchase_order_id = $1 ORDER BY l.line_no`, poID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PurchaseOrderLine{}
	for rows.Next() {
		var l PurchaseOrderLine
		if err := rows.Scan(&l.ID, &l.LineNo, &l.ProductID, &l.SKU, &l.Qty, &l.QtyReceived, &l.UnitCostMinor); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// POFilter narrows GET /purchase-orders.
type POFilter struct {
	State       string
	WarehouseID *uuid.UUID
	VendorID    *uuid.UUID
}

func (store) listPOs(ctx context.Context, tx pgx.Tx, f POFilter, after *opCursor, limit int) ([]PurchaseOrder, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.State != "" {
		where = append(where, "state = "+arg(f.State))
	}
	if f.WarehouseID != nil {
		where = append(where, "warehouse_id = "+arg(*f.WarehouseID))
	}
	if f.VendorID != nil {
		where = append(where, "vendor_contact_id = "+arg(*f.VendorID))
	}
	if after != nil {
		where = append(where, "(created_at, id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+poCols+` FROM stock.purchase_orders WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PurchaseOrder{}
	for rows.Next() {
		p, err := scanPO(rows)
		if err != nil {
			return nil, err
		}
		p.Lines = []PurchaseOrderLine{}
		out = append(out, p)
	}
	return out, rows.Err()
}

// draftReorderPO finds an open auto-generated draft PO for the vendor, warehouse and currency (row-locked). A vendor
// is its crm contact when the rule has one, else its name (trimmed, case-insensitive): matching on the contact alone
// put every name-only vendor's lines on one PO (NULL IS NOT DISTINCT FROM NULL).
func (st store) draftReorderPO(ctx context.Context, tx pgx.Tx, warehouseID uuid.UUID, vendorID *uuid.UUID, vendorName, currency string) (PurchaseOrder, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM stock.purchase_orders WHERE state = 'draft' AND origin = 'reorder'
		AND warehouse_id = $1 AND currency = $4
		AND ((CAST($2 AS uuid) IS NOT NULL AND vendor_contact_id = $2)
		  OR (CAST($2 AS uuid) IS NULL AND vendor_contact_id IS NULL AND lower(btrim(vendor_name)) = lower(btrim($3))))
		ORDER BY created_at, id LIMIT 1 FOR UPDATE`,
		warehouseID, vendorID, vendorName, currency).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return PurchaseOrder{}, false, nil
	}
	if err != nil {
		return PurchaseOrder{}, false, err
	}
	p, err := st.getPO(ctx, tx, id, false)
	return p, err == nil, err
}

func (store) insertPO(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p PurchaseOrder) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.purchase_orders (id, tenant_id, number, state, vendor_contact_id, vendor_name,
		warehouse_id, currency, total_minor, expected_on, origin, note, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::date,$11,$12,1,$13,$13)`,
		p.ID, tenantID, p.Number, p.State, p.VendorContactID, p.VendorName, p.WarehouseID, p.Currency, p.TotalMinor,
		p.ExpectedOn, p.Origin, p.Note, p.CreatedAt)
	return mapErr(err)
}

func (store) updatePOHeader(ctx context.Context, tx pgx.Tx, p PurchaseOrder) error {
	_, err := tx.Exec(ctx, `UPDATE stock.purchase_orders SET state = $2, vendor_contact_id = $3, vendor_name = $4,
		total_minor = $5, expected_on = $6::date, note = $7, updated_at = $8, sent_at = $9, received_at = $10, cancelled_at = $11,
		version = version + 1 WHERE id = $1`,
		p.ID, p.State, p.VendorContactID, p.VendorName, p.TotalMinor, p.ExpectedOn, p.Note, p.UpdatedAt, p.SentAt, p.ReceivedAt,
		p.CancelledAt)
	return mapErr(err)
}

func (store) replacePOLines(ctx context.Context, tx pgx.Tx, tenantID, poID uuid.UUID, lines []PurchaseOrderLine) error {
	if _, err := tx.Exec(ctx, `DELETE FROM stock.purchase_order_lines WHERE purchase_order_id = $1`, poID); err != nil {
		return err
	}
	for _, l := range lines {
		if _, err := tx.Exec(ctx, `INSERT INTO stock.purchase_order_lines (id, tenant_id, purchase_order_id, line_no, product_id,
			qty, qty_received, unit_cost_minor) VALUES ($1,$2,$3,$4,$5,$6::numeric,$7::numeric,$8)`,
			l.ID, tenantID, poID, l.LineNo, l.ProductID, l.Qty, l.QtyReceived, l.UnitCostMinor); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func (store) addPOReceived(ctx context.Context, tx pgx.Tx, lineID uuid.UUID, q qty.Qty) error {
	_, err := tx.Exec(ctx, `UPDATE stock.purchase_order_lines SET qty_received = qty_received + $2::numeric WHERE id = $1`, lineID, q)
	return err
}

// ---------------------------------------------------------------------------
// season alerts
// ---------------------------------------------------------------------------

// insertSeasonAlert records that the alert for (product, season start) was sent; false when it already was.
func (store) insertSeasonAlert(ctx context.Context, tx pgx.Tx, tenantID, productID uuid.UUID, startsOn string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO stock.season_alerts (tenant_id, product_id, season_starts_on, alerted_at)
		VALUES ($1, $2, $3::date, $4) ON CONFLICT DO NOTHING`, tenantID, productID, startsOn, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
