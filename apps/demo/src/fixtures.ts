/**
 * The demo's recorded API (kb/runbooks/demo.md): what a fixture file holds, how a request finds its recorded answer and
 * how a recorded answer is brought to life when it is served. Pure functions, shared by the browser mock layer
 * (src/runtime) and the recorder (scripts/record.ts), and unit tested (fixtures.test.ts).
 */

export const DEMO_APPS = ['console', 'ops', 'checkout'] as const
export type DemoApp = (typeof DEMO_APPS)[number]

/** One recorded answer. JSON bodies are stored parsed, anything else as text. */
export interface RecordedResponse {
  status: number
  /** Content-Type without parameters ("application/json", "application/problem+json", "text/plain"). */
  type: string
  body: unknown
}

/** The claims the demo's fake session carries (recorded from the real session, minus anything secret). */
export interface DemoClaims {
  sub: string
  tid?: string
  roles?: string[]
  pa?: boolean
  name?: string
}

export interface FixtureFile {
  version: 1
  app: DemoApp
  /** When the recording ran (ISO 8601): served timestamps move forward by the whole days since then. */
  recordedAt: string
  /** The demo session (console: the shop owner; ops: the operator). Absent for the public checkout. */
  session?: DemoClaims
  /** In the console and checkout: the path the app opens on (checkout: the demo payment link). */
  start?: string
  /** "METHOD /path?sorted=query" → the recorded answer (fixtureKey). */
  responses: Record<string, RecordedResponse>
}

/** The paths that are owletly-core's API: everything else (pages, assets, fonts) is never mocked. */
export const API_PREFIXES = ['/v1/', '/public/', '/ops/v1/', '/hooks/', '/mcp'] as const

export function isApiPath(pathname: string): boolean {
  return API_PREFIXES.some((p) => pathname === p.replace(/\/$/, '') || pathname.startsWith(p))
}

/** Cache busters and other parameters that never change the answer. */
const VOLATILE_PARAMS = new Set(['_', 't', 'ts', 'nocache', 'cb'])
/** Parameters that ask for a further page: a fallback answer for them is an empty last page, never page one again. */
const PAGING_PARAMS = new Set(['cursor', 'after', 'before_cursor', 'page_token'])

export const WRITE_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE'])

/** The query as sorted `k=v` pairs without the volatile parameters ('' when nothing is left). */
export function normaliseQuery(search: string): string {
  const sp = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const pairs: [string, string][] = []
  sp.forEach((v, k) => {
    if (!VOLATILE_PARAMS.has(k)) pairs.push([k, v])
  })
  if (pairs.length === 0) return ''
  pairs.sort(([ak, av], [bk, bv]) => (ak === bk ? (av < bv ? -1 : av > bv ? 1 : 0) : ak < bk ? -1 : 1))
  return `?${new URLSearchParams(pairs).toString()}`
}

/** The key a request is recorded and looked up under: "GET /v1/sales/orders?limit=50&status=open". */
export function fixtureKey(method: string, pathname: string, search = ''): string {
  return `${method.toUpperCase()} ${pathname}${normaliseQuery(search)}`
}

function splitKey(key: string): { method: string; path: string; query: URLSearchParams } {
  const space = key.indexOf(' ')
  const rest = key.slice(space + 1)
  const q = rest.indexOf('?')
  return {
    method: key.slice(0, space),
    path: q === -1 ? rest : rest.slice(0, q),
    query: new URLSearchParams(q === -1 ? '' : rest.slice(q + 1)),
  }
}

export type Match =
  /** The very request was recorded. */
  | { kind: 'exact'; key: string; response: RecordedResponse }
  /** The same path with other query parameters (a date range of today, a filter nobody clicked): the closest one. */
  | { kind: 'similar'; key: string; response: RecordedResponse }
  /** A further page that was never recorded: an empty last page. */
  | { kind: 'last-page'; response: RecordedResponse }

/**
 * The recorded answer for a request. An exact key wins; otherwise the recording of the same method and path whose
 * query shares the most parameters (then the most parameter names; ties go to the first recorded). A request for a
 * further page (cursor) that was never recorded gets an empty last page, so "load all pages" loops end.
 */
export function lookup(responses: Record<string, RecordedResponse>, method: string, pathname: string, search = ''): Match | null {
  const key = fixtureKey(method, pathname, search)
  const hit = responses[key]
  if (hit) return { kind: 'exact', key, response: hit }
  const want = new URLSearchParams(normaliseQuery(search))
  const m = method.toUpperCase()
  let best: { key: string; score: number } | null = null
  for (const k of Object.keys(responses)) {
    const s = splitKey(k)
    if (s.method !== m || s.path !== pathname) continue
    let score = 0
    want.forEach((v, name) => {
      // the same filter is best; a different value of it (other orders than asked for) is worse than no filter at all
      if (s.query.getAll(name).includes(v)) score += 10
      else if (s.query.has(name)) score -= 1
    })
    // fewer parameters the request did not ask for is better
    s.query.forEach((_v, name) => {
      if (!want.has(name)) score -= 2
    })
    if (!best || score > best.score) best = { key: k, score }
  }
  const pagingAsked = [...want.keys()].some((n) => PAGING_PARAMS.has(n) && want.get(n))
  if (pagingAsked && m === 'GET') {
    // a further page nobody recorded: never answer page one again (an infinite "next page" loop)
    return { kind: 'last-page', response: { status: 200, type: 'application/json', body: { data: [], next_cursor: null } } }
  }
  if (best) {
    const response = responses[best.key]
    if (response) return { kind: 'similar', key: best.key, response }
  }
  return null
}

