/**
 * How the payments of a sale settle its total — the server's rule (pos domain.go, settle), so the till shows the
 * change it will record: card and wallet payments count at face value and never exceed what is due (no change from a
 * terminal or a QR); cash covers the rest and its surplus is the change, taken from the last cash payment first.
 *
 * Every counter payment is recorded, never taken by Owletly (D-587, D-1679): the customer pays the merchant's own bKash
 * QR or number, or the merchant's own card terminal, and the cashier records the reference.
 */
import type { PosMethod, TenderInput } from '@owletly/sdk/modules/pos'

export interface Settlement {
  /** Per payment, what it pays of the total (cash: net of the change). */
  applied: number[]
  tendered: number
  change: number
  /** What is still to pay (0 once settled). */
  dueMinor: number
  /** Why it cannot be completed: underpaid, a card or wallet payment over what is due, or a missing reference. */
  problem: '' | 'underpaid' | 'change_without_cash' | 'reference_required' | 'invalid_amount'
}

export function settle(total: number, payments: readonly TenderInput[]): Settlement {
  const out: Settlement = { applied: payments.map(() => 0), tendered: 0, change: 0, dueMinor: 0, problem: '' }
  let nonCash = 0
  let cash = 0
  for (const [i, p] of payments.entries()) {
    if (!(p.amount_minor > 0) || !Number.isInteger(p.amount_minor)) return { ...out, problem: 'invalid_amount' }
    if (p.method !== 'cash' && !(p.reference ?? '').trim()) out.problem ||= 'reference_required'
    out.tendered += p.amount_minor
    if (p.method === 'cash') cash += p.amount_minor
    else {
      nonCash += p.amount_minor
      out.applied[i] = p.amount_minor
    }
  }
  if (nonCash > total) return { ...out, problem: 'change_without_cash' }
  if (nonCash + cash < total) return { ...out, dueMinor: total - nonCash - cash, problem: out.problem || 'underpaid' }
  out.change = nonCash + cash - total
  let left = out.change
  for (let i = payments.length - 1; i >= 0; i--) {
    const p = payments[i]!
    if (p.method !== 'cash') continue
    const give = Math.min(left, p.amount_minor)
    out.applied[i] = p.amount_minor - give
    left -= give
  }
  return out
}

/** The cash the sale leaves in the till (its cash payments after the change). */
export function cashApplied(payments: readonly TenderInput[], s: Settlement): number {
  return payments.reduce((n, p, i) => (p.method === 'cash' ? n + (s.applied[i] ?? 0) : n), 0)
}

/** Notes a customer is likely to hand over for a total (৳): the exact amount, then round notes above it. */
export function quickTenders(totalMinor: number): number[] {
  const out = [totalMinor]
  for (const note of [10_000, 50_000, 100_000]) { // ৳100, ৳500, ৳1,000
    const up = Math.ceil(totalMinor / note) * note
    if (up > totalMinor && !out.includes(up)) out.push(up)
  }
  return out.slice(0, 4)
}

/** The methods a register takes, in the till's order (Nagad is refused by the server while its flag is off: D-1679, D-1120). */
export function registerMethods(methods: readonly PosMethod[]): PosMethod[] {
  const order: PosMethod[] = ['cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad']
  return order.filter((m) => methods.includes(m))
}
