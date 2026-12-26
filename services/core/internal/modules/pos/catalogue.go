package pos

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// The till's offline catalogue (GET /v1/pos/registers/{id}/catalogue; public beta B4, pos.md §5). The POS app keeps
// the register's catalogue in IndexedDB: a full sync first (no updated_since), then, with updated_since = the as_of of
// the last complete sync, only the products changed since and the products whose stock at the register's warehouse
// moved since. A price event written, begun or ended since turns a delta into a full sync (full: true), because it
// moves prices without touching the product rows. as_of lags the server's clock by feedOverlap, so a product written
// by a transaction still in flight when a sync starts is sent again next time rather than missed. Every item carries
// its price as sales prices it now, the VAT rate sales applies and what the warehouse has available; the pricing terms
// (VAT inclusive, rounding) let the app compute a sale's totals offline exactly as sales will.

// feedOverlap is how far as_of lags the clock (in-flight writes are fetched again on the next sync, never missed).
const feedOverlap = 2 * time.Minute

// Catalogue is one page of the register's catalogue.
type Catalogue struct {
	RegisterID  uuid.UUID `json:"register_id"`
	BranchID    uuid.UUID `json:"branch_id"`
	WarehouseID uuid.UUID `json:"warehouse_id"`
	Currency    string    `json:"currency"`
	// AsOf is the updated_since of the next sync, once every page of this one is in (next_cursor null).
	AsOf time.Time `json:"as_of"`
	// Full: the pages hold the whole sellable catalogue; the app replaces what it holds. false: a delta.
	Full    bool                   `json:"full"`
	Pricing contracts.PricingTerms `json:"pricing"`
	// MaxOfflineHours is how long the till may keep a sale before the server refuses it (pos setting): the app warns
	// before its queue gets that old.
	MaxOfflineHours int             `json:"max_offline_hours"`
	Data            []CatalogueItem `json:"data"`
	// Stock is the availability of products whose stock moved but whose row did not (first page of a delta only).
	Stock      []CatalogueStock `json:"stock"`
	NextCursor *string          `json:"next_cursor"`
}

// CatalogueItem is a product as the till sells it.
type CatalogueItem struct {
	ProductID  uuid.UUID         `json:"product_id"`
	ParentID   *uuid.UUID        `json:"parent_id"`
	SKU        string            `json:"sku"`
	Barcode    string            `json:"barcode"`
	Codes      []string          `json:"codes"`
	Name       string            `json:"name"`
	NameBN     string            `json:"name_bn"`
	Attributes map[string]string `json:"attributes"`
	Unit       string            `json:"unit"`
	Type       string            `json:"type"` // stockable (availability enforced), consumable, service
	Tracked    bool              `json:"tracked"`
	// Sellable: the till can ring it up now (live, not a template with variants, on sale now, not a pre-order). A delta
	// carries unsellable products so the till drops them.
	Sellable       bool       `json:"sellable"`
	PriceMinor     int64      `json:"price_minor"` // the catalogue's price now (what the order will be priced at)
	ListPriceMinor int64      `json:"list_price_minor"`
	Rule           string     `json:"rule"`
	EventName      string     `json:"event_name"`
	ValidUntil     *time.Time `json:"valid_until"` // the price changes then: sync again after it
	TaxRateBP      int64      `json:"tax_rate_bp"` // the rate sales applies (the workspace's default when the product names none)
	Available      qty.Qty    `json:"available"`   // at the register's warehouse, as last synced
	UpdatedAt      time.Time  `json:"updated_at"`
}

// CatalogueStock is the availability of one product.
type CatalogueStock struct {
	ProductID uuid.UUID `json:"product_id"`
	Available qty.Qty   `json:"available"`
}

type feedCursor struct {
	Since *time.Time `json:"s,omitempty"`
	AsOf  time.Time  `json:"a"`
	Full  bool       `json:"f"`
	After time.Time  `json:"u"`
	ID    uuid.UUID  `json:"i"`
}

