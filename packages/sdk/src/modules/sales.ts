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
import type { CountryRules } from './checkout'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PostOpts = Omit<RequestOptions, 'body'>

export type SalesChannel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual' | 'marketplace'
/** Channels an order can be CREATED in through the API ('marketplace' orders are imported by owletly connect only). */
export type CreatableSalesChannel = Exclude<SalesChannel, 'marketplace'>
/** Stored payment method; inputs also accept a provider (bkash, nagad, card, bank, cash) → prepaid. */
export type PaymentMethod = 'cod' | 'prepaid' | 'partial'
/**
 * How delivery was priced: Bangladesh's courier zones (`inside_dhaka`, `outside_dhaka`), or outside Bangladesh the
 * merchant's own shipping (`shipping`: the flat rate, free over the threshold) or `pickup` (collected; BUG-0490).
 */
export type DeliveryZone = 'inside_dhaka' | 'outside_dhaka' | 'shipping' | 'pickup'
/** ship (default) | pickup — pickup exists only outside Bangladesh when the shop offers it. */
export type OrderDeliveryMethod = 'ship' | 'pickup'
export type ReservationStatus = 'none' | 'active' | 'committed' | 'released' | 'expired' | 'adopted'
export type ReturnState = 'requested' | 'received' | 'refunded' | 'rejected'
export type ReturnOrigin = 'customer' | 'courier'

export interface Customer {
  name: string
  /** E.164 (+8801XXXXXXXXX). Inputs accept local formats such as 01712345678. */
  phone: string
  email?: string
}

export interface Address {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  /** ISO 3166-1 alpha-2; the workspace's own country by default (BD in Bangladesh). */
  country?: string
  /** International address (outside Bangladesh; added 2026-12-18): second line, city (required instead of a district), state / region. */
  line2?: string
  city?: string
  region?: string
}

export interface OrderSource {
  conversation_id?: string
  live_session_id?: ID | null
  checkout_link_id?: ID | null
  ad_id?: string
  campaign_id?: string
  post_id?: string
  /** The connected channel an imported (channel 'marketplace') order came from — set by owletly connect only. */
  marketplace?: MarketplaceRef
}

/** source.marketplace (server contracts.MarketplaceRef): where an imported order came from and who handles it. */
export interface MarketplaceRef {
  connection_id: ID
  /** connect platform: shopify, woocommerce, daraz, amazon, whop, meta_catalog, google_merchant, aliexpress */
  platform: string
  external_order_id: string
  external_number?: string
  /** The channel collects the buyer's money and pays the merchant out (never courier COD): due_minor is 0 and
   * channel_due_minor is what the channel owes. */
  platform_collected: boolean
  /** The channel ships it (Daraz delivery, Amazon FBA): the merchant never hands it to a courier (409 channel_fulfilled);
   * mark it packed with connect `readyToShip`. */
  fulfilled_by_channel: boolean
  /** How the buyer pays the channel: "cod" = the channel collects cash on delivery (Daraz COD). */
  payment_method?: string
  /** An inclusive channel tax that did not fit the items was taken out of the shipping (the order is tax-exclusive). */
  shipping_tax_minor?: number
  /** Tax the channel charged and remits itself (Amazon marketplace facilitator): outside the order's amounts, which
   * are untaxed (lines code `CHANNEL_REMITTED`). Added 2026-12-05. */
  channel_remitted_tax_minor?: number
}

export interface OrderLine {
  id: ID
  position: number
  /** The product actually sold (the variant when the catalog product has variants). */
  product_id: ID
  /** The variant's template product; null for standalone products. */
  parent_product_id: ID | null
  sku: string
  name: string
  attributes: Record<string, string>
  qty: string
  currency: Currency
  unit_price_minor: number
  /** Snapshotted from the catalog at confirmation when stock exposes cost. */
  unit_cost_minor: number | null
  /** Line discount (total for the line, not per unit). */
  discount_minor: number
  /** This line's share of the order-level discount. */
  order_discount_minor: number
  tax_rate_bp: number
  /** The regime's rate code the line was priced with (VAT15, VAT7_5, VATEX, GST10, GST_FREE, NO_TAX; legacy rows VAT<n>). */
  tax_rule_code: string
  tax_minor: number
  /** qty × unit price − line discount (what the customer saw for the line). */
  amount_minor: number
  /** Excl. VAT, before the order discount (contract OrderLine.LineTotal). */
  line_total_minor: number
  /** Catalog quote rule: base | season | off_season | pre_order | event:<code> | voucher_gift. */
  price_rule: string
  pre_order: boolean
  tracked: boolean
  warehouse_id: ID | null
  note: string
}

