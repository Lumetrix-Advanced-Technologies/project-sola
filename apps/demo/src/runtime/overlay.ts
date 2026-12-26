/**
 * The tab's own changes (kb/runbooks/demo.md §2.1): what someone creates, edits, archives or deletes in the demo stays
 * in their browser tab (sessionStorage; in memory when the browser refuses it) and is laid over the recording wherever
 * it is served, until they press "Reset demo" on the banner or close the tab. Nothing leaves the page.
 *
 *  - a POST to a collection whose list is recorded (GET of the same path) makes a record: a recorded item of that list
 *    is the template, the fields a new record would not have yet are emptied (see `blank`), the request body is laid
 *    over it (its references filled in: `withReferences`), and it gets a demo id in the template's format and the time
 *    now; it answers 201 in the shape the API uses for one record of that collection, then leads that collection's
 *    lists (when it passes their filters) and answers its item GET (when that GET was recorded for the collection);
 *  - a PATCH or PUT of an item (or of a recorded resource such as a settings object) merges the body into it;
 *  - a DELETE of an item that can be archived (it has `archived_at`) archives it, and …/restore brings it back; any
 *    other DELETE hides the item from the lists and makes its item GET a 404.
 *
 * Shapes are learnt from the recording (`shapeOf`: a recorded write of the collection first, then its item GET; the
 * bare record when neither was recorded). Whenever something does not fit (the body is not a JSON object, it shares
 * too few fields with the record, it carries lines the record does not hold or whose money owletly-core works out, a
 * list is not a list), the change is not kept and the caller falls back to the recorded answer or the plain 202.
 * Money, messages, provider calls and sign-in are never kept (`neverKept`), and neither is a secret in a body.
 */
import { DEMO_APPS, filterRules, isListBody, isObject, keyParts, listQuery, matchesQuery, type FilterRules, type RecordedResponse } from '../fixtures'
import {
  ARCHIVE_ACTION,
  type Answer,
  type BuildContext,
  MAX_DEPTH,
  type Obj,
  type Resolve,
  SAMPLES,
  applyPatch,
  build,
  fits,
  fresh,
  itemPath,
  linesFit,
  newId,
  newest,
  notFound,
  parse,
  restamp,
  withArchived,
  withReferences,
  withoutSecrets,
} from './records'

/** sessionStorage, or anything with the same three calls (tests, the in-memory fallback). */
export interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

/** Where a tab keeps its changes: one key per app, all under this prefix (Reset demo clears every one). */
export const STORE_PREFIX = 'owl-demo-changes:'

/**
 * Paths whose writes are never kept, only accepted: money (payments, refunds, billing, the checkout, invoices, bank
 * statements, stock moves), messages to people (messages, replies, broadcasts, notify, invitations), calls to
 * providers or long jobs (connections, ad and channel accounts, webhooks, sync, imports, shipments, live selling),
 * reports to the other shops (shield's blacklist) and sign-in, keys and passwords (identity). Keeping them would show a
 * payment, a sent message, a courier booking, a connected account or a key that never existed. A path is never kept
 * when one of its segments is in NEVER_KEPT_SEGMENTS or has a word (split at "-" and "_") in NEVER_KEPT_WORDS, so
 * `bank-statement-lines` and `token-packs` are caught as well as `payments`.
 */
const NEVER_KEPT_WORDS = new Set(
  [
    'pay payment payments refund refunds payout payouts charge charges transfer transfers withdrawal withdrawals wallet',
    'wallets topup topups billing checkout settlement settlements dunning invoice invoices bank statement statements moves',
    'message messages broadcast broadcasts notify notification notifications invite invites invitation invitations sms',
    'email emails outbox connect connection connections integration integrations webhook webhooks oauth sync syncs',
    'import imports export exports job jobs shipment shipments courier couriers booking bookings live blacklist',
    'identity auth mfa password',
  ]
    .join(' ')
    .split(' '),
)
/** Whole segments only: `quick-replies` (saved answers) is kept, a `…/reply` is not. */
const NEVER_KEPT_SEGMENTS = new Set(['send', 'reply', 'replies', 'run', 'runs', 'api-keys', 'ad-accounts', 'channel-accounts', 'top-up', 'top-ups'])
const NEVER_KEPT_PREFIX = ['/public/', '/hooks/', '/mcp']

