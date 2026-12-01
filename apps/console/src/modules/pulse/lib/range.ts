import { useCallback, useMemo } from 'react'
import { useSearchParams } from 'react-router'

/**
 * Inclusive Asia/Dhaka calendar-day ranges, kept in the URL (`?from=YYYY-MM-DD&to=YYYY-MM-DD`) so every tab of an
 * area reads the same slice and a link reproduces the view. Dhaka is UTC+6 with no DST, so day maths in UTC on
 * shifted instants is exact.
 */
export interface DayRange {
  from: string
  to: string
}

export type PresetId = '7d' | '30d' | '90d'
export const PRESETS: { id: PresetId; days: number; label: string }[] = [
  { id: '7d', days: 7, label: '7 days' },
  { id: '30d', days: 30, label: '30 days' },
  { id: '90d', days: 90, label: '90 days' },
]

const DAY_RE = /^\d{4}-\d{2}-\d{2}$/
const DHAKA_OFFSET_MS = 6 * 3_600_000
/** The servers refuse longer ranges (pulse: 366 days, try: 366 days). */
export const MAX_RANGE_DAYS = 366

/** Today's Dhaka calendar day. */
export function dhakaToday(now: Date = new Date()): string {
  return new Date(now.getTime() + DHAKA_OFFSET_MS).toISOString().slice(0, 10)
}

export function isDay(s: string | null | undefined): s is string {
  if (!s || !DAY_RE.test(s)) return false
  const d = new Date(`${s}T00:00:00Z`)
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === s
}

export function addDays(day: string, n: number): string {
  const d = new Date(`${day}T00:00:00Z`)
  d.setUTCDate(d.getUTCDate() + n)
  return d.toISOString().slice(0, 10)
}

/** Inclusive length in days (1 for a single day). */
export function rangeDays(r: DayRange): number {
  return Math.round((Date.parse(`${r.to}T00:00:00Z`) - Date.parse(`${r.from}T00:00:00Z`)) / 86_400_000) + 1
}

export function presetRange(days: number, today: string = dhakaToday()): DayRange {
  return { from: addDays(today, -(days - 1)), to: today }
}

export interface ParsedRange {
  range: DayRange
  /** The preset the range matches, or 'custom'. */
  preset: PresetId | 'custom'
}

/** Read `from` / `to` from the URL; anything invalid falls back to the default preset (30 days). */
export function parseRange(params: URLSearchParams, today: string = dhakaToday(), fallback: PresetId = '30d'): ParsedRange {
  const from = params.get('from')
  const to = params.get('to')
  if (isDay(from) && isDay(to) && from <= to && to <= today) {
    const r = { from, to }
    const n = rangeDays(r)
    if (n <= MAX_RANGE_DAYS) {
      const p = PRESETS.find((x) => x.days === n && to === today)
      return { range: r, preset: p ? p.id : 'custom' }
    }
  }
  const p = PRESETS.find((x) => x.id === fallback) ?? PRESETS[1]!
  return { range: presetRange(p.days, today), preset: p.id }
}

export interface RangeState extends ParsedRange {
  today: string
  setPreset: (id: PresetId) => void
  setCustom: (r: DayRange) => void
}

/** The page's range, bound to the URL. Other search params (filters) are kept. */
export function useRange(fallback: PresetId = '30d'): RangeState {
  const [params, setParams] = useSearchParams()
  const today = dhakaToday()
  const parsed = useMemo(() => parseRange(params, today, fallback), [params, today, fallback])
  const write = useCallback(
    (r: DayRange | null) =>
      setParams(
        (prev) => {
          const p = new URLSearchParams(prev)
          if (r) {
            p.set('from', r.from)
            p.set('to', r.to)
          } else {
            p.delete('from')
            p.delete('to')
          }
          return p
        },
        { replace: true },
      ),
    [setParams],
  )
  return {
    ...parsed,
    today,
    setPreset: (id) => {
      const p = PRESETS.find((x) => x.id === id)
      if (!p) return
      write(id === fallback ? null : presetRange(p.days, today))
    },
    setCustom: (r) => write(r),
  }
}

/** Query string that keeps the current range when moving between tabs. */
export function rangeSearch(params: URLSearchParams): string {
  const p = new URLSearchParams()
  const from = params.get('from')
  const to = params.get('to')
  if (from && to) {
    p.set('from', from)
    p.set('to', to)
  }
  const s = p.toString()
  return s ? `?${s}` : ''
}

const dayFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
const dayYearFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
const weekdayFmt = new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' })

/** "2026-11-27" → "27 Nov". */
export function shortDay(day: string): string {
  return isDay(day) ? dayFmt.format(new Date(`${day}T00:00:00Z`)) : day
}

/** "2026-11-27" → "Fri, 27 Nov". */
export function weekday(day: string): string {
  return isDay(day) ? weekdayFmt.format(new Date(`${day}T00:00:00Z`)) : day
}

/** "30 Oct – 28 Nov 2026" (one year shown when both ends share it). */
export function rangeLabel(r: DayRange): string {
  if (r.from === r.to) return dayYearFmt.format(new Date(`${r.from}T00:00:00Z`))
  const sameYear = r.from.slice(0, 4) === r.to.slice(0, 4)
  const a = sameYear ? shortDay(r.from) : dayYearFmt.format(new Date(`${r.from}T00:00:00Z`))
  return `${a} – ${dayYearFmt.format(new Date(`${r.to}T00:00:00Z`))}`
}
