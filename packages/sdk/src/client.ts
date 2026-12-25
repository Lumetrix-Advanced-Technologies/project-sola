import { ProblemError, toProblem } from './problem'
import type { Page } from './types'

export type QueryValue = string | number | boolean | bigint | null | undefined | readonly (string | number | boolean)[]
export type Query = Record<string, QueryValue>

export interface RequestOptions {
  query?: Query
  /** JSON-serialisable body, or FormData/Blob/URLSearchParams sent as-is. */
  body?: unknown
  headers?: Record<string, string>
  signal?: AbortSignal
  /**
   * Idempotency-Key for creating POSTs (contract §10). `true` generates a UUID; pass a string to reuse a
   * key across retries of the same user intent (e.g. keep it in component state until success).
   */
  idempotencyKey?: string | boolean
  /** false: no Authorization header and 401s do not trigger onUnauthorized (login, signup, public pages). */
  auth?: boolean
  /** Override the client timeout for this call (ms; 0 disables). */
  timeoutMs?: number
  /**
   * fetch `credentials` for this call. Default 'same-origin': the API authenticates with bearer tokens, never cookies.
   * 'include' sends and stores cookies on a cross-origin API — used only by connect's Start (`startConnect`,
   * `reconnect`) for the consent-binding cookie (`bindingCredentials`); the API answers credentialed CORS to the
   * console's origins only (OWLETLY_CORS_CREDENTIAL_ORIGINS). Added 2026-12-05.
   */
  credentials?: RequestCredentials
  /**
   * 'blob': a successful response is returned as a Blob (a photo) instead of being read as JSON or text; an error is
   * still read as problem+json. Default 'json'. Added 2026-12-19 for the inbox photo proxy (BUG-1044).
   */
  responseType?: 'json' | 'blob'
}

export interface ClientOptions {
  /** '' (same origin, e.g. behind the Vite proxy) or "https://api.owletly.example". */
  baseUrl?: string
  /** Bearer token for each request (JWT or owletly_sk_ API key). */
  getToken?: () => string | null | undefined
  /** Called once per 401 response on authenticated requests (clear the session, go to login). */
  onUnauthorized?: (error: ProblemError) => void
  /** Generate Idempotency-Key for every POST without asking. Default false (opt in per request). */
  autoIdempotency?: boolean
  /** Default 30 000 ms. */
  timeoutMs?: number
  /**
   * Retries for transient failures (network error, 502, 504) on requests that are safe to repeat:
   * GET/HEAD/PUT/DELETE and POSTs carrying an Idempotency-Key. Default 1.
   */
  retries?: number
  /** Extra headers on every request (e.g. Accept-Language). */
  headers?: Record<string, string> | (() => Record<string, string>)
  fetch?: typeof fetch
}

export interface OwletlyClient {
  readonly baseUrl: string
  request<T = unknown>(method: string, path: string, opts?: RequestOptions): Promise<T>
  get<T = unknown>(path: string, opts?: Omit<RequestOptions, 'body'>): Promise<T>
  post<T = unknown>(path: string, body?: unknown, opts?: Omit<RequestOptions, 'body'>): Promise<T>
  put<T = unknown>(path: string, body?: unknown, opts?: Omit<RequestOptions, 'body'>): Promise<T>
  patch<T = unknown>(path: string, body?: unknown, opts?: Omit<RequestOptions, 'body'>): Promise<T>
  delete<T = unknown>(path: string, opts?: RequestOptions): Promise<T>
  /** One page of a cursor-paginated list ({data, next_cursor}). */
  page<T>(path: string, params?: PageParams, opts?: Omit<RequestOptions, 'body' | 'query'>): Promise<Page<T>>
  /** Every item of a cursor-paginated list, fetching pages lazily. Break early to stop fetching. */
  paginate<T>(path: string, params?: PageParams, opts?: Omit<RequestOptions, 'body' | 'query'>): AsyncGenerator<T, void, undefined>
}

export interface PageParams extends Query {
  limit?: number
  cursor?: string | null
}

const SAFE_TO_RETRY = new Set(['GET', 'HEAD', 'PUT', 'DELETE', 'OPTIONS'])
const RETRY_STATUS = new Set([502, 504])

/** RFC 4122 v4 UUID (crypto.randomUUID where available). */
export function newIdempotencyKey(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  const b = new Uint8Array(16)
  if (c && typeof c.getRandomValues === 'function') c.getRandomValues(b)
  else for (let i = 0; i < 16; i++) b[i] = Math.floor(Math.random() * 256)
  b[6] = (b[6]! & 0x0f) | 0x40
  b[8] = (b[8]! & 0x3f) | 0x80
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}

