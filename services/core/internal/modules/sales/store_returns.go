package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- returns -----------------------------------------------------------------------------

const returnCols = `r.id, r.number, r.order_id, o.number, o.branch_id, r.state, r.origin, r.reason, r.restock, r.currency, r.refund_minor,
	r.notes, r.rejection_reason, r.requested_at, r.received_at, r.refunded_at, r.rejected_at, r.created_at, r.updated_at, r.version`

func scanReturn(row pgx.Row) (Return, error) {
	var r Return
	err := row.Scan(&r.ID, &r.Number, &r.OrderID, &r.OrderNumber, &r.BranchID, &r.State, &r.Origin, &r.Reason, &r.Restock, &r.Currency,
		&r.RefundMinor, &r.Notes, &r.RejectionReason, &r.RequestedAt, &r.ReceivedAt, &r.RefundedAt, &r.RejectedAt,
		&r.CreatedAt, &r.UpdatedAt, &r.Version)
	r.Currency = strings.TrimSpace(r.Currency)
	return r, err
}

func (store) insertReturn(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r *Return) error {
	_, err := tx.Exec(ctx, `INSERT INTO sales.returns (id, tenant_id, number, order_id, state, origin, reason, restock, currency,
		refund_minor, notes, rejection_reason, requested_at, received_at, refunded_at, rejected_at, created_at, updated_at, version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$17,1)`,
		r.ID, tenantID, r.Number, r.OrderID, r.State, r.Origin, r.Reason, r.Restock, r.Currency, r.RefundMinor, r.Notes,
		r.RejectionReason, r.RequestedAt, r.ReceivedAt, r.RefundedAt, r.RejectedAt, r.CreatedAt)
	if err != nil {
		return err
	}
	r.Version = 1
	batch := &pgx.Batch{}
	for _, l := range r.Lines {
		batch.Queue(`INSERT INTO sales.return_lines (id, tenant_id, return_id, order_line_id, product_id, sku, name, qty, currency, refund_minor)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::numeric,$9,$10)`,
			l.ID, tenantID, r.ID, l.OrderLineID, l.ProductID, l.SKU, l.Name, l.Qty.String(), r.Currency, l.RefundMinor)
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, batch).Close()
}

func (store) updateReturn(ctx context.Context, tx pgx.Tx, r *Return) error {
	tag, err := tx.Exec(ctx, `UPDATE sales.returns SET state=$3, reason=$4, restock=$5, refund_minor=$6, notes=$7,
		rejection_reason=$8, received_at=$9, refunded_at=$10, rejected_at=$11, updated_at=$12, version = version + 1
		WHERE id=$1 AND version=$2`, r.ID, r.Version, r.State, r.Reason, r.Restock, r.RefundMinor, r.Notes,
		r.RejectionReason, r.ReceivedAt, r.RefundedAt, r.RejectedAt, r.UpdatedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("version_conflict", "the return was changed by someone else; reload and retry")
	}
	r.Version++
	return nil
}

func (s store) getReturn(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Return, error) {
	q := `SELECT ` + returnCols + ` FROM sales.returns r JOIN sales.orders o ON o.id = r.order_id WHERE r.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF r`
	}
	r, err := scanReturn(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Return{}, apperr.NotFound("return", id)
	}
	if err != nil {
		return Return{}, err
	}
	// B2: a return belongs to its order's branch; a branch-scoped member or key reading another branch's return is
	// refused like getOrder refuses the order (a return names its number, refund and lines)
	if err := httpx.BranchScopeFrom(ctx).Check(r.BranchID); err != nil {
		return Return{}, err
	}
	lines, err := s.returnLinesOf(ctx, tx, []uuid.UUID{r.ID})
	if err != nil {
		return Return{}, err
	}
	r.Lines = lines[r.ID]
	r.finalize()
	return r, nil
}

func (store) returnLinesOf(ctx context.Context, tx pgx.Tx, returnIDs []uuid.UUID) (map[uuid.UUID][]ReturnLine, error) {
	out := map[uuid.UUID][]ReturnLine{}
	if len(returnIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT return_id, id, order_line_id, product_id, sku, name, qty::text, refund_minor
		FROM sales.return_lines WHERE return_id = ANY($1) ORDER BY return_id, id`, returnIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rid uuid.UUID
		var l ReturnLine
		var q string
		if err := rows.Scan(&rid, &l.ID, &l.OrderLineID, &l.ProductID, &l.SKU, &l.Name, &q, &l.RefundMinor); err != nil {
			return nil, err
		}
		if l.Qty, err = qty.Parse(q); err != nil {
			return nil, err
		}
		out[rid] = append(out[rid], l)
	}
	return out, rows.Err()
}

type returnFilter struct {
	State     string
	OrderID   *uuid.UUID
	BranchIDs []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
	After     *orderCursor
	Limit     int
}

func (s store) listReturns(ctx context.Context, tx pgx.Tx, f returnFilter) ([]Return, error) {
	var where []string
	var args []any
	if f.State != "" {
		args = append(args, f.State)
		where = append(where, fmt.Sprintf("r.state = $%d", len(args)))
	}
	if f.OrderID != nil {
		args = append(args, *f.OrderID)
		where = append(where, fmt.Sprintf("r.order_id = $%d", len(args)))
	}
	if f.BranchIDs != nil { // B2: only the caller's branches
		args = append(args, f.BranchIDs)
		where = append(where, fmt.Sprintf("o.branch_id = ANY($%d)", len(args)))
	}
	if f.After != nil {
		args = append(args, f.After.At, f.After.ID)
		where = append(where, fmt.Sprintf("(r.created_at, r.id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT ` + returnCols + ` FROM sales.returns r JOIN sales.orders o ON o.id = r.order_id`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY r.created_at DESC, r.id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var out []Return
	for rows.Next() {
		r, err := scanReturn(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	idsList := make([]uuid.UUID, len(out))
	for i, r := range out {
		idsList[i] = r.ID
	}
	lines, err := s.returnLinesOf(ctx, tx, idsList)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Lines = lines[out[i].ID]
		out[i].finalize()
	}
	return out, nil
}

// refundedByOthers sums refund_minor of the order's non-rejected returns other
// than except (uuid.Nil = all): what is already promised or paid back.
func (store) refundedByOthers(ctx context.Context, tx pgx.Tx, orderID, except uuid.UUID) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(refund_minor), 0)::bigint FROM sales.returns
		WHERE order_id = $1 AND state <> 'rejected' AND id <> $2`, orderID, except).Scan(&n)
	return n, err
}

// returnedQty sums the quantity already returned (non-rejected returns) per order line.
func (store) returnedQty(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (map[uuid.UUID]qty.Qty, error) {
	rows, err := tx.Query(ctx, `SELECT rl.order_line_id, sum(rl.qty)::text FROM sales.return_lines rl
		JOIN sales.returns r ON r.id = rl.return_id
		WHERE r.order_id = $1 AND r.state <> 'rejected' GROUP BY rl.order_line_id`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]qty.Qty{}
	for rows.Next() {
		var id uuid.UUID
		var s string
		if err := rows.Scan(&id, &s); err != nil {
			return nil, err
		}
		q, err := qty.Parse(s)
		if err != nil {
			return nil, err
		}
		out[id] = q
	}
	return out, rows.Err()
}
