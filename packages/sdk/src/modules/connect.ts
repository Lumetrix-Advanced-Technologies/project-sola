/**
 * connect — owletly connect, "Apps & channels" (ADR-0025): every store, marketplace and catalog the business sells on
 * (Shopify, WooCommerce, Daraz, Amazon, Whop, Meta catalog, Google Merchant Center, AliExpress sourcing), run from
 * one place. Server: services/core/internal/modules/connect · kind: services/core/internal/integrations/commerce ·
 * docs: kb/architecture/modules/connect.md.
 *
 * Who leads what (ADR-0025 §2): owletly ALWAYS leads stock (one pool pushed to every channel as available − buffer,
 * capped by `max_qty`, 0 while paused) and leads the catalog by default (`catalog_source: 'owletly'`); channels lead
 * orders (imported idempotently into sales with channel `marketplace`) and money (channel-collected payments are
 * recorded on a clearing account per connection, payouts post to books — owletly never holds buyer money, D-587).
 *
 * Connecting: `startConnect` returns `authorize_url`; send the browser there (the platform's consent page, or the
 * simulator's TEST consent page in simulator mode — show a clear TEST badge when `mode === 'simulator'`). The
 * platform redirects to `/public/v1/connect/oauth/callback`, which lands the owner back on the console with
 * `?connect=connected&platform=…&connection=<id>` or `?connect=error&platform=…&code=…` (`parseConnectReturn`).
 *
 * Consent binding (security.md §3.7): `startConnect` / `reconnect` set an HttpOnly cookie on the starting browser.
 * Same-origin (the console behind a proxy) that needs nothing; when the client's `baseUrl` is another origin
 * (VITE_OWLETLY_API_URL) both calls use `credentials: 'include'` (`bindingCredentials`, 2026-12-05) so the browser
 * stores the cookie — the API answers credentialed CORS to the console's origins only
 * (OWLETLY_CORS_CREDENTIAL_ORIGINS) and sets the cookie SameSite=None; Secure when the console is on another site. A
 * browser app on any other origin passes `{ credentials: 'same-origin' }` and relies on the confirmation below. A
 * callback that comes back WITHOUT the cookie (the consent link was opened in another browser or device, or the
 * browser blocks third-party cookies) creates nothing and lands on `?connect=confirm&platform=…&confirm=<token>`:
 * show "Connect <account> to this workspace?" (`pendingConsent`) and let the signed-in person who started it
 * `confirmConsent` or `declineConsent`. The token expires after 15 minutes and works only for its starter in the
 * starting workspace.
 *
 * Secrets: tokens are sealed by the server's vault and NEVER returned: a connection shows `credentials.token_hint`
 * ("••••abcd") and the vault `key_id` only. Buyer PII is not in any connect response.
 *
 * Access: reads need `connect.read` (every role); everything that changes data needs `connect.manage` (owner,
 * admin). Money is `{minor, currency}` or `<name>_minor` + `currency`; quantities are decimal strings.
 */
