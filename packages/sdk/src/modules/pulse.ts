/**
 * pulse — ad attribution, funnel and net realised profit (/v1/pulse/…).
 *
 * Mirrors services/core/internal/modules/pulse (http.go, reports.go). Docs: kb/architecture/modules/pulse.md.
 *
 *  - Permissions: reads need `pulse.read` (every role); connecting ad accounts, editing settings and syncing need
 *    `pulse.settings.manage` (owner, admin, marketer).
 *  - Money is `<name>_minor` (integer paisa) + `currency` (the reporting currency, BDT). Rates are basis points
 *    (`*_bp`, 10000 = 100 %); ROAS is a plain ratio (5.5 = ৳5.50 back per ৳1 spent, 0 when nothing was spent).
 *  - Ranges are inclusive calendar days of the workspace's zone (`range.timezone`; Asia/Dhaka in Bangladesh;
 *    `?from=YYYY-MM-DD&to=YYYY-MM-DD`, default the last 30 days, at most 366). `overview` is by event day (revenue on the delivery day, courier fees on the dispatch day,
 *    ad spend on the day Meta billed it); `campaigns`, `channels` and `funnel` are by order cohort, so their
 *    delivered / refused figures keep filling in as parcels arrive (`in_flight` counts orders without an outcome).
 *  - With the `pulse.profit_dashboard` flag off every `profit` field is omitted and `orders`, `orders/{id}/economics`
 *    answer 403 `feature_disabled`.
 *
 * Net realised profit = Σ revenue ex VAT (delivered) − Σ cost of goods (delivered) − Σ ad spend − Σ courier fees
 * (every dispatched parcel) − Σ return fees (refused / returned) − Σ COD fees (delivered) − Σ wallet fees −
 * Σ packaging (every dispatched parcel).
 *
 * Error codes (problem+json `code`): feature_disabled (flag off), setting_operator_only, invalid_settings,
 * fx_rate_missing / fx_rate_invalid (an ad account or order in a foreign currency needs `fx_rates`), plus the
 * platform codes (validation errors carry `errors[]`).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/pulse'

// ── shared ───────────────────────────────────────────────────────────────────────────────────

/** Inclusive range of the workspace's days (its own time zone); a type literal so it is assignable to the client's Query. */
export type RangeParams = {
  /** YYYY-MM-DD (default: 29 days before `to`). */
  from?: string
  /** YYYY-MM-DD (default: today in the workspace's zone). */
  to?: string
}

/** GET /overview: the range, and optionally one branch's figures. */
export type OverviewParams = RangeParams & { branch_id?: ID }

export interface RangeView {
  from: string
  to: string
  days: number
  /** IANA zone the range's days are counted in: the workspace's (Asia/Dhaka in Bangladesh; BUG-1043). */
  timezone?: string
}

export type AdAccountStatus = 'active' | 'paused' | 'error'
export type AttributionModel = 'ref_code' | 'last_touch' | 'first_touch'
export type AlertKind = 'roas_below_threshold' | 'spend_spike' | 'negative_profit'
/** Where a figure came from; `estimate` means the courier / stock ledger has not reported it yet. */
export type CogsSource = 'none' | 'stock' | 'order_lines' | 'catalog'
export type ShippingSource = 'none' | 'estimate' | 'booked' | 'delivered' | 'settled'

// ── overview ─────────────────────────────────────────────────────────────────────────────────

export interface ProfitTiles {
  net_revenue_minor: number
  cogs_minor: number
  shipping_minor: number
  /** Return courier fees of refused / returned parcels. */
  rto_cost_minor: number
  /** COD collection fees + wallet fees. */
  fees_minor: number
  packaging_minor: number
  net_profit_minor: number
  /** Net profit ÷ net revenue, basis points. */
  margin_bp: number
  /** Net revenue ex VAT ÷ ad spend. */
  roas: number
}

