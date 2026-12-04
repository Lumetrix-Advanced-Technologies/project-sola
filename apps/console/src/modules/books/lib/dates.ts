/**
 * Business dates for owlERP Books. The API speaks "YYYY-MM-DD" Asia/Dhaka calendar days; these helpers do the
 * calendar arithmetic on that string form (UTC-noon anchored, so no DST or offset can shift a day).
 */
import { formatDateTime } from '@owletly/ui'

export type DateString = string

const ISO_DAY = /^\d{4}-\d{2}-\d{2}$/

export function isDateString(v: string | null | undefined): v is DateString {
  if (!v || !ISO_DAY.test(v)) return false
  const d = new Date(`${v}T12:00:00Z`)
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === v
}

/** Today in Dhaka, "2026-11-28". */
export function todayDhaka(now: Date = new Date()): DateString {
  return new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Dhaka',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).format(now)
}

function toUtcNoon(d: DateString): Date {
  return new Date(`${d}T12:00:00Z`)
}

function fromUtc(d: Date): DateString {
  return d.toISOString().slice(0, 10)
}

export function addDays(d: DateString, n: number): DateString {
  const x = toUtcNoon(d)
  x.setUTCDate(x.getUTCDate() + n)
  return fromUtc(x)
}

export function startOfMonth(d: DateString): DateString {
  return `${d.slice(0, 7)}-01`
}

export function endOfMonth(d: DateString): DateString {
  const x = toUtcNoon(startOfMonth(d))
  x.setUTCMonth(x.getUTCMonth() + 1, 0)
  return fromUtc(x)
}

export function addMonths(d: DateString, n: number): DateString {
  const x = toUtcNoon(startOfMonth(d))
  x.setUTCMonth(x.getUTCMonth() + n)
  return fromUtc(x)
}

/** Whole days from a to b (b − a). */
export function daysBetween(a: DateString, b: DateString): number {
  return Math.round((toUtcNoon(b).getTime() - toUtcNoon(a).getTime()) / 86_400_000)
}

/** "28 Nov 2026" for a business date (rendered as a Dhaka day). */
export function formatBizDate(d: DateString | null | undefined): string {
  if (!d) return '—'
  if (!isDateString(d)) return d
  return formatDateTime(`${d}T12:00:00+06:00`, 'date')
}

/** "Nov 2026" from "2026-11" or a date. */
export function formatMonth(d: string): string {
  const day = d.length === 7 ? `${d}-01` : d
  if (!isDateString(day)) return d
  return new Intl.DateTimeFormat('en-GB', {
    month: 'short',
    year: 'numeric',
    timeZone: 'Asia/Dhaka',
  }).format(new Date(`${day}T12:00:00+06:00`))
}

export interface FiscalYearInfo {
  fiscal_year_start: DateString
  fiscal_year_end: DateString
  fiscal_year_label: string
}

export interface RangePreset {
  id: string
  label: string
  from: DateString
  to: DateString
}

/**
 * Date-range shortcuts an accountant reaches for: this month, last month, this quarter (calendar), fiscal
 * year to date, the previous fiscal year (BD Jul–Jun by default; taken from the company).
 */
export function rangePresets(today: DateString, fy?: FiscalYearInfo | null): RangePreset[] {
  const out: RangePreset[] = [
    {
      id: 'this_month',
      label: 'This month',
      from: startOfMonth(today),
      to: today,
    },
    {
      id: 'last_month',
      label: 'Last month',
      from: addMonths(today, -1),
      to: endOfMonth(addMonths(today, -1)),
    },
  ]
  const m = Number(today.slice(5, 7))
  const qStartMonth = Math.floor((m - 1) / 3) * 3 + 1
  out.push({
    id: 'this_quarter',
    label: 'This quarter',
    from: `${today.slice(0, 4)}-${String(qStartMonth).padStart(2, '0')}-01`,
    to: today,
  })
  if (fy) {
    out.push({
      id: 'fy_to_date',
      label: `FY ${fy.fiscal_year_label} to date`,
      from: fy.fiscal_year_start,
      to: today < fy.fiscal_year_end ? today : fy.fiscal_year_end,
    })
    const prevStart = addMonths(fy.fiscal_year_start, -12)
    const prevEnd = addDays(fy.fiscal_year_start, -1)
    const y = Number(prevStart.slice(0, 4))
    out.push({
      id: 'last_fy',
      label: `FY ${y}-${String((y + 1) % 100).padStart(2, '0')}`,
      from: prevStart,
      to: prevEnd,
    })
  }
  return out
}

/** "1 Jul – 28 Nov 2026" (year shown once when both ends share it). */
export function formatRange(from: DateString, to: DateString): string {
  if (!isDateString(from) || !isDateString(to)) return `${from} – ${to}`
  const sameYear = from.slice(0, 4) === to.slice(0, 4)
  const f = new Intl.DateTimeFormat('en-GB', {
    day: 'numeric',
    month: 'short',
    ...(sameYear ? {} : { year: 'numeric' }),
    timeZone: 'Asia/Dhaka',
  }).format(new Date(`${from}T12:00:00+06:00`))
  return `${f} – ${formatBizDate(to)}`
}
