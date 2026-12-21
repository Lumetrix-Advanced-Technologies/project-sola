/**
 * live — Facebook / Instagram live selling (/v1/live/…, owletly live).
 * Server: services/core/internal/modules/live; docs: kb/architecture/modules/live.md.
 *
 * Permissions: reads need `live.read` (every role incl. viewer); creating/starting/ending sessions, featuring
 * products, simulating comments, claiming or releasing locks need `live.session.manage` (sales, admin, owner).
 * Checkout links are bearer secrets: `checkout_url` is "" for principals without live.session.manage.
 * Money is `<name>_minor` (integer paisa) + `currency`; quantities are decimal strings ("2").
 *
 * The live console follows a session with `live.stream(...)` (Server-Sent Events over fetch, so the bearer
 * token is sent as a header; EventSource cannot) or polls `live.feed(...)` with the returned cursor.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── enums ────────────────────────────────────────────────────────────────────────────────────

export type LivePlatform = 'facebook' | 'instagram'
export type LiveSessionStatus = 'scheduled' | 'live' | 'ended'
/** What live did with a comment. */
export type LiveCommentAction =
  | 'pending'
  | 'none'
  | 'claimed'
  | 'duplicate'
  | 'out_of_stock'
  | 'unknown_code'
  | 'needs_variant'
  | 'ignored'
/** Claim (stock lock) status. ordered = converted into an order (event catalog: live.lock.converted). */
export type LiveClaimStatus = 'locked' | 'ordered' | 'expired' | 'released' | 'cancelled'
export type LiveReplyStatus = 'none' | 'pending' | 'sent' | 'failed' | 'skipped' | 'unsupported'
export type LiveReplyKind = '' | 'claimed' | 'claimed_no_link' | 'duplicate' | 'out_of_stock' | 'price' | 'needs_variant' | 'unknown_code'
export type LiveIntent = 'claim' | 'price' | 'none'

// ── resources ────────────────────────────────────────────────────────────────────────────────

/** A product featured in a session under a code. */
export interface LiveFeatured {
  code: string
  product_id: ID
  sku: string
  name: string
  /** Overlay price for the stream (display only; orders are priced by the catalog). */
  live_price_minor: number | null
  currency: Currency
  /** Most units one viewer may hold or order of this code (every size/colour together). */
  max_per_customer: number | null
  position: number
}

export interface LiveSessionCounts {
  comments: number
  claims: number
  locked: number
  ordered: number
}

export interface LiveSession {
  id: ID
  title: string
  platform: LivePlatform
  /** Page id / Instagram account id. */
  account_id: string
  /** Meta live video id ("<page>_<video>") or IG live media id; routes webhook comments to this session. */
  external_video_id: string
  status: LiveSessionStatus
  scheduled_at: Timestamp | null
  started_at: Timestamp | null
  ended_at: Timestamp | null
  /** Session override; null = the lock_ttl_minutes setting. */
  lock_ttl_minutes: number | null
  effective_lock_ttl_minutes: number
  /** RE2 code regex override; "" = the code_pattern setting. */
  code_pattern: string
  /** The product on screen now: code-less claims ("nibo") and price questions ("dam koto?") refer to it. */
  current_code: string
  notes: string
  featured: LiveFeatured[]
  /** Snapshot frozen when the session ended (comments, claims, ordered, revenue_minor, conversion_bp, …). */
  stats: Record<string, unknown>
  counts?: LiveSessionCounts
  created_by: string
  seeded?: boolean
  version: number
  rev: number
  created_at: Timestamp
  updated_at: Timestamp
}

/** Parser output for one comment. */
export interface LiveParsed {
  intent: LiveIntent
  code?: string
  codes?: string[]
  qty?: number
  qty_explicit?: boolean
  size?: string
  color?: string
  numbers?: number[]
  keyword?: string
  question?: boolean
  negated?: boolean
  language?: 'bn' | 'en'
}

