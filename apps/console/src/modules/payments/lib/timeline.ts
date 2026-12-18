import type { MoneyValue } from '@owletly/sdk'
import type { AttemptDetail } from '@owletly/sdk/modules/payments'
import { DISPUTE_STATUS, humanize, providerLabel } from './labels'
import { PROBLEM_TEXT } from './problem'

export type TimelineKind = 'created' | 'action' | 'authorised' | 'captured' | 'finished' | 'refund' | 'dispute' | 'webhook' | 'synced'

export interface TimelineEntry {
  id: string
  at: string
  kind: TimelineKind
  title: string
  detail?: string
  amount?: MoneyValue
  /** ok / down / neutral, for the dot colour (always paired with the title). */
  tone: 'ok' | 'down' | 'neutral' | 'info' | 'degraded'
}

const FINISH_TITLE: Record<string, { title: string; tone: TimelineEntry['tone'] }> = {
  failed: { title: 'Payment failed', tone: 'down' },
  expired: { title: 'Payment link expired', tone: 'neutral' },
  cancelled: { title: 'Cancelled', tone: 'neutral' },
  voided: { title: 'Voided at the provider', tone: 'neutral' },
  refunded: { title: 'Fully refunded', tone: 'neutral' },
}

/**
 * Refund refusals the merchant can act on: the next step instead of a bare code (BUG-0505; an automatic refund, such
 * as a cancelled order's, shows its refusal only here).
 */
const REFUND_NEXT_STEP: Record<string, string | undefined> = {
  refund_window_closed: PROBLEM_TEXT.refund_window_closed,
  insufficient_provider_balance: PROBLEM_TEXT.insufficient_provider_balance,
}

/** Webhook event types as one line ("payment.succeeded" → "Provider reported: payment succeeded"). */
function webhookTitle(type: string, provider: string): string {
  return `${providerLabel(provider)} reported: ${humanize(type).toLowerCase()}`
}

/**
 * The attempt's story, oldest first: created, payer sent to the provider page, authorised, paid, refunds,
 * disputes, provider notifications (verified or pulled) and closure. Built only from what the server recorded.
 */
export function buildTimeline(a: AttemptDetail): TimelineEntry[] {
  const out: TimelineEntry[] = []
  const who = a.created_by ? createdByText(a.created_by) : undefined
  out.push({ id: 'created', at: a.created_at, kind: 'created', title: `Payment #${a.number} created`, detail: who, amount: a.amount, tone: 'neutral' })
  if (a.authorised_at) out.push({ id: 'authorised', at: a.authorised_at, kind: 'authorised', title: 'Payer approved the payment', tone: 'info' })
  if (a.captured_at) {
    out.push({
      id: 'captured',
      at: a.captured_at,
      kind: 'captured',
      title: a.late_capture ? 'Paid after the payment was closed' : 'Paid',
      detail: a.late_capture ? 'The provider took the money after Owletly had closed this payment. Check the order, then refund or keep it.' : undefined,
      amount: a.amount_captured,
      tone: a.late_capture ? 'degraded' : 'ok',
    })
  }
  for (const r of a.refunds) {
    const status = r.status === 'succeeded' ? 'Refunded' : r.status === 'pending' ? 'Refund requested' : 'Refund failed'
    const origin =
      r.origin === 'provider'
        ? ` in the ${providerLabel(a.provider)} dashboard`
        : r.origin === 'manual'
          ? r.status === 'pending'
            ? `: waiting for the refund in the ${providerLabel(a.provider)} merchant panel`
            : ` in the ${providerLabel(a.provider)} merchant panel`
          : ''
    out.push({
      id: `refund-${r.id}`,
      at: r.completed_at ?? r.created_at,
      kind: 'refund',
      title: `${status}${origin}`,
      detail:
        [r.reason, r.failure_code ? (REFUND_NEXT_STEP[r.failure_code] ?? `Code ${r.failure_code}`) : '']
          .filter(Boolean)
          .join('. ') || undefined,
      amount: r.amount,
      tone: r.status === 'failed' ? 'down' : r.status === 'pending' ? 'info' : 'neutral',
    })
  }
  for (const d of a.disputes) {
    out.push({ id: `dispute-${d.id}`, at: d.opened_at, kind: 'dispute', title: 'Dispute opened by the shopper’s bank', detail: d.reason ? humanize(d.reason) : undefined, amount: d.amount, tone: 'down' })
    if (d.closed_at) {
      out.push({
        id: `dispute-${d.id}-closed`,
        at: d.closed_at,
        kind: 'dispute',
        title: `Dispute ${DISPUTE_STATUS[d.status]?.label.toLowerCase() ?? d.status}`,
        amount: d.amount,
        tone: d.status === 'won' ? 'ok' : d.status === 'lost' ? 'down' : 'neutral',
      })
    }
  }
  for (const w of a.webhooks) {
    out.push({
      id: `hook-${w.id}`,
      at: w.received_at,
      kind: 'webhook',
      title: webhookTitle(w.type, w.provider),
      detail: w.verified ? 'Signed notification, checked by Owletly.' : 'Unsigned notice: Owletly checked the payment with the provider before using it.',
      tone: w.status === 'failed' ? 'down' : 'neutral',
    })
  }
  if (a.finished_at && FINISH_TITLE[a.status]) {
    const f = FINISH_TITLE[a.status]!
    out.push({
      id: 'finished',
      at: a.finished_at,
      kind: 'finished',
      title: f.title,
      detail: a.failure_message || (a.failure_code ? `Code ${a.failure_code}` : undefined),
      tone: f.tone,
    })
  }
  // Stable chronological order; equal times keep the logical order above.
  return out.map((e, i) => ({ e, i })).sort((x, y) => Date.parse(x.e.at) - Date.parse(y.e.at) || x.i - y.i).map((x) => x.e)
}

/** "user:<id> (Nusrat)" / "system:checkout-link:… (customer via checkout link)" → words. */
export function createdByText(actor: string): string {
  const named = /\(([^)]+)\)\s*$/.exec(actor)
  if (named) return `By ${named[1]}`
  if (actor.startsWith('system:seed')) return 'Demo data'
  if (actor.startsWith('system:')) return 'By Owletly'
  if (actor.startsWith('user:')) return 'By a teammate'
  if (actor.startsWith('apikey:') || actor.startsWith('api_key:')) return 'By an API key'
  return actor
}
