/**
 * Prices a cart exactly as sales will price the order (services/core/internal/modules/sales/pricing.go,
 * computePricing; sales.md §3), so a sale rung up offline shows, prints and pays the totals and the VAT split sales
 * records when it is replayed. The workspace's terms (VAT inclusive, the regime's rounding) come with the catalogue
 * (GET /v1/pos/registers/{id}/catalogue, `pricing`), the rate of each line too (`tax_rate_bp`: the one sales applies).
 *
 *   gross_i   = unit_price_i × qty_i                     (banker's rounding)
 *   amount_i  = gross_i − line_discount_i
 *   alloc_i   = the order discount allocated ∝ amount_i  (largest remainder, ties to the first line)
 *   taxable_i = amount_i − alloc_i
 *   tax_i     = inclusive ? taxable_i·r/(10000+r) : taxable_i·r/10000   (the regime's rounding)
 *   line_total_i = inclusive ? amount_i − tax_i : amount_i
 *   total     = Σ line_total_i − discount + Σ tax_i      (no delivery at the counter)
 *
 * Integer maths in BigInt throughout: money is minor units, quantities have four decimals (qty.Scale).
 */
import type { PricingTerms } from '@owletly/sdk/modules/pos'

/** Quantities carry four decimals (services/core/internal/platform/qty). */
export const QTY_SCALE = 10_000n

export interface PriceLineInput {
  productId: string
  /** Decimal string or number ("2", "1.5"). */
  qty: string | number
  unitPriceMinor: number
  /** The line's discount (total, not per unit). */
  discountMinor: number
  taxRateBp: number
}

export interface PricedLine {
  productId: string
  qty: string
  unitPriceMinor: number
  grossMinor: number
  /** What the customer saw for the line: gross − line discount. */
  amountMinor: number
  discountMinor: number
  /** This line's share of the order discount. */
  orderDiscountMinor: number
  taxRateBp: number
  taxMinor: number
  /** Excluding VAT, after the line discount (sales' OrderLine.LineTotal). */
  lineTotalMinor: number
}

export interface TaxSplit {
  rateBp: number
  /** Excluding VAT, after every discount. */
  baseMinor: number
  taxMinor: number
}

export interface Pricing {
  lines: PricedLine[]
  itemsTotalMinor: number
  subtotalMinor: number
  discountMinor: number
  taxMinor: number
  totalMinor: number
  /** The VAT split by rate (highest first), as a Mushak-6.3 receipt shows it. */
  taxes: TaxSplit[]
}

export class PricingError extends Error {
  constructor(
    readonly code: 'invalid_qty' | 'line_discount' | 'order_discount' | 'negative_total',
    message: string,
  ) {
    super(message)
  }
}

/** Parses a decimal quantity into scaled units (4 decimals); null when it is not one. */
export function parseQty(q: string | number): bigint | null {
  const s = typeof q === 'number' ? (Number.isFinite(q) ? q.toFixed(4) : '') : q.trim()
  const m = /^(\d+)(?:\.(\d{1,4}))?$/.exec(s)
  if (!m) return null
  return BigInt(m[1]!) * QTY_SCALE + BigInt((m[2] ?? '').padEnd(4, '0'))
}

/** parseQty for stock figures, which may be negative ("-2"). */
export function parseSignedQty(q: string | number): bigint | null {
  const s = typeof q === 'number' ? String(q) : q.trim()
  if (s.startsWith('-')) {
    const v = parseQty(s.slice(1))
    return v === null ? null : -v
  }
  return parseQty(s)
}

/** Formats scaled units as the API's decimal string ("2", "1.5"). */
export function formatQty(raw: bigint): string {
  const neg = raw < 0n
  const a = neg ? -raw : raw
  const whole = a / QTY_SCALE
  const frac = (a % QTY_SCALE).toString().padStart(4, '0').replace(/0+$/, '')
  return `${neg ? '-' : ''}${whole}${frac ? `.${frac}` : ''}`
}

const abs = (v: bigint) => (v < 0n ? -v : v)

/** n/d rounded half to even (banker's: money.MulFrac). */
function divHalfEven(n: bigint, d: bigint): bigint {
  if (d < 0n) return divHalfEven(-n, -d)
  const q = n / d
  const r = n % d
  const twice = abs(r) * 2n
  if (twice < d) return q
  const away = n < 0n ? q - 1n : q + 1n
  if (twice > d) return away
  return q % 2n === 0n ? q : away
}

/** n/d rounded half away from zero (taxpack.RoundHalfUp). */
function divHalfUp(n: bigint, d: bigint): bigint {
  if (d < 0n) return divHalfUp(-n, -d)
  const q = n / d
  const r = n % d
  if (abs(r) * 2n >= d) return n < 0n ? q - 1n : q + 1n
  return q
}

