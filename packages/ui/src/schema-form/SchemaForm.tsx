import { useEffect, useEffectEvent, useId, useState, type FormEvent, type ReactNode } from 'react'
import { Eye, EyeOff, Plus, RotateCcw, Trash2, TriangleAlert, X } from 'lucide-react'
import { cn } from '../lib/cn'
import { Button } from '../components/Button'
import { Badge } from '../components/Badge'
import { Checkbox, Field, Input, Select, Switch, Textarea } from '../components/form'
import { DiffPreview } from './DiffPreview'
import { TagInput, type TagValue } from './TagInput'
import { renderedPointers, useSchemaForm, type FieldErrorLike, type SchemaFormApi } from './useSchemaForm'
import {
  applyDefaults,
  deepEqual,
  displayValue,
  enumLabel,
  humanize,
  isPlainObject,
  isPrimitiveSchema,
  isStructuredObject,
  joinPointer,
  keyProblem,
  mapValueSchema,
  orderedProperties,
  prune,
  resolveType,
  type Change,
  type Errors,
  type JSONSchema,
  type Pointer,
} from './schema'

// ───────────────────────────── helpers ─────────────────────────────

const BENGALI_DIGIT = /[০-৯]/g
/** "1,234.5" / "১২৩" → number; null when it is not a number. */
export function parseNumberInput(raw: string): number | null {
  const s = raw.replace(BENGALI_DIGIT, (d) => String(d.charCodeAt(0) - 0x09e6)).replace(/[,\s_]/g, '')
  if (!/^[-+]?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$/.test(s)) return null
  const n = Number(s)
  return Number.isFinite(n) ? n : null
}

function fieldDomId(base: string, p: Pointer): string {
  return `${base}-f${p.replace(/[^A-Za-z0-9_-]/g, (c) => (c === '/' ? '.' : `_${c.charCodeAt(0).toString(16)}`))}`
}

interface Ctx {
  form: SchemaFormApi
  base: string
  readOnly: boolean
}

interface NodeProps {
  ctx: Ctx
  schema: JSONSchema
  pointer: Pointer
  name: string
  required: boolean
  /** Nested depth (0 = root properties). */
  depth: number
  /**
   * A map entry: clearing its control leaves the key with no value (null, "Required") instead of deleting it, so the
   * row does not vanish while the operator retypes it. Remove deletes the key.
   */
  keepKey?: boolean
}

/** The context for a node's children: a read-only object, list or map makes everything inside it read-only. */
function innerCtx(ctx: Ctx, schema: JSONSchema): Ctx {
  return schema.readOnly === true && !ctx.readOnly ? { ...ctx, readOnly: true } : ctx
}

function titleOf(schema: JSONSchema, name: string): string {
  return schema.title ?? (name ? humanize(name) : 'Value')
}

function DefaultAside({ ctx, schema, pointer }: { ctx: Ctx; schema: JSONSchema; pointer: Pointer }) {
  if (schema.default === undefined || ctx.readOnly || schema.readOnly) return null
  const current = ctx.form.get(pointer)
  if (current === undefined || deepEqual(current, schema.default)) return null
  return (
    <button
      type="button"
      onClick={() => {
        ctx.form.set(pointer, structuredClone(schema.default))
        ctx.form.touch(pointer)
      }}
      className="inline-flex items-center gap-1 rounded-xs text-xs text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
      title={`Default: ${displayValue(schema.default, schema)}`}
    >
      <RotateCcw className="size-3" aria-hidden="true" />
      Use default
    </button>
  )
}

function helpFor(schema: JSONSchema): ReactNode {
  const bits: string[] = []
  const { type } = resolveType(schema)
  if (type === 'number' || type === 'integer') {
    const lo = schema.minimum ?? schema.exclusiveMinimum
    const hi = schema.maximum ?? schema.exclusiveMaximum
    if (lo !== undefined && hi !== undefined) bits.push(`${lo.toLocaleString('en-US')}–${hi.toLocaleString('en-US')}`)
    else if (lo !== undefined) bits.push(`At least ${lo.toLocaleString('en-US')}`)
    else if (hi !== undefined) bits.push(`At most ${hi.toLocaleString('en-US')}`)
  }
  if (schema.default !== undefined && type !== 'boolean' && type !== 'object') bits.push(`Default ${displayValue(schema.default, schema)}`)
  const meta = bits.join('. ')
  if (!schema.description && !meta) return undefined
  return (
    <>
      {schema.description}
      {schema.description && meta ? ' ' : null}
      {meta ? <span className="text-fg-faint">{meta}.</span> : null}
    </>
  )
}

