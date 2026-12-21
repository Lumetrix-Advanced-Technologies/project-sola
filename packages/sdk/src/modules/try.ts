/**
 * try — WebAR try-on assets, 3D / 360 viewers and shareable try-on links (owletly try).
 * Server: services/core/internal/modules/try · docs: kb/architecture/modules/try.md.
 *
 * `try` is a reserved word, so the binding is `tryOn` (`import { tryOn }` or `import { try as tryApi }`).
 *
 * Two surfaces, one module:
 *
 *  1. PUBLIC (`/public/v1/try/…`, no credentials). The customer's page (apps/checkout, route `/try/<token>`)
 *     calls these with the share-link token as the only credential. Every function takes `auth: false`, so a
 *     401 never triggers the app's sign-out handler. Tokens are opaque (71 URL-safe characters). A dead link
 *     answers 404 with `code` `link_not_found`, `link_expired` or `link_revoked` (show "ask the shop for a new
 *     link"). The flow of a page: `experience` → render → `visit` a `view` event (keep the returned
 *     `session_id`) → `rotate` / `ar_launch` / `cta_click` events (send `duration_ms` now and then) → the order
 *     button opens `checkout.url`, or, when it is null, calls `checkout` first. `createVisitTracker` does the
 *     session bookkeeping for you.
 *  2. TENANT (`/v1/try/…`, bearer token). The merchant console manages assets and share links and reads the
 *     funnel. Reads need `try.read` (every role); assets need `try.asset.manage`; share links need
 *     `try.link.manage` (marketer, admin, owner). The shareable `url` / `token` of a link are bearer secrets and
 *     are only returned to callers who hold `try.link.manage`, and only while the link works.
 *
 * Assets are URL-based: the file lives on the merchant's CDN (https, public host, port 443). A new asset is
 * `processing` until a background check (HEAD request) passes (`ready`) or fails (`failed` + `status_reason`).
 * Only `ready` assets reach customers. Money is `<name>_minor` (integer paisa) + `currency` (BDT). Rates are
 * basis points of visits (10000 = 100 %); days are calendar days of the workspace's zone (`timezone`; BUG-1043).
 *
 * Problem `code`s worth handling: 400 `validation_failed` (with `errors[]` per field, e.g. `url_scheme`,
 * `url_host`, `url_extension`, `kind_disabled`), 404 `not_found`, 404 `session_not_found`, 409 `asset_exists`,
 * 409 `version_conflict`, 422 `asset_limit`, 422 `product_unavailable`, 422 `probe_disabled`, 422 `cta_disabled`,
 * 429 `rate_limited` (honour `retry_after`), 503 `catalog_unavailable` / `checkout_unavailable`.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, Page, Timestamp } from '../types'
import type { PublicMerchant } from './checkout'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const PUB = '/public/v1/try'
const API = '/v1/try'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** `glb` / `usdz`: 3D models (usdz is iOS AR Quick Look); `image360`: a 360° image or spin strip; overlays: try-on layers. */
export type AssetKind = 'glb' | 'usdz' | 'image360' | 'face_overlay' | 'wrist_overlay' | 'ear_overlay'
export type AssetStatus = 'ready' | 'processing' | 'failed'
/** Derived from the row and the clock: revoked wins over expired. */
export type LinkState = 'active' | 'expired' | 'revoked'
export type LinkChannel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual'
/** `heartbeat` only refreshes the visit's duration. */
export type VisitEventType = 'view' | 'ar_launch' | 'rotate' | 'cta_click' | 'heartbeat'
export type DeviceClass = 'mobile' | 'tablet' | 'desktop' | 'unknown'
export type OsName = 'ios' | 'android' | 'windows' | 'macos' | 'linux' | 'other'
/** What the page renders: `no_assets` = sellable but nothing viewable yet; `unavailable` = product archived / gone. */
export type ExperienceState = 'ready' | 'no_assets' | 'unavailable'
/** Viewer modes the assets can feed, in default-preference order. */
export type ViewerMode = '3d' | '360' | 'ar' | 'face_tryon' | 'ear_tryon' | 'wrist_tryon'
export type CheckoutUnavailableReason = 'disabled' | 'links_unavailable' | 'not_sellable'

