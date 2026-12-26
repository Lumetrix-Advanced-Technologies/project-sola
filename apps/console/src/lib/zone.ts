import { DHAKA_TZ } from '@owletly/ui'
import { useMe } from './me'

/**
 * The workspace's calendar (D-024, BUG-1043): "today", "this week", date ranges and the wall clock of date-time inputs
 * are the workspace's own time zone (/me tenant.timezone, an IANA zone; Australia/Sydney for an Australian
 * workspace, with daylight saving), the zone the servers count days in. Asia/Dhaka when the workspace names none or
 * one this browser does not know, as on the server. Conversions go through Intl, so they are DST-aware; nothing here
 * assumes a fixed offset.
 */

/** A zone Intl knows: tz, else Asia/Dhaka. */
export function validZone(tz: string | null | undefined): string {
  if (!tz) return DHAKA_TZ
  try {
    new Intl.DateTimeFormat('en-GB', { timeZone: tz })
    return tz
  } catch {
    return DHAKA_TZ
  }
}

const dayFormats = new Map<string, Intl.DateTimeFormat>()
const partFormats = new Map<string, Intl.DateTimeFormat>()

function dayFormat(tz: string): Intl.DateTimeFormat {
  let f = dayFormats.get(tz)
  if (!f) {
    f = new Intl.DateTimeFormat('en-CA', { timeZone: tz, year: 'numeric', month: '2-digit', day: '2-digit' })
    dayFormats.set(tz, f)
  }
  return f
}

function partFormat(tz: string): Intl.DateTimeFormat {
  let f = partFormats.get(tz)
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', {
      timeZone: tz,
      hourCycle: 'h23',
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
      second: 'numeric',
    })
    partFormats.set(tz, f)
  }
  return f
}

/** The calendar day (YYYY-MM-DD) of an instant in tz; '' for an invalid instant. */
export function zoneDay(at: Date | string | number, tz: string): string {
  const d = at instanceof Date ? at : new Date(at)
  if (Number.isNaN(d.getTime())) return ''
  return dayFormat(validZone(tz)).format(d)
}

/** Today in tz, YYYY-MM-DD. */
export function zoneToday(tz: string, now: Date = new Date()): string {
  return zoneDay(now, tz)
}

/** tz's offset from UTC at instant ms (whole seconds), in milliseconds: +11 h for Sydney in December. */
function offsetMs(ms: number, tz: string): number {
  const p: Record<string, number> = {}
  for (const part of partFormat(tz).formatToParts(new Date(ms))) {
    if (part.type !== 'literal') p[part.type] = Number(part.value)
  }
  const wall = Date.UTC(p.year!, p.month! - 1, p.day!, p.hour! % 24, p.minute!, p.second!)
  return wall - Math.floor(ms / 1000) * 1000
}

const LOCAL_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/
const DAY_MS = 86_400_000

/**
 * A wall-clock "YYYY-MM-DDTHH:mm" in tz (a datetime-local input's value) → RFC 3339 instant; null when blank or not a
 * real date. A time skipped by a daylight-saving change moves forward by the change; a repeated time is its first.
 */
export function zonedLocalToIso(local: string, tz: string): string | null {
  const m = LOCAL_RE.exec(local)
  if (!m) return null
  const [y, mo, d, h, mi] = m.slice(1).map(Number) as [number, number, number, number, number]
  const wall = Date.UTC(y, mo - 1, d, h, mi)
  const probe = new Date(wall)
  if (Number.isNaN(wall) || h > 23 || mi > 59 || probe.getUTCFullYear() !== y || probe.getUTCMonth() !== mo - 1 || probe.getUTCDate() !== d) return null
  const zone = validZone(tz)
  // the offsets in force a day either side (a zone changes offset at most once a day): the instants they give whose
  // wall clock is the one asked for; none in a skipped hour (then the offset before the change: later), two in a
  // repeated one (the first)
  const candidates = [...new Set([-DAY_MS, 0, DAY_MS].map((shift) => offsetMs(wall + shift, zone)))].map((o) => wall - o)
  const exact = candidates.filter((at) => at + offsetMs(at, zone) === wall)
  const at = exact.length ? Math.min(...exact) : Math.max(...candidates)
  return new Date(at).toISOString()
}

/** RFC 3339 instant → wall-clock "YYYY-MM-DDTHH:mm" in tz for a datetime-local input ('' when blank or invalid). */
export function isoToZonedLocal(iso: string | null | undefined, tz: string): string {
  if (!iso) return ''
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return ''
  return new Date(t + offsetMs(t, validZone(tz))).toISOString().slice(0, 16)
}

/** The zone's city, as merchants say it: Asia/Dhaka → Dhaka, Australia/Sydney → Sydney, America/Los_Angeles → Los Angeles. */
export function zonePlace(tz: string): string {
  return (tz.split('/').pop() ?? tz).replace(/_/g, ' ')
}

/**
 * The workspace's zone (/me tenant.timezone; the console shell already fetches /me, so this is a cache hit). Asia/Dhaka
 * until /me answers, or when the workspace names no zone this browser knows.
 */
export function useWorkspaceZone(): string {
  const me = useMe()
  return validZone(me.data?.tenant?.timezone)
}

/** RFC 3339 → the value of an <input type="datetime-local"> in Asia/Dhaka (UTC+6, no DST): live's and play's schedules. */
export function toDhakaLocalInput(iso: string | null | undefined): string {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  return new Date(t + 6 * 3600_000).toISOString().slice(0, 16)
}

/** An <input type="datetime-local"> value read as Dhaka time → RFC 3339 UTC, or null when empty or invalid. */
export function fromDhakaLocalInput(v: string): string | null {
  if (!v) return null
  const t = Date.parse(`${v}:00+06:00`)
  return Number.isFinite(t) ? new Date(t).toISOString() : null
}
