/**
 * stock — catalog (products, variants, live codes, categories), seasonal & festival pricing, warehouses and
 * Odoo-style double-entry stock moves, reservations, lots, reorder rules and purchase orders
 * (/v1/stock/…, owletly stock). Server: services/core/internal/modules/stock; docs: kb/architecture/modules/stock.md.
 *
 * Permissions: every read needs `stock.read` (all roles incl. viewer). Writes: `stock.product.manage`
 * (products, categories, import), `stock.pricing.manage` (price events), `stock.move.manage` (warehouses,
 * locations, lots, moves, reservations, branch transfers), `stock.purchase.manage` (reorder rules, purchase orders),
 * `stock.branch_price.manage` (a product's price at a branch; the branch manager holds it within their branches). The
 * warehouse role holds `stock.*`; admin and owner hold everything. Branch transfers (flag `stock.branch_transfers`) and
 * branch prices and promotions (flag `stock.branch_pricing`) answer 403 `feature_disabled` while their flag is off.
 *
 * Wire conventions: money is `<name>_minor` (integer paisa) + `currency`; quantities are decimal STRINGS
 * ("2", "1.5", max 4 decimals) in responses and accept numbers or strings in requests. Season months are
 * evaluated in the tenant's `pricing_timezone` (Asia/Dhaka by default).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, MoneyValue, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── shared ───────────────────────────────────────────────────────────────────────────────────

/** Decimal quantity as returned by the API ("12", "0.5", "-3"). */
export type Qty = string
/** Quantity input: a number or a decimal string (at most 4 fractional digits). */
export type QtyInput = number | string

export type ProductType = 'stockable' | 'consumable' | 'service'
export type Tracking = 'none' | 'lot' | 'serial'
/** Stored value is `off_season_price`; `show_off_price` is accepted as an input alias. */
export type OffSeasonBehavior = 'hide' | 'off_season_price' | 'pre_order'
export type OffSeasonBehaviorInput = OffSeasonBehavior | 'show_off_price'
export type PriceEventKind = 'festival' | 'flash' | 'season'
export type PriceEventScope = 'product' | 'category' | 'all'
export type LocationKind = 'internal' | 'customer' | 'supplier' | 'transit' | 'loss' | 'virtual'
export type OperationKind = 'receipt' | 'outgoing' | 'return' | 'adjustment' | 'transfer' | 'write_off'
export type MoveState = 'draft' | 'reserved' | 'done' | 'cancelled'
export type ReservationState = 'active' | 'committed' | 'released' | 'expired'
export type PurchaseOrderState = 'draft' | 'sent' | 'received' | 'cancelled'

/** contracts.Address (Bangladesh-first). */
export interface Address {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
}

// ── catalog ──────────────────────────────────────────────────────────────────────────────────

export interface Category {
  id: ID
  parent_id: ID | null
  /** lower-case slug, e.g. "winter" */
  code: string
  name: string
  name_bn: string
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
}

export interface CategoryInput {
  code: string
  name: string
  name_bn?: string
  parent_id?: ID
}

export interface CategoryPatch {
  name?: string
  name_bn?: string
  parent_id?: ID
  clear_parent?: boolean
  archived?: boolean
}

/** A catalog item. `parent_id` set = a size/colour variant of that template. */
export interface Product {
  id: ID
  sku: string
  name: string
  name_bn: string
  description: string
  category_id: ID | null
  category_name?: string
  parent_id: ID | null
  /** e.g. {"size": "M", "color": "Black"} */
  attributes: Record<string, string>
  type: ProductType
  uom: string
  list_price_minor: number
  /** Moving-average unit cost, maintained by receipts. */
  cost_minor: number
  currency: Currency
  tax_rate_bp: number
  barcode: string | null
  tracking: Tracking
  images: string[]
  /** Short live/chat codes ("A12"), upper-case, unique per workspace. */
  codes: string[]
  is_seasonal: boolean
  /** Months 1–12 when in season (wrap-around sets like [11, 12, 1, 2] are fine). */
  active_months: number[]
  off_season_price_minor: number | null
  off_season_behavior: OffSeasonBehavior
  variant_count: number
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
}

/** On-hand / reserved / available of one product in one warehouse. */
export interface StockLevel {
  warehouse_id: ID
  warehouse_code: string
  on_hand: Qty
  reserved: Qty
  available: Qty
  /** Open purchase-order quantity (draft + sent). */
  incoming: Qty
}

/** Rule: "base" | "season" | "off_season" | "pre_order" | "event:<code>". */
export type QuoteRule = 'base' | 'season' | 'off_season' | 'pre_order' | `event:${string}`

/** contracts.Quote — the price of a product at an instant. */
export interface Quote {
  product_id: ID
  price: MoneyValue
  rule: QuoteRule
  /** Sellable now (false = hidden off season, or archived). */
  available: boolean
  /** Sellable only as a pre-order (next season). */
  pre_order: boolean
  /** When this quote stops being valid (event end, season flip). */
  valid_until?: Timestamp
  at: Timestamp
  /** Regular price, for "was ৳X" displays. */
  list_price: MoneyValue
  /** Human explanation, e.g. "Eid ul-Fitr 2027: 15% off". */
  detail?: string
  event_name?: string
  /** The branch the quote was priced at (its branch price and promotions); absent = the workspace's prices. */
  branch_id?: ID
}