function LabelText({ schema, name }: { schema: JSONSchema; name: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      {titleOf(schema, name)}
      {schema.deprecated ? <Badge tone="degraded">Deprecated</Badge> : null}
    </span>
  )
}

// ───────────────────────────── controls ─────────────────────────────

function NumberControl({
  value,
  onChange,
  onBlur,
  integer,
  unit,
  placeholder,
  disabled,
  min,
  max,
}: {
  value: unknown
  onChange: (v: unknown) => void
  onBlur: () => void
  integer: boolean
  unit?: string
  placeholder?: string
  disabled?: boolean
  min?: number
  max?: number
}) {
  const toDraft = (v: unknown) => (v === undefined || v === null ? '' : String(v))
  const [draft, setDraft] = useState(() => toDraft(value))
  const [seen, setSeen] = useState(value)
  // External change (reset, "use default"): adopt it unless it is what the draft already says.
  if (!Object.is(seen, value)) {
    setSeen(value)
    const parsed = parseNumberInput(draft)
    if (!(parsed !== null && parsed === value) && draft !== value) setDraft(toDraft(value))
  }
  return (
    <Input
      type="text"
      inputMode={integer ? 'numeric' : 'decimal'}
      autoComplete="off"
      value={draft}
      placeholder={placeholder}
      disabled={disabled}
      aria-valuemin={min}
      aria-valuemax={max}
      trailing={unit}
      className="max-w-60"
      onBlur={onBlur}
      onChange={(e) => {
        const raw = e.target.value
        setDraft(raw)
        const n = raw.trim() === '' ? undefined : (parseNumberInput(raw) ?? raw)
        setSeen(n)
        onChange(n)
      }}
    />
  )
}

function SecretControl(props: { value: string; onChange: (v: string) => void; onBlur: () => void; disabled?: boolean; placeholder?: string }) {
  const [shown, setShown] = useState(false)
  return (
    <Input
      type={shown ? 'text' : 'password'}
      autoComplete="new-password"
      spellCheck={false}
      value={props.value}
      disabled={props.disabled}
      placeholder={props.placeholder}
      onBlur={props.onBlur}
      onChange={(e) => props.onChange(e.target.value)}
      trailing={
        <button
          type="button"
          onClick={() => setShown((s) => !s)}
          aria-label={shown ? 'Hide value' : 'Show value'}
          className="inline-flex size-7 items-center justify-center rounded-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus [&_svg]:size-4"
        >
          {shown ? <EyeOff /> : <Eye />}
        </button>
      }
    />
  )
}

function JsonControl({ ctx, pointer, disabled }: { ctx: Ctx; pointer: Pointer; disabled?: boolean }) {
  const value = ctx.form.get(pointer)
  const [draft, setDraft] = useState(() => (value === undefined ? '' : JSON.stringify(value, null, 2)))
  return (
    <Textarea
      rows={5}
      spellCheck={false}
      disabled={disabled}
      value={draft}
      className="font-mono text-xs"
      onBlur={() => ctx.form.touch(pointer)}
      onChange={(e) => {
        const raw = e.target.value
        setDraft(raw)
        if (raw.trim() === '') {
          ctx.form.set(pointer, undefined)
          return
        }
        try {
          const parsed: unknown = JSON.parse(raw)
          ctx.form.set(pointer, parsed)
        } catch {
          ctx.form.setLocalError(pointer, 'Enter valid JSON')
        }
      }}
    />
  )
}

// ───────────────────────────── nodes ─────────────────────────────

