/**
 * sales — orders, quotes, returns and the sales dashboard (/v1/sales/…).
 *
 * Mirrors services/core/internal/modules/sales (http.go). Money is always `<name>_minor` (integer paisa)
 * + `currency`; quantities are decimal strings ("2", "1.5"). Prices ALWAYS come from the catalog: send
 * `expected_unit_price_minor` (the price the customer was shown) to get 422 `price_changed` instead of
 * silently charging a different price. Docs: kb/architecture/modules/sales.md.
 *
 * Error codes (problem+json `code`): invalid_transition, version_conflict, product_unavailable,
 * price_changed, insufficient_stock, vouchers_unavailable, voucher_not_found, voucher_expired,
 * voucher_already_redeemed, voucher_min_order_not_met, voucher_not_for_this_customer, order_not_editable,
 * order_not_draft, order_empty, manual_discounts_disabled, catalog_unavailable, inventory_unavailable,
 * returns_disabled, order_not_delivered, nothing_to_return, invalid_return_transition, return_not_editable,
 * tracking_not_allowed, variant_required (a template product was ordered: pick one of its variants),
 * pickup_unavailable (delivery_method pickup where the shop offers none), shipping_operator_set (PUT
 * settings/shipping in Bangladesh), setting_operator_only.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, OrderStatus, Page, Timestamp } from '../types'
import type { CreateOrderInput, CreateReturnInput, LineInput, Order, ReasonInput, ReturnLine, SalesChannel, SalesMeta, SalesStats, ShippingSettings, TransitionInput, UpdateOrderInput } from '../generated/sales.generated'
export type * from '../generated/sales.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PostOpts = Omit<RequestOptions, 'body'>
/** Channels an order can be CREATED in through the API ('marketplace' orders are imported by owletly connect only). */
export type CreatableSalesChannel = Exclude<SalesChannel, 'marketplace'>
/** Stored payment method; inputs also accept a provider (bkash, nagad, card, bank, cash) → prepaid. */
export type PaymentMethod = 'cod' | 'prepaid' | 'partial'
/** ship (default) | pickup — pickup exists only outside Bangladesh when the shop offers it. */
export type OrderDeliveryMethod = 'ship' | 'pickup'
export type ReturnState = 'requested' | 'received' | 'refunded' | 'rejected'
export type ReturnOrigin = 'customer' | 'courier'

export type OrderListParams = {
  limit?: number
  cursor?: string | null
  /** One status or a comma-separated list. */
  status?: OrderStatus | string
  channel?: SalesChannel
  contact_id?: ID
  /** Marketplace orders from one channel platform (source.marketplace.platform, e.g. daraz). */
  platform?: string
  /** Marketplace orders from one connect connection. */
  connection_id?: ID
  /** Orders of one branch. */
  branch_id?: ID
  /** YYYY-MM-DD (a business date of the workspace's zone, inclusive; BUG-1043) or RFC 3339. */
  from?: string
  to?: string
  /** Order number, customer name or phone. */
  q?: string
}

export interface SalesReturn {
  id: ID
  /** RET-2026-000001 */
  number: string
  order_id: ID
  order_number: string
  state: ReturnState
  origin: ReturnOrigin
  reason: string
  restock: boolean
  currency: Currency
  refund_minor: number
  notes: string
  rejection_reason: string
  requested_at: Timestamp
  received_at: Timestamp | null
  refunded_at: Timestamp | null
  rejected_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
  version: number
  allowed_states: ReturnState[]
  lines: ReturnLine[]
}

export interface UpdateReturnInput {
  reason?: string
  notes?: string
  restock?: boolean
  refund_minor?: number
  version?: number
}

export type ReturnListParams = {
  limit?: number
  cursor?: string | null
  state?: ReturnState
  order_id?: ID
}

/** GET /stats: optionally one branch's dashboard (public beta B2). */
export type SalesStatsParams = {
  /** One branch's figures; outside a branch-scoped caller's branches it is 403 `branch_forbidden`. */
  branch_id?: ID
}

/** PUT /v1/sales/settings/shipping (permission `sales.settings.manage`): any subset; other keys are 403. */
export type ShippingSettingsUpdate = Partial<
  Pick<ShippingSettings, 'shipping_flat_rate_minor' | 'free_delivery_over_minor' | 'pickup_enabled' | 'pickup_instructions' | 'ship_to_countries'>
>

const order = (id: ID) => `/v1/sales/orders/${encodeURIComponent(id)}`
const ret = (id: ID) => `/v1/sales/returns/${encodeURIComponent(id)}`

