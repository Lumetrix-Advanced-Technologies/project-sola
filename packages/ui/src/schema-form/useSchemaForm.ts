import { useCallback, useMemo, useState } from 'react'
import {
  applyDefaults,
  diffValues,
  getAt,
  isPlainObject,
  isStructuredObject,
  joinPointer,
  labelParts,
  mapValueSchema,
  orderedProperties,
  resolveType,
  setAt,
  splitPointer,
  validate,
  type Change,
  type Errors,
  type JSONSchema,
  type Pointer,
} from './schema'

/** A field-error entry as returned by owletly-core in RFC 9457 `errors[]` ({field: "courier.retries", message}). */
export interface FieldErrorLike {
  field: string
  message: string
  code?: string
}

/**
 * Convert API field errors ("courier.retries", "tags.2", "$" = root) or JSON pointers into a pointer map.
 * owletly-core's jsonschemax flattens instance locations with dots; RFC 6901 pointers pass through.
 */
export function fieldErrorsToPointers(fields: readonly FieldErrorLike[] | undefined): Errors {
  const out: Errors = {}
  for (const f of fields ?? []) {
    let p: Pointer
    if (f.field === '$' || f.field === '') p = ''
    else if (f.field.startsWith('/')) p = f.field
    else p = f.field.split('.').reduce<Pointer>((acc, t) => joinPointer(acc, t), '')
    if (!(p in out)) out[p] = f.message
  }
  return out
}

/**
 * Every pointer the renderer draws a field (or fieldset) for, in document order. With the value it also covers what
 * the value holds: the items of a list of objects ("/plans/1/…") and the entries of a map ("/prices/BDT/…"). Items of
 * a list of primitives render inside their list (a tag input).
 */
export function renderedPointers(schema: JSONSchema, value?: unknown, base: Pointer = '', out: Set<Pointer> = new Set()): Set<Pointer> {
  out.add(base)
  const { type } = resolveType(schema)
  if (type === 'object') {
    const obj = isPlainObject(value) ? value : undefined
    for (const [k, ps] of orderedProperties(schema)) renderedPointers(ps, obj?.[k], joinPointer(base, k), out)
    const entry = mapValueSchema(schema)
    if (entry && obj) for (const k of Object.keys(obj)) if (!(k in (schema.properties ?? {})) && obj[k] !== undefined) renderedPointers(entry, obj[k], joinPointer(base, k), out)
  } else if (type === 'array' && isStructuredObject(schema.items) && Array.isArray(value)) {
    value.forEach((item, i) => renderedPointers(schema.items as JSONSchema, item, joinPointer(base, i), out))
  }
  return out
}

/**
 * Re-key errors onto the nearest pointer that has a visible field ("/tags/2" → "/tags"). A field's own error wins over
 * one folded up from below it. A folded message keeps the path it came from, so it still says where:
 * "#2 › Prices › BDT › Amount minor: minimum: got -5, want 0" (labels from `schema` when given, else the raw tokens).
 */
export function attachErrors(errors: Errors, rendered: Set<Pointer>, schema?: JSONSchema): Errors {
  const out: Errors = {}
  for (const [p, msg] of Object.entries(errors)) if (rendered.has(p) && !(p in out)) out[p] = msg
  for (const [p, msg] of Object.entries(errors)) {
    if (rendered.has(p)) continue
    const all = splitPointer(p)
    let tokens = all
    while (tokens.length > 0 && !rendered.has(toPointer(tokens))) tokens = tokens.slice(0, -1)
    const target = toPointer(tokens)
    if (target in out) continue
    const rest = (schema ? labelParts(schema, p) : all).slice(tokens.length)
    out[target] = rest.length ? `${rest.join(' › ')}: ${msg}` : msg
  }
  return out
}

function toPointer(tokens: readonly string[]): Pointer {
  return tokens.reduce<Pointer>((acc, t) => joinPointer(acc, t), '')
}

export interface UseSchemaFormOptions {
  schema: JSONSchema
  /** Saved value. Schema defaults fill the gaps; the result is the baseline for the diff. Remount (key) to reset. */
  initialValue?: unknown
  /**
   * Errors from the server (pointer map or RFC 9457 field list). A server error clears once the value it is about
   * changes: its field, a list or object holding it, or (for a list's or object's own error) anything inside it is set.
   */
  serverErrors?: Errors | readonly FieldErrorLike[]
}

export interface SchemaFormApi {
  schema: JSONSchema
  value: unknown
  /** initialValue with defaults applied — what the diff compares against. */
  base: unknown
  changes: Change[]
  dirty: boolean
  /** All current errors (client validation, local parse errors, uncleared server errors), keyed by rendered pointer. */
  errors: Errors
  valid: boolean
  submitted: boolean
  /** Increments on reset (renderers key on it to drop local drafts). */
  generation: number
  get: (p: Pointer) => unknown
  set: (p: Pointer, v: unknown) => void
  touch: (p: Pointer) => void
  /** The error to show for a field now (after blur or a submit attempt; server errors always). */
  visibleError: (p: Pointer) => string | undefined
  /** Report a control-local problem the value cannot carry (e.g. JSON that does not parse). */
  setLocalError: (p: Pointer, message: string | null) => void
  /** Mark the form as submitted (reveals every error). Returns whether it is valid. */
  attemptSubmit: () => boolean
  reset: () => void
}

