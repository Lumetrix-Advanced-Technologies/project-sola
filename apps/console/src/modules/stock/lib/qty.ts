import { groupDigits } from '@owletly/ui'

/**
 * Quantities arrive as decimal strings ("12", "0.5", "-3", at most 4 decimals). Maths runs on scaled integers
 * (× 10⁴) so sums of many quants never drift.
 */
const SCALE = 10_000

export function qtyToScaled(q: string | number | null | undefined): number {
  if (q === null || q === undefined || q === '') return 0
  const n = typeof q === 'number' ? q : Number(q)
  return Number.isFinite(n) ? Math.round(n * SCALE) : 0
}

export function scaledToNumber(s: number): number {
  return s / SCALE
}

export function qtyNumber(q: string | number | null | undefined): number {
  return scaledToNumber(qtyToScaled(q))
}

export function sumQty(values: Array<string | number | null | undefined>): number {
  return scaledToNumber(values.reduce<number>((acc, v) => acc + qtyToScaled(v), 0))
}

/** 1250 → "1,250"; 1.5 → "1.5"; lakh grouping like money (brand §8.9). */
export function formatQty(q: string | number | null | undefined): string {
  const n = qtyNumber(q)
  const neg = n < 0
  const abs = Math.abs(n)
  const whole = Math.trunc(abs)
  const frac = Math.round((abs - whole) * SCALE)
  let out = groupDigits(String(whole), 'indian')
  if (frac) out += `.${String(frac).padStart(4, '0').replace(/0+$/, '')}`
  return neg ? `-${out}` : out
}

/** "12" with a unit: "12 pcs". */
export function formatQtyUnit(q: string | number | null | undefined, uom?: string): string {
  return uom ? `${formatQty(q)} ${uom}` : formatQty(q)
}

/** "1 unit", "3 units", "1.5 units" (singular only for exactly one). */
export function formatUnits(q: string | number | null | undefined): string {
  return `${formatQty(q)} ${qtyNumber(q) === 1 ? 'unit' : 'units'}`
}

/** A typed quantity → API value, or null when it is not a number with ≤ 4 decimals. */
export function parseQtyInput(raw: string, { allowNegative = false, allowZero = false } = {}): string | null {
  const s = raw
    .trim()
    .replace(/,/g, '')
    .replace(/[০-৯]/g, (d) => String('০১২৩৪৫৬৭৮৯'.indexOf(d)))
  if (!/^-?\d+(\.\d{1,4})?$/.test(s)) return null
  const n = Number(s)
  if (!allowNegative && n < 0) return null
  if (!allowZero && n === 0) return null
  return s
}