func (c feedCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (feedCursor, error) {
	var c feedCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil || c.AsOf.IsZero() {
		return feedCursor{}, apperr.Invalid("invalid cursor", apperr.Field("cursor", "invalid", "the next_cursor of the previous page"))
	}
	return c, nil
}

func (s *service) catalogue(ctx context.Context, tenantID, registerID uuid.UUID, since *time.Time, cursor string, limit int) (Catalogue, error) {
	reg, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Register, error) {
		return s.st.getRegister(ctx, tx, registerID, false)
	})
	if err != nil {
		return Catalogue{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(reg.BranchID); err != nil {
		return Catalogue{}, err
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return Catalogue{}, unavailable("owlERP Stock (catalogue)")
	}
	feed, ok := cat.(contracts.CatalogFeed)
	if !ok {
		return Catalogue{}, unavailable("owlERP Stock (catalogue feed)")
	}
	cp, err := ports.Get[contracts.CounterPricing](s.d.Ports)
	if err != nil {
		return Catalogue{}, unavailable("owlKEEPER Sales (pricing)")
	}
	terms, err := cp.PricingTerms(ctx, tenantID)
	if err != nil {
		return Catalogue{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Catalogue{}, err
	}
	now := s.now()
	c := feedCursor{Since: since, AsOf: now.Add(-feedOverlap), Full: since == nil}
	if cursor != "" {
		if c, err = decodeCursor(cursor); err != nil {
			return Catalogue{}, err
		}
	}
	// the register's branch prices the till (stock B7: its branch prices and promotions; the counter order sales records
	// is priced at the same branch)
	branch := reg.BranchID
	req := contracts.CatalogChangesRequest{WarehouseID: reg.WarehouseID, BranchID: &branch, At: now, AfterUpdatedAt: c.After, AfterID: c.ID,
		Limit: limit}
	if !c.Full {
		req.Since = c.Since
	}
	page, err := feed.CatalogChanges(ctx, tenantID, req)
	if err != nil {
		return Catalogue{}, err
	}
	if !c.Full && cursor == "" && page.PricingChanged { // prices moved without the rows: everything again
		c.Full, req.Since = true, nil
		if page, err = feed.CatalogChanges(ctx, tenantID, req); err != nil {
			return Catalogue{}, err
		}
	}
	out := Catalogue{RegisterID: reg.ID, BranchID: reg.BranchID, WarehouseID: reg.WarehouseID, Currency: s.currency(ctx, tenantID), AsOf: c.AsOf,
		Full: c.Full, Pricing: terms, MaxOfflineHours: cfg.MaxOfflineHours, Data: make([]CatalogueItem, 0, len(page.Items)), Stock: []CatalogueStock{}}
	for _, it := range page.Items {
		p, q := it.Product, it.Quote
		codes := p.Codes
		if codes == nil {
			codes = []string{}
		}
		attrs := p.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		out.Data = append(out.Data, CatalogueItem{ProductID: p.ID, ParentID: p.ParentID, SKU: p.SKU, Barcode: p.Barcode, Codes: codes, Name: p.Name,
			NameBN: p.NameBN, Attributes: attrs, Unit: p.Unit, Type: p.Type, Tracked: p.Tracked,
			Sellable: it.Sellable && q.Available && !q.PreOrder, PriceMinor: q.Price.Minor, ListPriceMinor: q.ListPrice.Minor, Rule: q.Rule,
			EventName: q.EventName, ValidUntil: q.ValidUntil, TaxRateBP: terms.EffectiveRateBP(p.TaxRateBP), Available: it.Available,
			UpdatedAt: it.UpdatedAt})
	}
	for id, a := range page.Stock {
		out.Stock = append(out.Stock, CatalogueStock{ProductID: id, Available: a})
	}
	slices.SortFunc(out.Stock, func(a, b CatalogueStock) int { return strings.Compare(a.ProductID.String(), b.ProductID.String()) })
	if page.More && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		next := feedCursor{Since: c.Since, AsOf: c.AsOf, Full: c.Full, After: last.UpdatedAt, ID: last.Product.ID}.encode()
		out.NextCursor = &next
	}
	return out, nil
}
