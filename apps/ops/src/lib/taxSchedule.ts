/**
 * Statutory tax-rate changes with advance notice (founders P2-11, D-1096; alpha-plan P2t; books taxrate_switch.go). An
 * operator schedules a change as a rate override with an `effective_from` (the Tax page's overrides, with a source);
 * job books.tax_rate_switch records it in books.tax_rate_changes, tells the owners of every workspace of that country
 * tax_rate_change_notice_days (30) before, and on the date moves their books tax code and products to the new rate.
 * The action books.tax_rate_changes {run} lists the schedule (and with run: true runs the switch now). Pure helpers.
 * Since 2026-12-13 a rate change must carry its effective date (BUG-0555); `undated` names the overrides stored before
 * that, which change a rate without one and so never move merchants' stored tax codes ("BD.VAT5 5% → 4%").
 */

export interface TaxRateChange {
  id: string
  country: string
  code: string
  effective_from: string
  from_bps: number
  to_bps: number
  source: string
  created_at: string
  notice_sent_at?: string
  applied_at?: string
  workspaces: number
  codes_updated: number
  products_updated: number
  products_skipped?: string
  cancelled_at?: string
}

export interface TaxSchedule {
  changes: TaxRateChange[]
  noticeDays: number
  /** Overrides that change a rate without an effective date: the switch cannot move stored codes for them. */
  undated: string[]
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

export function parseTaxSchedule(result: unknown): TaxSchedule {
  const r = isObj(result) ? result : {}
  const changes = (Array.isArray(r.changes) ? r.changes : [])
    .filter(isObj)
    .map((c) => c as unknown as TaxRateChange)
    .filter((c) => typeof c.country === 'string' && typeof c.code === 'string')
    .sort((a, b) => b.effective_from.localeCompare(a.effective_from))
  const undated = (Array.isArray(r.undated) ? r.undated : []).filter((u): u is string => typeof u === 'string')
  return { changes, noticeDays: typeof r.notice_days === 'number' ? r.notice_days : 30, undated }
}

export type ChangeState = 'cancelled' | 'applied' | 'noticed' | 'notice_due' | 'scheduled'

export const CHANGE_LOOK: Record<ChangeState, { label: string; tone: 'neutral' | 'ok' | 'info' | 'degraded' }> = {
  cancelled: { label: 'Cancelled', tone: 'neutral' },
  applied: { label: 'Applied', tone: 'ok' },
  noticed: { label: 'Owners told', tone: 'info' },
  notice_due: { label: 'Notice due', tone: 'degraded' },
  scheduled: { label: 'Scheduled', tone: 'info' },
}

/** Where a change stands: applied or cancelled, owners told, or still to be announced (due when inside the notice window). */
export function changeState(c: TaxRateChange, noticeDays: number, now: Date = new Date()): ChangeState {
  if (c.cancelled_at) return 'cancelled'
  if (c.applied_at) return 'applied'
  if (c.notice_sent_at) return 'noticed'
  const eff = Date.parse(`${c.effective_from}T00:00:00Z`)
  return !Number.isNaN(eff) && eff - now.getTime() <= noticeDays * 86_400_000 ? 'notice_due' : 'scheduled'
}

/** 1500 → "15 %", 750 → "7.5 %". */
export function bps(n: number): string {
  return `${(n / 100).toLocaleString('en-US', { maximumFractionDigits: 2 })} %`
}

/** "VAT 15 % → 10 %". */
export function changeLine(c: Pick<TaxRateChange, 'code' | 'from_bps' | 'to_bps'>): string {
  return `${c.code} ${bps(c.from_bps)} → ${bps(c.to_bps)}`
}
