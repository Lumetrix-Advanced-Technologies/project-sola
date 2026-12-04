/**
 * JSON Schema subset used by module manifests (contract §4: Settings.Schema, ActionSpec.InputSchema).
 * Server-side validation (santhosh-tekuri/jsonschema) remains authoritative; this mirrors it client-side
 * so operators get instant feedback.
 *
 * Paths are JSON Pointers (RFC 6901): "" = root, "/courier/retries", "/tags/2" — the same shape the API
 * uses in RFC 9457 field errors, so server errors map straight onto fields.
 */

export type SchemaType = 'string' | 'number' | 'integer' | 'boolean' | 'object' | 'array' | 'null'

export interface JSONSchema {
  $id?: string
  $schema?: string
  type?: SchemaType | SchemaType[]
  title?: string
  description?: string
  default?: unknown
  examples?: unknown[]
  enum?: readonly unknown[]
  const?: unknown
  format?: string
  // numbers
  minimum?: number
  maximum?: number
  exclusiveMinimum?: number
  exclusiveMaximum?: number
  multipleOf?: number
  // strings
  minLength?: number
  maxLength?: number
  pattern?: string
  // arrays
  items?: JSONSchema
  minItems?: number
  maxItems?: number
  uniqueItems?: boolean
  // objects
  properties?: Record<string, JSONSchema>
  required?: readonly string[]
  additionalProperties?: boolean | JSONSchema
  // annotations
  readOnly?: boolean
  writeOnly?: boolean
  deprecated?: boolean
  /** Owletly extensions */
  'x-order'?: number
  'x-secret'?: boolean
  'x-unit'?: string
  'x-widget'?: 'textarea' | 'password' | 'money' | 'json'
  'x-enum-labels'?: Record<string, string> | readonly string[]
  'x-placeholder'?: string
  [k: string]: unknown
}

export type Pointer = string
export type Errors = Record<Pointer, string>

export interface Change {
  path: Pointer
  before: unknown
  after: unknown
  kind: 'added' | 'removed' | 'changed'
}

// ───────────────────────────── pointers ─────────────────────────────

