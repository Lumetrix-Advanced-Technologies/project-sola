import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'
import { STOCK_PROBLEM } from './labels'
import { formatQty } from './qty'

/** Plain sentence for a problem+json error. Field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'feature_disabled' && error.code !== 'branch_forbidden') return 'Your role cannot do this. Ask the workspace owner for access.'
    const known = STOCK_PROBLEM[error.code]
    if (known) return known
    if (error.status === 404) return 'This record does not exist in this workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    if (error.code === 'validation_failed' && error.errors.length) return 'Some fields need attention.'
    return sentence(error.detail || error.title) ?? 'Something went wrong.'
  }
  return error instanceof Error ? error.message : String(error)
}

/** A 404: retrying cannot help, so screens offer a way back instead. */
export function isNotFound(error: unknown): boolean {
  return error instanceof ProblemError && error.status === 404
}

/** "lines.0.qty" → "Line 1 qty". */
export function fieldLabel(field: string): string {
  const s = field
    .replace(/(^|\.)lines[.[](\d+)\]?/g, (_m, dot: string, n: string) => `${dot}Line ${Number(n) + 1} `)
    .replace(/\[(\d+)\]/g, ' $1')
    .replace(/[._]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return s.charAt(0).toUpperCase() + s.slice(1)
}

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

interface Shortage {
  sku?: string
  requested?: string
  available?: string
}

function shortages(p: ProblemError): Shortage[] {
  const raw = (p.problem.shortages ?? (p.problem.meta as Record<string, unknown> | undefined)?.shortages) as unknown
  return Array.isArray(raw) ? (raw.filter((x) => x && typeof x === 'object') as Shortage[]) : []
}

/**
 * Inline error block: the plain sentence, per-field errors, stock shortages, the HTTP status and code (operators
 * quote them to support) and a retry when it helps.
 */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
  handledFields = [],
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
  /** Field paths rendered next to their inputs: not repeated here. */
  handledFields?: string[]
}) {
  const p = error instanceof ProblemError ? error : null
  const handled = (f: string) => handledFields.some((h) => f === h || f.startsWith(`${h}.`))
  const fields = p?.errors.filter((e) => e.field && e.field !== '$' && !handled(e.field)) ?? []
  if (p && p.errors.length > 0 && p.errors.every((e) => e.field && e.field !== '$' && handled(e.field))) return null
  const short = p ? shortages(p) : []
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const message = problemMessage(error)
  const detail = p?.detail && sentence(p.detail) !== message ? p.detail : null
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
        {short.length ? (
          <ul className="mt-1.5 space-y-0.5 text-fg-muted">
            {short.map((s, i) => (
              <li key={i}>
                <span className="font-mono text-xs text-fg">{s.sku ?? 'Item'}</span>: asked for {formatQty(s.requested ?? '0')}, {formatQty(s.available ?? '0')}{' '}
                available
              </li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
            {detail && !fields.length && !short.length ? `: ${detail}` : ''}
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
