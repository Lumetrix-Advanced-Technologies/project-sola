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
import { isCrossOrigin, type RequestOptions, type OwletlyClient } from '../client'
import type { ID, List, Page } from '../types'
import type { LiveClaim, LiveClaimStatus, LiveComment, LiveCommentAction, LiveEndResult, LiveFeatured, LiveFeaturedInput, LiveFeed, LiveManualClaimInput, LiveOverview, LiveParsed, LivePlatform, LiveProcessResult, LiveReplayResult, LiveSession, LiveSessionInput, LiveSessionPatch, LiveSessionStatus, LiveSimulateInput, LiveStats } from '../generated/live.generated'
export type * from '../generated/live.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
export type LiveReplyKind = '' | 'claimed' | 'claimed_no_link' | 'duplicate' | 'out_of_stock' | 'price' | 'needs_variant' | 'unknown_code'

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
 * aborted, or reconnect=false). Reconnects from the last event id so no change is lost: as the Last-Event-ID header
 * on the same origin, and as `?since=` (the server reads either, live/http.go) when the API is on another origin, so a
 * reconnect needs no request header beyond Authorization in its CORS preflight (hosting-topology WEB-1, EDGE-2: the
 * API allows Last-Event-ID too since 2026-12-28; the query keeps an older API or a strict proxy working).
 */
export async function streamLiveSession(c: OwletlyClient, sessionId: ID, o: LiveStreamOptions): Promise<void> {
  const doFetch = o.fetch ?? ((...a: Parameters<typeof fetch>) => globalThis.fetch(...a))
  let last = o.lastEventId
  let delay = 1000
  const cursorInQuery = isCrossOrigin(c.baseUrl)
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
      let url = `${c.baseUrl}/v1/live/sessions/${enc(sessionId)}/stream`
      if (last && cursorInQuery) url += `?since=${encodeURIComponent(last)}`
      else if (last) headers['Last-Event-ID'] = last
      arm()
      const res = await doFetch(url, { headers, signal: conn.signal })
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