import { bindingCredentials, type RequestOptions, type OwletlyClient, type PageParams } from '../client'
import type { ID, MoneyValue, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/connect'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** Platforms of this build (ADR-0025 §3); stable ids (flags `connect.<platform>.enabled`). */
export type Platform =
  | 'shopify'
  | 'woocommerce'
  | 'daraz'
  | 'amazon'
  | 'whop'
  | 'meta_catalog'
  | 'google_merchant'
  | 'aliexpress'

export type Capability =
  | 'catalog.read'
  | 'catalog.write'
  | 'inventory.read'
  | 'inventory.write'
  | 'orders.read'
  | 'fulfillment.write'
  | 'payouts.read'
  | 'customers.read'
  | 'messages'
  | 'sourcing'

export type AuthKind = 'oauth2' | 'oauth2_pkce' | 'key_grant' | 'api_key'
export type PlatformKind = 'store' | 'marketplace' | 'catalog' | 'digital' | 'sourcing'
export type IntegrationMode = 'simulator' | 'live'
export type ConnectionStatus = 'active' | 'paused' | 'error' | 'disconnected'
export type HealthStatus = 'ok' | 'degraded' | 'down' | 'paused'
export type CatalogSource = 'owletly' | 'channel'
export type LinkStatus = 'linked' | 'proposed' | 'unmatched' | 'ignored'
export type MatchMethod = '' | 'sku' | 'barcode' | 'title' | 'manual' | 'published' | 'created'
/**
 * A sync stream ("Sync now"). `fulfillment` sends again every shipment still owed to the channel; `sourcing` places
 * again the confirmed supplier orders not placed yet (both also go out by themselves: the tick catches up).
 */
export type Stream = 'orders' | 'inventory' | 'catalog' | 'payouts' | 'fulfillment' | 'sourcing'
export type RunKind =
  | 'orders_pull'
  | 'inventory_push'
  | 'catalog_pull'
  | 'catalog_push'
  | 'payouts_pull'
  | 'webhook'
  | 'fulfillment_push'
  | 'token_refresh'
export type RunStatus = 'running' | 'succeeded' | 'partial' | 'failed' | 'rate_limited' | 'skipped'
export type OrderLinkState = 'imported' | 'failed' | 'skipped'
export type WebhookStatus = 'received' | 'processed' | 'ignored' | 'failed' | 'dead'
/** Why a platform cannot be connected now. */
export type PlatformReason = 'disabled_by_operations' | 'live_gate_pending'

// ── models ───────────────────────────────────────────────────────────────────────────────────

export interface PlatformView {
  platform: Platform
  name: string
  kind: PlatformKind
  auth: AuthKind
  capabilities: Capability[]
  scopes?: string[]
  api_version: string
  /** The owner names the shop first (Shopify `*.myshopify.com`, WooCommerce https URL). */
  needs_shop_domain: boolean
  regions?: string[]
  /** The channel collects the buyer's money (recorded as platform-collected, never held by owletly). */
  collects_payment: boolean
  /** The channel can ship orders itself (Daraz logistics, Amazon FBA). */
  channel_fulfils: boolean
  docs: string
  /** What must be cleared before live mode (founders' / team gates F-1..F-6). */
  live_gate: string
  rate_limit: string
  /** The channel sends buyers to the shop's own page: connect fills the product's owletly checkout link (Meta, Google). */
  landing_link?: boolean
  /** A single business may connect by pasting an account API key (`connectApiKey`; Whop). */
  api_key_paste?: boolean
  /** The channel keeps its fee at payment (Whop): booked per order, payouts carry what is left. */
  fees_at_payment?: boolean
  /** Per-connection platform settings (`settings.platform`; Amazon marketplaces, Google feed label, Daraz country…). */
  settings?: PlatformSettingSpec[]
  /** Flag `connect.<platform>.enabled`. */
  enabled: boolean
  mode: IntegrationMode
  live_available: boolean
  /** The owner can connect it now. */
  available: boolean
  reason?: PlatformReason
  connections: number
}

/** A per-connection platform setting the profile declares (values are strings; `list` = comma-separated). */
export interface PlatformSettingSpec {
  key: string
  label: string
  description?: string
  enum?: string[]
  pattern?: string
  list?: boolean
  /** The value is also the connection's marketplace region (Config.Region). */
  region?: boolean
}

export interface SyncToggles {
  orders: boolean
  inventory: boolean
  catalog: boolean
  payouts: boolean
  fulfillment: boolean
}

export interface ConnectionSettings {
  catalog_source: CatalogSource
  sync: SyncToggles
  /** Units held back from every listing of the connection (a link's `buffer_qty` overrides it). */
  default_buffer: number
  /** Absent = the workspace setting (on by default). */
  auto_pause_on_oversell?: boolean
  /** The owletly warehouse whose stock is pushed (absent = every warehouse). */
  warehouse_id?: ID
  /** Channel location id → owletly warehouse id. */
  location_map?: Record<string, ID>
  /** With `catalog_source: 'channel'`, a catalog pull creates owletly products for listings that match nothing. */
  create_missing_products: boolean
  /** Platform settings (keys of `PlatformView.settings`), passed to the adapter on every call. */
  platform?: Record<string, string>
  /** NEW-20 (P2j): book the default courier automatically for this connection's merchant-shipped orders. Off by default. */
  auto_courier_booking?: boolean
  /** NEW-37 (P2n): the one channel location not in `location_map` that still gets stock (what no mapped location shows). */
  default_location_id?: string
  /** NEW-10 (P2g): withhold products' safety buffers from this connection (absent = the platform's default: marketplaces). */
  withhold_safety_buffer?: boolean
  /** NEW-32 (P2m, sourcing connections): suppliers whose orders are placed automatically on the owner's own account. */
  auto_order_suppliers?: string[]
}

export interface SettingsPatch {
  display_name?: string
  catalog_source?: CatalogSource
  sync?: SyncToggles
  default_buffer?: number
  auto_pause_on_oversell?: boolean
  clear_auto_pause_on_oversell?: boolean
  warehouse_id?: ID
  clear_warehouse?: boolean
  location_map?: Record<string, ID>
  create_missing_products?: boolean
  /** Set platform settings (`""` removes one; unknown keys are refused). */
  platform?: Record<string, string>
  auto_courier_booking?: boolean
  /** `""` clears it. One quantity is never shown at two locations (400 duplicate_warehouse / mapped). */
  default_location_id?: string
  withhold_safety_buffer?: boolean
  clear_withhold_safety_buffer?: boolean
  auto_order_suppliers?: string[]
  /** Optimistic locking (409 version_conflict). */
  version?: number
}

export interface CredentialView {
  /** "••••abcd": the only thing anyone ever sees of a token. */
  token_hint: string
  /** The vault key the token is sealed with. */
  key_id: string
  scopes: string[]
  expires_at?: Timestamp
  refreshed_at?: Timestamp
  refreshable: boolean
}

export interface Health {
  status: HealthStatus
  last_success_at?: Timestamp
  /** Seconds since the last successful sync. */
  lag_seconds?: number
  runs_24h: number
  failed_24h: number
  /** failed / runs over 24 h (0..1). */
  error_rate: number
  consecutive_failures: number
  rate_limited: boolean
  rate_limited_until?: Timestamp
  dirty_links: number
  dead_webhooks: number
  open_alerts: number
  api_version: string
  /** Exact counts (not the first page; added 2026-12-05): imports that failed and were not dismissed. */
  failed_imports?: number
  /** Shipments owed to the channel and not pushed yet, and how many of them carry an error. */
  fulfillments_due?: number
  fulfillment_errors?: number
  /** Ready-to-ship requests queued for the channel. */
  rts_pending?: number
}

export interface Connection {
  id: ID
  platform: Platform
  platform_name: string
  mode: IntegrationMode
  status: ConnectionStatus
  display_name: string
  external_account_id: string
  external_account_name: string
  shop_domain?: string
  currency?: string
  capabilities: Capability[]
  settings: ConnectionSettings
  /** Books clearing account of the money this channel collects ("1158.…"). */
  clearing_account_code?: string
  api_version: string
  pause_reason?: string
  ops_killed: boolean
  ops_killed_reason?: string
  last_success_at?: Timestamp
  last_error_code?: string
  last_error?: string
  last_error_at?: Timestamp
  consecutive_failures: number
  rate_limited_until?: Timestamp
  next_orders_poll_at?: Timestamp
  next_payouts_poll_at?: Timestamp
  next_reconcile_at?: Timestamp
  connected_by?: string
  connected_at: Timestamp
  disconnected_at?: Timestamp
  created_at: Timestamp
  updated_at: Timestamp
  version: number
  /** `api_key` = a pasted account API key (no refresh; revoke it in the platform's dashboard). */
  credential_kind: 'oauth' | 'api_key'
  /** Where the platform was last told to deliver webhooks (platforms registered through their API). */
  webhooks_url?: string
  webhooks_at?: Timestamp
  webhooks_error?: string
  /** Detail only. */
  credentials?: CredentialView
  health?: Health
  /** The last in-place reconnect (`reconnect`): same connection, renewed credentials. */
  reconnected_at?: Timestamp
  /** NEW-35 (P2n): an operator allowed the next reconnect to sign in to another account until then. */
  account_move_until?: Timestamp
  /** The account this connection had before an operator-approved move. */
  moved_from_account?: string
  /** Set while an operator reviews the connection for a privacy request (a Meta data deletion request of the
   * Facebook user who connected this Meta catalog). The catalog keeps working until ops decides. */
  privacy_review?: PrivacyReview
}

export interface PrivacyReview {
  reason: 'meta_data_deletion'
  /** The request's confirmation code. */
  ref: string
  at?: Timestamp
  /** NEW-16 (P2i): the operator's review deadline. */
  due_at?: Timestamp
  /** The deadline has passed and no operator has decided yet (servers before 2026-12-08 omit it). */
  overdue?: boolean
  /** NEW-16 (P2i): the catalog was disconnected automatically; connecting the same catalog again brings it back. */
  disconnected_at?: Timestamp
}

/** Connect a platform with a pasted account API key (`PlatformView.api_key_paste`). The key is sealed, never shown. */
export interface ConnectApiKey {
  platform: Platform
  api_key: string
  /** The platform's business / account id (Whop `biz_…`, case-sensitive). */
  account_id: string
  display_name?: string
  settings?: SettingsPatch
}

export interface StartConnect {
  platform: Platform
  /** Shopify shop (`my-shop` or `my-shop.myshopify.com`) or WooCommerce https URL. */
  shop_domain?: string
  display_name?: string
  /** Marketplace country (Daraz: BD, PK, LK, NP). */
  region?: string
  /** Console path to land on after the callback (default: the console's Apps & channels page). */
  return_path?: string
  settings?: SettingsPatch
}

export interface StartResult {
  /** Send the browser here (the platform's consent page, or the simulator's TEST page). */
  authorize_url: string
  expires_at: Timestamp
  mode: IntegrationMode
  platform: Platform
  /** An in-place reconnect of this connection (`reconnect`). */
  connection_id?: ID
  reconnect?: boolean
}

/** A connect request waiting for its starter's confirmation (`?connect=confirm`); never carries a credential. */
export interface PendingConsent {
  platform: Platform
  platform_name: string
  /** The account the consent was given for (shop name, domain or account id): show it in the question. */
  account: string
  display_name?: string
  shop_domain?: string
  /** A reconnect of this connection. */
  connection_id?: ID
  reconnect: boolean
  started_at: Timestamp
  expires_at: Timestamp
  /** NEW-22 (P2k): WooCommerce — the starter types the code Owletly placed in the shop (never the code itself). */
  verification?: PendingVerification
}

/** The shop verification of a WooCommerce connect request (`PendingConsent.verification`). */
export interface PendingVerification {
  required: boolean
  /** false: the code could not be placed in the shop — offer "Assist me" (`requestAssist`). */
  placed: boolean
  /** Where the shop's administrator reads the code. */
  where?: string
  error?: string
  /** Wrong codes left before the request is cancelled. */
  attempts_left: number
}

/** The answer of `confirmConsent`. */
export interface ConsentResult {
  outcome: 'connected' | 'reconnected'
  connection: Connection
}

/**
 * Renew a connection's credentials in place (`POST /connections/{id}/reconnect`): the connection id, its listing
 * links, settings, sync cursors, order links and crm contacts stay. OAuth platforms answer a `StartResult` (send the
 * browser to `authorize_url`); the callback lands on `?connect=reconnected&connection=<id>`, or
 * `?connect=error&code=account_mismatch&connection=<id>` when the owner signed in to another account (nothing changed).
 * Pasted-key platforms (Whop) take `api_key` (a key of the SAME account) and answer the connection. A disconnected
 * connection answers 409 `connection_disconnected`: connect the account again — signing in to the same account
 * brings this connection back (same id, links, clearing account; open orders are never imported twice).
 */
export interface ReconnectInput {
  return_path?: string
  api_key?: string
  /** NEW-35: the other shop of an account move an operator allowed (Shopify, WooCommerce); 409 account_move_not_allowed otherwise. */
  shop_domain?: string
}

/** A stock location of the merchant on the channel (Shopify; the simulator plays two for Shopify). */
export interface ChannelLocation {
  /** The id `location_map` keys use (Shopify: the Location GID). */
  external_id: string
  name: string
  active: boolean
  /** The shop's default location (stock of unmapped listings goes here). */
  primary: boolean
  fulfills_online_orders: boolean
  city?: string
  country?: string
  /** The owletly warehouse mapped to it (`location_map`); absent = not mapped. */
  warehouse_id?: ID
}

export interface LocationsResult {
  /** false: the platform keeps no stock per location (no rows). */
  supported: boolean
  data: ChannelLocation[]
  /** The connection's `warehouse_id` setting. */
  default_warehouse_id?: ID
}

export interface Link {
  id: ID
  connection_id: ID
  external_listing_id: string
  external_variant_id: string
  inventory_item_id?: string
  external_sku?: string
  external_barcode?: string
  external_title: string
  external_price_minor?: number
  currency?: string
  channel_status?: string
  /** The owletly product (a variant or a standalone product); a proposal's suggested product. */
  product_id?: ID
  status: LinkStatus
  match_method?: MatchMethod
  /** Decimal string; absent = the connection's default buffer. */
  buffer_qty?: string
  /** Decimal string; absent = no cap. */
  max_qty?: string
  paused: boolean
  /** "oversell" (the guard) or "owner". */
  paused_reason?: string
  paused_at?: Timestamp
  push_dirty: boolean
  last_pushed_qty?: string
  last_pushed_at?: Timestamp
  last_push_error?: string
  push_failures: number
  /** The channel holds this listing's stock (Amazon FBA, Daraz FBD): owletly never pushes to it. */
  channel_held: boolean
  /** NEW-23 (P2l): owletly's separate count of the stock the channel holds (decimal string); its source and time. */
  channel_qty?: string
  channel_qty_at?: Timestamp
  channel_qty_source?: '' | 'channel' | 'order' | 'owner'

  /** The channel's review findings (Google / Meta disapprovals) from the last publish or catalog pull. */
  issues: ListingIssue[]
  issues_at?: Timestamp
  created_at: Timestamp
  updated_at: Timestamp
}

export interface ListingIssue {
  external_variant_id?: string
  code: string
  severity: 'disapproved' | 'demoted' | 'warning'
  attribute?: string
  message: string
  resolution?: string
  countries?: string[]
}

/** Per-channel listing data of a product on a connection (category, attributes; Daraz needs them to create a product). */
export interface ChannelListing {
  connection_id: ID
  product_id: ID
  category: string
  attributes: Record<string, string>
  /** owletly variant id → the channel's SKU attributes (package dimensions, sale properties). */
  variant_attributes: Record<ID, Record<string, string>>
  updated_by?: string
  updated_at?: Timestamp
}

export interface LinkPatch {
  buffer_qty?: string
  clear_buffer?: boolean
  max_qty?: string
  clear_max?: boolean
  paused?: boolean
  /** Link (or relink) to this owletly product (a variant / standalone product, never a template). */
  product_id?: ID
  /** Stop syncing this channel variant (status `ignored`). */
  unlink?: boolean
  /** Mark (or clear) a listing whose stock the channel holds: no push while set. */
  channel_held?: boolean
}

export interface SyncRun {
  id: ID
  connection_id: ID
  kind: RunKind
  trigger: 'schedule' | 'webhook' | 'event' | 'manual' | 'ops' | 'connect'
  status: RunStatus
  items_ok: number
  items_failed: number
  error_code?: string
  /** Failed and partial runs say why: "2 of 3 items failed: unlinked_listing … (#DA-1001)"; `detail.item_errors`
   * lists the first failed items ({ref, code, message}; a failed channel order also names its `order_link_id`). */
  error?: string
  detail?: Record<string, unknown> & { item_errors?: RunItemError[] }
  started_at: Timestamp
  finished_at?: Timestamp
}

/** One failed item of a run. */
export interface RunItemError {
  /** A channel order is named "<number> (<external id>)". */
  ref?: string
  code: string
  message?: string
  /** The order link of a failed channel order (retried, or dismissed with `dismissImport`). */
  order_link_id?: ID
}

export interface OrderLink {
  id: ID
  connection_id: ID
  external_order_id: string
  external_number?: string
  /** The sales order (absent while the import fails). */
  order_id?: ID
  state: OrderLinkState
  external_status: string
  payment_status: string
  platform_collected: boolean
  fulfilled_by_channel: boolean
  total_minor: number
  currency?: string
  payment_recorded: boolean
  fulfillment_pushed_at?: Timestamp
  /** e.g. "unlinked_listing: …" — link the listing and the order is retried. */
  import_error?: string
  attempts: number
  placed_at?: Timestamp
  last_synced_at: Timestamp
  created_at: Timestamp
  payment_method?: string
  tax_minor: number
  /** What the channel kept from the order's money (booked per order to platform fees). */
  fee_minor: number
  fee_entry_id?: ID
  collected_at?: Timestamp
  settled_payout_id?: ID
  settled_at?: Timestamp
  settlement?: 'payout' | 'manual'
  /** The channel's own shipment (ready to ship on Daraz logistics). */
  channel_carrier?: string
  channel_tracking?: string
  channel_label_ref?: string
  rts_at?: Timestamp
  /** Why an order was not imported: `history_closed` | `history_too_old` | `dismissed` (`dismissImport`). */
  skip_reason?: string
  /** A failed import the owner or ops dismissed: who, why, when. */
  dismissed_by?: string
  dismissed_reason?: string
  dismissed_at?: Timestamp
  /** NEW-33 (P2n): the owner asked to dismiss an import the channel may have paid out; Owletly's team decides. */
  dismiss_requested_at?: Timestamp
  dismiss_requested_by?: string
  dismiss_request_reason?: string
  /**
   * What the channel took off the order after import (items it cancelled, partial refunds) that owletly applied: the
   * order (before dispatch) or its invoice (a credit note) lowered and the channel's money refunded by it. The channel
   * still owes `total_minor − fee_minor − reduced_minor`. Added 2026-12-05.
   */
  reduced_minor?: number
  /**
   * Tax the channel charged the buyer and collects and remits itself (Amazon marketplace facilitator: US states, UK /
   * EU deemed supplier), in `currency`. The order was imported net of it and untaxed, so it is in neither `total_minor`
   * nor `tax_minor` and is never the merchant's tax (the sales order's `source.marketplace.channel_remitted_tax_minor`
   * records the same amount). Filled at import, also on a failed import; 0 for every other order. Added 2026-12-05
   * (read it with `channelRemittedTax`).
   */
  channel_remitted_tax_minor?: number
  /** When the channel's refund of this order was booked. */
  refund_recorded_at?: Timestamp
  /** The last status sync failed (pulled again until it succeeds). */
  status_sync_error?: string
  status_sync_failed_at?: Timestamp
  /**
   * A shipment owletly owes the channel (the order was dispatched with tracking): due until pushed
   * (`fulfillment_pushed_at`). `fulfillment_error` says why it is waiting ("waiting: the connection is paused") or
   * was refused; `fulfillment_retry_at` is when it is tried again (absent after a refusal: a new tracking number, or
   * "Sync now" with the `fulfillment` stream, sends it again).
   */
  fulfillment_due_at?: Timestamp
  fulfillment_error?: string
  fulfillment_retry_at?: Timestamp
  /** When the channel order reached a final status (delivered, cancelled, returned, refunded). */
  closed_at?: Timestamp
  /** The marketplace's buyer-data retention removed the buyer's data (Amazon: 30 days after the order closed). */
  pii_redacted_at?: Timestamp
  /**
   * A ready-to-ship request queued for the channel (server-side, added 2026-12-05): `rts_pending` while
   * `rts_requested_at` is set and `rts_at` is not; `rts_error` says why it waits, or why it failed (then not pending).
   */
  rts_requested_at?: Timestamp
  rts_error?: string
  rts_pending?: boolean
}

/** One page of order links (`listOrders`): `next_cursor` continues it (`cursor`). */
export interface OrderLinkPage {
  data: OrderLink[]
  next_cursor: string | null
}

/** The 202 answer of `readyToShip`: the channel was temporarily unavailable, a job retries (nothing to do). */
export interface ReadyToShipQueued {
  queued: true
  order: OrderLink
}

/**
 * `readyToShip` answers the order link (200) or `ReadyToShipQueued` (202). Read `queued` first
 * (`isReadyToShipQueued` / `readyToShipLink`): the order link's own fields are present only when it was not queued.
 */
export type ReadyToShipResult = Partial<OrderLink> & { queued?: boolean; order?: OrderLink }

/** True when the request was queued for a retry (202). */
export function isReadyToShipQueued(r: ReadyToShipResult): r is ReadyToShipResult & ReadyToShipQueued {
  return r.queued === true && r.order !== undefined
}

/** The order link of a `readyToShip` answer, queued or not. */
export function readyToShipLink(r: ReadyToShipResult): OrderLink {
  return isReadyToShipQueued(r) ? r.order : (r as OrderLink)
}

export interface Alert {
  id: ID
  product_id: ID
  connection_id?: ID
  order_id?: ID
  /** import = oversell (paused everywhere); push = repeated push failures; push_failed = refused for good (that listing only). */
  source: 'import' | 'push' | 'push_failed'
  link_id?: ID
  detail: string
  links_paused: number
  status: 'open' | 'resolved'
  created_at: Timestamp
  resolved_at?: Timestamp
  resolved_by?: string
}

export interface Payout {
  id: ID
  connection_id: ID
  external_payout_id: string
  status: string
  currency: string
  gross_minor: number
  fees_minor: number
  shipping_minor: number
  refunds_minor: number
  adjustments_minor: number
  net_minor: number
  paid_at?: Timestamp
  /** pending = not final yet (scheduled, in transit) or not booked yet; reversed = was booked, then changed or failed. */
  posting_status: 'pending' | 'posted' | 'failed' | 'reversed'
  posting_error?: string
  journal_entry_id?: ID
  created_at: Timestamp
  /** A changed payout is reversed and posted again: the version of the current posting. */
  posting_version: number
  reversal_entry_ids?: ID[]
  /** Order fees already booked per order, netted out of this payout. */
  prebooked_fees_minor: number
  lines_count: number
  /** Detail only (`getPayout`). */
  lines?: PayoutLine[]
}

export interface PayoutLine {
  line_no: number
  type: 'sale' | 'refund' | 'fee' | 'shipping' | 'adjustment'
  external_order_id?: string
  amount_minor: number
  description?: string
}

/** What a channel (or the gateway behind it) still owes, aged (`clearing`). */
export interface ClearingView {
  connection_id: ID
  platform: Platform
  display_name: string
  account_code: string
  currency: string
  /** The clearing account's ledger balance (books). */
  balance_minor: number
  books_available: boolean
  outstanding_minor: number
  unexplained_minor: number
  /**
   * The clearing account's balance as books keeps it, in the workspace's base currency (`ledger_currency`). When
   * that is not the connection's `currency` (a USD Whop shop in a BDT workspace) the view is built from the orders in
   * the connection's currency and `books_available` is false. Declared 2026-12-05 (the server sends them since the
   * 2026-12-05 review).
   */
  ledger_balance_minor?: number
  ledger_currency?: string
  /** The channel's payouts list the orders they pay (every unsettled order is outstanding); else FIFO. */
  per_order?: boolean
  buckets: Record<'0_7' | '8_14' | '15_30' | '31_60' | '61_plus', number>
  by_method: Record<string, number>
  oldest_days: number
  orders: {
    order_link_id: ID
    order_id?: ID
    external_order_id: string
    external_number?: string
    payment_method?: string
    amount_minor: number
    currency: string
    collected_at: Timestamp
    age_days: number
  }[]
}

export interface SettleClearing {
  external_order_ids: string[]
  /** What the gateway kept. */
  fees_minor?: number
  /** The gateway's settlement / bank reference. */
  reference: string
  settled_at?: Timestamp
}

export interface PrivacyRequest {
  id: ID
  connection_id: ID
  kind: 'customer_redact' | 'shop_redact' | 'customer_data_request' | 'disconnect_erasure'
  platform_request_id?: string
  customer_ref?: string
  external_order_ids: string[]
  /**
   * `cancelled` (2026-12-05): a disconnect erasure the owner overtook by connecting the same account again before it
   * ran (`cancelled_at`; `error` says so) — nothing was erased. An erasure that ran is never undone.
   */
  status: 'received' | 'export_ready' | 'completed' | 'failed' | 'cancelled'
  orders_found: number
  orders_redacted: number
  contacts_erased: number
  contacts_kept: number
  error?: string
  due_at: Timestamp
  exported_at?: Timestamp
  completed_at?: Timestamp
  cancelled_at?: Timestamp
  created_at: Timestamp
}

/** A supplier (dropship) order. owletly never pays the supplier: payment stays in the owner's supplier account. */
export interface SourcingOrder {
  id: ID
  connection_id: ID
  order_id: ID
  order_number?: string
  product_id?: ID
  offer_id: string
  variant_id?: string
  quantity: number
  status: 'draft' | 'confirmed' | 'placed' | 'paid' | 'shipped' | 'delivered' | 'cancelled' | 'failed'
  external_order_id?: string
  supplier_total_minor?: number
  supplier_currency?: string
  carrier?: string
  tracking_number?: string
  tracking_attached: boolean
  error?: string
  confirmed_by?: string
  confirmed_at?: Timestamp
  placed_at?: Timestamp
  shipped_at?: Timestamp
  created_at: Timestamp
  updated_at: Timestamp
  version: number
  /** The offer's supplier (product attribute `supplier`). */
  supplier?: string
  /** NEW-32 (P2m): confirmed automatically for a trusted supplier; placed on the owner's own account, paid by the owner. */
  auto?: boolean
}

// ── alpha Phase 2 (2026-12-07) ───────────────────────────────────────────────────────────────

/** NEW-10 (P2g): two channels sold the last unit — who kept it, why, and the losing order's fate. */
export interface LastUnitDecision {
  id: ID
  product_id: ID
  winner_order_id: ID
  loser_order_id: ID
  loser_link_id: ID
  loser_connection_id: ID
  loser_platform: Platform
  loser_external_order_id: string
  /** The losing order's number on its channel ("" when the channel has none; servers before 2026-12-08 omit it). */
  loser_order_number?: string
  /** The order that kept the unit, as its channel names it ("" when owletly has no channel link for it). */
  winner_platform?: Platform | ''
  winner_external_order_id?: string
  winner_order_number?: string
  /** arrival: reached Owletly first · channel_time: placed first on its channel · channel_order: the fixed order. */
  rule: 'arrival' | 'channel_time' | 'channel_order'
  /**
   * auto_cancel on the stores whose adapter cancels AND refunds (Shopify, WooCommerce by default); owner_approval on
   * Daraz, Amazon and Whop.
   */
  action: 'auto_cancel' | 'owner_approval'
  /**
   * failed: Owletly could not cancel it on the channel (refused, no cancel API, no API refund): NOTHING was cancelled,
   * not even in Owletly — the owner cancels and refunds it on the channel, then may approve it here (recorded by_hand).
   */
  status: 'pending_approval' | 'cancelling' | 'cancelled' | 'kept' | 'failed'
  /** done: cancelled on the channel · by_hand: the owner approved; the channel has no cancel API, cancel it there. */
  cancel_on_channel?: '' | 'done' | 'by_hand' | 'failed'
  error?: string
  decided_by?: string
  decided_at?: Timestamp
  note?: string
  created_at: Timestamp
  updated_at: Timestamp
}

/** NEW-10 (P2g): units of a product withheld from slower channels. */
export interface SafetyBuffer {
  product_id: ID
  safety_qty: number
  updated_by?: string
  updated_at?: Timestamp
}

/** NEW-12 (P2h): one imported gateway settlement report. */
export interface SettlementImport {
  id: ID
  connection_id: ID
  source: 'api' | 'csv'
  external_id: string
  currency: string
  settled_at: Timestamp
  lines: number
  gross_minor: number
  fees_minor: number
  refunds_minor: number
  net_minor: number
  matched: number
  queued: number
  booked_minor: number
  status: 'booked' | 'partial' | 'queued'
  created_by?: string
  created_at: Timestamp
}

/** NEW-12 (P2h): a settlement line Owletly could not book by itself (human in the loop). */
export interface ReconciliationItem {
  id: ID
  connection_id: ID
  import_id: ID
  external_order_id?: string
  reason: 'no_order' | 'amount_mismatch' | 'already_settled' | 'currency_mismatch' | 'refund_unrecorded' | 'not_collected' | 'unknown_line'
  detail?: string
  gross_minor: number
  fee_minor: number
  refund_minor: number
  expected_minor?: number
  currency: string
  status: 'open' | 'accepted' | 'ignored' | 'resolved'
  resolution?: string
  decided_by?: string
  decided_at?: Timestamp
  journal_entry_id?: ID
  attempts: number
  created_at: Timestamp
  updated_at: Timestamp
}

/** NEW-22 (P2k): a merchant's request for help connecting a shop. */
export interface AssistRequest {
  id: ID
  platform: Platform
  shop?: string
  message?: string
  requested_by: string
  status: 'open' | 'in_progress' | 'done' | 'cancelled'
  /** What Owletly's team did or asks the merchant to do. */
  ops_note?: string
  handled_by?: string
  connection_id?: ID
  created_at: Timestamp
  updated_at: Timestamp
}

/** NEW-23 (P2l): a connection's channel-held stock, presented as a stock location ("Amazon fulfilment (FBA)"). */
export interface ChannelHeldLocation {
  connection_id: ID
  platform: Platform
  name: string
  lines: ChannelStockLine[]
}

export interface ChannelStockLine {
  link_id: ID
  product_id?: ID
  external_variant_id: string
  external_sku?: string
  title?: string
  /** Decimal string; absent = not known yet. */
  qty?: string
  source?: '' | 'channel' | 'order' | 'owner'
  updated_at?: Timestamp
}

export interface ChannelStockCorrection {
  id: ID
  link_id: ID
  before_qty?: string
  after_qty: string
  reason: string
  actor: string
  created_at: Timestamp
}

/** NEW-33: the owner's dismissal of an import the channel may have paid out goes to Owletly's team (202). */
export interface DismissalRequested {
  requested: true
  order_link: OrderLink
  message: string
}

export type DismissResult = OrderLink | DismissalRequested

export function isDismissalRequested(r: DismissResult): r is DismissalRequested {
  return (r as DismissalRequested).requested === true
}

export interface WebhookRow {
  id: ID
  connection_id: ID
  platform: Platform
  event_id: string
  topic: string
  object_id?: string
  status: WebhookStatus
  attempts: number
  error?: string
  /** The raw body is kept only until processed. */
  body_retained: boolean
  received_at: Timestamp
  processed_at?: Timestamp
}

export interface SourcingOffer {
  external_id: string
  title: string
  description?: string
  images?: { url: string; alt?: string }[]
  supplier?: string
  price: MoneyValue
  shipping_cost: MoneyValue
  ships_from?: string
  delivery_days?: number
  url?: string
}

/** Simulator-only controls (404 in live mode). */
export type SimulateInput =
  | {
      action: 'order'
      order?: {
        lines?: { external_variant_id: string; quantity: number }[]
        payment_method?: string
        phone?: string
        name?: string
        district?: string
        /** History before a connection (the history policy imports open ones only). */
        placed_days_ago?: number
        /** The channel's own order time, this many seconds earlier still (the last-unit tie-break, P2g). */
        placed_seconds_ago?: number
        /** The order's channel id (default generated). */
        external_id?: string
        status?: 'pending' | 'paid' | 'processing' | 'shipped' | 'delivered' | 'cancelled' | 'returned' | 'refunded'
        /** Tax added on top of the line prices (tax-exclusive channels). */
        tax_minor?: number
        /** The channel collects and remits `tax_minor` itself (Amazon marketplace facilitator): imported untaxed. */
        tax_remitted_by_channel?: boolean
        channel_fee_minor?: number
        /** Overrides the platform default (Daraz: shipped by Daraz; Amazon: merchant-fulfilled). */
        fulfilled_by_channel?: boolean
      }
    }
  | {
      action: 'status'
      external_order_id: string
      status: 'paid' | 'processing' | 'shipped' | 'delivered' | 'cancelled' | 'returned' | 'refunded'
    }
  | {
      /** The channel pays part (or the rest) of a collected order back to the buyer; partial refunds add up. */
      action: 'refund'
      external_order_id: string
      amount_minor: number
    }
  | {
      /** The channel cancels one line while the rest of the order still ships (Daraz item cancellation). */
      action: 'cancel_line'
      external_order_id: string
      external_variant_id: string
    }
  | {
      action: 'payout'
      /** The payout's first status (default paid). A payout that is not final yet is recorded, never booked. */
      status?: 'scheduled' | 'in_transit' | 'paid'
    }
  | {
      /** The channel moves a payout; like a real status change it sends no webhook (the payouts poll reads it). */
      action: 'payout_status'
      external_payout_id: string
      status: 'scheduled' | 'in_transit' | 'paid' | 'failed'
    }
  | {
      /** The quantity the channel shows for each variant (read only, 1 to 100 ids). */
      action: 'inventory'
      external_variant_ids: string[]
    }
  | { action: 'auto_orders'; every_minutes: number }
  | {
      /** P2h: the simulated payment gateway settles orders (pulled with the next orders poll). Amounts signed. */
      action: 'settlement'
      settlement_id?: string
      lines: { external_order_id?: string; type: 'sale' | 'refund' | 'fee' | 'adjustment'; amount: MoneyValue; description?: string }[]
    }

// ── client ───────────────────────────────────────────────────────────────────────────────────

const conn = (id: ID) => `${API}/connections/${enc(id)}`

export const connect = {
  /** The "Apps & channels" catalog: every platform with its capabilities and whether it can be connected now. */
  listPlatforms: (c: OwletlyClient, opts?: Opts) => c.get<{ data: PlatformView[]; mode: IntegrationMode }>(`${API}/platforms`, opts),
  listConnections: (c: OwletlyClient, filter?: { include_disconnected?: boolean }, opts?: Opts) =>
    c.get<{ data: Connection[] }>(`${API}/connections`, { ...opts, query: { ...filter } }),
  /** Start a connection: send the browser to `authorize_url`. 503 platform_disabled, 422 live_gate_pending. */
  startConnect: (c: OwletlyClient, input: StartConnect, opts?: Opts) =>
    c.post<StartResult>(`${API}/connections`, input, { credentials: bindingCredentials(c), ...opts }),
  /** Connect with a pasted account API key (422 api_key_not_supported / api_key_invalid / api_key_account_mismatch). */
  connectApiKey: (c: OwletlyClient, input: ConnectApiKey, opts?: Opts) => c.post<Connection>(`${API}/connections/api-key`, input, opts),
  getConnection: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Connection>(conn(id), opts),
  updateConnection: (c: OwletlyClient, id: ID, patch: SettingsPatch, opts?: Opts) => c.patch<Connection>(conn(id), patch, opts),
  /** Revokes the platform token where the API allows and deletes the sealed credentials; orders and books stay. */
  disconnect: (c: OwletlyClient, id: ID, opts?: RequestOptions) => c.delete<Connection>(conn(id), opts),
  pause: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Connection>(`${conn(id)}/pause`, reason ? { reason } : undefined, opts),
  resume: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Connection>(`${conn(id)}/resume`, undefined, opts),
  /** Renew the credentials in place (`ReconnectInput`): OAuth → `StartResult`; `api_key` → the connection. */
  reconnect: (c: OwletlyClient, id: ID, input?: ReconnectInput, opts?: Opts) =>
    c.post<StartResult | Connection>(`${conn(id)}/reconnect`, input ?? {}, { credentials: bindingCredentials(c), ...opts }),
  /**
   * What a `?connect=confirm&confirm=<token>` return stands for (account, platform). 404 when the token is unknown,
   * answered or of another workspace; 403 `not_the_starter`; 409 `consent_expired` / `consent_answered`.
   */
  pendingConsent: (c: OwletlyClient, confirm: string, opts?: Opts) => c.post<PendingConsent>(`${API}/consent/pending`, { confirm }, opts),
  /**
   * The starter confirms: the connection is created (or renewed). Same errors as `pendingConsent`. WooCommerce
   * (`PendingConsent.verification`) also needs the 8-digit `code` shown in the shop: 422 shop_code_required /
   * shop_code_invalid, 409 shop_code_failed (five wrong codes: start again) / shop_code_unavailable.
   */
  confirmConsent: (c: OwletlyClient, confirm: string, code?: string, opts?: Opts) =>
    c.post<ConsentResult>(`${API}/consent/confirm`, code ? { confirm, code } : { confirm }, opts),
  /** The starter declines: the waiting grant is dropped, nothing is connected (204). */
  declineConsent: (c: OwletlyClient, confirm: string, opts?: Opts) => c.post<void>(`${API}/consent/decline`, { confirm }, opts),
  /** The channel's stock locations and their warehouse mapping (`location_map`). */
  locations: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<LocationsResult>(`${conn(id)}/locations`, opts),
  /** "Sync now": queues streams (all by default); `full` resets their cursors (imports stay idempotent). */
  syncNow: (c: OwletlyClient, id: ID, input?: { streams?: Stream[]; full?: boolean; retry_failed?: boolean }, opts?: Opts) =>
    c.post<{ queued: string[] }>(`${conn(id)}/sync`, input ?? {}, opts),
  health: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Health>(`${conn(id)}/health`, opts),
  listRuns: (c: OwletlyClient, id: ID, params?: PageParams & { kind?: RunKind; status?: RunStatus }, opts?: Opts) =>
    c.page<SyncRun>(`${conn(id)}/runs`, params, opts),
  listWebhooks: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<{ data: WebhookRow[] }>(`${conn(id)}/webhooks`, opts),
  listLinks: (c: OwletlyClient, id: ID, status?: LinkStatus, opts?: Opts) =>
    c.get<{ data: Link[] }>(`${conn(id)}/links`, { ...opts, query: status ? { status } : undefined }),
  /** Publish owletly products (templates with their variants) to the channel; links the listings it returns. */
  publish: (c: OwletlyClient, id: ID, productIds: ID[], opts?: Opts) =>
    c.post<{ published: number; links: Link[] }>(`${conn(id)}/publish`, { product_ids: productIds }, opts),
  /** Simulator mode only: a buyer orders, an order changes status, a payout arrives, auto orders. */
  simulate: (c: OwletlyClient, id: ID, input: SimulateInput, opts?: Opts) =>
    c.post<Record<string, unknown>>(`${conn(id)}/simulate`, input, opts),
  updateLink: (c: OwletlyClient, linkId: ID, patch: LinkPatch, opts?: Opts) => c.patch<Link>(`${API}/links/${enc(linkId)}`, patch, opts),
  /** Accept a proposed match, or link to `productId`. */
  confirmLink: (c: OwletlyClient, linkId: ID, productId?: ID, opts?: Opts) =>
    c.post<Link>(`${API}/links/${enc(linkId)}/confirm`, productId ? { product_id: productId } : undefined, opts),
  rejectLink: (c: OwletlyClient, linkId: ID, opts?: Opts) => c.post<Link>(`${API}/links/${enc(linkId)}/reject`, undefined, opts),
  /** Newest first; `order_id` finds one sales order's link; `limit` (1..200, default 100) + `cursor` page. */
  listOrders: (
    c: OwletlyClient,
    filter?: { connection_id?: ID; state?: OrderLinkState; order_id?: ID; limit?: number; cursor?: string },
    opts?: Opts,
  ) => c.get<OrderLinkPage>(`${API}/orders`, { ...opts, query: { ...filter } }),
  /**
   * Give up on a failed import (reason required, audited): skipped / dismissed, never imported later. 409 not_failed.
   * NEW-33: when the channel may already have paid the order out the answer is a `DismissalRequested` (202):
   * Owletly's team decides (`isDismissalRequested`).
   */
  dismissImport: (c: OwletlyClient, orderLinkId: ID, reason: string, opts?: Opts) =>
    c.post<DismissResult>(`${API}/order-links/${enc(orderLinkId)}/dismiss`, { reason }, opts),
  listPayouts: (c: OwletlyClient, filter?: { connection_id?: ID }, opts?: Opts) =>
    c.get<{ data: Payout[] }>(`${API}/payouts`, { ...opts, query: { ...filter } }),
  /** A payout with its settlement lines. */
  getPayout: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Payout>(`${API}/payouts/${enc(id)}`, opts),
  /** What each channel (or its payment gateway) still owes, aged; one connection or every collecting one. */
  clearing: (c: OwletlyClient, connectionId?: ID, opts?: Opts) =>
    c.get<{ data: ClearingView[] }>(`${API}/clearing`, { ...opts, query: connectionId ? { connection_id: connectionId } : undefined }),
  /** Book a settlement made outside a payout (a gateway paid the orders out): Dr bank + fees / Cr clearing. */
  settleClearing: (c: OwletlyClient, connectionId: ID, input: SettleClearing, opts?: Opts) =>
    c.post<{ settled: number; amount_minor: number; fees_minor: number; currency: string; journal_entry_id?: ID }>(
      `${conn(connectionId)}/clearing/settle`,
      input,
      opts,
    ),
  getChannelListing: (c: OwletlyClient, connectionId: ID, productId: ID, opts?: Opts) =>
    c.get<ChannelListing>(`${conn(connectionId)}/listings/${enc(productId)}`, opts),
  /** Set a product's per-channel category and attributes (used by publish; Daraz creates products with them). */
  setChannelListing: (
    c: OwletlyClient,
    connectionId: ID,
    productId: ID,
    input: Pick<ChannelListing, 'category' | 'attributes'> & Partial<Pick<ChannelListing, 'variant_attributes'>>,
    opts?: Opts,
  ) => c.put<ChannelListing>(`${conn(connectionId)}/listings/${enc(productId)}`, input, opts),
  /** The owner packed a channel-fulfilled order: the channel packs it, sets it ready to ship, allocates tracking. */
  readyToShip: (c: OwletlyClient, orderId: ID, opts?: Opts) =>
    c.post<ReadyToShipResult>(`${API}/orders/${enc(orderId)}/ready-to-ship`, undefined, opts),
  /** Privacy requests (Shopify compliance webhooks, disconnect erasure). Managers only. */
  listPrivacy: (c: OwletlyClient, filter?: { connection_id?: ID; status?: PrivacyRequest['status'] }, opts?: Opts) =>
    c.get<{ data: PrivacyRequest[] }>(`${API}/privacy`, { ...opts, query: { ...filter } }),
  /** The export package of a customer data request (contains the customer's data; downloading completes it). */
  exportPrivacy: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.get<{ request: PrivacyRequest; orders: Record<string, unknown>[]; note: string }>(`${API}/privacy/${enc(id)}/export`, opts),
  listAlerts: (c: OwletlyClient, status?: 'open' | 'resolved', opts?: Opts) =>
    c.get<{ data: Alert[] }>(`${API}/alerts`, { ...opts, query: status ? { status } : undefined }),
  resolveAlert: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Alert>(`${API}/alerts/${enc(id)}/resolve`, undefined, opts),
  /** AliExpress-style sourcing: supplier offers through a sourcing connection. */
  searchOffers: (c: OwletlyClient, connectionId: ID, q: string, opts?: Opts) =>
    c.get<{ data: SourcingOffer[] }>(`${API}/sourcing/offers`, { ...opts, query: { connection_id: connectionId, q } }),
  /** Create an owletly product from an offer at the owner's selling price. */
  importOffer: (
    c: OwletlyClient,
    connectionId: ID,
    input: { offer_id: string; sku: string; price_minor: number; currency?: string },
    opts?: Opts,
  ) => c.post<{ product: { id: ID; sku: string; name: string }; offer: SourcingOffer }>(`${API}/sourcing/import`, input, {
    ...opts,
    query: { connection_id: connectionId },
  }),
  /** Draft supplier orders for an owletly order (one per offer; nothing is placed until `confirmSourcingOrder`). */
  draftSourcingOrders: (
    c: OwletlyClient,
    input: { connection_id: ID; order_id: ID; lines?: { product_id?: ID; offer_id: string; variant_id?: string; quantity: number }[] },
    opts?: Opts,
  ) => c.post<{ data: SourcingOrder[] }>(`${API}/sourcing/orders`, input, opts),
  listSourcingOrders: (c: OwletlyClient, filter?: { order_id?: ID; connection_id?: ID }, opts?: Opts) =>
    c.get<{ data: SourcingOrder[] }>(`${API}/sourcing/orders`, { ...opts, query: { ...filter } }),
  /** The owner's go: placed with the supplier by a job; the owner pays in the supplier's own checkout. */
  confirmSourcingOrder: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<SourcingOrder>(`${API}/sourcing/orders/${enc(id)}/confirm`, undefined, opts),
  cancelSourcingOrder: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<SourcingOrder>(`${API}/sourcing/orders/${enc(id)}/cancel`, undefined, opts),

  // ── alpha Phase 2 ──
  /** NEW-10: last-unit decisions, newest first (`pending_approval` = waiting for the owner). */
  listLastUnit: (c: OwletlyClient, status?: LastUnitDecision['status'], opts?: Opts) =>
    c.get<{ data: LastUnitDecision[] }>(`${API}/last-unit`, { ...opts, query: status ? { status } : undefined }),
  /** Cancel the losing order (on the channel and in Owletly); 409 decision_closed. */
  approveLastUnit: (c: OwletlyClient, id: ID, note?: string, opts?: Opts) =>
    c.post<LastUnitDecision>(`${API}/last-unit/${enc(id)}/approve`, note ? { note } : {}, opts),
  /** Keep both orders (a note on how both are fulfilled is required). */
  keepLastUnit: (c: OwletlyClient, id: ID, note: string, opts?: Opts) => c.post<LastUnitDecision>(`${API}/last-unit/${enc(id)}/keep`, { note }, opts),
  getSafetyBuffer: (c: OwletlyClient, productId: ID, opts?: Opts) => c.get<SafetyBuffer>(`${API}/products/${enc(productId)}/safety-buffer`, opts),
  /** 0 removes it; re-pushes the product to every channel at once. */
  setSafetyBuffer: (c: OwletlyClient, productId: ID, safetyQty: number, opts?: Opts) =>
    c.put<SafetyBuffer>(`${API}/products/${enc(productId)}/safety-buffer`, { safety_qty: safetyQty }, opts),
  /**
   * NEW-12: import a gateway settlement CSV (header `settlement_id,external_order_id,type,amount,currency,settled_at,description`;
   * type sale | refund | fee | adjustment; amount in major units). Idempotent per settlement id.
   */
  importSettlementCsv: (c: OwletlyClient, connectionId: ID, csv: string, opts?: Opts) =>
    c.post<{ data: SettlementImport[] }>(`${conn(connectionId)}/settlements/import`, { csv }, opts),
  listSettlements: (c: OwletlyClient, connectionId: ID, opts?: Opts) => c.get<{ data: SettlementImport[] }>(`${conn(connectionId)}/settlements`, opts),
  /** Recovery: match an import's open items again (after their cause was fixed). */
  rerunSettlement: (c: OwletlyClient, importId: ID, opts?: Opts) => c.post<{ resolved: number }>(`${API}/settlements/${enc(importId)}/rerun`, undefined, opts),
  listReconciliation: (c: OwletlyClient, filter?: { connection_id?: ID; status?: ReconciliationItem['status'] }, opts?: Opts) =>
    c.get<{ data: ReconciliationItem[] }>(`${API}/reconciliation`, { ...opts, query: { ...filter } }),
  /** Book the item as reported (note required; the difference goes to other income / misc expense). */
  acceptReconciliation: (c: OwletlyClient, id: ID, note: string, opts?: Opts) =>
    c.post<ReconciliationItem>(`${API}/reconciliation/${enc(id)}/accept`, { note }, opts),
  /** Book nothing (note required). */
  ignoreReconciliation: (c: OwletlyClient, id: ID, note: string, opts?: Opts) =>
    c.post<ReconciliationItem>(`${API}/reconciliation/${enc(id)}/ignore`, { note }, opts),
  /** Match it again: `resolved` when its cause was fixed, still `open` otherwise. */
  retryReconciliation: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<ReconciliationItem>(`${API}/reconciliation/${enc(id)}/retry`, {}, opts),
  /** NEW-22 "Assist me": ask Owletly's team to help connect a shop (one open request per platform). */
  requestAssist: (c: OwletlyClient, input: { platform: Platform; shop?: string; message?: string }, opts?: Opts) =>
    c.post<AssistRequest>(`${API}/assist-requests`, input, opts),
  listAssist: (c: OwletlyClient, opts?: Opts) => c.get<{ data: AssistRequest[] }>(`${API}/assist-requests`, opts),
  cancelAssist: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<AssistRequest>(`${API}/assist-requests/${enc(id)}/cancel`, undefined, opts),
  /** NEW-23: the connection's channel-held stock (FBA / FBD) as a location. */
  channelStock: (c: OwletlyClient, connectionId: ID, opts?: Opts) => c.get<ChannelHeldLocation>(`${conn(connectionId)}/channel-stock`, opts),
  /** Read the channel's own counts now. */
  refreshChannelStock: (c: OwletlyClient, connectionId: ID, opts?: Opts) =>
    c.post<ChannelHeldLocation>(`${conn(connectionId)}/channel-stock/refresh`, undefined, opts),
  /** Correct a channel-held count by hand (reason required, audited). 409 not_channel_held. */
  correctChannelStock: (c: OwletlyClient, linkId: ID, qty: number, reason: string, opts?: Opts) =>
    c.put<Link>(`${API}/links/${enc(linkId)}/channel-stock`, { qty, reason }, opts),
  channelStockHistory: (c: OwletlyClient, linkId: ID, opts?: Opts) =>
    c.get<{ data: ChannelStockCorrection[] }>(`${API}/links/${enc(linkId)}/channel-stock/history`, opts),
}

/** TanStack Query keys. */
export const connectKeys = {
  all: ['connect'] as const,
  platforms: () => ['connect', 'platforms'] as const,
  connections: (includeDisconnected = false) => ['connect', 'connections', includeDisconnected] as const,
  connection: (id: ID) => ['connect', 'connection', id] as const,
  links: (id: ID, status?: LinkStatus) => ['connect', 'links', id, status ?? ''] as const,
  runs: (id: ID, params?: PageParams & { kind?: RunKind }) => ['connect', 'runs', id, params ?? {}] as const,
  webhooks: (id: ID) => ['connect', 'webhooks', id] as const,
  orders: (filter?: { connection_id?: ID; state?: OrderLinkState }) => ['connect', 'orders', filter ?? {}] as const,
  payouts: (connectionId?: ID) => ['connect', 'payouts', connectionId ?? ''] as const,
  alerts: (status?: 'open' | 'resolved') => ['connect', 'alerts', status ?? ''] as const,
  payout: (id: ID) => ['connect', 'payout', id] as const,
  clearing: (connectionId?: ID) => ['connect', 'clearing', connectionId ?? ''] as const,
  channelListing: (connectionId: ID, productId: ID) => ['connect', 'channel-listing', connectionId, productId] as const,
  privacy: (filter?: { connection_id?: ID; status?: PrivacyRequest['status'] }) => ['connect', 'privacy', filter ?? {}] as const,
  sourcingOrders: (filter?: { order_id?: ID; connection_id?: ID }) => ['connect', 'sourcing-orders', filter ?? {}] as const,
  lastUnit: (status?: string) => ['connect', 'last-unit', status ?? ''] as const,
  safetyBuffer: (productId: ID) => ['connect', 'safety-buffer', productId] as const,
  settlements: (connectionId: ID) => ['connect', 'settlements', connectionId] as const,
  reconciliation: (filter?: { connection_id?: ID; status?: string }) => ['connect', 'reconciliation', filter ?? {}] as const,
  assist: () => ['connect', 'assist'] as const,
  channelStock: (connectionId: ID) => ['connect', 'channel-stock', connectionId] as const,
}

// ── helpers ──────────────────────────────────────────────────────────────────────────────────

/** True when the platform declares the capability. */
export const can = (p: Pick<PlatformView, 'capabilities'> | Pick<Connection, 'capabilities'>, cap: Capability) =>
  p.capabilities.includes(cap)

/** What the owner sees back on the console after the consent round trip (`?connect=…`). */
export type ConnectReturn =
  /** `reconnected`: an in-place reconnect (`reconnect`) renewed this existing connection's credentials. */
  | { result: 'connected'; platform: string; connectionId: ID; reconnected?: boolean }
  /** `connectionId` is set when a reconnect was refused (e.g. `account_mismatch`: another account signed in). */
  | { result: 'error'; platform: string; code: string; connectionId?: ID }
  | null

export function parseConnectReturn(search: string): ConnectReturn {
  const q = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const platform = q.get('platform') ?? ''
  switch (q.get('connect')) {
    case 'connected': {
      const id = q.get('connection')
      return id ? { result: 'connected', platform, connectionId: id } : null
    }
    case 'reconnected': {
      const id = q.get('connection')
      return id ? { result: 'connected', platform, connectionId: id, reconnected: true } : null
    }
    case 'error': {
      const id = q.get('connection')
      return id ? { result: 'error', platform, code: q.get('code') ?? 'error', connectionId: id } : { result: 'error', platform, code: q.get('code') ?? 'error' }
    }
  }
  return null
}

/**
 * A consent that came back WITHOUT the starting browser's binding cookie (`?connect=confirm&confirm=<token>`): nothing
 * was connected yet. Ask the signed-in owner — `pendingConsent` ("Connect <account> to this workspace?") then
 * `confirmConsent` / `declineConsent`; `connectionId` is set for a reconnect. `parseConnectReturn` answers null for it.
 */
export interface ConsentConfirmReturn {
  platform: string
  confirm: string
  connectionId?: ID
  /** NEW-22: a WooCommerce request — ask for the code shown in the shop (`PendingConsent.verification`). */
  verify?: boolean
}

export function parseConsentConfirm(search: string): ConsentConfirmReturn | null {
  const q = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const tok = q.get('confirm')
  if (q.get('connect') !== 'confirm' || !tok) return null
  const id = q.get('connection')
  const platform = q.get('platform') ?? ''
  const out: ConsentConfirmReturn = id ? { platform, confirm: tok, connectionId: id } : { platform, confirm: tok }
  if (q.get('verify') === '1') out.verify = true
  return out
}

/** The quantity a link shows on the channel: available − buffer, capped by max, never negative, 0 while paused. */
export function pushQuantity(available: number, buffer: number, max?: number, paused = false): number {
  if (paused) return 0
  let v = Math.floor(available - buffer)
  if (max !== undefined && v > max) v = Math.floor(max)
  return v > 0 ? v : 0
}

/**
 * The tax a marketplace remits itself on an order link (`channel_remitted_tax_minor`; 0 when absent — an older server —
 * or for orders whose tax is the seller's). Not part of `total_minor`: the buyer paid the channel total + this.
 */
export const channelRemittedTax = (o: Pick<OrderLink, 'channel_remitted_tax_minor'>) => Math.max(0, o.channel_remitted_tax_minor ?? 0)

/** Payout arithmetic check (net = gross − fees − shipping − refunds + adjustments). */
export const payoutBalances = (p: Pick<Payout, 'gross_minor' | 'fees_minor' | 'shipping_minor' | 'refunds_minor' | 'adjustments_minor' | 'net_minor'>) =>
  p.gross_minor - p.fees_minor - p.shipping_minor - p.refunds_minor + p.adjustments_minor === p.net_minor

export type ConnectPage<T> = Page<T>
