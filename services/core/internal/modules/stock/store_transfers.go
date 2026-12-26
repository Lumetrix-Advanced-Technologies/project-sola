package stock

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- store ----------------------------------------------------------------------------------------------------------

const transferCols = `id, number, state, source_branch_id, source_warehouse_id, destination_branch_id, destination_warehouse_id,
	note, cancel_reason, requested_by, dispatched_by, received_by, dispatch_operation_id, receive_operation_id,
	write_off_operation_id, adjustment_operation_id, return_operation_id, version, created_at, updated_at, dispatched_at,
	received_at, cancelled_at`

func scanTransfer(row pgx.Row) (Transfer, error) {
	var t Transfer
	err := row.Scan(&t.ID, &t.Number, &t.State, &t.SourceBranchID, &t.SourceWarehouseID, &t.DestinationBranchID,
		&t.DestinationWarehouseID, &t.Note, &t.CancelReason, &t.RequestedBy, &t.DispatchedBy, &t.ReceivedBy,
		&t.DispatchOperationID, &t.ReceiveOperationID, &t.WriteOffOperationID, &t.AdjustmentOperationID, &t.ReturnOperationID,
		&t.Version, &t.CreatedAt, &t.UpdatedAt, &t.DispatchedAt, &t.ReceivedAt, &t.CancelledAt)
	return t, err
}

func (st store) getTransfer(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Transfer, error) {
	q := `SELECT ` + transferCols + ` FROM stock.transfers WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	t, err := scanTransfer(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.NotFound("transfer", id)
	}
	if err != nil {
		return t, err
	}
	lines, err := st.transferLines(ctx, tx, []uuid.UUID{id})
	t.Lines = nonNil(lines[id])
	return t, err
}

// transferLines returns the lines of transfers, by transfer, in line order.
func (store) transferLines(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]TransferLine, error) {
	out := map[uuid.UUID][]TransferLine{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT l.transfer_id, l.id, l.line_no, l.product_id, p.sku, p.name, p.barcode, p.uom, l.requested_qty,
		l.dispatched_qty, l.received_qty
		FROM stock.transfer_lines l JOIN stock.products p ON p.tenant_id = l.tenant_id AND p.id = l.product_id
		WHERE l.transfer_id = ANY($1) ORDER BY l.transfer_id, l.line_no`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tid uuid.UUID
		var l TransferLine
		if err := rows.Scan(&tid, &l.ID, &l.LineNo, &l.ProductID, &l.SKU, &l.Name, &l.Barcode, &l.UOM, &l.RequestedQty,
			&l.DispatchedQty, &l.ReceivedQty); err != nil {
			return nil, err
		}
		if l.ReceivedQty != nil && l.DispatchedQty != nil {
			d := l.ReceivedQty.Sub(*l.DispatchedQty)
			l.DiscrepancyQty = &d
		}
		out[tid] = append(out[tid], l)
	}
	return out, rows.Err()
}

func (st store) listTransfers(ctx context.Context, tx pgx.Tx, f TransferFilter, after *opCursor, limit int) ([]Transfer, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.State != "" {
		where = append(where, "state = "+arg(f.State))
	}
	if f.BranchIDs != nil {
		a := arg(f.BranchIDs)
		where = append(where, "(source_branch_id = ANY("+a+") OR destination_branch_id = ANY("+a+"))")
	}
	if after != nil {
		where = append(where, "(created_at, id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+transferCols+` FROM stock.transfers WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	out := []Transfer{}
	var ids []uuid.UUID
	for rows.Next() {
		t, err := scanTransfer(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
		ids = append(ids, t.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lines, err := st.transferLines(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Lines = nonNil(lines[out[i].ID])
	}
	return out, nil
}

func (store) insertTransfer(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, t Transfer) error {
	if _, err := tx.Exec(ctx, `INSERT INTO stock.transfers (id, tenant_id, number, state, source_branch_id, source_warehouse_id,
		destination_branch_id, destination_warehouse_id, note, requested_by, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,$11,$11)`,
		t.ID, tenantID, t.Number, t.State, t.SourceBranchID, t.SourceWarehouseID, t.DestinationBranchID, t.DestinationWarehouseID,
		t.Note, t.RequestedBy, t.CreatedAt); err != nil {
		return mapErr(err)
	}
	for _, l := range t.Lines {
		if _, err := tx.Exec(ctx, `INSERT INTO stock.transfer_lines (id, tenant_id, transfer_id, line_no, product_id, requested_qty)
			VALUES ($1,$2,$3,$4,$5,$6::numeric)`, l.ID, tenantID, t.ID, l.LineNo, l.ProductID, l.RequestedQty); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// updateTransfer writes the header and the lines' dispatched / received quantities.
func (store) updateTransfer(ctx context.Context, tx pgx.Tx, t Transfer) error {
	if _, err := tx.Exec(ctx, `UPDATE stock.transfers SET state = $2, cancel_reason = $3, dispatched_by = $4, received_by = $5,
		dispatch_operation_id = $6, receive_operation_id = $7, write_off_operation_id = $8, adjustment_operation_id = $9,
		return_operation_id = $10, dispatched_at = $11, received_at = $12, cancelled_at = $13, updated_at = $14, version = version + 1
		WHERE id = $1`, t.ID, t.State, t.CancelReason, t.DispatchedBy, t.ReceivedBy, t.DispatchOperationID, t.ReceiveOperationID,
		t.WriteOffOperationID, t.AdjustmentOperationID, t.ReturnOperationID, t.DispatchedAt, t.ReceivedAt, t.CancelledAt, t.UpdatedAt); err != nil {
		return mapErr(err)
	}
	for _, l := range t.Lines {
		if _, err := tx.Exec(ctx, `UPDATE stock.transfer_lines SET dispatched_qty = $2::numeric, received_qty = $3::numeric WHERE id = $1`,
			l.ID, l.DispatchedQty, l.ReceivedQty); err != nil {
			return mapErr(err)
		}
	}
	return nil
}
