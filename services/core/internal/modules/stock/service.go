package stock

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// service holds stock's use-cases. Every write happens in one db.InTenantTx together with its
// events (Bus.PublishTx), jobs (Jobs.EnqueueTx) and audit records.
type service struct {
	d  *module.Deps
	st store

	reserveTotal *prometheus.CounterVec   // result: ok|replayed|insufficient|error
	reserveSecs  *prometheus.HistogramVec // Reserve latency
	movesTotal   *prometheus.CounterVec   // kind
	searchTotal  *prometheus.CounterVec   // mode: hybrid|trigram
	embedTotal   *prometheus.CounterVec   // result: ok|skipped|error
	expiredTotal *prometheus.CounterVec   // reservations expired
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	if d.Metrics != nil {
		s.reserveTotal = d.Metrics.Counter(ModuleID, "reservations_total", "Inventory.Reserve calls by result", "result")
		s.reserveSecs = d.Metrics.Histogram(ModuleID, "reserve_seconds", "Inventory.Reserve latency",
			[]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}, "result")
		s.movesTotal = d.Metrics.Counter(ModuleID, "moves_done_total", "Stock moves done by operation kind", "kind")
		s.searchTotal = d.Metrics.Counter(ModuleID, "searches_total", "Product searches by mode", "mode")
		s.embedTotal = d.Metrics.Counter(ModuleID, "embeddings_total", "Product embedding computations by result", "result")
		s.expiredTotal = d.Metrics.Counter(ModuleID, "reservations_expired_total", "Reservations expired by the TTL sweep")
	}
	return s
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

func newID() uuid.UUID { return ids.New() }

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// settings returns the tenant's effective stock settings (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	if cfg.EventPriceRoundingMinor < 1 {
		cfg.EventPriceRoundingMinor = 1
	}
	return cfg, nil
}

func (s *service) flag(ctx context.Context, tenantID uuid.UUID, key string) bool {
	if s.d.Flags == nil {
		return false
	}
	return s.d.Flags.Enabled(ctx, tenantID, key)
}

// requireFlag rejects a call when a feature flag is off (403 feature_disabled).
func (s *service) requireFlag(ctx context.Context, tenantID uuid.UUID, key, what string) error {
	if s.flag(ctx, tenantID, key) {
		return nil
	}
	return apperr.Forbidden("feature_disabled", what+" is disabled for this workspace (flag "+key+")")
}

func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

func (s *service) audit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action, resource, id string, before, after any) error {
	tid := tenantID
	return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: action, Resource: resource, ResourceID: id,
		Before: before, After: after})
}

func (s *service) enqueue(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, j jobs.Job) error {
	tid := tenantID
	j.TenantID = &tid
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, j)
	return err
}

// savepoint runs fn in a SAVEPOINT of tx: on error the savepoint is rolled back so tx stays usable.
func savepoint(ctx context.Context, tx pgx.Tx, fn func(sp pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(sp); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// ---------------------------------------------------------------------------
// categories
// ---------------------------------------------------------------------------

// CategoryInput creates or edits a category.
type CategoryInput struct {
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	Code     string     `json:"code"`
	Name     string     `json:"name"`
	NameBN   string     `json:"name_bn,omitempty"`
}

func (s *service) ListCategories(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Category, error) {
	var out []Category
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listCategories(ctx, tx, includeArchived)
		return err
	})
	return out, err
}

func validateCategory(c Category) error {
	var fes []apperr.FieldError
	if !slugRe.MatchString(c.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "code is a lower-case slug, e.g. winter-wear"))
	}
	if n := len([]rune(strings.TrimSpace(c.Name))); n < 1 || n > 120 {
		fes = append(fes, apperr.Field("name", "required", "name is required (max 120 characters)"))
	}
	if len([]rune(c.NameBN)) > 120 {
		fes = append(fes, apperr.Field("name_bn", "too_long", "max 120 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid category", fes...)
	}
	return nil
}

func (s *service) CreateCategory(ctx context.Context, tenantID uuid.UUID, in CategoryInput) (Category, error) {
	now := s.now()
	c := Category{ID: newID(), ParentID: in.ParentID, Code: strings.ToLower(strings.TrimSpace(in.Code)),
		Name: strings.TrimSpace(in.Name), NameBN: strings.TrimSpace(in.NameBN), CreatedAt: now, UpdatedAt: now}
	if err := validateCategory(c); err != nil {
		return c, err
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if c.ParentID != nil {
			if _, err := s.st.getCategory(ctx, tx, *c.ParentID); err != nil {
				return err
			}
		}
		if err := s.st.insertCategory(ctx, tx, tenantID, c); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.category.created", "stock.category", c.ID.String(), nil, c)
	})
	return c, err
}

// CategoryPatch edits a category.
type CategoryPatch struct {
	ParentID    *uuid.UUID `json:"parent_id,omitempty"`
	ClearParent bool       `json:"clear_parent,omitempty"`
	Name        *string    `json:"name,omitempty"`
	NameBN      *string    `json:"name_bn,omitempty"`
	Archived    *bool      `json:"archived,omitempty"`
}

func (s *service) UpdateCategory(ctx context.Context, tenantID, id uuid.UUID, p CategoryPatch) (Category, error) {
	var c Category
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getCategory(ctx, tx, id)
		if err != nil {
			return err
		}
		c = before
		if p.ClearParent {
			c.ParentID = nil
		} else if p.ParentID != nil {
			c.ParentID = p.ParentID
			parents, err := s.st.categoryParents(ctx, tx)
			if err != nil {
				return err
			}
			if _, ok := parents[*p.ParentID]; !ok {
				return apperr.NotFound("category", *p.ParentID)
			}
			if slices.Contains(categoryPath(parents, p.ParentID), id) {
				return apperr.Invalid("invalid category", apperr.Field("parent_id", "cycle", "a category cannot be nested under itself"))
			}
		}
		if !ptrEq(c.ParentID, before.ParentID) { // moves the category promotions its products take
			if err := checkWorkspacePricing(ctx, "the category tree"); err != nil {
				return err
			}
		}
		if p.Name != nil {
			c.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBN != nil {
			c.NameBN = strings.TrimSpace(*p.NameBN)
		}
		now := s.now()
		if p.Archived != nil {
			if *p.Archived && c.ArchivedAt == nil {
				c.ArchivedAt = &now
			} else if !*p.Archived {
				c.ArchivedAt = nil
			}
		}
		if err := validateCategory(c); err != nil {
			return err
		}
		c.UpdatedAt = now
		if err := s.st.updateCategory(ctx, tx, c); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.category.updated", "stock.category", c.ID.String(), before, c)
	})
	return c, err
}

// ---------------------------------------------------------------------------
// products
// ---------------------------------------------------------------------------

