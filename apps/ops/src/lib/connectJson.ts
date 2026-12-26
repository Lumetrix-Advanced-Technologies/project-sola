// Defensive reads of untyped JSON for connect's ops views (connect.ts, connectReads.ts and the files beside it).
// ───────────────────────────── defensive JSON ─────────────────────────────

export type Obj = Record<string, unknown>
export const isObj = (v: unknown): v is Obj => v !== null && typeof v === 'object' && !Array.isArray(v)
export const num = (v: unknown, d = 0): number => (typeof v === 'number' && Number.isFinite(v) ? v : d)
export const optNum = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
export const str = (v: unknown, d = ''): string => (typeof v === 'string' ? v : d)
export const optStr = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null)
export const bool = (v: unknown): boolean => v === true
export const optBool = (v: unknown): boolean | null => (typeof v === 'boolean' ? v : null)
export const strArr = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])
export const objArr = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : [])
export const counts = (v: unknown): Record<string, number> => {
  const out: Record<string, number> = {}
  if (isObj(v)) for (const [k, n] of Object.entries(v)) if (typeof n === 'number' && Number.isFinite(n)) out[k] = n
  return out
}
export const dataOf = (raw: unknown): Obj[] => objArr(isObj(raw) ? raw.data : null)
export const nextCursor = (raw: unknown): string | null => (isObj(raw) ? optStr(raw.next_cursor) : null)

/** An actor as the server writes it ("platform_admin:<id> (Owletly Ops)", "user:<id> (Nusrat Jahan)", "seed"): the name. */
export function actorName(s: string | null | undefined): string | null {
  if (!s) return null
  const m = /\(([^()]+)\)\s*$/.exec(s)
  if (m?.[1]) return m[1].trim()
  return /^[a-z_]+:[0-9a-f-]{8,}$/i.test(s) ? null : s
}