function toPointerMap(e: UseSchemaFormOptions['serverErrors']): Errors {
  if (!e) return {}
  return Array.isArray(e) ? fieldErrorsToPointers(e as readonly FieldErrorLike[]) : (e as Errors)
}

export function useSchemaForm({ schema, initialValue, serverErrors }: UseSchemaFormOptions): SchemaFormApi {
  // Objects start from {} so the diff reports per-field changes instead of one root "added".
  const [base] = useState(() => applyDefaults(schema, initialValue) ?? (resolveType(schema).type === 'object' ? {} : undefined))
  const [value, setValue] = useState<unknown>(base)
  const [touched, setTouched] = useState<ReadonlySet<Pointer>>(() => new Set())
  const [submitted, setSubmitted] = useState(false)
  const [generation, setGeneration] = useState(0)
  const [localErrors, setLocalErrors] = useState<Errors>({})
  // Server errors stay until the value they are about is set; a new serverErrors prop resets that (BUG-0455). Setting a
  // value replaces everything below it: removing a list item drops the errors of the items after it, whose positions no
  // longer match what the server saw, and removing a map entry drops the errors inside it. It also changes every list
  // or object holding it, so their own errors clear ("a rate for AUD is required" on a map, once AUD is added), while
  // their other items and entries keep theirs.
  const [serverSrc, setServerSrc] = useState(serverErrors)
  const [cleared, setCleared] = useState<ReadonlySet<Pointer>>(() => new Set())
  if (serverSrc !== serverErrors) {
    setServerSrc(serverErrors)
    setCleared(new Set())
  }
  const isCleared = useCallback(
    (p: Pointer) => [...cleared].some((c) => p === c || p.startsWith(`${c}/`) || c.startsWith(`${p}/`)),
    [cleared],
  )

  // Value-aware: a list's items and a map's entries have fields of their own, so their errors land there.
  const rendered = useMemo(() => renderedPointers(schema, value), [schema, value])
  // Cleared is decided on the pointer the server sent, before the error is attached: the field it is shown on depends on
  // the value, so a removed entry's error would otherwise move up onto its map and hold the save.
  const server = useMemo(() => {
    const open: Errors = {}
    for (const [p, m] of Object.entries(toPointerMap(serverErrors))) if (!isCleared(p)) open[p] = m
    return attachErrors(open, rendered, schema)
  }, [serverErrors, isCleared, rendered, schema])
  const clientErrors = useMemo(() => attachErrors(validate(schema, value), rendered, schema), [schema, value, rendered])
  const errors = useMemo(() => {
    const out: Errors = { ...clientErrors }
    for (const [p, m] of Object.entries(attachErrors(localErrors, rendered, schema))) out[p] = m
    for (const [p, m] of Object.entries(server)) if (!(p in out)) out[p] = m
    return out
  }, [clientErrors, localErrors, server, rendered, schema])
  const changes = useMemo(() => diffValues(base, value), [base, value])

  const set = useCallback((p: Pointer, v: unknown) => {
    setValue((cur: unknown) => setAt(cur, p, v))
    setCleared((c) => (c.has(p) ? c : new Set(c).add(p)))
    setLocalErrors((le) => {
      if (!(p in le)) return le
      const next = { ...le }
      delete next[p]
      return next
    })
  }, [])
  const touch = useCallback((p: Pointer) => setTouched((t) => (t.has(p) ? t : new Set(t).add(p))), [])
  const setLocalError = useCallback((p: Pointer, message: string | null) => {
    setLocalErrors((le) => {
      if (message === null) {
        if (!(p in le)) return le
        const next = { ...le }
        delete next[p]
        return next
      }
      return le[p] === message ? le : { ...le, [p]: message }
    })
  }, [])

  const valid = Object.keys(errors).length === 0
  return {
    schema,
    value,
    base,
    changes,
    dirty: changes.length > 0,
    errors,
    valid,
    submitted,
    generation,
    get: (p) => getAt(value, p),
    set,
    touch,
    visibleError: (p) => {
      const msg = errors[p]
      if (msg === undefined) return undefined
      if (submitted || touched.has(p) || p in server || p in localErrors) return msg
      return undefined
    },
    setLocalError,
    attemptSubmit: () => {
      setSubmitted(true)
      return valid
    },
    reset: () => {
      setValue(base)
      setTouched(new Set())
      setSubmitted(false)
      setLocalErrors({})
      setGeneration((g) => g + 1)
    },
  }
}
