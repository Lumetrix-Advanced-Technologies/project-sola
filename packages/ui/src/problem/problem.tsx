import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { API_UNREACHABLE_CROSS_ORIGIN, ProblemError, type FieldError } from '@owletly/sdk'
import { Button } from '../components/Button'
import { cn } from '../lib/cn'

/**
 * The console's problem kit (kb/architecture/compaction.md §8.6): what every module's `problem.tsx` shared. A module
 * keeps its own words (the code → sentence map and the order its `problemMessage` checks them in) and builds its
 * `<ProblemNotice>` here.
 */

/** Server messages are lower-case fragments ("enter a Bangladesh mobile number…"): show them as sentences. */
export function sentence(s: string): string
export function sentence(s: string | undefined): string | undefined
export function sentence(s: string | undefined): string | undefined {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** "shipping_address.district" → "Shipping address district"; "featured[0].code" → "Featured 0 code". */
export function fieldLabel(field: string): string {
  const s = field
    .replace(/\[(\d+)\]/g, ' $1')
    .replace(/[._]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return sentence(s)
}

/** Field-error lookup for forms: each path exactly first, then the first error under one (`path.…` or `path[…`). */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  const keys = Object.keys(map)
  const key = fields.find((f) => map[f]) ?? fields.map((f) => keys.find((k) => k.startsWith(`${f}.`) || k.startsWith(`${f}[`))).find(Boolean)
  return key ? sentence(map[key]) : undefined
}

/** A 404: retrying cannot help, so screens offer a way back instead. */
export const isNotFound = (error: unknown): boolean => error instanceof ProblemError && error.status === 404

/** How a module words its problems in `<ProblemNotice>`. */
export interface ProblemWords {
  /** The plain sentence for an error (the module's `problemMessage`). */
  message: (error: unknown) => string
  /** A field's name in the list of field errors (default `fieldLabel`); null lists the messages alone. */
  label?: ((field: string) => string) | null
  /** A field error's words (default: the server's message as it came). */
  text?: (e: FieldError) => string
  /** false leaves the list of field errors out (the form shows them). */
  fields?: boolean
  /** false never quotes the server's detail after the status and code. */
  detail?: boolean
  /** More lines under the field errors (stock: the shortages); while there are any the detail is not quoted. */
  extra?: (p: ProblemError) => ReactNode
}

export interface ProblemNoticeProps {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
  /** Field paths rendered next to their inputs: not repeated in the list (no box at all when every error is one). */
  handledFields?: string[]
}

/**
 * The module's inline error block: the plain sentence, the field errors not shown on their inputs, the HTTP status
 * and code (people quote them to support) and a retry when it helps. Used for failed queries (page sections) and
 * failed mutations (forms and dialogs).
 */
export function problemNotice({ message, label = fieldLabel, text = (e) => e.message, fields: listFields = true, detail: quoteDetail = true, extra }: ProblemWords) {
  return function ProblemNotice({ error, title, onRetry, className, compact, handledFields = [] }: ProblemNoticeProps) {
    const p = error instanceof ProblemError ? error : null
    const handled = (f: string) => handledFields.some((h) => f === h || f.startsWith(`${h}.`) || f.startsWith(`${h}[`))
    const onInput = (e: FieldError) => Boolean(e.field) && e.field !== '$' && handled(e.field)
    // every message is already next to its input: a second box would only repeat it
    if (p && p.errors.length > 0 && p.errors.every(onInput)) return null
    const fields = listFields ? (p?.errors.filter((e) => e.field && e.field !== '$' && !handled(e.field)) ?? []) : []
    const more = p && extra ? extra(p) : null
    const Icon = p?.isNetwork ? WifiOff : CircleX
    // a cross-origin API that did not answer while online (hosting-topology.md WEB-10): the SDK's own sentence names
    // the server, asks to check the connection and names the deployment as the other cause, so it replaces a module's
    // plain "check the connection"
    const msg = p?.code === API_UNREACHABLE_CROSS_ORIGIN && p.detail ? p.detail : message(error)
    const detail = quoteDetail && p?.detail && p.detail !== msg && sentence(p.detail) !== msg ? p.detail : null
    return (
      <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
        <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <p className="font-medium text-fg">{title ?? msg}</p>
          {title ? <p className="mt-0.5 text-fg-muted">{msg}</p> : null}
          {fields.length ? (
            <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-fg-muted">
              {fields.map((f) => (
                <li key={f.field + f.code}>
                  {label ? (
                    <>
                      <span className="font-medium text-fg">{label(f.field)}</span>: {text(f)}
                    </>
                  ) : (
                    text(f)
                  )}
                </li>
              ))}
            </ul>
          ) : null}
          {more}
          {p && !compact ? (
            <p className="mt-1 break-words text-xs text-fg-subtle">
              {p.status ? `HTTP ${p.status}` : 'No response'}
              {p.code ? `, ${p.code}` : ''}
              {detail && !fields.length && !more ? `: ${detail}` : ''}
            </p>
          ) : null}
        </div>
        {onRetry ? (
          <Button size="sm" variant="ghost" icon={<RotateCw />} onClick={onRetry} className="-my-0.5 shrink-0">
            Retry
          </Button>
        ) : null}
      </div>
    )
  }
}
