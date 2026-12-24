package stock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds stock's SQL. Every method takes the caller's tenant transaction (db.InTenantTx /
// InTenantReadTx): RLS scopes every statement to that tenant; inserts carry tenant_id explicitly.
type store struct{}

// mapErr turns constraint violations into stable API error codes.
func mapErr(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch pg.Code {
	case "23505": // unique
		switch pg.ConstraintName {
		case "products_tenant_sku_uq":
			return apperr.Conflict("sku_taken", "a product with this SKU already exists").Wrap(err)
		case "products_tenant_barcode_uq":
			return apperr.Conflict("barcode_taken", "another product already uses this barcode").Wrap(err)
		case "product_codes_pkey":
			return apperr.Conflict("code_taken", "another product already uses this live/chat code").Wrap(err)
		case "categories_tenant_code_uq":
			return apperr.Conflict("category_code_taken", "a category with this code already exists").Wrap(err)
		case "price_events_tenant_code_uq":
			return apperr.Conflict("price_event_code_taken", "a live price event with this code already exists").Wrap(err)
		case "warehouses_tenant_code_uq":
			return apperr.Conflict("warehouse_code_taken", "a warehouse with this code already exists").Wrap(err)
		case "warehouses_one_default_uq":
			return apperr.Conflict("default_warehouse_exists", "another warehouse is already the default").Wrap(err)
		case "branches_tenant_code_uq":
			return apperr.Conflict("branch_code_taken", "a branch with this code already exists").Wrap(err)
		case "branches_one_default_uq":
			return apperr.Conflict("default_branch_exists", "another branch is already the default").Wrap(err)
		case "locations_tenant_code_uq":
			return apperr.Conflict("location_code_taken", "a location with this code already exists").Wrap(err)
		case "lots_product_code_uq":
			return apperr.Conflict("lot_code_taken", "this product already has a lot/serial with this code").Wrap(err)
		case "reorder_rules_product_wh_uq":
			return apperr.Conflict("reorder_rule_exists", "a reorder rule for this product and warehouse already exists").Wrap(err)
		case "reservations_tenant_ref_uq":
			return apperr.Conflict("reservation_ref_taken", "a reservation with this ref already exists").Wrap(err)
		}
	case "23P01": // exclusion
		if pg.ConstraintName == "price_events_no_overlap" {
			return apperr.Conflict("price_event_overlap",
				"another live event for the same scope and priority overlaps this period; change the dates or the priority").Wrap(err)
		}
	case "23514": // check
		if pg.ConstraintName == "quants_qty_ck" {
			return contracts.ErrInsufficientStock.Wrap(err)
		}
	}
	return err
}

// ---------------------------------------------------------------------------
// sequences
// ---------------------------------------------------------------------------

// nextNumber allocates the next value of a per-tenant series (row-locked; gapless per committed tx).
func (store) nextNumber(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, series string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `INSERT INTO stock.sequences (tenant_id, series, next_value) VALUES ($1, $2, 2)
		ON CONFLICT (tenant_id, series) DO UPDATE SET next_value = stock.sequences.next_value + 1
		RETURNING next_value - 1`, tenantID, series).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// categories
// ---------------------------------------------------------------------------

const categoryCols = `id, parent_id, code, name, name_bn, created_at, updated_at, archived_at`

func scanCategory(row pgx.Row) (Category, error) {
	var c Category
	err := row.Scan(&c.ID, &c.ParentID, &c.Code, &c.Name, &c.NameBN, &c.CreatedAt, &c.UpdatedAt, &c.ArchivedAt)
	return c, err
}

func (store) listCategories(ctx context.Context, tx pgx.Tx, includeArchived bool) ([]Category, error) {
	q := `SELECT ` + categoryCols + ` FROM stock.categories`
	if !includeArchived {
		q += ` WHERE archived_at IS NULL`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Category{}
	for rows.Next() {
		c, err := scanCategory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (store) getCategory(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Category, error) {
	c, err := scanCategory(tx.QueryRow(ctx, `SELECT `+categoryCols+` FROM stock.categories WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("category", id)
	}
	return c, err
}

func (store) categoryByCode(ctx context.Context, tx pgx.Tx, code string) (Category, error) {
	c, err := scanCategory(tx.QueryRow(ctx, `SELECT `+categoryCols+` FROM stock.categories WHERE code = $1`, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("category", code)
	}
	return c, err
}

func (store) insertCategory(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Category) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.categories (id, tenant_id, parent_id, code, name, name_bn, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`, c.ID, tenantID, c.ParentID, c.Code, c.Name, c.NameBN, c.CreatedAt)
	return mapErr(err)
}

func (store) updateCategory(ctx context.Context, tx pgx.Tx, c Category) error {
	_, err := tx.Exec(ctx, `UPDATE stock.categories SET parent_id = $2, name = $3, name_bn = $4, updated_at = $5, archived_at = $6
		WHERE id = $1`, c.ID, c.ParentID, c.Name, c.NameBN, c.UpdatedAt, c.ArchivedAt)
	return mapErr(err)
}

// categoryParents returns id → parent for every category (for category paths and cycle checks).
func (store) categoryParents(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]*uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id, parent_id FROM stock.categories`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]*uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		var parent *uuid.UUID
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		out[id] = parent
	}
	return out, rows.Err()
}

// categoryPath is the category followed by its ancestors (cycle-safe).
func categoryPath(parents map[uuid.UUID]*uuid.UUID, id *uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for cur := id; cur != nil && !seen[*cur]; cur = parents[*cur] {
		seen[*cur] = true
		out = append(out, *cur)
	}
	return out
}

// ---------------------------------------------------------------------------
// products
// ---------------------------------------------------------------------------

const productCols = `p.id, p.sku, p.name, p.name_bn, p.description, p.category_id, coalesce(c.name, ''), p.parent_id,
	p.attributes, p.type, p.uom, p.list_price_minor, p.cost_minor, p.currency, p.tax_rate_bp, p.barcode, p.tracking,
	p.images, p.codes, p.is_seasonal, p.active_months, p.off_season_price_minor, p.off_season_behavior,
	(SELECT count(*) FROM stock.products v WHERE v.tenant_id = p.tenant_id AND v.parent_id = p.id AND v.archived_at IS NULL),
	p.version, p.created_at, p.updated_at, p.archived_at`

const productFrom = ` FROM stock.products p LEFT JOIN stock.categories c ON c.tenant_id = p.tenant_id AND c.id = p.category_id`

func scanProduct(row pgx.Row) (Product, error) {
	var p Product
	var months []int16
	err := row.Scan(&p.ID, &p.SKU, &p.Name, &p.NameBN, &p.Description, &p.CategoryID, &p.CategoryName, &p.ParentID,
		&p.Attributes, &p.Type, &p.UOM, &p.ListPriceMinor, &p.CostMinor, &p.Currency, &p.TaxRateBP, &p.Barcode, &p.Tracking,
		&p.Images, &p.Codes, &p.IsSeasonal, &months, &p.OffSeasonPriceMinor, &p.OffSeasonBehavior,
		&p.VariantCount, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.ArchivedAt)
	if err != nil {
		return p, err
	}
	p.ActiveMonths = make([]int, 0, len(months))
	for _, m := range months {
		p.ActiveMonths = append(p.ActiveMonths, int(m))
	}
	if p.Attributes == nil {
		p.Attributes = map[string]string{}
	}
	if p.Images == nil {
		p.Images = []string{}
	}
	if p.Codes == nil {
		p.Codes = []string{}
	}
	p.Currency = strings.TrimSpace(p.Currency)
	return p, nil
}

func collectProducts(rows pgx.Rows) ([]Product, error) {
	defer rows.Close()
	out := []Product{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (store) getProduct(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Product, error) {
	p, err := scanProduct(tx.QueryRow(ctx, `SELECT `+productCols+productFrom+` WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, contracts.ErrProductNotFound.WithMessage("product %s not found", id)
	}
	return p, err
}

// getProductForUpdate locks the product row (cost updates, edits) with FOR NO KEY UPDATE: it serialises writers
// of the row but does not conflict with the FOR KEY SHARE locks that foreign-key checks take when reservations,
// moves and quants referencing the product are inserted. A plain FOR UPDATE here deadlocked a PO/manual receipt
// (product row → quant) against a concurrent Reserve/Commit of the same product (quant → FK check on the product).
func (st store) getProductForUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Product, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM stock.products WHERE id = $1 FOR NO KEY UPDATE`, id); err != nil {
		return Product{}, err
	}
	return st.getProduct(ctx, tx, id)
}

func (store) productBySKU(ctx context.Context, tx pgx.Tx, sku string) (Product, error) {
	p, err := scanProduct(tx.QueryRow(ctx, `SELECT `+productCols+productFrom+` WHERE p.sku = $1`, NormalizeSKU(sku)))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, contracts.ErrProductNotFound.WithMessage("product with SKU %q not found", sku)
	}
	return p, err
}

// productByCode resolves a live/chat code, then a barcode, then a SKU.
func (store) productByCode(ctx context.Context, tx pgx.Tx, code string) (Product, error) {
	n := NormalizeCode(code)
	p, err := scanProduct(tx.QueryRow(ctx, `SELECT `+productCols+productFrom+` WHERE p.id = coalesce(
		(SELECT product_id FROM stock.product_codes WHERE code = $1),
		(SELECT id FROM stock.products WHERE barcode = $2 AND archived_at IS NULL),
		(SELECT id FROM stock.products WHERE sku = $1 AND archived_at IS NULL))`, n, strings.TrimSpace(code)))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, contracts.ErrProductNotFound.WithMessage("no product with code %q", code)
	}
	return p, err
}

func (store) productByBarcode(ctx context.Context, tx pgx.Tx, barcode string) (Product, error) {
	p, err := scanProduct(tx.QueryRow(ctx, `SELECT `+productCols+productFrom+` WHERE p.barcode = $1`, strings.TrimSpace(barcode)))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, contracts.ErrProductNotFound.WithMessage("no product with barcode %q", barcode)
	}
	return p, err
}

func (store) listVariants(ctx context.Context, tx pgx.Tx, parentID uuid.UUID, includeArchived bool) ([]Product, error) {
	q := `SELECT ` + productCols + productFrom + ` WHERE p.parent_id = $1`
	if !includeArchived {
		q += ` AND p.archived_at IS NULL`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY p.sku, p.id`, parentID)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

func (store) productsByIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productCols+productFrom+` WHERE p.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	list, err := collectProducts(rows)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]Product, len(list))
	for _, p := range list {
		out[p.ID] = p
	}
	return out, nil
}

// ProductFilter narrows GET /products.
type ProductFilter struct {
	Q               string
	CategoryID      *uuid.UUID
	ParentID        *uuid.UUID
	IncludeVariants bool
	IncludeArchived bool
	Seasonal        *bool
	Type            string
}

type productCursor struct {
	Name string    `json:"n"`
	ID   uuid.UUID `json:"i"`
}

func (store) listProducts(ctx context.Context, tx pgx.Tx, f ProductFilter, after *productCursor, limit int) ([]Product, error) {
	var where []string
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if !f.IncludeArchived {
		where = append(where, "p.archived_at IS NULL")
	}
	switch {
	case f.ParentID != nil:
		where = append(where, "p.parent_id = "+arg(*f.ParentID))
	case !f.IncludeVariants:
		where = append(where, "p.parent_id IS NULL")
	}
	if f.CategoryID != nil {
		where = append(where, "p.category_id = "+arg(*f.CategoryID))
	}
	if f.Seasonal != nil {
		where = append(where, "p.is_seasonal = "+arg(*f.Seasonal))
	}
	if f.Type != "" {
		where = append(where, "p.type = "+arg(f.Type))
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		like := "%" + escapeLike(q) + "%"
		a := arg(like)
		where = append(where, "(p.name ILIKE "+a+" OR p.name_bn ILIKE "+a+" OR p.sku ILIKE "+a+" OR "+arg(NormalizeCode(q))+" = ANY(p.codes))")
	}
	if after != nil {
		where = append(where, "(p.name, p.id) > ("+arg(after.Name)+", "+arg(after.ID)+")")
	}
	q := `SELECT ` + productCols + productFrom
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := tx.Query(ctx, q+` ORDER BY p.name, p.id LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	return collectProducts(rows)
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func monthsParam(ms []int) []int16 {
	out := make([]int16, 0, len(ms))
	for _, m := range ms {
		out = append(out, int16(m))
	}
	return out
}

func jsonParam(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func (store) insertProduct(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Product) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.products (id, tenant_id, sku, name, name_bn, description, category_id, parent_id,
		attributes, type, uom, list_price_minor, cost_minor, currency, tax_rate_bp, barcode, tracking, images, codes, is_seasonal,
		active_months, off_season_price_minor, off_season_behavior, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,1,$24,$24)`,
		p.ID, tenantID, p.SKU, p.Name, p.NameBN, p.Description, p.CategoryID, p.ParentID, jsonParam(p.Attributes), p.Type, p.UOM,
		p.ListPriceMinor, p.CostMinor, p.Currency, p.TaxRateBP, p.Barcode, p.Tracking, jsonParam(p.Images), p.Codes, p.IsSeasonal,
		monthsParam(p.ActiveMonths), p.OffSeasonPriceMinor, p.OffSeasonBehavior, p.CreatedAt)
	return mapErr(err)
}

// updateProduct writes every editable column; with expectVersion > 0 it fails on a concurrent edit.
func (store) updateProduct(ctx context.Context, tx pgx.Tx, p Product, expectVersion int) error {
	tag, err := tx.Exec(ctx, `UPDATE stock.products SET sku=$2, name=$3, name_bn=$4, description=$5, category_id=$6,
		attributes=$7, type=$8, uom=$9, list_price_minor=$10, currency=$11, tax_rate_bp=$12, barcode=$13, tracking=$14,
		images=$15, codes=$16, is_seasonal=$17, active_months=$18, off_season_price_minor=$19, off_season_behavior=$20,
		archived_at=$21, updated_at=$22, version = version + 1
		WHERE id = $1 AND ($23 = 0 OR version = $23)`,
		p.ID, p.SKU, p.Name, p.NameBN, p.Description, p.CategoryID, jsonParam(p.Attributes), p.Type, p.UOM, p.ListPriceMinor,
		p.Currency, p.TaxRateBP, p.Barcode, p.Tracking, jsonParam(p.Images), p.Codes, p.IsSeasonal, monthsParam(p.ActiveMonths),
		p.OffSeasonPriceMinor, p.OffSeasonBehavior, p.ArchivedAt, p.UpdatedAt, expectVersion)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("version_conflict", "the product was changed by someone else; reload and retry")
	}
	return nil
}

func (store) setProductCost(ctx context.Context, tx pgx.Tx, id uuid.UUID, cost int64, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE stock.products SET cost_minor = $2, updated_at = $3 WHERE id = $1`, id, cost, at)
	return err
}

// ---------------------------------------------------------------------------
// price events
// ---------------------------------------------------------------------------

const priceEventCols = `id, code, name, name_bn, kind, lower(period), upper(period), price_minor, percent_off_bps, currency,
	scope, product_id, category_id, branch_ids, priority, version, created_at, updated_at, archived_at`

func scanPriceEvent(row pgx.Row) (PriceEvent, error) {
	var e PriceEvent
	err := row.Scan(&e.ID, &e.Code, &e.Name, &e.NameBN, &e.Kind, &e.StartsAt, &e.EndsAt, &e.PriceMinor, &e.PercentOffBPS,
		&e.Currency, &e.Scope, &e.ProductID, &e.CategoryID, &e.BranchIDs, &e.Priority, &e.Version, &e.CreatedAt, &e.UpdatedAt, &e.ArchivedAt)
	e.Currency = strings.TrimSpace(e.Currency)
	if e.BranchIDs == nil {
		e.BranchIDs = []uuid.UUID{}
	}
	return e, err
}

func collectPriceEvents(rows pgx.Rows) ([]PriceEvent, error) {
	defer rows.Close()
	out := []PriceEvent{}
	for rows.Next() {
		e, err := scanPriceEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (store) getPriceEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID) (PriceEvent, error) {
	e, err := scanPriceEvent(tx.QueryRow(ctx, `SELECT `+priceEventCols+` FROM stock.price_events WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, apperr.NotFound("price event", id)
	}
	return e, err
}

func (store) priceEventByCode(ctx context.Context, tx pgx.Tx, code string) (PriceEvent, error) {
	e, err := scanPriceEvent(tx.QueryRow(ctx, `SELECT `+priceEventCols+` FROM stock.price_events
		WHERE code = $1 AND archived_at IS NULL`, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, apperr.NotFound("price event", code)
	}
	return e, err
}

// PriceEventFilter narrows GET /price-events.
type PriceEventFilter struct {
	ActiveAt        *time.Time
	From, To        *time.Time // overlap window
	ProductID       *uuid.UUID
	CategoryID      *uuid.UUID
	Scope           string
	IncludeArchived bool
	BranchID        *uuid.UUID  // B7: the events that apply at this branch (workspace-wide ones and its own)
	BranchIDs       []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow of BranchID; nil = every branch)
}

func (store) listPriceEvents(ctx context.Context, tx pgx.Tx, f PriceEventFilter) ([]PriceEvent, error) {
	var where []string
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if !f.IncludeArchived {
		where = append(where, "archived_at IS NULL")
	}
	if f.ActiveAt != nil {
		where = append(where, "period @> "+arg(*f.ActiveAt)+"::timestamptz")
	}
	if f.From != nil || f.To != nil {
		where = append(where, "period && tstzrange("+arg(f.From)+"::timestamptz, "+arg(f.To)+"::timestamptz, '[)')")
	}
	if f.ProductID != nil {
		where = append(where, "product_id = "+arg(*f.ProductID))
	}
	if f.CategoryID != nil {
		where = append(where, "category_id = "+arg(*f.CategoryID))
	}
	if f.Scope != "" {
		where = append(where, "scope = "+arg(f.Scope))
	}
	if f.BranchIDs != nil {
		where = append(where, "(cardinality(branch_ids) = 0 OR branch_ids && "+arg(f.BranchIDs)+"::uuid[])")
	}
	q := `SELECT ` + priceEventCols + ` FROM stock.price_events`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := tx.Query(ctx, q+` ORDER BY lower(period), priority DESC, id LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	return collectPriceEvents(rows)
}

// eventsForProduct loads the live events that may apply to a product between `from` and `from + horizon`
// (the active one plus upcoming ones, for Quote.ValidUntil).
func (store) eventsForProduct(ctx context.Context, tx pgx.Tx, productID uuid.UUID, parentID *uuid.UUID, cats []uuid.UUID,
	from time.Time, horizon time.Duration) ([]PriceEvent, error) {
	ids := []uuid.UUID{productID}
	if parentID != nil {
		ids = append(ids, *parentID)
	}
	if cats == nil {
		cats = []uuid.UUID{}
	}
	rows, err := tx.Query(ctx, `SELECT `+priceEventCols+` FROM stock.price_events
		WHERE archived_at IS NULL AND period && tstzrange($1, $2, '[)')
		  AND (scope = 'all' OR product_id = ANY($3) OR category_id = ANY($4))`,
		from, from.Add(horizon), ids, cats)
	if err != nil {
		return nil, err
	}
	return collectPriceEvents(rows)
}

// eventsInWindow loads every live event overlapping [from, to) (bulk quoting, e.g. search results).
func (store) eventsInWindow(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]PriceEvent, error) {
	rows, err := tx.Query(ctx, `SELECT `+priceEventCols+` FROM stock.price_events
		WHERE archived_at IS NULL AND period && tstzrange($1, $2, '[)')`, from, to)
	if err != nil {
		return nil, err
	}
	return collectPriceEvents(rows)
}

// lockPriceEvents serialises the price-event writes of the tenant (B7): two branch-limited events conflict only when
// their branch sets meet, which the EXCLUDE constraint cannot see, so the check and the write run under this lock.
func (store) lockPriceEvents(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "stock:price_events:"+tenantID.String())
	return err
}

// branchEventOverlap returns the code of a live branch-limited event, other than e, for the same scope target and
// priority whose period overlaps e's and whose branches meet e's ("" when none).
func (store) branchEventOverlap(ctx context.Context, tx pgx.Tx, e PriceEvent) (string, error) {
	var code string
	err := tx.QueryRow(ctx, `SELECT code FROM stock.price_events
		WHERE archived_at IS NULL AND id <> $1 AND scope = $2
		  AND scope_key = coalesce($3::uuid, $4::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
		  AND priority = $5 AND period && tstzrange($6, $7, '[)') AND branch_ids && $8::uuid[]
		ORDER BY code LIMIT 1`, e.ID, e.Scope, e.ProductID, e.CategoryID, e.Priority, e.StartsAt, e.EndsAt, e.BranchIDs).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return code, err
}

func (store) insertPriceEvent(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, e PriceEvent) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.price_events (id, tenant_id, code, name, name_bn, kind, period, price_minor,
		percent_off_bps, currency, scope, product_id, category_id, priority, version, created_at, updated_at, branch_ids)
		VALUES ($1,$2,$3,$4,$5,$6,tstzrange($7,$8,'[)'),$9,$10,$11,$12,$13,$14,$15,1,$16,$16,$17)`,
		e.ID, tenantID, e.Code, e.Name, e.NameBN, e.Kind, e.StartsAt, e.EndsAt, e.PriceMinor, e.PercentOffBPS, e.Currency,
		e.Scope, e.ProductID, e.CategoryID, e.Priority, e.CreatedAt, nonNil(e.BranchIDs))
	return mapErr(err)
}

func (store) updatePriceEvent(ctx context.Context, tx pgx.Tx, e PriceEvent, expectVersion int) error {
	tag, err := tx.Exec(ctx, `UPDATE stock.price_events SET name=$2, name_bn=$3, kind=$4, period=tstzrange($5,$6,'[)'),
		price_minor=$7, percent_off_bps=$8, priority=$9, archived_at=$10, updated_at=$11, branch_ids=$13, version = version + 1
		WHERE id = $1 AND ($12 = 0 OR version = $12)`,
		e.ID, e.Name, e.NameBN, e.Kind, e.StartsAt, e.EndsAt, e.PriceMinor, e.PercentOffBPS, e.Priority, e.ArchivedAt, e.UpdatedAt,
		expectVersion, nonNil(e.BranchIDs))
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("version_conflict", "the price event was changed by someone else; reload and retry")
	}
	return nil
}

// ---------------------------------------------------------------------------
// embeddings
// ---------------------------------------------------------------------------

func (store) embeddingHash(ctx context.Context, tx pgx.Tx, productID uuid.UUID) (model, hash string, err error) {
	err = tx.QueryRow(ctx, `SELECT embedding_model, content_hash FROM stock.product_embeddings WHERE product_id = $1`,
		productID).Scan(&model, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return model, hash, err
}

func (store) upsertEmbedding(ctx context.Context, tx pgx.Tx, tenantID, productID uuid.UUID, vec, model, hash string, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO stock.product_embeddings (product_id, tenant_id, embedding, embedding_model, content_hash, updated_at)
		VALUES ($1, $2, $3::vector, $4, $5, $6)
		ON CONFLICT (product_id) DO UPDATE SET embedding = EXCLUDED.embedding, embedding_model = EXCLUDED.embedding_model,
			content_hash = EXCLUDED.content_hash, updated_at = EXCLUDED.updated_at`,
		productID, tenantID, vec, model, hash, at)
	return err
}
