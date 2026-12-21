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
  /**
   * "METHOD /path?sorted=query" → the recorded answer (fixtureKey). A write recorded for one particular body also sits
   * under "METHOD /path?query #<bodyHash>" (writeKey); the first answer of a write stays under the plain key as well.
   */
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

/**
 * A value as stable JSON: object keys sorted (recursively), no whitespace, undefined object members dropped (in an
 * array, undefined is null, as in JSON.stringify). Two bodies that mean the same thing give the same text.
 */
export function canonicalJson(value: unknown): string {
  // written out member by member (never through a fresh object, where a "__proto__" member would vanish)
  const enc = (v: unknown): string | undefined => {
    if (v === undefined || typeof v === 'function' || typeof v === 'symbol') return undefined
    if (v === null || typeof v !== 'object') return JSON.stringify(v)
    const toJSON = (v as { toJSON?: unknown }).toJSON
    if (typeof toJSON === 'function') return enc(toJSON.call(v))
    if (Array.isArray(v)) return `[${v.map((x) => enc(x) ?? 'null').join(',')}]`
    const o = v as Record<string, unknown>
    const members: string[] = []
    for (const k of Object.keys(o).sort()) {
      const e = enc(o[k])
      if (e !== undefined) members.push(`${JSON.stringify(k)}:${e}`)
    }
    return `{${members.join(',')}}`
  }
  return enc(value) ?? ''
}

const FNV_OFFSET = 0xcbf29ce484222325n
const FNV_PRIME = 0x100000001b3n
const U64 = 0xffffffffffffffffn

/**
 * The hash a write's body is recorded under: FNV-1a 64-bit of the UTF-8 bytes of its canonical JSON (or of the text
 * itself when it is not JSON), as 16 lowercase hex characters. Not a secret, only a name for one body.
 */
export function bodyHash(text: string): string {
  let canonical = text
  if (text.trim()) {
    try {
      canonical = canonicalJson(JSON.parse(text))
    } catch {
      /* not JSON: the text itself */
    }
  }
  let h = FNV_OFFSET
  for (const b of new TextEncoder().encode(canonical)) h = ((h ^ BigInt(b)) * FNV_PRIME) & U64
  return h.toString(16).padStart(16, '0')
}

/** The key a write is recorded under for one particular body: "POST /v1/billing/quote #3f1c…" (fixtureKey + bodyHash). */
export function writeKey(method: string, pathname: string, search: string, bodyText: string): string {
  return `${fixtureKey(method, pathname, search)} #${bodyHash(bodyText)}`
}

function splitKey(key: string): { method: string; path: string; query: URLSearchParams } {
  const space = key.indexOf(' ')
  let rest = key.slice(space + 1)
  const hash = rest.indexOf(' #')
  if (hash !== -1) rest = rest.slice(0, hash)
  const q = rest.indexOf('?')
  return {
    method: key.slice(0, space),
    path: q === -1 ? rest : rest.slice(0, q),
    query: new URLSearchParams(q === -1 ? '' : rest.slice(q + 1)),
  }
}

/** The method and path a fixture key is about ("GET", "/v1/sales/orders"), and whether it names one body (writeKey). */
export function keyParts(key: string): { method: string; path: string; query: URLSearchParams; byBody: boolean } {
  return { ...splitKey(key), byBody: key.includes(' #') }
}

export type Match =
  /** The very write with this very body was recorded (writeKey). */
  | { kind: 'body'; key: string; response: RecordedResponse }
  /** The very request was recorded. */
  | { kind: 'exact'; key: string; response: RecordedResponse }
  /** The same path with other query parameters (a date range of today, a filter nobody clicked): the closest one. */
  | { kind: 'similar'; key: string; response: RecordedResponse }
  /** A further page that was never recorded: an empty last page. */
  | { kind: 'last-page'; response: RecordedResponse }

/**
 * The recorded answer for a request. A write with its body (`bodyText`) recorded under writeKey wins; then the exact
 * key; otherwise the recording of the same method and path whose query shares the most parameters (then the most
 * parameter names; ties go to the first recorded). A request for a further page (cursor) that was never recorded gets
 * an empty last page, so "load all pages" loops end; a recorded further page asked for under another query (ops'
 * access reason typed differently from the recording's) is that page, not the end.
 */
export function lookup(responses: Record<string, RecordedResponse>, method: string, pathname: string, search = '', bodyText?: string): Match | null {
  if (bodyText !== undefined && WRITE_METHODS.has(method.toUpperCase())) {
    const bk = writeKey(method, pathname, search, bodyText)
    const byBody = responses[bk]
    if (byBody) return { kind: 'body', key: bk, response: byBody }
  }
  const key = fixtureKey(method, pathname, search)
  const hit = responses[key]
  if (hit) return { kind: 'exact', key, response: hit }
  const want = new URLSearchParams(normaliseQuery(search))
  const m = method.toUpperCase()
  let best: { key: string; score: number } | null = null
  for (const k of Object.keys(responses)) {
    // a body's own answer is found by its key only (above); its plain key stands for the path
    if (k.includes(' #')) continue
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
    // the very page was recorded, under a query that differs elsewhere (the access reason an operator types): that page
    const bestQuery = best ? splitKey(best.key).query : null
    const recordedPage = bestQuery !== null && [...want.keys()].every((n) => !PAGING_PARAMS.has(n) || bestQuery.get(n) === want.get(n))
    // a further page nobody recorded: never answer page one again (an infinite "next page" loop)
    if (!recordedPage) return { kind: 'last-page', response: { status: 200, type: 'application/json', body: { data: [], next_cursor: null } } }
  }
  if (best) {
    const response = responses[best.key]
    if (response) return { kind: 'similar', key: best.key, response }
  }
  return null
}