export const sales = {
  // ── orders ──
  listOrders: (c: OwletlyClient, params?: OrderListParams, opts?: Opts) => c.page<Order>('/v1/sales/orders', params, opts),
  getOrder: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Order>(order(id), opts),
  getOrderByNumber: (c: OwletlyClient, number: string, opts?: Opts) =>
    c.get<Order>(`/v1/sales/orders/by-number/${encodeURIComponent(number)}`, opts),
  /** Prices an order exactly like createOrder without saving or reserving anything. */
  quote: (c: OwletlyClient, input: CreateOrderInput, opts?: PostOpts) => c.post<Order>('/v1/sales/quote', input, opts),
  createOrder: (c: OwletlyClient, input: CreateOrderInput, opts?: PostOpts) =>
    c.post<Order>('/v1/sales/orders', input, { idempotencyKey: true, ...opts }),
  updateOrder: (c: OwletlyClient, id: ID, input: UpdateOrderInput, opts?: PostOpts) => c.patch<Order>(order(id), input, opts),
  /**
   * Replaces the lines (re-quoted from the catalog); confirmed orders are re-reserved and emit sales.order.amended.
   * Do not send the voucher gift line (price_rule "voucher_gift"): sales re-adds it. A redeemed voucher keeps its terms.
   */
  replaceLines: (c: OwletlyClient, id: ID, lines: LineInput[], version?: number, opts?: PostOpts) =>
    c.put<Order>(`${order(id)}/lines`, { lines, version }, opts),
  /** draft → pending_verification: re-prices, redeems the voucher, reserves stock. */
  confirmOrder: (c: OwletlyClient, id: ID, input?: ReasonInput, opts?: PostOpts) => c.post<Order>(`${order(id)}/confirm`, input ?? {}, opts),
  cancelOrder: (c: OwletlyClient, id: ID, input?: ReasonInput, opts?: PostOpts) => c.post<Order>(`${order(id)}/cancel`, input ?? {}, opts),
  /** Needs sales.order.transition. */
  transition: (c: OwletlyClient, id: ID, input: TransitionInput, opts?: PostOpts) => c.post<Order>(`${order(id)}/transition`, input, opts),
  attachTracking: (c: OwletlyClient, id: ID, courier: string, trackingId: string, opts?: PostOpts) =>
    c.post<Order>(`${order(id)}/tracking`, { courier, tracking_id: trackingId }, opts),
  recalculate: (c: OwletlyClient, id: ID, opts?: PostOpts) => c.post<Order>(`${order(id)}/recalculate`, {}, opts),

  // ── returns ──
  listReturns: (c: OwletlyClient, params?: ReturnListParams, opts?: Opts) => c.page<SalesReturn>('/v1/sales/returns', params, opts),
  getReturn: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<SalesReturn>(ret(id), opts),
  createReturn: (c: OwletlyClient, input: CreateReturnInput, opts?: PostOpts) =>
    c.post<SalesReturn>('/v1/sales/returns', input, { idempotencyKey: true, ...opts }),
  updateReturn: (c: OwletlyClient, id: ID, input: UpdateReturnInput, opts?: PostOpts) => c.patch<SalesReturn>(ret(id), input, opts),
  receiveReturn: (c: OwletlyClient, id: ID, input?: { restock?: boolean; version?: number }, opts?: PostOpts) =>
    c.post<SalesReturn>(`${ret(id)}/receive`, input ?? {}, opts),
  refundReturn: (c: OwletlyClient, id: ID, input?: { refund_minor?: number; version?: number }, opts?: PostOpts) =>
    c.post<SalesReturn>(`${ret(id)}/refund`, input ?? {}, opts),
  rejectReturn: (c: OwletlyClient, id: ID, input?: { reason?: string; version?: number }, opts?: PostOpts) =>
    c.post<SalesReturn>(`${ret(id)}/reject`, input ?? {}, opts),

  // ── dashboard ──
  stats: (c: OwletlyClient, params?: SalesStatsParams, opts?: Opts) => c.get<SalesStats>('/v1/sales/stats', { ...opts, query: params }),
  meta: (c: OwletlyClient, opts?: Opts) => c.get<SalesMeta>('/v1/sales/meta', opts),

  // ── shipping (outside Bangladesh: the merchant's own; BUG-0490) ──
  getShipping: (c: OwletlyClient, opts?: Opts) => c.get<ShippingSettings>('/v1/sales/settings/shipping', opts),
  /** 422 `shipping_operator_set` in Bangladesh; needs `sales.settings.manage`. */
  updateShipping: (c: OwletlyClient, input: ShippingSettingsUpdate, opts?: PostOpts) =>
    c.put<ShippingSettings>('/v1/sales/settings/shipping', input, opts),
}

export type SalesApi = typeof sales
export type OrderPage = Page<Order>

/** Query keys, so invalidation stays consistent across apps. */
export const salesKeys = {
  all: ['sales'] as const,
  orders: (params?: OrderListParams) => ['sales', 'orders', params ?? {}] as const,
  order: (id: ID) => ['sales', 'order', id] as const,
  returns: (params?: ReturnListParams) => ['sales', 'returns', params ?? {}] as const,
  return: (id: ID) => ['sales', 'return', id] as const,
  stats: (params?: SalesStatsParams) => ['sales', 'stats', params ?? {}] as const,
  meta: () => ['sales', 'meta'] as const,
  shipping: () => ['sales', 'shipping'] as const,
}