export interface StatusChange {
  id: ID
  from_status: OrderStatus | null
  to_status: OrderStatus
  reason: string
  actor_type: string
  actor_id: string
  actor_name: string
  /** Set by the ops action sales.force_transition (state machine bypassed). */
  forced: boolean
  at: Timestamp
}

export interface TaxSummary {
  code: string
  rate_bp: number
  base_minor: number
  tax_minor: number
}

export interface Order {
  /** "00000000-0000-0000-0000-000000000000" on quotes (nothing saved). */
  id: ID
  /** SO-2026-000123 (prefix from the order_prefix setting). Empty on quotes. */
  number: string
  status: OrderStatus
  status_reason: string
  channel: SalesChannel
  /** The branch (stock) the order was taken for; the workspace's default branch unless the creator named one. */
  branch_id: ID
  contact_id: ID | null
  customer: Customer
  shipping_address: Address
  delivery_zone: DeliveryZone
  payment_method: PaymentMethod
  payment_provider: string
  currency: Currency
  vat_inclusive: boolean
  /** Σ (qty × unit price − line discount) — the goods as the customer saw them. */
  items_total_minor: number
  /** Σ line totals excl. VAT. total = subtotal − discount + tax + delivery. */
  subtotal_minor: number
  /** Order-level discount (manual + voucher). */
  discount_minor: number
  manual_discount_minor: number
  voucher_discount_minor: number
  delivery_charge_minor: number
  delivery_charge_override_minor: number | null
  tax_minor: number
  total_minor: number
  /** Advance fees / prepayments still held (never more than paid_minor). */
  advance_paid_minor: number
  /** Money received minus money refunded (books outbound payments, online refunds, lost chargebacks); never negative. */
  paid_minor: number
  /**
   * A late, duplicate or mismatching advance shield holds to refund to the shopper (net of its refunds): left out of
   * paid_minor and due_minor until the order is reinstated (2026-12-18, BUG-1009). Optional for older servers.
   */
  held_minor?: number
  /**
   * What is still to be collected from the customer (cash on delivery while the order is open). 0 for refused,
   * returned and cancelled orders (nothing will be collected) and, normally, for delivered ones (2026-12-01).
   */
  due_minor: number
  /** Money held that the outcome does not justify (paid on a refused / returned / cancelled order, or overpaid): owed back to the customer. */
  refund_due_minor: number
  /**
   * What the CHANNEL owes for a marketplace order whose money it collects (`source.marketplace.platform_collected`,
   * e.g. a Daraz COD order): the total while the order stands, 0 when cancelled / refused / returned. Paid out through
   * the connection's clearing account (connect's order link shows the payout that settled it). 0 for other orders.
   */
  channel_due_minor: number
  cod_collected_minor: number
  /**
   * The part of cod_collected_minor already recorded as a payment of the order (books' echo of the courier's COD
   * collection, net of its refunds), so a delivered order's due_minor subtracts only the rest of the collection
   * (2026-12-22, BUG-1084). Optional for older servers.
   */
  cod_paid_minor?: number
  taxes: TaxSummary[]
  risk_score: number | null
  risk_decision: string
  risk_assessment_id: ID | null
  courier: string
  tracking_id: string
  reservation_ref: string
  reservation_status: ReservationStatus
  source: OrderSource
  voucher_applied: boolean
  /** Staff-only; never present in events. */
  voucher_code?: string
  voucher_redeemed: boolean
  gift_product_id: ID | null
  invoice_id: ID | null
  invoice_number: string
  notes: string
  has_pre_order: boolean
  cancel_reason: string
  /** Demo data created by `owletly seed`. */
  seeded: boolean
  /**
   * Set when the customer's personal data was erased (crm data-subject request): customer, street address and notes
   * are blank; district, amounts and lines remain.
   */
  pii_erased_at: Timestamp | null
  confirmed_at: Timestamp | null
  ready_at: Timestamp | null
  dispatched_at: Timestamp | null
  delivered_at: Timestamp | null
  refused_at: Timestamp | null
  returned_at: Timestamp | null
  cancelled_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
  /** Optimistic lock: send it back as `version` on edits/transitions. */
  version: number
  /** Statuses this order may move to next (contract §7 state machine). */
  allowed_transitions: OrderStatus[]
  lines: OrderLine[]
  /** Present on single-order reads. */
  history?: StatusChange[]
}