export function escapeToken(t: string): string {
  return t.replace(/~/g, '~0').replace(/\//g, '~1')
}
export function unescapeToken(t: string): string {
  return t.replace(/~1/g, '/').replace(/~0/g, '~')
}
export function joinPointer(base: Pointer, token: string | number): Pointer {
  return `${base}/${escapeToken(String(token))}`
}
export function splitPointer(p: Pointer): string[] {
  return p === '' ? [] : p.slice(1).split('/').map(unescapeToken)
}

export function getAt(value: unknown, p: Pointer): unknown {
  let cur: unknown = value
  for (const t of splitPointer(p)) {
    if (cur === null || typeof cur !== 'object') return undefined
    cur = (cur as Record<string, unknown>)[t]
  }
  return cur
}

/** Immutable set. Creates intermediate objects. `undefined` deletes the key. */
export function setAt<T>(value: T, p: Pointer, next: unknown): T {
  const tokens = splitPointer(p)
  if (tokens.length === 0) return next as T
  const rec = (cur: unknown, i: number): unknown => {
    const t = tokens[i] as string
    const isArr = Array.isArray(cur)
    const base: Record<string, unknown> | unknown[] = isArr ? [...(cur as unknown[])] : { ...((cur && typeof cur === 'object' ? cur : {}) as Record<string, unknown>) }
    const child = (base as Record<string, unknown>)[t]
    const v = i === tokens.length - 1 ? next : rec(child, i + 1)
    if (v === undefined && !isArr) delete (base as Record<string, unknown>)[t]
    else (base as Record<string, unknown>)[t] = v
    return base
  }
  return rec(value, 0) as T
}

// ───────────────────────────── types ─────────────────────────────

export interface ResolvedType {
  type: SchemaType | 'unknown'
  nullable: boolean
}

/** Resolve the effective type of a schema node (handles ["string","null"], enum-only and shape-only schemas). */
export function resolveType(s: JSONSchema): ResolvedType {
  const t = s.type
  if (Array.isArray(t)) {
    const nonNull = t.filter((x) => x !== 'null')
    return { type: nonNull[0] ?? 'null', nullable: t.includes('null') }
  }
  if (t) return { type: t, nullable: false }
  if (s.enum && s.enum.length) {
    const kinds = new Set(s.enum.filter((v) => v !== null).map((v) => (Number.isInteger(v) ? 'integer' : typeof v)))
    const k = [...kinds][0]
    if (kinds.size === 1 && (k === 'string' || k === 'number' || k === 'integer' || k === 'boolean')) return { type: k, nullable: s.enum.includes(null) }
  }
  if (s.const !== undefined) {
    const c = s.const
    return { type: typeof c === 'number' ? 'number' : typeof c === 'boolean' ? 'boolean' : typeof c === 'string' ? 'string' : 'unknown', nullable: false }
  }
  if (s.properties) return { type: 'object', nullable: false }
  if (s.items) return { type: 'array', nullable: false }
  return { type: 'unknown', nullable: false }
}

export function isPrimitiveSchema(s: JSONSchema | undefined): boolean {
  if (!s) return false
  const t = resolveType(s).type
  return t === 'string' || t === 'number' || t === 'integer' || t === 'boolean'
}

/** Properties ordered by x-order, then declaration order. */
export function orderedProperties(s: JSONSchema): [string, JSONSchema][] {
  const entries = Object.entries(s.properties ?? {})
  return entries
    .map((e, i) => ({ e, i, o: e[1]['x-order'] ?? Number.POSITIVE_INFINITY }))
    .sort((a, b) => (a.o === b.o ? a.i - b.i : a.o - b.o))
    .map((x) => x.e)
}

/** "max_retries" / "maxRetries" → "Max retries" */
export function humanize(key: string): string {
  const s = key
    .replace(/[_-]+/g, ' ')
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .trim()
    .toLowerCase()
  const fixed = s.replace(/\b(id|url|uri|api|sms|cod|otp|vat|sku|ttl|ai|ar|json|http|https|jwt)\b/g, (m) => m.toUpperCase())
  return fixed.charAt(0).toUpperCase() + fixed.slice(1)
}

export function enumLabel(s: JSONSchema, v: unknown, index: number): string {
  const labels = s['x-enum-labels']
  if (Array.isArray(labels) && typeof labels[index] === 'string') return labels[index] as string
  if (labels && !Array.isArray(labels) && typeof (labels as Record<string, string>)[String(v)] === 'string')
    return (labels as Record<string, string>)[String(v)] as string
  if (typeof v === 'string') return humanize(v)
  return String(v)
}

// ───────────────────────────── defaults ─────────────────────────────

function clone<T>(v: T): T {
  return v === undefined ? v : (JSON.parse(JSON.stringify(v)) as T)
}

function hasNestedDefaults(s: JSONSchema): boolean {
  return orderedProperties(s).some(([, p]) => p.default !== undefined || (resolveType(p).type === 'object' && hasNestedDefaults(p)))
}

/**
 * Fill missing values from schema defaults (deep). Never overwrites present values.
 * Nested objects are created only when they contain defaults.
 */
export function applyDefaults(schema: JSONSchema, value: unknown): unknown {
  const { type } = resolveType(schema)
  if (value === undefined && schema.default !== undefined) return clone(schema.default)
  if (type === 'object') {
    if (value !== undefined && (value === null || typeof value !== 'object' || Array.isArray(value))) return value
    const src = (value ?? {}) as Record<string, unknown>
    const out: Record<string, unknown> = { ...src }
    for (const [k, ps] of orderedProperties(schema)) {
      const pt = resolveType(ps).type
      if (out[k] === undefined) {
        if (ps.default !== undefined) out[k] = clone(ps.default)
        else if (pt === 'object' && hasNestedDefaults(ps)) out[k] = applyDefaults(ps, {})
      } else if (pt === 'object') {
        out[k] = applyDefaults(ps, out[k])
      }
    }
    return value === undefined && Object.keys(out).length === 0 ? undefined : out
  }
  return value
}

// ───────────────────────────── validation ─────────────────────────────

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/
const DATE = /^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/
const DATETIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})?$/
const TIME = /^([01]\d|2[0-3]):[0-5]\d(:[0-5]\d)?$/
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

function isValidUri(s: string): boolean {
  try {
    const u = new URL(s)
    return Boolean(u.protocol && (u.host || u.protocol === 'mailto:'))
  } catch {
    return false
  }
}

function isValidDate(s: string): boolean {
  if (!DATE.test(s)) return false
  const [y, m, d] = s.split('-').map(Number) as [number, number, number]
  const dt = new Date(Date.UTC(y, m - 1, d))
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === m - 1 && dt.getUTCDate() === d
}

function fmtNum(n: number): string {
  return n.toLocaleString('en-US')
}

function isEmpty(v: unknown): boolean {
  return v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)
}

function deepEqual(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (typeof a !== typeof b || a === null || b === null || typeof a !== 'object') return false
  if (Array.isArray(a) !== Array.isArray(b)) return false
  if (Array.isArray(a)) {
    const bb = b as unknown[]
    return a.length === bb.length && a.every((x, i) => deepEqual(x, bb[i]))
  }
  const ak = Object.keys(a as object).filter((k) => (a as Record<string, unknown>)[k] !== undefined)
  const bk = Object.keys(b as object).filter((k) => (b as Record<string, unknown>)[k] !== undefined)
  return ak.length === bk.length && ak.every((k) => deepEqual((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]))
}
export { deepEqual }