export function buildQuery(q: Query | undefined): string {
  if (!q) return ''
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(q)) {
    if (v === undefined || v === null) continue
    if (Array.isArray(v)) for (const x of v) sp.append(k, String(x))
    else sp.append(k, String(v))
  }
  const s = sp.toString()
  return s ? `?${s}` : ''
}

function isRawBody(b: unknown): b is BodyInit {
  return (
    (typeof FormData !== 'undefined' && b instanceof FormData) ||
    (typeof Blob !== 'undefined' && b instanceof Blob) ||
    (typeof URLSearchParams !== 'undefined' && b instanceof URLSearchParams) ||
    b instanceof ArrayBuffer ||
    typeof b === 'string'
  )
}

const jsonReplacer = (_k: string, v: unknown) => (typeof v === 'bigint' ? v.toString() : v)

async function readBody(res: Response, responseType: RequestOptions['responseType']): Promise<unknown> {
  if (res.status === 204 || res.status === 205 || res.status === 304) return undefined
  if (responseType === 'blob' && res.ok) return res.blob()
  const text = await res.text()
  if (!text) return undefined
  const ct = res.headers.get('content-type') ?? ''
  if (ct.includes('json')) {
    try {
      return JSON.parse(text) as unknown
    } catch {
      return text
    }
  }
  return text
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const t = setTimeout(resolve, ms)
    signal?.addEventListener(
      'abort',
      () => {
        clearTimeout(t)
        reject(signal.reason)
      },
      { once: true },
    )
  })
}

/** Combine the caller's signal with a timeout; returns the signal and whether a timeout fired. */
function withTimeout(signal: AbortSignal | undefined, ms: number): { signal: AbortSignal | undefined; timedOut: () => boolean; dispose: () => void } {
  if (!ms) return { signal, timedOut: () => false, dispose: () => {} }
  const ctl = new AbortController()
  let fired = false
  const t = setTimeout(() => {
    fired = true
    ctl.abort(new DOMException('timeout', 'TimeoutError'))
  }, ms)
  const onAbort = () => ctl.abort(signal?.reason)
  if (signal) {
    if (signal.aborted) ctl.abort(signal.reason)
    else signal.addEventListener('abort', onAbort, { once: true })
  }
  return {
    signal: ctl.signal,
    timedOut: () => fired,
    dispose: () => {
      clearTimeout(t)
      signal?.removeEventListener('abort', onAbort)
    },
  }
}

/**
 * Typed fetch wrapper for owletly-core.
 *
 *   const client = createClient({ baseUrl: '', getToken: auth.getToken, onUnauthorized: () => auth.clear() })
 *   const me = await client.get<Me>('/v1/identity/me')
 *   await client.post('/v1/sales/orders', input, { idempotencyKey: true })
 */
