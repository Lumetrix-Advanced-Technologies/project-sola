import type { Tone } from '@owletly/ui'
import type { AssistRequest, LastUnitDecision, ReconciliationItem, SettlementImport } from '@owletly/sdk/modules/connect'
import { infoOf } from './platforms'

/**
 * Words for connect's human-in-the-loop queues (alpha Phase 2): the last unit sold twice (NEW-10, P2g), settlement lines
 * Owletly could not book by itself (NEW-12, P2h) and "Assist me" requests (NEW-22, P2k). Pure, so they are tested.
 */

/** Why the winning order kept the last unit. */
export const LAST_UNIT_RULE: Record<LastUnitDecision['rule'], string> = {
  arrival: 'The other order reached Owletly first.',
  channel_time: 'Both arrived together; the other order was placed first on its channel.',
  channel_order: 'Both were placed at the same moment; your channel order decided.',
}

export const LAST_UNIT_STATUS: Record<LastUnitDecision['status'], { tone: Tone; label: string }> = {
  pending_approval: { tone: 'degraded', label: 'Waiting for you' },
  cancelling: { tone: 'info', label: 'Cancelling' },
  cancelled: { tone: 'neutral', label: 'Cancelled' },
  kept: { tone: 'ok', label: 'Both kept' },
  failed: { tone: 'down', label: 'Not cancelled' },
}

/**
 * The orders of a decision as the owner finds them on their channels: the channel's order number ("#DA-9499"), else
 * its id (a channel without numbers, or a server before 2026-12-08). `winner` is null when Owletly has no channel link
 * for the order that kept the unit (an order entered in Owletly itself).
 */
export function lastUnitOrders(
  d: Pick<LastUnitDecision, 'loser_platform' | 'loser_external_order_id' | 'loser_order_number' | 'winner_platform' | 'winner_external_order_id' | 'winner_order_number'>,
): { loser: string; winner: string | null } {
  const loserNo = d.loser_order_number?.trim() || d.loser_external_order_id
  const winnerNo = d.winner_order_number?.trim() || d.winner_external_order_id?.trim() || ''
  return {
    loser: `${infoOf(d.loser_platform).short} order ${loserNo}`,
    winner: d.winner_platform && winnerNo ? `${infoOf(d.winner_platform).short} order ${winnerNo}` : null,
  }
}

/** One sentence on what happened to the losing order, and what (if anything) the owner still has to do. */
export function lastUnitOutcome(d: Pick<LastUnitDecision, 'status' | 'action' | 'cancel_on_channel' | 'loser_platform' | 'error'>): string {
  const ch = infoOf(d.loser_platform).short
  switch (d.status) {
    case 'pending_approval':
      return `Cancelling on ${ch} can lower your seller rating there, so Owletly waits for you: cancel this order, or keep both if you can fulfil both.`
    case 'cancelling':
      return `Owletly is cancelling it on ${ch}.`
    case 'cancelled':
      return d.cancel_on_channel === 'by_hand'
        ? `Cancelled in Owletly. ${ch} has no way for Owletly to cancel it: cancel it in ${ch}’s seller centre too.`
        : d.action === 'auto_cancel'
          ? `Cancelled automatically on ${ch}: a cancellation there costs you nothing.`
          : `Cancelled on ${ch}, as you approved.`
    case 'kept':
      return 'You kept both orders.'
    case 'failed':
      return `${ch} did not accept the cancellation${d.error ? ` (${d.error})` : ''}. Cancel it in ${ch}’s seller centre.`
  }
}

export const RECON_REASON: Record<ReconciliationItem['reason'], { title: string; help: string }> = {
  no_order: { title: 'No matching order', help: 'The report names an order Owletly does not have. If it is yours, import it, then match again.' },
  amount_mismatch: { title: 'Amount differs', help: 'The report’s amount is not what the order says. Accept books the report’s amount; the difference goes to other income or a small expense.' },
  already_settled: { title: 'Already settled', help: 'This order was settled before. Ignore it, or check with the gateway if it really paid twice.' },
  currency_mismatch: { title: 'Another currency', help: 'The report is in another currency than the order. Check it with the gateway.' },
  refund_unrecorded: { title: 'Refund not in Owletly', help: 'The gateway refunded money Owletly has no refund for. Record the refund on the order, then match again.' },
  not_collected: { title: 'Not collected by this gateway', help: 'The order was not paid through this gateway. Ignore it, or check the gateway report.' },
  unknown_line: { title: 'Unknown line', help: 'A line Owletly cannot place (an adjustment or a fee without an order). Accept books it as reported.' },
}

/**
 * The server's own note on an item, as a sentence ("The order was settled already (payout)."), or null when the amounts
 * shown beside it already say it (the server writes those in minor units).
 */
export function reconDetail(i: Pick<ReconciliationItem, 'detail'>): string | null {
  const d = i.detail?.trim()
  if (!d || /settles -?\d+, Owletly expected -?\d+/.test(d)) return null
  const s = d.charAt(0).toUpperCase() + d.slice(1)
  return /[.!?]$/.test(s) ? s : `${s}.`
}

export const RECON_STATUS: Record<ReconciliationItem['status'], { tone: Tone; label: string }> = {
  open: { tone: 'degraded', label: 'Open' },
  accepted: { tone: 'ok', label: 'Booked as reported' },
  ignored: { tone: 'neutral', label: 'Ignored' },
  resolved: { tone: 'ok', label: 'Matched' },
}

/**
 * Which actions fit an open item (the server's rules): a line without an order cannot be matched again (409
 * not_retryable); another currency or an already-settled order cannot be booked as reported (409 not_acceptable).
 */
export function reconActions(i: Pick<ReconciliationItem, 'status' | 'reason' | 'external_order_id'>): { accept: boolean; ignore: boolean; retry: boolean } {
  if (i.status !== 'open') return { accept: false, ignore: false, retry: false }
  return { accept: i.reason !== 'currency_mismatch' && i.reason !== 'already_settled', ignore: true, retry: Boolean(i.external_order_id) }
}

export const SETTLEMENT_STATUS: Record<SettlementImport['status'], { tone: Tone; label: string }> = {
  booked: { tone: 'ok', label: 'Booked' },
  partial: { tone: 'degraded', label: 'Partly booked' },
  queued: { tone: 'degraded', label: 'Waiting for you' },
}

export const ASSIST_STATUS: Record<AssistRequest['status'], { tone: Tone; label: string }> = {
  open: { tone: 'info', label: 'Sent to Owletly' },
  in_progress: { tone: 'info', label: 'Owletly is helping' },
  done: { tone: 'ok', label: 'Done' },
  cancelled: { tone: 'neutral', label: 'Cancelled' },
}

/** The header the settlement CSV import expects (connect.importSettlementCsv). */
export const SETTLEMENT_CSV_HEADER = 'settlement_id,external_order_id,type,amount,currency,settled_at,description'

/** A quick check before upload: the header row is the expected one (the server checks everything else). */
export function settlementCsvProblem(csv: string): string | null {
  const text = csv.trim()
  if (!text) return 'Paste the report, or choose the CSV file.'
  const header = text.split(/\r?\n/)[0]!.trim().toLowerCase().replace(/\s+/g, '')
  if (header !== SETTLEMENT_CSV_HEADER) return `The first row must be: ${SETTLEMENT_CSV_HEADER}`
  if (text.split(/\r?\n/).filter((l) => l.trim()).length < 2) return 'The report has no lines under the header.'
  return null
}