export function neverKept(pathname: string): boolean {
  if (NEVER_KEPT_PREFIX.some((p) => pathname.startsWith(p))) return true
  return pathname.split('/').some((raw) => {
    let seg = raw
    try {
      seg = decodeURIComponent(raw)
    } catch {
      /* a malformed escape: the segment as it is */
    }
    seg = seg.toLowerCase()
    return NEVER_KEPT_SEGMENTS.has(seg) || seg.split(/[-_]/).some((w) => NEVER_KEPT_WORDS.has(w))
  })
}

interface CollectionChanges {
  /** Records made in this tab, newest first, whole (the item GET's fields and the list's). */
  created: Obj[]
  /** id → the fields edited in this tab (an archive sets `archived_at`), laid over the recorded record wherever it is served. */
  patched: Record<string, Obj>
  /** ids deleted in this tab. */
  deleted: string[]
}

interface Changes {
  v: 1
  /** The recording they were made on (FixtureFile.recordedAt): a new recording deployed starts the tab clean. */
  rec?: string | null
  /** collection path ("/v1/crm/contacts") → its changes. */
  collections: Record<string, CollectionChanges>
  /** resource path ("/v1/closer/settings") → the fields edited, and the member of the answer that holds them. */
  resources: Record<string, { at: string | null; patch: Obj }>
  /** Idempotency-Key → the id it created (a retried create makes nothing twice). */
  idem: Record<string, string>
}

const empty = (rec: string | null): Changes => ({ v: 1, rec, collections: {}, resources: {}, idem: {} })

/** Whether stored changes change anything (garbled members count: the banner says so, and Reset clears them). */
function holdsChanges(c: Changes): boolean {
  return Object.keys(c.resources).length > 0 || Object.values(c.collections).some((x) => x.created?.length || x.deleted?.length || Object.keys(x.patched ?? {}).length)
}

function readChanges(raw: string | null): Changes | null {
  if (!raw) return null
  try {
    const v: unknown = JSON.parse(raw)
    if (isObject(v) && v.v === 1 && isObject(v.collections) && isObject(v.resources) && isObject(v.idem)) return v as unknown as Changes
  } catch {
    /* not ours, or cut short */
  }
  return null
}

/** The member of an answer that holds the record ({data: {...}}), or null for the bare record. */
interface Shape {
  key: string | null
  rest: Obj
}

/** How an answer holds one record: bare (it has the id) or under one member ({data: {id, …}}); null when neither. */
export function shapeOf(body: unknown, id?: string): Shape | null {
  if (!isObject(body)) return null
  const fits = (o: Obj) => 'id' in o && (id === undefined || String(o.id) === id)
  if (fits(body)) return { key: null, rest: {} }
  const holders = Object.entries(body).filter(([, v]) => isObject(v) && fits(v))
  if (holders.length !== 1) return null
  const [key] = holders[0]!
  const rest = { ...body }
  delete rest[key]
  return { key, rest }
}

function unwrap(body: unknown, shape: Shape): Obj | null {
  if (!isObject(body)) return null
  const rec = shape.key === null ? body : body[shape.key]
  return isObject(rec) ? rec : null
}

function wrap(record: Obj, shape: Shape | null): Obj {
  return !shape || shape.key === null ? record : { ...shape.rest, [shape.key]: record }
}

interface OverlayOptions {
  app: string
  /** The recording (FixtureFile.responses). */
  responses: Record<string, RecordedResponse>
  /** When it was made (FixtureFile.recordedAt): changes stored on another recording are dropped. */
  recordedAt?: string
  /** How owletly-core applies the lists' filters (filterRules of the recording; worked out here when not given). */
  rules?: FilterRules
  /** A recorded body as served now (bringToLife with this tab's options). */
  live: (body: unknown) => unknown
  /** sessionStorage (null: in memory only). */
  store: StorageLike | null
  /** The time now as an ISO string (tests pin it). */
  now?: () => string
}

type Known = { collection: string; id: string; record: Obj; mine: boolean }

export class Overlay {
  private readonly opts: OverlayOptions
  private readonly key: string
  private readonly rules: FilterRules
  private state: Changes
  /** GET path → its recorded keys (any query), the fewest parameters first. */
  private readonly gets = new Map<string, string[]>()
  /** write method + path → its recorded keys (plain and per body). */
  private readonly writes = new Map<string, string[]>()
  private readonly memo = new Map<string, unknown>()