export interface Tiles {
  /** Checkout links issued. */
  carts: number
  /** Orders placed (confirmed by the customer). */
  orders: number
  delivered: number
  /** Refused + returned. */
  refused: number
  cancelled: number
  gmv_minor: number
  ad_spend_minor: number
  conversations: number
  /** Orders ÷ conversations (capped at 10000). */
  conversion_bp: number
  /** Delivered ÷ (delivered + refused). */
  delivery_rate_bp: number
  rto_rate_bp: number
  aov_minor: number
  /** Ad spend ÷ orders. */
  cpa_minor: number
  profit?: ProfitTiles
}

export interface DayProfit {
  net_revenue_minor: number
  cogs_minor: number
  shipping_minor: number
  rto_cost_minor: number
  fees_minor: number
  packaging_minor: number
  net_profit_minor: number
}

export interface DayPoint {
  date: string
  carts: number
  orders: number
  delivered: number
  refused: number
  cancelled: number
  gmv_minor: number
  ad_spend_minor: number
  conversations: number
  conversion_bp: number
  profit?: DayProfit
}

export interface Freshness {
  kpis_computed_at: Timestamp | null
  ads_synced_at: Timestamp | null
  ads_synced_through: string | null
  ad_accounts: number
  ad_account_errors: number
}

export interface Overview {
  range: RangeView
  previous_range: RangeView
  currency: Currency
  /**
   * Set when the figures are one branch's (`branch_id` query): aggregated from its orders, so carts and
   * conversations are 0 and `ad_spend_minor` is the ad cost allocated to its orders.
   */
  branch_id?: ID
  profit_enabled: boolean
  totals: Tiles
  /** The equally long period right before `range`, for deltas. */
  previous_totals: Tiles
  /** One point per day of the range (zero-filled). */
  series: DayPoint[]
  freshness: Freshness
}

// ── campaigns ────────────────────────────────────────────────────────────────────────────────

export interface CampaignRow {
  id: ID
  /** Meta campaign id. */
  external_id: string
  name: string
  status: 'active' | 'paused' | 'archived' | (string & {})
  objective: string
  ad_account_id: ID | null
  spend_minor: number
  impressions: number
  clicks: number
  /** Conversations Meta says the ads started. */
  messages: number
  /** Conversations pulse attributed to the campaign. */
  conversations: number
  /** Live (placed, not cancelled) orders attributed to the campaign. */
  orders: number
  delivered: number
  /** Refused + returned. */
  refused: number
  cancelled: number
  in_flight: number
  /** Ex-VAT revenue of every live order: what the ad claims. */
  revenue_booked_minor: number
  /** Ex-VAT revenue of delivered orders only. */
  revenue_delivered_minor: number
  roas: number
  /** Delivered revenue ÷ spend: ROAS after refusals and returns. */
  true_roas: number
  cpa_minor: number
  /** Spend ÷ delivered orders. */
  true_cpa_minor: number
  delivery_rate_bp: number
  /** Spend of days on which no live order could be charged with it. */
  unallocated_spend_minor: number
  net_profit_minor?: number
  margin_bp?: number
}

export interface OrganicRow {
  orders: number
  delivered: number
  refused: number
  cancelled: number
  in_flight: number
  revenue_booked_minor: number
  revenue_delivered_minor: number
  delivery_rate_bp: number
  net_profit_minor?: number
}

export interface Campaigns {
  range: RangeView
  currency: Currency
  profit_enabled: boolean
  /** Sorted by spend, highest first. */
  data: CampaignRow[]
  /** Sum row over every campaign. */
  totals: CampaignRow
  /** Orders no ad claimed. */
  organic: OrganicRow
  /** Orders attributed to an ad pulse has not synced yet (they join the campaign after the next sync). */
  unmatched_orders: number
}

export interface AdRow {
  id: ID
  external_id: string
  name: string
  post_id: string
  spend_minor: number
  impressions: number
  clicks: number
  messages: number
  orders: number
  delivered: number
}

export interface SpendDay {
  date: string
  spend_minor: number
  orders: number
}

export interface CampaignDetail {
  campaign: CampaignRow
  ads: AdRow[]
  daily: SpendDay[]
  range: RangeView
  currency: Currency
}

