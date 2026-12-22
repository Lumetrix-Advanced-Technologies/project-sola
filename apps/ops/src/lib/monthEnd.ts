/**
 * Month-end exchange rates for the AUD revenue total (founders P2-08, D-1095: "an AUD total with automated management
 * with HITL"; alpha-plan P2d; billing fxfetch.go). Job billing.fx_fetch proposes the month's rates from the published
 * sources (Reserve Bank of Australia F11.1 A$1=USD, Bangladesh Bank USD/BDT, and the AUD/BDT cross); a person approves
 * or rejects them once the month has ended everywhere (billing.review_fx_rates), then closes the month (billing.close_month,
 * dangerous), which freezes its AUD total per holder. Voided invoices reverse in the month they are voided. Pure helpers.
 */

export interface FXProposal {
  id: string
  month: string
  from_currency: string
  to_currency: string
  rate: string
  as_of: string
  source: string
  source_detail?: Record<string, unknown>
  status: 'proposed' | 'approved' | 'rejected' | string
  fetched_at: string
  reviewed_by?: string
  reviewed_at?: string
  review_note?: string
}

export interface FetchResult {
  month: string
  proposals: FXProposal[]
  errors?: string[]
  skipped?: string
}

export interface ReportingTotalLite {
  currency: string
  total_minor?: number
  collected_minor?: number
  net_revenue_minor?: number
  complete?: boolean
  missing_currencies?: string[]
}

export interface RevenueMonth {
  month: string
  reporting_currency: string
  closed_at: string
  closed_by: string
  note?: string
  rates: Array<{ from: string; to: string; rate: string; as_of: string; source: string }>
  totals: ReportingTotalLite & Record<string, unknown>
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

/** The `data` list of a list action (billing.list_fx_proposals, billing.list_revenue_months), or the bare list. */
export function listOf<T>(result: unknown): T[] {
  const list = isObj(result) && Array.isArray(result.data) ? result.data : Array.isArray(result) ? result : []
  return list.filter(isObj) as T[]
}

const pad = (n: number) => String(n).padStart(2, '0')

/** "2026-11" for a date (its UTC month). */
export function monthOf(d: Date): string {
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}`
}

/** The month before `now`'s: the one whose rates wait for review at the start of a month. */
export function previousMonth(now: Date = new Date()): string {
  return monthOf(new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1)))
}

/** The last `n` months, newest first, starting with the current one. */
export function recentMonths(n: number, now: Date = new Date()): string[] {
  return Array.from({ length: n }, (_, i) => monthOf(new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - i, 1))))
}

/**
 * Whether a month has ended, as the server decides (billing fxfetch.go monthEndedAt): once it has ended in every rail's
 * filing time zone and in UTC, since each rail's figures cover its own month (BUG-0548, ADR-0028). Both rails are ahead
 * of UTC (Bangladesh rail: Dhaka, international rail: Sydney), so that is 00:00 UTC on the next month's first day; rates
 * are approved and the month closed from then (the server refuses 422 month_not_ended before).
 */
export function monthEnded(month: string, now: Date = new Date()): boolean {
  const m = /^(\d{4})-(\d{2})$/.exec(month)
  if (!m) return false
  return now.getTime() >= Date.UTC(Number(m[1]), Number(m[2]), 1)
}

export type MonthState = 'running' | 'no_rates' | 'to_review' | 'rejected' | 'approved' | 'closed'

export const MONTH_STATE: Record<MonthState, { label: string; tone: 'ok' | 'degraded' | 'down' | 'neutral' | 'info'; next: string }> = {
  running: { label: 'Month running', tone: 'info', next: 'Rates are proposed every 6 hours while the month runs; approve them once it has ended.' },
  no_rates: { label: 'No rates yet', tone: 'degraded', next: 'Fetch the published rates, or enter them by hand below.' },
  to_review: { label: 'Waiting for review', tone: 'degraded', next: 'Check each rate against its source, then approve or reject.' },
  rejected: { label: 'Rates rejected', tone: 'down', next: 'Fetch again, or enter the rates by hand, then approve.' },
  approved: { label: 'Rates approved', tone: 'ok', next: 'Close the month to freeze its AUD total.' },
  closed: { label: 'Closed', tone: 'neutral', next: 'The month’s total is frozen; its rates no longer change.' },
}

/** Where a month stands in the review (its latest proposal per pair decides). */
export function monthState(month: string, proposals: readonly FXProposal[], closed: readonly Pick<RevenueMonth, 'month'>[], now: Date = new Date()): MonthState {
  if (closed.some((c) => c.month === month)) return 'closed'
  const latest = latestPerPair(proposals.filter((p) => p.month === month))
  if (latest.some((p) => p.status === 'proposed')) return monthEnded(month, now) ? 'to_review' : 'running'
  if (!monthEnded(month, now)) return 'running'
  if (latest.length === 0) return 'no_rates'
  if (latest.every((p) => p.status === 'approved')) return 'approved'
  return 'rejected'
}

/** The newest proposal of each currency pair (the list comes newest first; this keeps the first seen). */
export function latestPerPair(proposals: readonly FXProposal[]): FXProposal[] {
  const seen = new Set<string>()
  const out: FXProposal[] = []
  for (const p of [...proposals].sort((a, b) => b.fetched_at.localeCompare(a.fetched_at))) {
    const k = `${p.from_currency}>${p.to_currency}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push(p)
  }
  return out.sort((a, b) => `${a.from_currency}${a.to_currency}`.localeCompare(`${b.from_currency}${b.to_currency}`))
}

/** "1 AUD = 0.65 USD" with trailing zeros trimmed. */
export function pairLine(p: Pick<FXProposal, 'from_currency' | 'to_currency' | 'rate'>): string {
  const r = p.rate.includes('.') ? p.rate.replace(/\.?0+$/, '') : p.rate
  return `1 ${p.from_currency} = ${r} ${p.to_currency}`
}

/** "November 2026". */
export function monthName(month: string): string {
  const m = /^(\d{4})-(\d{2})$/.exec(month)
  if (!m) return month
  return new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, 1)).toLocaleString('en-GB', { month: 'long', year: 'numeric', timeZone: 'UTC' })
}

/** The frozen total of a closed month in its reporting currency (minor units), from what close_month stored. */
export function closedTotal(m: RevenueMonth): number | null {
  const t = m.totals
  for (const k of ['net_revenue_minor', 'collected_minor', 'total_minor'] as const) if (typeof t[k] === 'number') return t[k] as number
  return null
}