// ProductDetail is GET /products/{id}: the product, its variants, stock and current quote.
type ProductDetail struct {
	Product
	Variants []Product                  `json:"variants"`
	Stock    []StockLevel               `json:"stock"`
	Quote    contracts.Quote            `json:"quote"`
	Variant  map[uuid.UUID][]StockLevel `json:"variant_stock,omitempty"`
}

func (s *service) GetProduct(ctx context.Context, tenantID, id uuid.UUID) (Product, error) {
	var p Product
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, err = s.st.getProduct(ctx, tx, id)
		return err
	})
	return p, err
}

func (s *service) ProductDetail(ctx context.Context, tenantID, id uuid.UUID) (ProductDetail, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ProductDetail{}, err
	}
	var out ProductDetail
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, id)
		if err != nil {
			return err
		}
		out.Product = p
		if out.Variants, err = s.st.listVariants(ctx, tx, id, false); err != nil {
			return err
		}
		pids := []uuid.UUID{id}
		for _, v := range out.Variants {
			pids = append(pids, v.ID)
		}
		levels, err := s.st.stockLevels(ctx, tx, pids)
		if err != nil {
			return err
		}
		out.Stock = levels[id]
		if len(out.Variants) > 0 {
			out.Variant = map[uuid.UUID][]StockLevel{}
			sum := map[uuid.UUID]*StockLevel{}
			var order []uuid.UUID
			for _, v := range out.Variants {
				out.Variant[v.ID] = nonNil(levels[v.ID])
				for _, l := range levels[v.ID] {
					agg, ok := sum[l.WarehouseID]
					if !ok {
						agg = &StockLevel{WarehouseID: l.WarehouseID, WarehouseCode: l.WarehouseCode}
						sum[l.WarehouseID] = agg
						order = append(order, l.WarehouseID)
					}
					agg.OnHand, agg.Reserved = agg.OnHand.Add(l.OnHand), agg.Reserved.Add(l.Reserved)
					agg.Available, agg.Incoming = agg.Available.Add(l.Available), agg.Incoming.Add(l.Incoming)
				}
			}
			out.Stock = nil
			for _, w := range order {
				out.Stock = append(out.Stock, *sum[w])
			}
		}
		out.Stock = nonNil(out.Stock)
		out.Quote, err = s.quoteTx(ctx, tx, cfg, p, nil, s.now())
		return err
	})
	return out, err
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

func (s *service) ListProducts(ctx context.Context, tenantID uuid.UUID, f ProductFilter, after *productCursor, limit int) ([]Product, error) {
	var out []Product
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listProducts(ctx, tx, f, after, limit)
		return err
	})
	return out, err
}

// resolveCategory resolves CategoryID / CategoryCode of an input (nil when neither is set).
func (s *service) resolveCategory(ctx context.Context, tx pgx.Tx, id *uuid.UUID, code *string) (*uuid.UUID, error) {
	if id != nil {
		c, err := s.st.getCategory(ctx, tx, *id)
		if err != nil {
			return nil, err
		}
		return &c.ID, nil
	}
	if code != nil && strings.TrimSpace(*code) != "" {
		c, err := s.st.categoryByCode(ctx, tx, strings.ToLower(strings.TrimSpace(*code)))
		if err != nil {
			return nil, err
		}
		return &c.ID, nil
	}
	return nil, nil
}

// workspaceCurrency is the currency a new product, price event or purchase order takes when its input names none:
// the workspace's operating currency (its country pack, read through contracts.Workspace), so an Australian
// workspace's products, and the orders and card payments priced from them, are in AUD instead of BDT (BUG-0490).
// BDT only where no module provides the port (a build without identity has no country pack). When the profile cannot
// be read the request fails (503 workspace_unavailable) instead of storing the record in a guessed currency.
// Callers resolve it before opening their transaction.
func (s *service) workspaceCurrency(ctx context.Context, tenantID uuid.UUID) (string, error) {
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return money.DefaultCurrency, nil
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		return "", apperr.Unavailable("workspace_unavailable", "the workspace's currency could not be read; try again").Wrap(err)
	}
	if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); currencyRe.MatchString(cur) {
		return cur, nil
	}
	return money.DefaultCurrency, nil
}

// buildProduct turns an input into a product. parent (optional) supplies inherited defaults for variants; cur is the
// currency a product without one takes (the workspace's, see workspaceCurrency; a variant takes its parent's).
func buildProduct(in ProductInput, parent *Product, cur string, now time.Time) (Product, []apperr.FieldError) {
	var fes []apperr.FieldError
	p := Product{ID: newID(), SKU: NormalizeSKU(in.SKU), Name: strings.TrimSpace(in.Name), Attributes: map[string]string{},
		Type: TypeStockable, UOM: "pcs", Currency: cur, Tracking: TrackNone,
		OffSeasonBehavior: contracts.OffSeasonPrice, Images: []string{}, Codes: []string{}, ActiveMonths: []int{},
		CreatedAt: now, UpdatedAt: now, Version: 1}
	if in.id != uuid.Nil {
		p.ID = in.id
	}
	if parent != nil { // variants inherit everything not given
		p.ParentID = &parent.ID
		p.NameBN, p.Description, p.CategoryID = parent.NameBN, parent.Description, parent.CategoryID
		p.Type, p.UOM, p.ListPriceMinor, p.CostMinor = parent.Type, parent.UOM, parent.ListPriceMinor, parent.CostMinor
		p.Currency, p.TaxRateBP, p.Tracking = parent.Currency, parent.TaxRateBP, parent.Tracking
		p.IsSeasonal, p.ActiveMonths = parent.IsSeasonal, slices.Clone(parent.ActiveMonths)
		p.OffSeasonPriceMinor, p.OffSeasonBehavior = parent.OffSeasonPriceMinor, parent.OffSeasonBehavior
		p.Images = slices.Clone(parent.Images)
		maps.Copy(p.Attributes, parent.Attributes)
	}
	for k, v := range in.Attributes {
		k = strings.ToLower(strings.TrimSpace(k))
		if v = strings.TrimSpace(v); v == "" {
			delete(p.Attributes, k)
			continue
		}
		p.Attributes[k] = v
	}
	if parent != nil {
		if p.Name == "" {
			p.Name = variantName(parent.Name, p.Attributes)
		}
		if in.NameBN == nil && parent.NameBN != "" {
			p.NameBN = variantName(parent.NameBN, p.Attributes)
		}
		if p.SKU == "" {
			p.SKU = variantSKU(parent.SKU, p.Attributes)
		}
	}
	if in.NameBN != nil {
		p.NameBN = strings.TrimSpace(*in.NameBN)
	}
	if in.Description != nil {
		p.Description = strings.TrimSpace(*in.Description)
	}
	if in.Type != nil {
		p.Type = strings.ToLower(strings.TrimSpace(*in.Type))
	}
	if in.UOM != nil {
		p.UOM = strings.TrimSpace(*in.UOM)
	}
	if in.ListPriceMinor != nil {
		p.ListPriceMinor = *in.ListPriceMinor
	} else if parent == nil {
		fes = append(fes, apperr.Field("list_price_minor", "required", "list_price_minor is required"))
	}
	if in.CostMinor != nil {
		p.CostMinor = *in.CostMinor
	}
	if in.Currency != nil {
		p.Currency = strings.ToUpper(strings.TrimSpace(*in.Currency))
	}
	if in.TaxRateBP != nil {
		p.TaxRateBP = *in.TaxRateBP
	}
	if in.Barcode != nil && strings.TrimSpace(*in.Barcode) != "" {
		b := strings.TrimSpace(*in.Barcode)
		p.Barcode = &b
	}
	if in.Tracking != nil {
		p.Tracking = strings.ToLower(strings.TrimSpace(*in.Tracking))
	}
	if in.Images != nil {
		p.Images = in.Images
	}
	codes, cfes := normalizeCodes("codes", in.Codes)
	fes = append(fes, cfes...)
	p.Codes = codes
	if in.IsSeasonal != nil {
		p.IsSeasonal = *in.IsSeasonal
	}
	if in.ActiveMonths != nil {
		ms, msg := normalizeMonths(in.ActiveMonths)
		if msg != "" {
			fes = append(fes, apperr.Field("active_months", "invalid", msg))
		}
		p.ActiveMonths = ms
		if in.IsSeasonal == nil && len(ms) > 0 && len(ms) < 12 {
			p.IsSeasonal = true
		}
	}
	if !p.IsSeasonal && in.ActiveMonths == nil {
		p.ActiveMonths = []int{}
	}
	if in.OffSeasonPriceMinor != nil {
		p.OffSeasonPriceMinor = in.OffSeasonPriceMinor
	}
	if in.OffSeasonBehavior != nil {
		p.OffSeasonBehavior = normalizeBehavior(*in.OffSeasonBehavior)
	}
	return p, fes
}