function PrimitiveField({ ctx, schema, pointer, name, required, keepKey }: NodeProps) {
  const { form } = ctx
  const { type, nullable } = resolveType(schema)
  const value = form.get(pointer)
  const error = form.visibleError(pointer)
  const disabled = ctx.readOnly || schema.readOnly === true || schema.const !== undefined
  const id = fieldDomId(ctx.base, pointer)
  const touch = () => form.touch(pointer)
  const emptyValue = nullable || keepKey ? null : undefined
  const label = <LabelText schema={schema} name={name} />
  const placeholder = schema['x-placeholder'] ?? (schema.examples?.[0] !== undefined ? `e.g. ${String(schema.examples[0])}` : undefined)

  if (type === 'boolean') {
    return (
      <Field id={id} label={label} help={schema.description} error={error} inline disabled={disabled} labelAside={<DefaultAside ctx={ctx} schema={schema} pointer={pointer} />}>
        <Switch
          checked={value === true}
          disabled={disabled}
          onCheckedChange={(v) => {
            form.set(pointer, v)
            touch()
          }}
        />
      </Field>
    )
  }

  let control: ReactNode
  if (schema.enum) {
    const options = schema.enum.map((e, i) => ({ value: String(i), label: enumLabel(schema, e, i) }))
    const idx = schema.enum.findIndex((e) => deepEqual(e, value))
    control = (
      <Select
        options={options}
        value={idx >= 0 ? String(idx) : ''}
        placeholder={required && idx >= 0 ? undefined : required ? 'Choose…' : 'Not set'}
        disabled={disabled}
        className="max-w-sm"
        onBlur={touch}
        onChange={(e) => {
          const i = e.target.value === '' ? -1 : Number(e.target.value)
          form.set(pointer, i < 0 ? emptyValue : schema.enum?.[i])
          touch()
        }}
      />
    )
  } else if (type === 'number' || type === 'integer') {
    control = (
      <NumberControl
        value={value}
        integer={type === 'integer'}
        unit={schema['x-unit']}
        placeholder={placeholder ?? (schema.default !== undefined ? String(schema.default) : undefined)}
        disabled={disabled}
        min={schema.minimum}
        max={schema.maximum}
        onBlur={touch}
        onChange={(v) => form.set(pointer, v === undefined ? emptyValue : v)}
      />
    )
  } else {
    const str = typeof value === 'string' ? value : value === undefined || value === null ? '' : String(value)
    const onText = (v: string) => form.set(pointer, v === '' ? emptyValue : v)
    const widget = schema['x-widget']
    if (schema['x-secret'] || widget === 'password' || schema.writeOnly) {
      control = <SecretControl value={str} onChange={onText} onBlur={touch} disabled={disabled} placeholder={placeholder} />
    } else if (widget === 'textarea' || (schema.maxLength !== undefined && schema.maxLength > 200)) {
      control = <Textarea value={str} disabled={disabled} placeholder={placeholder} onBlur={touch} onChange={(e) => onText(e.target.value)} />
    } else {
      const inputType =
        schema.format === 'email' ? 'email' : schema.format === 'uri' || schema.format === 'url' ? 'url' : schema.format === 'date' ? 'date' : schema.format === 'time' ? 'time' : 'text'
      control = (
        <Input
          type={inputType}
          value={str}
          disabled={disabled}
          placeholder={placeholder ?? (schema.format === 'uri' || schema.format === 'url' ? 'https://' : undefined)}
          maxLength={schema.maxLength}
          spellCheck={schema.format ? false : undefined}
          autoComplete="off"
          className={schema.format === 'date' || schema.format === 'time' ? 'max-w-48' : schema.maxLength !== undefined && schema.maxLength <= 32 ? 'max-w-sm' : undefined}
          onBlur={touch}
          onChange={(e) => onText(e.target.value)}
        />
      )
    }
  }

  return (
    <Field
      id={id}
      label={label}
      help={helpFor(schema)}
      error={error}
      required={required}
      disabled={disabled}
      labelAside={<DefaultAside ctx={ctx} schema={schema} pointer={pointer} />}
    >
      {control}
    </Field>
  )
}

