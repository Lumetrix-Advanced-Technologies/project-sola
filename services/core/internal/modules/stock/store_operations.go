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
)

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
	return db.AllOrEmpty(ctx, tx, func(row pgx.Row) (l ReservationLine, err error) {
		err = row.Scan(&l.ProductID, &l.WarehouseID, &l.LocationID, &l.LotID, &l.QuantID, &l.Qty, &l.LineNo)
		return l, err
	}, `SELECT product_id, warehouse_id, location_id, lot_id, quant_id, qty, line_no
		FROM stock.reservation_lines WHERE reservation_id = $1 ORDER BY line_no, id`, reservationID)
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
	return db.All(ctx, tx, db.Column[string], `SELECT ref FROM stock.reservations WHERE state = 'active' AND expires_at <= $1
		ORDER BY expires_at, id LIMIT $2`, now, limit)
}
