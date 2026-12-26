package stock

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is the stock module id (schema, URL prefix, event prefix).
const ModuleID = "stock"

// Permissions.
const (
	PermRead          = "stock.read"
	PermProductManage = "stock.product.manage"
	PermPricingManage = "stock.pricing.manage"
	PermMoveManage    = "stock.move.manage"
	PermPurchase      = "stock.purchase.manage"
	// PermBranchPrice sets a product's price at a branch and writes the price events limited to branches (B7): what a
	// branch manager holds (stock.*, within their branches) while the workspace's prices and workspace-wide price
	// events stay stock.pricing.manage, which rbac denies them.
	PermBranchPrice = "stock.branch_price.manage"
)

// Flags.
const (
	FlagLotsSerials    = "stock.lots_serials"
	FlagPurchaseOrders = "stock.purchase_orders"
	FlagVectorSearch   = "stock.vector_search"
	FlagTransfers      = "stock.branch_transfers" // public beta B6: transfers between branches through transit
	FlagBranchPricing  = "stock.branch_pricing"   // public beta B7: branch prices and branch-limited price events
)

// Actions.
const (
	ActionExpireReservations = "stock.expire_reservations"
	ActionReindexEmbeddings  = "stock.reindex_embeddings"
	ActionRunReorderRules    = "stock.run_reorder_rules"
	ActionRecomputeQuants    = "stock.recompute_quants"
	ActionRunSeasonAlerts    = "stock.run_season_alerts"
	ActionRunTick            = "stock.run_tick"
	ActionProvision          = "stock.provision_tenant"
)

// Job kinds.
const (
	JobExpireReservation = "stock.expire_reservation" // one per reservation with a TTL, run at expires_at
	JobTenantTick        = "stock.tenant_tick"        // per-tenant periodic sweep (expiry, reorder, season alerts)
	JobRunReorder        = "stock.reorder_check"      // debounced per tenant after stock-decreasing operations
	JobEmbedProduct      = "stock.embed_product"      // (re)compute a product embedding
)

// Event types (kb/architecture/event-catalog.md §3.4).
const (
	EvtProductCreated     = "stock.product.created"
	EvtProductUpdated     = "stock.product.updated"
	EvtProductArchived    = "stock.product.archived"
	EvtPriceRuleChanged   = "stock.price_rule.changed"
	EvtReservationCreated = "stock.reservation.created"
	EvtReservationCommit  = "stock.reservation.committed"
	EvtReservationRelease = "stock.reservation.released"
	EvtReservationExpired = "stock.reservation.expired"
	EvtMoveCompleted      = "stock.move.completed"
	EvtReorderTriggered   = "stock.reorder.triggered"
	EvtPOCreated          = "stock.purchase_order.created"
	EvtPOReceived         = "stock.purchase_order.received"
	EvtSeasonStarting     = "stock.season.starting"
	EvtBranchCreated      = "stock.branch.created"
	EvtBranchUpdated      = "stock.branch.updated"
	EvtTransferDispatched = "stock.transfer.dispatched"
	EvtTransferReceived   = "stock.transfer.received"
)

// Tracking is one of the product types / tracking / off-season behaviours below.
type Tracking = string

// Product types / tracking / off-season behaviours.
const (
	TypeStockable  = contracts.ProductStockable
	TypeConsumable = contracts.ProductConsumable
	TypeService    = contracts.ProductService

	TrackNone   Tracking = "none"
	TrackLot    Tracking = "lot"
	TrackSerial Tracking = "serial"
)

// LocationKind is one of the location kinds below.
type LocationKind = string

// Location kinds.
const (
	LocInternal LocationKind = "internal"
	LocCustomer LocationKind = "customer"
	LocSupplier LocationKind = "supplier"
	LocTransit  LocationKind = "transit"
	LocLoss     LocationKind = "loss"
	LocVirtual  LocationKind = "virtual"
)

// Tenant-level (warehouse-less) location codes, created lazily per tenant.
const (
	LocCodeCustomers  = "PARTNER/CUSTOMERS"
	LocCodeVendors    = "PARTNER/VENDORS"
	LocCodeAdjustment = "VIRTUAL/ADJUSTMENT"
	LocCodeScrap      = "VIRTUAL/SCRAP"
	LocCodeTransit    = "VIRTUAL/TRANSIT"
)

// OperationKind is one of the constants below.
type OperationKind = string

// Operation kinds (stock.move.completed "kind").
const (
	OpReceipt    OperationKind = "receipt"
	OpOutgoing   OperationKind = "outgoing"
	OpReturn     OperationKind = "return"
	OpAdjustment OperationKind = "adjustment"
	OpTransfer   OperationKind = "transfer"
	OpWriteOff   OperationKind = "write_off"
)

// States.
const (
	StateDraft     = "draft"
	StateReserved  = "reserved"
	StateDone      = "done"
	StateCancelled = "cancelled"

	POStateDraft     = contracts.POStateDraft // the PO states are the contract's (contracts.PurchaseOrders)
	POStateSent      = contracts.POStateSent
	POStateReceived  = contracts.POStateReceived
	POStateCancelled = contracts.POStateCancelled
)

// PriceEventScope is one of the constants below.
type PriceEventScope = string

// PriceEventKind is one of the price event kinds / scopes below.
type PriceEventKind = string

