/**
 * Season months are a SET of months 1–12 evaluated in the tenant's pricing time zone (Asia/Dhaka). Wrap-around is
 * just membership: Nov–Feb is {11, 12, 1, 2}. These helpers turn a set into readable runs ("Nov–Feb") and back.
 */
export const MONTHS_SHORT = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'] as const
export const MONTHS_LONG = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
] as const

export function monthShort(m: number): string {
  return MONTHS_SHORT[(((m - 1) % 12) + 12) % 12] ?? String(m)
}

export function monthLong(m: number): string {
  return MONTHS_LONG[(((m - 1) % 12) + 12) % 12] ?? String(m)
}

/** Unique, valid, sorted months. */
export function normalizeMonths(months: readonly number[] | null | undefined): number[] {
  return [...new Set((months ?? []).filter((m) => Number.isInteger(m) && m >= 1 && m <= 12))].sort((a, b) => a - b)
}

/** The month after m (Dec → Jan). */
export function nextMonth(m: number): number {
  return (m % 12) + 1
}

/**
 * Contiguous runs, wrapping across December: {11,12,1,2} → [[11,2]]; {1,3,4} → [[1,1],[3,4]].
 * Runs start at the first month after a gap, so a wrap-around run is reported whole.
 */
export function seasonRuns(months: readonly number[] | null | undefined): Array<[number, number]> {
  const set = new Set(normalizeMonths(months))
  if (set.size === 0) return []
  if (set.size === 12) return [[1, 12]]
  // start scanning right after an off-season month, so a run is never cut in two at Dec→Jan
  let start = 1
  while (set.has(start)) start = nextMonth(start)
  const runs: Array<[number, number]> = []
  let m = nextMonth(start)
  let runStart: number | null = null
  let prev = start
  for (let i = 0; i < 12; i++) {
    if (set.has(m) && runStart === null) runStart = m
    if (!set.has(m) && runStart !== null) {
      runs.push([runStart, prev])
      runStart = null
    }
    prev = m
    m = nextMonth(m)
  }
  if (runStart !== null) runs.push([runStart, prev])
  return runs.sort((a, b) => a[0] - b[0])
}

/** "Nov–Feb", "Jun–Sep", "Jan, Mar–Apr", "All year", "" for none. */
export function formatSeason(months: readonly number[] | null | undefined): string {
  const runs = seasonRuns(months)
  if (runs.length === 0) return ''
  if (runs.length === 1 && runs[0]![0] === 1 && runs[0]![1] === 12) return 'All year'
  return runs.map(([a, b]) => (a === b ? monthShort(a) : `${monthShort(a)}–${monthShort(b)}`)).join(', ')
}

/** Off-season months as runs, for "off season Mar–Oct". */
export function formatOffSeason(months: readonly number[] | null | undefined): string {
  const set = new Set(normalizeMonths(months))
  const off = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12].filter((m) => !set.has(m))
  return formatSeason(off)
}

/** Does any run cross December → January? (The picker draws it as one arc.) */
export function wrapsYear(months: readonly number[] | null | undefined): boolean {
  return seasonRuns(months).some(([a, b]) => a > b)
}

/** Months from `from` (inclusive) until the season starts again: 0 when in season, null when never. */
export function monthsUntilSeason(months: readonly number[] | null | undefined, from: number): number | null {
  const set = new Set(normalizeMonths(months))
  if (set.size === 0) return null
  let m = from
  for (let i = 0; i < 12; i++) {
    if (set.has(m)) return i
    m = nextMonth(m)
  }
  return null
}

/** Toggle one month in a set. */
export function toggleMonth(months: readonly number[], m: number): number[] {
  const set = new Set(normalizeMonths(months))
  if (set.has(m)) set.delete(m)
  else set.add(m)
  return normalizeMonths([...set])
}

/** Inclusive range following the calendar forward, wrapping: (11, 2) → [11, 12, 1, 2]. */
export function monthRange(from: number, to: number): number[] {
  const out = [from]
  let m = from
  while (m !== to && out.length < 12) {
    m = nextMonth(m)
    out.push(m)
  }
  return out
}

export const SEASON_PRESETS: Array<{ id: string; label: string; months: number[] }> = [
  { id: 'winter', label: 'Winter (Nov–Feb)', months: [11, 12, 1, 2] },
  { id: 'summer', label: 'Summer (Mar–May)', months: [3, 4, 5] },
  { id: 'monsoon', label: 'Monsoon (Jun–Sep)', months: [6, 7, 8, 9] },
  { id: 'wedding', label: 'Wedding season (Dec–Feb)', months: [12, 1, 2] },
]
