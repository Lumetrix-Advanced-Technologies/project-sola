// Owned by module stock. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// OffSeasonBehavior is one of the off-season behaviours (PRD seasonal catalog) below.
type OffSeasonBehavior = string

// Off-season behaviours (PRD seasonal catalog).
const (
	OffSeasonHide     OffSeasonBehavior = "hide"             // not sellable out of season
	OffSeasonPrice    OffSeasonBehavior = "off_season_price" // sell at the off-season price
	OffSeasonPreOrder OffSeasonBehavior = "pre_order"        // accept pre-orders for next season
)

// OffSeasonShowPrice is accepted as an input alias of OffSeasonPrice (stock API / imports);
// stock always stores and returns OffSeasonPrice.
const OffSeasonShowPrice = "show_off_price"

// ProductType is one of the constants below.
type ProductType = string

// Product types (Product.Type). Product.Tracked is true for stockable AND consumable products: their stock moves
// are recorded, so reserve and commit them like any other line (cost of goods); availability is enforced only for
// stockable ones. Services are never tracked.
const (
	ProductStockable  ProductType = "stockable"
	ProductConsumable ProductType = "consumable" // moves are recorded but availability is never enforced
	ProductService    ProductType = "service"    // no stock at all
)

// Quote rules (Quote.Rule): "base", "season", "off_season", "pre_order",
// or "event:<code>" for an event overlay (e.g. "event:eid_2027").
const (
	RuleBase      = "base"
	RuleSeason    = "season"
	RuleOffSeason = "off_season"
	RulePreOrder  = "pre_order"
	RuleEventPfx  = "event:"
)

// Product is a sellable catalog item.
type Product struct {
	ID          uuid.UUID         `json:"id"`
	SKU         string            `json:"sku"`
	Code        string            `json:"code,omitempty"` // short code customers type in chat / live comments ("P-102")
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Category    string            `json:"category,omitempty"`
	Unit        string            `json:"unit"` // "pcs", "kg", ...
	Images      []string          `json:"images,omitempty"`
	BasePrice   money.Amount      `json:"base_price"`
	TaxRateBP   int64             `json:"tax_rate_bp"`
	Tracked     bool              `json:"tracked"` // stock-tracked (false for services)
	Active      bool              `json:"active"`
	Attributes  map[string]string `json:"attributes,omitempty"` // size, color, fabric...
	// SeasonMonths are the active months (1–12); empty = all year.
	SeasonMonths      []int  `json:"season_months,omitempty"`
	OffSeasonBehavior string `json:"off_season_behavior,omitempty"`
	TryOnURL          string `json:"try_on_url,omitempty"` // owletly try asset, if any

	// Added by stock (additive; zero values are safe for older consumers).
	NameBN         string        `json:"name_bn,omitempty"`     // Bangla display name
	Type           string        `json:"type,omitempty"`        // ProductStockable | ProductConsumable | ProductService
	CategoryID     *uuid.UUID    `json:"category_id,omitempty"` // stock category
	ParentID       *uuid.UUID    `json:"parent_id,omitempty"`   // set on variants: the template product
	VariantCount   int           `json:"variant_count,omitempty"`
	Codes          []string      `json:"codes,omitempty"` // every live/chat code; Code is the first one
	Barcode        string        `json:"barcode,omitempty"`
	OffSeasonPrice *money.Amount `json:"off_season_price,omitempty"`
}

// Quote is the price of a product at an instant (seasonal/event/off-season logic).
type Quote struct {
	ProductID  uuid.UUID    `json:"product_id"`
	Price      money.Amount `json:"price"`
	Rule       string       `json:"rule" ts:"QuoteRule"`
	Available  bool         `json:"available"` // sellable now (in season or allowed off season, and active)
	PreOrder   bool         `json:"pre_order"` // sellable only as a pre-order
	ValidUntil *time.Time   `json:"valid_until,omitempty"`
	At         time.Time    `json:"at"`

	// Added by stock (additive).
	ListPrice money.Amount `json:"list_price"`           // regular price (for "was ৳X" displays)
	Detail    string       `json:"detail,omitempty"`     // human explanation, e.g. "Eid ul-Fitr 2027: 20% off"
	EventName string       `json:"event_name,omitempty"` // display name of the applied price event
	// BranchID is the branch the quote was priced for (BranchQuoter, public beta B7): its branch price and the events
	// limited to it applied. nil = the workspace's prices (QuotePrice, or branch pricing switched off).
	BranchID *uuid.UUID `json:"branch_id,omitempty"`
}