// Price event kinds / scopes.
const (
	EventFestival PriceEventKind = "festival"
	EventFlash    PriceEventKind = "flash"
	EventSeason   PriceEventKind = "season"

	ScopeProduct  PriceEventScope = "product"
	ScopeCategory PriceEventScope = "category"
	ScopeAll      PriceEventScope = "all"
)

// Limits (validation; not tunables).
const (
	maxReserveLines = 100
	maxImportRows   = 500
	maxCodes        = 10
	maxImages       = 12
	maxVariants     = 100
	maxOpLines      = 200
	// maxEventBranches bounds a price event's branch_ids (B7).
	maxEventBranches = 100
	// maxTransferLines bounds a transfer (B6).
	maxTransferLines = 200
)

// Settings is the decoded effective settings of the module (manifest schema in module.go).
type Settings struct {
	DefaultWarehouseCode    string  `json:"default_warehouse_code" pattern:"^[A-Z0-9][A-Z0-9_-]{0,31}$" default:"MAIN" doc:"Warehouse used when a reservation, PO or reorder rule names none (and created on tenant provisioning)."`
	ReservationTTLMinutes   int     `json:"reservation_ttl_minutes" min:"0" max:"10080" default:"30" doc:"Hold time for reservations that ask for the default TTL (live-stream locks, carts). 0 = no expiry."`
	AllowNegativeStock      bool    `json:"allow_negative_stock" default:"false" doc:"Allow moves and reservations beyond on-hand stock (quants may go negative)."`
	LowStockThreshold       float64 `json:"low_stock_threshold" min:"0" max:"1000000" default:"5" doc:"Available quantity under which products WITHOUT a reorder rule raise stock.reorder.triggered. 0 = off."`
	SeasonAlertDaysBefore   int     `json:"season_alert_days_before" min:"0" max:"120" default:"14" doc:"Days before a seasonal product's season starts to publish stock.season.starting (re-engagement)."`
	PricingTimezone         string  `json:"pricing_timezone" min:"1" max:"64" default:"Asia/Dhaka" doc:"IANA time zone for season months and business dates (unknown zones fall back to Asia/Dhaka)."`
	SearchVectorWeight      float64 `json:"search_vector_weight" min:"0" max:"1" default:"0.5" doc:"Weight of embedding (cosine) similarity in hybrid search; trigram gets 1 − w."`
	SearchMinSimilarity     float64 `json:"search_min_similarity" min:"0" max:"1" default:"0.15" doc:"Minimum trigram score for a search hit."`
	SearchVectorMinSim      float64 `json:"search_vector_min_similarity" min:"0" max:"1" default:"0.3" doc:"Minimum cosine similarity for a vector-only search hit."`
	EventPriceRoundingMinor int64   `json:"event_price_rounding_minor" min:"1" max:"100000" default:"100" doc:"Percent-off event prices are rounded (half away from zero) to this many minor units (100 = ৳1)."`
	TickIntervalMinutes     int     `json:"tick_interval_minutes" min:"5" max:"1440" default:"60" doc:"How often the per-tenant sweep runs (overdue reservations, reorder rules, season alerts)."`
	AutoReturnOnRefusal     bool    `json:"auto_return_on_refusal" default:"true" doc:"Book dispatched goods back into stock when an order is refused or returned."`
	RestockCustomerReturns  bool    `json:"restock_customer_returns" default:"true" doc:"Book customer returns (sales.return.received with restock) back into stock, up to what was shipped."`
}

// location returns the pricing time zone (Asia/Dhaka when unset or unknown).
// locations caches time.LoadLocation (it reads the zone database from disk on every call; quoting a page of search
// results resolved the zone once per product).
var locations sync.Map // zone name → *time.Location

func (s Settings) location() *time.Location {
	if s.PricingTimezone == "" {
		return clock.Dhaka
	}
	if loc, ok := locations.Load(s.PricingTimezone); ok {
		return loc.(*time.Location)
	}
	loc, err := time.LoadLocation(s.PricingTimezone)
	if err != nil {
		loc = clock.Dhaka // unknown zones fall back to Asia/Dhaka (setting description)
	}
	locations.Store(s.PricingTimezone, loc)
	return loc
}

func (s Settings) lowStockThreshold() qty.Qty {
	if s.LowStockThreshold <= 0 {
		return 0
	}
	q, err := qty.Parse(fmt.Sprintf("%.4f", s.LowStockThreshold))
	if err != nil {
		return 0
	}
	return q
}

// ---------------------------------------------------------------------------
// Catalog types (API shapes; JSON snake_case, money as *_minor + currency)
// ---------------------------------------------------------------------------

