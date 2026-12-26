package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// All runs sql in tx and scans every row with scan: the store read that ends in a loop over rows, `return db.All(ctx,
// tx, scanOrder, `SELECT …`, id)`. Nil when there is no row, as the loop's `var out []T` was (a JSON list of none
// is null where it was null); the first failing scan, or the rows' own error, is the error.
func All[T any](ctx context.Context, tx pgx.Tx, scan func(pgx.Row) (T, error), sql string, args ...any) ([]T, error) {
	return collect(ctx, tx, scan, nil, sql, args...)
}

// AllOrEmpty is All with an empty list, not nil, when there is no row (a JSON list of none is [] where it was []).
func AllOrEmpty[T any](ctx context.Context, tx pgx.Tx, scan func(pgx.Row) (T, error), sql string, args ...any) ([]T, error) {
	return collect(ctx, tx, scan, []T{}, sql, args...)
}

func collect[T any](ctx context.Context, tx pgx.Tx, scan func(pgx.Row) (T, error), out []T, sql string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Column scans a row of one column: `db.All(ctx, tx, db.Column[uuid.UUID], `SELECT id FROM …`)`.
func Column[T any](row pgx.Row) (T, error) {
	var v T
	err := row.Scan(&v)
	return v, err
}
