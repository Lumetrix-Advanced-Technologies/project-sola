/**
 * owlERP POS day on the ops tenant page (public beta B5): how a day of a workspace's counters reads. pos answers the
 * figures (contracts.POSDays, GET /ops/v1/tenants/{id}/pos/day); this file only words them. Counter payments are
 * record-only (D-587, D-1679): the cashier takes them on the merchant's own bKash QR or card terminal, and the
 * merchant's own statement imported in books is what confirms a wallet or card receipt.
 */
import type { PosDay, PosDayFigures, PosMethod } from '@owletly/sdk/modules/pos'
import { formatMoney } from '@owletly/ui'

export const POS_DAY_METHOD: Record<PosMethod, string> = {
  cash: 'Cash in the tills',
  merchant_bkash_qr: 'bKash (merchant’s own QR)',
  merchant_card_terminal: 'Card (merchant’s own terminal)',
  merchant_nagad: 'Nagad (merchant’s own number)',
}

export const posMethodLabel = (m: string): string => POS_DAY_METHOD[m as PosMethod] ?? m

export type Tone = 'ok' | 'degraded' | 'down' | 'neutral'

/**
 * The verdict of a day (or a branch's day): no session; off by an amount (till cash + recorded receipts ≠ sales, a
 * defect to report); reconciled with receipts still awaiting the merchant's statement; or reconciled and confirmed.
 */
export function posDayVerdict(f: PosDayFigures, currency: string): { tone: Tone; label: string; detail: string } {
  const money = (n: number) => formatMoney(n, { currency, fraction: 'auto' })
  if (f.sessions === 0) return { tone: 'neutral', label: 'No sessions', detail: 'No register opened a session on this day.' }
  if (!f.reconciled) {
    return {
      tone: 'down',
      label: `Off by ${money(Math.abs(f.difference_minor))}`,
      detail: `Till cash and recorded receipts come to ${money(f.till_cash_minor + f.recorded_receipts_minor)}, the sales less refunds to ${money(f.net_minor)}. The counter’s records disagree with themselves: report it to the owlERP team.`,
    }
  }
  if (f.awaiting_count > 0) {
    return {
      tone: 'degraded',
      label: 'Reconciled, statements pending',
      detail: `${f.awaiting_count} wallet or card ${f.awaiting_count === 1 ? 'receipt' : 'receipts'} (${money(f.awaiting_minor)}) not yet matched to the merchant’s own statement in books.`,
    }
  }
  return { tone: 'ok', label: 'Reconciled', detail: 'Till cash and the recorded receipts equal the sales; every wallet and card receipt is on a statement.' }
}

/** The branches worth a row: more than one, or one whose figures differ from the total (never: one branch is the total). */
export const branchRows = (d: PosDay): PosDayFigures[] => (d.branches.length > 1 ? d.branches : [])

/** The variance in words (negative = short). */
export function varianceText(minor: number, currency: string): string {
  if (minor === 0) return 'none'
  const m = formatMoney(Math.abs(minor), { currency, fraction: 'auto' })
  return minor < 0 ? `${m} short` : `${m} over`
}