// Category groups products (optionally nested).
type Category struct {
	ID         uuid.UUID  `json:"id"`
	ParentID   *uuid.UUID `json:"parent_id"`
	Code       string     `json:"code"`
	Name       string     `json:"name"`
	NameBN     string     `json:"name_bn"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ArchivedAt *time.Time `json:"archived_at"`
}

// Product is a catalog item. A product with ParentID is a variant of that template.
type Product struct {
	ID                  uuid.UUID                   `json:"id"`
	SKU                 string                      `json:"sku"`
	Name                string                      `json:"name"`
	NameBN              string                      `json:"name_bn"`
	Description         string                      `json:"description"`
	CategoryID          *uuid.UUID                  `json:"category_id"`
	CategoryName        string                      `json:"category_name,omitempty"`
	ParentID            *uuid.UUID                  `json:"parent_id"`
	Attributes          map[string]string           `json:"attributes"`
	Type                contracts.ProductType       `json:"type"`
	UOM                 string                      `json:"uom"`
	ListPriceMinor      int64                       `json:"list_price_minor"`
	CostMinor           int64                       `json:"cost_minor"`
	Currency            string                      `json:"currency"`
	TaxRateBP           int                         `json:"tax_rate_bp"`
	Barcode             *string                     `json:"barcode"`
	Tracking            Tracking                    `json:"tracking"`
	Images              []string                    `json:"images"`
	Codes               []string                    `json:"codes"`
	IsSeasonal          bool                        `json:"is_seasonal"`
	ActiveMonths        []int                       `json:"active_months"`
	OffSeasonPriceMinor *int64                      `json:"off_season_price_minor"`
	OffSeasonBehavior   contracts.OffSeasonBehavior `json:"off_season_behavior"`
	VariantCount        int                         `json:"variant_count"`
	Version             int                         `json:"version"`
	CreatedAt           time.Time                   `json:"created_at"`
	UpdatedAt           time.Time                   `json:"updated_at"`
	ArchivedAt          *time.Time                  `json:"archived_at"`
}

// Tracked reports whether the product's stock is enforced.
func (p Product) Tracked() bool { return p.Type == TypeStockable }

// Active reports whether the product is not archived.
func (p Product) Active() bool { return p.ArchivedAt == nil }

// ProductInput creates or replaces a product. Pointer fields are optional;
// for variants, omitted fields are inherited from the template.
type ProductInput struct {
	SKU                 string            `json:"sku" ts:"!"`
	Name                string            `json:"name" ts:"!"`
	NameBN              *string           `json:"name_bn,omitempty"`
	Description         *string           `json:"description,omitempty"`
	CategoryID          *uuid.UUID        `json:"category_id,omitempty"`
	CategoryCode        *string           `json:"category_code,omitempty"` // import convenience
	Attributes          map[string]string `json:"attributes,omitempty"`
	Type                *string           `json:"type,omitempty" ts:"'consumable' | 'service' | 'stockable'"`
	UOM                 *string           `json:"uom,omitempty"`
	ListPriceMinor      *int64            `json:"list_price_minor,omitempty"`
	CostMinor           *int64            `json:"cost_minor,omitempty"` // initial cost only; receipts maintain it afterwards
	Currency            *string           `json:"currency,omitempty"`
	TaxRateBP           *int              `json:"tax_rate_bp,omitempty"`
	Barcode             *string           `json:"barcode,omitempty"`
	Tracking            *string           `json:"tracking,omitempty" ts:"'lot' | 'none' | 'serial'"`
	Images              []string          `json:"images,omitempty"`
	Codes               []string          `json:"codes,omitempty"`
	IsSeasonal          *bool             `json:"is_seasonal,omitempty"`
	ActiveMonths        []int             `json:"active_months,omitempty"`
	OffSeasonPriceMinor *int64            `json:"off_season_price_minor,omitempty"`
	OffSeasonBehavior   *string           `json:"off_season_behavior,omitempty" ts:"'hide' | 'off_season_price' | 'pre_order' | 'show_off_price'"`
	Variants            []ProductInput    `json:"variants,omitempty" ts:"VariantInput[]"` // create / import only

	// id fixes the product id (seeder: deterministic ids other modules' seeders can rely on). Unexported, so
	// it can never come from a request body.
	id uuid.UUID
}

// ProductPatch edits a product. Every field is optional; Version enables optimistic locking.
type ProductPatch struct {
	Version             *int               `json:"version,omitempty"`
	SKU                 *string            `json:"sku,omitempty"`
	Name                *string            `json:"name,omitempty"`
	NameBN              *string            `json:"name_bn,omitempty"`
	Description         *string            `json:"description,omitempty"`
	CategoryID          *uuid.UUID         `json:"category_id,omitempty"`
	ClearCategory       bool               `json:"clear_category,omitempty"`
	Attributes          *map[string]string `json:"attributes,omitempty"`
	Type                *string            `json:"type,omitempty" ts:"'consumable' | 'service' | 'stockable'"`
	UOM                 *string            `json:"uom,omitempty"`
	ListPriceMinor      *int64             `json:"list_price_minor,omitempty"`
	TaxRateBP           *int               `json:"tax_rate_bp,omitempty"`
	Barcode             *string            `json:"barcode,omitempty"` // "" clears
	Tracking            *string            `json:"tracking,omitempty" ts:"'lot' | 'none' | 'serial'"`
	Images              *[]string          `json:"images,omitempty"`
	Codes               *[]string          `json:"codes,omitempty"`
	IsSeasonal          *bool              `json:"is_seasonal,omitempty"`
	ActiveMonths        *[]int             `json:"active_months,omitempty"`
	OffSeasonPriceMinor *int64             `json:"off_season_price_minor,omitempty"`
	ClearOffSeasonPrice bool               `json:"clear_off_season_price,omitempty"`
	OffSeasonBehavior   *string            `json:"off_season_behavior,omitempty" ts:"'hide' | 'off_season_price' | 'pre_order' | 'show_off_price'"`
	// ApplyToVariants (default true) propagates season, category and type changes of a
	// template to its variants, and a list-price change to variants that had the old price.
	ApplyToVariants *bool `json:"apply_to_variants,omitempty"`
}

// PriceEvent is a festival / flash / season price overlay over [StartsAt, EndsAt).
type PriceEvent struct {
	ID            uuid.UUID       `json:"id"`
	Code          string          `json:"code"`
	Name          string          `json:"name"`
	NameBN        string          `json:"name_bn"`
	Kind          PriceEventKind  `json:"kind"`
	StartsAt      time.Time       `json:"starts_at"`
	EndsAt        time.Time       `json:"ends_at"`
	PriceMinor    *int64          `json:"price_minor"`
	PercentOffBPS *int            `json:"percent_off_bps"`
	Currency      string          `json:"currency"`
	Scope         PriceEventScope `json:"scope"`
	ProductID     *uuid.UUID      `json:"product_id"`
	CategoryID    *uuid.UUID      `json:"category_id"`
	// BranchIDs limits the event to these branches (B7, flag stock.branch_pricing): it applies only to quotes for one
	// of them (sales' counter and branch orders, the POS); empty = every branch and every channel.
	BranchIDs  []uuid.UUID `json:"branch_ids"`
	Priority   int         `json:"priority"`
	Version    int         `json:"version"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
	ArchivedAt *time.Time  `json:"archived_at"`
}