  constructor(opts: OverlayOptions) {
    this.opts = opts
    this.key = `${STORE_PREFIX}${opts.app}`
    this.rules = opts.rules ?? filterRules(opts.responses)
    this.state = this.load()
    for (const k of Object.keys(opts.responses)) {
      const { method, path, byBody } = keyParts(k)
      if (method === 'GET' && !byBody) {
        const list = this.gets.get(path) ?? []
        list.push(k)
        this.gets.set(path, list)
      } else if (method !== 'GET') {
        const list = this.writes.get(`${method} ${path}`) ?? []
        list.push(k)
        this.writes.set(`${method} ${path}`, list)
      }
    }
    const params = (k: string) => [...keyParts(k).query.keys()].length
    for (const list of this.gets.values()) list.sort((a, b) => params(a) - params(b))
  }

  // ---- the tab's store ----------------------------------------------------------------------------------------

  private load(): Changes {
    const rec = this.opts.recordedAt ?? null
    try {
      const stored = readChanges(this.opts.store?.getItem(this.key) ?? null)
      if (stored && (stored.rec ?? null) === rec) return stored
      // made on another recording (a new one was deployed since): its ids and shapes are gone, start clean
      if (stored) this.opts.store?.removeItem(this.key)
    } catch {
      /* unreadable or blocked: start clean */
    }
    return empty(rec)
  }

  private save(): void {
    try {
      this.opts.store?.setItem(this.key, JSON.stringify(this.state))
    } catch {
      /* full or blocked: the changes live in memory for this page */
    }
  }

  /** Whether this tab changed anything in this app. */
  get changed(): boolean {
    try {
      return holdsChanges(this.state)
    } catch {
      return false
    }
  }

  /** Whether this tab holds changes in any app of the demo (what the banner's "Reset demo" would forget). */
  static storedChanges(store: StorageLike | null): boolean {
    return DEMO_APPS.some((app) => {
      try {
        const c = readChanges(store?.getItem(`${STORE_PREFIX}${app}`) ?? null)
        return c !== null && holdsChanges(c)
      } catch {
        return false
      }
    })
  }

  /** Forgets this tab's changes in every app of the demo (the banner's "Reset demo"). */
  static clearAll(store: StorageLike | null): void {
    for (const app of DEMO_APPS) {
      try {
        store?.removeItem(`${STORE_PREFIX}${app}`)
      } catch {
        /* blocked: nothing was stored either */
      }
    }
  }

  reset(): void {
    this.state = empty(this.opts.recordedAt ?? null)
    Overlay.clearAll(this.opts.store)
  }

  private now(): string {
    return this.opts.now?.() ?? new Date().toISOString()
  }

  private changes(collection: string): CollectionChanges {
    const c = (this.state.collections[collection] ??= { created: [], patched: {}, deleted: [] })
    c.created ??= []
    c.patched ??= {}
    c.deleted ??= []
    return c
  }

  // ---- what the recording says about a path ---------------------------------------------------------------------

  private cached<T>(key: string, make: () => T): T {
    if (!this.memo.has(key)) this.memo.set(key, make())
    return this.memo.get(key) as T
  }

  /** The recorded lists of a path (served now), unfiltered first. Empty when the path is not a collection. */
  private lists(path: string): (Obj & { data: unknown[] })[] {
    return this.cached(`lists ${path}`, () =>
      (this.gets.get(path) ?? []).map((k) => this.opts.responses[k]).flatMap((r) => (r && r.status < 300 && isListBody(r.body) ? [this.opts.live(r.body) as Obj & { data: unknown[] }] : [])),
    )
  }

  /** The recorded items of a collection's lists (served now), one per id. */
  private listItems(path: string): Obj[] {
    return this.cached(`items ${path}`, () => {
      const seen = new Set<string>()
      const out: Obj[] = []
      for (const l of this.lists(path)) {
        for (const it of l.data) {
          if (!isObject(it) || !('id' in it) || seen.has(String(it.id))) continue
          seen.add(String(it.id))
          out.push(it)
          if (out.length >= SAMPLES) return out
        }
      }
      return out
    })
  }