func variantName(base string, attrs map[string]string) string {
	vals := attrValues(attrs)
	if len(vals) == 0 {
		return base
	}
	return base + " (" + strings.Join(vals, ", ") + ")"
}

// attrValues returns attribute values in a stable order: size, color/colour, then the rest by key.
func attrValues(attrs map[string]string) []string {
	keys := slices.Sorted(maps.Keys(attrs))
	rank := func(k string) int {
		switch k {
		case "size":
			return 0
		case "color", "colour":
			return 1
		}
		return 2
	}
	slices.SortStableFunc(keys, func(a, b string) int { return rank(a) - rank(b) })
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, attrs[k])
	}
	return out
}

func variantSKU(base string, attrs map[string]string) string {
	sku := base
	for _, v := range attrValues(attrs) {
		var b strings.Builder
		for _, r := range strings.ToUpper(v) {
			if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			}
		}
		if b.Len() > 0 {
			sku += "-" + b.String()
		}
	}
	if len(sku) > 64 {
		sku = sku[:64]
	}
	return sku
}

func invalidProduct(fes []apperr.FieldError) error {
	return apperr.Invalid("invalid product", fes...)
}

// productEvent is the payload of stock.product.created / updated / archived (event-catalog §3.4).
type productEvent struct {
	ProductID     uuid.UUID  `json:"product_id"`
	SKU           string     `json:"sku"`
	ChangedFields []string   `json:"changed_fields"`
	ParentID      *uuid.UUID `json:"parent_id"`
	Type          string     `json:"type"`
	Active        bool       `json:"active"`
}

func productEvt(p Product, changed []string) productEvent {
	if changed == nil {
		changed = []string{}
	}
	return productEvent{ProductID: p.ID, SKU: p.SKU, ChangedFields: changed, ParentID: p.ParentID, Type: p.Type, Active: p.ArchivedAt == nil}
}

// CreateProduct creates a product, optionally with its size/colour variants.
func (s *service) CreateProduct(ctx context.Context, tenantID uuid.UUID, in ProductInput) (ProductDetail, error) {
	var out ProductDetail
	cur, err := s.workspaceCurrency(ctx, tenantID)
	if err != nil {
		return out, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, variants, err := s.createProductTx(ctx, tx, tenantID, in, nil, cur, "")
		if err != nil {
			return err
		}
		out.Product, out.Variants = p, variants
		return s.audit(ctx, tx, tenantID, "stock.product.created", "stock.product", p.ID.String(), nil,
			map[string]any{"sku": p.SKU, "name": p.Name, "variants": len(variants)})
	})
	if err != nil {
		return out, err
	}
	return s.ProductDetail(ctx, tenantID, out.ID)
}

// createProductTx validates and inserts a product (and its variants) in tx. cur is the currency it takes when the
// input names none (workspaceCurrency). prefix scopes field errors (imports).
func (s *service) createProductTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in ProductInput, parent *Product, cur, prefix string) (Product, []Product, error) {
	if in.setsPrice(parent) {
		if err := checkWorkspacePricing(ctx, "a product's workspace price"); err != nil {
			return Product{}, nil, err
		}
	}
	now := s.now()
	p, fes := buildProduct(in, parent, cur, now)
	if parent == nil {
		cat, err := s.resolveCategory(ctx, tx, in.CategoryID, in.CategoryCode)
		if err != nil {
			return p, nil, err
		}
		p.CategoryID = cat
	} else if in.CategoryID != nil || in.CategoryCode != nil {
		cat, err := s.resolveCategory(ctx, tx, in.CategoryID, in.CategoryCode)
		if err != nil {
			return p, nil, err
		}
		p.CategoryID = cat
	}
	if parent != nil && len(in.Variants) > 0 {
		fes = append(fes, apperr.Field("variants", "invalid", "a variant cannot have variants"))
	}
	if len(in.Variants) > maxVariants {
		fes = append(fes, apperr.Field("variants", "too_many", fmt.Sprintf("at most %d variants", maxVariants)))
	}
	fes = append(fes, validateProduct(p, "")...)
	if len(fes) > 0 {
		for i := range fes {
			fes[i].Field = prefix + fes[i].Field
		}
		return p, nil, invalidProduct(fes)
	}
	if err := s.st.insertProduct(ctx, tx, tenantID, p); err != nil {
		return p, nil, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtProductCreated, p.ID.String(), productEvt(p, nil)); err != nil {
		return p, nil, err
	}
	var variants []Product
	for i, vin := range in.Variants {
		v, _, err := s.createProductTx(ctx, tx, tenantID, vin, &p, p.Currency, fmt.Sprintf("%svariants[%d].", prefix, i))
		if err != nil {
			return p, nil, err
		}
		variants = append(variants, v)
	}
	p.VariantCount = len(variants)
	if parent == nil {
		if err := s.scheduleEmbed(ctx, tx, tenantID, p.ID); err != nil {
			return p, nil, err
		}
		if err := s.scheduleTick(ctx, tx, tenantID, 0); err != nil {
			return p, nil, err
		}
	}
	return p, nonNil(variants), nil
}