export interface ProductDetail extends Product {
  variants: Product[]
  /** Stock of the product (templates: summed over variants). */
  stock: StockLevel[] | null
  /** Current quote. */
  quote: Quote
  /** Templates only: stock per variant id. */
  variant_stock?: Record<ID, StockLevel[]>
}

export interface ProductInput {
  sku: string
  name: string
  name_bn?: string
  description?: string
  category_id?: ID
  /** Import convenience: resolves a category by its code. */
  category_code?: string
  attributes?: Record<string, string>
  type?: ProductType
  uom?: string
  list_price_minor?: number
  /** Initial cost only; receipts maintain it afterwards. */
  cost_minor?: number
  currency?: Currency
  tax_rate_bp?: number
  barcode?: string
  tracking?: Tracking
  images?: string[]
  codes?: string[]
  is_seasonal?: boolean
  active_months?: number[]
  off_season_price_minor?: number
  off_season_behavior?: OffSeasonBehaviorInput
  /** Create only: size/colour variants. Omitted fields inherit from the template; SKU/name are derived. */
  variants?: VariantInput[]
}

export type VariantInput = Partial<Omit<ProductInput, 'variants' | 'category_code'>> & {
  attributes: Record<string, string>
}

export interface ProductPatch {
  /** Optimistic locking: 409 when the product changed meanwhile. */
  version?: number
  sku?: string
  name?: string
  name_bn?: string
  description?: string
  category_id?: ID
  clear_category?: boolean
  attributes?: Record<string, string>
  type?: ProductType
  uom?: string
  list_price_minor?: number
  tax_rate_bp?: number
  /** "" clears. */
  barcode?: string
  tracking?: Tracking
  images?: string[]
  codes?: string[]
  is_seasonal?: boolean
  active_months?: number[]
  off_season_price_minor?: number
  clear_off_season_price?: boolean
  off_season_behavior?: OffSeasonBehaviorInput
  /** Default true: season/category/type changes (and a list-price change for variants still on the old price) propagate to variants. */
  apply_to_variants?: boolean
}

export type ProductListParams = {
  limit?: number
  cursor?: string | null
  q?: string
  category_id?: ID
  parent_id?: ID
  type?: ProductType
  seasonal?: boolean
  include_variants?: boolean
  include_archived?: boolean
}

export interface ImportInput {
  products: ProductInput[]
  /** Update products whose SKU exists (otherwise they are skipped). */
  update_existing?: boolean
  /** Validate everything and roll back. */
  dry_run?: boolean
}

export interface ImportRow {
  index: number
  sku: string
  id?: ID
  status: 'created' | 'updated' | 'skipped' | 'error'
  error?: string
  code?: string
}

export interface ImportResult {
  created: number
  updated: number
  skipped: number
  failed: number
  rows: ImportRow[]
}

export interface SearchResult extends Product {
  /** Combined score (exact code/SKU/barcode match = 2). */
  score: number
  trigram_score: number
  /** Cosine similarity when the hybrid (embedding) leg matched. */
  vector_score: number | null
  exact_match: boolean
  quote: Quote
}

export interface SearchResponse {
  query: string
  mode: 'hybrid' | 'trigram'
  model?: string
  data: SearchResult[]
}

// ── pricing ──────────────────────────────────────────────────────────────────────────────────

/** A festival / flash / season price overlay over [starts_at, ends_at). */
export interface PriceEvent {
  id: ID
  /** lower-case slug; Quote.rule = "event:<code>" */
  code: string
  name: string
  name_bn: string
  kind: PriceEventKind
  starts_at: Timestamp
  ends_at: Timestamp
  /** Exactly one of price_minor / percent_off_bps is set (1500 = 15% off). */
  price_minor: number | null
  percent_off_bps: number | null
  currency: Currency
  scope: PriceEventScope
  product_id: ID | null
  category_id: ID | null
  /** Higher wins; same-scope events may not overlap at the same priority (409). */
  priority: number
  /** The branches the promotion is limited to (counter and branch orders there only); empty = every branch and channel. */
  branch_ids: ID[]
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
}

export interface PriceEventInput {
  code: string
  name: string
  name_bn?: string
  kind: PriceEventKind
  starts_at: Timestamp
  ends_at: Timestamp
  price_minor?: number
  percent_off_bps?: number
  currency?: Currency
  scope: PriceEventScope
  product_id?: ID
  category_id?: ID
  priority?: number
  /** Limit the promotion to these branches (flag `stock.branch_pricing`). */
  branch_ids?: ID[]
}

export interface PriceEventPatch {
  version?: number
  name?: string
  name_bn?: string
  kind?: PriceEventKind
  starts_at?: Timestamp
  ends_at?: Timestamp
  price_minor?: number
  percent_off_bps?: number
  priority?: number
  /** Replace the branches; `[]` makes it a promotion for every branch again. */
  branch_ids?: ID[]
}