// PriceEventInput creates (or, with every field, replaces) a price event.
type PriceEventInput struct {
	Code          string          `json:"code" ts:"!"`
	Name          string          `json:"name" ts:"!"`
	NameBN        string          `json:"name_bn,omitempty"`
	Kind          PriceEventKind  `json:"kind" ts:"!"`
	StartsAt      time.Time       `json:"starts_at" ts:"!"`
	EndsAt        time.Time       `json:"ends_at" ts:"!"`
	PriceMinor    *int64          `json:"price_minor,omitempty"`
	PercentOffBPS *int            `json:"percent_off_bps,omitempty"`
	Currency      string          `json:"currency,omitempty"`
	Scope         PriceEventScope `json:"scope" ts:"!"`
	ProductID     *uuid.UUID      `json:"product_id,omitempty"`
	CategoryID    *uuid.UUID      `json:"category_id,omitempty"`
	BranchIDs     []uuid.UUID     `json:"branch_ids,omitempty"` // B7: limit the event to these branches
	Priority      int             `json:"priority,omitempty"`
}

// PriceEventPatch edits a price event (all optional).
type PriceEventPatch struct {
	Version       *int       `json:"version,omitempty"`
	Name          *string    `json:"name,omitempty"`
	NameBN        *string    `json:"name_bn,omitempty"`
	Kind          *string    `json:"kind,omitempty" ts:"'festival' | 'flash' | 'season'"`
	StartsAt      *time.Time `json:"starts_at,omitempty"`
	EndsAt        *time.Time `json:"ends_at,omitempty"`
	PriceMinor    *int64     `json:"price_minor,omitempty"`
	PercentOffBPS *int       `json:"percent_off_bps,omitempty"`
	Priority      *int       `json:"priority,omitempty"`
	// BranchIDs replaces the branches the event is limited to (B7); an empty list makes it workspace-wide again.
	BranchIDs *[]uuid.UUID `json:"branch_ids,omitempty"`
}

// ---------------------------------------------------------------------------
// Inventory types
// ---------------------------------------------------------------------------