// AddVariant adds a size/colour variant to a template (or standalone) product.
func (s *service) AddVariant(ctx context.Context, tenantID, parentID uuid.UUID, in ProductInput) (Product, error) {
	var v Product
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		parent, err := s.st.getProductForUpdate(ctx, tx, parentID)
		if err != nil {
			return err
		}
		if parent.ParentID != nil {
			return apperr.Unprocessable("variant_of_variant", "variants cannot have variants; add it to the template product")
		}
		if parent.ArchivedAt != nil {
			return apperr.Unprocessable("product_archived", "the product is archived")
		}
		if parent.VariantCount >= maxVariants {
			return apperr.Unprocessable("too_many_variants", fmt.Sprintf("a product has at most %d variants", maxVariants))
		}
		if parent.VariantCount == 0 {
			// a standalone product becomes a template: it must not hold stock itself
			has, err := s.st.hasStockOrReservations(ctx, tx, parentID)
			if err != nil {
				return err
			}
			if has {
				return apperr.Unprocessable("product_has_stock",
					"the product holds stock or reservations; move its stock to a variant before adding variants")
			}
		}
		v, _, err = s.createProductTx(ctx, tx, tenantID, in, &parent, parent.Currency, "")
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtProductUpdated, parent.ID.String(), productEvt(parent, []string{"variants"})); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.product.variant_added", "stock.product", parent.ID.String(), nil,
			map[string]any{"variant_id": v.ID, "sku": v.SKU, "attributes": v.Attributes})
	})
	return v, err
}

func (s *service) ListVariants(ctx context.Context, tenantID, productID uuid.UUID, includeArchived bool) ([]Product, error) {
	var out []Product
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getProduct(ctx, tx, productID); err != nil {
			return err
		}
		var err error
		out, err = s.st.listVariants(ctx, tx, productID, includeArchived)
		return err
	})
	return out, err
}

// applyPatch applies p to a copy of before. It returns the new product and the changed field names.
func applyPatch(before Product, p ProductPatch) (Product, []string, []apperr.FieldError) {
	after := before
	after.Attributes = maps.Clone(before.Attributes)
	var fes []apperr.FieldError
	if p.SKU != nil {
		after.SKU = NormalizeSKU(*p.SKU)
	}
	if p.Name != nil {
		after.Name = strings.TrimSpace(*p.Name)
	}
	if p.NameBN != nil {
		after.NameBN = strings.TrimSpace(*p.NameBN)
	}
	if p.Description != nil {
		after.Description = strings.TrimSpace(*p.Description)
	}
	if p.ClearCategory {
		after.CategoryID = nil
	} else if p.CategoryID != nil {
		after.CategoryID = p.CategoryID
	}
	if p.Attributes != nil {
		after.Attributes = map[string]string{}
		for k, v := range *p.Attributes {
			if k = strings.ToLower(strings.TrimSpace(k)); strings.TrimSpace(v) != "" {
				after.Attributes[k] = strings.TrimSpace(v)
			}
		}
	}
	if p.Type != nil {
		after.Type = strings.ToLower(strings.TrimSpace(*p.Type))
	}
	if p.UOM != nil {
		after.UOM = strings.TrimSpace(*p.UOM)
	}
	if p.ListPriceMinor != nil {
		after.ListPriceMinor = *p.ListPriceMinor
	}
	if p.TaxRateBP != nil {
		after.TaxRateBP = *p.TaxRateBP
	}
	if p.Barcode != nil {
		if b := strings.TrimSpace(*p.Barcode); b == "" {
			after.Barcode = nil
		} else {
			after.Barcode = &b
		}
	}
	if p.Tracking != nil {
		after.Tracking = strings.ToLower(strings.TrimSpace(*p.Tracking))
	}
	if p.Images != nil {
		after.Images = nonNil(*p.Images)
	}
	if p.Codes != nil {
		codes, cfes := normalizeCodes("codes", *p.Codes)
		fes = append(fes, cfes...)
		after.Codes = codes
	}
	if p.IsSeasonal != nil {
		after.IsSeasonal = *p.IsSeasonal
		if !after.IsSeasonal && p.ActiveMonths == nil {
			after.ActiveMonths = []int{}
		}
	}
	if p.ActiveMonths != nil {
		ms, msg := normalizeMonths(*p.ActiveMonths)
		if msg != "" {
			fes = append(fes, apperr.Field("active_months", "invalid", msg))
		}
		after.ActiveMonths = ms
		if p.IsSeasonal == nil {
			after.IsSeasonal = len(ms) > 0 && len(ms) < 12
		}
	}
	if p.ClearOffSeasonPrice {
		after.OffSeasonPriceMinor = nil
	} else if p.OffSeasonPriceMinor != nil {
		after.OffSeasonPriceMinor = p.OffSeasonPriceMinor
	}
	if p.OffSeasonBehavior != nil {
		after.OffSeasonBehavior = normalizeBehavior(*p.OffSeasonBehavior)
	}
	return after, changedFields(before, after), append(fes, validateProduct(after, "")...)
}

// changedFields lists the API field names that differ between two versions of a product.
func changedFields(a, b Product) []string {
	var out []string
	add := func(cond bool, name string) {
		if cond {
			out = append(out, name)
		}
	}
	add(a.SKU != b.SKU, "sku")
	add(a.Name != b.Name, "name")
	add(a.NameBN != b.NameBN, "name_bn")
	add(a.Description != b.Description, "description")
	add(!ptrEq(a.CategoryID, b.CategoryID), "category_id")
	add(!maps.Equal(a.Attributes, b.Attributes), "attributes")
	add(a.Type != b.Type, "type")
	add(a.UOM != b.UOM, "uom")
	add(a.ListPriceMinor != b.ListPriceMinor, "list_price_minor")
	add(a.Currency != b.Currency, "currency")
	add(a.TaxRateBP != b.TaxRateBP, "tax_rate_bp")
	add(!ptrEq(a.Barcode, b.Barcode), "barcode")
	add(a.Tracking != b.Tracking, "tracking")
	add(!slices.Equal(a.Images, b.Images), "images")
	add(!slices.Equal(a.Codes, b.Codes), "codes")
	add(a.IsSeasonal != b.IsSeasonal, "is_seasonal")
	add(!slices.Equal(a.ActiveMonths, b.ActiveMonths), "active_months")
	add(!ptrEq(a.OffSeasonPriceMinor, b.OffSeasonPriceMinor), "off_season_price_minor")
	add(a.OffSeasonBehavior != b.OffSeasonBehavior, "off_season_behavior")
	add(!ptrEq(a.ArchivedAt, b.ArchivedAt), "archived_at")
	return out
}