/** The VAT contained in (inclusive) or due on (exclusive) a taxable amount (sales' lineTax). */
export function lineTax(taxable: bigint, bp: number, inclusive: boolean, rounding: string): bigint {
  if (bp <= 0 || taxable === 0n) return 0n
  const b = BigInt(bp)
  const n = taxable * b
  const d = inclusive ? 10_000n + b : 10_000n
  return rounding === 'half_up' ? divHalfUp(n, d) : divHalfEven(n, d)
}

/** Splits total into parts proportional to weights (money.Allocate: largest remainder, ties to the lower index). */
export function allocate(total: bigint, weights: readonly bigint[]): bigint[] {
  const sum = weights.reduce((a, w) => a + w, 0n)
  if (weights.length === 0 || sum === 0n) return weights.map(() => 0n)
  const sign = total < 0n ? -1n : 1n
  const t = abs(total)
  const out = weights.map((w) => (t * w) / sum)
  const rems = weights.map((w, i) => ({ i, r: (t * w) % sum }))
  let left = t - out.reduce((a, v) => a + v, 0n)
  while (left > 0n) {
    let best = -1
    for (let j = 0; j < rems.length; j++) if (rems[j]!.r >= 0n && (best === -1 || rems[j]!.r > rems[best]!.r)) best = j
    out[rems[best]!.i]! += 1n
    rems[best]!.r = -1n
    left--
  }
  return out.map((v) => v * sign)
}

/** Prices a cart with the workspace's terms. Throws PricingError on what sales would refuse. */
export function priceCart(lines: readonly PriceLineInput[], orderDiscountMinor: number, terms: Pick<PricingTerms, 'vat_inclusive' | 'rounding'>): Pricing {
  const priced: PricedLine[] = []
  let itemsTotal = 0n
  const amounts: bigint[] = []
  for (const l of lines) {
    const q = parseQty(l.qty)
    if (q === null || q <= 0n) throw new PricingError('invalid_qty', 'A quantity is a positive number.')
    const gross = divHalfEven(BigInt(l.unitPriceMinor) * q, QTY_SCALE)
    const disc = BigInt(l.discountMinor)
    if (disc < 0n || disc > gross) throw new PricingError('line_discount', 'A line discount is between 0 and the line amount.')
    const amount = gross - disc
    amounts.push(amount)
    itemsTotal += amount
    priced.push({ productId: l.productId, qty: formatQty(q), unitPriceMinor: l.unitPriceMinor, grossMinor: Number(gross), amountMinor: Number(amount),
      discountMinor: l.discountMinor, orderDiscountMinor: 0, taxRateBp: l.taxRateBp, taxMinor: 0, lineTotalMinor: 0 })
  }
  const D = BigInt(orderDiscountMinor)
  if (D < 0n || D > itemsTotal) throw new PricingError('order_discount', 'The discount is at most the items total.')
  const alloc = D > 0n ? allocate(D, amounts) : amounts.map(() => 0n)
  let subtotal = 0n
  let tax = 0n
  const byRate = new Map<number, TaxSplit>()
  priced.forEach((l, i) => {
    const taxable = amounts[i]! - alloc[i]!
    const t = lineTax(taxable, l.taxRateBp, terms.vat_inclusive, terms.rounding)
    const lineTotal = terms.vat_inclusive ? amounts[i]! - t : amounts[i]!
    l.orderDiscountMinor = Number(alloc[i]!)
    l.taxMinor = Number(t)
    l.lineTotalMinor = Number(lineTotal)
    subtotal += lineTotal
    tax += t
    const s = byRate.get(l.taxRateBp) ?? { rateBp: l.taxRateBp, baseMinor: 0, taxMinor: 0 }
    s.baseMinor += Number(terms.vat_inclusive ? taxable - t : taxable)
    s.taxMinor += Number(t)
    byRate.set(l.taxRateBp, s)
  })
  const total = subtotal - D + tax
  if (total < 0n) throw new PricingError('negative_total', 'The total would be negative.')
  return {
    lines: priced,
    itemsTotalMinor: Number(itemsTotal),
    subtotalMinor: Number(subtotal),
    discountMinor: Number(D),
    taxMinor: Number(tax),
    totalMinor: Number(total),
    taxes: [...byRate.values()].sort((a, b) => b.rateBp - a.rateBp),
  }
}

/** "15%", "7.5%". */
export function rateLabel(bp: number): string {
  return `${(bp / 100).toLocaleString('en', { maximumFractionDigits: 2 })}%`
}
