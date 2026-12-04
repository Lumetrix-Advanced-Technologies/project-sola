import { formatDateTime, formatRelative, toDate } from '@owletly/ui'

export type WhenStyle = 'date' | 'datetime' | 'time' | 'relative'

/** Short zone name for the hover title ("Dhaka", "Sydney"). */
export function zoneCity(timeZone: string): string {
  const city = timeZone.split('/').pop() ?? timeZone
  return city.replace(/_/g, ' ')
}

/** A timestamp formatted in the WORKSPACE's time zone (international workspaces are not on Dhaka time). */
export function formatWhen(value: string | Date | number, style: WhenStyle, timeZone: string): string {
  const d = toDate(value)
  if (Number.isNaN(d.getTime())) return '—'
  if (style === 'relative') return formatRelative(d)
  return formatDateTime(d, style, { timeZone })
}

export function When({
  value,
  format = 'datetime',
  timeZone,
  className,
}: {
  value: string | Date | number | null | undefined
  format?: WhenStyle
  timeZone: string
  className?: string
}) {
  if (value === null || value === undefined || value === '') return <span className="text-fg-faint">—</span>
  const d = toDate(value)
  if (Number.isNaN(d.getTime())) return <span className="text-fg-faint">—</span>
  return (
    <time
      dateTime={d.toISOString()}
      title={`${formatDateTime(d, 'datetime', { timeZone })} (${zoneCity(timeZone)} time)`}
      className={className ?? 'whitespace-nowrap'}
    >
      {formatWhen(d, format, timeZone)}
    </time>
  )
}

/** YYYY-MM-DD of an instant in a time zone (the value of a date input). */
export function isoDay(d: Date, timeZone: string): string {
  const p = wallClock(d, timeZone)
  return `${p.year}-${String(p.month).padStart(2, '0')}-${String(p.day).padStart(2, '0')}`
}

function wallClock(d: Date, timeZone: string) {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat('en-US', {
      timeZone,
      hourCycle: 'h23',
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
      second: 'numeric',
    })
      .formatToParts(d)
      .map((x) => [x.type, Number(x.value)]),
  ) as Record<string, number>
  return { year: parts.year!, month: parts.month!, day: parts.day!, hour: parts.hour! % 24, minute: parts.minute!, second: parts.second! }
}

/** Milliseconds the zone's wall clock is ahead of UTC at instant `t`. */
function zoneOffset(t: number, timeZone: string): number {
  const w = wallClock(new Date(t), timeZone)
  return Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second) - Math.floor(t / 1000) * 1000
}

/**
 * The instant a calendar day (YYYY-MM-DD) starts in the workspace's zone, as RFC 3339. The server reads a bare date
 * as UTC midnight, which is 6 h off in Dhaka and up to 11 h in Sydney, so filters send instants.
 */
export function zonedDayStart(day: string, timeZone: string): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!m) return undefined
  const guess = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  let t = guess - zoneOffset(guess, timeZone)
  // a DST change between the guess and the answer: correct once with the offset at the answer
  t = guess - zoneOffset(t, timeZone)
  return new Date(t).toISOString()
}

/** The instant the day AFTER `day` starts (an exclusive end for "up to and including `day`"). */
export function zonedDayEnd(day: string, timeZone: string): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!m) return undefined
  const next = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + 1))
  return zonedDayStart(next.toISOString().slice(0, 10), timeZone)
}