func ptrEq[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

var (
	seasonFields = []string{"is_seasonal", "active_months", "off_season_price_minor", "off_season_behavior"}
	embedFields  = []string{"sku", "name", "name_bn", "description", "category_id", "attributes", "codes"}
	// priceFields are what the workspace quote reads from a product: the list price and its currency, the season
	// rules with the off-season price, and the category (which category promotions apply); checkWorkspacePricing
	priceFields = append([]string{"list_price_minor", "currency", "category_id"}, seasonFields...)
)

// checkWorkspacePricing guards a write that changes the workspace's prices through the catalogue (a product's price
// fields, a category's place in the tree; review fix of B7): it moves the price at every branch and online, so it is
// the workspace's, like a workspace-wide price event (checkEventBranches): stock.pricing.manage, which rbac denies a
// branch manager (who prices their branches with stock.branch_price.manage), and a caller who sees every branch (403
// branch_forbidden, naming what). A call with no principal (seeding, jobs) passes.
func checkWorkspacePricing(ctx context.Context, what string) error {
	if _, ok := httpx.PrincipalFrom(ctx); !ok {
		return nil
	}
	if err := httpx.Check(ctx, PermPricingManage); err != nil {
		return err
	}
	return httpx.BranchScopeFrom(ctx).RequireUnscoped(what)
}

// setsPrice reports whether a product input names one of priceFields. A standalone product always does (its list
// price is required); a variant that names none inherits its template's prices.
func (in ProductInput) setsPrice(parent *Product) bool {
	return parent == nil || in.ListPriceMinor != nil || in.Currency != nil || in.CategoryID != nil || in.CategoryCode != nil ||
		in.IsSeasonal != nil || in.ActiveMonths != nil || in.OffSeasonPriceMinor != nil || in.OffSeasonBehavior != nil
}

func anyOf(changed []string, fields []string) bool {
	for _, f := range changed {
		if slices.Contains(fields, f) {
			return true
		}
	}
	return false
}

// UpdateProduct edits a product (optimistic locking with patch.Version).
func (s *service) UpdateProduct(ctx context.Context, tenantID, id uuid.UUID, patch ProductPatch) (ProductDetail, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getProductForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if patch.Version != nil && *patch.Version != before.Version {
			return apperr.Conflict("version_conflict", "the product was changed by someone else; reload and retry")
		}
		_, err = s.updateProductTx(ctx, tx, tenantID, before, patch)
		return err
	})
	if err != nil {
		return ProductDetail{}, err
	}
	return s.ProductDetail(ctx, tenantID, id)
}