function ArrayField(props: NodeProps) {
  const { ctx, schema, pointer, name, required } = props
  const { form } = ctx
  const items = schema.items ?? {}
  const value = form.get(pointer)
  const list = Array.isArray(value) ? (value as TagValue[]) : undefined
  const error = form.visibleError(pointer)
  const disabled = ctx.readOnly || schema.readOnly === true
  const id = fieldDomId(ctx.base, pointer)
  const label = <LabelText schema={schema} name={name} />

  // Multi-select from a closed set → checkboxes.
  if (items.enum && items.enum.length > 0) {
    const selected = list ?? []
    return (
      <fieldset id={id} aria-describedby={error ? `${id}-error` : undefined} className="flex flex-col gap-2" disabled={disabled}>
        <legend className="mb-1.5 text-sm font-medium text-fg">
          {label}
          {required ? (
            <span className="ml-0.5 text-fg-subtle" aria-hidden="true">
              *
            </span>
          ) : null}
        </legend>
        {schema.description ? <p className="-mt-1 text-xs text-fg-subtle">{schema.description}</p> : null}
        <div className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
          {items.enum.map((opt, i) => {
            const on = selected.some((s) => deepEqual(s, opt))
            return (
              <Checkbox
                key={String(opt)}
                label={enumLabel(items, opt, i)}
                checked={on}
                onChange={() => {
                  const next = on ? selected.filter((s) => !deepEqual(s, opt)) : [...selected, opt as TagValue]
                  // keep the schema's option order so diffs stay stable
                  const ordered = (items.enum ?? []).filter((o) => next.some((n) => deepEqual(n, o))) as TagValue[]
                  form.set(pointer, ordered)
                  form.touch(pointer)
                }}
              />
            )
          })}
        </div>
        {error ? (
          <p id={`${id}-error`} role="alert" className="text-xs font-medium text-down">
            {error}
          </p>
        ) : null}
      </fieldset>
    )
  }

  if (isPrimitiveSchema(items)) {
    const t = resolveType(items).type
    const parse = (raw: string): TagValue => {
      if (t === 'number' || t === 'integer') return parseNumberInput(raw) ?? raw
      if (t === 'boolean') return raw === 'true' ? true : raw === 'false' ? false : raw
      return raw
    }
    return (
      <Field
        id={id}
        label={label}
        help={schema.description ?? (schema.maxItems ? `Up to ${schema.maxItems} items` : undefined)}
        error={error}
        required={required}
        disabled={disabled}
        labelAside={<DefaultAside ctx={ctx} schema={schema} pointer={pointer} />}
      >
        <TagInput
          value={list}
          parse={parse}
          disabled={disabled}
          placeholder={schema['x-placeholder'] ?? (t === 'string' && items.format === 'email' ? 'name@example.com, then Enter' : undefined)}
          onBlur={() => form.touch(pointer)}
          onChange={(next) => {
            form.set(pointer, next)
            form.touch(pointer)
          }}
        />
      </Field>
    )
  }

  // A list of objects with fields of their own (a plan catalogue): one fieldset per item.
  if (isStructuredObject(items)) return <ObjectListField {...props} />

  return <JsonField {...{ ctx, schema, pointer, name, required, depth: 0 }} />
}

/** The value a new list item or map entry starts from: its defaults, an empty object, or no value yet (null). */
function emptyEntry(s: JSONSchema): unknown {
  if (s.default !== undefined) return structuredClone(s.default)
  const { type } = resolveType(s)
  if (type === 'object') return applyDefaults(s, {}) ?? {}
  if (type === 'array') return []
  if (type === 'boolean') return false
  return null
}

/** "Item 2: Growth": the item's number, plus its name or code when it has one. */
function itemLabel(items: JSONSchema, item: unknown, i: number): string {
  const head = `${items.title ?? 'Item'} ${i + 1}`
  const o = isPlainObject(item) ? item : {}
  const tag = ['name', 'title', 'code', 'id', 'key'].map((k) => o[k]).find((v): v is string => typeof v === 'string' && v.trim() !== '')
  return tag ? `${head}: ${tag}` : head
}

