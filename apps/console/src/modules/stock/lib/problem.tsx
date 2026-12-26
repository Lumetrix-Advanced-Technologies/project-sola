import { ProblemError } from '@owletly/sdk'
import { fieldLabel as label, problemNotice, sentence } from '@owletly/ui/problem'
import { STOCK_PROBLEM } from './labels'
import { formatQty } from './qty'

export { fieldError, isNotFound } from '@owletly/ui/problem'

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

/** "lines.0.qty" → "Line 1 qty". */
export function fieldLabel(field: string): string {
  return label(field.replace(/(^|\.)lines[.[](\d+)\]?/g, (_m, dot: string, n: string) => `${dot}Line ${Number(n) + 1} `))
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

/** The stock shortages under the field errors: "SKU: asked for 5, 2 available". */
function Shortages({ list }: { list: Shortage[] }) {
  return (
    <ul className="mt-1.5 space-y-0.5 text-fg-muted">
      {list.map((s, i) => (
        <li key={i}>
          <span className="font-mono text-xs text-fg">{s.sku ?? 'Item'}</span>: asked for {formatQty(s.requested ?? '0')}, {formatQty(s.available ?? '0')} available
        </li>
      ))}
    </ul>
  )
}

export const ProblemNotice = problemNotice({
  message: problemMessage,
  label: fieldLabel,
  extra: (p) => {
    const list = shortages(p)
    return list.length ? <Shortages list={list} /> : null
  },
})
