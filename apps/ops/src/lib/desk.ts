/**
 * The billing desk's queues, as billing's manifest actions return them (services/core billing):
 *
 *  - VAT withholding (founders P2-07, D-1053; alpha-plan P2u; withholding.go): Bangladeshi workspaces that declare they
 *    withhold VAT at source wait for an operator's review (BIN plus the NBR register; billing.review_withholding,
 *    dangerous, per workspace); invoices paid net of VAT need a Mushak-6.6 certificate within certificate_days (30),
 *    and a NAMED person chases the late ones (settings withholding.chaser_name / chaser_email);
 *  - refunds (founders P2-09, D-1060; refunds.go): duplicate payments go back to the paying wallet or card unless the
 *    merchant asks IN WRITING for a credit; the ones the provider could not refund wait for an operator
 *    (billing.resolve_refund: retry, refunded by hand with its reference, or credit with the written request's
 *    reference).
 *
 * Pure helpers; the pages run the actions.
 */

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

export interface WithholdingReview {
  tenant_id: string
  workspace: string
  legal_name: string
  tax_id: string
  bin_valid: boolean
  withholding_review: string
  declared_at?: string
}

export interface PendingCertificate {
  tenant_id: string
  workspace: string
  invoice_id: string
  number: string
  vat_withheld_minor: number
  currency: string
  paid_at: string
  due_at: string
  late: boolean
  reminded_at?: string
  overdue_notified_at?: string
  customer_bin: string
  customer_name: string
}

export interface WithholdingQueue {
  reviews: WithholdingReview[]
  late: PendingCertificate[]
  upcoming: PendingCertificate[]
  chaser: { name: string; email: string; named: boolean }
  certificateDays: number
}

const arr = <T,>(v: unknown): T[] => (Array.isArray(v) ? (v.filter(isObj) as T[]) : [])

/** billing.withholding_queue's result. */
export function parseWithholdingQueue(result: unknown): WithholdingQueue {
  const r = isObj(result) ? result : {}
  const chaser = isObj(r.chaser) ? r.chaser : {}
  return {
    reviews: arr<WithholdingReview>(r.reviews),
    late: arr<PendingCertificate>(r.late_certificates),
    upcoming: arr<PendingCertificate>(r.upcoming_certificates),
    chaser: {
      name: typeof chaser.name === 'string' ? chaser.name : '',
      email: typeof chaser.email === 'string' ? chaser.email : '',
      named: chaser.named === true,
    },
    certificateDays: typeof r.certificate_days === 'number' ? r.certificate_days : 30,
  }
}

/** Whole days from `now` to `due` (negative: late by that many days). */
export function daysUntil(due: string, now: Date = new Date()): number {
  const ms = Date.parse(due) - now.getTime()
  return Number.isNaN(ms) ? 0 : Math.floor(ms / 86_400_000)
}

/** "due in 5 days", "due today", "3 days late". */
export function dueLabel(due: string, now: Date = new Date()): string {
  const d = daysUntil(due, now)
  if (d < 0) return `${-d} ${-d === 1 ? 'day' : 'days'} late`
  if (d === 0) return 'due today'
  return `due in ${d} ${d === 1 ? 'day' : 'days'}`
}

/** A Bangladeshi BIN as billing accepts it (9 to 13 digits once spaces, '-' and '/' are removed). */
export function binDigits(s: string): string {
  return s.replace(/[\s/-]/g, '')
}

export const REVIEW_LOOK: Record<string, { label: string; tone: 'degraded' | 'down' | 'neutral' }> = {
  '': { label: 'Waiting for review', tone: 'degraded' },
  pending: { label: 'Waiting for review', tone: 'degraded' },
  rejected: { label: 'Rejected', tone: 'down' },
}

// ── refunds ─────────────────────────────────────────────────────────────────────────────────────

export type RefundStatus = 'pending' | 'refunded' | 'manual_required' | 'credit_requested' | 'failed'

export interface RefundRow {
  id: string
  tenant_id: string
  invoice_id?: string
  reason: string
  provider: string
  payment_ref: string
  amount_minor: number
  currency: string
  status: RefundStatus | string
  provider_refund_id?: string
  written_request_ref?: string
  failure?: string
  attempts: number
  resolved_at?: string
  resolved_by?: string
  created_at: string
}

export const REFUND_LOOK: Record<string, { label: string; tone: 'ok' | 'degraded' | 'down' | 'neutral' | 'info' }> = {
  pending: { label: 'Refunding', tone: 'info' },
  refunded: { label: 'Refunded', tone: 'ok' },
  manual_required: { label: 'Needs you', tone: 'degraded' },
  credit_requested: { label: 'Credit (asked in writing)', tone: 'neutral' },
  failed: { label: 'Failed', tone: 'down' },
}

export const REFUND_REASON: Record<string, string> = {
  duplicate_subscription: 'Paid twice',
  closed_invoice: 'Paid a closed invoice',
}

/** Refunds an operator must act on: the provider could not refund them, or they failed. */
export function needsOperator(r: Pick<RefundRow, 'status'>): boolean {
  return r.status === 'manual_required' || r.status === 'failed'
}

export type Resolution = 'retry' | 'refunded' | 'credit'

/** billing.resolve_refund's input, or what is missing: a reference for a refund by hand, the written request for a credit. */
export function resolutionInput(
  refundId: string,
  resolution: Resolution,
  reference: string,
  writtenRequestRef: string,
): { input: Record<string, string> } | { error: string } {
  const ref = reference.trim()
  const written = writtenRequestRef.trim()
  if (resolution === 'refunded' && !ref) return { error: 'Give the provider’s reference for the refund you made by hand.' }
  if (resolution === 'credit' && !written) return { error: 'A credit needs the merchant’s written request (P2-09): give its reference, such as the email’s date and subject.' }
  const input: Record<string, string> = { refund_id: refundId, resolution }
  if (ref) input.reference = ref
  if (resolution === 'credit') input.written_request_ref = written
  return { input }
}