// Branch is a shop, outlet or office of the workspace (public beta, track B1): the dimension orders, operations and
// journal lines are reported by. One branch per tenant is the default (it cannot be archived); every warehouse
// belongs to a branch and each branch has one default warehouse (its own stock, where its sales ship from).
type Branch struct {
	ID                 uuid.UUID         `json:"id"`
	Code               string            `json:"code"`
	Name               string            `json:"name"`
	Address            contracts.Address `json:"address"`
	TradeLicence       string            `json:"trade_licence"`
	BIN                string            `json:"bin"`
	Phone              string            `json:"phone"`
	OpeningHours       map[string]string `json:"opening_hours"`
	Timezone           string            `json:"timezone"`
	IsDefault          bool              `json:"is_default"`
	DefaultWarehouseID *uuid.UUID        `json:"default_warehouse_id"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
	ArchivedAt         *time.Time        `json:"archived_at"`
}

func (b Branch) toContract() contracts.Branch {
	return contracts.Branch{ID: b.ID, Code: b.Code, Name: b.Name, Address: b.Address, TradeLicence: b.TradeLicence, BIN: b.BIN,
		Phone: b.Phone, OpeningHours: b.OpeningHours, Timezone: b.Timezone, IsDefault: b.IsDefault,
		DefaultWarehouseID: b.DefaultWarehouseID, ArchivedAt: b.ArchivedAt}
}

// BranchInput creates a branch. WarehouseID adopts an existing warehouse as the branch's default (its stock moves
// to the new branch); without one a warehouse with the branch's code is created.
type BranchInput struct {
	Code         string            `json:"code" ts:"!"`
	Name         string            `json:"name" ts:"!"`
	Address      contracts.Address `json:"address"`
	TradeLicence string            `json:"trade_licence,omitempty"`
	BIN          string            `json:"bin,omitempty"`
	Phone        string            `json:"phone,omitempty"`
	OpeningHours map[string]string `json:"opening_hours,omitempty"`
	Timezone     string            `json:"timezone,omitempty"`
	IsDefault    bool              `json:"is_default,omitempty"`
	WarehouseID  *uuid.UUID        `json:"warehouse_id,omitempty"`
}

// BranchPatch edits a branch (all optional). Archived true archives it (the default branch cannot be archived and
// a branch whose warehouses hold stock cannot either); false restores it.
type BranchPatch struct {
	Name               *string            `json:"name,omitempty"`
	Address            *contracts.Address `json:"address,omitempty"`
	TradeLicence       *string            `json:"trade_licence,omitempty"`
	BIN                *string            `json:"bin,omitempty"`
	Phone              *string            `json:"phone,omitempty"`
	OpeningHours       *map[string]string `json:"opening_hours,omitempty"`
	Timezone           *string            `json:"timezone,omitempty"`
	IsDefault          *bool              `json:"is_default,omitempty"`
	DefaultWarehouseID *uuid.UUID         `json:"default_warehouse_id,omitempty"`
	Archived           *bool              `json:"archived,omitempty"`
}

// Warehouse is a physical stock site of a branch.
type Warehouse struct {
	ID         uuid.UUID         `json:"id"`
	BranchID   uuid.UUID         `json:"branch_id"`
	Code       string            `json:"code"`
	Name       string            `json:"name"`
	Address    contracts.Address `json:"address"`
	IsDefault  bool              `json:"is_default"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
	ArchivedAt *time.Time        `json:"archived_at"`
}

// Location is a node of the double-entry inventory graph.
type Location struct {
	ID          uuid.UUID    `json:"id"`
	WarehouseID *uuid.UUID   `json:"warehouse_id"`
	Code        string       `json:"code"`
	Name        string       `json:"name"`
	Kind        LocationKind `json:"kind"`
	IsPrimary   bool         `json:"is_primary"`
	CreatedAt   time.Time    `json:"created_at"`
	ArchivedAt  *time.Time   `json:"archived_at"`
}

// holdsStock reports whether quants are tracked at the location.
func holdsStock(kind string) bool { return kind == LocInternal || kind == LocTransit }

// Lot is a lot or serial number of a product.
type Lot struct {
	ID        uuid.UUID `json:"id"`
	ProductID uuid.UUID `json:"product_id"`
	Code      string    `json:"code"`
	Kind      string    `json:"kind" ts:"'lot' | 'serial'"`
	ExpiresOn *string   `json:"expires_on"` // YYYY-MM-DD
	CreatedAt time.Time `json:"created_at"`
}