// ── funnel, channels ─────────────────────────────────────────────────────────────────────────

export type FunnelKey = 'conversations' | 'carts' | 'orders' | 'confirmed' | 'verified' | 'dispatched' | 'delivered'

export interface FunnelStep {
  key: FunnelKey
  label: string
  count: number
  /** Of the previous step (10000 for the first). */
  rate_bp: number
  /** Of the first step. */
  cumulative_bp: number
}

export interface Funnel {
  range: RangeView
  steps: FunnelStep[]
  /** Checkout links the customer opened. */
  carts_opened: number
  cancelled: number
  /** Refused + returned. */
  refused: number
  in_flight: number
  delivery_rate_bp: number
}

export interface ChannelRow {
  channel: string
  orders: number
  delivered: number
  refused: number
  cancelled: number
  in_flight: number
  gmv_minor: number
  revenue_delivered_minor: number
  aov_minor: number
  delivery_rate_bp: number
  share_bp: number
  net_profit_minor?: number
}

export interface Channels {
  range: RangeView
  currency: Currency
  profit_enabled: boolean
  data: ChannelRow[]
  /** Ad spend of the range. */
  ad_spend_minor: number
  /**
   * The part of `ad_spend_minor` no order placed in the range carries. Channel net profits already include their
   * allocated ad cost, so Σ net_profit_minor − unallocated_ad_spend_minor is the range's net profit (placed-date basis).
   */
  unallocated_ad_spend_minor: number
}

// ── order economics ──────────────────────────────────────────────────────────────────────────

export interface WaterfallStep {
  key: 'revenue' | 'cogs' | 'forward_shipping' | 'return_shipping' | 'cod_fee' | 'gateway_fee' | 'packaging' | 'ad_cost' | 'net_profit'
  label: string
  /** Positive adds, negative subtracts; the last step is the net profit. */
  amount_minor: number
}

export interface OrderAttribution {
  model: AttributionModel
  ad_ref: string
  campaign_ref: string
  ad_id: ID | null
  ad_name?: string
  campaign_id: ID | null
  campaign_name?: string
  touched_at: Timestamp
}

export interface OrderTimeline {
  created_at: Timestamp
  placed_at: Timestamp | null
  verified_at: Timestamp | null
  dispatched_at: Timestamp | null
  delivered_at: Timestamp | null
  failed_at: Timestamp | null
  cancelled_at: Timestamp | null
}

export interface OrderEconomicsLine {
  product_id: ID
  sku?: string
  qty: string
  unit_cost_minor?: number
  line_total_minor: number
}

export interface OrderEconomics {
  order_id: ID
  number: string
  status: string
  /** Furthest funnel stage: 0 cart, 1 placed, 2 verified, 3 dispatched, 4 delivered. */
  stage: 0 | 1 | 2 | 3 | 4
  channel: string
  payment_method: string
  delivery_zone: string
  source: string
  currency: Currency
  total_minor: number
  tax_minor: number
  prepaid_minor: number
  revenue_ex_vat_minor: number
  cogs_minor: number
  forward_shipping_minor: number
  return_shipping_minor: number
  cod_fee_minor: number
  /** The payment providers' real fees of the order's online payments (payments.*), plus gateway_fee_bps of other prepaid / advance money. */
  gateway_fee_minor: number
  packaging_minor: number
  ad_cost_allocated_minor: number
  net_profit_minor: number
  cogs_source: CogsSource
  shipping_source: ShippingSource
  /** True when cost of goods and courier fees come from stock / the courier, not from estimates. */
  settled: boolean
  attribution: OrderAttribution | null
  timeline: OrderTimeline
  waterfall: WaterfallStep[]
  lines: OrderEconomicsLine[]
  updated_at: Timestamp
}

export interface OrderRow {
  order_id: ID
  number: string
  status: string
  channel: string
  /** The order's branch (stock). */
  branch_id: ID
  total_minor: number
  net_profit_minor: number
  ad_cost_allocated_minor: number
  campaign_id: ID | null
  created_at: Timestamp
}

