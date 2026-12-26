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
import type { ID, List } from '../types'
import type { Branch, BranchInput, BranchPatch, BranchPrice, BranchPriceInput, Category, CategoryInput, CategoryPatch, ImportInput, ImportResult, Location, LocationInput, LocationKind, Lot, LotInput, LowStockReport, Move, OffSeasonBehavior, Operation, OperationInput, OperationKind, POInput, POPatch, POReceiveInput, PriceEvent, PriceEventInput, PriceEventPatch, PriceEventScope, Product, ProductInput, ProductPatch, ProductType, PurchaseOrder, PurchaseOrderState, Quant, Quote, ReorderResult, ReorderRule, ReorderRuleInput, Reservation, ReservationState, SearchResponse, StockLevel, Transfer, TransferCount, TransferInput, TransferState, Warehouse, WarehouseInput, WarehousePatch } from '../generated/stock.generated'
export type * from '../generated/stock.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── shared ───────────────────────────────────────────────────────────────────────────────────

/** Decimal quantity as returned by the API ("12", "0.5", "-3"). */
export type Qty = string
/** Quantity input: a number or a decimal string (at most 4 fractional digits). */
export type QtyInput = number | string
export type OffSeasonBehaviorInput = OffSeasonBehavior | 'show_off_price'
export type MoveState = 'draft' | 'reserved' | 'done' | 'cancelled'

/** Rule: "base" | "season" | "off_season" | "pre_order" | "event:<code>". */
export type QuoteRule = 'base' | 'season' | 'off_season' | 'pre_order' | `event:${string}`

export interface ProductDetail extends Product {
  variants: Product[]
  /** Stock of the product (templates: summed over variants). */
  stock: StockLevel[] | null
  /** Current quote. */
  quote: Quote
  /** Templates only: stock per variant id. */
  variant_stock?: Record<ID, StockLevel[]>
}

export type VariantInput = Partial<Omit<ProductInput, 'variants' | 'category_code'>> & {
  attributes: Record<string, string>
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

export type TransferListParams = {
  limit?: number
  cursor?: string | null
  state?: TransferState
  /** Either side. */
  branch_id?: ID
}

export interface WarehouseDetail extends Warehouse {
  locations: Location[]
}

export type QuantListParams = {
  product_id?: ID
  warehouse_id?: ID
  location_id?: ID
  /** Default true: hide empty quants. */
  nonzero?: boolean
  limit?: number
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

export type ReorderRulePatch = Partial<Omit<ReorderRuleInput, 'product_id' | 'warehouse_id'>>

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