// updateProductTx applies patch to before (the product row locked by the caller): validation, the stock guard on
// type/tracking (over the variants too when the change propagates to them), events, variant propagation,
// embeddings and audit. Every update path (API, bulk import) goes through it. It returns the changed fields
// (empty = nothing was written).
func (s *service) updateProductTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before Product, patch ProductPatch) ([]string, error) {
	id := before.ID
	after, changed, fes := applyPatch(before, patch)
	if len(fes) > 0 {
		return nil, invalidProduct(fes)
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if anyOf(changed, priceFields) {
		if err := checkWorkspacePricing(ctx, "a product's workspace price"); err != nil {
			return nil, err
		}
	}
	if after.CategoryID != nil && !ptrEq(after.CategoryID, before.CategoryID) {
		if _, err := s.st.getCategory(ctx, tx, *after.CategoryID); err != nil {
			return nil, err
		}
	}
	propagate := before.ParentID == nil && before.VariantCount > 0 && deref(patch.ApplyToVariants, true)
	if after.Type != before.Type || after.Tracking != before.Tracking {
		// the stock of a template lives on its variants, and the change is copied to them below
		guarded := []uuid.UUID{id}
		if propagate {
			vids, err := s.st.variantIDs(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			guarded = append(guarded, vids...)
		}
		for _, pid := range guarded {
			has, err := s.st.hasStockOrReservations(ctx, tx, pid)
			if err != nil {
				return nil, err
			}
			if has {
				return nil, apperr.Unprocessable("product_has_stock",
					"type and tracking cannot change while the product (or one of its variants) holds stock or reservations")
			}
		}
	}
	after.UpdatedAt = s.now()
	if err := s.st.updateProduct(ctx, tx, after, before.Version); err != nil {
		return nil, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtProductUpdated, id.String(), productEvt(after, changed)); err != nil {
		return nil, err
	}
	if anyOf(changed, seasonFields) {
		if err := s.publishSeasonRuleChanged(ctx, tx, tenantID, after); err != nil {
			return nil, err
		}
	}
	if propagate {
		if err := s.propagateToVariants(ctx, tx, tenantID, before, after, changed); err != nil {
			return nil, err
		}
	}
	if anyOf(changed, embedFields) {
		target := id
		if after.ParentID != nil {
			target = *after.ParentID
		}
		if err := s.scheduleEmbed(ctx, tx, tenantID, target); err != nil {
			return nil, err
		}
	}
	if err := s.audit(ctx, tx, tenantID, "stock.product.updated", "stock.product", id.String(), auditProduct(before), auditProduct(after)); err != nil {
		return nil, err
	}
	return changed, nil
}

func auditProduct(p Product) map[string]any {
	return map[string]any{"sku": p.SKU, "name": p.Name, "list_price_minor": p.ListPriceMinor, "type": p.Type,
		"category_id": p.CategoryID, "is_seasonal": p.IsSeasonal, "active_months": p.ActiveMonths,
		"off_season_behavior": p.OffSeasonBehavior, "off_season_price_minor": p.OffSeasonPriceMinor, "codes": p.Codes,
		"archived_at": p.ArchivedAt, "version": p.Version}
}

// propagateToVariants copies template-level fields to variants: season, category, type, uom, tax,
// tracking and description always; the list price only to variants that still had the old price.
func (s *service) propagateToVariants(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before, after Product, changed []string) error {
	shared := []string{"category_id", "type", "uom", "tax_rate_bp", "tracking", "list_price_minor", "description"}
	if !anyOf(changed, append(slices.Clone(seasonFields), shared...)) {
		return nil
	}
	variants, err := s.st.listVariants(ctx, tx, before.ID, false)
	if err != nil {
		return err
	}
	for _, v := range variants {
		nv := v
		nv.CategoryID, nv.Type, nv.UOM, nv.TaxRateBP, nv.Tracking = after.CategoryID, after.Type, after.UOM, after.TaxRateBP, after.Tracking
		nv.IsSeasonal, nv.ActiveMonths = after.IsSeasonal, slices.Clone(after.ActiveMonths)
		nv.OffSeasonPriceMinor, nv.OffSeasonBehavior = after.OffSeasonPriceMinor, after.OffSeasonBehavior
		if v.Description == before.Description {
			nv.Description = after.Description
		}
		if v.ListPriceMinor == before.ListPriceMinor {
			nv.ListPriceMinor = after.ListPriceMinor
		}
		vchanged := changedFields(v, nv)
		if len(vchanged) == 0 {
			continue
		}
		nv.UpdatedAt = after.UpdatedAt
		if err := s.st.updateProduct(ctx, tx, nv, 0); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtProductUpdated, nv.ID.String(), productEvt(nv, vchanged)); err != nil {
			return err
		}
		if anyOf(vchanged, seasonFields) { // quote caches are keyed by the variant actually sold
			if err := s.publishSeasonRuleChanged(ctx, tx, tenantID, nv); err != nil {
				return err
			}
		}
	}
	return nil
}

// priceRuleEvent is the payload of stock.price_rule.changed (event-catalog §3.4).
type priceRuleEvent struct {
	ProductID     *uuid.UUID `json:"product_id"`
	RuleID        uuid.UUID  `json:"rule_id"`
	Kind          string     `json:"kind"` // season | event
	EffectiveFrom *time.Time `json:"effective_from,omitempty"`
	EffectiveTo   *time.Time `json:"effective_to,omitempty"`
	Change        string     `json:"change"` // created | updated | deleted
	Scope         string     `json:"scope,omitempty"`
	CategoryID    *uuid.UUID `json:"category_id,omitempty"`
	Code          string     `json:"code,omitempty"`
	ActiveMonths  []int      `json:"active_months,omitempty"`
	// BranchIDs: the branches a branch-limited event or a branch price applies at (B7; kind "branch_price" is a
	// product's price at one branch).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

func (s *service) publishSeasonRuleChanged(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Product) error {
	pid := p.ID
	return s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, p.ID.String(), priceRuleEvent{ProductID: &pid, RuleID: p.ID,
		Kind: "season", Change: "updated", Scope: ScopeProduct, ActiveMonths: p.ActiveMonths})
}

// SetCodes replaces a product's live/chat codes.
func (s *service) SetCodes(ctx context.Context, tenantID, id uuid.UUID, codes []string) (ProductDetail, error) {
	if codes == nil {
		codes = []string{}
	}
	return s.UpdateProduct(ctx, tenantID, id, ProductPatch{Codes: &codes})
}

// ArchiveProduct archives (or restores) a product and its variants.
func (s *service) ArchiveProduct(ctx context.Context, tenantID, id uuid.UUID, archive bool) (Product, error) {
	var out Product
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProductForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		targets := []Product{p}
		if p.ParentID == nil {
			vs, err := s.st.listVariants(ctx, tx, id, true)
			if err != nil {
				return err
			}
			for _, v := range vs {
				if (v.ArchivedAt == nil) == archive { // archive: live variants; restore: archived ones
					targets = append(targets, v)
				}
			}
		} else if !archive {
			parent, err := s.st.getProduct(ctx, tx, *p.ParentID)
			if err != nil {
				return err
			}
			if parent.ArchivedAt != nil {
				return apperr.Unprocessable("parent_archived", "restore the template product first")
			}
		}
		now := s.now()
		for _, t := range targets {
			if (t.ArchivedAt != nil) == archive {
				continue
			}
			nt := t
			nt.UpdatedAt = now
			if archive {
				nt.ArchivedAt = &now
			} else {
				nt.ArchivedAt = nil
			}
			if err := s.st.updateProduct(ctx, tx, nt, 0); err != nil {
				return err
			}
			typ := EvtProductArchived
			if !archive {
				typ = EvtProductUpdated
			}
			if err := s.publish(ctx, tx, tenantID, typ, nt.ID.String(), productEvt(nt, []string{"archived_at"})); err != nil {
				return err
			}
		}
		action := "stock.product.archived"
		if !archive {
			action = "stock.product.restored"
		}
		if err := s.audit(ctx, tx, tenantID, action, "stock.product", id.String(), nil, map[string]any{"sku": p.SKU}); err != nil {
			return err
		}
		out, err = s.st.getProduct(ctx, tx, id)
		return err
	})
	return out, err
}

// ImportRow is one row of a bulk import result.
type ImportRow struct {
	Index  int        `json:"index"`
	SKU    string     `json:"sku"`
	ID     *uuid.UUID `json:"id,omitempty"`
	Status string     `json:"status"` // created | updated | skipped | error
	Error  *string    `json:"error,omitempty"`
	Code   string     `json:"code,omitempty"`
}

// ImportResult is POST /products/import.
type ImportResult struct {
	Created int         `json:"created"`
	Updated int         `json:"updated"`
	Skipped int         `json:"skipped"`
	Failed  int         `json:"failed"`
	Rows    []ImportRow `json:"rows"`
}

// ImportInput is POST /products/import.
type ImportInput struct {
	Products       []ProductInput `json:"products"`
	UpdateExisting bool           `json:"update_existing"`
	DryRun         bool           `json:"dry_run"`
}

// ImportProducts creates (or with UpdateExisting updates) products by SKU. Each row runs in its own savepoint:
// bad rows are reported without aborting the batch. DryRun validates and rolls everything back.
func (s *service) ImportProducts(ctx context.Context, tenantID uuid.UUID, in ImportInput) (ImportResult, error) {
	res := ImportResult{Rows: []ImportRow{}}
	if len(in.Products) == 0 {
		return res, apperr.Invalid("invalid import", apperr.Field("products", "required", "at least one product"))
	}
	if len(in.Products) > maxImportRows {
		return res, apperr.Invalid("invalid import", apperr.Field("products", "too_many", fmt.Sprintf("at most %d rows per import", maxImportRows)))
	}
	errDryRun := fmt.Errorf("dry run")
	cur, err := s.workspaceCurrency(ctx, tenantID)
	if err != nil {
		return res, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for i, row := range in.Products {
			r := ImportRow{Index: i, SKU: NormalizeSKU(row.SKU)}
			err := savepoint(ctx, tx, func(sp pgx.Tx) error {
				existing, err := s.st.productBySKU(ctx, sp, row.SKU)
				switch {
				case err == nil && !in.UpdateExisting:
					r.Status, r.ID = "skipped", &existing.ID
					return nil
				case err == nil:
					r.ID = &existing.ID
					return s.importUpdate(ctx, sp, tenantID, existing, row, &r)
				case !apperr.IsNotFound(err):
					return err
				}
				p, _, err := s.createProductTx(ctx, sp, tenantID, row, nil, cur, "")
				if err != nil {
					return err
				}
				r.Status, r.ID = "created", &p.ID
				return nil
			})
			if err != nil {
				e := apperr.From(err)
				msg := e.Message
				for _, fe := range e.Fields {
					msg += "; " + fe.Field + ": " + fe.Message
				}
				r.Status, r.Error, r.Code, r.ID = "error", &msg, e.Code, nil
			}
			switch r.Status {
			case "created":
				res.Created++
			case "updated":
				res.Updated++
			case "skipped":
				res.Skipped++
			default:
				res.Failed++
			}
			res.Rows = append(res.Rows, r)
		}
		if in.DryRun {
			return errDryRun
		}
		return s.audit(ctx, tx, tenantID, "stock.product.imported", "stock.product", "", nil,
			map[string]any{"created": res.Created, "updated": res.Updated, "skipped": res.Skipped, "failed": res.Failed})
	})
	if err == errDryRun {
		err = nil
	}
	return res, err
}