export type OrderListParams = RangeParams & {
  limit?: number
  cursor?: string | null
  status?: string
  channel?: string
  campaign_id?: ID
  branch_id?: ID
}

// ── ad accounts, sync, alerts ────────────────────────────────────────────────────────────────

export interface AdAccount {
  id: ID
  /** Meta ad account id (act_123456789). */
  external_id: string
  name: string
  provider: 'meta' | (string & {})
  /** The currency Meta bills in. */
  currency: Currency
  status: AdAccountStatus
  last_synced_at: Timestamp | null
  /** Last day (of the workspace's zone) fully ingested. */
  synced_through: string | null
  last_error: string | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface ConnectAdAccountInput {
  /** act_123456789 (or the bare number). */
  external_id: string
  name?: string
  /** System-user token with ads_read; write-only, stored as the `meta_ads_access_token` setting. */
  access_token?: string
}

export interface SyncResult {
  ad_account_id: ID
  external_id: string
  from: string
  to: string
  status: 'ok' | 'failed'
  rows: number
  campaigns: number
  ads: number
  /** In the account's billing currency … */
  currency: Currency
  spend_minor: number
  /** … and in the reporting currency. */
  spend_base_minor: number
  error?: string
}

export interface SyncRun {
  ad_account_id: ID
  trigger: 'schedule' | 'manual' | 'action' | 'seed'
  from: string
  to: string
  status: 'ok' | 'failed'
  rows: number
  spend_base_minor: number
  error?: string
  started_at: Timestamp
  finished_at: Timestamp
}

export interface Alert {
  id: ID
  kind: AlertKind
  campaign_id: ID | null
  campaign_name?: string
  date: string
  detail: Record<string, unknown>
  raised_at: Timestamp
}

// ── settings ─────────────────────────────────────────────────────────────────────────────────

/** Effective pulse settings (secrets masked). Money in paisa, `*_bps` / `*_bp` in basis points. */
export interface PulseSettings {
  cod_fee_bps: number
  gateway_fee_bps: number
  packaging_cost_minor: number
  shipping_cost_inside_dhaka_minor: number
  shipping_cost_outside_dhaka_minor: number
  return_shipping_ratio_bp: number
  reporting_currency: Currency
  /** ৳ per 1 unit of a foreign currency, e.g. {"USD": "122.50"}. */
  fx_rates: Record<string, string>
  attribution_window_days: number
  attribution_model: 'last_touch' | 'first_touch'
  ads_sync_interval_minutes: number
  ads_backfill_days: number
  ads_lookback_days: number
  ad_account_ids: string[]
  /** Masked ("••••1234"); `secrets_set` says whether one is stored. */
  meta_ads_access_token: string
  meta_graph_api_version: string
  meta_graph_api_base: string
  alert_min_roas: number
  alert_spend_spike_ratio: number
  alert_negative_profit: boolean
  alert_min_spend_minor: number
}

export interface SettingsView {
  settings: PulseSettings
  /** `meta_app_secret`: Owletly's Meta app secret is set in the server environment (OWLETLY_META_APP_SECRET, D-1676); never a setting. */
  secrets_set: { meta_ads_access_token: boolean; meta_app_secret: boolean }
  /** Keys this workspace overrides (the rest follow the defaults / operator settings). */
  overridden_keys: string[]
  integrations_mode: 'simulator' | 'live'
}

/**
 * A partial update. A masked secret echoed back keeps the stored value, "" clears it, `null` removes the
 * workspace's override of a key. `meta_graph_api_base` is operator-only (403 setting_operator_only).
 */
export type SettingsPatch = { [K in keyof PulseSettings]?: PulseSettings[K] | null }

// ── API ──────────────────────────────────────────────────────────────────────────────────────

export const pulse = {
  // ── reports (pulse.read) ──
  overview: (c: OwletlyClient, params?: OverviewParams, opts?: Opts) => c.get<Overview>(`${API}/overview`, { ...opts, query: params }),
  campaigns: (c: OwletlyClient, params?: RangeParams, opts?: Opts) => c.get<Campaigns>(`${API}/campaigns`, { ...opts, query: params }),
  campaign: (c: OwletlyClient, id: ID, params?: RangeParams, opts?: Opts) =>
    c.get<CampaignDetail>(`${API}/campaigns/${enc(id)}`, { ...opts, query: params }),
  funnel: (c: OwletlyClient, params?: RangeParams, opts?: Opts) => c.get<Funnel>(`${API}/funnel`, { ...opts, query: params }),
  channels: (c: OwletlyClient, params?: RangeParams, opts?: Opts) => c.get<Channels>(`${API}/channels`, { ...opts, query: params }),
  /** Order economics list, newest first (needs the profit flag). */
  orders: (c: OwletlyClient, params?: OrderListParams, opts?: Opts) => c.page<OrderRow>(`${API}/orders`, params, opts),
  orderEconomics: (c: OwletlyClient, orderId: ID, opts?: Opts) => c.get<OrderEconomics>(`${API}/orders/${enc(orderId)}/economics`, opts),
  alerts: (c: OwletlyClient, params?: { limit?: number }, opts?: Opts) => c.get<List<Alert>>(`${API}/alerts`, { ...opts, query: params }),

  // ── ad accounts (read: pulse.read · write: pulse.settings.manage) ──
  adAccounts: (c: OwletlyClient, opts?: Opts) => c.get<List<AdAccount>>(`${API}/ad-accounts`, opts),
  /** Stores the account id (and token) in the workspace settings and queues the first sync. Idempotent. */
  connectAdAccount: (c: OwletlyClient, input: ConnectAdAccountInput, opts?: Opts) =>
    c.post<AdAccount>(`${API}/ad-accounts`, input, { idempotencyKey: true, ...opts }),
  /** Syncs one account now (synchronous); `days` re-reads that many days (1–365). 422 feature_disabled when pulse.ads_sync is off. */
  syncAdAccount: (c: OwletlyClient, id: ID, params?: { days?: number }, opts?: Opts) =>
    c.post<SyncResult>(`${API}/ad-accounts/${enc(id)}/sync`, undefined, { ...opts, query: params }),
  /** Stops syncing the account; its history stays. */
  disconnectAdAccount: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<AdAccount>(`${API}/ad-accounts/${enc(id)}`, opts),
  syncRuns: (c: OwletlyClient, opts?: Opts) => c.get<List<SyncRun>>(`${API}/sync-runs`, opts),

  // ── settings ──
  settings: (c: OwletlyClient, opts?: Opts) => c.get<SettingsView>(`${API}/settings`, opts),
  updateSettings: (c: OwletlyClient, patch: SettingsPatch, opts?: Opts) => c.put<SettingsView>(`${API}/settings`, patch, opts),
}

export type PulseApi = typeof pulse

/** Page type of the orders list. */
export type OrderPage = Page<OrderRow>

/** Query keys, so invalidation stays consistent across apps. */
export const pulseKeys = {
  all: ['pulse'] as const,
  overview: (p?: OverviewParams) => ['pulse', 'overview', p ?? {}] as const,
  campaigns: (p?: RangeParams) => ['pulse', 'campaigns', p ?? {}] as const,
  campaign: (id: ID, p?: RangeParams) => ['pulse', 'campaign', id, p ?? {}] as const,
  funnel: (p?: RangeParams) => ['pulse', 'funnel', p ?? {}] as const,
  channels: (p?: RangeParams) => ['pulse', 'channels', p ?? {}] as const,
  orders: (p?: OrderListParams) => ['pulse', 'orders', p ?? {}] as const,
  orderEconomics: (id: ID) => ['pulse', 'order-economics', id] as const,
  alerts: () => ['pulse', 'alerts'] as const,
  adAccounts: () => ['pulse', 'ad-accounts'] as const,
  syncRuns: () => ['pulse', 'sync-runs'] as const,
  settings: () => ['pulse', 'settings'] as const,
}