/** Placeholders the scrubber leaves in recorded bodies and the mock layer fills in when serving them. */
export const PLACEHOLDER = {
  /** Any session token: the demo's own fake one. */
  token: '__DEMO_TOKEN__',
  /** The origin the demo is served from (links to the public pages: /o/…, /try/…, /play/…). */
  origin: '__DEMO_ORIGIN__',
} as const

const ISO_DATETIME = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2}(?:\.\d+)?)(Z|[+-]\d{2}:?\d{2})$/
const ISO_DATE = /^\d{4}-\d{2}-\d{2}$/
const DAY_MS = 86_400_000

/** Whole days between the recording and now (never negative). */
export function daysSince(recordedAt: string, now: number = Date.now()): number {
  const t = Date.parse(recordedAt)
  if (Number.isNaN(t)) return 0
  return Math.max(0, Math.floor((now - t) / DAY_MS))
}

/** An ISO 8601 date or date-time string moved forward by whole days, keeping its format; anything else unchanged. */
export function shiftDate(value: string, days: number): string {
  if (!days) return value
  if (ISO_DATE.test(value)) {
    const d = new Date(`${value}T00:00:00Z`)
    if (Number.isNaN(d.getTime())) return value
    return new Date(d.getTime() + days * DAY_MS).toISOString().slice(0, 10)
  }
  const m = ISO_DATETIME.exec(value)
  if (!m) return value
  const [, date, time, zone] = m
  // move the calendar date only: the time of day and the offset stay exactly as recorded
  const shifted = new Date(new Date(`${date}T00:00:00Z`).getTime() + days * DAY_MS).toISOString().slice(0, 10)
  return `${shifted}T${time}${zone}`
}

export interface LiveOptions {
  /** The demo's fake session token (PLACEHOLDER.token). */
  token?: string
  /** location.origin (PLACEHOLDER.origin). */
  origin: string
  /** daysSince(recordedAt). */
  days: number
}

/** A recorded body as served now: placeholders filled in and dates moved forward. Returns a new value. */
export function bringToLife(body: unknown, opts: LiveOptions): unknown {
  const fill = (s: string): string => {
    let out = s
    if (out.includes('__DEMO_')) {
      out = out.split(PLACEHOLDER.origin).join(opts.origin)
      if (opts.token) out = out.split(PLACEHOLDER.token).join(opts.token)
    }
    return shiftDate(out, opts.days)
  }
  const walk = (v: unknown): unknown => {
    if (typeof v === 'string') return fill(v)
    if (Array.isArray(v)) return v.map(walk)
    if (v && typeof v === 'object') {
      const out: Record<string, unknown> = {}
      for (const [k, x] of Object.entries(v)) out[k] = walk(x)
      return out
    }
    return v
  }
  return walk(body)
}

/** The problem owletly-core would never send: the request is outside the recording. */
export function notInDemoProblem(method: string, pathname: string): RecordedResponse {
  const write = WRITE_METHODS.has(method.toUpperCase())
  return {
    status: 404,
    type: 'application/problem+json',
    body: {
      type: 'urn:owletly:problem:not_in_demo',
      title: 'Not in the demo',
      status: 404,
      code: 'not_in_demo',
      detail: write
        ? 'This is the Owletly demo: nothing is saved here.'
        : 'This part of Owletly is not in the demo yet. The demo shows recorded sample data; the screens around it work.',
      instance: pathname,
    },
  }
}

/** The answer to a write the recording does not cover: accepted, and nothing saved. */
export function demoWriteAccepted(): RecordedResponse {
  return {
    status: 202,
    type: 'application/json',
    body: { demo: true, saved: false, status: 'accepted', detail: 'Demo: changes are not saved.' },
  }
}

/** How many answers a fixture holds, how many of them are writes and how many are errors (the recorder's summary). */
export function countByKind(responses: Record<string, RecordedResponse>): { total: number; writes: number; errors: number } {
  let writes = 0
  let errors = 0
  for (const [k, r] of Object.entries(responses)) {
    if (WRITE_METHODS.has(k.slice(0, k.indexOf(' ')))) writes++
    if (r.status >= 400) errors++
  }
  return { total: Object.keys(responses).length, writes, errors }
}