/** Valid placement anchors per kind (the first is the viewer's default). `image360` has none. */
export const ANCHORS: Record<AssetKind, readonly string[]> = {
  glb: ['floor', 'wall'],
  usdz: ['floor', 'wall'],
  image360: [],
  face_overlay: ['face', 'forehead', 'eyes', 'nose', 'mouth', 'chin'],
  ear_overlay: ['both_ears', 'left_ear', 'right_ear'],
  wrist_overlay: ['left_wrist', 'right_wrist'],
}

// ── assets ───────────────────────────────────────────────────────────────────────────────────

export interface Vec3 {
  x: number
  y: number
  z: number
}

/** Placement hints stored with an asset. A closed set of keys: anything else is rejected with 400. */
export interface AssetMetadata {
  anchor?: string
  /** Uniform scale, 0.01 .. 100. */
  scale?: number
  /** Metres from the anchor, each axis -10 .. 10. */
  offset?: Vec3
  /** Degrees, each axis -360 .. 360. */
  rotation?: Vec3
  /** image360 only: frames of a spin strip (2..360). */
  frames?: number
  /** glb / usdz only: `auto` = resizable in AR, `fixed` = true size. */
  ar_scale?: 'auto' | 'fixed'
  credit?: string
  license?: string
  source?: string
  note?: string
}

export interface TryAsset {
  id: ID
  product_id: ID
  kind: AssetKind
  name: string
  url: string
  poster_url: string | null
  metadata: AssetMetadata
  status: AssetStatus
  /** Why the check failed (`http_404: …`, `bad_content_type`, `too_large`, `timeout`, …). */
  status_reason: string
  size_bytes: number | null
  content_type: string
  position: number
  checked_at: Timestamp | null
  /** Bumped on every edit; send it back in a PATCH for optimistic locking. */
  version: number
  created_by?: string
  created_at: Timestamp
  updated_at: Timestamp
}

export interface CreateAssetInput {
  product_id: ID
  kind: AssetKind
  name?: string
  /** https, public DNS name, port 443, extension fitting the kind (a URL without extension is fine). */
  url: string
  poster_url?: string | null
  metadata?: AssetMetadata
  /** Display order; default = after the product's last asset. */
  position?: number
}

/** The kind and the product are fixed for life: replace the asset instead. `poster_url: null` clears the poster. */
export interface UpdateAssetInput {
  name?: string
  /** A new URL sends the asset back through the check (`processing`). */
  url?: string
  poster_url?: string | null
  /** Replaces the whole metadata document. */
  metadata?: AssetMetadata
  position?: number
  /** 409 `version_conflict` when someone else edited it meanwhile. */
  version?: number
}

export interface AssetProbe {
  ok: boolean
  http_status?: number
  reason?: string
  detail?: string
  content_type?: string
  size_bytes: number | null
}