  /** The recorded item GETs of a collection (GET <path>/<id> answering that record): their shape and records. */
  private itemGets(path: string): { shape: Shape | null; records: Obj[] } {
    return this.cached(`item-gets ${path}`, () => {
      let shape: Shape | null = null
      const records: Obj[] = []
      for (const [p, keys] of this.gets) {
        const ip = itemPath(p)
        if (!ip || ip.parent !== path) continue
        const r = this.opts.responses[keys[0] ?? '']
        if (!r || r.status >= 300) continue
        const s = shapeOf(r.body, ip.id)
        if (!s) continue
        shape ??= s
        const rec = unwrap(this.opts.live(r.body), s)
        if (rec) records.push(rec)
        if (records.length >= 40) break
      }
      return { shape, records }
    })
  }

  /** How the API answers one record of a collection for a write: learnt from a recorded write, else from the item GET. */
  private writeShape(method: string, path: string, item: boolean): { shape: Shape | null; status: number | null } {
    return this.cached(`shape ${method} ${path} ${item}`, () => {
      for (const [mp, keys] of this.writes) {
        const space = mp.indexOf(' ')
        if (mp.slice(0, space) !== method) continue
        const p = mp.slice(space + 1)
        if (item ? itemPath(p)?.parent !== path : p !== path) continue
        const r = this.opts.responses[keys[0] ?? '']
        if (!r || r.status >= 300) continue
        if (r.status === 204) return { shape: null, status: 204 }
        const s = shapeOf(r.body, item ? itemPath(p)?.id : undefined)
        if (s) return { shape: s, status: null }
      }
      return { shape: this.itemGets(path).shape, status: null }
    })
  }

  private findCreated(id: string, prefer?: string): { collection: string; index: number; record: Obj } | null {
    const order = prefer && this.state.collections[prefer] ? [prefer, ...Object.keys(this.state.collections)] : Object.keys(this.state.collections)
    for (const collection of order) {
      const index = (this.state.collections[collection]?.created ?? []).findIndex((r) => String(r.id) === id)
      if (index !== -1) return { collection, index, record: this.state.collections[collection]!.created[index]! }
    }
    return null
  }

  private createdIds(): Set<string> {
    const ids = new Set<string>()
    for (const c of Object.values(this.state.collections)) for (const r of c.created ?? []) ids.add(String(r.id))
    return ids
  }

  /** id → the fullest recorded object with that id (any answer, any depth); built the first time a reference is looked up. */
  private index: Map<string, Obj> | null = null

  /** A record by its id: one made in this tab, or the recording's (served now). What references to it show. */
  private readonly resolve: Resolve = (id) => {
    const mine = this.findCreated(id)
    if (mine) return mine.record
    if (!this.index) {
      const index = new Map<string, Obj>()
      const walk = (v: unknown, depth: number): void => {
        if (depth > MAX_DEPTH) return
        if (Array.isArray(v)) {
          for (const x of v) walk(x, depth + 1)
          return
        }
        if (!isObject(v)) return
        if (typeof v.id === 'string' || typeof v.id === 'number') {
          const had = index.get(String(v.id))
          if (!had || Object.keys(v).length > Object.keys(had).length) index.set(String(v.id), v)
        }
        for (const x of Object.values(v)) if (typeof x === 'object' && x !== null) walk(x, depth + 1)
      }
      for (const [k, r] of Object.entries(this.opts.responses)) if (k.startsWith('GET ') && r.status < 300) walk(r.body, 0)
      this.index = index
    }
    const hit = this.index.get(id)
    return hit ? (this.opts.live(hit) as Obj) : null
  }

  // ---- writes ---------------------------------------------------------------------------------------------------

  /**
   * Keeps a write in this tab when it can, and answers it; null when it cannot (the caller falls back to the recorded
   * answer or the 202). `recorded` is the recording's own answer for this very body (writeKey): the change is kept and
   * that answer served.
   */
  write(method: string, pathname: string, bodyText: string | undefined, opts: { idempotencyKey?: string | null; recorded?: RecordedResponse } = {}): Answer | null {
    // a recorded error for this very body is served as it is, and nothing is kept
    if (neverKept(pathname) || (opts.recorded && opts.recorded.status >= 300)) return null
    const parsed = parse(bodyText)
    if (!parsed) return null
    // a provider's access token or a password in a body is never kept, not even in this tab's storage
    const input = withoutSecrets(parsed) as Obj
    const m = method.toUpperCase()
    try {
      let out: Answer | null = null
      const action = m === 'POST' ? ARCHIVE_ACTION.exec(pathname) : null
      if (action) out = this.archive('POST', action[1]!, action[2] === 'archive', opts.recorded)
      else if (m === 'POST') out = this.create(pathname, input, opts.idempotencyKey ?? null, opts.recorded)
      else if (m === 'PATCH' || m === 'PUT') out = this.update(m, pathname, input, opts.recorded)
      else if (m === 'DELETE') out = this.remove(pathname, opts.recorded)
      if (out) this.save()
      return out
    } catch {
      return null
    }
  }

