import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'

/** Plain-language messages for the books problem codes (kb/architecture/modules/books.md §5). */
const CODE_MESSAGE: Record<string, string> = {
  unbalanced_entry: 'Debits and credits must be equal before the entry can post.',
  period_locked: 'That date is in a locked period. Pick a date after the lock date, or reopen the period first.',
  account_missing: 'One of the accounts does not exist or is archived.',
  currency_mismatch: 'An account only accepts another currency.',
  multi_currency_disabled: 'Foreign-currency documents are turned off for this workspace.',
  fx_rate_missing: 'There is no exchange rate for that currency and date. Add one first.',
  over_allocation: 'That is more than is still due on the document.',
  over_credit: 'A credit note cannot credit more than its invoice.',
  empty_invoice: 'Add at least one line.',
  statement_unbalanced: 'Starting balance plus the lines does not equal the ending balance.',
  statement_empty: 'The statement has no lines.',
  lock_in_future: 'You can only lock dates up to today.',
  amount_mismatch: 'The amount does not match.',
  books_not_provisioned: 'Books is not set up for this workspace yet.',
  entry_immutable: 'Posted entries cannot be changed. Reverse it and post a correction instead.',
  already_reversed: 'This entry is already reversed.',
  cannot_reverse_reversal: 'A reversal cannot itself be reversed. Post a new entry instead.',
  entry_owned_by_document: 'This entry belongs to a document (invoice, payment or statement line). Change it from there.',
  entry_owned_by_books: 'Books posted this entry automatically. Correct it from its source document.',
  entry_reconciled: 'This entry is matched to a bank statement line. Unreconcile the line first.',
  duplicate_reference: 'A payment with this reference already exists for another amount.',
  invalid_invoice_state: 'The document has moved on since you opened it. Reload to see its current state.',
  invoice_frozen: 'Posted documents cannot be edited.',
  invoice_has_settlements: 'This document has payments or credits. Issue a credit note instead of cancelling.',
  already_credited: 'This invoice is already fully credited.',
  already_locked: 'Those periods are already locked.',
  already_reconciled: 'That statement line is already reconciled.',
  ledger_line_taken: 'That ledger line is already matched to another statement line.',
  statement_exists: 'This statement was imported before.',
  payment_not_allocatable: 'This payment has nothing left to allocate.',
  bank_reconciliation_disabled: 'Bank reconciliation is turned off for this workspace.',
  version_conflict: 'Someone else changed this a moment ago. Reload it and try again.',
  feature_disabled: 'This feature is turned off for the workspace.',
  tax_country_locked: 'Tax is locked to your workspace’s country: only its own tax codes can be added or used.',
  tax_regime_unconfigured: 'Owletly has no tax regime for your country yet, so no tax codes can be added.',
  tax_rate_locked: 'The rate is set by your country’s tax regime and cannot be changed here.',
  tax_scope_mismatch: 'That code is for the other side (sales or purchases).',
  tax_not_registered: 'Your declared tax status charges no tax, so a taxable sales code cannot be used. Update your registration first.',
  tax_code_taken: 'That code is already in your books.',
  system_account: 'Automation posts to this account, so it cannot be archived.',
  account_has_balance: 'This account still has a balance. Move it to another account first.',
  idempotency_conflict: 'This request was already sent with different details. Reload and try again.',
}

/** Humane sentence for a problem+json error; field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && !CODE_MESSAGE[error.code]) return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'Books is paused by the operations team. Nothing is lost.'
    if (CODE_MESSAGE[error.code]) return CODE_MESSAGE[error.code]!
    if (error.status === 404) return 'This record does not exist, or it belongs to another workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    if (error.errors.some((e) => e.field && e.field !== '$')) return 'Some fields need a fix before this can be saved.'
    return sentence(error.detail || error.title)
  }
  return error instanceof Error ? error.message : String(error)
}

/**
 * Inline error block: what failed, the server's words, per-field errors, and a retry when it helps.
 * Used for failed queries (page sections) and failed mutations (forms and dialogs).
 */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
}) {
  const p = error instanceof ProblemError ? error : null
  const fields = p?.errors.filter((e) => e.field && e.field !== '$') ?? []
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const msg = problemMessage(error)
  const detail = p?.detail && sentence(p.detail) !== msg ? p.detail : null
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
                <span className="font-medium text-fg">{fieldLabel(f.field)}</span>: {sentence(f.message)}
              </li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 break-words text-xs text-fg-subtle">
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

function sentence(s: string): string {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** "lines.0.debit_minor" → "Line 1 debit". */
export function fieldLabel(field: string): string {
  const s = field
    .replace(/^lines[.[](\d+)\]?/, (_, i: string) => `Line ${Number(i) + 1}`)
    .replace(/_minor\b/, '')
    .replace(/\[(\d+)\]/g, ' $1')
    .replace(/[._]/g, ' ')
    .trim()
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/** Field-error lookup for forms: tries each dotted path exactly, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  for (const f of fields) {
    if (map[f]) return sentence(map[f])
  }
  for (const f of fields) {
    const k = Object.keys(map).find((key) => key.startsWith(`${f}.`) || key.startsWith(`${f}[`))
    if (k) return sentence(map[k]!)
  }
  return undefined
}
