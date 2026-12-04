import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'
import { SHIELD_PROBLEM } from './labels'

/** Plain sentence for a problem+json error. Field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'setting_operator_only') return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'Order risk is paused by the operations team. Orders wait safely and resume afterwards.'
    if (SHIELD_PROBLEM[error.code]) return SHIELD_PROBLEM[error.code]!
    if (error.status === 404) return 'This record does not exist in this workspace.'
    if (error.status >= 500) return 'owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

/** "address.district" → "Address district". */
export function fieldLabel(field: string): string {
  const s = field
    .replace(/\[(\d+)\]/g, ' $1')
    .replace(/[._]/g, ' ')
    .trim()
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/** Server messages are often lower-case fragments ("must be ≥ 0"): start them as a sentence. */
function sentence(s: string | undefined): string | undefined {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** Field-error lookup for forms: exact dotted path first, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  for (const f of fields) if (map[f]) return sentence(map[f])
  for (const f of fields) {
    const k = Object.keys(map).find((key) => key.startsWith(`${f}.`) || key.startsWith(`${f}[`))
    if (k) return sentence(map[k])
  }
  return undefined
}

/**
 * Inline error block: the plain sentence, per-field errors, the HTTP status and code (operators quote them to
 * support) and a retry when it helps.
 */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
  /** Field paths rendered next to their inputs: not repeated in the list. */
  handledFields = [],
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
  handledFields?: string[]
}) {
  const p = error instanceof ProblemError ? error : null
  const handled = (f: string) => handledFields.some((h) => f === h || f.startsWith(`${h}.`))
  const fields = p?.errors.filter((e) => e.field && e.field !== '$' && !handled(e.field)) ?? []
  // every message is already next to its input: a second box would only repeat it
  if (p && p.errors.length > 0 && p.errors.every((e) => e.field && e.field !== '$' && handled(e.field))) return null
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const message = problemMessage(error)
  const detail = p?.detail && p.detail !== message ? p.detail : null
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? message}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{message}</p> : null}
        {fields.length ? (
          <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-fg-muted">
            {fields.map((f) => (
              <li key={f.field + f.code}>
                <span className="font-medium text-fg">{fieldLabel(f.field)}</span>: {f.message}
              </li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
            {detail && !fields.length ? `: ${detail}` : ''}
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
