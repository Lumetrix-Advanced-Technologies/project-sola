// Building and merging the records of the tab's own changes (overlay.ts): ids, times and sequence numbers in the
// recording's formats, a new record from a recorded template, a patch merged into one.
import { isObject, type RecordedResponse } from '../fixtures'

export type Obj = Record<string, unknown>

/** What the overlay answers: like a recorded answer; `kept` when the tab's changes made it. */
export interface Answer extends RecordedResponse {
  kept?: boolean
}

/** Members whose values are secrets (a provider's access token, a password, a card number): never kept from a body. */
const SECRET_NAME =
  /(?:^|_)(?:secret|secrets|password|passphrase|private_key|api_key|apikey|access_token|refresh_token|id_token|auth_token|mfa_token|token_secret|signing_key|credentials?|pin|otp|cvv|cvc|card_number|account_number|routing_number|recovery_codes?)$/i

// ---- ids, times, sequence numbers -------------------------------------------------------------------------------

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-([0-9a-f])[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}$/i

function randomHex(n: number): string {
  const bytes = new Uint8Array(Math.ceil(n / 2))
  try {
    crypto.getRandomValues(bytes)
  } catch {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  return [...bytes]
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('')
    .slice(0, n)
}

/** A random UUID of version 4, or 7 (time-ordered, as owletly-core's own ids) when the template's is a 7. */
function demoUuid(version: string): string {
  const r = randomHex(32)
  const head = version === '7' ? Date.now().toString(16).padStart(12, '0').slice(-12) : r.slice(0, 12)
  const variant = ((parseInt(r[16] ?? '0', 16) & 0x3) | 0x8).toString(16)
  return `${head.slice(0, 8)}-${head.slice(8, 12)}-${version === '7' ? '7' : '4'}${r.slice(13, 16)}-${variant}${r.slice(17, 20)}-${r.slice(20, 32)}`
}

/** A new id in the format of the template's: a UUID, a number after the largest seen, `prefix_` + random, or demo-…. */
export function newId(template: unknown, seen: unknown[] = []): string | number {
  const numbers = (xs: unknown[]) => xs.map((x) => (typeof x === 'number' ? x : typeof x === 'string' && /^\d+$/.test(x) ? Number(x) : NaN)).filter(Number.isFinite)
  if (typeof template === 'number') return Math.max(template, ...numbers(seen)) + 1
  if (typeof template !== 'string') return demoUuid('4')
  const u = UUID.exec(template)
  if (u) return demoUuid(u[1] ?? '4')
  if (/^\d+$/.test(template)) return String(Math.max(Number(template), ...numbers(seen)) + 1)
  const prefix = /^([A-Za-z]{2,12}_)/.exec(template)?.[1] ?? 'demo-'
  return `${prefix}${randomHex(12)}`
}

/** A running number such as SO-2026-000066: the value after the largest seen, when the samples count up. */
const SEQUENCE = /^([A-Z][A-Z0-9]*[-/][A-Za-z0-9/-]*?)(\d+)$/

function nextInSequence(value: string, seen: unknown[]): string {
  const m = SEQUENCE.exec(value)
  if (!m) return value
  const [, prefix = '', digits = ''] = m
  const same = new Set(seen.filter((s): s is string => typeof s === 'string' && s.startsWith(prefix) && SEQUENCE.test(s)))
  if (same.size < 2) return value
  const max = Math.max(...[...same].map((s) => Number(SEQUENCE.exec(s)?.[2] ?? 0)))
  return `${prefix}${String(max + 1).padStart(digits.length, '0')}`
}

// ---- building and merging records -------------------------------------------------------------------------------

export const MAX_DEPTH = 4

const ISO_TIME = /^\d{4}-\d{2}-\d{2}(?:T[\d:.]+(?:Z|[+-]\d{2}:?\d{2}))?$/

/** A kind of value: a status, a channel, a currency code. */
const KIND = /^[a-z0-9_.:-]{1,40}$|^[A-Z]{3}$/

/**
 * Whether a recorded text is a kind of value rather than one record's own words: a status, a channel, a currency, a
 * reference to another record (a UUID), a date; or a value most recorded records share (the shop's brand name).
 * "Imran Chowdhury" or a note is the template's own and never copied into a new record.
 */
function categorical(t: string, seen: unknown[]): boolean {
  if (UUID.test(t) || ISO_TIME.test(t)) return true
  const same = seen.filter((x) => x === t).length
  if (same >= 2 && same * 2 > seen.length) return true
  return KIND.test(t)
}

/** A record's own name for itself (its code, sku, slug, a reference to it): never the template's, even when it looks like a kind. */
const OWN_NAME = /^(?:code|slug|sku|barcode|handle|number|short_code)$|(?:^|_)(?:ref|reference|external_id)$/
/** Of those, the ones a person types (a sku, a code): never a running number moved on, unlike an order's `number`. */
const TYPED_NAME = /^(?:code|slug|sku|barcode|handle|short_code)$|(?:^|_)external_id$/

/** Money (`…_minor`): a new record has none the request did not give. */
const MONEY = /(?:^|_)minor$/

/** Counts and totals a new record starts from zero (`orders_count`, `plays`, `spent_minor`); `max_…`, `min_…` are settings. */
const ACTIVITY_NUMBER = /(?:^|_)(?:count|counts|total|totals|spent|spend|uses|views|plays|wins|awards|attempts|clicks|impressions|orders|delivered|refused|returned|cancelled|completed|started|percent|revenue)$/

/** Members that hold a record's activity: every number in them starts from zero. */
const ACTIVITY_GROUP = /^(?:stats|statistics|counts|totals|metrics|usage|health|summary|progress|performance)$/

/** Finds a record of the recording (or of this tab) by its id: what a reference to it shows (a name, a phone). */
export type Resolve = (id: string) => Obj | null

export interface BuildContext {
  depth: number
  resolve?: Resolve
  /** Inside a record's stats or counts: every number is activity a new record has none of. */
  activity: boolean
  /**
   * The record a given field belongs to: its template, the samples in the order of that field's `seen`, and the body
   * given for it (a product's, while its sizes are built).
   */
  owner?: { template: Obj; samples: Obj[]; body: Obj | undefined }
}

const deeper = (ctx: BuildContext, key: string): BuildContext => ({ ...ctx, depth: ctx.depth + 1, activity: ctx.activity || ACTIVITY_GROUP.test(key), owner: undefined })

/**
 * What the body gives a record that an element of its nested list also has and takes from it, as owletly-core's
 * variants do from their product: its money (a price) and its references (a category).
 */
function inherited(parent: Obj | undefined, element: Obj): Obj {
  const out: Obj = {}
  for (const [k, v] of Object.entries(parent ?? {})) {
    if (!(k in element) || k === 'id') continue
    if ((MONEY.test(k) && typeof v === 'number') || (k.endsWith('_id') && (typeof v === 'string' || typeof v === 'number'))) out[k] = v
  }
  return out
}

/** An element taken from another record's list (a size of another product) points at the record being built instead. */
function adopted(element: Obj, from: unknown, to: unknown): Obj {
  if (from === undefined || from === null || to === undefined || to === null || String(from) === String(to)) return element
  const out: Obj = { ...element }
  for (const [k, v] of Object.entries(out)) if ((typeof v === 'string' || typeof v === 'number') && String(v) === String(from)) out[k] = to
  return out
}

/** A value of the same type with nothing in it. */
function emptyLike(v: unknown): unknown {
  if (typeof v === 'string') return ''
  if (typeof v === 'number') return 0
  if (typeof v === 'boolean') return false
  if (Array.isArray(v)) return []
  return v === undefined ? null : v
}

/** A request body without the members a tab never keeps (SECRET_NAME), at any depth. */
export function withoutSecrets(v: unknown, depth = 0): unknown {
  if (depth > MAX_DEPTH) return v
  if (Array.isArray(v)) return v.map((x) => withoutSecrets(x, depth + 1))
  if (!isObject(v)) return v
  const out: Obj = {}
  for (const [k, x] of Object.entries(v)) if (!SECRET_NAME.test(k)) out[k] = withoutSecrets(x, depth + 1)
  return out
}

/**
 * The request body with what its references show filled in: a record answers `contact_id` with a `contact` object
 * ({id, name, phone}) or a `stage_id` with a `stage_name`; when the request picks another contact or stage than the
 * record (or template) has, those fields follow it, looked up in the recording (`resolve`). Fields the body sets itself
 * win; a reference nobody recorded keeps its id and empty fields.
 */
export function withReferences(record: Obj, input: Obj, resolve?: Resolve): Obj {
  const out: Obj = { ...input }
  for (const [k, v] of Object.entries(input)) {
    if (k === 'id' || !k.endsWith('_id')) continue
    const base = k.slice(0, -3)
    const nested = record[base]
    const nameKey = `${base}_name`
    const hasNested = isObject(nested) && 'id' in nested && !(base in input)
    const hasName = typeof record[nameKey] === 'string' && !(nameKey in input)
    if (!hasNested && !hasName) continue
    if (v === null) {
      if (hasNested) out[base] = null
      if (hasName) out[nameKey] = ''
      continue
    }
    if (typeof v !== 'string' && typeof v !== 'number') continue
    if (hasNested && String(nested.id) === String(v)) continue
    const found = resolve?.(String(v)) ?? null
    if (hasNested) {
      const shown: Obj = {}
      for (const [f, x] of Object.entries(nested)) shown[f] = found && f in found ? found[f] : f === 'id' ? v : emptyLike(x)
      out[base] = shown
    }
    if (hasName) out[nameKey] = found && typeof found.name === 'string' ? found.name : ''
  }
  return out
}

/**
 * A field as a new record has it when the request did not set it, judged by the recording and the field's name: empty
 * where some recorded record has it empty (null, '', 0, false); lists empty; money, counts and totals 0 (and every
 * number under its stats or counts); its own code, sku or reference empty; a running number moved on to the next one;
 * otherwise the template's value when it is a kind of value (a status, a currency, a reference: `categorical`) and
 * empty text for the template's own words (a name, a note). A nested object with an id is a reference to another
 * record (the template's contact, pipeline, …) and is kept whole, like the id next to it; any other nested object is
 * built the same way, field by field.
 */
function blank(key: string, t: unknown, seen: unknown[], ctx: BuildContext): unknown {
  if (t === null || seen.some((x) => x === null)) return null
  if (Array.isArray(t)) return []
  if (typeof t === 'string') {
    if (seen.some((x) => x === '')) return ''
    const next = TYPED_NAME.test(key) ? t : nextInSequence(t, seen)
    if (next !== t) return next
    if (OWN_NAME.test(key)) return ''
    return categorical(t, seen) ? t : ''
  }
  if (typeof t === 'number') {
    if (seen.some((x) => x === 0) || MONEY.test(key) || ctx.activity) return 0
    return !/^(?:max|min)_/.test(key) && ACTIVITY_NUMBER.test(key) ? 0 : t
  }
  if (typeof t === 'boolean') return seen.some((x) => x === false) ? false : t
  if (isObject(t)) return 'id' in t || ctx.depth >= MAX_DEPTH ? t : build(t, seen.filter(isObject), undefined, deeper(ctx, key))
  return t
}

/**
 * A value the request gave for a field of the template's, kept in the template's type; null clears it (text to '', a
 * list to [], a time such as `archived_at` and anything else to null).
 */
function given(key: string, t: unknown, g: unknown, seen: unknown[], ctx: BuildContext): unknown {
  if (g === null) return typeof t === 'string' && !key.endsWith('_at') && !ISO_TIME.test(t) ? '' : Array.isArray(t) ? [] : null
  if (t === null || t === undefined) return g
  if (Array.isArray(t)) {
    if (!Array.isArray(g)) return blank(key, t, seen, ctx)
    // a list of objects (addresses, prizes, a product's sizes): each given element on top of a recorded element, so no
    // field is missing, with the money and references the body gives the record itself where the element gives none
    const owners = [ctx.owner?.template, ...(ctx.owner?.samples ?? [])]
    const pairs = [t, ...seen].flatMap((a, i) => (Array.isArray(a) ? a.filter(isObject).map((e) => ({ e, from: owners[i] })) : []))
    const elements = pairs.map((p) => p.e)
    const first = pairs[0]
    if (first && ctx.depth < MAX_DEPTH && g.length && g.every(isObject)) {
      const from = inherited(ctx.owner?.body, first.e)
      return g.map((e) => adopted(build(first.e, elements, { ...from, ...e }, deeper(ctx, key)), first.from?.id, ctx.owner?.template.id))
    }
    return g
  }
  if (isObject(t)) return isObject(g) && ctx.depth < MAX_DEPTH ? build(t, seen.filter(isObject), g, deeper(ctx, key)) : blank(key, t, seen, ctx)
  if (typeof t === typeof g) return g
  // a number typed as text, or the other way round: the record keeps its type
  if (typeof t === 'number' && typeof g === 'string' && g.trim() !== '' && Number.isFinite(Number(g))) return Number(g)
  if (typeof t === 'string' && (typeof g === 'number' || typeof g === 'boolean')) return String(g)
  return blank(key, t, seen, ctx)
}

/**
 * A new record: every field of the template, emptied as a new record has it (blank) or set from the request body
 * (`input`, kept in the template's types, its references filled in: withReferences), plus the
 * body's own fields the template does not have (`extras`; a record built from two templates adds them once, after).
 * Inside a nested object, a member some recorded record goes without (an order's marketplace source, which most orders
 * have not) is left out too. An element of a nested list (a prize) the body does not give an id gets a new one, and a
 * count named after a list the body gives (`variant_count` for `variants`) is that list's length.
 */
export function build(template: Obj, samples: Obj[], input: Obj | undefined, ctx: BuildContext = { depth: 0, activity: false }, extras = true): Obj {
  const out: Obj = {}
  const body = input ? withReferences(template, input, ctx.resolve) : undefined
  for (const [k, t] of Object.entries(template)) {
    const having = samples.filter((s) => k in s)
    const seen = having.map((s) => s[k])
    const g = body?.[k]
    if (g !== undefined) out[k] = given(k, t, g, seen, { ...ctx, owner: { template, samples: having, body } })
    else if (ctx.depth > 0 && having.length < samples.length) continue
    else if (k === 'id' && ctx.depth > 0) out[k] = newId(t, seen)
    else out[k] = blank(k, t, seen, ctx)
  }
  // a reference kept from the template (its stage) shows what it shows there (that stage's name), never an emptied one
  for (const k of Object.keys(out)) {
    const idKey = `${k.slice(0, -'_name'.length)}_id`
    if (k.endsWith('_name') && !(body && (k in body || idKey in body)) && template[idKey] != null && out[idKey] === template[idKey]) out[k] = template[k]
  }
  for (const k of Object.keys(out)) {
    const list = /^(.+)_count$/.exec(k)?.[1]
    const items = list && body && !(k in body) ? (body[`${list}s`] ?? body[list]) : undefined
    if (typeof out[k] === 'number' && Array.isArray(items)) out[k] = items.length
  }
  if (body && extras) for (const [k, g] of Object.entries(body)) if (!(k in template) && g !== undefined) out[k] = g
  return out
}

/** A record with the edited fields laid over it, each kept in the record's type (secrets never). */
export function applyPatch(record: Obj, patch: Obj, depth = 0): Obj {
  const out: Obj = { ...record }
  for (const [k, g] of Object.entries(patch)) {
    if (g === undefined || SECRET_NAME.test(k)) continue
    const t = record[k]
    if (!(k in record) || t === null || t === undefined) out[k] = g
    else if (isObject(t) && isObject(g) && depth < MAX_DEPTH) out[k] = applyPatch(t, g, depth + 1)
    else out[k] = given(k, t, g, [], { depth: MAX_DEPTH, activity: false })
  }
  return out
}

/** Whether a body is about this record: at least half of its fields (and at least one) are fields of the record. */
export function fits(record: Obj, input: Obj): boolean {
  const keys = Object.keys(input).filter((k) => k !== 'version' && k !== 'id' && input[k] !== undefined)
  if (!keys.length) return false
  const known = keys.filter((k) => k in record).length
  return known > 0 && known * 2 >= keys.length
}

/** A list of records (order lines, statement lines), not of plain values. */
const recordList = (v: unknown): v is Obj[] => Array.isArray(v) && v.length > 0 && v.every(isObject)

/**
 * Whether a record's money is worked out from its lines (`key`): it has a total (`total_minor`, `items_total_minor`),
 * or its lines carry a quantity and money (an order's, a return's `refund_minor` per line). Only owletly-core prices
 * lines (prices, discounts, VAT, delivery), so the demo keeps no such record it would have to price. A product's sizes
 * (a price each, no quantity) or a campaign's prizes are not priced lines.
 */
function pricedFromLines(records: Obj[], key: string): boolean {
  for (const r of records) {
    if (Object.keys(r).some((k) => MONEY.test(k) && k.includes('total'))) return true
    const lines = r[key]
    if (!Array.isArray(lines)) continue
    for (const l of lines) if (isObject(l) && ('qty' in l || 'quantity' in l) && Object.keys(l).some((k) => MONEY.test(k))) return true
  }
  return false
}

/**
 * Whether a body's lines can be kept on records like these: every list of records it carries is one the records hold,
 * and none whose money owletly-core works out (pricedFromLines). A stock operation's lines on a stock move, statement
 * lines on a statement, or an order's lines are not.
 */
export function linesFit(records: Obj[], input: Obj): boolean {
  for (const [k, v] of Object.entries(input)) {
    if (!recordList(v)) continue
    if (!records.some((r) => Array.isArray(r[k])) || pricedFromLines(records, k)) return false
  }
  return true
}

/**
 * The template's own id wherever it appears in a new record: the new id. Its times (`created_at`, `updated_at`, any
 * other past `…_at` the request did not set, and whatever held the template's creation time): now; so are the creation
 * and update times of the elements of its lists (its sizes, its prizes), which are new too.
 */
export function restamp(record: Obj, from: unknown[], to: string | number, createdAt: unknown, now: string, input: Obj): Obj {
  const ids = new Set(from.filter((x) => x !== undefined && x !== null).map(String))
  const times = (o: Obj, given: Obj | null) => {
    for (const [k, v] of Object.entries(o)) {
      if (typeof v !== 'string' || (given && k in given)) continue
      if (k === 'created_at' || k === 'updated_at' || (typeof createdAt === 'string' && v === createdAt)) o[k] = now
      // a past moment of the template's (issued, entered a stage, last active) is now for a new record; a future one
      // (expires, due, starts) stays as it is
      else if (given && k.endsWith('_at') && ISO_TIME.test(v) && v.includes('T') && Date.parse(v) <= Date.parse(now)) o[k] = now
    }
    if (typeof o.version === 'number') o.version = 1
  }
  const walk = (v: unknown, depth: number, element: boolean): unknown => {
    if (typeof v === 'string' && ids.has(v)) return typeof to === 'number' ? String(to) : to
    if (depth > MAX_DEPTH) return v
    if (Array.isArray(v)) return v.map((x) => walk(x, depth + 1, true))
    if (isObject(v)) {
      const o: Obj = {}
      for (const [k, x] of Object.entries(v)) o[k] = walk(x, depth + 1, false)
      if (element) times(o, null)
      return o
    }
    return v
  }
  const out = walk(record, 0, false) as Obj
  out.id = to
  times(out, input)
  return out
}

/**
 * A recorded answer that sits under another record (its stats, its summary, its price quote) as it is for a record made
 * in this tab, which has no activity yet: a field named like one of the record's own takes the record's value (its
 * status, its currency, its budget), and so does an amount (`{minor, currency}`) named after one of its money fields
 * (`list_price` for `list_price_minor`; a `price` is its list price); any other number is 0, a list empty, a yes or no
 * what most recorded ones say, a past time the record's creation (null where a recorded one is null; a future one, such
 * as how long a price holds, stays); references and kinds of value (a currency) stay as recorded; other text is empty.
 */
export function fresh(v: unknown, seen: unknown[], record: Obj, key: string | null, depth: number): unknown {
  if (key !== null && key !== 'id' && key in record) {
    const own = record[key]
    if (own === null || v === null || (typeof own === typeof v && typeof own !== 'object')) return own
  }
  if (v === null || Array.isArray(v)) return v === null ? null : []
  if (typeof v === 'number') return 0
  // what most recorded records show (a product's price is available, a contact is not overdue)
  if (typeof v === 'boolean') return seen.filter((x) => x === true).length > seen.filter((x) => x === false).length
  if (typeof v === 'string') {
    if (ISO_TIME.test(v)) {
      if (seen.some((x) => x === null)) return null
      const made = typeof record.created_at === 'string' ? record.created_at : v
      if (Date.parse(v) > Date.parse(made)) return v
      return v.includes('T') ? made : made.slice(0, 10)
    }
    return UUID.test(v) || KIND.test(v) ? v : ''
  }
  if (isObject(v)) {
    if (depth >= MAX_DEPTH) return v
    const others = seen.filter(isObject)
    const out: Obj = {}
    for (const [k, x] of Object.entries(v)) out[k] = fresh(x, others.map((o) => o[k]), record, k, depth + 1)
    const amount = key === null ? undefined : [record[`${key}_minor`], record[`list_${key}_minor`]].find((x) => typeof x === 'number')
    if (amount !== undefined && typeof v.minor === 'number') out.minor = amount
    return out
  }
  return v
}

/** The record made last (`created_at`), or the first when none says. */
export function newest(records: Obj[]): Obj | undefined {
  let best: { at: number; record: Obj } | undefined
  for (const record of records) {
    const at = typeof record.created_at === 'string' ? Date.parse(record.created_at) : NaN
    if (!best || (Number.isFinite(at) && !(at <= best.at))) best = { at: Number.isFinite(at) ? at : -Infinity, record }
  }
  return best?.record
}

export function parse(text: string | undefined): Obj | null {
  if (!text?.trim()) return {}
  try {
    const v: unknown = JSON.parse(text)
    return isObject(v) ? v : null
  } catch {
    return null
  }
}

export function itemPath(pathname: string): { parent: string; id: string } | null {
  const i = pathname.lastIndexOf('/')
  if (i <= 0 || i === pathname.length - 1) return null
  let id = pathname.slice(i + 1)
  try {
    id = decodeURIComponent(id)
  } catch {
    /* a malformed escape: the segment as it is */
  }
  return { parent: pathname.slice(0, i), id }
}

/** POST …/<id>/archive, …/unarchive, …/restore: an archive or its undoing, kept like a DELETE. */
export const ARCHIVE_ACTION = /^(.+)\/(archive|unarchive|restore)$/

/** Whether a list asks for archived records too (include_archived=true, archived=1). */
export function withArchived(search: string): boolean {
  const sp = new URLSearchParams(search)
  return ['include_archived', 'archived', 'with_archived'].some((n) => /^(?:1|true|yes|only)$/i.test(sp.get(n) ?? ''))
}

export function notFound(pathname: string): Answer {
  return {
    status: 404,
    type: 'application/problem+json',
    kept: true,
    body: {
      type: 'urn:owletly:problem:not_found',
      title: 'Not Found',
      status: 404,
      code: 'not_found',
      detail: 'Deleted in this demo tab. “Reset demo” on the banner brings it back.',
      instance: pathname,
    },
  }
}

export const SAMPLES = 300