type Obj = Record<string, unknown>

export function isObject(v: unknown): v is Obj {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** A list answer ({data: [...], next_cursor, …}): the shape every owletly-core list has. */
export function isListBody(v: unknown): v is Obj & { data: unknown[] } {
  return isObject(v) && Array.isArray(v.data)
}

/**
 * Query parameters that are never a filter on the items, even when the items have a field of that name: paging,
 * ordering, the list's size, and how an answer is presented (a reporting currency converts the numbers, it does not
 * pick the items in that currency).
 */
const NOT_FILTERS = new Set([
  'limit',
  'offset',
  'page',
  'per_page',
  'sort',
  'order',
  'order_by',
  'dir',
  'fields',
  'expand',
  'include',
  'currency',
  'tz',
  'timezone',
  'locale',
  'lang',
  'format',
  'granularity',
  'interval',
  'group_by',
  'view',
])
const TEXT_PARAMS = new Set(['q', 'search'])
/** Filter values that mean "no filter" in the apps' URLs. */
const ANY_VALUE = new Set(['', 'all', 'any', '*'])

/** One simple filter of a list request: a field of the items and the values it may have. */
export interface ListFilter {
  name: string
  /** Lower case; any of them. A value ending in "." (an event family such as `billing.invoice.`) is a prefix. */
  values: string[]
  /** Every value is a prefix (the recording shows owletly-core matches this parameter that way: `filterRules`). */
  prefix: boolean
}

/** The simple filters of a list request that the demo can apply itself (narrowList). */
export interface ListQuery {
  /** Fields of the items and the values they may have (repeated or comma-separated values mean any of them). */
  fields: ListFilter[]
  /** q / search: a case-insensitive piece of any text field. */
  text: string
  /** limit: at most this many items (null: no limit asked). */
  limit: number | null
}

/**
 * How owletly-core applies one list parameter, as the recording shows it: 'exact' (the answer holds only items with
 * that value), 'prefix' (their values start with it: ops' audit `action=ops.tenant` lists `ops.tenant_data.viewed`) or
 * 'own' (a rule of its own: "open" incidents include the ones being monitored). The demo never applies an 'own' one.
 */
export type FilterRule = 'exact' | 'prefix' | 'own'

/** path → parameter → how owletly-core applies it (filterRules). */
export type FilterRules = Map<string, Map<string, FilterRule>>

export interface NarrowOptions {
  /** How owletly-core applies this path's parameters (filterRules(responses).get(path)); 'exact' when unknown. */
  rules?: ReadonlyMap<string, FilterRule>
  /**
   * The query of the recording that answers (a 'similar' match's key). A parameter it carried with the same values was
   * applied by owletly-core already, by its own rules, and is never applied again.
   */
  recorded?: URLSearchParams
}

const isPrimitive = (v: unknown): v is string | number | boolean => typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean'

/** A parameter's values as the demo compares them: split at commas, trimmed, lower case, "no filter" values left out. */
function filterValues(raw: string[]): string[] {
  return raw
    .flatMap((v) => v.split(','))
    .map((v) => v.trim().toLowerCase())
    .filter((v) => !ANY_VALUE.has(v))
}

const sameValues = (a: string[], b: string[]) => a.length === b.length && [...a].sort().join('\n') === [...b].sort().join('\n')

/**
 * The filters a request asks of a list: a parameter whose name is a field of the items (status, type, channel, …;
 * the field holds a plain value or a list of them) is a filter on that field (ignoring case; a comma list or a repeated
 * parameter means any of the values; `opts.rules` says whether owletly-core matches it whole, by prefix or by a rule of
 * its own, which the demo leaves alone), `q` / `search` a text search, `limit` the size. Parameters the items do not
 * have (a date range, include_archived, …), the ones in NOT_FILTERS and the ones the answering recording already
 * carried (`opts.recorded`) are left alone.
 */
export function listQuery(search: string, items: unknown[], opts: NarrowOptions = {}): ListQuery {
  const sp = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const fieldNames = new Set<string>()
  for (const it of items.slice(0, 200)) {
    if (!isObject(it)) continue
    for (const [k, v] of Object.entries(it)) if (isPrimitive(v) || (Array.isArray(v) && v.every(isPrimitive))) fieldNames.add(k)
  }
  const rec = opts.recorded
  const fields: ListFilter[] = []
  let text = ''
  let limit: number | null = null
  for (const name of new Set(sp.keys())) {
    if (VOLATILE_PARAMS.has(name) || PAGING_PARAMS.has(name)) continue
    const raw = sp.getAll(name)
    if (name === 'limit') {
      const n = Number(raw[raw.length - 1])
      if (Number.isInteger(n) && n > 0) limit = n
      continue
    }
    if (TEXT_PARAMS.has(name)) {
      const t = (raw[raw.length - 1] ?? '').trim().toLowerCase()
      if (t && (rec?.get(name) ?? '').trim().toLowerCase() !== t) text = t
      continue
    }
    if (NOT_FILTERS.has(name) || !fieldNames.has(name)) continue
    const values = filterValues(raw)
    if (!values.length) continue
    // already applied by owletly-core to the recording that answers, with its own rules (prefixes, "open")
    if (rec && sameValues(values, filterValues(rec.getAll(name)))) continue
    const rule = opts.rules?.get(name) ?? 'exact'
    if (rule === 'own') continue
    fields.push({ name, values, prefix: rule === 'prefix' })
  }
  return { fields, text, limit }
}

function textOf(v: unknown, depth = 0): string[] {
  if (typeof v === 'string') return [v]
  if (depth > 2) return []
  if (Array.isArray(v)) return v.flatMap((x) => textOf(x, depth + 1))
  if (isObject(v)) return Object.values(v).flatMap((x) => textOf(x, depth + 1))
  return []
}

/** Whether one item of a list passes a request's filters (listQuery); `limit` is not about one item. */
export function matchesQuery(item: unknown, q: ListQuery): boolean {
  if (!isObject(item)) return true
  for (const f of q.fields) {
    const v = item[f.name]
    const have = (Array.isArray(v) ? v : v === null || v === undefined ? [] : [v]).map((x) => String(x).toLowerCase())
    const hit = (want: string) => (f.prefix || want.endsWith('.') ? have.some((h) => h.startsWith(want)) : have.includes(want))
    if (!f.values.some(hit)) return false
  }
  if (q.text && !textOf(item).some((s) => s.toLowerCase().includes(q.text))) return false
  return true
}

/**
 * How owletly-core applies each list parameter, learnt from the recording (path → parameter → rule): a parameter is
 * 'exact' while every recorded answer to it holds only items with its value, 'prefix' when their values only start
 * with it, and 'own' otherwise. The weakest a path's recordings show wins; a parameter never recorded is 'exact'.
 */
export function filterRules(responses: Record<string, RecordedResponse>): FilterRules {
  const rank: Record<FilterRule, number> = { exact: 0, prefix: 1, own: 2 }
  const out: FilterRules = new Map()
  for (const [key, r] of Object.entries(responses)) {
    if (r.status >= 300 || !isListBody(r.body) || !r.body.data.length) continue
    const { method, path, query, byBody } = keyParts(key)
    if (method !== 'GET' || byBody) continue
    const items = r.body.data
    for (const f of listQuery(`?${query.toString()}`, items).fields) {
      const holds = (prefix: boolean) => items.every((it) => matchesQuery(it, { fields: [{ ...f, prefix }], text: '', limit: null }))
      const rule: FilterRule = holds(false) ? 'exact' : holds(true) ? 'prefix' : 'own'
      const rules = out.get(path) ?? new Map<string, FilterRule>()
      const had = rules.get(f.name)
      if (!had || rank[rule] > rank[had]) rules.set(f.name, rule)
      out.set(path, rules)
    }
  }
  return out
}

/**
 * A list answer narrowed to what the request asked for: the recording of another query (a 'similar' match) holds more
 * than the request wants, so the request's simple filters (listQuery) are applied to its items and `limit` cuts it.
 * A `total` follows the filter. Anything that is not a list answer comes back as it is.
 */
export function narrowList(body: unknown, search: string, opts: NarrowOptions = {}): unknown {
  if (!isListBody(body)) return body
  const q = listQuery(search, body.data, opts)
  if (!q.fields.length && !q.text && q.limit === null) return body
  const kept = q.fields.length || q.text ? body.data.filter((it) => matchesQuery(it, q)) : body.data
  const out: Obj = { ...body, data: q.limit !== null ? kept.slice(0, q.limit) : kept }
  if (typeof body.total === 'number' && kept.length !== body.data.length) out.total = kept.length
  return out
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
        ? 'This is the Owletly demo: nothing is sent from here.'
        : 'This part of Owletly is not in the demo yet. The demo shows recorded sample data; the screens around it work.',
      instance: pathname,
    },
  }
}

/** What the demo says about a write it accepts without keeping anything (the toast and the 202 answer's detail). */
export const DEMO_DONE_TEXT = 'Demo: done in this tab only — nothing is sent.'

/** The answer to a write neither the recording nor the tab's own changes cover: accepted, nothing kept, nothing sent. */
export function demoWriteAccepted(): RecordedResponse {
  return {
    status: 202,
    type: 'application/json',
    body: { demo: true, saved: false, status: 'accepted', detail: DEMO_DONE_TEXT },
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
