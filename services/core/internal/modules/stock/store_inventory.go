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
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------
// warehouses
// ---------------------------------------------------------------------------

const warehouseCols = `id, branch_id, code, name, address, is_default, created_at, updated_at, archived_at`

func scanWarehouse(row pgx.Row) (Warehouse, error) {
	var w Warehouse
	err := row.Scan(&w.ID, &w.BranchID, &w.Code, &w.Name, &w.Address, &w.IsDefault, &w.CreatedAt, &w.UpdatedAt, &w.ArchivedAt)
	return w, err
}

func (store) listWarehouses(ctx context.Context, tx pgx.Tx, includeArchived bool) ([]Warehouse, error) {
	q := `SELECT ` + warehouseCols + ` FROM stock.warehouses`
	if !includeArchived {
		q += ` WHERE archived_at IS NULL`
	}
	return db.AllOrEmpty(ctx, tx, scanWarehouse, q+` ORDER BY is_default DESC, code, id`)
}

func (store) getWarehouse(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Warehouse, error) {
	w, err := scanWarehouse(tx.QueryRow(ctx, `SELECT `+warehouseCols+` FROM stock.warehouses WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, apperr.NotFound("warehouse", id)
	}
	return w, err
}

func (store) warehouseByCode(ctx context.Context, tx pgx.Tx, code string) (Warehouse, error) {
	w, err := scanWarehouse(tx.QueryRow(ctx, `SELECT `+warehouseCols+` FROM stock.warehouses WHERE code = $1`,
		strings.ToUpper(strings.TrimSpace(code))))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, apperr.NotFound("warehouse", code)
	}
	return w, err
}

func (store) insertWarehouse(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, w Warehouse) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.warehouses (id, tenant_id, branch_id, code, name, address, is_default, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`, w.ID, tenantID, w.BranchID, w.Code, w.Name, jsonParam(w.Address), w.IsDefault, w.CreatedAt)
	return mapErr(err)
}

func (store) updateWarehouse(ctx context.Context, tx pgx.Tx, w Warehouse) error {
	if w.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE stock.warehouses SET is_default = false, updated_at = $2 WHERE is_default AND id <> $1`,
			w.ID, w.UpdatedAt); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE stock.warehouses SET name = $2, address = $3, is_default = $4, updated_at = $5, archived_at = $6,
		branch_id = $7 WHERE id = $1`, w.ID, w.Name, jsonParam(w.Address), w.IsDefault, w.UpdatedAt, w.ArchivedAt, w.BranchID)
	return mapErr(err)
}

// ---------------------------------------------------------------------------
// locations
// ---------------------------------------------------------------------------

const locationCols = `id, warehouse_id, code, name, kind, is_primary, created_at, archived_at`

func scanLocation(row pgx.Row) (Location, error) {
	var l Location
	err := row.Scan(&l.ID, &l.WarehouseID, &l.Code, &l.Name, &l.Kind, &l.IsPrimary, &l.CreatedAt, &l.ArchivedAt)
	return l, err
}

