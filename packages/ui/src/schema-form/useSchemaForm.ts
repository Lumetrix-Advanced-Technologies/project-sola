import { useCallback, useMemo, useState } from 'react'
import {
  applyDefaults,
  diffValues,
  getAt,
  joinPointer,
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

/** Every pointer the renderer draws a field (or fieldset) for. Array items render inside their list. */
export function renderedPointers(schema: JSONSchema, base: Pointer = '', out: Set<Pointer> = new Set()): Set<Pointer> {
  out.add(base)
  if (resolveType(schema).type === 'object') {
    for (const [k, ps] of orderedProperties(schema)) renderedPointers(ps, joinPointer(base, k), out)
  }
  return out
}

/** Re-key errors onto the nearest pointer that has a visible field ("/tags/2" → "/tags"). */
export function attachErrors(errors: Errors, rendered: Set<Pointer>): Errors {
  const out: Errors = {}
  for (const [p, msg] of Object.entries(errors)) {
    let tokens = splitPointer(p)
    let target = p
    while (!rendered.has(target) && tokens.length > 0) {
      tokens = tokens.slice(0, -1)
      target = tokens.reduce<Pointer>((acc, t) => joinPointer(acc, t), '')
    }
    if (!(target in out)) out[target] = msg
  }
  return out
}

export interface UseSchemaFormOptions {
  schema: JSONSchema
  /** Saved value. Schema defaults fill the gaps; the result is the baseline for the diff. Remount (key) to reset. */
  initialValue?: unknown
  /** Errors from the server (pointer map or RFC 9457 field list). A field's server error clears once it is edited. */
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
  // Server errors stay until the field they belong to is edited; a new serverErrors prop resets that.
  const [serverSrc, setServerSrc] = useState(serverErrors)
  const [cleared, setCleared] = useState<ReadonlySet<Pointer>>(() => new Set())
  if (serverSrc !== serverErrors) {
    setServerSrc(serverErrors)
    setCleared(new Set())
  }

  const rendered = useMemo(() => renderedPointers(schema), [schema])
  const server = useMemo(() => attachErrors(toPointerMap(serverErrors), rendered), [serverErrors, rendered])
  const clientErrors = useMemo(() => attachErrors(validate(schema, value), rendered), [schema, value, rendered])
  const errors = useMemo(() => {
    const out: Errors = { ...clientErrors }
    for (const [p, m] of Object.entries(attachErrors(localErrors, rendered))) out[p] = m
    for (const [p, m] of Object.entries(server)) if (!cleared.has(p) && !(p in out)) out[p] = m
    return out
  }, [clientErrors, localErrors, server, cleared, rendered])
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
      if (submitted || touched.has(p) || (p in server && !cleared.has(p)) || p in localErrors) return msg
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