// Quant is on-hand stock of a product at a location (and lot).
type Quant struct {
	ID            uuid.UUID  `json:"id"`
	ProductID     uuid.UUID  `json:"product_id"`
	SKU           string     `json:"sku"`
	ProductName   string     `json:"product_name"`
	LocationID    uuid.UUID  `json:"location_id"`
	LocationCode  string     `json:"location_code"`
	WarehouseID   *uuid.UUID `json:"warehouse_id"`
	WarehouseCode string     `json:"warehouse_code,omitempty"`
	LotID         *uuid.UUID `json:"lot_id"`
	LotCode       string     `json:"lot_code,omitempty"`
	Qty           qty.Qty    `json:"qty"`
	ReservedQty   qty.Qty    `json:"reserved_qty"`
	AvailableQty  qty.Qty    `json:"available_qty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// StockLevel is on-hand / reserved / available of a product in one warehouse.
type StockLevel struct {
	WarehouseID   uuid.UUID `json:"warehouse_id"`
	WarehouseCode string    `json:"warehouse_code"`
	OnHand        qty.Qty   `json:"on_hand"`
	Reserved      qty.Qty   `json:"reserved"`
	Available     qty.Qty   `json:"available"`
	Incoming      qty.Qty   `json:"incoming"` // open purchase-order quantity
}

// Operation groups moves done together (Odoo "picking").
type Operation struct {
	ID              uuid.UUID     `json:"id"`
	Kind            OperationKind `json:"kind"`
	State           string        `json:"state" ts:"'cancelled' | 'done' | 'draft'"`
	Ref             string        `json:"ref"`
	BranchID        uuid.UUID     `json:"branch_id"`
	WarehouseID     *uuid.UUID    `json:"warehouse_id"`
	ReservationID   *uuid.UUID    `json:"reservation_id"`
	PurchaseOrderID *uuid.UUID    `json:"purchase_order_id"`
	Note            string        `json:"note"`
	CreatedBy       string        `json:"created_by"`
	CreatedAt       time.Time     `json:"created_at"`
	DoneAt          *time.Time    `json:"done_at"`
	CancelledAt     *time.Time    `json:"cancelled_at"`
	Moves           []Move        `json:"moves"`
}

// Move is one product quantity going from one location to another.
type Move struct {
	ID             uuid.UUID     `json:"id"`
	OperationID    uuid.UUID     `json:"operation_id"`
	BranchID       uuid.UUID     `json:"branch_id"` // the operation's branch
	ProductID      uuid.UUID     `json:"product_id"`
	SKU            string        `json:"sku,omitempty"`
	Qty            qty.Qty       `json:"qty"`
	FromLocationID uuid.UUID     `json:"from_location_id"`
	ToLocationID   uuid.UUID     `json:"to_location_id"`
	State          string        `json:"state" ts:"MoveState"`
	Kind           OperationKind `json:"kind"`
	Ref            string        `json:"ref"`
	LotID          *uuid.UUID    `json:"lot_id"`
	UnitCostMinor  int64         `json:"unit_cost_minor"`
	Currency       string        `json:"currency"`
	DoneAt         *time.Time    `json:"done_at"`
	CreatedAt      time.Time     `json:"created_at"`
}

// ReservationLine is one allocation of a reservation.
type ReservationLine struct {
	ProductID   uuid.UUID  `json:"product_id"`
	WarehouseID uuid.UUID  `json:"warehouse_id"`
	LocationID  *uuid.UUID `json:"location_id"`
	LotID       *uuid.UUID `json:"lot_id"`
	QuantID     *uuid.UUID `json:"-"`
	Qty         qty.Qty    `json:"qty"`
	LineNo      int        `json:"line_no"`
}

// Reservation is the API view of a stock hold.
type Reservation struct {
	ID                   uuid.UUID                  `json:"id"`
	Ref                  string                     `json:"ref"`
	State                contracts.ReservationState `json:"state"`
	ExpiresAt            *time.Time                 `json:"expires_at"`
	ReleaseReason        string                     `json:"release_reason"`
	CommittedOperationID *uuid.UUID                 `json:"committed_operation_id"`
	ReturnedOperationID  *uuid.UUID                 `json:"returned_operation_id"`
	CreatedAt            time.Time                  `json:"created_at"`
	UpdatedAt            time.Time                  `json:"updated_at"`
	CommittedAt          *time.Time                 `json:"committed_at"`
	ReleasedAt           *time.Time                 `json:"released_at"`
	// AllowNegative: held past the stock on hand (contracts.ReserveRequest.AllowNegative, a POS register that sells
	// past its stock; public beta, track B3); its commit may take the quants below zero.
	AllowNegative bool              `json:"allow_negative" ts:"-"`
	Lines         []ReservationLine `json:"lines"`
}

// toContract maps the reservation to contracts.Reservation (lines summed per product × warehouse).
func (r Reservation) toContract() contracts.Reservation {
	out := contracts.Reservation{ID: r.ID, Ref: r.Ref, Status: r.State, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt}
	type key struct{ p, w uuid.UUID }
	idx := map[key]int{}
	for _, l := range r.Lines {
		k := key{l.ProductID, l.WarehouseID}
		if i, ok := idx[k]; ok {
			out.Lines[i].Qty = out.Lines[i].Qty.Add(l.Qty)
			continue
		}
		idx[k] = len(out.Lines)
		out.Lines = append(out.Lines, contracts.ReservedLine{ProductID: l.ProductID, WarehouseID: l.WarehouseID, Qty: l.Qty})
	}
	if out.Lines == nil {
		out.Lines = []contracts.ReservedLine{}
	}
	return out
}

// ReorderRule replenishes a product in a warehouse between min and max.
type ReorderRule struct {
	ID              uuid.UUID  `json:"id"`
	ProductID       uuid.UUID  `json:"product_id"`
	WarehouseID     uuid.UUID  `json:"warehouse_id"`
	MinQty          qty.Qty    `json:"min_qty"`
	MaxQty          qty.Qty    `json:"max_qty"`
	MultipleQty     qty.Qty    `json:"multiple_qty"`
	VendorContactID *uuid.UUID `json:"vendor_contact_id"`
	VendorName      string     `json:"vendor_name"`
	Active          bool       `json:"active"`
	Triggered       bool       `json:"triggered"`
	LastTriggeredAt *time.Time `json:"last_triggered_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// PurchaseOrder is a supplier order; receiving it creates incoming moves.
type PurchaseOrder struct {
	ID              uuid.UUID                    `json:"id"`
	Number          string                       `json:"number"`
	State           contracts.PurchaseOrderState `json:"state"`
	VendorContactID *uuid.UUID                   `json:"vendor_contact_id"`
	VendorName      string                       `json:"vendor_name"`
	WarehouseID     uuid.UUID                    `json:"warehouse_id"`
	Currency        string                       `json:"currency"`
	TotalMinor      int64                        `json:"total_minor"`
	ExpectedOn      *string                      `json:"expected_on"`
	Origin          string                       `json:"origin" ts:"'import' | 'manual' | 'reorder' | 'seed'"`
	Note            string                       `json:"note"`
	Version         int                          `json:"version"`
	CreatedAt       time.Time                    `json:"created_at"`
	UpdatedAt       time.Time                    `json:"updated_at"`
	SentAt          *time.Time                   `json:"sent_at"`
	ReceivedAt      *time.Time                   `json:"received_at"`
	CancelledAt     *time.Time                   `json:"cancelled_at"`
	Lines           []PurchaseOrderLine          `json:"lines" ts:"null"`
}

// PurchaseOrderLine is one product of a PO.
type PurchaseOrderLine struct {
	ID            uuid.UUID `json:"id"`
	LineNo        int       `json:"line_no"`
	ProductID     uuid.UUID `json:"product_id"`
	SKU           string    `json:"sku,omitempty"`
	Qty           qty.Qty   `json:"qty"`
	QtyReceived   qty.Qty   `json:"qty_received"`
	UnitCostMinor int64     `json:"unit_cost_minor"`
}

// ---------------------------------------------------------------------------
// Validation helpers
// ---------------------------------------------------------------------------

var (
	weekdays   = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	hoursRe    = regexp.MustCompile(`^(closed|([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d)$`)
	skuRe      = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{0,63}$`)
	codeRe     = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,15}$`)
	slugRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	whCodeRe   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{0,31}$`)
	locCodeRe  = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_/-]{0,63}$`)
	lotCodeRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)
	barcodeRe  = regexp.MustCompile(`^[0-9A-Za-z-]{4,64}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
)

// NormalizeSKU upper-cases and trims a SKU.
func NormalizeSKU(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// NormalizeCode upper-cases a live/chat code, strips spaces and a leading '#', and maps Bangla digits to ASCII
// ("A১২" typed on a Bangla keyboard is code A12).
func NormalizeCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "#")
	s = strings.ReplaceAll(s, " ", "")
	return strings.Map(func(r rune) rune {
		if r >= '০' && r <= '৯' {
			return '0' + (r - '০')
		}
		return r
	}, s)
}

// normalizeBehavior maps the API alias "show_off_price" to the stored "off_season_price".
func normalizeBehavior(b string) string {
	b = strings.ToLower(strings.TrimSpace(b))
	if b == contracts.OffSeasonShowPrice {
		return contracts.OffSeasonPrice
	}
	return b
}

// normalizeMonths dedupes and sorts months; returns an error message on out-of-range values.
func normalizeMonths(ms []int) ([]int, string) {
	seen := map[int]bool{}
	out := []int{}
	for _, m := range ms {
		if m < 1 || m > 12 {
			return nil, fmt.Sprintf("month %d is not in 1..12", m)
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Ints(out)
	return out, ""
}

// normalizeCodes upper-cases, dedupes and validates live/chat codes.
func normalizeCodes(field string, codes []string) ([]string, []apperr.FieldError) {
	var fes []apperr.FieldError
	out := []string{}
	for i, c := range codes {
		n := NormalizeCode(c)
		if !codeRe.MatchString(n) {
			fes = append(fes, apperr.Field(fmt.Sprintf("%s[%d]", field, i), "invalid", "codes are 1-16 letters, digits or '-' (e.g. A12)"))
			continue
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > maxCodes {
		fes = append(fes, apperr.Field(field, "too_many", fmt.Sprintf("at most %d codes", maxCodes)))
	}
	return out, fes
}

// validateProduct checks a fully-resolved product before insert/update.
func validateProduct(p Product, prefix string) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(prefix+field, code, msg)) }
	if !skuRe.MatchString(p.SKU) {
		f("sku", "invalid", "SKU is 1-64 characters: A-Z, 0-9, '.', '_', '/', '-' (upper-cased)")
	}
	if n := len([]rune(strings.TrimSpace(p.Name))); n < 1 || n > 200 {
		f("name", "required", "name is required (max 200 characters)")
	}
	if len([]rune(p.NameBN)) > 200 {
		f("name_bn", "too_long", "max 200 characters")
	}
	if len(p.Description) > 5000 {
		f("description", "too_long", "max 5000 characters")
	}
	switch p.Type {
	case TypeStockable, TypeConsumable, TypeService:
	default:
		f("type", "invalid", "type is stockable, consumable or service")
	}
	switch p.Tracking {
	case TrackNone, TrackLot, TrackSerial:
	default:
		f("tracking", "invalid", "tracking is none, lot or serial")
	}
	if p.Tracking != TrackNone && p.Type != TypeStockable {
		f("tracking", "invalid", "only stockable products can be lot/serial tracked")
	}
	if l := len(p.UOM); l < 1 || l > 16 {
		f("uom", "invalid", "unit of measure is 1-16 characters")
	}
	if p.ListPriceMinor < 0 {
		f("list_price_minor", "invalid", "must be >= 0")
	}
	if p.CostMinor < 0 {
		f("cost_minor", "invalid", "must be >= 0")
	}
	if !currencyRe.MatchString(p.Currency) {
		f("currency", "invalid", "ISO 4217 code, e.g. BDT")
	}
	if p.TaxRateBP < 0 || p.TaxRateBP > 10000 {
		f("tax_rate_bp", "invalid", "basis points 0..10000")
	}
	if p.Barcode != nil && !barcodeRe.MatchString(*p.Barcode) {
		f("barcode", "invalid", "4-64 letters, digits or '-'")
	}
	if len(p.Images) > maxImages {
		f("images", "too_many", fmt.Sprintf("at most %d images", maxImages))
	}
	for i, u := range p.Images {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "/") {
			f(fmt.Sprintf("images[%d]", i), "invalid", "image must be an http(s) URL or an absolute path")
		}
	}
	if len(p.Attributes) > 20 {
		f("attributes", "too_many", "at most 20 attributes")
	}
	for k, v := range p.Attributes {
		if k == "" || len(k) > 40 || len(v) > 100 {
			f("attributes", "invalid", "attribute keys are 1-40 and values up to 100 characters")
			break
		}
	}
	if p.IsSeasonal && len(p.ActiveMonths) == 0 {
		f("active_months", "required", "a seasonal product needs at least one active month")
	}
	if len(p.ActiveMonths) == 12 && p.IsSeasonal {
		f("active_months", "invalid", "a product active in all 12 months is not seasonal")
	}
	switch p.OffSeasonBehavior {
	case contracts.OffSeasonHide, contracts.OffSeasonPrice, contracts.OffSeasonPreOrder:
	default:
		f("off_season_behavior", "invalid", "hide, off_season_price (alias show_off_price) or pre_order")
	}
	if p.OffSeasonPriceMinor != nil && *p.OffSeasonPriceMinor < 0 {
		f("off_season_price_minor", "invalid", "must be >= 0")
	}
	return fes
}

// validateBranch checks a fully-resolved branch before insert/update.
func validateBranch(b Branch) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(field, code, msg)) }
	if !whCodeRe.MatchString(b.Code) {
		f("code", "invalid", "1-32 characters: A-Z, 0-9, '_' or '-' (e.g. CTG)")
	}
	if n := len([]rune(strings.TrimSpace(b.Name))); n < 1 || n > 120 {
		f("name", "required", "name is required (max 120 characters)")
	}
	if len([]rune(b.TradeLicence)) > 64 {
		f("trade_licence", "too_long", "max 64 characters")
	}
	if len([]rune(b.BIN)) > 32 {
		f("bin", "too_long", "max 32 characters")
	}
	if len([]rune(b.Phone)) > 32 {
		f("phone", "too_long", "max 32 characters")
	}
	if n := len(b.Timezone); n < 1 || n > 64 {
		f("timezone", "invalid", "an IANA time zone such as Asia/Dhaka")
	} else if _, err := time.LoadLocation(b.Timezone); err != nil {
		f("timezone", "invalid", "unknown time zone "+b.Timezone)
	}
	for day, hours := range b.OpeningHours {
		if !slices.Contains(weekdays, day) {
			f("opening_hours", "invalid", "days are mon, tue, wed, thu, fri, sat, sun")
			break
		}
		if !hoursRe.MatchString(hours) {
			f("opening_hours."+day, "invalid", `"HH:MM-HH:MM" or "closed"`)
		}
	}
	return fes
}

func validatePriceEvent(e PriceEvent) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(field, code, msg)) }
	if !slugRe.MatchString(e.Code) {
		f("code", "invalid", "code is a lower-case slug, e.g. eid_ul_fitr_2027")
	}
	if n := len([]rune(strings.TrimSpace(e.Name))); n < 1 || n > 120 {
		f("name", "required", "name is required (max 120 characters)")
	}
	if len([]rune(e.NameBN)) > 120 {
		f("name_bn", "too_long", "max 120 characters")
	}
	switch e.Kind {
	case EventFestival, EventFlash, EventSeason:
	default:
		f("kind", "invalid", "kind is festival, flash or season")
	}
	if e.StartsAt.IsZero() || e.EndsAt.IsZero() || !e.EndsAt.After(e.StartsAt) {
		f("ends_at", "invalid", "starts_at and ends_at are required and ends_at must be after starts_at")
	}
	if (e.PriceMinor == nil) == (e.PercentOffBPS == nil) {
		f("price_minor", "invalid", "set exactly one of price_minor or percent_off_bps")
	}
	if e.PriceMinor != nil && *e.PriceMinor < 0 {
		f("price_minor", "invalid", "must be >= 0")
	}
	if e.PercentOffBPS != nil && (*e.PercentOffBPS < 1 || *e.PercentOffBPS > 10000) {
		f("percent_off_bps", "invalid", "basis points 1..10000 (1500 = 15% off)")
	}
	if !currencyRe.MatchString(e.Currency) {
		f("currency", "invalid", "ISO 4217 code")
	}
	switch e.Scope {
	case ScopeProduct:
		if e.ProductID == nil || e.CategoryID != nil {
			f("product_id", "required", "scope product needs product_id (and no category_id)")
		}
	case ScopeCategory:
		if e.CategoryID == nil || e.ProductID != nil {
			f("category_id", "required", "scope category needs category_id (and no product_id)")
		}
	case ScopeAll:
		if e.CategoryID != nil || e.ProductID != nil {
			f("scope", "invalid", "scope all takes neither product_id nor category_id")
		}
	default:
		f("scope", "invalid", "scope is product, category or all")
	}
	if e.Priority < -1000 || e.Priority > 1000 {
		f("priority", "invalid", "priority is -1000..1000")
	}
	if len(e.BranchIDs) > maxEventBranches {
		f("branch_ids", "too_many", fmt.Sprintf("at most %d branches", maxEventBranches))
	}
	return fes
}

// normalizeBranchIDs dedupes and sorts branch ids (stored sorted so two events limited to the same branches compare
// equal); nil becomes the empty list (every branch).
func normalizeBranchIDs(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id != uuid.Nil && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func ptr[T any](v T) *T { return &v }

// truncateRunes cuts s to at most n characters. Never slice free text by bytes: a Bangla reason cut inside a UTF-8
// sequence is rejected by Postgres (22021) and failed the whole request.
func truncateRunes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func deref[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}
