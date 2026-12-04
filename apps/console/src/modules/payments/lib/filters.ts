import type { AttemptFilter, PaymentProviderName, PaymentPurpose } from '@owletly/sdk/modules/payments'
import { STATUS_GROUPS, statusesForGroup } from './labels'
import { zonedDayEnd, zonedDayStart } from './time'

/** What the transactions page keeps in the URL (shareable, survives reloads). */
export interface TxFilters {
  status: string
  provider: string
  purpose: string
  /** YYYY-MM-DD in the workspace's zone. */
  from: string
  to: string
}

export const EMPTY_FILTERS: TxFilters = { status: '', provider: '', purpose: '', from: '', to: '' }

const DAY = /^\d{4}-\d{2}-\d{2}$/

export function readFilters(search: URLSearchParams): TxFilters {
  const status = search.get('status') ?? ''
  const provider = search.get('provider') ?? ''
  const purpose = search.get('purpose') ?? ''
  const from = search.get('from') ?? ''
  const to = search.get('to') ?? ''
  return {
    status: STATUS_GROUPS.some((g) => g.value === status) ? status : '',
    provider: provider === 'bkash' || provider === 'stripe' ? provider : '',
    purpose: purpose === 'order_prepayment' || purpose === 'advance_fee' ? purpose : '',
    from: DAY.test(from) ? from : '',
    to: DAY.test(to) ? to : '',
  }
}

export function writeFilters(f: TxFilters): URLSearchParams {
  const q = new URLSearchParams()
  for (const k of ['status', 'provider', 'purpose', 'from', 'to'] as const) if (f[k]) q.set(k, f[k])
  return q
}

export function activeFilterCount(f: TxFilters): number {
  return (['status', 'provider', 'purpose', 'from', 'to'] as const).filter((k) => Boolean(f[k])).length
}

/** The API filter: statuses expand to the server's comma list; days become instants in the workspace zone. */
export function toAttemptFilter(f: TxFilters, timeZone: string, limit = 50): AttemptFilter {
  const out: AttemptFilter = { limit }
  const statuses = statusesForGroup(f.status)
  if (statuses) out.status = statuses
  if (f.provider) out.provider = f.provider as PaymentProviderName
  if (f.purpose) out.purpose = f.purpose as PaymentPurpose
  const from = f.from ? zonedDayStart(f.from, timeZone) : undefined
  const to = f.to ? zonedDayEnd(f.to, timeZone) : undefined
  if (from) out.from = from
  if (to) out.to = to
  return out
}

/** A "to" before "from" is a typing slip, not an empty result. */
export function rangeError(f: TxFilters): string | undefined {
  if (f.from && f.to && f.to < f.from) return 'The end date is before the start date.'
  return undefined
}