export interface LineInput {
  product_id: ID
  qty: string | number
  discount_minor?: number
  /** The unit price the customer was shown; a mismatch is 422 price_changed. */
  expected_unit_price_minor?: number
  warehouse_id?: ID
  note?: string
}

export interface CreateOrderInput {
  channel?: SalesChannel
  contact_id?: ID
  customer?: Partial<Customer>
  shipping_address?: Address
  lines: LineInput[]
  currency?: Currency
  discount_minor?: number
  delivery_charge_override_minor?: number
  payment_method?: string
  prepaid_minor?: number
  notes?: string
  source?: OrderSource
  voucher_code?: string
  /** Body-level idempotency (in addition to the Idempotency-Key header). */
  idempotency_key?: string
  /** Confirm immediately (→ pending_verification; stock reserved). */
  submit?: boolean
  /** `pickup`: collected by the customer (outside Bangladesh, when the shop offers it): no delivery charge, no address. */
  delivery_method?: OrderDeliveryMethod
  /**
   * The branch the order is taken for (default: the workspace's default branch). Lines without a `warehouse_id`
   * ship from the branch's default warehouse. 400 for an unknown branch, 422 `branch_archived`.
   */
  branch_id?: ID
}

export interface UpdateOrderInput {
  customer?: Customer
  shipping_address?: Address
  notes?: string
  discount_minor?: number
  delivery_charge_override_minor?: number
  clear_delivery_override?: boolean
  /** Drafts only; "" removes the voucher. */
  voucher_code?: string
  /** Drafts only. */
  payment_method?: string
  /** Drafts only. */
  channel?: SalesChannel
  /** Before dispatch; outside Bangladesh only (a confirmed order shipped again needs its address). */
  delivery_method?: OrderDeliveryMethod
  reason?: string
  version?: number
}

export interface TransitionInput {
  to: OrderStatus
  reason?: string
  version?: number
  /** With to = dispatched. */
  courier?: string
  tracking_id?: string
}

export interface ReasonInput {
  reason?: string
  version?: number
}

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

