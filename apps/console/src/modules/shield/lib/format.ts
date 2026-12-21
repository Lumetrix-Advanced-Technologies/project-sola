import { formatPercent } from '@owletly/ui'

/** 0.2857 → "28.6%" (whole numbers lose the ".0"). */
export function pct(fraction: number | null | undefined, digits = 1): string {
  if (fraction === null || fraction === undefined || !Number.isFinite(fraction)) return '—'
  return formatPercent(fraction, digits)
}

/** Thousands with lakh grouping for counts (en-IN matches BD grouping). */
export function count(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return '—'
  return n.toLocaleString('en-IN')
}

/** Weighted evidence counts (recency-weighted network outcomes are fractional). */
export function evidence(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return '—'
  if (Number.isInteger(n)) return n.toLocaleString('en-IN')
  return n.toLocaleString('en-IN', { maximumFractionDigits: 2, minimumFractionDigits: 1 })
}

export function shortId(id: string | null | undefined): string {
  if (!id) return '—'
  return id.slice(0, 8)
}

const BENGALI = /[ঀ-৿]/

export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && BENGALI.test(s))
}

const DHAKA_DAY = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Dhaka', year: 'numeric', month: '2-digit', day: '2-digit' })

/** The Asia/Dhaka calendar day of an instant: "2026-11-28". */
export function dhakaDay(d: Date = new Date()): string {
  return DHAKA_DAY.format(d)
}

/** "2026-11-28" + n days (calendar arithmetic, timezone-free). */
export function addDays(day: string, n: number): string {
  const [y, m, d] = day.split('-').map(Number)
  const t = Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1) + n * 86_400_000
  return new Date(t).toISOString().slice(0, 10)
}

const SHORT_DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })

/** "2026-11-22" → "22 Nov" (the string is already a Dhaka day, so format it as UTC). */
export function shortDay(day: string): string {
  const d = new Date(`${day}T00:00:00Z`)
  return Number.isNaN(d.getTime()) ? day : SHORT_DAY.format(d)
}

export interface DayWindow {
  /** Inclusive Dhaka days, as /stats takes them. */
  from: string
  to: string
  label: string
}

/** The last `weeks` seven-day windows ending today (oldest first). */
export function weeklyWindows(weeks: number, today: string = dhakaDay()): DayWindow[] {
  const out: DayWindow[] = []
  for (let w = weeks - 1; w >= 0; w--) {
    const to = addDays(today, -7 * w)
    const from = addDays(to, -6)
    out.push({ from, to, label: `${shortDay(from)} – ${shortDay(to)}` })
  }
  return out
}

/** A period ending today: last 7 / 30 / 90 days, inclusive. */
export function periodWindow(days: number, today: string = dhakaDay()): DayWindow {
  const from = addDays(today, -(days - 1))
  return { from, to: today, label: `${shortDay(from)} – ${shortDay(today)}` }
}

/** "+8" / "−10" / "0" with a real minus sign. */
export function signedPoints(n: number): string {
  if (n > 0) return `+${n}`
  if (n < 0) return `−${Math.abs(n)}`
  return '0'
}

/** Seconds → "1 min 12 s". */
export function duration(s: number | null | undefined): string {
  if (s === null || s === undefined) return '—'
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  const r = s % 60
  return r ? `${m} min ${r} s` : `${m} min`
}

/** Bangladesh mobile in E.164 → "01711-000009" for reading; other strings unchanged. */
export function readablePhone(p: string | null | undefined): string {
  if (!p) return '—'
  const m = /^\+?880(1\d{3})(\d{6})$/.exec(p.replace(/[\s-]/g, ''))
  return m ? `0${m[1]}-${m[2]}` : p
}
