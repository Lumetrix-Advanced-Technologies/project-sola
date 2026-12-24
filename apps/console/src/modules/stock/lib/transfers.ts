import type { TransferCount, TransferLine } from '@owletly/sdk/modules/stock'
import { qtyNumber, qtyToScaled, scaledToNumber } from './qty'

/**
 * The receive dialog of a branch transfer (stock B6) counts what arrived. A keyboard-wedge scanner types a barcode and
 * Enter into the scan field; each scan adds one to the line whose barcode, SKU or product id it is. Counts are plain
 * numbers keyed by line id; the body sends every line that was sent (the server refuses a count that leaves one out).
 */
export type Counts = Record<string, number>

function norm(s: string): string {
  return s.trim().toLowerCase()
}

/** The line a scanned or typed code names: its barcode first, then its SKU (case-insensitive). */
export function lineForCode(lines: TransferLine[], code: string): TransferLine | undefined {
  const c = norm(code)
  if (!c) return undefined
  return lines.find((l) => l.barcode !== null && norm(l.barcode) === c) ?? lines.find((l) => norm(l.sku) === c)
}

/** One scan: the counts with one more of the matching line, and that line (undefined when nothing on the transfer matches). */
export function applyScan(lines: TransferLine[], counts: Counts, code: string): { counts: Counts; line?: TransferLine } {
  const line = lineForCode(lines, code)
  if (!line) return { counts }
  return { counts: { ...counts, [line.id]: scaledToNumber(qtyToScaled(counts[line.id] ?? 0) + qtyToScaled(1)) }, line }
}

/** Every line counted as it was sent (the "everything arrived" shortcut). */
export function countsAsSent(lines: TransferLine[]): Counts {
  return Object.fromEntries(lines.map((l) => [l.id, qtyNumber(l.dispatched_qty)]))
}

/** The receive body: every line that was sent, with its count (0 when nothing of it was counted). */
export function receiveBody(lines: TransferLine[], counts: Counts): TransferCount[] {
  return lines.filter((l) => qtyNumber(l.dispatched_qty) > 0 || (counts[l.id] ?? 0) > 0).map((l) => ({ line_id: l.id, qty: String(counts[l.id] ?? 0) }))
}

/** received − sent for a line: negative is short (written off), positive a surplus (adjusted in). */
export function difference(line: TransferLine, counted: number): number {
  return scaledToNumber(qtyToScaled(counted) - qtyToScaled(line.dispatched_qty))
}

/** "2 short", "1 extra", "" (matches). */
export function differenceText(d: number): string {
  if (d === 0) return ''
  const n = Math.abs(d)
  return d < 0 ? `${n} short` : `${n} extra`
}

/** Short and surplus totals of a count, for the dialog's summary. */
export function countSummary(lines: TransferLine[], counts: Counts): { short: number; surplus: number } {
  let short = 0
  let surplus = 0
  for (const l of lines) {
    const d = qtyToScaled(difference(l, counts[l.id] ?? 0))
    if (d < 0) short -= d
    else surplus += d
  }
  return { short: scaledToNumber(short), surplus: scaledToNumber(surplus) }
}
