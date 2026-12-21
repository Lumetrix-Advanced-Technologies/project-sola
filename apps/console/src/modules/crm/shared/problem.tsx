import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'

/** Plain-language messages for the problem codes sales and crm return most often. */
const CODE_MESSAGE: Record<string, string> = {
  version_conflict: 'Someone else changed this a moment ago. Reload it and try again.',
  invalid_transition: 'The order has moved on since you opened it. Reload to see its current status.',
  price_changed: 'A price changed in the catalog since this quote. Review the new total, then save again.',
  product_unavailable: 'One of the products is not sellable right now (archived or out of season).',
  insufficient_stock: 'Not enough stock to reserve one of the lines.',
  variant_required: 'Pick a size or colour: the product has variants.',
  voucher_not_found: 'That voucher code does not exist.',
  voucher_expired: 'That voucher has expired.',
  voucher_already_redeemed: 'That voucher was already used.',
  voucher_min_order_not_met: 'The order is below the voucher’s minimum amount.',
  voucher_not_for_this_customer: 'That voucher belongs to another customer.',
  vouchers_unavailable: 'Vouchers are turned off for this workspace.',
  manual_discounts_disabled: 'Manual discounts are turned off in sales settings.',
  order_not_editable: 'Dispatched orders can no longer be edited.',
  order_empty: 'Add at least one product.',
  returns_disabled: 'Returns are turned off for this workspace.',
  order_not_delivered: 'Only delivered orders can be returned.',
  nothing_to_return: 'Every unit of this order is already on a return.',
  phone_taken: 'Another contact already has this phone number.',
  identity_linked: 'That channel identity belongs to another contact.',
  lost_reason_required: 'Say why the deal was lost.',
  feature_disabled: 'This feature is turned off for the workspace.',
  user_required: 'Only signed-in teammates have a task list.',
  segment_exists: 'A segment with this name already exists.',
  contact_inactive: 'This contact is archived or merged.',
  catalog_unavailable: 'Stock is not answering. Try again in a minute.',
  inventory_unavailable: 'Stock is not answering. Try again in a minute.',
}

/** Humane sentence for a problem+json error; field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'feature_disabled' && error.code !== 'user_required')
      return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'This part of Owletly is paused by the operations team. Nothing is lost.'
    if (CODE_MESSAGE[error.code]) return CODE_MESSAGE[error.code]!
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    if (error.code === 'validation_failed' && error.errors.some((e) => e.field && e.field !== '$')) return 'Some fields need a fix before this can be saved.'
    return sentence(error.detail || error.title)
  }
  return error instanceof Error ? error.message : String(error)
}

/**
 * Inline error block: what failed, the server's words, per-field errors, and a retry when it helps.
 * Used for failed queries (page sections) and failed mutations (forms).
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
  const detail = p?.detail && p.detail !== problemMessage(error) ? p.detail : null
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? problemMessage(error)}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{problemMessage(error)}</p> : null}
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

/** Server messages are lower-case fragments ("enter a Bangladesh mobile number…"); show them as sentences. */
function sentence(s: string): string {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** "shipping_address.district" → "Shipping address district". */
function fieldLabel(field: string): string {
  const s = field.replace(/\[(\d+)\]/g, ' $1').replace(/[._]/g, ' ').trim()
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