/** A list of objects (BUG-0455: was one JSON textarea): one fieldset per item, Remove on each, Add at the end. */
function ObjectListField({ ctx, schema, pointer, name, required, depth }: NodeProps) {
  const { form } = ctx
  const items = schema.items as JSONSchema
  const value = form.get(pointer)
  const list: unknown[] = Array.isArray(value) ? value : []
  const error = form.visibleError(pointer)
  const disabled = ctx.readOnly || schema.readOnly === true
  const id = fieldDomId(ctx.base, pointer)
  const canAdd = !disabled && (schema.maxItems === undefined || list.length < schema.maxItems)
  const canRemove = !disabled && (schema.minItems === undefined || list.length > schema.minItems)
  // Items are keyed by position: a removal remounts them all so no control keeps the draft of the item it replaced.
  const [generation, setGeneration] = useState(0)
  return (
    <fieldset id={id} aria-describedby={error ? `${id}-error` : undefined} className="flex min-w-0 flex-col gap-4">
      <legend className="mb-1 flex flex-col gap-0.5">
        <span className="font-display text-[15px] font-medium leading-6 text-fg">
          {titleOf(schema, name)}
          {required ? (
            <span className="ml-0.5 text-fg-subtle" aria-hidden="true">
              *
            </span>
          ) : null}
        </span>
        {schema.description ? <span className="text-sm text-fg-muted">{schema.description}</span> : null}
      </legend>
      {error ? (
        <p id={`${id}-error`} role="alert" className="text-xs font-medium text-down">
          {error}
        </p>
      ) : null}
      {list.length === 0 ? <p className="text-sm text-fg-subtle">No items yet.</p> : null}
      {list.map((item, i) => {
        const p = joinPointer(pointer, i)
        const label = itemLabel(items, item, i)
        const itemError = form.visibleError(p)
        // The id lets a submit with an item-level error ("Unknown field") focus the item's first control.
        const itemId = fieldDomId(ctx.base, p)
        return (
          <fieldset
            key={`${generation}-${i}`}
            id={itemId}
            aria-describedby={itemError ? `${itemId}-error` : undefined}
            className="flex min-w-0 flex-col gap-4 rounded-lg border border-line px-4 pb-4 pt-2 sm:px-5"
          >
            <legend className="px-1 text-sm font-medium text-fg">{label}</legend>
            {itemError ? (
              <p id={`${itemId}-error`} role="alert" className="text-xs font-medium text-down">
                {itemError}
              </p>
            ) : null}
            <ObjectFields ctx={innerCtx(ctx, schema)} schema={items} pointer={p} depth={depth + 1} />
            {canRemove ? (
              <div className="flex justify-end">
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Trash2 aria-hidden="true" />}
                  aria-label={`Remove ${label}`}
                  onClick={() => {
                    setGeneration((g) => g + 1)
                    // Sets the whole list: the items after it move up, so their server errors no longer apply.
                    form.set(pointer, list.filter((_, j) => j !== i))
                    form.touch(pointer)
                  }}
                >
                  Remove
                </Button>
              </div>
            ) : null}
          </fieldset>
        )
      })}
      {canAdd ? (
        <div>
          <Button
            size="sm"
            icon={<Plus aria-hidden="true" />}
            onClick={() => {
              // Appended by index, not by setting the list: the items already there keep their server errors (the list's
              // own error, e.g. too few plans, clears).
              if (Array.isArray(value)) form.set(joinPointer(pointer, list.length), emptyEntry(items))
              else form.set(pointer, [emptyEntry(items)])
              form.touch(pointer)
            }}
          >
            Add {items.title ? items.title.toLowerCase() : 'item'}
          </Button>
        </div>
      ) : null}
    </fieldset>
  )
}

/**
 * A map's entries (an object whose keys are data: prices per currency, limits per meter; BUG-0455: was JSON): one row
 * per key drawn with the shared value schema and labelled with the key as typed, Remove on each, and an Add row whose
 * key is checked against propertyNames, min/maxProperties and the keys already there.
 */
