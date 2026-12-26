import { useEffect, useEffectEvent, useId, type FormEvent, type ReactNode } from 'react'
import { TriangleAlert } from 'lucide-react'
import { cn } from '../lib/cn'
import { Button } from '../components/Button'
import { DiffPreview } from './DiffPreview'
import { renderedPointers, useSchemaForm, type FieldErrorLike, type SchemaFormApi } from './useSchemaForm'
import {
  isStructuredObject,
  mapValueSchema,
  orderedProperties,
  prune,
  type Change,
  type Errors,
  type JSONSchema,
  type Pointer,
} from './schema'
import { type Ctx, ObjectFields, SchemaNode, fieldDomId } from './SchemaNodes'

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