export function createClient(options: ClientOptions = {}): OwletlyClient {
  const baseUrl = (options.baseUrl ?? '').replace(/\/+$/, '')
  const doFetch = options.fetch ?? ((...args: Parameters<typeof fetch>) => globalThis.fetch(...args))
  const defaultTimeout = options.timeoutMs ?? 30_000
  const maxRetries = Math.max(0, options.retries ?? 1)

  async function request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
    const m = method.toUpperCase()
    const url = `${baseUrl}${path.startsWith('/') ? path : `/${path}`}${buildQuery(opts.query)}`
    const extra = typeof options.headers === 'function' ? options.headers() : (options.headers ?? {})
    const headers: Record<string, string> = { Accept: 'application/json, application/problem+json', ...extra, ...opts.headers }
    const useAuth = opts.auth !== false
    if (useAuth) {
      const token = options.getToken?.()
      if (token) headers.Authorization = `Bearer ${token}`
    }
    let body: BodyInit | undefined
    if (opts.body !== undefined) {
      if (isRawBody(opts.body)) body = opts.body
      else {
        body = JSON.stringify(opts.body, jsonReplacer)
        headers['Content-Type'] = 'application/json'
      }
    }
    let idemKey: string | undefined
    if (typeof opts.idempotencyKey === 'string') idemKey = opts.idempotencyKey
    else if (opts.idempotencyKey === true || (opts.idempotencyKey === undefined && m === 'POST' && options.autoIdempotency)) idemKey = newIdempotencyKey()
    if (idemKey) headers['Idempotency-Key'] = idemKey
    const retryable = SAFE_TO_RETRY.has(m) || Boolean(idemKey)
    let credentials: RequestCredentials = opts.credentials ?? 'same-origin'

    for (let attempt = 0; ; attempt++) {
      const timer = withTimeout(opts.signal, opts.timeoutMs ?? defaultTimeout)
      let res: Response
      try {
        res = await doFetch(url, { method: m, headers, body, signal: timer.signal, credentials })
      } catch (err) {
        timer.dispose()
        if (opts.signal?.aborted) throw ProblemError.network('aborted', `${m} ${path} was cancelled`, err)
        const timedOut = timer.timedOut()
        if (credentials === 'include' && !timedOut) {
          // A credentialed call to an API that does not answer credentialed CORS for this page's origin (the console's
          // origin missing from OWLETLY_CORS_CREDENTIAL_ORIGINS) fails like a network error — its preflight is refused, so
          // the request never reached the server. Repeat it once without cookies: connect's Start still works, and the
          // callback asks the owner to confirm instead (2026-12-05 review). Not counted as a retry.
          credentials = 'same-origin'
          attempt--
          continue
        }
        if (retryable && attempt < maxRetries && !timedOut) {
          await sleep(backoff(attempt), opts.signal)
          continue
        }
        throw timedOut
          ? ProblemError.network('timeout', `${m} ${path} took longer than ${Math.round((opts.timeoutMs ?? defaultTimeout) / 1000)}s`, err)
          : ProblemError.network('network_error', 'Could not reach the server. Check your connection and try again.', err)
      }
      let data: unknown
      try {
        data = await readBody(res, opts.responseType)
      } finally {
        timer.dispose()
      }
      if (res.ok) return data as T
      if (retryable && attempt < maxRetries && RETRY_STATUS.has(res.status)) {
        await sleep(backoff(attempt), opts.signal)
        continue
      }
      const err = new ProblemError(toProblem(res.status, res.statusText, data))
      if (res.status === 401 && useAuth) options.onUnauthorized?.(err)
      throw err
    }
  }

  const client: OwletlyClient = {
    baseUrl,
    request,
    get: (path, opts) => request('GET', path, opts),
    post: (path, body, opts) => request('POST', path, { ...opts, body }),
    put: (path, body, opts) => request('PUT', path, { ...opts, body }),
    patch: (path, body, opts) => request('PATCH', path, { ...opts, body }),
    delete: (path, opts) => request('DELETE', path, opts),
    page: <T>(path: string, params?: PageParams, opts?: Omit<RequestOptions, 'body' | 'query'>) =>
      request<Page<T>>('GET', path, { ...opts, query: params }).then(normalizePage<T>),
    paginate: <T>(path: string, params?: PageParams, opts?: Omit<RequestOptions, 'body' | 'query'>) => paginate<T>(client, path, params, opts),
  }
  return client
}

/**
 * True when `baseUrl` points at another origin than the page's (a console with VITE_OWLETLY_API_URL on another host or
 * port). '' or a relative base is same-origin; outside a browser (no `location`) nothing is cross-origin.
 */
export function isCrossOrigin(baseUrl: string, pageOrigin: string | undefined = globalThis.location?.origin): boolean {
  if (!baseUrl || !/^[a-z][a-z0-9+.-]*:\/\//i.test(baseUrl) || !pageOrigin || pageOrigin === 'null') return false
  try {
    return new URL(baseUrl).origin !== new URL(pageOrigin).origin
  } catch {
    return false
  }
}

/**
 * The fetch credentials for a call that must carry cookies to the API (connect's consent binding): 'include' when the
 * API is cross-origin (`isCrossOrigin`), else 'same-origin' (the cookie is set and sent anyway).
 */
export function bindingCredentials(client: Pick<OwletlyClient, 'baseUrl'>, pageOrigin?: string): RequestCredentials {
  return isCrossOrigin(client.baseUrl, pageOrigin ?? globalThis.location?.origin) ? 'include' : 'same-origin'
}

function backoff(attempt: number): number {
  return 250 * 2 ** attempt + Math.floor(Math.random() * 100)
}

/**
 * A page always has `data` and `next_cursor`; the envelope's other fields (shield's verification `total`, a list's
 * `enabled` flag) are kept, so a typed extension of Page<T> reads what the server sent.
 */
function normalizePage<T>(p: Page<T> | undefined): Page<T> {
  return { ...(p ?? {}), data: p?.data ?? [], next_cursor: p?.next_cursor ?? null }
}

/** Async iterator over every item of a {data, next_cursor} list. Stops on a repeated cursor (server bug guard). */
export async function* paginate<T>(
  client: Pick<OwletlyClient, 'page'>,
  path: string,
  params: PageParams = {},
  opts?: Omit<RequestOptions, 'body' | 'query'>,
): AsyncGenerator<T, void, undefined> {
  let cursor: string | null | undefined = params.cursor
  const seen = new Set<string>()
  for (;;) {
    const page: Page<T> = await client.page<T>(path, { ...params, cursor: cursor ?? undefined }, opts)
    for (const item of page.data) yield item
    const next = page.next_cursor
    if (!next || seen.has(next)) return
    seen.add(next)
    cursor = next
  }
}