// ErrProductNotFound is the sentinel for unknown products (404).
var ErrProductNotFound = apperr.NotFound("product", nil)

// ErrVariantRequired is returned when stock is requested for a template product
// that has variants (reserve the size/colour variant instead) (422).
var ErrVariantRequired = apperr.Unprocessable("variant_required", "product has variants; choose a variant")

// Catalog is provided by stock.
type Catalog interface {
	GetProduct(ctx context.Context, tenantID, productID uuid.UUID) (Product, error)
	GetProductBySKU(ctx context.Context, tenantID uuid.UUID, sku string) (Product, error)
	// SearchProducts matches name/sku/code (trigram); limit <= 0 means 20. An empty q browses the
	// sellable catalog (standalone products and variants, not templates with variants) in SKU order.
	SearchProducts(ctx context.Context, tenantID uuid.UUID, q string, limit int) ([]Product, error)
	// QuotePrice applies seasonal pricing, event overlays and off-season behaviour at `at`
	// (business date in the tenant's timezone, Asia/Dhaka by default).
	QuotePrice(ctx context.Context, tenantID, productID uuid.UUID, at time.Time) (Quote, error)

	// Added by stock (additive).

	// GetProductByCode resolves a live/chat code ("A12", case-insensitive) or, failing that, a barcode.
	GetProductByCode(ctx context.Context, tenantID uuid.UUID, code string) (Product, error)
	// ListVariants returns the active variants of a template product (empty for standalone products).
	ListVariants(ctx context.Context, tenantID, productID uuid.UUID) ([]Product, error)
	// UnitCost is the product's moving-average unit cost (COGS / margin snapshots on order lines).
	UnitCost(ctx context.Context, tenantID, productID uuid.UUID) (money.Amount, error)

	// CreateProduct creates a stockable product (a channel listing imported into owletly, connect's catalog pull
	// with catalog_source "channel"); SKU must be unique (409 sku_taken). Added 2026-12-04 by stock (additive).
	CreateProduct(ctx context.Context, tenantID uuid.UUID, in NewProduct) (Product, error)
}

// BranchQuoter is implemented by stock's Catalog (optional: callers type-assert the Catalog port, or use QuoteAt, so
// Catalog fakes keep compiling). It prices a product for one branch (public beta, track B7; flag
// stock.branch_pricing): the branch's price overrides the product's list price there, and price events limited to
// branches apply only to quotes for one of them. Sales passes the order's branch for counter sales and orders keyed
// in for a branch, the POS its register's branch; online channels call QuotePrice and never see a branch price.
// Added 2026-12-25 by stock (additive).
type BranchQuoter interface {
	// QuoteBranchPrice is QuotePrice at branchID (nil = QuotePrice). With the flag off the branch is ignored.
	QuoteBranchPrice(ctx context.Context, tenantID, productID uuid.UUID, branchID *uuid.UUID, at time.Time) (Quote, error)
}

// QuoteAt prices a product for a branch when the catalog can (BranchQuoter) and branchID is set, else as QuotePrice.
func QuoteAt(ctx context.Context, cat Catalog, tenantID, productID uuid.UUID, branchID *uuid.UUID, at time.Time) (Quote, error) {
	if bq, ok := cat.(BranchQuoter); ok && branchID != nil {
		return bq.QuoteBranchPrice(ctx, tenantID, productID, branchID, at)
	}
	return cat.QuotePrice(ctx, tenantID, productID, at)
}

// NewProduct is a product to create through Catalog.CreateProduct (stockable, tracked, active).
type NewProduct struct {
	SKU         string            `json:"sku"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Barcode     string            `json:"barcode,omitempty"`
	Images      []string          `json:"images,omitempty"` // https URLs
	BasePrice   money.Amount      `json:"base_price"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}
