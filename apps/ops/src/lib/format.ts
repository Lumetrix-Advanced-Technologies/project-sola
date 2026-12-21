/** Small, ops-specific formatters. Money and dates come from @owletly/ui (Money, DateTime). */

const nf = new Intl.NumberFormat('en-IN')

/** 1234567 → "12,34,567" (lakh grouping, Latin digits: operators copy these). */
export function count(n: number | null | undefined): string {
  if (n === null || n === undefined || Number.isNaN(n)) return '—'
  return nf.format(n)
}

/** "1 tenant" / "3 tenants". */
export function plural(n: number, one: string, many = `${one}s`): string {
  return `${count(n)} ${n === 1 ? one : many}`
}

/** Seconds → "45 s", "12 min", "3 h 5 min", "2 d 4 h". */
export function seconds(s: number | null | undefined): string {
  if (s === null || s === undefined || Number.isNaN(s)) return '—'
  const v = Math.max(0, Math.round(s))
  if (v < 60) return `${v} s`
  const m = Math.floor(v / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 24) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d} d ${h % 24} h` : `${d} d`
}

/** Go time.Duration (nanoseconds) → human string. */
export function goDuration(ns: number | null | undefined): string {
  if (ns === null || ns === undefined) return '—'
  if (ns < 1e6) return `${Math.round(ns / 1e3)} µs`
  if (ns < 1e9) return `${Math.round(ns / 1e6)} ms`
  return seconds(ns / 1e9)
}

/** Events per minute with one decimal below 10. */
export function rate(n: number): string {
  return n < 10 ? n.toFixed(1) : count(Math.round(n))
}

/** "credentials.steadfast.api_key" → "credentials › steadfast › api key" */
export function humanPath(p: string): string {
  return p.split('.').map((s) => s.replace(/_/g, ' ')).join(' › ')
}

/** A UUID shortened for dense tables (full value stays available on hover/copy). */
export function shortId(id: string | null | undefined): string {
  if (!id) return '—'
  return id.length > 13 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id
}

/** Split a namespaced key: "shield.voice_ai" → ["shield", "voice_ai"]. */
export function splitKey(key: string): [string, string] {
  const i = key.indexOf('.')
  return i < 0 ? ['', key] : [key.slice(0, i), key.slice(i + 1)]
}