func (s *service) importUpdate(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, existing Product, row ProductInput, r *ImportRow) error {
	patch := ProductPatch{Name: strPtrIf(row.Name), NameBN: row.NameBN, Description: row.Description, Type: row.Type, UOM: row.UOM,
		ListPriceMinor: row.ListPriceMinor, TaxRateBP: row.TaxRateBP, Barcode: row.Barcode, Tracking: row.Tracking,
		IsSeasonal: row.IsSeasonal, OffSeasonPriceMinor: row.OffSeasonPriceMinor, OffSeasonBehavior: row.OffSeasonBehavior}
	if row.Attributes != nil {
		patch.Attributes = &row.Attributes
	}
	if row.Images != nil {
		patch.Images = &row.Images
	}
	if row.Codes != nil {
		patch.Codes = &row.Codes
	}
	if row.ActiveMonths != nil {
		patch.ActiveMonths = &row.ActiveMonths
	}
	cat, err := s.resolveCategory(ctx, tx, row.CategoryID, row.CategoryCode)
	if err != nil {
		return err
	}
	patch.CategoryID = cat
	// same path as PATCH /products/{id}: stock guard, variant propagation, season events, embeddings, audit
	locked, err := s.st.getProductForUpdate(ctx, tx, existing.ID)
	if err != nil {
		return err
	}
	changed, err := s.updateProductTx(ctx, tx, tenantID, locked, patch)
	if err != nil {
		return err
	}
	r.Status = "updated"
	if len(changed) == 0 {
		r.Status = "skipped"
	}
	return nil
}

func strPtrIf(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// Lookup resolves a live/chat code, barcode or SKU.
func (s *service) Lookup(ctx context.Context, tenantID uuid.UUID, code string) (Product, error) {
	if strings.TrimSpace(code) == "" {
		return Product{}, apperr.Invalid("invalid lookup", apperr.Field("code", "required", "code is required"))
	}
	var p Product
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, err = s.st.productByCode(ctx, tx, code)
		return err
	})
	return p, err
}

// ByBarcode resolves a barcode exactly.
func (s *service) ByBarcode(ctx context.Context, tenantID uuid.UUID, barcode string) (Product, error) {
	var p Product
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, err = s.st.productByBarcode(ctx, tx, barcode)
		return err
	})
	return p, err
}

// ---------------------------------------------------------------------------
// pricing
// ---------------------------------------------------------------------------

// quoteHorizon bounds how far ahead upcoming events are loaded for Quote.ValidUntil.
const quoteHorizon = 400 * 24 * time.Hour

func toPricing(p Product, parents map[uuid.UUID]*uuid.UUID) pricingProduct {
	return pricingProduct{ID: p.ID, ParentID: p.ParentID, CategoryPath: categoryPath(parents, p.CategoryID),
		ListPriceMinor: p.ListPriceMinor, OffSeasonPriceMinor: p.OffSeasonPriceMinor, Currency: p.Currency,
		IsSeasonal: p.IsSeasonal, ActiveMonths: p.ActiveMonths, OffSeasonBehavior: p.OffSeasonBehavior, Archived: p.ArchivedAt != nil}
}

// quoteTx prices p at `at`, for branch when it is set (B7: the caller resolved it through pricingBranch, so it is nil
// while branch pricing is off).
func (s *service) quoteTx(ctx context.Context, tx pgx.Tx, cfg Settings, p Product, branch *uuid.UUID, at time.Time) (contracts.Quote, error) {
	parents, err := s.st.categoryParents(ctx, tx)
	if err != nil {
		return contracts.Quote{}, err
	}
	pp := toPricing(p, parents)
	evs, err := s.st.eventsForProduct(ctx, tx, p.ID, p.ParentID, pp.CategoryPath, at, quoteHorizon)
	if err != nil {
		return contracts.Quote{}, err
	}
	var bp *int64
	if branch != nil {
		prices, err := s.st.branchPriceMap(ctx, tx, *branch, []uuid.UUID{p.ID})
		if err != nil {
			return contracts.Quote{}, err
		}
		bp = branchPriceIn(prices, p)
	}
	return computeBranchQuote(pp, branch, bp, evs, at, cfg.location(), cfg.EventPriceRoundingMinor), nil
}

// QuotePrice prices a product at `at` (zero = now), for a branch when branchID is set and branch pricing is on (B7:
// the branch's price and the events limited to it; nil = the workspace's prices, as every online channel sees them).
func (s *service) QuotePrice(ctx context.Context, tenantID, productID uuid.UUID, branchID *uuid.UUID, at time.Time) (contracts.Quote, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.Quote{}, err
	}
	if at.IsZero() {
		at = s.now()
	}
	branch := s.pricingBranch(ctx, tenantID, branchID)
	var q contracts.Quote
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, productID)
		if err != nil {
			return err
		}
		q, err = s.quoteTx(ctx, tx, cfg, p, branch, at)
		return err
	})
	return q, err
}