export interface ReturnLine {
  id: ID
  order_line_id: ID
  product_id: ID
  sku: string
  name: string
  qty: string
  refund_minor: number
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

export interface CreateReturnInput {
  order_id: ID
  /** Empty = every unit still returnable. */
  lines?: { order_line_id: ID; qty: string | number }[]
  reason?: string
  restock?: boolean
  /**
   * Default: what the customer paid for the returned units, capped at what is still refundable. The refunds of an
   * order's non-rejected returns never exceed its total (400 validation_failed, field code `exceeds_refundable`).
   */
  refund_minor?: number
  notes?: string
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

export interface StatusCount {
  status: OrderStatus
  count: number
}

export interface ChannelGMV {
  channel: SalesChannel
  orders: number
  gmv_minor: number
}

export interface StatsWindow {
  from: Timestamp
  to: Timestamp
  orders: number
  by_status: StatusCount[]
  /** Σ total of confirmed (non-draft, non-cancelled) orders created in the window. */
  gmv_minor: number
  aov_minor: number
  delivered: number
  refused: number
  returned: number
  cancelled: number
  /** delivered / (delivered + refused + returned); null when none finished. */
  delivery_rate: number | null
  by_channel: ChannelGMV[]
  delivered_gmv_minor: number
  /** pending_verification + voice_confirming + advance_required + ready_for_dispatch. */
  pending_action: number
  /**
   * The window's orders in currencies other than `SalesStats.currency`, counted and summed per currency (most orders
   * first) and left out of every figure above (BUG-1025). Empty in a single-currency shop; absent from older servers.
   */
  other_currencies?: CurrencyGMV[]
}

/**
 * A window's volume in one other currency: `orders` counted like `StatsWindow.orders`, `gmv_minor` like its GMV and
 * `by_channel` like its `by_channel`, in that currency (so a page can count every order's channel without adding
 * currencies together). `by_channel` is absent from servers before the BUG-1025 review.
 */
export interface CurrencyGMV {
  currency: Currency
  orders: number
  gmv_minor: number
  by_channel?: ChannelGMV[]
}

/** GET /stats: optionally one branch's dashboard (public beta B2). */
export type SalesStatsParams = {
  /** One branch's figures; outside a branch-scoped caller's branches it is 403 `branch_forbidden`. */
  branch_id?: ID
}

export interface SalesStats {
  today: StatsWindow
  last_7_days: StatsWindow
  last_30_days: StatsWindow
  /** All orders currently in each status. */
  open_by_status: StatusCount[]
  /** The workspace's operating currency: every window figure is in it (other currencies: `other_currencies`). */
  currency: Currency
  generated_at: Timestamp
  /** IANA zone the business days are counted in: the workspace's (BUG-1025). Absent from older servers (Asia/Dhaka). */
  timezone?: string
  /** Today in `timezone`, YYYY-MM-DD. */
  business_date: string
  delivery_charge: SalesDeliveryCharge
  /**
   * The branches the figures cover (B2): the `branch_id` asked for, else a branch-scoped caller's own branches;
   * absent when they are the whole workspace's.
   */
  branch_ids?: ID[]
}

/**
 * What the workspace charges for delivery, by its model (BUG-0490): `bd_zones` in Bangladesh (the inside / outside
 * Dhaka charges, set by the Owletly team) or `merchant_shipping` elsewhere (the shop's own flat rate per order,
 * free-over threshold and pickup, set on the Checkout links page). Only the model's own amounts are sent; `model` is
 * "" (and nothing else is stated) while the workspace's model cannot be read. Servers before 2026-12-18 send only the
 * two Dhaka charges.
 */
export interface SalesDeliveryCharge {
  model?: 'bd_zones' | 'merchant_shipping' | ''
  /** The amounts' currency (the workspace's; "" when the model is unknown). */
  currency?: Currency
  inside_dhaka_minor?: number
  outside_dhaka_minor?: number
  shipping_flat_rate_minor?: number
  /** 0 = no free-shipping threshold. */
  free_delivery_over_minor?: number
  pickup_enabled?: boolean
}

export interface SalesMeta {
  statuses: OrderStatus[]
  transitions: Record<OrderStatus, OrderStatus[]>
  channels: SalesChannel[]
  payment_methods: PaymentMethod[]
  return_states: Record<ReturnState, ReturnState[]>
  settings: {
    order_prefix: string
    delivery_charge_inside_dhaka_minor: number
    delivery_charge_outside_dhaka_minor: number
    inside_dhaka_districts: string[]
    free_delivery_over_minor: number
    vat_inclusive: boolean
    default_tax_bps: number
    verification_mode: 'shield' | 'auto_approve' | 'manual'
    allow_manual_discounts: boolean
    max_lines_per_order: number
    /** Country-locked tax: BD_VAT | AU_GST | UNCONFIGURED ("" when unknown). */
    tax_regime: string
    /** "VAT", "GST", "" (no regime). */
    tax_name: string
    /** false: no tax is computed (no regime for the country, or a declared status that charges none). */
    tax_computed: boolean
    tax_warnings: string[]
    /**
     * The workspace's model (added 2026-12-18, BUG-0490): `bd_district` + `bd_zones` in Bangladesh (the Dhaka charges
     * above); `international` + `merchant_shipping` elsewhere (a city, not a district; an optional phone; the shipping below);
     * "" while the workspace's model cannot be read (creating an order then answers 503 workspace_unavailable).
     */
    address_model?: 'bd_district' | 'international' | ''
    delivery_model?: 'bd_zones' | 'merchant_shipping' | ''
    shipping_flat_rate_minor?: number
    pickup_enabled?: boolean
    ship_to_countries?: string[]
    /** International model only: the address rules of each country shipped to (labels, Australia's states, postcode format). */
    address_countries?: CountryRules[]
  }
  features: { returns: boolean; vouchers: boolean }
}

/**
 * GET / PUT /v1/sales/settings/shipping (added 2026-12-18, BUG-0490). Outside Bangladesh (`model:
 * 'merchant_shipping'`, `editable`) the merchant sets its own shipping: a flat rate per order, free over a threshold,
 * pickup, the countries it ships to. In Bangladesh (`bd_zones`) the inside / outside Dhaka charges are the Owletly
 * team's: read-only here. Both answer 503 `workspace_unavailable` while the workspace's model cannot be read.
 */
export interface ShippingSettings {
  model: 'bd_zones' | 'merchant_shipping'
  country: string
  /** The amounts' currency (the workspace's). */
  currency: string
  editable: boolean
  /** Per order, in minor units; 0 = free shipping. */
  shipping_flat_rate_minor: number
  /** Free once the items total after discounts reaches it; 0 = no threshold. */
  free_delivery_over_minor: number
  pickup_enabled: boolean
  pickup_instructions: string
  /** Own country first (always shipped to), then the others. */
  ship_to_countries: string[]
  delivery_charge_inside_dhaka_minor: number
  delivery_charge_outside_dhaka_minor: number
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
