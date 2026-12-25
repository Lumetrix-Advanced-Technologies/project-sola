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
	rows, err := tx.Query(ctx, q+` ORDER BY is_default DESC, code, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Warehouse{}
	for rows.Next() {
		w, err := scanWarehouse(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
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
	rows, err := tx.Query(ctx, q+` ORDER BY product_id, created_at, code LIMIT 1000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lot{}
	for rows.Next() {
		l, err := scanLot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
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

// ---------------------------------------------------------------------------
// operations and moves
// ---------------------------------------------------------------------------

const operationCols = `id, kind, state, ref, branch_id, warehouse_id, reservation_id, purchase_order_id, note, created_by, created_at, done_at, cancelled_at`

func scanOperation(row pgx.Row) (Operation, error) {
	var o Operation
	err := row.Scan(&o.ID, &o.Kind, &o.State, &o.Ref, &o.BranchID, &o.WarehouseID, &o.ReservationID, &o.PurchaseOrderID, &o.Note,
		&o.CreatedBy, &o.CreatedAt, &o.DoneAt, &o.CancelledAt)
	return o, err
}

func (store) insertOperation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o Operation, idemKey string) error {
	var key *string
	if idemKey != "" {
		key = &idemKey
	}
	_, err := tx.Exec(ctx, `INSERT INTO stock.operations (id, tenant_id, kind, state, ref, idem_key, warehouse_id, reservation_id,
		purchase_order_id, note, created_by, created_at, updated_at, done_at, branch_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12,$13,$14)`,
		o.ID, tenantID, o.Kind, o.State, o.Ref, key, o.WarehouseID, o.ReservationID, o.PurchaseOrderID, o.Note, o.CreatedBy,
		o.CreatedAt, o.DoneAt, o.BranchID)
	return mapErr(err)
}

// operationByIdem returns the operation created with idemKey (found=false when none).
func (st store) operationByIdem(ctx context.Context, tx pgx.Tx, idemKey string) (Operation, bool, error) {
	o, err := scanOperation(tx.QueryRow(ctx, `SELECT `+operationCols+` FROM stock.operations WHERE idem_key = $1`, idemKey))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, false, nil
	}
	if err != nil {
		return o, false, err
	}
	o.Moves, err = st.movesOf(ctx, tx, o.ID)
	return o, true, err
}

func (st store) getOperation(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Operation, error) {
	q := `SELECT ` + operationCols + ` FROM stock.operations WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	o, err := scanOperation(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, apperr.NotFound("operation", id)
	}
	if err != nil {
		return o, err
	}
	o.Moves, err = st.movesOf(ctx, tx, id)
	return o, err
}

func (store) setOperationState(ctx context.Context, tx pgx.Tx, id uuid.UUID, state string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.operations SET state = $2, updated_at = $3,
		done_at = CASE WHEN $2 = 'done' THEN $3 ELSE done_at END,
		cancelled_at = CASE WHEN $2 = 'cancelled' THEN $3 ELSE cancelled_at END WHERE id = $1`, id, state, now)
	return err
}

type opCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// OperationFilter narrows GET /operations.
type OperationFilter struct {
	Kind, State, Ref string
	WarehouseID      *uuid.UUID
	BranchID         *uuid.UUID
	BranchIDs        []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
}