// quoteMany prices many products at once (one events + categories load), for branch when it is set (resolved
// through pricingBranch).
func (s *service) quoteMany(ctx context.Context, tx pgx.Tx, cfg Settings, ps []Product, branch *uuid.UUID, at time.Time) (map[uuid.UUID]contracts.Quote, error) {
	out := make(map[uuid.UUID]contracts.Quote, len(ps))
	if len(ps) == 0 {
		return out, nil
	}
	parents, err := s.st.categoryParents(ctx, tx)
	if err != nil {
		return nil, err
	}
	evs, err := s.st.eventsInWindow(ctx, tx, at, at.Add(quoteHorizon))
	if err != nil {
		return nil, err
	}
	var prices map[uuid.UUID]BranchPrice
	if branch != nil {
		ids := make([]uuid.UUID, len(ps))
		for i, p := range ps {
			ids[i] = p.ID
		}
		if prices, err = s.st.branchPriceMap(ctx, tx, *branch, ids); err != nil {
			return nil, err
		}
	}
	loc := cfg.location()
	for _, p := range ps {
		out[p.ID] = computeBranchQuote(toPricing(p, parents), branch, branchPriceIn(prices, p), evs, at, loc, cfg.EventPriceRoundingMinor)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// price events
// ---------------------------------------------------------------------------

// ListPriceEvents lists price events; a branch-scoped caller (or ?branch_id) sees the workspace-wide ones and those
// limited to their branches (B7).
func (s *service) ListPriceEvents(ctx context.Context, tenantID uuid.UUID, f PriceEventFilter) ([]PriceEvent, error) {
	var out []PriceEvent
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil {
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listPriceEvents(ctx, tx, f)
		return err
	})
	return out, err
}

func (s *service) GetPriceEvent(ctx context.Context, tenantID, id uuid.UUID) (PriceEvent, error) {
	var out PriceEvent
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getPriceEvent(ctx, tx, id)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, checkEventScope(ctx, out, false)
}

func priceEvt(e PriceEvent, change string) priceRuleEvent {
	from, to := e.StartsAt, e.EndsAt
	return priceRuleEvent{ProductID: e.ProductID, RuleID: e.ID, Kind: "event", EffectiveFrom: &from, EffectiveTo: &to,
		Change: change, Scope: e.Scope, CategoryID: e.CategoryID, Code: e.Code, BranchIDs: e.BranchIDs}
}

func (s *service) CreatePriceEvent(ctx context.Context, tenantID uuid.UUID, in PriceEventInput) (PriceEvent, error) {
	now := s.now()
	e := PriceEvent{ID: newID(), Code: strings.ToLower(strings.TrimSpace(in.Code)), Name: strings.TrimSpace(in.Name),
		NameBN: strings.TrimSpace(in.NameBN), Kind: strings.ToLower(strings.TrimSpace(in.Kind)), StartsAt: in.StartsAt.UTC(),
		EndsAt: in.EndsAt.UTC(), PriceMinor: in.PriceMinor, PercentOffBPS: in.PercentOffBPS,
		Currency: strings.ToUpper(strings.TrimSpace(in.Currency)), Scope: strings.ToLower(strings.TrimSpace(in.Scope)),
		ProductID: in.ProductID, CategoryID: in.CategoryID, BranchIDs: normalizeBranchIDs(in.BranchIDs), Priority: in.Priority,
		Version: 1, CreatedAt: now, UpdatedAt: now}
	// an event without a currency is in the workspace's, or in its product's when it targets one: a fixed price in
	// another currency never applies (bestEvent), so a defaulted BDT silently did nothing for AUD products (BUG-0490)
	defaultCur := e.Currency == ""
	if defaultCur {
		cur, err := s.workspaceCurrency(ctx, tenantID)
		if err != nil {
			return PriceEvent{}, err
		}
		e.Currency = cur
	}
	if e.Scope == "" {
		switch {
		case e.ProductID != nil:
			e.Scope = ScopeProduct
		case e.CategoryID != nil:
			e.Scope = ScopeCategory
		default:
			e.Scope = ScopeAll
		}
	}
	if fes := validatePriceEvent(e); len(fes) > 0 {
		return e, apperr.Invalid("invalid price event", fes...)
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if e.ProductID != nil {
			p, err := s.st.getProduct(ctx, tx, *e.ProductID)
			if err != nil {
				return err
			}
			if defaultCur {
				e.Currency = p.Currency
			}
		}
		if e.CategoryID != nil {
			if _, err := s.st.getCategory(ctx, tx, *e.CategoryID); err != nil {
				return err
			}
		}
		if err := s.checkEventBranches(ctx, tx, tenantID, e); err != nil { // B7
			return err
		}
		if err := s.st.insertPriceEvent(ctx, tx, tenantID, e); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "created")); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.price_event.created", "stock.price_event", e.ID.String(), nil, e)
	})
	return e, err
}

func (s *service) UpdatePriceEvent(ctx context.Context, tenantID, id uuid.UUID, p PriceEventPatch) (PriceEvent, error) {
	var out PriceEvent
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getPriceEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.ArchivedAt != nil {
			return apperr.Unprocessable("price_event_deleted", "the price event was deleted")
		}
		if err := checkEventScope(ctx, before, true); err != nil { // B7: the caller's branches only
			return err
		}
		e := before
		if p.Name != nil {
			e.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBN != nil {
			e.NameBN = strings.TrimSpace(*p.NameBN)
		}
		if p.Kind != nil {
			e.Kind = strings.ToLower(strings.TrimSpace(*p.Kind))
		}
		if p.StartsAt != nil {
			e.StartsAt = p.StartsAt.UTC()
		}
		if p.EndsAt != nil {
			e.EndsAt = p.EndsAt.UTC()
		}
		if p.PriceMinor != nil {
			e.PriceMinor, e.PercentOffBPS = p.PriceMinor, nil
		}
		if p.PercentOffBPS != nil {
			e.PercentOffBPS, e.PriceMinor = p.PercentOffBPS, nil
		}
		if p.Priority != nil {
			e.Priority = *p.Priority
		}
		if p.BranchIDs != nil {
			e.BranchIDs = normalizeBranchIDs(*p.BranchIDs)
		}
		if fes := validatePriceEvent(e); len(fes) > 0 {
			return apperr.Invalid("invalid price event", fes...)
		}
		// the branches, the dates or the priority may have changed: the overlap of a branch-limited event is checked
		// again (a workspace-wide one is the EXCLUDE constraint's); an edit that keeps the branches as they were never
		// needs the flag, so a branch promotion can still be renamed or ended while branch pricing is off
		switch {
		case p.BranchIDs != nil:
			if err := s.checkEventBranches(ctx, tx, tenantID, e); err != nil {
				return err
			}
		case len(e.BranchIDs) > 0:
			if err := s.checkBranchOverlap(ctx, tx, tenantID, e); err != nil {
				return err
			}
		}
		e.UpdatedAt = s.now()
		expect := 0
		if p.Version != nil {
			expect = *p.Version
		}
		if err := s.st.updatePriceEvent(ctx, tx, e, expect); err != nil {
			return err
		}
		e.Version = before.Version + 1
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "updated")); err != nil {
			return err
		}
		out = e
		return s.audit(ctx, tx, tenantID, "stock.price_event.updated", "stock.price_event", e.ID.String(), before, e)
	})
	return out, err
}

func (s *service) DeletePriceEvent(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		e, err := s.st.getPriceEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if e.ArchivedAt != nil {
			return nil
		}
		if err := checkEventScope(ctx, e, true); err != nil { // B7
			return err
		}
		now := s.now()
		e.ArchivedAt, e.UpdatedAt = &now, now
		if err := s.st.updatePriceEvent(ctx, tx, e, 0); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, e.ID.String(), priceEvt(e, "deleted")); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.price_event.deleted", "stock.price_event", e.ID.String(), e, nil)
	})
}