  private create(path: string, input: Obj, idem: string | null, recorded?: RecordedResponse): Answer | null {
    if (!this.lists(path).length) return null
    const { shape, status } = this.writeShape('POST', path, false)
    if (idem && this.state.idem[idem]) {
      const again = this.findCreated(this.state.idem[idem]!, path)
      if (again) return { status: 201, type: 'application/json', body: wrap(again.record, shape), kept: true }
    }
    let record: Obj | null = null
    if (recorded) {
      // the recording's own answer for this body: that record, unless the recorded lists already hold it
      const rec = unwrap(recorded.body, shapeOf(recorded.body) ?? { key: null, rest: {} })
      if (!rec || !('id' in rec) || this.listItems(path).some((i) => String(i.id) === String(rec.id))) return null
      record = rec
    } else {
      const recordedItems = this.listItems(path)
      const samples = [...(this.state.collections[path]?.created ?? []), ...recordedItems]
      // a recorded record is the template, the newest one (the likeliest still in its first state: a draft, a lead);
      // records made here were built from one, and are the template only when the recorded lists hold none with an id
      const template = newest(recordedItems.filter((s) => 'id' in s)) ?? samples.find((s) => 'id' in s)
      // the fields only the item GET has (a detail page reads them): from a recorded item GET, emptied the same way
      const detail = this.itemGets(path).records
      const dt = detail[0]
      if (!template || !fits({ ...dt, ...template }, input)) return null
      // lines the records do not hold (a stock operation's, a statement's) or whose money owletly-core works out
      if (!linesFit([...detail, ...recordedItems], input)) return null
      const now = this.now()
      const id = newId(template.id, samples.map((s) => s.id))
      const ctx: BuildContext = { depth: 0, resolve: this.resolve, activity: false }
      // the list's fields over the item GET's; then the body's fields neither has
      const built = { ...(dt ? build(dt, detail, input, ctx, false) : {}), ...build(template, samples, input, ctx, false) }
      for (const [k, g] of Object.entries(withReferences(template, input, this.resolve))) if (!(k in built) && g !== undefined) built[k] = g
      record = restamp(built, [template.id, dt?.id], id, template.created_at ?? dt?.created_at, now, input)
    }
    const changes = this.changes(path)
    changes.created = [record, ...changes.created.filter((r) => String(r.id) !== String(record.id))]
    changes.deleted = changes.deleted.filter((d) => d !== String(record.id))
    if (idem) this.state.idem[idem] = String(record.id)
    if (recorded) return { ...recorded, kept: true }
    if (status === 204) return { status: 204, type: 'application/json', body: null, kept: true }
    return { status: 201, type: 'application/json', body: wrap(record, shape), kept: true }
  }

  /** The record an item path stands for, from this tab's records, the recorded item GET or a recorded list. */
  private known(pathname: string): Known | null {
    const ip = itemPath(pathname)
    if (!ip) return null
    const mine = this.findCreated(ip.id, ip.parent)
    if (mine) return { collection: mine.collection, id: ip.id, record: mine.record, mine: true }
    if (!this.lists(ip.parent).length) return null
    const r = this.opts.responses[this.gets.get(pathname)?.[0] ?? '']
    const fromGet = r && r.status < 300 ? unwrap(this.opts.live(r.body), shapeOf(r.body, ip.id) ?? { key: null, rest: {} }) : null
    const record = fromGet && String(fromGet.id) === ip.id ? fromGet : this.listItems(ip.parent).find((i) => String(i.id) === ip.id)
    return record ? { collection: ip.parent, id: ip.id, record, mine: false } : null
  }

