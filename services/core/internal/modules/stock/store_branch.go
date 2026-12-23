package stock

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ---------------------------------------------------------------------------
// branches
// ---------------------------------------------------------------------------

const branchCols = `id, code, name, address, trade_licence, bin, phone, opening_hours, timezone, is_default, default_warehouse_id,
	created_at, updated_at, archived_at`

func scanBranch(row pgx.Row) (Branch, error) {
	var b Branch
	err := row.Scan(&b.ID, &b.Code, &b.Name, &b.Address, &b.TradeLicence, &b.BIN, &b.Phone, &b.OpeningHours, &b.Timezone,
		&b.IsDefault, &b.DefaultWarehouseID, &b.CreatedAt, &b.UpdatedAt, &b.ArchivedAt)
	if b.OpeningHours == nil {
		b.OpeningHours = map[string]string{}
	}
	return b, err
}

func (store) listBranches(ctx context.Context, tx pgx.Tx, includeArchived bool) ([]Branch, error) {
	q := `SELECT ` + branchCols + ` FROM stock.branches`
	if !includeArchived {
		q += ` WHERE archived_at IS NULL`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY is_default DESC, code, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Branch{}
	for rows.Next() {
		b, err := scanBranch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (store) getBranch(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Branch, error) {
	b, err := scanBranch(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM stock.branches WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, apperr.NotFound("branch", id)
	}
	return b, err
}

// defaultBranch returns the tenant's default branch; found is false when the tenant has none yet.
func (store) defaultBranch(ctx context.Context, tx pgx.Tx) (Branch, bool, error) {
	b, err := scanBranch(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM stock.branches WHERE is_default`))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, false, nil
	}
	return b, err == nil, err
}

func (store) branchByCode(ctx context.Context, tx pgx.Tx, code string) (Branch, error) {
	b, err := scanBranch(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM stock.branches WHERE code = $1`, strings.ToUpper(strings.TrimSpace(code))))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, apperr.NotFound("branch", code)
	}
	return b, err
}

func (store) insertBranch(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, b Branch) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.branches (id, tenant_id, code, name, address, trade_licence, bin, phone, opening_hours, timezone,
		is_default, default_warehouse_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`,
		b.ID, tenantID, b.Code, b.Name, jsonParam(b.Address), b.TradeLicence, b.BIN, b.Phone, jsonParam(b.OpeningHours), b.Timezone,
		b.IsDefault, b.DefaultWarehouseID, b.CreatedAt)
	return mapErr(err)
}

func (store) updateBranch(ctx context.Context, tx pgx.Tx, b Branch) error {
	if b.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE stock.branches SET is_default = false, updated_at = $2 WHERE is_default AND id <> $1`,
			b.ID, b.UpdatedAt); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE stock.branches SET name = $2, address = $3, trade_licence = $4, bin = $5, phone = $6, opening_hours = $7,
		timezone = $8, is_default = $9, default_warehouse_id = $10, updated_at = $11, archived_at = $12 WHERE id = $1`,
		b.ID, b.Name, jsonParam(b.Address), b.TradeLicence, b.BIN, b.Phone, jsonParam(b.OpeningHours), b.Timezone, b.IsDefault,
		b.DefaultWarehouseID, b.UpdatedAt, b.ArchivedAt)
	return mapErr(err)
}

// branchHasStock reports whether any warehouse of the branch holds stock or reservations.
func (store) branchHasStock(ctx context.Context, tx pgx.Tx, branchID uuid.UUID) (bool, error) {
	var has bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock.quants q
		JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id
		JOIN stock.warehouses w ON w.tenant_id = l.tenant_id AND w.id = l.warehouse_id
		WHERE w.branch_id = $1 AND (q.qty <> 0 OR q.reserved_qty <> 0))`, branchID).Scan(&has)
	return has, err
}

// setWarehouseBranch moves a warehouse to another branch.
func (store) setWarehouseBranch(ctx context.Context, tx pgx.Tx, warehouseID, branchID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.warehouses SET branch_id = $2, updated_at = $3 WHERE id = $1`, warehouseID, branchID, now)
	return mapErr(err)
}
