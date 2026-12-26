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
import type { ID, MoneyValue, Page } from '../types'
import type { Alert, AssistRequest, Capability, ChannelHeldLocation, ChannelListing, ChannelStockCorrection, ClearingView, ConnectApiKey, Connection, ConsentResult, Health, IntegrationMode, LastUnitDecision, Link, LinkPatch, LinkStatus, LocationsResult, OrderLink, Payout, PendingConsent, Platform, PlatformView, PrivacyRequest, ReconciliationItem, ReconnectInput, SafetyBuffer, SettingsPatch, SettleClearing, SettlementImport, SourcingOffer, SourcingOrder, StartConnect, StartResult, SyncRun, WebhookRow } from '../generated/connect.generated'
export type * from '../generated/connect.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/connect'
export type PlatformKind = 'store' | 'marketplace' | 'catalog' | 'digital' | 'sourcing'
export type HealthStatus = 'ok' | 'degraded' | 'down' | 'paused'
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

/** One failed item of a run. */
export interface RunItemError {
  /** A channel order is named "<number> (<external id>)". */
  ref?: string
  code: string
  message?: string
  /** The order link of a failed channel order (retried, or dismissed with `dismissImport`). */
  order_link_id?: ID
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