export type PriceEventListParams = {
  /** RFC 3339 or YYYY-MM-DD (tenant time zone). */
  active_at?: string
  from?: string
  to?: string
  product_id?: ID
  category_id?: ID
  scope?: PriceEventScope
  include_archived?: boolean
  /** The events that apply at this branch (the workspace-wide ones and its own). */
  branch_id?: ID
}

/** A product's regular price at one branch (overrides its list price there; flag `stock.branch_pricing`). */
export interface BranchPrice {
  id: ID
  branch_id: ID
  product_id: ID
  sku: string
  price_minor: number
  /** The product's currency. */
  currency: Currency
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface BranchPriceInput {
  price_minor: number
  /** Optimistic locking of an existing price. */
  version?: number
}

// ── branch transfers ─────────────────────────────────────────────────────────────────────────

export type TransferState = 'requested' | 'dispatched' | 'received' | 'cancelled'

/** One product of a transfer: asked for, sent (set by the dispatch) and counted (set by the receipt). */
export interface TransferLine {
  id: ID
  line_no: number
  product_id: ID
  sku: string
  name: string
  barcode: string | null
  uom: string
  requested_qty: Qty
  dispatched_qty: Qty | null
  received_qty: Qty | null
  /** received − dispatched once received: negative = short (written off), positive = surplus (adjusted in). */
  discrepancy_qty: Qty | null
}

/**
 * Goods asked for from one branch's warehouse into another's, through transit (flag `stock.branch_transfers`):
 * requested → dispatched → received, or cancelled. The destination requests and receives, the source dispatches.
 */
export interface Transfer {
  id: ID
  /** TR-<year>-NNNN */
  number: string
  state: TransferState
  source_branch_id: ID
  source_warehouse_id: ID
  destination_branch_id: ID
  destination_warehouse_id: ID
  note: string
  cancel_reason: string
  requested_by: string
  dispatched_by: string
  received_by: string
  dispatch_operation_id: ID | null
  receive_operation_id: ID | null
  write_off_operation_id: ID | null
  adjustment_operation_id: ID | null
  return_operation_id: ID | null
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  dispatched_at: Timestamp | null
  received_at: Timestamp | null
  cancelled_at: Timestamp | null
  lines: TransferLine[]
}

/** Each side is a branch (its default warehouse) or a warehouse (its branch). */
export interface TransferInput {
  source_branch_id?: ID
  source_warehouse_id?: ID
  destination_branch_id?: ID
  destination_warehouse_id?: ID
  note?: string
  lines: { product_id: ID; qty: QtyInput }[]
}

/** A quantity of one transfer line, by line_id or product_id. */
export interface TransferCount {
  line_id?: ID
  product_id?: ID
  qty: QtyInput
}

export type TransferListParams = {
  limit?: number
  cursor?: string | null
  state?: TransferState
  /** Either side. */
  branch_id?: ID
}

// ── branches, warehouses, locations, quants, moves ───────────────────────────────────────────

/**
 * A shop, outlet or office of the workspace: the dimension orders, stock operations and journal lines are reported
 * by (public beta, track B1). Every workspace has exactly one default branch (it cannot be archived) and every
 * branch one default warehouse, where its sales ship from. Weekday keys of `opening_hours` are mon…sun; a value is
 * "HH:MM-HH:MM" or "closed".
 */
export interface Branch {
  id: ID
  code: string
  name: string
  address: Address
  trade_licence: string
  /** VAT registration (Business Identification Number); "" when the outlet has none. */
  bin: string
  phone: string
  opening_hours: Record<string, string>
  /** IANA zone, e.g. Asia/Dhaka. */
  timezone: string
  is_default: boolean
  default_warehouse_id: ID | null
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
}

/** POST /branches. `warehouse_id` adopts an existing warehouse as the branch's default (not another branch's default); without one a warehouse with the branch's code is created. */
export interface BranchInput {
  code: string
  name: string
  address?: Address
  trade_licence?: string
  bin?: string
  phone?: string
  opening_hours?: Record<string, string>
  timezone?: string
  is_default?: boolean
  warehouse_id?: ID
}

/** PATCH /branches/{id}. `archived: true` archives (422 `default_branch` for the default one, `branch_has_stock` while its warehouses hold stock); false restores. */
export interface BranchPatch {
  name?: string
  address?: Address
  trade_licence?: string
  bin?: string
  phone?: string
  opening_hours?: Record<string, string>
  timezone?: string
  is_default?: boolean
  default_warehouse_id?: ID
  archived?: boolean
}

export interface Warehouse {
  id: ID
  /** The branch the warehouse belongs to. */
  branch_id: ID
  code: string
  name: string
  address: Address
  is_default: boolean
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
}

export interface Location {
  id: ID
  warehouse_id: ID | null
  code: string
  name: string
  kind: LocationKind
  /** The warehouse's default stock location. */
  is_primary: boolean
  created_at: Timestamp
  archived_at: Timestamp | null
}

export interface WarehouseDetail extends Warehouse {
  locations: Location[]
}

export interface WarehouseInput {
  code: string
  name: string
  address?: Address
  is_default?: boolean
  /** Default: the default branch. */
  branch_id?: ID
}

export interface WarehousePatch {
  name?: string
  address?: Address
  is_default?: boolean
  /** Moves the warehouse to another branch (not while it is its branch's default warehouse). */
  branch_id?: ID
  archived?: boolean
}

export interface LocationInput {
  warehouse_id?: ID
  code: string
  name: string
  kind: LocationKind
}

export interface Lot {
  id: ID
  product_id: ID
  code: string
  kind: 'lot' | 'serial'
  /** YYYY-MM-DD */
  expires_on: string | null
  created_at: Timestamp
}

export interface LotInput {
  product_id: ID
  code: string
  expires_on?: string
}

export interface Quant {
  id: ID
  product_id: ID
  sku: string
  product_name: string
  location_id: ID
  location_code: string
  warehouse_id: ID | null
  warehouse_code?: string
  lot_id: ID | null
  lot_code?: string
  qty: Qty
  reserved_qty: Qty
  available_qty: Qty
  updated_at: Timestamp
}

export type QuantListParams = {
  product_id?: ID
  warehouse_id?: ID
  location_id?: ID
  /** Default true: hide empty quants. */
  nonzero?: boolean
  limit?: number
}

export interface Move {
  id: ID
  operation_id: ID
  /** The operation's branch. */
  branch_id: ID
  product_id: ID
  sku?: string
  qty: Qty
  from_location_id: ID
  to_location_id: ID
  state: MoveState
  kind: OperationKind
  ref: string
  lot_id: ID | null
  unit_cost_minor: number
  currency: Currency
  done_at: Timestamp | null
  created_at: Timestamp
}

/** A group of moves done together (Odoo "picking"). */
export interface Operation {
  id: ID
  kind: OperationKind
  state: 'draft' | 'done' | 'cancelled'
  ref: string
  /** The branch the operation was done for (its warehouse's, or the explicit `branch_id` of POST /moves). */
  branch_id: ID
  warehouse_id: ID | null
  reservation_id: ID | null
  purchase_order_id: ID | null
  note: string
  created_by: string
  created_at: Timestamp
  done_at: Timestamp | null
  cancelled_at: Timestamp | null
  moves: Move[]
}

export interface OperationLineInput {
  product_id: ID
  /** Quantity moved; for adjustments the signed delta (or use counted_qty). */
  qty?: QtyInput
  /** Adjustments: set on-hand to this count. */
  counted_qty?: QtyInput
  /** Adjustment / write-off / receipt target: a location, or a warehouse (its primary stock location). */
  location_id?: ID
  warehouse_id?: ID
  /** Transfers. */
  from_location_id?: ID
  to_location_id?: ID
  from_warehouse_id?: ID
  to_warehouse_id?: ID
  lot_id?: ID
  /** Receipts of lot/serial-tracked products (flag stock.lots_serials). */
  lot_code?: string
  lot_expires_on?: string
  /** Receipts: purchase cost (updates the moving average). */
  unit_cost_minor?: number
}

/** POST /moves — an internal transfer, inventory adjustment, write-off or manual receipt, done immediately. */
export interface OperationInput {
  kind: 'transfer' | 'adjustment' | 'write_off' | 'receipt'
  ref?: string
  note?: string
  /**
   * The branch the operation is done for: lines that name neither a location nor a warehouse land in (transfers:
   * leave from) its default warehouse; any line whose warehouse (the one it counts, receives into, writes off from
   * or, for a transfer, leaves from) is in another branch is 422 `branch_mismatch`; a transfer may send goods to
   * another branch's warehouse. Default: the warehouse's branch.
   */
  branch_id?: ID
  lines: OperationLineInput[]
}

export type MoveListParams = {
  limit?: number
  cursor?: string | null
  product_id?: ID
  location_id?: ID
  operation_id?: ID
  /** The operation's branch. */
  branch_id?: ID
  kind?: OperationKind
  state?: MoveState
  ref?: string
}

export type OperationListParams = {
  limit?: number
  cursor?: string | null
  kind?: OperationKind
  state?: string
  ref?: string
  warehouse_id?: ID
  branch_id?: ID
}

// ── reservations ─────────────────────────────────────────────────────────────────────────────

export interface ReservationLine {
  product_id: ID
  warehouse_id: ID
  location_id: ID | null
  lot_id: ID | null
  qty: Qty
  line_no: number
}

export interface Reservation {
  id: ID
  /** Idempotency key: "order:<id>", "live:<session>:<comment>", … */
  ref: string
  state: ReservationState
  expires_at: Timestamp | null
  release_reason: string
  committed_operation_id: ID | null
  returned_operation_id: ID | null
  created_at: Timestamp
  updated_at: Timestamp
  committed_at: Timestamp | null
  released_at: Timestamp | null
  lines: ReservationLine[]
}

export interface ReservationInput {
  ref: string
  /**
   * `warehouse_id` absent = stock chooses: the default warehouse when it can serve the whole line, else the first
   * other warehouse that can, else the line is split across warehouses (default first). Matches `available`
   * without a warehouse, which sums every warehouse.
   */
  lines: { product_id: ID; warehouse_id?: ID; qty: QtyInput }[]
  /** Absent = the reservation_ttl_minutes setting; 0 = no expiry. */
  ttl_minutes?: number
}

export type ReservationListParams = {
  limit?: number
  cursor?: string | null
  state?: ReservationState
  /** Prefix match ("live:" lists live-stream locks). */
  ref?: string
}

// ── purchasing ───────────────────────────────────────────────────────────────────────────────

export interface ReorderRule {
  id: ID
  product_id: ID
  warehouse_id: ID
  min_qty: Qty
  max_qty: Qty
  multiple_qty: Qty
  vendor_contact_id: ID | null
  vendor_name: string
  active: boolean
  /** Fired and waiting for the forecast to recover above min. */
  triggered: boolean
  last_triggered_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface ReorderRuleInput {
  product_id: ID
  /** Default warehouse when omitted. */
  warehouse_id?: ID
  min_qty: QtyInput
  max_qty: QtyInput
  multiple_qty?: QtyInput
  vendor_contact_id?: ID
  vendor_name?: string
  active?: boolean
}

/** One product × warehouse below its reorder point (GET /v1/stock/low-stock). */
export interface LowStockItem {
  product_id: ID
  sku: string
  name: string
  warehouse_id: ID
  warehouse_code: string
  warehouse_name: string
  on_hand: Qty
  reserved: Qty
  /** on hand − reserved */
  available: Qty
  /** open (draft / sent) purchase orders */
  incoming: Qty
  /** available + incoming */
  forecast: Qty
  /** The rule's min_qty, or the low_stock_threshold setting. */
  threshold: Qty
  /** reorder_rule: forecast < min_qty; low_stock_threshold: available < threshold (products without a rule). */
  source: 'reorder_rule' | 'low_stock_threshold'
  rule_id: ID | null
  suggested_qty: Qty
  out_of_stock: boolean
}

export interface LowStockReport {
  /** The tenant's low_stock_threshold setting ("0" = off). */
  low_stock_threshold: Qty
  /** Lowest available first. */
  data: LowStockItem[]
}

export type ReorderRulePatch = Partial<Omit<ReorderRuleInput, 'product_id' | 'warehouse_id'>>

export interface ReorderResult {
  /** Product × warehouse stock levels evaluated (every stockable product with stock, an open PO or a rule, per warehouse) — not the number of rules. */
  checked: number
  triggered: number
  low_stock: number
  purchase_order_ids: ID[]
  triggered_skus: string[]
  purchase_orders_disabled?: boolean
}

export interface PurchaseOrderLine {
  id: ID
  line_no: number
  product_id: ID
  sku?: string
  qty: Qty
  qty_received: Qty
  unit_cost_minor: number
}

export interface PurchaseOrder {
  id: ID
  /** PO-2026-0001 */
  number: string
  state: PurchaseOrderState
  /** crm contact of the supplier (required with vendor_name to send). */
  vendor_contact_id: ID | null
  vendor_name: string
  warehouse_id: ID
  currency: Currency
  total_minor: number
  /** YYYY-MM-DD */
  expected_on: string | null
  origin: 'manual' | 'reorder' | 'import' | 'seed'
  note: string
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  sent_at: Timestamp | null
  received_at: Timestamp | null
  cancelled_at: Timestamp | null
  /** Present on GET /purchase-orders/{id} and mutations; null in list responses. */
  lines: PurchaseOrderLine[] | null
}

export interface POLineInput {
  product_id: ID
  qty: QtyInput
  /** Default: the product's moving-average cost. */
  unit_cost_minor?: number
}

export interface POInput {
  vendor_contact_id?: ID
  vendor_name?: string
  warehouse_id?: ID
  currency?: Currency
  expected_on?: string
  note?: string
  lines: POLineInput[]
}

export interface POPatch {
  version?: number
  vendor_contact_id?: ID
  vendor_name?: string
  expected_on?: string
  note?: string
  /** Replaces every line. */
  lines?: POLineInput[]
}

export interface POReceiveInput {
  /** Omit to receive everything outstanding. */
  lines?: { line_id: ID; qty: QtyInput; lot_code?: string; lot_expires_on?: string }[]
}

export type POListParams = {
  limit?: number
  cursor?: string | null
  state?: PurchaseOrderState
  warehouse_id?: ID
  vendor_contact_id?: ID
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

const P = '/v1/stock'

export const stock = {
  // ── categories ──
  listCategories: (c: OwletlyClient, params?: { include_archived?: boolean }, opts?: Opts) =>
    c.get<List<Category>>(`${P}/categories`, { ...opts, query: params }),
  createCategory: (c: OwletlyClient, input: CategoryInput, opts?: Opts) => c.post<Category>(`${P}/categories`, input, { idempotencyKey: true, ...opts }),
  updateCategory: (c: OwletlyClient, id: ID, input: CategoryPatch, opts?: Opts) => c.patch<Category>(`${P}/categories/${enc(id)}`, input, opts),

  // ── products ──
  listProducts: (c: OwletlyClient, params?: ProductListParams, opts?: Opts) => c.page<Product>(`${P}/products`, params, opts),
  getProduct: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<ProductDetail>(`${P}/products/${enc(id)}`, opts),
  createProduct: (c: OwletlyClient, input: ProductInput, opts?: Opts) =>
    c.post<ProductDetail>(`${P}/products`, input, { idempotencyKey: true, ...opts }),
  updateProduct: (c: OwletlyClient, id: ID, input: ProductPatch, opts?: Opts) => c.patch<ProductDetail>(`${P}/products/${enc(id)}`, input, opts),
  /** Archives (soft delete; frees its live codes). */
  archiveProduct: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<Product>(`${P}/products/${enc(id)}`, opts),
  restoreProduct: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Product>(`${P}/products/${enc(id)}/restore`, undefined, opts),
  listVariants: (c: OwletlyClient, id: ID, params?: { include_archived?: boolean }, opts?: Opts) =>
    c.get<List<Product>>(`${P}/products/${enc(id)}/variants`, { ...opts, query: params }),
  addVariant: (c: OwletlyClient, id: ID, input: VariantInput, opts?: Opts) =>
    c.post<Product>(`${P}/products/${enc(id)}/variants`, input, { idempotencyKey: true, ...opts }),
  /** Replaces the product's live/chat codes. */
  setCodes: (c: OwletlyClient, id: ID, codes: string[], opts?: Opts) => c.put<ProductDetail>(`${P}/products/${enc(id)}/codes`, { codes }, opts),
  productStock: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.get<{ product_id: ID; stock: StockLevel[] | null; variant_stock?: Record<ID, StockLevel[]> }>(`${P}/products/${enc(id)}/stock`, opts),
  /** Bulk create (or update with update_existing) up to 500 products; bad rows are reported, not fatal. */
  importProducts: (c: OwletlyClient, input: ImportInput, opts?: Opts) =>
    c.post<ImportResult>(`${P}/products/import`, input, { idempotencyKey: true, ...opts }),
  /** Live/chat code ("A12", "#a12") or barcode → product. */
  lookup: (c: OwletlyClient, code: string, opts?: Opts) => c.get<Product>(`${P}/lookup`, { ...opts, query: { code } }),
  byBarcode: (c: OwletlyClient, barcode: string, opts?: Opts) => c.get<Product>(`${P}/barcodes/${enc(barcode)}`, opts),
  /** Hybrid search (trigram over name/name_bn/sku/codes + embeddings when stock.vector_search is on). */
  search: (c: OwletlyClient, q: string, params?: { limit?: number }, opts?: Opts) =>
    c.get<SearchResponse>(`${P}/search`, { ...opts, query: { q, ...params } }),

  // ── pricing ──
  /** Quote preview; `at` is RFC 3339 or YYYY-MM-DD in the tenant time zone (default: now); `branchId` prices at a branch. */
  quote: (c: OwletlyClient, productId: ID, at?: string, opts?: Opts & { branchId?: ID }) => {
    const { branchId, ...rest } = opts ?? {}
    return c.get<Quote>(`${P}/quote`, { ...rest, query: { product_id: productId, at, branch_id: branchId } })
  },
  listPriceEvents: (c: OwletlyClient, params?: PriceEventListParams, opts?: Opts) =>
    c.get<List<PriceEvent>>(`${P}/price-events`, { ...opts, query: params }),
  getPriceEvent: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<PriceEvent>(`${P}/price-events/${enc(id)}`, opts),
  createPriceEvent: (c: OwletlyClient, input: PriceEventInput, opts?: Opts) =>
    c.post<PriceEvent>(`${P}/price-events`, input, { idempotencyKey: true, ...opts }),
  updatePriceEvent: (c: OwletlyClient, id: ID, input: PriceEventPatch, opts?: Opts) =>
    c.patch<PriceEvent>(`${P}/price-events/${enc(id)}`, input, opts),
  deletePriceEvent: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${P}/price-events/${enc(id)}`, opts),
  /** Branch prices (flag `stock.branch_pricing`; a branch-scoped caller sees their branches'). */
  listBranchPrices: (c: OwletlyClient, params?: { branch_id?: ID; product_id?: ID }, opts?: Opts) =>
    c.get<List<BranchPrice>>(`${P}/branch-prices`, { ...opts, query: params }),
  setBranchPrice: (c: OwletlyClient, branchId: ID, productId: ID, input: BranchPriceInput, opts?: Opts) =>
    c.put<BranchPrice>(`${P}/branches/${enc(branchId)}/prices/${enc(productId)}`, input, opts),
  /** Removes the branch's price: the product's list price applies there again. Idempotent. */
  deleteBranchPrice: (c: OwletlyClient, branchId: ID, productId: ID, opts?: Opts) =>
    c.delete<void>(`${P}/branches/${enc(branchId)}/prices/${enc(productId)}`, opts),

  // ── branches ──
  /** The workspace's branches, the default first (archived ones with `include_archived`). */
  listBranches: (c: OwletlyClient, params?: { include_archived?: boolean }, opts?: Opts) =>
    c.get<List<Branch>>(`${P}/branches`, { ...opts, query: params }),
  getBranch: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Branch>(`${P}/branches/${enc(id)}`, opts),
  createBranch: (c: OwletlyClient, input: BranchInput, opts?: Opts) => c.post<Branch>(`${P}/branches`, input, { idempotencyKey: true, ...opts }),
  updateBranch: (c: OwletlyClient, id: ID, input: BranchPatch, opts?: Opts) => c.patch<Branch>(`${P}/branches/${enc(id)}`, input, opts),

  // ── warehouses & locations ──
  listWarehouses: (c: OwletlyClient, params?: { include_archived?: boolean }, opts?: Opts) =>
    c.get<List<Warehouse>>(`${P}/warehouses`, { ...opts, query: params }),
  getWarehouse: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<WarehouseDetail>(`${P}/warehouses/${enc(id)}`, opts),
  createWarehouse: (c: OwletlyClient, input: WarehouseInput, opts?: Opts) =>
    c.post<WarehouseDetail>(`${P}/warehouses`, input, { idempotencyKey: true, ...opts }),
  updateWarehouse: (c: OwletlyClient, id: ID, input: WarehousePatch, opts?: Opts) =>
    c.patch<WarehouseDetail>(`${P}/warehouses/${enc(id)}`, input, opts),
  listLocations: (c: OwletlyClient, params?: { warehouse_id?: ID; kind?: LocationKind }, opts?: Opts) =>
    c.get<List<Location>>(`${P}/locations`, { ...opts, query: params }),
  createLocation: (c: OwletlyClient, input: LocationInput, opts?: Opts) => c.post<Location>(`${P}/locations`, input, { idempotencyKey: true, ...opts }),

  // ── stock levels ──
  /** Products below their reorder point (rule min_qty or the low_stock_threshold setting); read-only. */
  lowStock: (c: OwletlyClient, warehouseId?: ID, opts?: Opts) =>
    c.get<LowStockReport>(`${P}/low-stock`, { ...opts, query: warehouseId ? { warehouse_id: warehouseId } : undefined }),
  listQuants: (c: OwletlyClient, params?: QuantListParams, opts?: Opts) => c.get<List<Quant>>(`${P}/quants`, { ...opts, query: params }),
  /** Per-warehouse levels for up to 200 products: {data: {<product_id>: StockLevel[]}}. */
  stockLevels: (c: OwletlyClient, productIds: ID[], opts?: Opts) =>
    c.get<{ data: Record<ID, StockLevel[]> }>(`${P}/stock-levels`, { ...opts, query: { product_id: productIds.join(',') } }),
  available: (c: OwletlyClient, productId: ID, warehouseId?: ID, opts?: Opts) =>
    c.get<{ product_id: ID; warehouse_id: ID | null; available: Qty }>(`${P}/available`, {
      ...opts,
      query: { product_id: productId, warehouse_id: warehouseId },
    }),

  // ── moves & operations ──
  listMoves: (c: OwletlyClient, params?: MoveListParams, opts?: Opts) => c.page<Move>(`${P}/moves`, params, opts),
  /** Transfer / adjustment / write-off / manual receipt (applied immediately). */
  createOperation: (c: OwletlyClient, input: OperationInput, opts?: Opts) =>
    c.post<Operation>(`${P}/moves`, input, { idempotencyKey: true, ...opts }),
  listOperations: (c: OwletlyClient, params?: OperationListParams, opts?: Opts) => c.page<Operation>(`${P}/operations`, params, opts),
  getOperation: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Operation>(`${P}/operations/${enc(id)}`, opts),

  // ── reservations ──
  listReservations: (c: OwletlyClient, params?: ReservationListParams, opts?: Opts) => c.page<Reservation>(`${P}/reservations`, params, opts),
  getReservation: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Reservation>(`${P}/reservations/${enc(id)}`, opts),
  /** Manual hold (phone order). Idempotent by ref; 422 insufficient_stock when any line cannot be met. */
  createReservation: (c: OwletlyClient, input: ReservationInput, opts?: Opts) =>
    c.post<Reservation>(`${P}/reservations`, input, { idempotencyKey: true, ...opts }),
  releaseReservation: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Reservation>(`${P}/reservations/${enc(id)}/release`, reason ? { reason } : undefined, opts),
  commitReservation: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Reservation>(`${P}/reservations/${enc(id)}/commit`, undefined, opts),

  // ── lots ──
  listLots: (c: OwletlyClient, productId?: ID, opts?: Opts) => c.get<List<Lot>>(`${P}/lots`, { ...opts, query: { product_id: productId } }),
  createLot: (c: OwletlyClient, input: LotInput, opts?: Opts) => c.post<Lot>(`${P}/lots`, input, { idempotencyKey: true, ...opts }),

  // ── branch transfers ──
  listTransfers: (c: OwletlyClient, params?: TransferListParams, opts?: Opts) => c.page<Transfer>(`${P}/transfers`, params, opts),
  getTransfer: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Transfer>(`${P}/transfers/${enc(id)}`, opts),
  /** Ask for goods into the destination (the caller's branch). */
  createTransfer: (c: OwletlyClient, input: TransferInput, opts?: Opts) =>
    c.post<Transfer>(`${P}/transfers`, input, { idempotencyKey: true, ...opts }),
  /** Send the goods to transit; lines not named leave at their requested quantity (0 = not sent). */
  dispatchTransfer: (c: OwletlyClient, id: ID, lines?: TransferCount[], opts?: Opts) =>
    c.post<Transfer>(`${P}/transfers/${enc(id)}/dispatch`, lines ? { lines } : undefined, { idempotencyKey: true, ...opts }),
  /** Count the goods in: every line that was sent (0 when nothing of it arrived); omit to receive everything as sent. */
  receiveTransfer: (c: OwletlyClient, id: ID, lines?: TransferCount[], opts?: Opts) =>
    c.post<Transfer>(`${P}/transfers/${enc(id)}/receive`, lines ? { lines } : undefined, { idempotencyKey: true, ...opts }),
  /** Cancel a request, or take dispatched goods back from transit (the source). */
  cancelTransfer: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Transfer>(`${P}/transfers/${enc(id)}/cancel`, { reason }, opts),

  // ── reorder rules ──
  listReorderRules: (c: OwletlyClient, params?: { product_id?: ID; warehouse_id?: ID }, opts?: Opts) =>
    c.get<List<ReorderRule>>(`${P}/reorder-rules`, { ...opts, query: params }),
  createReorderRule: (c: OwletlyClient, input: ReorderRuleInput, opts?: Opts) =>
    c.post<ReorderRule>(`${P}/reorder-rules`, input, { idempotencyKey: true, ...opts }),
  updateReorderRule: (c: OwletlyClient, id: ID, input: ReorderRulePatch, opts?: Opts) =>
    c.patch<ReorderRule>(`${P}/reorder-rules/${enc(id)}`, input, opts),
  deleteReorderRule: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${P}/reorder-rules/${enc(id)}`, opts),
  /** Evaluate reorder rules + low-stock threshold now (draft POs, stock.reorder.triggered). */
  runReorder: (c: OwletlyClient, opts?: Opts) => c.post<ReorderResult>(`${P}/reorder-rules/run`, undefined, opts),

  // ── purchase orders ──
  listPurchaseOrders: (c: OwletlyClient, params?: POListParams, opts?: Opts) => c.page<PurchaseOrder>(`${P}/purchase-orders`, params, opts),
  getPurchaseOrder: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<PurchaseOrder>(`${P}/purchase-orders/${enc(id)}`, opts),
  createPurchaseOrder: (c: OwletlyClient, input: POInput, opts?: Opts) =>
    c.post<PurchaseOrder>(`${P}/purchase-orders`, input, { idempotencyKey: true, ...opts }),
  updatePurchaseOrder: (c: OwletlyClient, id: ID, input: POPatch, opts?: Opts) =>
    c.patch<PurchaseOrder>(`${P}/purchase-orders/${enc(id)}`, input, opts),
  sendPurchaseOrder: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<PurchaseOrder>(`${P}/purchase-orders/${enc(id)}/send`, undefined, opts),
  /** Partial receipts keep the PO "sent"; the last one marks it "received". */
  receivePurchaseOrder: (c: OwletlyClient, id: ID, input?: POReceiveInput, opts?: Opts) =>
    c.post<PurchaseOrder>(`${P}/purchase-orders/${enc(id)}/receive`, input ?? {}, opts),
  cancelPurchaseOrder: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.post<PurchaseOrder>(`${P}/purchase-orders/${enc(id)}/cancel`, undefined, opts),
}

export type StockApi = typeof stock

/** Query keys, so invalidation stays consistent across apps. */
export const stockKeys = {
  all: ['stock'] as const,
  categories: () => ['stock', 'categories'] as const,
  products: (params?: ProductListParams) => ['stock', 'products', params ?? {}] as const,
  product: (id: ID) => ['stock', 'product', id] as const,
  variants: (id: ID) => ['stock', 'product', id, 'variants'] as const,
  search: (q: string) => ['stock', 'search', q] as const,
  quote: (productId: ID, at?: string) => ['stock', 'quote', productId, at ?? 'now'] as const,
  priceEvents: (params?: PriceEventListParams) => ['stock', 'price-events', params ?? {}] as const,
  branchPrices: (params?: { branch_id?: ID; product_id?: ID }) => ['stock', 'branch-prices', params ?? {}] as const,
  transfers: (params?: TransferListParams) => ['stock', 'transfers', params ?? {}] as const,
  transfer: (id: ID) => ['stock', 'transfer', id] as const,
  branches: () => ['stock', 'branches'] as const,
  warehouses: () => ['stock', 'warehouses'] as const,
  locations: (warehouseId?: ID) => ['stock', 'locations', warehouseId ?? 'all'] as const,
  quants: (params?: QuantListParams) => ['stock', 'quants', params ?? {}] as const,
  stockLevels: (productIds: ID[]) => ['stock', 'stock-levels', [...productIds].sort()] as const,
  lowStock: (warehouseId?: ID) => ['stock', 'low-stock', warehouseId ?? 'all'] as const,
  moves: (params?: MoveListParams) => ['stock', 'moves', params ?? {}] as const,
  operations: (params?: OperationListParams) => ['stock', 'operations', params ?? {}] as const,
  reservations: (params?: ReservationListParams) => ['stock', 'reservations', params ?? {}] as const,
  lots: (productId?: ID) => ['stock', 'lots', productId ?? 'all'] as const,
  reorderRules: () => ['stock', 'reorder-rules'] as const,
  purchaseOrders: (params?: POListParams) => ['stock', 'purchase-orders', params ?? {}] as const,
  purchaseOrder: (id: ID) => ['stock', 'purchase-order', id] as const,
}

