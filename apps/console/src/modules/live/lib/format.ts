/** Decimal-string quantity → display ("2.0000" → "2", "1.5" → "1.5"). */
export function qty(q: string | number | null | undefined): string {
  if (q === null || q === undefined || q === '') return '0'
  const n = typeof q === 'number' ? q : Number(q)
  if (!Number.isFinite(n)) return String(q)
  return Number.isInteger(n) ? String(n) : n.toFixed(2).replace(/\.?0+$/, '')
}

export function qtyNumber(q: string | number | null | undefined): number {
  const n = typeof q === 'number' ? q : Number(q ?? 0)
  return Number.isFinite(n) ? n : 0
}

/** Seconds → "4:05" (or "1:02:03" past an hour). Negative → "0:00". */
export function clock(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  const mm = h > 0 ? String(m).padStart(2, '0') : String(m)
  return `${h > 0 ? `${h}:` : ''}${mm}:${String(sec).padStart(2, '0')}`
}

/** Seconds → "32 min", "1 h 05 min", "45 s". */
export function duration(totalSeconds: number | null | undefined): string {
  if (totalSeconds === null || totalSeconds === undefined || !Number.isFinite(totalSeconds)) return '—'
  const s = Math.max(0, Math.round(totalSeconds))
  if (s < 60) return `${s} s`
  const m = Math.round(s / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  return `${h} h ${String(m % 60).padStart(2, '0')} min`
}

/** Basis points → "38%" / "38.5%". */
export function bpPercent(bp: number | null | undefined, digits = 0): string {
  if (bp === null || bp === undefined || !Number.isFinite(bp)) return '—'
  const v = (bp / 100).toFixed(digits)
  return `${digits > 0 ? v.replace(/\.0+$/, '') : v}%`
}

/**
 * Time left on a hold, 0..1 of its lifetime. `created` and `expires` are RFC 3339; `now` is ms. A hold with no
 * lifetime (bad data) reads as fully elapsed rather than dividing by zero.
 */
export function holdProgress(created: string, expires: string, now: number): { left: number; fraction: number } {
  const start = Date.parse(created)
  const end = Date.parse(expires)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) return { left: 0, fraction: 0 }
  const left = Math.max(0, (end - now) / 1000)
  return { left, fraction: Math.min(1, Math.max(0, (end - now) / (end - start))) }
}

/** Has the text any Bengali script? (lang="bn" switches to Hind Siliguri at ≥ 14 px.) */
export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && /[ঀ-৿]/.test(s))
}

/** RFC 3339 → value for <input type="datetime-local"> in Asia/Dhaka (UTC+6, no DST). */
export function toDhakaLocalInput(iso: string | null | undefined): string {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  return new Date(t + 6 * 3600_000).toISOString().slice(0, 16)
}

/** <input type="datetime-local"> value (read as Dhaka time) → RFC 3339 UTC, or null when empty/invalid. */
export function fromDhakaLocalInput(v: string): string | null {
  if (!v) return null
  const t = Date.parse(`${v}:00+06:00`)
  return Number.isFinite(t) ? new Date(t).toISOString() : null
}

const dhakaClock = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Dhaka', hour: 'numeric', minute: '2-digit', second: '2-digit', hour12: true })

/** "9:04:17 pm" in Asia/Dhaka: feed timestamps where seconds matter. */
export function dhakaTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const t = Date.parse(iso)
  return Number.isFinite(t) ? dhakaClock.format(t) : '—'
}

/** Stable simulator viewer id from a display name ("Rina Akter" → "sim-rina-akter"). */
export function simAuthorId(name: string): string {
  const slug = name
    .trim()
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[^\p{L}\p{N}]+/gu, '-')
    .replace(/^-+|-+$/g, '')
  return `sim-${slug || 'viewer'}`
}