export interface LiveComment {
  id: ID
  session_id: ID
  platform: LivePlatform
  external_comment_id: string
  author_external_id: string
  author_name: string
  text: string
  source: 'webhook' | 'simulated' | 'seed'
  parsed: LiveParsed
  action: LiveCommentAction
  action_reason: string
  product_id: ID | null
  claim_id: ID | null
  contact_id: ID | null
  reply_kind: LiveReplyKind
  reply_status: LiveReplyStatus
  reply_error: string
  replied_at: Timestamp | null
  public_reply_status: LiveReplyStatus
  commented_at: Timestamp
  processed_at: Timestamp | null
  rev: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface LiveClaim {
  id: ID
  session_id: ID
  comment_id: ID
  author_external_id: string
  author_name: string
  contact_id: ID | null
  /** The sellable product reserved (the variant for sized products). */
  product_id: ID
  code: string
  sku: string
  product_name: string
  variant_label: string
  qty: string
  requested_qty: string
  unit_price_minor: number
  currency: Currency
  value_minor: number
  /** "live:<comment_id>" — the stock reservation the checkout order adopts. */
  reservation_ref: string
  reservation_id: ID | null
  link_id: ID | null
  /** Bearer link; "" once the claim left `locked` or for read-only roles. */
  checkout_url: string
  status: LiveClaimStatus
  expires_at: Timestamp
  order_id: ID | null
  order_number: string
  order_total_minor: number | null
  order_currency: Currency
  ordered_at: Timestamp | null
  expired_at: Timestamp | null
  released_at: Timestamp | null
  cancelled_at: Timestamp | null
  released_by: string
  /** Also "partial" / "qty_capped" on a locked claim that got fewer units than asked. */
  release_reason: string
  /** The adopted reservation's TTL was removed on conversion. */
  pinned: boolean
  seeded?: boolean
  rev: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface LiveProductStat {
  product_id: ID
  code: string
  name: string
  claims: number
  ordered: number
  qty_claimed: string
  qty_ordered: string
  value_minor: number
  out_of_stock: number
  price_asks: number
  last_claim_at: Timestamp
}

export interface LiveStats {
  session_id: ID
  status: LiveSessionStatus
  comments: number
  comments_by_action: Record<LiveCommentAction, number>
  /** Distinct commenters. */
  viewers: number
  claims: number
  claims_by_status: Record<LiveClaimStatus, number>
  locked: number
  ordered: number
  expired: number
  released: number
  cancelled: number
  /** Distinct orders. */
  orders: number
  /** (ordered + later cancelled) / claims in basis points. */
  conversion_bp: number
  /** Display convenience 0..1 — never use for money. */
  conversion_rate: number
  /** Σ distinct order totals, cancelled excluded. */
  revenue_minor: number
  claimed_value_minor: number
  locked_value_minor: number
  ordered_value_minor: number
  currency: Currency
  replies_sent: number
  replies_failed: number
  avg_lock_to_order_seconds: number | null
  top_products: LiveProductStat[]
  computed_at: Timestamp
}

export interface LiveOverview {
  from: Timestamp
  to: Timestamp
  sessions: number
  live_now: number
  comments: number
  claims: number
  ordered: number
  expired: number
  locked: number
  orders: number
  conversion_bp: number
  conversion_rate: number
  revenue_minor: number
  currency: Currency
  /** IANA zone the `from`/`to` dates were read in: the workspace's (Asia/Dhaka in Bangladesh; BUG-1043). Absent from older servers. */
  timezone?: string
}

export interface LiveProcessResult {
  comment: LiveComment
  claim?: LiveClaim
}

export interface LiveEndResult {
  session: LiveSession
  released_claim_ids: ID[]
}

export interface LiveReplayResult {
  session_id: ID
  processed: number
  by_action: Record<string, number>
  claimed: number
  truncated: boolean
}

/** One batch of changes (feed endpoint, and the payload of stream "snapshot" events). */
export interface LiveFeed {
  session?: LiveSession
  comments: LiveComment[]
  claims: LiveClaim[]
  stats?: LiveStats
  /** Pass back as `cursor` (or Last-Event-ID). Rows changed shortly before it may repeat: dedupe by id + rev. */
  cursor: string
  more: boolean
}

// ── inputs ───────────────────────────────────────────────────────────────────────────────────

/** Feature a product by product_id, sku or catalog code; code defaults to the product's live code. */
export interface LiveFeaturedInput {
  code?: string
  product_id?: ID
  sku?: string
  live_price_minor?: number | null
  max_per_customer?: number | null
}

export interface LiveSessionInput {
  title: string
  platform?: LivePlatform
  account_id?: string
  external_video_id?: string
  scheduled_at?: Timestamp | null
  lock_ttl_minutes?: number | null
  code_pattern?: string
  current_code?: string
  notes?: string
  featured?: LiveFeaturedInput[]
}

/** Absent fields are unchanged; lock_ttl_minutes 0 / code_pattern "" inherit the setting again. */
export interface LiveSessionPatch {
  version?: number
  title?: string
  account_id?: string
  external_video_id?: string
  scheduled_at?: Timestamp
  lock_ttl_minutes?: number
  code_pattern?: string
  current_code?: string
  notes?: string
}

export interface LiveSimulateInput {
  text: string
  author_id?: string
  author_name?: string
  comment_id?: string
}

/** Staff override of the parser (wrong code, auto-claim off, a size to pick). */
export interface LiveManualClaimInput {
  product_id?: ID
  code?: string
  qty?: number
  size?: string
  color?: string
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type LiveSessionListParams = {
  limit?: number
  cursor?: string | null
  status?: LiveSessionStatus
  platform?: LivePlatform
  q?: string
}

export type LiveCommentListParams = {
  limit?: number
  cursor?: string | null
  action?: LiveCommentAction
  author_id?: string
  /** desc (default, newest first) | asc */
  order?: 'asc' | 'desc'
}

export type LiveClaimListParams = {
  limit?: number
  cursor?: string | null
  session_id?: ID
  status?: LiveClaimStatus
  contact_id?: ID
  product_id?: ID
}

export type LiveOverviewParams = {
  /** RFC 3339 or YYYY-MM-DD (a business date in the workspace's zone, `timezone` of the answer); default: last 30 days. */
  from?: string
  to?: string
}

// ── stream ───────────────────────────────────────────────────────────────────────────────────

export type LiveStreamEvent =
  | { type: 'snapshot'; id: string; data: LiveFeed }
  | { type: 'session'; id: string; data: LiveSession }
  | { type: 'comment'; id: string; data: LiveComment }
  | { type: 'claim'; id: string; data: LiveClaim }
  | { type: 'stats'; id: string; data: LiveStats }
  | { type: 'end'; id: string; data: { reason: 'session_ended' | 'max_duration' } }

export interface LiveStreamOptions {
  /** Bearer token getter (the same one given to createClient). */
  getToken: () => string | null | undefined
  onEvent: (e: LiveStreamEvent) => void
  /** Called on connection errors before reconnecting (default: silent). */
  onError?: (err: unknown) => void
  signal?: AbortSignal
  /** Resume after this event id (cursor). */
  lastEventId?: string
  /** Reconnect after the server closes (max duration) or a network error. Default true; stops when the session ended. */
  reconnect?: boolean
  /**
   * Drop and reopen the connection when nothing (not even a keep-alive comment, sent every
   * `stream_heartbeat_seconds`, default 15) arrives for this long. Catches connections that die silently, e.g. a
   * proxy that keeps the client side open after the server side went away. Off by default; 25–45 s is sensible.
   */
  idleTimeoutMs?: number
  /** Called for every chunk received, keep-alives included (connection liveness for "last heard" UIs). */
  onActivity?: () => void
  fetch?: typeof fetch
}

/** Parses one SSE frame ("id:", "event:", "data:" lines). Exported for tests. */
export function parseSseFrame(frame: string): { id?: string; event?: string; data?: string } | null {
  const out: { id?: string; event?: string; data?: string } = {}
  const data: string[] = []
  for (const line of frame.split('\n')) {
    if (line === '' || line.startsWith(':')) continue
    const i = line.indexOf(':')
    const field = i < 0 ? line : line.slice(0, i)
    const value = i < 0 ? '' : line.slice(i + 1).replace(/^ /, '')
    if (field === 'id') out.id = value
    else if (field === 'event') out.event = value
    else if (field === 'data') data.push(value)
  }
  if (data.length > 0) out.data = data.join('\n')
  return out.event || out.data ? out : null
}

/**
 * Follows a session: GET /v1/live/sessions/{id}/stream. Resolves when the stream ends for good (session ended,
 * aborted, or reconnect=false). Reconnects with Last-Event-ID so no change is lost.
 */
export async function streamLiveSession(c: OwletlyClient, sessionId: ID, o: LiveStreamOptions): Promise<void> {
  const doFetch = o.fetch ?? ((...a: Parameters<typeof fetch>) => globalThis.fetch(...a))
  let last = o.lastEventId
  let delay = 1000
  for (;;) {
    if (o.signal?.aborted) return
    let ended = false
    // one controller per connection, so the idle watchdog can drop it without stopping the whole stream
    const conn = new AbortController()
    const onAbort = () => conn.abort()
    o.signal?.addEventListener('abort', onAbort)
    let idle: ReturnType<typeof setTimeout> | undefined
    let idled = false
    const arm = () => {
      if (!o.idleTimeoutMs) return
      clearTimeout(idle)
      idle = setTimeout(() => {
        idled = true
        conn.abort()
      }, o.idleTimeoutMs)
    }
    try {
      const headers: Record<string, string> = { Accept: 'text/event-stream' }
      const token = o.getToken()
      if (token) headers.Authorization = `Bearer ${token}`
      if (last) headers['Last-Event-ID'] = last
      arm()
      const res = await doFetch(`${c.baseUrl}/v1/live/sessions/${enc(sessionId)}/stream`, { headers, signal: conn.signal })
      if (!res.ok || !res.body) throw new Error(`live stream: HTTP ${res.status}`)
      delay = 1000
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      let buf = ''
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        arm()
        o.onActivity?.()
        buf += value.replace(/\r\n/g, '\n')
        let k: number
        while ((k = buf.indexOf('\n\n')) >= 0) {
          const frame = parseSseFrame(buf.slice(0, k))
          buf = buf.slice(k + 2)
          if (!frame?.event || frame.data === undefined) continue
          if (frame.id) last = frame.id
          const ev = { type: frame.event, id: frame.id ?? '', data: JSON.parse(frame.data) } as LiveStreamEvent
          if (ev.type === 'end' && ev.data.reason === 'session_ended') ended = true
          o.onEvent(ev)
        }
      }
    } catch (err) {
      if (o.signal?.aborted) return
      if (idled) {
        // a silent connection is replaced at once; it is not a server failure, so no back-off
        o.onError?.(new Error(`live stream: no data for ${o.idleTimeoutMs} ms, reconnecting`))
        delay = 250
      } else {
        o.onError?.(err)
        delay = Math.min(delay * 2, 30_000)
      }
    } finally {
      clearTimeout(idle)
      o.signal?.removeEventListener('abort', onAbort)
    }
    if (ended || o.reconnect === false) return
    await new Promise((r) => setTimeout(r, delay))
  }
}

// ── API ──────────────────────────────────────────────────────────────────────────────────────

const s = (id: ID) => `/v1/live/sessions/${enc(id)}`

export const live = {
  // ── sessions ──
  listSessions: (c: OwletlyClient, params?: LiveSessionListParams, opts?: Opts) => c.page<LiveSession>('/v1/live/sessions', params, opts),
  getSession: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<LiveSession>(s(id), opts),
  createSession: (c: OwletlyClient, input: LiveSessionInput, opts?: Opts) =>
    c.post<LiveSession>('/v1/live/sessions', input, { idempotencyKey: true, ...opts }),
  updateSession: (c: OwletlyClient, id: ID, patch: LiveSessionPatch, opts?: Opts) => c.patch<LiveSession>(s(id), patch, opts),
  /** Only a scheduled session without comments; end it otherwise. */
  deleteSession: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(s(id), opts),
  startSession: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<LiveSession>(`${s(id)}/start`, undefined, opts),
  /** release_locked: also release claims still holding stock (default: the release_on_end setting). */
  endSession: (c: OwletlyClient, id: ID, input?: { release_locked?: boolean }, opts?: Opts) =>
    c.post<LiveEndResult>(`${s(id)}/end`, input ?? {}, opts),

  // ── featured products ──
  getFeatured: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<List<LiveFeatured> & { current_code: string }>(`${s(id)}/featured`, opts),
  setFeatured: (c: OwletlyClient, id: ID, featured: LiveFeaturedInput[], opts?: Opts) =>
    c.put<LiveSession>(`${s(id)}/featured`, { featured }, opts),
  addFeatured: (c: OwletlyClient, id: ID, input: LiveFeaturedInput, opts?: Opts) => c.post<LiveSession>(`${s(id)}/featured`, input, opts),
  removeFeatured: (c: OwletlyClient, id: ID, code: string, opts?: Opts) => c.delete<LiveSession>(`${s(id)}/featured/${enc(code)}`, opts),

  // ── comments ──
  listComments: (c: OwletlyClient, id: ID, params?: LiveCommentListParams, opts?: Opts) =>
    c.page<LiveComment>(`${s(id)}/comments`, params, opts),
  getComment: (c: OwletlyClient, commentId: ID, opts?: Opts) => c.get<LiveProcessResult>(`/v1/live/comments/${enc(commentId)}`, opts),
  /** Stores a comment as if Meta sent it and processes it now (console demo / rehearsal). */
  simulateComment: (c: OwletlyClient, id: ID, input: LiveSimulateInput, opts?: Opts) =>
    c.post<LiveProcessResult>(`${s(id)}/simulate-comment`, input, { idempotencyKey: true, ...opts }),
  /** 422 claim_not_possible (with meta.comment) when no stock could be locked. */
  claimComment: (c: OwletlyClient, commentId: ID, input: LiveManualClaimInput, opts?: Opts) =>
    c.post<LiveProcessResult>(`/v1/live/comments/${enc(commentId)}/claim`, input, { idempotencyKey: true, ...opts }),
  /** Re-parse comments that produced no claim (after fixing the code pattern or featured list). */
  replayComments: (c: OwletlyClient, id: ID, input?: { limit?: number }, opts?: Opts) =>
    c.post<LiveReplayResult>(`${s(id)}/replay`, input ?? {}, opts),
  /** Parser preview: what would this comment do? */
  parse: (c: OwletlyClient, input: { text: string; code_pattern?: string; session_id?: ID }, opts?: Opts) =>
    c.post<{ parsed: LiveParsed; pattern_error?: string }>('/v1/live/parse', input, opts),

  // ── claims ──
  listClaims: (c: OwletlyClient, params?: LiveClaimListParams, opts?: Opts) => c.page<LiveClaim>('/v1/live/claims', params, opts),
  listSessionClaims: (c: OwletlyClient, id: ID, params?: Omit<LiveClaimListParams, 'session_id'>, opts?: Opts) =>
    c.page<LiveClaim>(`${s(id)}/claims`, params, opts),
  getClaim: (c: OwletlyClient, claimId: ID, opts?: Opts) => c.get<LiveClaim>(`/v1/live/claims/${enc(claimId)}`, opts),
  /** 409 claim_not_locked once it converted, expired or was released. */
  releaseClaim: (c: OwletlyClient, claimId: ID, input?: { reason?: string }, opts?: Opts) =>
    c.post<LiveClaim>(`/v1/live/claims/${enc(claimId)}/release`, input ?? {}, opts),

  // ── numbers & realtime ──
  stats: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<LiveStats>(`${s(id)}/stats`, opts),
  overview: (c: OwletlyClient, params?: LiveOverviewParams, opts?: Opts) => c.get<LiveOverview>('/v1/live/stats', { ...opts, query: params }),
  /** JSON polling alternative to the stream: changes after `cursor` (omit for a snapshot). */
  feed: (c: OwletlyClient, id: ID, cursor?: string, opts?: Opts) =>
    c.get<LiveFeed>(`${s(id)}/feed`, { ...opts, query: cursor ? { cursor } : undefined }),
  /** Server-Sent Events (see streamLiveSession). */
  stream: streamLiveSession,
}

export type LiveApi = typeof live

/** Query keys, so invalidation stays consistent across apps. */
export const liveKeys = {
  all: ['live'] as const,
  sessions: (params?: LiveSessionListParams) => ['live', 'sessions', params ?? {}] as const,
  session: (id: ID) => ['live', 'session', id] as const,
  comments: (id: ID, params?: LiveCommentListParams) => ['live', 'session', id, 'comments', params ?? {}] as const,
  claims: (params?: LiveClaimListParams) => ['live', 'claims', params ?? {}] as const,
  stats: (id: ID) => ['live', 'session', id, 'stats'] as const,
  overview: (params?: LiveOverviewParams) => ['live', 'overview', params ?? {}] as const,
}

/** Re-exported for apps that only import this module. */
export type { Page }