  /** Merges fields into a known item (a record made here, or a recorded one through its patch): the record as it is now. */
  private merge(item: Known, input: Obj): Obj {
    const changes = this.changes(item.collection)
    const stamp: Obj = {}
    if (typeof item.record.updated_at === 'string') stamp.updated_at = this.now()
    if (item.mine) {
      const merged = { ...applyPatch(item.record, input), ...stamp }
      if (typeof item.record.version === 'number') merged.version = item.record.version + 1
      const i = changes.created.findIndex((r) => String(r.id) === item.id)
      if (i !== -1) changes.created[i] = merged
      return merged
    }
    const prior = changes.patched[item.id] ?? {}
    const before = applyPatch(item.record, prior)
    if (typeof before.version === 'number') stamp.version = before.version + 1
    changes.patched[item.id] = { ...applyPatch(prior, input), ...stamp }
    return applyPatch(item.record, changes.patched[item.id]!)
  }

  /** The answer to a write that kept an item: the recorded answer for this body, 204, or the record in the collection's shape. */
  private itemAnswer(method: string, item: Known, record: Obj, recorded?: RecordedResponse): Answer {
    if (recorded) return { ...recorded, kept: true }
    const { shape, status } = this.writeShape(method, item.collection, true)
    if (status === 204) return { status: 204, type: 'application/json', body: null, kept: true }
    return { status: 200, type: 'application/json', body: wrap(record, shape ?? this.itemGets(item.collection).shape), kept: true }
  }

  private update(method: string, pathname: string, body: Obj, recorded?: RecordedResponse): Answer | null {
    const item = this.known(pathname)
    if (!item) return this.updateResource(pathname, body, recorded)
    if (!fits(item.record, body) || !linesFit([item.record], body)) return null
    // a deal moved to another stage shows that stage's name, a line given another product that product's
    const merged = this.merge(item, withReferences(item.record, body, this.resolve))
    return this.itemAnswer(method, item, merged, recorded)
  }

  /** A PUT or PATCH of a recorded resource that is not a list item (settings, a profile): merged into its GET. */
  private updateResource(pathname: string, input: Obj, recorded?: RecordedResponse): Answer | null {
    const r = this.opts.responses[this.gets.get(pathname)?.[0] ?? '']
    if (!r || r.status >= 300 || !isObject(r.body) || isListBody(r.body)) return null
    const body = this.opts.live(r.body) as Obj
    let at: string | null = null
    if (!fits(body, input)) {
      const holders = Object.entries(body).filter(([, v]) => isObject(v) && fits(v, input))
      if (holders.length !== 1) return null
      at = holders[0]![0]
    }
    const prior = this.state.resources[pathname]
    const patch = applyPatch(prior && prior.at === at ? prior.patch : {}, input)
    this.state.resources[pathname] = { at, patch }
    if (recorded) return { ...recorded, kept: true }
    return { status: 200, type: 'application/json', body: this.mergeResource(body, at, patch), kept: true }
  }

  private mergeResource(body: Obj, at: string | null, patch: Obj): Obj {
    if (at === null) return applyPatch(body, patch)
    const inner = body[at]
    return isObject(inner) ? { ...body, [at]: applyPatch(inner, patch) } : body
  }

  /**
   * An archive (a DELETE or POST …/archive of a record that has `archived_at`) or its undoing (…/restore): the record
   * stays, with `archived_at` now or null; the lists leave it out unless they ask for archived records too.
   */
  private archive(method: string, pathname: string, archived: boolean, recorded?: RecordedResponse): Answer | null {
    const item = this.known(pathname)
    if (!item || !('archived_at' in item.record)) return null
    const merged = this.merge(item, { archived_at: archived ? this.now() : null })
    return this.itemAnswer(method, item, merged, recorded)
  }

  private remove(pathname: string, recorded?: RecordedResponse): Answer | null {
    const item = this.known(pathname)
    if (!item) return null
    // archived, not gone: its page shows it archived and "Restore" brings it back
    if ('archived_at' in item.record) return this.archive('DELETE', pathname, true, recorded)
    const changes = this.changes(item.collection)
    const last = item.mine ? item.record : applyPatch(item.record, changes.patched[item.id] ?? {})
    changes.created = changes.created.filter((r) => String(r.id) !== item.id)
    delete changes.patched[item.id]
    // made here or recorded: from now on its item GET is a 404 and the lists leave it out
    if (!changes.deleted.includes(item.id)) changes.deleted.push(item.id)
    if (recorded) return { ...recorded, kept: true }
    // 204, unless the collection's answers show a record: then the record as it went
    const { shape, status } = this.writeShape('DELETE', item.collection, true)
    if (status === 204 || !shape) return { status: 204, type: 'application/json', body: null, kept: true }
    return { status: 200, type: 'application/json', body: wrap(last, shape), kept: true }
  }