/**
 * Validate a value. Returns pointer → plain-language message (first error per field).
 * `required` handling: a required key is missing when undefined, null or "" (forms produce "").
 */
export function validate(schema: JSONSchema, value: unknown, path: Pointer = ''): Errors {
  const errors: Errors = {}
  walk(schema, value, path, errors)
  return errors
}

function put(errors: Errors, p: Pointer, msg: string) {
  if (!(p in errors)) errors[p] = msg
}

function walk(s: JSONSchema, v: unknown, p: Pointer, errors: Errors): void {
  const { type, nullable } = resolveType(s)
  if (v === undefined) return
  if (v === null) {
    if (!nullable && type !== 'null' && type !== 'unknown') put(errors, p, 'Required')
    return
  }
  if (s.const !== undefined && !deepEqual(v, s.const)) return put(errors, p, `Must be ${JSON.stringify(s.const)}`)
  if (s.enum && !s.enum.some((e) => deepEqual(e, v))) {
    const opts = s.enum.map((e, i) => enumLabel(s, e, i))
    return put(errors, p, opts.length <= 5 ? `Choose one of: ${opts.join(', ')}` : 'Choose one of the listed options')
  }
  switch (type) {
    case 'string': {
      if (typeof v !== 'string') return put(errors, p, 'Must be text')
      if (v === '') return // emptiness is handled by `required`
      if (s.minLength !== undefined && [...v].length < s.minLength) return put(errors, p, `Use at least ${s.minLength} character${s.minLength === 1 ? '' : 's'}`)
      if (s.maxLength !== undefined && [...v].length > s.maxLength) return put(errors, p, `Use at most ${s.maxLength} characters`)
      if (s.pattern) {
        let re: RegExp | null
        try {
          re = new RegExp(s.pattern, 'u')
        } catch {
          re = null
        }
        if (re && !re.test(v)) return put(errors, p, "Doesn't match the expected format")
      }
      switch (s.format) {
        case 'email':
          if (!EMAIL.test(v)) put(errors, p, 'Enter a valid email address')
          break
        case 'uri':
        case 'url':
          if (!isValidUri(v)) put(errors, p, 'Enter a full URL, including https://')
          break
        case 'date':
          if (!isValidDate(v)) put(errors, p, 'Enter a valid date (YYYY-MM-DD)')
          break
        case 'date-time':
          if (!DATETIME.test(v) || Number.isNaN(Date.parse(v))) put(errors, p, 'Enter a valid date and time')
          break
        case 'time':
          if (!TIME.test(v)) put(errors, p, 'Enter a valid time (HH:MM)')
          break
        case 'uuid':
          if (!UUID.test(v)) put(errors, p, 'Enter a valid UUID')
          break
      }
      return
    }
    case 'number':
    case 'integer': {
      if (typeof v !== 'number' || !Number.isFinite(v)) return put(errors, p, 'Enter a number')
      if (type === 'integer' && !Number.isInteger(v)) return put(errors, p, 'Must be a whole number')
      if (s.minimum !== undefined && v < s.minimum) return put(errors, p, `Must be at least ${fmtNum(s.minimum)}`)
      if (s.maximum !== undefined && v > s.maximum) return put(errors, p, `Must be at most ${fmtNum(s.maximum)}`)
      if (s.exclusiveMinimum !== undefined && v <= s.exclusiveMinimum) return put(errors, p, `Must be greater than ${fmtNum(s.exclusiveMinimum)}`)
      if (s.exclusiveMaximum !== undefined && v >= s.exclusiveMaximum) return put(errors, p, `Must be less than ${fmtNum(s.exclusiveMaximum)}`)
      if (s.multipleOf !== undefined && s.multipleOf > 0) {
        const q = v / s.multipleOf
        if (Math.abs(q - Math.round(q)) > 1e-9) return put(errors, p, `Must be a multiple of ${fmtNum(s.multipleOf)}`)
      }
      return
    }
    case 'boolean':
      if (typeof v !== 'boolean') put(errors, p, 'Must be on or off')
      return
    case 'array': {
      if (!Array.isArray(v)) return put(errors, p, 'Must be a list')
      if (s.minItems !== undefined && v.length < s.minItems) return put(errors, p, `Add at least ${s.minItems} item${s.minItems === 1 ? '' : 's'}`)
      if (s.maxItems !== undefined && v.length > s.maxItems) return put(errors, p, `Use at most ${s.maxItems} items`)
      if (s.uniqueItems) {
        for (let i = 0; i < v.length; i++)
          for (let j = 0; j < i; j++)
            if (deepEqual(v[i], v[j])) return put(errors, p, `Remove the duplicate “${String(v[i])}”`)
      }
      if (s.items) v.forEach((item, i) => walk(s.items as JSONSchema, item, joinPointer(p, i), errors))
      // Surface the first item error on the list itself (tag inputs show one message)
      const itemErr = Object.keys(errors).find((k) => k.startsWith(`${p}/`))
      if (itemErr && !(p in errors)) {
        const idx = Number(splitPointer(itemErr).at(-1))
        errors[p] = `Item ${Number.isNaN(idx) ? '' : `“${String(v[idx])}” `}— ${(errors[itemErr] ?? '').toLowerCase()}`
      }
      return
    }
    case 'object': {
      if (typeof v !== 'object' || Array.isArray(v)) return put(errors, p, 'Must be an object')
      const obj = v as Record<string, unknown>
      for (const r of s.required ?? []) {
        const x = obj[r]
        const ps = s.properties?.[r]
        const nullOk = x === null && ps !== undefined && resolveType(ps).nullable
        // An empty list still satisfies `required`; minItems governs length.
        if (!Array.isArray(x) && isEmpty(x) && !nullOk) put(errors, joinPointer(p, r), 'Required')
      }
      for (const [k, ps] of Object.entries(s.properties ?? {})) walk(ps, obj[k], joinPointer(p, k), errors)
      if (s.additionalProperties === false) {
        const extra = Object.keys(obj).filter((k) => !(k in (s.properties ?? {})) && obj[k] !== undefined)
        if (extra.length) put(errors, p, `Unknown field${extra.length > 1 ? 's' : ''}: ${extra.join(', ')}`)
      }
      return
    }
    default:
      return
  }
}

