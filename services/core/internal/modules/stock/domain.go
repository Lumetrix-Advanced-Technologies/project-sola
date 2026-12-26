package stock

import (
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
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