  // ---- reads ----------------------------------------------------------------------------------------------------

  /**
   * A read this tab's changes answer by themselves, before the recording is asked: a deleted record (404), a record
   * made in this tab, something under one (its orders, its stats: what a new record has there), or a single answer
   * asked about one (`/v1/stock/quote?product_id=<it>`: the same, from the answer recorded for another record). Null
   * otherwise (a list asked about one is narrowed to what refers to it: `after`).
   */
  read(pathname: string, search = ''): Answer | null {
    try {
      const ip = itemPath(pathname)
      if (ip && this.state.collections[ip.parent]?.deleted?.includes(ip.id)) return notFound(pathname)
      if (ip) {
        const mine = this.findCreated(ip.id, ip.parent)
        // a record made here, asked for by its collection: in the shape of the collection's recorded item GET (it was
        // built with that answer's fields too). A collection whose item GET nobody recorded answers as it always did
        // (not in the demo), so no detail screen is handed a record without the fields it reads.
        const shape = mine && mine.collection === ip.parent ? this.itemGets(mine.collection).shape : null
        if (mine && shape) return { status: 200, type: 'application/json', body: wrap(mine.record, shape), kept: true }
      }
      const ids = this.createdIds()
      if (!ids.size) return null
      const segs = pathname.split('/')
      const at = segs.findIndex((s, i) => i < segs.length - 1 && ids.has(decodeURIComponent(s)))
      return at === -1 ? this.askedAbout(pathname, search, ids) : this.under(segs, at)
    } catch {
      return null
    }
  }

  /** GET <path>?<param>=<an id made in this tab>: a single answer recorded for another record there, as fresh for this one. */
  private askedAbout(pathname: string, search: string, ids: Set<string>): Answer | null {
    const named = [...new URLSearchParams(search).entries()].find(([, v]) => ids.has(v))
    if (!named) return null
    const [param, id] = named
    const siblings: { id: string; body: unknown; rec: RecordedResponse }[] = []
    for (const k of this.gets.get(pathname) ?? []) {
      const other = keyParts(k).query.get(param)
      const rec = this.opts.responses[k]
      if (!other || ids.has(other) || !rec || rec.status >= 300) continue
      siblings.push({ id: other, body: this.opts.live(rec.body), rec })
      if (siblings.length >= 40) break
    }
    const first = siblings[0]
    // a list is the recording's, narrowed to what refers to this record (after → aboutMine)
    if (!first || !isObject(first.body) || isListBody(first.body)) return null
    const emptied = fresh(
      first.body,
      siblings.map((s) => s.body),
      this.findCreated(id)?.record ?? {},
      null,
      0,
    ) as Obj
    return { status: first.rec.status, type: first.rec.type, body: restampIds(emptied, siblings.map((s) => s.id), id), kept: true }
  }

  /** GET …/<an id made in this tab>/…: a recorded sibling (the same path under another id), as a new record has it (fresh). */
  private under(segs: string[], at: number): Answer | null {
    const siblings: { id: string; body: unknown; rec: RecordedResponse }[] = []
    for (const [p, keys] of this.gets) {
      const ps = p.split('/')
      if (ps.length !== segs.length || !ps.every((s, i) => i === at || s === segs[i])) continue
      const rec = this.opts.responses[keys[0] ?? '']
      if (rec && rec.status < 300) siblings.push({ id: decodeURIComponent(ps[at] ?? ''), body: this.opts.live(rec.body), rec })
      if (siblings.length >= 40) break
    }
    const first = siblings[0]
    if (!first) return null
    if (isListBody(first.body)) {
      const out: Obj = { ...first.body, data: [] }
      if ('next_cursor' in out) out.next_cursor = null
      if (typeof out.total === 'number') out.total = 0
      return { status: first.rec.status, type: first.rec.type, body: out, kept: true }
    }
    if (!isObject(first.body)) return null
    const newIdHere = decodeURIComponent(segs[at] ?? '')
    const record = this.findCreated(newIdHere)?.record ?? {}
    const emptied = fresh(
      first.body,
      siblings.map((s) => s.body),
      record,
      null,
      0,
    ) as Obj
    return { status: first.rec.status, type: first.rec.type, body: restampIds(emptied, siblings.map((s) => s.id), newIdHere), kept: true }
  }

