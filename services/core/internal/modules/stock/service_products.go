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

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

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
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Product, error) {
		return s.st.getProduct(ctx, tx, id)
	})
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
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Product, error) {
		return s.st.listProducts(ctx, tx, f, after, limit)
	})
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