function MapEntries({ ctx, schema, pointer, title, depth }: { ctx: Ctx; schema: JSONSchema; pointer: Pointer; title: string; depth: number }) {
  const { form } = ctx
  const entry = mapValueSchema(schema) as JSONSchema
  const value = form.get(pointer)
  const obj = isPlainObject(value) ? value : {}
  const named = schema.properties ?? {}
  const present = Object.keys(obj).filter((k) => obj[k] !== undefined)
  const keys = present.filter((k) => !(k in named))
  const disabled = ctx.readOnly || schema.readOnly === true || entry.readOnly === true
  const canAdd = !disabled && (schema.maxProperties === undefined || present.length < schema.maxProperties)
  const canRemove = !disabled && (schema.minProperties === undefined || present.length > schema.minProperties)
  const [draft, setDraft] = useState('')
  const [keyError, setKeyError] = useState<string | null>(null)
  const addId = fieldDomId(ctx.base, `${pointer}/+`)
  // A one-control entry keeps its Remove button beside the control; a fieldset entry has it beside its legend.
  const primitive = isPrimitiveSchema(entry)
  const add = () => {
    const k = draft.trim()
    const problem = k === '' ? 'Enter a key' : k in obj || k in named ? `“${k}” is already there` : keyProblem(schema, k)
    if (problem) {
      setKeyError(problem)
      return
    }
    // Set by key, not by setting the map: the map's own server error clears, the other entries keep theirs.
    form.set(joinPointer(pointer, k), emptyEntry(entry))
    form.touch(pointer)
    setDraft('')
    setKeyError(null)
  }
  return (
    <div className="flex flex-col gap-4">
      {keys.length === 0 ? <p className="text-sm text-fg-subtle">No entries yet.</p> : null}
      {keys.map((k) => (
        <div key={k} className="flex items-start gap-2">
          <div className={cn('min-w-0', !primitive && 'flex-1')}>
            <SchemaNode ctx={innerCtx(ctx, schema)} schema={{ ...entry, title: k }} pointer={joinPointer(pointer, k)} name={k} required={false} depth={depth + 1} keepKey />
          </div>
          {canRemove ? (
            <Button
              size="sm"
              variant="ghost"
              icon={<X aria-hidden="true" />}
              aria-label={`Remove ${k}`}
              title={`Remove ${k}`}
              className={primitive ? 'mt-7' : undefined}
              onClick={() => {
                // Drops the server errors inside this entry and the map's own, never another entry's.
                form.set(joinPointer(pointer, k), undefined)
                form.touch(pointer)
              }}
            />
          ) : null}
        </div>
      ))}
      {canAdd ? (
        <Field id={addId} label={`Add to ${title}`} error={keyError ?? undefined}>
          <div className="flex flex-wrap gap-2">
            <Input
              value={draft}
              autoComplete="off"
              spellCheck={false}
              placeholder={keys[0] ? `e.g. ${keys[0]}` : 'Key'}
              className="max-w-48"
              onChange={(e) => {
                setDraft(e.target.value)
                setKeyError(null)
              }}
              onKeyDown={(e) => {
                if (e.key !== 'Enter') return
                e.preventDefault() // never submit the form from here
                add()
              }}
            />
            <Button size="md" icon={<Plus aria-hidden="true" />} onClick={add}>
              Add
            </Button>
          </div>
        </Field>
      ) : null}
    </div>
  )
}

function JsonField({ ctx, schema, pointer, name, required }: NodeProps) {
  const id = fieldDomId(ctx.base, pointer)
  return (
    <Field
      id={id}
      label={<LabelText schema={schema} name={name} />}
      help={schema.description ?? 'Edited as JSON.'}
      error={ctx.form.visibleError(pointer)}
      required={required}
      disabled={ctx.readOnly || schema.readOnly === true}
    >
      <JsonControl ctx={ctx} pointer={pointer} disabled={ctx.readOnly || schema.readOnly === true} />
    </Field>
  )
}