/** `POST /assets/{id}/validate`: the asset after an on-demand HEAD check, and what the check saw. */
export interface ValidateAssetResult {
  asset: TryAsset
  probe: AssetProbe
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListAssetsParams = {
  product_id?: ID
  kind?: AssetKind
  status?: AssetStatus
  limit?: number
  cursor?: string | null
}

// ── share links ──────────────────────────────────────────────────────────────────────────────

export interface ShareLink {
  id: ID
  product_id: ID
  contact_id: ID | null
  label: string
  channel: LinkChannel | (string & {})
  state: LinkState
  expires_at: Timestamp
  revoked_at: Timestamp | null
  revoked_reason?: string
  opened_at: Timestamp | null
  last_viewed_at: Timestamp | null
  /** Visits (not page loads): a retried view of the same visit does not count twice. */
  views_count: number
  created_by?: string
  created_at: Timestamp
  updated_at: Timestamp
  /** The customer's URL (<origin>/try/<token>). Only for `try.link.manage`, only while `state === 'active'`. */
  url?: string
  /** The bearer secret inside `url`. Same visibility. */
  token?: string
  /** Only on create: true when an identical live link was returned instead of a new one (HTTP 200 instead of 201). */
  reused?: boolean
}

export interface CreateShareLinkInput {
  product_id: ID
  /** Link it to a customer: pressing "send" twice returns the same link while it has half its life left. */
  contact_id?: ID | null
  /** Hours; default = setting `share_link_ttl_hours` (168), capped by `max_share_link_ttl_hours`. */
  ttl_hours?: number
  label?: string
  channel?: LinkChannel
}

export type ListShareLinksParams = {
  product_id?: ID
  contact_id?: ID
  state?: LinkState
  limit?: number
  cursor?: string | null
}

// ── visits and analytics ─────────────────────────────────────────────────────────────────────

/** One viewing visit of a share link. No personal data: only the device class and OS of the browser. */
export interface Visit {
  id: ID
  link_id: ID
  product_id: ID
  contact_id?: ID | null
  started_at: Timestamp
  last_event_at: Timestamp
  duration_ms: number
  ar_launched: boolean
  ar_launches: number
  rotations: number
  cta_clicked: boolean
  cta_clicks: number
  converted: boolean
  converted_at: Timestamp | null
  device: DeviceClass
  os: OsName
}

export type ListVisitsParams = {
  product_id?: ID
  link_id?: ID
  device?: DeviceClass
  converted?: boolean
  limit?: number
  cursor?: string | null
}

export interface FunnelCounts {
  /** Visits. */
  views: number
  /** Distinct share links that were visited. */
  links: number
  /** Visits that launched AR / how many launches. */
  ar_sessions: number
  ar_launches: number
  /** Visits that tapped the order button / how many taps. */
  cta_sessions: number
  cta_clicks: number
  /** Visits that ended in an order. */
  conversions: number
  avg_duration_ms: number
}

/** Rates are basis points of visits (2500 = 25 %); `cta_conversion_rate_bp` is orders per button-tapping visit. */
export interface FunnelMetrics extends FunnelCounts {
  ar_rate_bp: number
  cta_rate_bp: number
  conversion_rate_bp: number
  cta_conversion_rate_bp: number
}

export interface ProductFunnel extends FunnelMetrics {
  product_id: ID
  sku?: string
  name?: string
}

export interface DayFunnel extends FunnelMetrics {
  /** Calendar day of the workspace's zone (`TryAnalytics.timezone`), YYYY-MM-DD; every day of the range is present (zero-filled). */
  day: string
}

export interface GroupFunnel extends FunnelMetrics {
  key: string
}

export interface TryAnalytics {
  from: Timestamp
  to: Timestamp
  totals: FunnelMetrics
  /** Most visited first. */
  products: ProductFunnel[]
  daily: DayFunnel[]
  devices: GroupFunnel[]
  os: GroupFunnel[]
  /** IANA zone of the days: the workspace's (Asia/Dhaka in Bangladesh; BUG-1043). */
  timezone?: string
}

/** `from` / `to`: a date of the workspace's zone (YYYY-MM-DD, `to` inclusive) or an RFC 3339 instant (`to` exclusive); default = the last 30 days. */
export type AnalyticsParams = {
  from?: string
  to?: string
  product_id?: ID
  /** Products listed (default 20, max 100). */
  limit?: number
}

// ── settings and meta ────────────────────────────────────────────────────────────────────────

export interface ViewerTheme {
  brand_name: string
  logo_url: string
  /** The shop's accent, `#RRGGBB`; empty (the default) = neutral ink, never an owletly colour */
  primary: string
  background: string
  text: string
  cta_label: string
  cta_label_bn: string
  show_price: boolean
  auto_rotate: boolean
  shadow_intensity: number
  exposure: number
  environment: 'neutral' | 'studio' | 'outdoor'
}

/** Effective module settings (defaults ⊕ global ⊕ workspace); edited from the ops console. */
export interface TrySettings {
  max_asset_mb: number
  enabled_kinds: AssetKind[]
  share_link_ttl_hours: number
  max_share_link_ttl_hours: number
  viewer_theme: ViewerTheme
  max_assets_per_product: number
  probe_assets: boolean
  probe_timeout_seconds: number
  asset_host_allowlist: string[]
  cta_enabled: boolean
  cta_link_ttl_hours: number
  cta_prefetch: boolean
  events_per_link_per_hour: number
  sessions_per_link_per_hour: number
  session_window_minutes: number
  max_session_minutes: number
  expired_link_retention_days: number
  session_retention_days: number
  public_base_url: string
  link_path_prefix: string
}

/** What the console needs to build its forms. Flags: `try.viewer_3d` (default on), `try.face_ar` (horizon, default off). */
export interface TryMeta {
  kinds: AssetKind[]
  statuses: AssetStatus[]
  event_types: VisitEventType[]
  anchors: Record<AssetKind, string[]>
  settings: TrySettings
  flags: Record<string, boolean>
  can_manage_assets: boolean
  can_manage_links: boolean
}

// ── public experience ────────────────────────────────────────────────────────────────────────

/** An asset as the customer's page sees it: ready, enabled and flag-allowed only. */
export interface PublicAsset {
  id: ID
  kind: AssetKind
  name: string
  url: string
  poster_url: string | null
  size_bytes: number | null
  content_type: string
  metadata: AssetMetadata
}

/** The live price of the product (owletly stock: season, event and off-season rules). `null` when the theme hides prices. */
export interface PublicPrice {
  amount_minor: number
  /** The regular price, for "was ৳X" displays. */
  list_minor: number
  currency: string
  /** Formatted for people, e.g. ৳1,299.00. */
  display: string
  on_sale: boolean
  rule: string
  detail?: string
  event_name?: string
  pre_order: boolean
  valid_until?: Timestamp
}

export interface PublicProduct {
  id: ID
  sku: string
  name: string
  name_bn?: string
  description?: string
  category?: string
  images?: string[]
  attributes?: Record<string, string>
  variant_count: number
  /** false once the product is archived. */
  active: boolean
  /** Sellable right now (a pre-order counts). */
  available: boolean
  price: PublicPrice | null
}

export interface ARSupport {
  /** iOS: a usdz asset exists. */
  quick_look: boolean
  /** Android: a glb asset exists. */
  scene_viewer: boolean
  webxr: boolean
}

export interface ViewerConfig {
  theme: ViewerTheme
  modes: ViewerMode[]
  default_mode: ViewerMode | ''
  ar: ARSupport
}

/** The order button. `url` is the single-use cart link when present; null → call `checkout` when it is tapped. */
export interface CheckoutCta {
  available: boolean
  label?: string
  label_bn?: string
  url: string | null
  reason?: CheckoutUnavailableReason
}

/** GET /public/v1/try/experiences/{token}. */
export interface Experience {
  state: ExperienceState
  link: { id: ID; expires_at: Timestamp }
  /**
   * The seller, as the shop's checkout pages show it: name, initials, colour and whether "Powered by owletly" shows
   * (`show_powered_by`: on unless a paid plan turned it off). `viewer.theme`'s `brand_name`, `logo_url` and `primary`
   * override it on this page. Absent from servers before BUG-0625 (show the footer then).
   */
  merchant?: PublicMerchant
  product: PublicProduct | null
  assets: PublicAsset[]
  viewer: ViewerConfig
  checkout: CheckoutCta
}

export interface VisitEventInput {
  type: VisitEventType
  /** Time on the page so far, ms. The server caps it by the wall clock, so it cannot be inflated. */
  duration_ms?: number
  /** From the first answer; without it a `view` starts a new visit and other events join the latest fresh one. */
  session_id?: ID
}

export interface VisitEventResult {
  session_id: ID | null
  recorded: boolean
  /** true when this event started a new visit. */
  started: boolean
  /** `bot`: a link-preview or crawler request that was ignored. */
  reason?: string
}

export interface CheckoutResult {
  /** The single-use cart link (apps/checkout `/o/<token>`). */
  url: string
  session_id: ID | null
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

export const tryOn = {
  // ── public (the customer's page; no credentials) ──

  /** The page payload: product, live price, assets, viewer config and the order button. 404 `link_not_found | link_expired | link_revoked` when dead. */
  experience: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.get<Experience>(`${PUB}/experiences/${enc(token)}`, { ...opts, auth: false }),

  /** Report one visit event. Cheap and idempotent enough to fire-and-forget; use `createVisitTracker` for the session bookkeeping. */
  visit: (c: OwletlyClient, token: string, input: VisitEventInput, opts?: PublicOpts) =>
    c.post<VisitEventResult>(`${PUB}/experiences/${enc(token)}/events`, input, { ...opts, auth: false }),

  /**
   * The order button when `experience.checkout.url` is null (or stale): records the tap and creates the
   * single-use cart link. 422 `product_unavailable | cta_disabled`, 503 `checkout_unavailable`.
   */
  checkout: (c: OwletlyClient, token: string, sessionId?: ID | null, opts?: PublicOpts) =>
    c.post<CheckoutResult>(`${PUB}/experiences/${enc(token)}/checkout`, sessionId ? { session_id: sessionId } : undefined, { ...opts, auth: false }),

  // ── tenant: assets ──

  /** The settings, flags, kinds and anchors the console forms need. Needs `try.read`. */
  meta: (c: OwletlyClient, opts?: Opts) => c.get<TryMeta>(`${API}/meta`, opts),
  /** Newest first. Needs `try.read`. */
  listAssets: (c: OwletlyClient, params?: ListAssetsParams, opts?: Opts) => c.page<TryAsset>(`${API}/assets`, params, opts),
  getAsset: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<TryAsset>(`${API}/assets/${enc(id)}`, opts),
  /** Register an asset by URL (needs `try.asset.manage`). Comes back `processing`; poll or reload until `ready` / `failed`. */
  createAsset: (c: OwletlyClient, input: CreateAssetInput, opts?: Opts) =>
    c.post<TryAsset>(`${API}/assets`, input, { idempotencyKey: true, ...opts }),
  updateAsset: (c: OwletlyClient, id: ID, input: UpdateAssetInput, opts?: Opts) => c.patch<TryAsset>(`${API}/assets/${enc(id)}`, input, opts),
  deleteAsset: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${API}/assets/${enc(id)}`, opts),
  /** Check the URL right now (HEAD request) instead of waiting for the background check. 422 `probe_disabled` when probing is off. */
  validateAsset: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<ValidateAssetResult>(`${API}/assets/${enc(id)}/validate`, undefined, opts),

  // ── tenant: share links ──

  /** Newest first. URLs and tokens are only included for `try.link.manage`. */
  listShareLinks: (c: OwletlyClient, params?: ListShareLinksParams, opts?: Opts) => c.page<ShareLink>(`${API}/share-links`, params, opts),
  getShareLink: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<ShareLink>(`${API}/share-links/${enc(id)}`, opts),
  /**
   * Issue a link to send in a chat (needs `try.link.manage`). 201 for a new link, 200 when a contact already
   * had a live link for the product (the same URL is returned).
   */
  createShareLink: (c: OwletlyClient, input: CreateShareLinkInput, opts?: Opts) =>
    c.post<ShareLink>(`${API}/share-links`, input, { idempotencyKey: true, ...opts }),
  /** Stop a link now (idempotent). */
  revokeShareLink: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<ShareLink>(`${API}/share-links/${enc(id)}/revoke`, reason ? { reason } : undefined, opts),

  // ── tenant: visits and funnel ──

  listVisits: (c: OwletlyClient, params?: ListVisitsParams, opts?: Opts) => c.page<Visit>(`${API}/sessions`, params, opts),
  /** Views, AR launches, order-button rate and conversions: overall, per product, per day, per device and OS. */
  analytics: (c: OwletlyClient, params?: AnalyticsParams, opts?: Opts) => c.get<TryAnalytics>(`${API}/analytics`, { ...opts, query: params }),
}

// `try` is a reserved word as a binding name; it is fine as an export name.
export { tryOn as try }
export type TryApi = typeof tryOn

// ── helpers ──────────────────────────────────────────────────────────────────────────────────

/** Extract the token from a share URL (`https://shop.example.com/try/<token>`), or return the input if it already is one. */
export function tokenFromUrl(urlOrToken: string): string {
  const s = urlOrToken.trim().split(/[?#]/)[0] ?? ''
  return s.replace(/\/+$/, '').split('/').pop() ?? ''
}

/** Basis points → percent with one decimal for display (2742 → 27.4). */
export function bpToPercent(bp: number): number {
  return Math.round(bp / 10) / 10
}

export type ArPlatform = 'ios' | 'android' | 'other'

/** The platform for AR launching from a User-Agent. (iPadOS 13+ reports as macOS: treat touch-capable Macs as iOS yourself.) */
export function arPlatform(userAgent: string): ArPlatform {
  if (/iPhone|iPad|iPod/i.test(userAgent)) return 'ios'
  if (/Android/i.test(userAgent)) return 'android'
  return 'other'
}

/**
 * The asset to hand to the platform's AR launcher: iOS Quick Look wants the `usdz`, Android Scene Viewer and
 * WebXR want the `glb`. null when this device cannot launch AR with what the product has.
 */
export function arAssetFor(assets: PublicAsset[], platform: ArPlatform): PublicAsset | null {
  const want: AssetKind | null = platform === 'ios' ? 'usdz' : platform === 'android' ? 'glb' : null
  return (want && assets.find((a) => a.kind === want)) || null
}

/** Whether the page should show the order button at all. */
export function canOrder(e: Experience): boolean {
  return e.state !== 'unavailable' && e.checkout.available
}

/** Percentage off the list price, or 0 (for a "−15 %" badge). */
export function discountPercent(p: PublicPrice | null): number {
  if (!p || !p.on_sale || p.list_minor <= 0) return 0
  return Math.round(((p.list_minor - p.amount_minor) / p.list_minor) * 100)
}

export interface VisitTracker {
  /** The visit id once the server has issued one. */
  readonly sessionId: ID | null
  /** Send an event. Never throws: tracking must not break the page. Resolves to the result, or null on failure / bot. */
  track(type: VisitEventType): Promise<VisitEventResult | null>
  /** The order button for a null `checkout.url`: records the tap and returns the cart link URL. */
  checkout(): Promise<string>
}

/**
 * Keeps a visit's session id and elapsed time for a page: `track('view')` on load, `track('rotate')` on the first
 * drag, `track('ar_launch')`, `track('cta_click')` when the order button is tapped. `now` is injectable for tests.
 */
export function createVisitTracker(c: OwletlyClient, token: string, now: () => number = () => Date.now()): VisitTracker {
  const t0 = now()
  let sessionId: ID | null = null
  return {
    get sessionId() {
      return sessionId
    },
    async track(type) {
      try {
        const res = await tryOn.visit(c, token, { type, duration_ms: Math.max(0, Math.round(now() - t0)), ...(sessionId ? { session_id: sessionId } : {}) })
        if (res.session_id) sessionId = res.session_id
        return res.recorded ? res : null
      } catch {
        return null
      }
    },
    async checkout() {
      const res = await tryOn.checkout(c, token, sessionId)
      if (res.session_id) sessionId = res.session_id
      return res.url
    },
  }
}

/** Page type for list responses, re-exported for convenience. */
export type TryAssetPage = Page<TryAsset>

/** Query keys, so invalidation stays consistent across apps. */
export const tryKeys = {
  all: ['try'] as const,
  meta: () => ['try', 'meta'] as const,
  assets: (params?: ListAssetsParams) => ['try', 'assets', params ?? {}] as const,
  asset: (id: ID) => ['try', 'asset', id] as const,
  shareLinks: (params?: ListShareLinksParams) => ['try', 'share-links', params ?? {}] as const,
  shareLink: (id: ID) => ['try', 'share-link', id] as const,
  visits: (params?: ListVisitsParams) => ['try', 'visits', params ?? {}] as const,
  analytics: (params?: AnalyticsParams) => ['try', 'analytics', params ?? {}] as const,
  /** Public page state is per token and never shared across customers. */
  experience: (token: string) => ['try', 'public', 'experience', token] as const,
}