func collectLocations(rows pgx.Rows) ([]Location, error) {
	defer rows.Close()
	out := []Location{}
	for rows.Next() {
		l, err := scanLocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (store) listLocations(ctx context.Context, tx pgx.Tx, warehouseID *uuid.UUID, kind string) ([]Location, error) {
	where := []string{"archived_at IS NULL"}
	var args []any
	if warehouseID != nil {
		args = append(args, *warehouseID)
		where = append(where, fmt.Sprintf("warehouse_id = $%d", len(args)))
	}
	if kind != "" {
		args = append(args, kind)
		where = append(where, fmt.Sprintf("kind = $%d", len(args)))
	}
	rows, err := tx.Query(ctx, `SELECT `+locationCols+` FROM stock.locations WHERE `+strings.Join(where, " AND ")+
		` ORDER BY warehouse_id NULLS LAST, is_primary DESC, code`, args...)
	if err != nil {
		return nil, err
	}
	return collectLocations(rows)
}

func (store) getLocation(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Location, error) {
	l, err := scanLocation(tx.QueryRow(ctx, `SELECT `+locationCols+` FROM stock.locations WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("location", id)
	}
	return l, err
}

func (store) locationByCode(ctx context.Context, tx pgx.Tx, code string) (Location, error) {
	l, err := scanLocation(tx.QueryRow(ctx, `SELECT `+locationCols+` FROM stock.locations WHERE code = $1`, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("location", code)
	}
	return l, err
}

// insertLocation inserts l; with ifMissing a location with the same code is kept (idempotent provisioning).
func (store) insertLocation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, l Location, ifMissing bool) error {
	q := `INSERT INTO stock.locations (id, tenant_id, warehouse_id, code, name, kind, is_primary, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`
	if ifMissing {
		q += ` ON CONFLICT (tenant_id, code) DO NOTHING`
	}
	_, err := tx.Exec(ctx, q, l.ID, tenantID, l.WarehouseID, l.Code, l.Name, l.Kind, l.IsPrimary, l.CreatedAt)
	return mapErr(err)
}

func (store) primaryLocation(ctx context.Context, tx pgx.Tx, warehouseID uuid.UUID) (Location, error) {
	l, err := scanLocation(tx.QueryRow(ctx, `SELECT `+locationCols+` FROM stock.locations
		WHERE warehouse_id = $1 AND kind = 'internal' AND archived_at IS NULL ORDER BY is_primary DESC, code LIMIT 1`, warehouseID))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.Unprocessable("warehouse_has_no_location", "the warehouse has no internal stock location")
	}
	return l, err
}

// stockLocations returns the internal (non-archived) locations per warehouse.
func (store) stockLocations(ctx context.Context, tx pgx.Tx, warehouseIDs []uuid.UUID) (map[uuid.UUID][]Location, error) {
	rows, err := tx.Query(ctx, `SELECT `+locationCols+` FROM stock.locations
		WHERE warehouse_id = ANY($1) AND kind = 'internal' AND archived_at IS NULL ORDER BY is_primary DESC, code, id`, warehouseIDs)
	if err != nil {
		return nil, err
	}
	list, err := collectLocations(rows)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Location{}
	for _, l := range list {
		out[*l.WarehouseID] = append(out[*l.WarehouseID], l)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// lots
// ---------------------------------------------------------------------------

const lotCols = `id, product_id, code, kind, to_char(expires_on, 'YYYY-MM-DD'), created_at`

func scanLot(row pgx.Row) (Lot, error) {
	var l Lot
	err := row.Scan(&l.ID, &l.ProductID, &l.Code, &l.Kind, &l.ExpiresOn, &l.CreatedAt)
	return l, err
}

func (store) listLots(ctx context.Context, tx pgx.Tx, productID *uuid.UUID) ([]Lot, error) {
	q := `SELECT ` + lotCols + ` FROM stock.lots`
	var args []any
	if productID != nil {
		q += ` WHERE product_id = $1`
		args = append(args, *productID)
	}
	return db.AllOrEmpty(ctx, tx, scanLot, q+` ORDER BY product_id, created_at, code LIMIT 1000`, args...)
}

func (store) getLot(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Lot, error) {
	l, err := scanLot(tx.QueryRow(ctx, `SELECT `+lotCols+` FROM stock.lots WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("lot", id)
	}
	return l, err
}

func (store) lotByCode(ctx context.Context, tx pgx.Tx, productID uuid.UUID, code string) (Lot, error) {
	l, err := scanLot(tx.QueryRow(ctx, `SELECT `+lotCols+` FROM stock.lots WHERE product_id = $1 AND code = $2`, productID, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("lot", code)
	}
	return l, err
}

func (store) insertLot(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, l Lot) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.lots (id, tenant_id, product_id, code, kind, expires_on, created_at)
		VALUES ($1, $2, $3, $4, $5, $6::date, $7)`, l.ID, tenantID, l.ProductID, l.Code, l.Kind, l.ExpiresOn, l.CreatedAt)
	return mapErr(err)
}

// ---------------------------------------------------------------------------
// quants
// ---------------------------------------------------------------------------

// quantRow is a locked quant used by the allocation / move-apply paths.
type quantRow struct {
	ID         uuid.UUID
	ProductID  uuid.UUID
	LocationID uuid.UUID
	LotID      *uuid.UUID
	Qty        qty.Qty
	Reserved   qty.Qty
	LotSort    time.Time // FEFO/FIFO: lot expiry, else lot creation; zero for untracked
}

func (q quantRow) available() qty.Qty { return q.Qty.Sub(q.Reserved) }

type quantKey struct {
	ProductID  uuid.UUID
	LocationID uuid.UUID
	LotID      uuid.UUID // uuid.Nil = no lot
}

func (k quantKey) less(o quantKey) bool {
	if c := strings.Compare(k.ProductID.String(), o.ProductID.String()); c != 0 {
		return c < 0
	}
	if c := strings.Compare(k.LocationID.String(), o.LocationID.String()); c != 0 {
		return c < 0
	}
	return k.LotID.String() < o.LotID.String()
}

func lotPtr(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

const quantLockCols = `q.id, q.product_id, q.location_id, q.lot_id, q.qty, q.reserved_qty,
	coalesce(l.expires_on::timestamptz, l.created_at, 'epoch'::timestamptz)`

func collectQuantRows(rows pgx.Rows) ([]quantRow, error) {
	defer rows.Close()
	var out []quantRow
	for rows.Next() {
		var r quantRow
		if err := rows.Scan(&r.ID, &r.ProductID, &r.LocationID, &r.LotID, &r.Qty, &r.Reserved, &r.LotSort); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// lockQuants locks every quant of the products at the locations, in id order (deadlock-free:
// every writer of quants locks in ascending id order).
func (store) lockQuants(ctx context.Context, tx pgx.Tx, productIDs, locationIDs []uuid.UUID) ([]quantRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+quantLockCols+` FROM stock.quants q
		LEFT JOIN stock.lots l ON l.tenant_id = q.tenant_id AND l.id = q.lot_id
		WHERE q.product_id = ANY($1) AND q.location_id = ANY($2)
		ORDER BY q.id FOR UPDATE OF q`, productIDs, locationIDs)
	if err != nil {
		return nil, err
	}
	return collectQuantRows(rows)
}

// lockProductQuants locks every quant of the products (any location, any lot) in ascending id order.
func (store) lockProductQuants(ctx context.Context, tx pgx.Tx, productIDs []uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT id FROM stock.quants WHERE product_id = ANY($1) ORDER BY id FOR UPDATE`, productIDs)
	if err != nil {
		return err
	}
	_, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return err
}

// ensureQuantsLocked makes sure a quant exists for every key (inserting missing ones in key order, so
// concurrent inserters never deadlock) and returns them locked (ascending id).
func (st store) ensureQuantsLocked(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, keys []quantKey, now time.Time) (map[quantKey]quantRow, error) {
	if len(keys) == 0 {
		return map[quantKey]quantRow{}, nil
	}
	sorted := append([]quantKey(nil), keys...)
	for i := 1; i < len(sorted); i++ { // insertion sort: tiny slices
		for j := i; j > 0 && sorted[j].less(sorted[j-1]); j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	ids := make([]uuid.UUID, len(sorted))
	prods := make([]uuid.UUID, len(sorted))
	locs := make([]uuid.UUID, len(sorted))
	lots := make([]*uuid.UUID, len(sorted))
	for i, k := range sorted {
		ids[i] = newID()
		prods[i], locs[i], lots[i] = k.ProductID, k.LocationID, lotPtr(k.LotID)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO stock.quants (id, tenant_id, product_id, location_id, lot_id, qty, reserved_qty, updated_at)
		SELECT u.id, $1, u.p, u.l, u.lot, 0, 0, $6
		FROM unnest($2::uuid[], $3::uuid[], $4::uuid[], $5::uuid[]) WITH ORDINALITY AS u(id, p, l, lot, ord)
		ORDER BY u.ord
		ON CONFLICT (tenant_id, product_id, location_id, lot_id) DO NOTHING`,
		tenantID, ids, prods, locs, lots, now); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+quantLockCols+` FROM stock.quants q
		LEFT JOIN stock.lots l ON l.tenant_id = q.tenant_id AND l.id = q.lot_id
		JOIN unnest($1::uuid[], $2::uuid[], $3::uuid[]) AS k(p, loc, lot)
		  ON q.product_id = k.p AND q.location_id = k.loc AND q.lot_id IS NOT DISTINCT FROM k.lot
		ORDER BY q.id FOR UPDATE OF q`, prods, locs, lots)
	if err != nil {
		return nil, err
	}
	list, err := collectQuantRows(rows)
	if err != nil {
		return nil, err
	}
	out := make(map[quantKey]quantRow, len(list))
	for _, r := range list {
		out[quantKey{r.ProductID, r.LocationID, deref(r.LotID, uuid.Nil)}] = r
	}
	return out, nil
}

// addQuant applies a quantity delta to a locked quant. Without allowNeg a decrease below zero fails with
// ErrInsufficientStock; the CHECK (qty >= 0 OR allow_negative) is the database backstop.
func (store) addQuant(ctx context.Context, tx pgx.Tx, id uuid.UUID, delta, reservedDelta qty.Qty, allowNeg bool, now time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE stock.quants SET
			qty = qty + $2::numeric,
			reserved_qty = greatest(reserved_qty + $3::numeric, 0),
			allow_negative = (qty + $2::numeric < 0) AND ($4 OR $2::numeric >= 0),
			updated_at = $5
		WHERE id = $1 AND (qty + $2::numeric >= 0 OR $4 OR $2::numeric >= 0)`,
		id, delta, reservedDelta, allowNeg, now)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrInsufficientStock
	}
	return nil
}

// addReserved changes reserved_qty of locked quants (id → delta) in one statement.
func (store) addReserved(ctx context.Context, tx pgx.Tx, deltas map[uuid.UUID]qty.Qty, now time.Time) error {
	if len(deltas) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(deltas))
	vals := make([]string, 0, len(deltas))
	for id, d := range deltas {
		ids = append(ids, id)
		vals = append(vals, d.String())
	}
	_, err := tx.Exec(ctx, `UPDATE stock.quants q SET reserved_qty = greatest(q.reserved_qty + v.d, 0), updated_at = $3
		FROM unnest($1::uuid[], $2::numeric[]) AS v(id, d) WHERE q.id = v.id`, ids, vals, now)
	return mapErr(err)
}

// QuantFilter narrows GET /quants.
type QuantFilter struct {
	ProductID   *uuid.UUID
	WarehouseID *uuid.UUID
	LocationID  *uuid.UUID
	NonZero     bool
}

func (store) listQuants(ctx context.Context, tx pgx.Tx, f QuantFilter, limit int) ([]Quant, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.ProductID != nil {
		a := arg(*f.ProductID)
		where = append(where, "(q.product_id = "+a+" OR p.parent_id = "+a+")")
	}
	if f.WarehouseID != nil {
		where = append(where, "loc.warehouse_id = "+arg(*f.WarehouseID))
	}
	if f.LocationID != nil {
		where = append(where, "q.location_id = "+arg(*f.LocationID))
	}
	if f.NonZero {
		where = append(where, "(q.qty <> 0 OR q.reserved_qty <> 0)")
	}
	rows, err := tx.Query(ctx, `SELECT q.id, q.product_id, p.sku, p.name, q.location_id, loc.code, loc.warehouse_id,
			coalesce(w.code, ''), q.lot_id, coalesce(l.code, ''), q.qty, q.reserved_qty, q.updated_at
		FROM stock.quants q
		JOIN stock.products p ON p.tenant_id = q.tenant_id AND p.id = q.product_id
		JOIN stock.locations loc ON loc.tenant_id = q.tenant_id AND loc.id = q.location_id
		LEFT JOIN stock.warehouses w ON w.tenant_id = q.tenant_id AND w.id = loc.warehouse_id
		LEFT JOIN stock.lots l ON l.tenant_id = q.tenant_id AND l.id = q.lot_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY p.sku, loc.code, l.code NULLS FIRST LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Quant{}
	for rows.Next() {
		var x Quant
		if err := rows.Scan(&x.ID, &x.ProductID, &x.SKU, &x.ProductName, &x.LocationID, &x.LocationCode, &x.WarehouseID,
			&x.WarehouseCode, &x.LotID, &x.LotCode, &x.Qty, &x.ReservedQty, &x.UpdatedAt); err != nil {
			return nil, err
		}
		x.AvailableQty = x.Qty.Sub(x.ReservedQty)
		out = append(out, x)
	}
	return out, rows.Err()
}

// stockLevels aggregates internal quants per product × warehouse, plus open PO quantities (incoming).
func (store) stockLevels(ctx context.Context, tx pgx.Tx, productIDs []uuid.UUID) (map[uuid.UUID][]StockLevel, error) {
	rows, err := tx.Query(ctx, `WITH lvl AS (
			SELECT q.product_id, loc.warehouse_id, sum(q.qty) AS on_hand, sum(q.reserved_qty) AS reserved
			FROM stock.quants q JOIN stock.locations loc ON loc.tenant_id = q.tenant_id AND loc.id = q.location_id
			WHERE q.product_id = ANY($1) AND loc.kind = 'internal'
			GROUP BY q.product_id, loc.warehouse_id
		), inc AS (
			SELECT l.product_id, po.warehouse_id, sum(greatest(l.qty - l.qty_received, 0)) AS incoming
			FROM stock.purchase_order_lines l
			JOIN stock.purchase_orders po ON po.tenant_id = l.tenant_id AND po.id = l.purchase_order_id
			WHERE l.product_id = ANY($1) AND po.state IN ('draft', 'sent')
			GROUP BY l.product_id, po.warehouse_id
		)
		SELECT coalesce(lvl.product_id, inc.product_id), w.id, w.code,
			coalesce(lvl.on_hand, 0), coalesce(lvl.reserved, 0), coalesce(inc.incoming, 0)
		FROM lvl FULL JOIN inc ON inc.product_id = lvl.product_id AND inc.warehouse_id = lvl.warehouse_id
		JOIN stock.warehouses w ON w.id = coalesce(lvl.warehouse_id, inc.warehouse_id)
		ORDER BY w.is_default DESC, w.code`, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]StockLevel{}
	for rows.Next() {
		var pid uuid.UUID
		var l StockLevel
		if err := rows.Scan(&pid, &l.WarehouseID, &l.WarehouseCode, &l.OnHand, &l.Reserved, &l.Incoming); err != nil {
			return nil, err
		}
		l.Available = l.OnHand.Sub(l.Reserved)
		out[pid] = append(out[pid], l)
	}
	return out, rows.Err()
}

// onHandTotal is the product's internal + transit on-hand across all warehouses (for average cost).
func (store) onHandTotal(ctx context.Context, tx pgx.Tx, productID uuid.UUID) (qty.Qty, error) {
	var q qty.Qty
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(q.qty), 0) FROM stock.quants q
		JOIN stock.locations loc ON loc.tenant_id = q.tenant_id AND loc.id = q.location_id
		WHERE q.product_id = $1 AND loc.kind IN ('internal', 'transit')`, productID).Scan(&q)
	return q, err
}