function ObjectFields({ ctx, schema, pointer, depth, title }: { ctx: Ctx; schema: JSONSchema; pointer: Pointer; depth: number; title?: string }) {
  const required = new Set(schema.required ?? [])
  const props = orderedProperties(schema).filter(([, ps]) => !ps.writeOnly || ps['x-secret'])
  return (
    <div className={cn('flex flex-col', depth === 0 ? 'gap-6' : 'gap-5')}>
      {props.map(([key, ps]) => (
        <SchemaNode key={key} ctx={ctx} schema={ps} pointer={joinPointer(pointer, key)} name={key} required={required.has(key)} depth={depth + 1} />
      ))}
      {mapValueSchema(schema) ? <MapEntries ctx={ctx} schema={schema} pointer={pointer} title={title ?? titleOf(schema, '')} depth={depth} /> : null}
    </div>
  )
}

function SchemaNode(props: NodeProps) {
  const { ctx, schema, pointer, name, depth } = props
  const { type } = resolveType(schema)
  if (isStructuredObject(schema)) {
    const error = ctx.form.visibleError(pointer)
    // The id lets a submit with an error on the object or map itself ("Add at least 1 entry") focus its first control.
    const id = fieldDomId(ctx.base, pointer)
    return (
      <fieldset id={id} aria-describedby={error ? `${id}-error` : undefined} className="flex min-w-0 flex-col gap-4">
        <legend className="mb-1 flex flex-col gap-0.5">
          <span className="font-display text-[15px] font-medium leading-6 text-fg">{titleOf(schema, name)}</span>
          {schema.description ? <span className="text-sm text-fg-muted">{schema.description}</span> : null}
        </legend>
        {error ? (
          <p id={`${id}-error`} role="alert" className="text-xs font-medium text-down">
            {error}
          </p>
        ) : null}
        <div className="border-l-2 border-line pl-4 sm:pl-5">
          <ObjectFields ctx={innerCtx(ctx, schema)} schema={schema} pointer={pointer} depth={depth} title={titleOf(schema, name)} />
        </div>
      </fieldset>
    )
  }
  if (type === 'array') return <ArrayField {...props} />
  if (type === 'string' || type === 'number' || type === 'integer' || type === 'boolean') return <PrimitiveField {...props} />
  return <JsonField {...props} />
}

// ───────────────────────────── form ─────────────────────────────

export interface SchemaFormSubmit {
  /** The full value with empty strings/undefined pruned. */
  value: unknown
  /** What changed against the initial value. */
  changes: Change[]
}

export interface SchemaFieldsProps {
  form: SchemaFormApi
  readOnly?: boolean
  className?: string
  /** DOM id prefix (defaults to a generated id). */
  idBase?: string
}

/** Just the fields for a form state from useSchemaForm — compose your own <form> and footer. */
export function SchemaFields({ form, readOnly = false, className, idBase }: SchemaFieldsProps) {
  const auto = useId()
  const ctx: Ctx = { form, base: idBase ?? `sf${auto.replace(/[^A-Za-z0-9]/g, '')}`, readOnly }
  const schema = form.schema
  const rootError = form.visibleError('')
  return (
    // Remount on reset so controls holding a local draft (numbers, JSON) start over.
    <div key={form.generation} className={cn('flex flex-col gap-6', className)}>
      {rootError ? (
        <p role="alert" className="flex items-start gap-2 rounded-md bg-down/10 px-3 py-2 text-sm text-down">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          {rootError}
        </p>
      ) : null}
      {isStructuredObject(schema) ? (
        orderedProperties(schema).length === 0 && !mapValueSchema(schema) ? (
          <p className="text-sm text-fg-subtle">Nothing to configure.</p>
        ) : (
          <ObjectFields ctx={ctx} schema={schema} pointer="" depth={0} />
        )
      ) : (
        <SchemaNode ctx={ctx} schema={schema} pointer="" name="" required depth={0} />
      )}
    </div>
  )
}

