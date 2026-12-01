/**
 * Preview of invoice line figures while a document is being typed. The server prices the lines (D-035,
 * half away from zero) and its numbers are the ones that post; this mirrors the per-line rule so the form
 * shows the same totals before saving.
 */

/** "12", "0.5", "1.2500" → quantity × 10 000 (null when not a number or more than 4 decimals). */
export function parseQty(input: string): bigint | null {
  const s = input.trim().replace(/,/g, '')
  const m = /^(\d+)(?:\.(\d{1,4}))?$/.exec(s)
  if (!m) return null
  return BigInt(m[1]!) * 10000n + BigInt((m[2] ?? '').padEnd(4, '0') || '0')
}

/** Round a/b half away from zero (b > 0). */
export function divRound(a: bigint, b: bigint): bigint {
  const neg = a < 0n
  const abs = neg ? -a : a
  const q = (abs * 2n + b) / (2n * b)
  return neg ? -q : q
}

export interface LineFigures {
  net: number
  tax: number
  total: number
}

/**
 * One line: amount = qty × unit price − discount; exclusive pricing adds tax on top, inclusive pricing
 * takes it out of the amount (net + tax = the amount exactly).
 */
export function lineFigures(qty4: bigint, unitPriceMinor: number, discountMinor: number, rateBps: number, inclusive: boolean): LineFigures {
  const amount = divRound(qty4 * BigInt(unitPriceMinor), 10000n) - BigInt(discountMinor)
  const rate = BigInt(rateBps)
  if (inclusive) {
    const net = divRound(amount * 10000n, 10000n + rate)
    return {
      net: Number(net),
      tax: Number(amount - net),
      total: Number(amount),
    }
  }
  const tax = divRound(amount * rate, 10000n)
  return { net: Number(amount), tax: Number(tax), total: Number(amount + tax) }
}
