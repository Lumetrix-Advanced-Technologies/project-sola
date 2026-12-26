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
import type { AdAccount, Alert, CampaignDetail, Campaigns, Channels, ConnectAdAccountInput, DayPoint, Freshness, FunnelStep, OrderEconomics, OrderRow, PulseSettings, RangeView, SyncResult, Tiles } from '../generated/pulse.generated'
export type * from '../generated/pulse.generated'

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

export type AdAccountStatus = 'active' | 'paused' | 'error'
export type AlertKind = 'roas_below_threshold' | 'spend_spike' | 'negative_profit'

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

// ── funnel, channels ─────────────────────────────────────────────────────────────────────────

export type FunnelKey = 'conversations' | 'carts' | 'orders' | 'confirmed' | 'verified' | 'dispatched' | 'delivered'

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

export type OrderListParams = RangeParams & {
  limit?: number
  cursor?: string | null
  status?: string
  channel?: string
  campaign_id?: ID
  branch_id?: ID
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