export interface SchemaFormProps {
  schema: JSONSchema
  /** Saved value; schema defaults fill the gaps. Change `key` to load a different value. */
  initialValue?: unknown
  /** Errors from the API: RFC 9457 `errors[]` or a JSON-pointer map. */
  serverErrors?: Errors | readonly FieldErrorLike[]
  onSubmit?: (result: SchemaFormSubmit) => void | Promise<void>
  onChange?: (value: unknown, changes: Change[]) => void
  /** Say what happens: "Save settings", "Run backfill". Default "Save changes". */
  submitLabel?: string
  submitting?: boolean
  /** Disable submit until something changed. Default true (settings); set false for action inputs. */
  requireChanges?: boolean
  /** Show the before/after table under the fields while there are unsaved changes. Default true. */
  showDiff?: boolean
  readOnly?: boolean
  /** Extra footer content left of the buttons. */
  footerStart?: ReactNode
  submitVariant?: 'primary' | 'accent' | 'danger'
  className?: string
  id?: string
}

/**
 * Editable form generated from a JSON Schema (module settings, action inputs).
 * Validates client-side as the operator types (shown after blur or a submit attempt),
 * maps server field errors back onto fields, and previews the diff before saving.
 */
export function SchemaForm({
  schema,
  initialValue,
  serverErrors,
  onSubmit,
  onChange,
  submitLabel = 'Save changes',
  submitting = false,
  requireChanges = true,
  showDiff = true,
  readOnly = false,
  footerStart,
  submitVariant = 'primary',
  className,
  id,
}: SchemaFormProps) {
  const form = useSchemaForm({ schema, initialValue, serverErrors })
  const auto = useId()
  const idBase = `sf${(id ?? auto).replace(/[^A-Za-z0-9]/g, '')}`
  const notify = useEffectEvent((value: unknown, changes: Change[]) => onChange?.(value, changes))
  const { value: currentValue, changes: currentChanges } = form
  // Fires on mount with the defaults-applied value, then after every edit or reset.
  useEffect(() => {
    notify(currentValue, currentChanges)
  }, [currentValue, currentChanges])

  async function handleSubmit(e: FormEvent) {
    e.preventDefault()
    if (readOnly || submitting) return
    if (!form.attemptSubmit()) {
      const first = Object.keys(form.errors).sort(byDocumentOrder(schema, form.value))[0]
      if (first !== undefined) focusField(idBase, first)
      return
    }
    await onSubmit?.({ value: prune(form.value), changes: form.changes })
  }

  const blocked = requireChanges && !form.dirty
  const errorCount = Object.keys(form.errors).length
  return (
    <form id={id} noValidate onSubmit={handleSubmit} className={cn('flex flex-col gap-6', className)}>
      <SchemaFields form={form} readOnly={readOnly} idBase={idBase} />
      {showDiff && form.dirty && !readOnly ? (
        <section aria-label="Unsaved changes" className="flex flex-col gap-2">
          <h4 className="text-sm font-medium text-fg">
            {form.changes.length} unsaved change{form.changes.length === 1 ? '' : 's'}
          </h4>
          <DiffPreview schema={schema} changes={form.changes} />
        </section>
      ) : null}
      {readOnly ? null : (
        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line pt-4">
          <div className="mr-auto min-w-0 text-sm text-fg-subtle">
            {form.submitted && errorCount > 0 ? (
              <span className="text-down">
                Fix {errorCount} field{errorCount === 1 ? '' : 's'} to continue
              </span>
            ) : (
              footerStart
            )}
          </div>
          {form.dirty ? (
            <Button variant="ghost" onClick={form.reset} disabled={submitting}>
              Discard
            </Button>
          ) : null}
          <Button type="submit" variant={submitVariant} loading={submitting} disabled={blocked}>
            {submitLabel}
          </Button>
        </div>
      )}
    </form>
  )
}

function byDocumentOrder(schema: JSONSchema, value: unknown) {
  // Order pointers as fields appear (list items and map entries included).
  const order = new Map([...renderedPointers(schema, value)].map((p, i) => [p, i]))
  return (a: Pointer, b: Pointer) => (order.get(a) ?? 1e9) - (order.get(b) ?? 1e9)
}

function focusField(idBase: string, p: Pointer) {
  if (typeof document === 'undefined') return
  const el = document.getElementById(fieldDomId(idBase, p))
  if (!el) return
  // Fieldsets (checkbox groups) are not focusable themselves: focus their first control.
  const target = el.matches('input,select,textarea,button') ? el : el.querySelector<HTMLElement>('input,select,textarea,button')
  target?.focus()
}