  /**
   * A recorded answer with this tab's changes laid over it: a collection's lists (records made here first, edits
   * merged, deletions and archives left out, the request's filters applied to what changed), an edited item or
   * resource, and any list asked about a record made here (only what refers to it). The recorded body itself when
   * anything does not fit.
   */
  after(pathname: string, search: string, body: unknown): unknown {
    try {
      let out = body
      const ip = itemPath(pathname)
      const changes = this.state.collections[pathname]
      if (changes && isListBody(out)) out = this.overList(pathname, search, out, changes)
      else if (ip && this.state.collections[ip.parent]?.patched?.[ip.id]) {
        const shape = shapeOf(out, ip.id)
        const rec = shape ? unwrap(out, shape) : null
        if (shape && rec) out = wrap(applyPatch(rec, this.state.collections[ip.parent]!.patched[ip.id]!), shape)
      }
      const res = this.state.resources[pathname]
      if (res && isObject(out) && !isListBody(out)) out = this.mergeResource(out, res.at, res.patch)
      if (isListBody(out)) out = this.aboutMine(search, out)
      return out
    } catch {
      return body
    }
  }

  private overList(path: string, search: string, body: Obj & { data: unknown[] }, changes: CollectionChanges): unknown {
    const sp = new URLSearchParams(search)
    const paging = ['cursor', 'after', 'before_cursor', 'page_token'].some((p) => sp.get(p))
    const archivedToo = withArchived(search)
    const deleted = new Set(changes.deleted ?? [])
    const patched = changes.patched ?? {}
    const touched = new Set<unknown>()
    let removed = 0
    const data: unknown[] = []
    for (const it of body.data) {
      if (!isObject(it)) {
        data.push(it)
        continue
      }
      const id = String(it.id)
      const p = patched[id]
      // deleted here, or archived here and the list does not ask for archived records
      if (deleted.has(id) || (p?.archived_at && !archivedToo)) {
        removed++
        continue
      }
      if (p) {
        const merged = applyPatch(it, p)
        touched.add(merged)
        data.push(merged)
      } else data.push(it)
    }
    // records made here lead the first page; they and the edited ones must pass the request's filters (the recorded
    // ones were filtered by owletly-core, or by narrowList), by the rules owletly-core applies them with
    const present = new Set(data.filter(isObject).map((i) => String(i.id)))
    const q = listQuery(search, [...body.data, ...(changes.created ?? [])], { rules: this.rules.get(path) })
    const mine = paging ? [] : (changes.created ?? []).filter((r) => !present.has(String(r.id)) && (archivedToo || !r.archived_at) && matchesQuery(r, q))
    const kept = data.filter((it) => !touched.has(it) || matchesQuery(it, q))
    removed += data.length - kept.length
    const all = [...mine, ...kept]
    const out: Obj = { ...body, data: q.limit !== null ? all.slice(0, q.limit) : all }
    if (typeof body.total === 'number') out.total = Math.max(0, body.total + mine.length - removed)
    return out
  }

  /** A list asked about a record made in this tab (?contact_id=<it>): only the items that refer to it. */
  private aboutMine(search: string, body: Obj & { data: unknown[] }): unknown {
    const ids = this.createdIds()
    if (!ids.size) return body
    const refs = [...new URLSearchParams(search).values()].filter((v) => ids.has(v))
    if (!refs.length) return body
    const refersTo = (it: unknown, id: string) => isObject(it) && Object.values(it).some((v) => v === id || (Array.isArray(v) && v.includes(id)))
    const data = body.data.filter((it) => refs.every((id) => refersTo(it, id)))
    if (data.length === body.data.length) return body
    const out: Obj = { ...body, data }
    if (typeof body.total === 'number') out.total = data.length
    return out
  }
}

/** Another record's ids inside an answer taken from it: this record's id. */
function restampIds(body: Obj, from: string[], to: string): Obj {
  const ids = new Set(from)
  const walk = (v: unknown, depth: number): unknown => {
    if (typeof v === 'string' && ids.has(v)) return to
    if (depth > MAX_DEPTH) return v
    if (Array.isArray(v)) return v.map((x) => walk(x, depth + 1))
    if (isObject(v)) {
      const o: Obj = {}
      for (const [k, x] of Object.entries(v)) o[k] = walk(x, depth + 1)
      return o
    }
    return v
  }
  return walk(body, 0) as Obj
}