func (store) listOperations(ctx context.Context, tx pgx.Tx, f OperationFilter, after *opCursor, limit int) ([]Operation, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.Kind != "" {
		where = append(where, "kind = "+arg(f.Kind))
	}
	if f.State != "" {
		where = append(where, "state = "+arg(f.State))
	}
	if f.Ref != "" {
		where = append(where, "ref = "+arg(f.Ref))
	}
	if f.WarehouseID != nil {
		where = append(where, "warehouse_id = "+arg(*f.WarehouseID))
	}
	if f.BranchIDs != nil {
		where = append(where, "branch_id = ANY("+arg(f.BranchIDs)+")")
	} else if f.BranchID != nil {
		where = append(where, "branch_id = "+arg(*f.BranchID))
	}
	if after != nil {
		where = append(where, "(created_at, id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+operationCols+` FROM stock.operations WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Operation{}
	for rows.Next() {
		o, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		o.Moves = []Move{}
		out = append(out, o)
	}
	return out, rows.Err()
}

const moveCols = `m.id, m.operation_id, o.branch_id, m.product_id, p.sku, m.qty, m.from_location_id, m.to_location_id, m.state, m.kind, m.ref,
	m.lot_id, m.unit_cost_minor, m.currency, m.done_at, m.created_at`

const moveFrom = ` FROM stock.moves m JOIN stock.products p ON p.tenant_id = m.tenant_id AND p.id = m.product_id
	JOIN stock.operations o ON o.tenant_id = m.tenant_id AND o.id = m.operation_id`

func scanMove(row pgx.Row) (Move, error) {
	var m Move
	err := row.Scan(&m.ID, &m.OperationID, &m.BranchID, &m.ProductID, &m.SKU, &m.Qty, &m.FromLocationID, &m.ToLocationID, &m.State, &m.Kind,
		&m.Ref, &m.LotID, &m.UnitCostMinor, &m.Currency, &m.DoneAt, &m.CreatedAt)
	m.Currency = strings.TrimSpace(m.Currency)
	return m, err
}

func collectMoves(rows pgx.Rows) ([]Move, error) {
	defer rows.Close()
	out := []Move{}
	for rows.Next() {
		m, err := scanMove(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (store) movesOf(ctx context.Context, tx pgx.Tx, operationID uuid.UUID) ([]Move, error) {
	rows, err := tx.Query(ctx, `SELECT `+moveCols+moveFrom+` WHERE m.operation_id = $1 ORDER BY m.created_at, m.id`, operationID)
	if err != nil {
		return nil, err
	}
	return collectMoves(rows)
}

// MoveFilter narrows GET /moves.
type MoveFilter struct {
	ProductID   *uuid.UUID
	LocationID  *uuid.UUID
	OperationID *uuid.UUID
	BranchID    *uuid.UUID  // the operation's branch
	BranchIDs   []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
	Kind, State string
	Ref         string
}

func (store) listMoves(ctx context.Context, tx pgx.Tx, f MoveFilter, after *opCursor, limit int) ([]Move, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.ProductID != nil {
		a := arg(*f.ProductID)
		where = append(where, "(m.product_id = "+a+" OR p.parent_id = "+a+")")
	}
	if f.LocationID != nil {
		a := arg(*f.LocationID)
		where = append(where, "(m.from_location_id = "+a+" OR m.to_location_id = "+a+")")
	}
	if f.OperationID != nil {
		where = append(where, "m.operation_id = "+arg(*f.OperationID))
	}
	if f.BranchIDs != nil {
		where = append(where, "o.branch_id = ANY("+arg(f.BranchIDs)+")")
	} else if f.BranchID != nil {
		where = append(where, "o.branch_id = "+arg(*f.BranchID))
	}
	if f.Kind != "" {
		where = append(where, "m.kind = "+arg(f.Kind))
	}
	if f.State != "" {
		where = append(where, "m.state = "+arg(f.State))
	}
	if f.Ref != "" {
		where = append(where, "m.ref = "+arg(f.Ref))
	}
	if after != nil {
		where = append(where, "(m.created_at, m.id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+moveCols+moveFrom+` WHERE `+strings.Join(where, " AND ")+
		` ORDER BY m.created_at DESC, m.id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	return collectMoves(rows)
}

// orderMoves returns the done outgoing and return moves of an order: refs "order:<id>" and "order:<id>:<suffix>"
// (re-reservations ":r<v>", dispatch re-reserves ":d<v>", customer returns ":rma:<return>").
func (store) orderMoves(ctx context.Context, tx pgx.Tx, orderRef string) ([]Move, error) {
	rows, err := tx.Query(ctx, `SELECT `+moveCols+moveFrom+` WHERE m.state = 'done' AND m.kind IN ('outgoing', 'return')
		AND (m.ref = $1 OR m.ref LIKE $2) ORDER BY m.created_at, m.id`, orderRef, escapeLike(orderRef)+":%")
	if err != nil {
		return nil, err
	}
	return collectMoves(rows)
}

// operationsByRef counts the operations of a kind recorded under ref.
func (store) operationsByRef(ctx context.Context, tx pgx.Tx, ref, kind string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM stock.operations WHERE ref = $1 AND kind = $2`, ref, kind).Scan(&n)
	return n, err
}

func (store) insertMove(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, m Move) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.moves (id, tenant_id, operation_id, product_id, qty, from_location_id, to_location_id,
		state, kind, ref, lot_id, unit_cost_minor, currency, done_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5::numeric,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)`,
		m.ID, tenantID, m.OperationID, m.ProductID, m.Qty, m.FromLocationID, m.ToLocationID, m.State, m.Kind, m.Ref, m.LotID,
		m.UnitCostMinor, m.Currency, m.DoneAt, m.CreatedAt)
	return mapErr(err)
}

func (store) setMovesState(ctx context.Context, tx pgx.Tx, operationID uuid.UUID, state string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.moves SET state = $2, updated_at = $3,
		done_at = CASE WHEN $2 = 'done' THEN $3 ELSE done_at END WHERE operation_id = $1`, operationID, state, now)
	return err
}

func (store) setMoveCost(ctx context.Context, tx pgx.Tx, moveID uuid.UUID, cost int64) error {
	_, err := tx.Exec(ctx, `UPDATE stock.moves SET unit_cost_minor = $2 WHERE id = $1`, moveID, cost)
	return err
}

// ---------------------------------------------------------------------------
// reservations
// ---------------------------------------------------------------------------

const reservationCols = `id, ref, state, expires_at, release_reason, committed_operation_id, returned_operation_id,
	created_at, updated_at, committed_at, released_at, allow_negative`

func scanReservation(row pgx.Row) (Reservation, error) {
	var r Reservation
	err := row.Scan(&r.ID, &r.Ref, &r.State, &r.ExpiresAt, &r.ReleaseReason, &r.CommittedOperationID, &r.ReturnedOperationID,
		&r.CreatedAt, &r.UpdatedAt, &r.CommittedAt, &r.ReleasedAt, &r.AllowNegative)
	return r, err
}

// reservationByRef loads a reservation with its lines (found=false when none). forUpdate locks the header.
func (st store) reservationByRef(ctx context.Context, tx pgx.Tx, ref string, forUpdate bool) (Reservation, bool, error) {
	q := `SELECT ` + reservationCols + ` FROM stock.reservations WHERE ref = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	r, err := scanReservation(tx.QueryRow(ctx, q, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.Lines, err = st.reservationLines(ctx, tx, r.ID)
	return r, true, err
}

func (st store) reservationByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Reservation, error) {
	q := `SELECT ` + reservationCols + ` FROM stock.reservations WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	r, err := scanReservation(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, contracts.ErrReservationNotFound.WithMessage("reservation %s not found", id)
	}
	if err != nil {
		return r, err
	}
	r.Lines, err = st.reservationLines(ctx, tx, r.ID)
	return r, err
}

func (store) reservationLines(ctx context.Context, tx pgx.Tx, reservationID uuid.UUID) ([]ReservationLine, error) {
	rows, err := tx.Query(ctx, `SELECT product_id, warehouse_id, location_id, lot_id, quant_id, qty, line_no
		FROM stock.reservation_lines WHERE reservation_id = $1 ORDER BY line_no, id`, reservationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReservationLine{}
	for rows.Next() {
		var l ReservationLine
		if err := rows.Scan(&l.ProductID, &l.WarehouseID, &l.LocationID, &l.LotID, &l.QuantID, &l.Qty, &l.LineNo); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// insertReservation inserts the header; inserted=false when the ref already exists (concurrent reserve).
func (store) insertReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Reservation) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO stock.reservations (id, tenant_id, ref, state, expires_at, created_at, updated_at, allow_negative)
		VALUES ($1, $2, $3, 'active', $4, $5, $5, $6) ON CONFLICT (tenant_id, ref) DO NOTHING`,
		r.ID, tenantID, r.Ref, r.ExpiresAt, r.CreatedAt, r.AllowNegative)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// reviveReservation turns a released/expired reservation back into an active one (same ref, new lines).
func (store) reviveReservation(ctx context.Context, tx pgx.Tx, id uuid.UUID, expiresAt *time.Time, allowNegative bool, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM stock.reservation_lines WHERE reservation_id = $1`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE stock.reservations SET state = 'active', expires_at = $2, release_reason = '',
		released_at = NULL, updated_at = $3, allow_negative = $4 WHERE id = $1`, id, expiresAt, now, allowNegative)
	return err
}

func (store) insertReservationLines(ctx context.Context, tx pgx.Tx, tenantID, reservationID uuid.UUID, lines []ReservationLine) error {
	if len(lines) == 0 {
		return nil
	}
	n := len(lines)
	ids, prods, whs := make([]uuid.UUID, n), make([]uuid.UUID, n), make([]uuid.UUID, n)
	locs, lots, quants := make([]*uuid.UUID, n), make([]*uuid.UUID, n), make([]*uuid.UUID, n)
	qtys, nos := make([]string, n), make([]int32, n)
	for i, l := range lines {
		ids[i], prods[i], whs[i] = newID(), l.ProductID, l.WarehouseID
		locs[i], lots[i], quants[i] = l.LocationID, l.LotID, l.QuantID
		qtys[i], nos[i] = l.Qty.String(), int32(l.LineNo)
	}
	_, err := tx.Exec(ctx, `INSERT INTO stock.reservation_lines (id, tenant_id, reservation_id, line_no, product_id, warehouse_id,
			location_id, lot_id, quant_id, qty)
		SELECT u.id, $1, $2, u.no, u.p, u.w, u.loc, u.lot, u.q, u.qty
		FROM unnest($3::uuid[], $4::int[], $5::uuid[], $6::uuid[], $7::uuid[], $8::uuid[], $9::uuid[], $10::numeric[])
			AS u(id, no, p, w, loc, lot, q, qty)`,
		tenantID, reservationID, ids, nos, prods, whs, locs, lots, quants, qtys)
	return mapErr(err)
}

func (store) setReservationState(ctx context.Context, tx pgx.Tx, id uuid.UUID, state, reason string, opID *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.reservations SET state = $2, release_reason = $3, updated_at = $5,
		committed_operation_id = CASE WHEN $2 = 'committed' THEN $4 ELSE committed_operation_id END,
		committed_at = CASE WHEN $2 = 'committed' THEN $5 ELSE committed_at END,
		released_at = CASE WHEN $2 IN ('released', 'expired') THEN $5 ELSE released_at END
		WHERE id = $1`, id, state, reason, opID, now)
	return err
}

func (store) setReservationReturned(ctx context.Context, tx pgx.Tx, id, opID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.reservations SET returned_operation_id = $2, updated_at = $3 WHERE id = $1`, id, opID, now)
	return err
}

// ReservationFilter narrows GET /reservations.
type ReservationFilter struct {
	State string
	Ref   string // prefix match ("live:" lists live-stream locks)
}

func (store) listReservations(ctx context.Context, tx pgx.Tx, f ReservationFilter, after *opCursor, limit int) ([]Reservation, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.State != "" {
		where = append(where, "state = "+arg(f.State))
	}
	if f.Ref != "" {
		where = append(where, "ref LIKE "+arg(escapeLike(f.Ref)+"%"))
	}
	if after != nil {
		where = append(where, "(created_at, id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+reservationCols+` FROM stock.reservations WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Reservation{}
	for rows.Next() {
		r, err := scanReservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// linesFor loads lines of many reservations at once (list endpoint).
func (store) linesFor(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]ReservationLine, error) {
	rows, err := tx.Query(ctx, `SELECT reservation_id, product_id, warehouse_id, location_id, lot_id, quant_id, qty, line_no
		FROM stock.reservation_lines WHERE reservation_id = ANY($1) ORDER BY line_no, id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]ReservationLine{}
	for rows.Next() {
		var rid uuid.UUID
		var l ReservationLine
		if err := rows.Scan(&rid, &l.ProductID, &l.WarehouseID, &l.LocationID, &l.LotID, &l.QuantID, &l.Qty, &l.LineNo); err != nil {
			return nil, err
		}
		out[rid] = append(out[rid], l)
	}
	return out, rows.Err()
}

// dueReservationRefs lists active reservations whose TTL elapsed (oldest first).
func (store) dueReservationRefs(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT ref FROM stock.reservations WHERE state = 'active' AND expires_at <= $1
		ORDER BY expires_at, id LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}