// ───────────────────────────── diff ─────────────────────────────

/**
 * Deep diff of two values. Objects recurse; arrays and primitives compare as whole values
 * (a changed tag list reads better as before/after than as index noise).
 */
export function diffValues(before: unknown, after: unknown, path: Pointer = ''): Change[] {
  const isObj = (x: unknown): x is Record<string, unknown> => x !== null && typeof x === 'object' && !Array.isArray(x)
  if (isObj(before) && isObj(after)) {
    const keys = [...new Set([...Object.keys(before), ...Object.keys(after)])]
    return keys.flatMap((k) => diffValues(before[k], after[k], joinPointer(path, k)))
  }
  if (deepEqual(before, after)) return []
  const emptyB = before === undefined || before === ''
  const emptyA = after === undefined || after === ''
  if (emptyB && emptyA) return []
  return [{ path, before, after, kind: emptyB ? 'added' : emptyA ? 'removed' : 'changed' }]
}

/** Strip empty strings and undefined from objects so the API receives clean payloads. */
export function prune(value: unknown): unknown {
  if (Array.isArray(value)) return value
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(value)) {
      const pv = prune(v)
      if (pv !== undefined && pv !== '') out[k] = pv
    }
    return out
  }
  return value
}

/** Human label for a pointer using the schema's titles: "/courier/max_retries" → "Courier › Max retries" */
export function labelForPointer(schema: JSONSchema, p: Pointer): string {
  const parts: string[] = []
  let s: JSONSchema | undefined = schema
  for (const t of splitPointer(p)) {
    if (s && resolveType(s).type === 'array') {
      parts.push(`#${Number(t) + 1}`)
      s = s.items
      continue
    }
    const child: JSONSchema | undefined = s?.properties?.[t]
    parts.push(child?.title ?? humanize(t))
    s = child
  }
  return parts.join(' › ') || 'Value'
}

/** Find the schema node at a pointer. */
export function schemaAt(schema: JSONSchema, p: Pointer): JSONSchema | undefined {
  let s: JSONSchema | undefined = schema
  for (const t of splitPointer(p)) {
    if (!s) return undefined
    s = resolveType(s).type === 'array' ? s.items : s.properties?.[t]
  }
  return s
}

/** Display a value in a diff / summary. */
export function displayValue(v: unknown, s?: JSONSchema): string {
  if (v === undefined || v === null || v === '') return 'Not set'
  if (s?.['x-secret'] || s?.writeOnly) return '••••••'
  if (typeof v === 'boolean') return v ? 'On' : 'Off'
  if (s?.enum) {
    const i = s.enum.findIndex((e) => deepEqual(e, v))
    if (i >= 0) return enumLabel(s, v, i)
  }
  if (Array.isArray(v)) return v.length === 0 ? 'Empty list' : v.map((x) => (typeof x === 'object' ? JSON.stringify(x) : String(x))).join(', ')
  if (typeof v === 'object') return JSON.stringify(v)
  if (typeof v === 'number') return v.toLocaleString('en-US', { maximumFractionDigits: 8 })
  return String(v)
}
