/**
 * Asia/Dhaka helpers. Dhaka is UTC+6 all year (no DST), so wall-clock ↔ instant conversion is a fixed offset; the
 * API accepts RFC 3339 with "+06:00" and date-only "YYYY-MM-DD" (read in the tenant's pricing zone).
 */
export const DHAKA_OFFSET_MIN = 6 * 60
const OFFSET_MS = DHAKA_OFFSET_MIN * 60_000

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

/** The Dhaka wall clock of an instant, as a UTC-based Date whose getUTC* fields read as Dhaka time. */
function shifted(d: Date): Date {
  return new Date(d.getTime() + OFFSET_MS)
}

/** Instant → "YYYY-MM-DD" in Dhaka. */
export function dhakaDate(value: Date | string | number): string {
  const d = shifted(new Date(value))
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`
}

/** Instant → "YYYY-MM-DDTHH:mm" for <input type="datetime-local">, in Dhaka. */
export function toDhakaInput(value: Date | string | number | null | undefined): string {
  if (value === null || value === undefined || value === '') return ''
  const d0 = new Date(value)
  if (Number.isNaN(d0.getTime())) return ''
  const d = shifted(d0)
  return `${dhakaDate(d0)}T${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`
}

/** "YYYY-MM-DDTHH:mm" (Dhaka wall clock) → RFC 3339 with +06:00. Null when not a valid input. */
export function fromDhakaInput(input: string): string | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(input.trim())
  if (!m) return null
  const [, y, mo, d, h, mi] = m
  const probe = new Date(`${y}-${mo}-${d}T${h}:${mi}:00+06:00`)
  if (Number.isNaN(probe.getTime())) return null
  return `${y}-${mo}-${d}T${h}:${mi}:00+06:00`
}

/** The Dhaka calendar month (1–12) of an instant. */
export function dhakaMonth(value: Date | string | number): number {
  return shifted(new Date(value)).getUTCMonth() + 1
}

/** Start of a Dhaka calendar day ("YYYY-MM-DD") as an instant. */
export function dhakaDayStart(date: string): Date {
  return new Date(`${date}T00:00:00+06:00`)
}

/** Add whole days to a Dhaka date string. */
export function addDays(date: string, days: number): string {
  const d = new Date(`${date}T00:00:00Z`)
  d.setUTCDate(d.getUTCDate() + days)
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`
}

/** First day of the Dhaka month `offset` months from the month of `from`. */
export function monthStart(from: Date | string | number, offset = 0): string {
  const d = shifted(new Date(from))
  const t = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + offset, 1))
  return `${t.getUTCFullYear()}-${pad(t.getUTCMonth() + 1)}-01`
}

/** "in 12 min", "4 h 05 min", "2 days" / "03:41" for the last hour — TTL countdowns. */
export function formatCountdown(ms: number): string {
  if (ms <= 0) return 'now'
  const s = Math.floor(ms / 1000)
  if (s < 3600) return `${pad(Math.floor(s / 60))}:${pad(s % 60)}`
  const h = Math.floor(s / 3600)
  if (h < 48) return `${h} h ${pad(Math.floor((s % 3600) / 60))} min`
  return `${Math.floor(h / 24)} days`
}

/** Whole days between two Dhaka dates (b − a). */
export function daysBetween(a: string, b: string): number {
  return Math.round((new Date(`${b}T00:00:00Z`).getTime() - new Date(`${a}T00:00:00Z`).getTime()) / 86_400_000)
}
