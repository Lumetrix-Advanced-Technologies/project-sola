package stock

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// hasStockOrReservations reports whether a product has non-zero quants or active reservation lines.
func (store) hasStockOrReservations(ctx context.Context, tx pgx.Tx, productID uuid.UUID) (bool, error) {
	var has bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock.quants WHERE product_id = $1 AND (qty <> 0 OR reserved_qty <> 0))
		OR EXISTS (SELECT 1 FROM stock.reservation_lines rl JOIN stock.reservations r ON r.tenant_id = rl.tenant_id AND r.id = rl.reservation_id
			WHERE rl.product_id = $1 AND r.state = 'active')`, productID).Scan(&has)
	return has, err
}

// warehouseHasStock reports whether any internal location of the warehouse holds stock or reservations.
func (store) warehouseHasStock(ctx context.Context, tx pgx.Tx, warehouseID uuid.UUID) (bool, error) {
	var has bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock.quants q JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id
		WHERE l.warehouse_id = $1 AND (q.qty <> 0 OR q.reserved_qty <> 0))`, warehouseID).Scan(&has)
	return has, err
}

// availableSum is sum(qty - reserved_qty) over internal locations (optionally of one warehouse).
func (store) availableSum(ctx context.Context, tx pgx.Tx, productIDs []uuid.UUID, warehouseID *uuid.UUID) (qty.Qty, error) {
	var q qty.Qty
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(q.qty - q.reserved_qty), 0) FROM stock.quants q
		JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id AND l.kind = 'internal'
		WHERE q.product_id = ANY($1) AND ($2::uuid IS NULL OR l.warehouse_id = $2)`, productIDs, warehouseID).Scan(&q)
	return q, err
}

// variantIDs returns the ids of a template's live variants.
func (store) variantIDs(ctx context.Context, tx pgx.Tx, parentID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM stock.products WHERE parent_id = $1 AND archived_at IS NULL ORDER BY sku`, parentID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// lockAllQuants locks every quant of the tenant (ascending id): recompute must not race with moves.
func (store) lockAllQuants(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM stock.quants ORDER BY id FOR UPDATE`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return len(ids), err
}

// QuantDrift is one quant whose stored qty/reserved_qty differs from what the moves and active
// reservations imply.
type QuantDrift struct {
	QuantID          *uuid.UUID `json:"quant_id"`
	ProductID        uuid.UUID  `json:"product_id"`
	SKU              string     `json:"sku"`
	LocationID       uuid.UUID  `json:"location_id"`
	LocationCode     string     `json:"location_code"`
	LotID            *uuid.UUID `json:"lot_id"`
	StoredQty        qty.Qty    `json:"stored_qty"`
	ExpectedQty      qty.Qty    `json:"expected_qty"`
	StoredReserved   qty.Qty    `json:"stored_reserved"`
	ExpectedReserved qty.Qty    `json:"expected_reserved"`
}

// quantDrift compares quants with the replay of done moves (stock-holding locations) and active reservations.
func (store) quantDrift(ctx context.Context, tx pgx.Tx) ([]QuantDrift, error) {
	rows, err := tx.Query(ctx, `WITH mv AS (
			SELECT product_id, to_location_id AS location_id, lot_id, qty FROM stock.moves WHERE state = 'done'
			UNION ALL
			SELECT product_id, from_location_id, lot_id, -qty FROM stock.moves WHERE state = 'done'
		), expected AS (
			SELECT mv.product_id, mv.location_id, coalesce(mv.lot_id, '00000000-0000-0000-0000-000000000000'::uuid) AS lot_key,
				mv.lot_id, sum(mv.qty) AS qty
			FROM mv JOIN stock.locations l ON l.id = mv.location_id AND l.kind IN ('internal', 'transit')
			GROUP BY mv.product_id, mv.location_id, mv.lot_id
		), held AS (
			SELECT rl.quant_id, sum(rl.qty) AS reserved
			FROM stock.reservation_lines rl JOIN stock.reservations r ON r.tenant_id = rl.tenant_id AND r.id = rl.reservation_id
			WHERE r.state = 'active' AND rl.quant_id IS NOT NULL GROUP BY rl.quant_id
		), cur AS (
			SELECT q.*, coalesce(q.lot_id, '00000000-0000-0000-0000-000000000000'::uuid) AS lot_key FROM stock.quants q
		)
		SELECT cur.id, coalesce(cur.product_id, e.product_id), coalesce(cur.location_id, e.location_id),
			coalesce(cur.lot_id, e.lot_id), coalesce(cur.qty, 0), coalesce(e.qty, 0),
			coalesce(cur.reserved_qty, 0), coalesce(h.reserved, 0)
		FROM cur
		FULL JOIN expected e ON e.product_id = cur.product_id AND e.location_id = cur.location_id AND e.lot_key = cur.lot_key
		LEFT JOIN held h ON h.quant_id = cur.id
		WHERE coalesce(cur.qty, 0) <> coalesce(e.qty, 0) OR coalesce(cur.reserved_qty, 0) <> coalesce(h.reserved, 0)
		ORDER BY 2, 3
		LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []QuantDrift{}
	for rows.Next() {
		var d QuantDrift
		if err := rows.Scan(&d.QuantID, &d.ProductID, &d.LocationID, &d.LotID, &d.StoredQty, &d.ExpectedQty,
			&d.StoredReserved, &d.ExpectedReserved); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// decorate with sku / location code
	for i := range out {
		_ = tx.QueryRow(ctx, `SELECT p.sku, l.code FROM stock.products p, stock.locations l WHERE p.id = $1 AND l.id = $2`,
			out[i].ProductID, out[i].LocationID).Scan(&out[i].SKU, &out[i].LocationCode)
	}
	return out, nil
}

// setQuant overwrites a quant's qty and reserved_qty (recompute only).
func (store) setQuant(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, d QuantDrift, now time.Time) error {
	if d.QuantID == nil {
		_, err := tx.Exec(ctx, `INSERT INTO stock.quants (id, tenant_id, product_id, location_id, lot_id, qty, reserved_qty, allow_negative, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $6::numeric < 0, $8)`,
			newID(), tenantID, d.ProductID, d.LocationID, d.LotID, d.ExpectedQty, d.ExpectedReserved, now)
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE stock.quants SET qty = $2::numeric, reserved_qty = $3::numeric,
		allow_negative = $2::numeric < 0, updated_at = $4 WHERE id = $1`, *d.QuantID, d.ExpectedQty, d.ExpectedReserved, now)
	return err
}

// seasonalTemplates returns live, seasonal, top-level products (season alerts).
func (st store) seasonalTemplates(ctx context.Context, tx pgx.Tx) ([]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productCols+productFrom+`
		WHERE p.is_seasonal AND p.archived_at IS NULL AND p.parent_id IS NULL ORDER BY p.sku`)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

// embedCandidates returns live top-level products (reindex), at most limit, after id.
func (st store) embedCandidates(ctx context.Context, tx pgx.Tx, after uuid.UUID, limit int) ([]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productCols+productFrom+`
		WHERE p.archived_at IS NULL AND p.parent_id IS NULL AND p.id > $1 ORDER BY p.id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

// countEmbeddings returns (products eligible, products with an embedding of model).
func (store) countEmbeddings(ctx context.Context, tx pgx.Tx, model string) (int, int, error) {
	var total, have int
	err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM stock.products WHERE archived_at IS NULL AND parent_id IS NULL),
		(SELECT count(*) FROM stock.product_embeddings WHERE embedding_model = $1)`, model).Scan(&total, &have)
	return total, have, err
}

// searchHit is one scored search row.
type searchHit struct {
	ID       uuid.UUID
	Trigram  float64
	Vector   float64
	HasVec   bool
	Exact    bool
	Combined float64
}

// searchProducts runs the hybrid query: trigram similarity over name / name_bn / sku / codes (plus substring and
// exact code/SKU matches) and, when vec != nil, pgvector cosine similarity over embeddings of the same model.
// Variants only match by exact code/SKU/barcode; everything else returns top-level products.
// vec is passed as a nullable parameter (never ”::vector, which would fail at plan time).
func (store) searchProducts(ctx context.Context, tx pgx.Tx, q string, vec *string, model string, w, minTrgm, minVec float64, limit int) ([]searchHit, error) {
	rows, err := tx.Query(ctx, `WITH input AS (
			SELECT $1::text AS q, translate(upper(regexp_replace($1::text, '[\s#]', '', 'g')), '০১২৩৪৫৬৭৮৯', '0123456789') AS code
		), trg AS (
			SELECT p.id,
				greatest(similarity(p.name, i.q), word_similarity(i.q, p.name), similarity(p.name_bn, i.q),
					word_similarity(i.q, p.name_bn), similarity(p.sku, upper(i.q)),
					CASE WHEN p.name ILIKE '%' || $8 || '%' OR p.name_bn ILIKE '%' || $8 || '%' THEN 0.6 ELSE 0 END,
					CASE WHEN p.sku LIKE upper($8) || '%' THEN 0.7 ELSE 0 END) AS score,
				coalesce(i.code = ANY(p.codes) OR p.sku = i.code OR p.barcode = i.q, false) AS exact
			FROM stock.products p, input i
			WHERE p.archived_at IS NULL AND (p.parent_id IS NULL OR i.code = ANY(p.codes) OR p.sku = i.code OR p.barcode = i.q)
		), vec AS (
			SELECT e.product_id AS id, 1 - (e.embedding <=> $2::vector) AS score
			FROM stock.product_embeddings e JOIN stock.products p ON p.tenant_id = e.tenant_id AND p.id = e.product_id
			WHERE $2::vector IS NOT NULL AND e.embedding_model = $3 AND p.archived_at IS NULL
			ORDER BY e.embedding <=> $2::vector LIMIT 50
		)
		SELECT t.id, t.score::float8, coalesce(v.score, 0)::float8, v.id IS NOT NULL, t.exact,
			CASE WHEN t.exact THEN 2.0
			     WHEN $2::vector IS NULL THEN t.score
			     ELSE (1 - $4::float8) * t.score + $4::float8 * greatest(coalesce(v.score, 0), 0) END::float8 AS combined
		FROM trg t LEFT JOIN vec v ON v.id = t.id
		WHERE t.exact OR t.score >= $5::float8 OR (v.id IS NOT NULL AND v.score >= $6::float8)
		ORDER BY combined DESC, t.score DESC, t.id
		LIMIT $7`, q, vec, model, w, minTrgm, minVec, limit, escapeLike(q))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []searchHit
	for rows.Next() {
		var h searchHit
		if err := rows.Scan(&h.ID, &h.Trigram, &h.Vector, &h.HasVec, &h.Exact, &h.Combined); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// claimTick records the tenant's next tick at slot when no live chain exists (no row, or tick_next_at older
// than staleBefore). started=true means the caller must enqueue the tick job.
func (store) claimTick(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, slot, staleBefore time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO stock.tenant_state (tenant_id, tick_next_at) VALUES ($1, $2)
		ON CONFLICT (tenant_id) DO UPDATE SET tick_next_at = EXCLUDED.tick_next_at
		WHERE stock.tenant_state.tick_next_at IS NULL OR stock.tenant_state.tick_next_at < $3`, tenantID, slot, staleBefore)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// lockTickState locks the tenant's tick bookkeeping row (creating it) and returns the chain's next scheduled run.
func (store) lockTickState(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (*time.Time, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO stock.tenant_state (tenant_id) VALUES ($1) ON CONFLICT (tenant_id) DO NOTHING`,
		tenantID); err != nil {
		return nil, err
	}
	var next *time.Time
	err := tx.QueryRow(ctx, `SELECT tick_next_at FROM stock.tenant_state WHERE tenant_id = $1 FOR UPDATE`, tenantID).Scan(&next)
	return next, err
}

// setTick records a tick run and the next slot of the chain.
func (store) setTick(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, next, ranAt time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.tenant_state (tenant_id, tick_next_at, last_tick_at) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id) DO UPDATE SET tick_next_at = EXCLUDED.tick_next_at, last_tick_at = EXCLUDED.last_tick_at`,
		tenantID, next, ranAt)
	return err
}

// tenantState is the tick bookkeeping of a tenant (health / ops).
func (store) tenantState(ctx context.Context, tx pgx.Tx) (next, last *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT tick_next_at, last_tick_at FROM stock.tenant_state`).Scan(&next, &last)
	if err == pgx.ErrNoRows {
		return nil, nil, nil
	}
	return next, last, err
}

// sellableLeaves lists active products that can be ordered directly (standalone products and variants, never a
// template that has variants), ordered by SKU. Used by Catalog.SearchProducts with an empty query (browse).
func (store) sellableLeaves(ctx context.Context, tx pgx.Tx, limit int) ([]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productCols+productFrom+`
		WHERE p.archived_at IS NULL AND p.type <> 'service'
		  AND NOT EXISTS (SELECT 1 FROM stock.products v WHERE v.tenant_id = p.tenant_id AND v.parent_id = p.id AND v.archived_at IS NULL)
		ORDER BY p.sku LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

// lotOnHand is the quantity of a lot/serial held in stock-holding (internal, transit) locations.
func (store) lotOnHand(ctx context.Context, tx pgx.Tx, lotID uuid.UUID) (qty.Qty, error) {
	var q qty.Qty
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(q.qty), 0) FROM stock.quants q
		JOIN stock.locations loc ON loc.tenant_id = q.tenant_id AND loc.id = q.location_id
		WHERE q.lot_id = $1 AND loc.kind IN ('internal', 'transit')`, lotID).Scan(&q)
	return q, err
}
