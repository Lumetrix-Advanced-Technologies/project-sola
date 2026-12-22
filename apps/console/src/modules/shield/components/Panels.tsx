import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { ChevronDown, Clock, ExternalLink, Hash, Keyboard, MapPin } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type AttemptDetail } from '@owletly/sdk/modules/payments'
import { salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type AdvancePayment, type Shipment, type VoiceCall } from '@owletly/sdk/modules/shield'
import { Button, CopyButton, DateTime, Dialog, Field, Input, Money, Textarea, cn, currencySymbol, formatMoney, parseMoneyInput, useToast } from '@owletly/ui'
import { ADVANCE_PROVIDER, ADVANCE_STATUS, CALL_STATUS, SHIPMENT_STATUS, VOICE_OUTCOME, courierLabel, courierStatusLabel, refundOutsideText } from '../lib/labels'
import { duration } from '../lib/format'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useNow } from '../lib/time'
import { Bn, LabelPill } from './bits'
import { ModeBadge, PaymentStatusPill, RefundStatusPill } from '../../payments/components/bits'
import { providerLabel } from '../../payments/lib/labels'
import { manualRef } from '../../payments/lib/refunds'

/** One call attempt: status, outcome, timing, and on demand the Bengali script, keys pressed and transcript. */
export function CallAttempt({ call, max }: { call: VoiceCall; max?: number }) {
  const [open, setOpen] = useState(false)
  const st = CALL_STATUS[call.status]
  const turns = call.script?.turns ?? []
  const hasDetail = turns.length > 0 || call.transcript || call.dtmf || call.new_address
  return (
    <li className="rounded-md border border-line bg-surface">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-3 py-2.5">
        <span className="text-sm font-medium tabular-nums text-fg">
          Attempt {call.attempt}
          {max ? <span className="font-normal text-fg-subtle"> of {max}</span> : null}
        </span>
        {st ? <LabelPill label={st} /> : <span className="text-xs">{call.status}</span>}
        {call.outcome ? <span className="text-xs text-fg-muted">{VOICE_OUTCOME[call.outcome] ?? call.outcome}</span> : null}
        <span className="ml-auto flex items-center gap-3 text-xs text-fg-subtle">
          {call.duration_s !== null ? <span className="tabular-nums">{duration(call.duration_s)}</span> : null}
          <DateTime value={call.started_at ?? call.created_at} />
        </span>
      </div>
      {hasDetail ? (
        <>
          <button
            type="button"
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
            className="flex w-full items-center gap-1.5 border-t border-line px-3 py-1.5 text-left text-xs text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--shield-ink)]"
          >
            <ChevronDown className={cn('size-3.5 transition-transform', open && 'rotate-180')} aria-hidden="true" />
            {open ? 'Hide the call script' : 'Show the call script'}
            {call.script?.language ? <span className="text-fg-subtle">({call.script.language === 'bn' ? 'Bengali' : 'English'})</span> : null}
          </button>
          {open ? (
            <div className="flex flex-col gap-3 border-t border-line bg-surface-2/40 px-3 py-3">
              {turns.length ? (
                <ol className="flex list-decimal flex-col gap-1.5 pl-5 text-fg" aria-label="Script lines: the opening, then each answer branch">
                  {turns.map((t, i) => (
                    <Bn key={i} as="li" className="text-sm">
                      {t}
                    </Bn>
                  ))}
                </ol>
              ) : null}
              <dl className="grid min-w-0 gap-1.5 text-xs text-fg-muted sm:grid-cols-2">
                {call.dtmf ? (
                  <div className="flex min-w-0 items-center gap-1.5">
                    <Keyboard className="size-3.5 shrink-0" aria-hidden="true" />
                    <dt className="shrink-0">Keys pressed</dt>
                    <dd className="font-mono text-fg">{call.dtmf}</dd>
                  </div>
                ) : null}
                {call.provider_call_id ? (
                  <div className="flex min-w-0 items-center gap-1.5">
                    <Hash className="size-3.5 shrink-0" aria-hidden="true" />
                    <dt className="shrink-0">Call id</dt>
                    <dd className="min-w-0 truncate font-mono text-fg" title={call.provider_call_id}>
                      {call.provider_call_id}
                    </dd>
                  </div>
                ) : null}
                {call.new_address ? (
                  <div className="flex min-w-0 items-start gap-1.5 sm:col-span-2">
                    <MapPin className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
                    <dt className="shrink-0">New address</dt>
                    <dd className="min-w-0 text-fg">
                      <Bn>{call.new_address}</Bn>
                    </dd>
                  </div>
                ) : null}
              </dl>
              {call.transcript ? (
                <figure className="m-0">
                  <figcaption className="mb-1 text-xs text-fg-subtle">Transcript</figcaption>
                  <Bn as="p" className="text-sm text-fg">
                    {call.transcript}
                  </Bn>
                </figure>
              ) : null}
            </div>
          ) : null}
        </>
      ) : null}
    </li>
  )
}

/** An advance-fee attempt: amount, wallet, status, the customer link and (when paid) the refund. */
/**
 * The advance's wallet or card: "bKash", "Card (SSLCommerz)", or that the shopper has not chosen yet (payments rail:
 * provider ''). Any other payments provider shows its own name (BUG-1052).
 */
export function advanceWallet(p: Pick<AdvancePayment, 'provider'>): string {
  if (!p.provider) return 'Wallet not chosen yet'
  // own keys only: the server accepts any lower-case name, `constructor` included
  return (Object.hasOwn(ADVANCE_PROVIDER, p.provider) && ADVANCE_PROVIDER[p.provider]) || p.provider
}

type HeldFields = Pick<AdvancePayment, 'refund_due_at' | 'paid_amount_minor' | 'refunded_amount_minor' | 'status'>
type Held = Omit<HeldFields, 'refund_due_at'>

/** What the customer still has on the advance: paid − refunded, 0 once refunded in full (shield's NetPaid). */
export function advanceHeld(p: Omit<HeldFields, 'refund_due_at'>): number {
  if (p.paid_amount_minor == null) return 0
  if (p.refunded_amount_minor != null) return Math.max(p.paid_amount_minor - p.refunded_amount_minor, 0)
  return p.status === 'refunded' ? 0 : p.paid_amount_minor
}

/**
 * A refund still owed by a deadline: refund_due_at with money still held. The money decides, not the date alone: a
 * legacy wallet refund made before 2026-12-12 left refund_due_at on an advance refunded in full (BUG-0503).
 */
export function refundOwed(p: HeldFields): boolean {
  return Boolean(p.refund_due_at) && advanceHeld(p) > 0
}

/**
 * What one refund gave back, for its toast: what it took off the money held, at most what was asked (`asked`). The
 * answer's refunded_amount_minor is the advance's running total, so after a partial refund it also counts the earlier
 * one (BUG-1015). Nothing taken off means the provider has not settled it yet (`settled` false): the amount asked.
 */
export function refundedNow(before: Held, after: Held, asked: number): { minor: number; settled: boolean } {
  const taken = advanceHeld(before) - advanceHeld(after)
  return taken > 0 ? { minor: Math.min(taken, asked), settled: true } : { minor: asked, settled: false }
}

/** The refund deadline passed with the money still held. */
export function refundOverdue(p: HeldFields, now: number): boolean {
  return refundOwed(p) && new Date(p.refund_due_at!).getTime() < now
}

/** Nagad has no refund API: its refunds are recorded in owletly and made in the Nagad merchant panel. */
export function advanceRefundsManually(p: AdvancePayment): boolean {
  const mode = (p as AdvancePayment & { refund_mode?: string }).refund_mode
  return mode ? mode === 'manual' : p.provider === 'nagad'
}

export function AdvanceCard({ payment, canRefund }: { payment: AdvancePayment; canRefund: boolean }) {
  const [refund, setRefund] = useState(false)
  const [record, setRecord] = useState(false)
  const st = ADVANCE_STATUS[payment.status]
  const now = useNow()
  const open = payment.status === 'initiated'
  // a closed link would only confuse: show it while the customer can still pay
  const link = open ? (payment.link_url ?? payment.payment_url) : null
  const expired = open && new Date(payment.expires_at).getTime() < now
  const viaPayments = payment.rail === 'payments'
  // paid without a payments attempt (the demo seed's history, BUG-0523): no payment Owletly can refund, so shield
  // answers refund_outside_owletly; say so instead of offering a refund that fails
  const outside = viaPayments && !payment.payment_attempt_id && (payment.status === 'paid' || payment.status === 'refunded')
  // a partial refund leaves the advance 'refunded' with money still held: payments refunds the rest (shield's
  // refundViaPayments takes it while NetPaid > 0); the legacy wallet rail refunds a 'paid' advance only (BUG-1015: the
  // card said "Refund overdue … Refund it now" with no button)
  // shield also says when the money can only go back outside Owletly (refund_outside: past bKash's 60-day refund
  // window too), and the merchant records such a refund here once made (BUG-1021: nothing could, so the refund clock
  // and its overdue alert ran on)
  const refundable =
    !outside && !payment.refund_outside && (payment.status === 'paid' || (viaPayments && payment.status === 'refunded' && advanceHeld(payment) > 0))
  // what is still held can only be refunded outside Owletly, from the wallet's merchant panel
  const restOutside = outside || (!viaPayments && payment.status === 'refunded') || Boolean(payment.refund_outside)
  const recordable = restOutside && advanceHeld(payment) > 0
  // the earlier wallet connection sent the refund to bKash and lost its answer (BUG-1092): bKash may have made it, so
  // the card must never tell the merchant to refund outright (a second refund); look in the panel first, then record
  const lookFirst = payment.refund_outside === 'refund_outcome_unknown'
  const overdue = refundOverdue(payment, now)
  const attempt = useOwletlyQuery(
    paymentsKeys.attempt(payment.payment_attempt_id ?? ''),
    (c, { signal }) => payments.getAttempt(c, payment.payment_attempt_id!, { signal }),
    { enabled: viaPayments && Boolean(payment.payment_attempt_id), retry: false, staleTime: 15_000 },
  )
  // a refund already waiting (Nagad: to be made in its merchant panel) blocks another one
  const refundPending = Boolean(attempt.data?.refunds.some((r) => r.status === 'pending'))
  return (
    <div className="rounded-md border border-line bg-surface px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Money minor={payment.amount_minor} currency={payment.currency} fraction="auto" className="text-sm font-semibold" />
        <span className="text-xs text-fg-muted">{advanceWallet(payment)}</span>
        {st ? <LabelPill label={st} /> : null}
        {payment.unallocated ? <span className="text-xs font-medium text-fg">Paid late or twice: held for you</span> : null}
        <span className="ml-auto text-xs text-fg-subtle">
          {payment.paid_at ? (
            <>
              Paid <DateTime value={payment.paid_at} />
            </>
          ) : open ? (
            <>
              {expired ? 'Expired' : 'Expires'} <DateTime value={payment.expires_at} format="relative" />
            </>
          ) : (
            <DateTime value={payment.updated_at} />
          )}
        </span>
      </div>
      <p className="mt-1 text-xs text-fg-subtle">
        {outside
          ? `Recorded without an online payment in Owletly: refund the customer from your ${advanceWallet(payment)} merchant panel, then record the refund here.`
          : viaPayments
            ? 'Collected through Payments, into your own wallet account.'
            : 'Collected by the earlier wallet connection (requested before 2 Dec 2026).'}
      </p>
      {/* why Owletly cannot refund what is still held: Nagad on the earlier wallet connection, bKash past 60 days (BUG-1021) */}
      {!outside && payment.refund_outside && advanceHeld(payment) > 0 ? (
        <p className="mt-1 text-xs text-fg-muted">{refundOutsideText(payment.refund_outside, advanceWallet(payment))}</p>
      ) : null}
      {refundOwed(payment) ? (
        <p className={cn('mt-2 flex items-start gap-1.5 rounded-sm px-2 py-1.5 text-xs text-fg', overdue ? 'bg-down/6' : 'bg-degraded/8')}>
          <Clock className={cn('mt-px size-3.5 shrink-0', overdue ? 'text-down' : 'text-degraded')} aria-hidden="true" />
          <span className={overdue ? 'font-medium' : undefined}>
            {overdue ? 'Refund overdue since ' : 'Refund due by '}
            <DateTime value={payment.refund_due_at} />
            {payment.refund_due_reason ? `: ${refundDueText(payment.refund_due_reason)}` : ''}.{' '}
            {lookFirst ? (
              <>
                {advanceWallet(payment)} may already have refunded it: look in your {advanceWallet(payment)} merchant panel first, then record the refund you
                find there, or make it there{overdue ? ' now' : ''} and record it here.
              </>
            ) : restOutside ? (
              <>
                {overdue ? 'Refund it now' : 'Refund it'} from your {advanceWallet(payment)} merchant panel to the customer&rsquo;s same account (Owletly
                cannot refund it), then record the refund here.
              </>
            ) : (
              <>
                {overdue ? 'Refund it now: the' : 'The'} money goes back to the customer&rsquo;s {advanceWallet(payment)} account.
              </>
            )}
          </span>
        </p>
      ) : null}
      {link || payment.trx_id || payment.refunded_at || payment.failure_code ? (
        <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs text-fg-muted">
          {link ? (
            <span className="flex min-w-0 items-center gap-1">
              <span className="text-fg-subtle">Payment link</span>
              <a
                href={link}
                target="_blank"
                rel="noreferrer noopener"
                className="inline-flex min-w-0 items-center gap-1 rounded-xs text-fg underline decoration-line-strong underline-offset-4 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
              >
                <span className="max-w-[14rem] truncate">{link.replace(/^https?:\/\//, '')}</span>
                <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
                <span className="sr-only">(opens in a new tab)</span>
              </a>
              <CopyButton text={link} size="xs" label="Copy payment link" />
            </span>
          ) : null}
          {payment.trx_id ? (
            <span>
              <span className="text-fg-subtle">Transaction</span> <span className="font-mono text-fg">{payment.trx_id}</span>
            </span>
          ) : null}
          {payment.refunded_at ? (
            <span>
              Refunded {payment.refunded_amount_minor ? <Money minor={payment.refunded_amount_minor} currency={payment.currency} fraction="auto" /> : null}{' '}
              <DateTime value={payment.refunded_at} />
            </span>
          ) : null}
          {payment.failure_code ? <span>Last try failed: {humanizeCode(payment.failure_code)}. The customer can try again.</span> : null}
        </div>
      ) : null}
      {viaPayments && payment.payment_attempt_id ? <AdvanceAttempt attemptId={payment.payment_attempt_id} q={attempt} /> : null}
      {canRefund && ((refundable && !refundPending) || recordable) ? (
        <div className="mt-2.5 flex justify-end gap-2 border-t border-line pt-2.5">
          {recordable ? (
            <Button size="sm" variant="secondary" onClick={() => setRecord(true)}>
              Record refund made outside Owletly
            </Button>
          ) : null}
          {refundable && !refundPending ? (
            <Button size="sm" variant="secondary" onClick={() => setRefund(true)}>
              Refund to the customer
            </Button>
          ) : null}
        </div>
      ) : null}
      {refund ? <RefundDialog payment={payment} onClose={() => setRefund(false)} /> : null}
      {record ? <RecordRefundDialog payment={payment} onClose={() => setRecord(false)} /> : null}
    </div>
  )
}

/** shield writes the refund clock's reason as a sentence ("order cancelled: out of stock"); codes are spelled out. */
export function refundDueText(reason: string): string {
  return /^[a-z0-9_]+$/.test(reason) ? reason.replace(/_+/g, ' ') : reason.trim()
}

/** "insufficient_balance" → "Insufficient balance". */
export function humanizeCode(code: string): string {
  const t = code.replace(/_+/g, ' ').trim()
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : code
}

/**
 * The payments attempt behind an advance (since 2026-12-02): provider, status, TEST badge and refunds, read from
 * payments. Someone without access to Payments still gets the link (the API answers 403 for them).
 */
function AdvanceAttempt({ attemptId, q }: { attemptId: string; q: { data?: AttemptDetail; isPending: boolean } }) {
  const a = q.data
  return (
    <div className="mt-2.5 border-t border-line pt-2.5 text-xs">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="text-fg-subtle">Payment</span>
        {a ? (
          <>
            <span className="text-fg">{providerLabel(a.provider)}</span>
            <PaymentStatusPill status={a.status} />
            <ModeBadge mode={a.mode} />
          </>
        ) : q.isPending ? (
          <span className="text-fg-faint">Loading…</span>
        ) : null}
        <Link
          to={`/payments/transactions/${attemptId}`}
          className="ml-auto inline-flex items-center gap-1 rounded-xs text-fg underline decoration-line-strong underline-offset-4 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
        >
          Open in Payments
        </Link>
      </div>
      {a?.refunds.length ? (
        <ul className="mt-1.5 flex flex-col gap-1" aria-label="Refunds of this payment">
          {a.refunds.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-fg-muted">
              <RefundStatusPill status={r.status} />
              <Money minor={r.amount.minor} currency={r.amount.currency} fraction="auto" className="text-fg" />
              {r.origin === 'manual' && r.status === 'pending' ? (
                a.refund_mode === 'api' ? (
                  // BUG-1002: a provider with a refund API hands a refund over only when Owletly lost its answer: it may
                  // be made already, and "refund it in the panel" would refund the customer twice
                  <span>
                    waiting for you: Owletly asked {providerLabel(a.provider)} for this refund but lost its answer, so it may already be made. Look for it in
                    the {providerLabel(a.provider)} merchant panel before refunding, then confirm it in Payments
                  </span>
                ) : (
                  <span>waiting for you: refund it in the {providerLabel(a.provider)} merchant panel, then confirm it in Payments</span>
                )
              ) : manualRef(r) ? (
                <span>
                  {providerLabel(a.provider)} reference <span className="font-mono">{manualRef(r)}</span>
                </span>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

function RefundDialog({ payment, onClose }: { payment: AdvancePayment; onClose: () => void }) {
  const paid = payment.paid_amount_minor ?? payment.amount_minor
  const left = paid - (payment.refunded_amount_minor ?? 0)
  const [reason, setReason] = useState('')
  const [amount, setAmount] = useState('')
  const [touched, setTouched] = useState(false)
  const qc = useQueryClient()
  const { toast } = useToast()
  const minor = amount.trim() ? parseMoneyInput(amount, payment.currency) : null
  const amountBad = amount.trim() !== '' && (minor === null || minor <= 0n || Number(minor) > left)
  const reasonBad = reason.trim().length < 3
  const manual = advanceRefundsManually(payment)
  const money = (m: number) => formatMoney(m, { currency: payment.currency, fraction: 'auto' })
  // after a partial refund: what went back already and what is still held (BUG-1015)
  const paidLine = `The customer paid ${money(paid)} by ${advanceWallet(payment)}${
    payment.refunded_amount_minor ? `; ${money(payment.refunded_amount_minor)} was refunded, ${money(left)} is still held.` : '.'
  }`
  const refund = useOwletlyMutation((c, v: { reason: string; amount_minor?: number }) => shield.refundAdvance(c, payment.id, v), {
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.all })
      void qc.invalidateQueries({ queryKey: paymentsKeys.all })
      // BUG-1002: payments handed the refund to the merchant although the provider has a refund API (the answer names
      // the waiting manual refund): Owletly asked and lost the answer, so it may be made already — neither "Refund
      // sent" nor "refund it in the panel" outright, which could refund the customer twice
      const lost = !manual && Boolean((res as AdvancePayment & { manual_refund_id?: string | null }).manual_refund_id)
      // this refund's amount, not the running total: after a partial refund that also counts the earlier one (BUG-1015)
      const sent = refundedNow(payment, res, minor ? Number(minor) : left)
      toast(
        lost
          ? {
              tone: 'degraded',
              title: 'Refund waiting for you',
              description: `Owletly asked ${providerLabel(payment.provider)} for the refund but lost its answer, so it may already be made. Look for it in your ${providerLabel(payment.provider)} merchant panel before refunding, then confirm it in Payments.`,
            }
          : {
              tone: 'ok',
              title: manual ? 'Refund recorded' : 'Refund sent',
              description: manual
                ? `Recorded. Refund it in your ${advanceWallet(payment)} merchant panel, then confirm it in Payments with the ${advanceWallet(payment)} reference.`
                : `${money(sent.minor)} ${sent.settled ? 'back' : 'on its way back'} to the customer's ${advanceWallet(payment)}.`,
            },
      )
      onClose()
    },
  })
  const submit = () => {
    setTouched(true)
    if (reasonBad || amountBad) return
    refund.mutate({ reason: reason.trim(), ...(minor ? { amount_minor: Number(minor) } : {}) })
  }
  return (
    <Dialog
      open
      onClose={() => !refund.isPending && onClose()}
      title="Refund the advance"
      description={
        manual
          ? `${paidLine} ${advanceWallet(payment)} has no refund API: Owletly records the refund, you make it in your ${advanceWallet(payment)} merchant panel to the same account, then confirm it in Payments.`
          : `${paidLine} Refunds go back to the same wallet and cannot be undone.`
      }
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={refund.isPending}>
            Keep the payment
          </Button>
          <Button variant="primary" onClick={submit} loading={refund.isPending}>
            {manual ? 'Record refund of' : 'Refund'} {formatMoney(minor && !amountBad ? minor : left, { currency: payment.currency, fraction: 'auto' })}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <Field
          label="Amount"
          help={`Leave empty to refund everything left (${formatMoney(left, { currency: payment.currency, fraction: 'auto' })}).`}
          error={
            fieldError(refund.error, 'amount_minor') ??
            (touched && amountBad ? `Enter up to ${formatMoney(left, { currency: payment.currency, fraction: 'auto' })}.` : undefined)
          }
        >
          <Input inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} leading={<span className="text-fg-subtle">৳</span>} />
        </Field>
        <Field
          label="Why"
          required
          error={fieldError(refund.error, 'reason') ?? (touched && reasonBad ? 'Write at least 3 characters.' : undefined)}
          help="Saved in the audit log."
        >
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="For example: out of stock, cannot ship" />
        </Field>
        {refund.error ? <ProblemNotice error={refund.error} compact handledFields={['reason', 'amount_minor']} /> : null}
      </form>
    </Dialog>
  )
}

/**
 * Records a refund the merchant made outside Owletly, from the provider's merchant panel, of an advance Owletly cannot
 * refund (BUG-1021). No money moves: shield stops the refund clock once nothing is held. Books does not see the refund.
 */
function RecordRefundDialog({ payment, onClose }: { payment: AdvancePayment; onClose: () => void }) {
  const left = advanceHeld(payment)
  const [reference, setReference] = useState('')
  const [reason, setReason] = useState('')
  const [amount, setAmount] = useState('')
  const [touched, setTouched] = useState(false)
  const qc = useQueryClient()
  const { toast } = useToast()
  const wallet = advanceWallet(payment)
  const money = (m: number | bigint) => formatMoney(m, { currency: payment.currency, fraction: 'auto' })
  const minor = amount.trim() ? parseMoneyInput(amount, payment.currency) : null
  const amountBad = amount.trim() !== '' && (minor === null || minor <= 0n || Number(minor) > left)
  const referenceBad = reference.trim().length < 3 || reference.trim().length > 100
  const reasonBad = reason.trim().length < 3
  const recordRefund = useOwletlyMutation(
    (c, v: { reference: string; reason: string; amount_minor?: number }) => shield.recordAdvanceRefund(c, payment.id, v),
    {
      onSuccess: (res) => {
        void qc.invalidateQueries({ queryKey: shieldKeys.all })
        void qc.invalidateQueries({ queryKey: salesKeys.all })
        const held = advanceHeld(res)
        toast({
          tone: 'ok',
          title: 'Refund recorded',
          description: `${held > 0 ? `${money(held)} is still held. ` : 'Nothing is held any more. '}Record the refund in Books too.`,
        })
        onClose()
      },
    },
  )
  const submit = () => {
    setTouched(true)
    if (referenceBad || reasonBad || amountBad) return
    recordRefund.mutate({ reference: reference.trim(), reason: reason.trim(), ...(minor ? { amount_minor: Number(minor) } : {}) })
  }
  return (
    <Dialog
      open
      onClose={() => !recordRefund.isPending && onClose()}
      title="Record a refund made outside Owletly"
      description={`${
        payment.refund_outside === 'refund_outcome_unknown'
          ? `Owletly asked ${wallet} to refund this advance and lost its answer, so ${wallet} may already have refunded the customer: look in your ${wallet} merchant panel first, and record the refund you find or make there.`
          : `Owletly cannot refund this advance: refund the customer from your ${wallet} merchant panel to the same account first, then record it here.`
      } ${money(left)} is still held. Owletly moves no money, and Books does not see this refund: record it there too.`}
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={recordRefund.isPending}>
            Cancel
          </Button>
          <Button variant="primary" onClick={submit} loading={recordRefund.isPending}>
            Record refund of {money(minor && !amountBad ? minor : left)}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <Field
          label="Amount refunded"
          help={`Leave empty if you refunded everything left (${money(left)}).`}
          error={fieldError(recordRefund.error, 'amount_minor') ?? (touched && amountBad ? `Enter up to ${money(left)}.` : undefined)}
        >
          <Input
            inputMode="decimal"
            value={amount}
            onChange={(e) => setAmount(e.target.value)}
            leading={<span className="text-fg-subtle">{currencySymbol(payment.currency).trim()}</span>}
          />
        </Field>
        <Field
          label={`${wallet} refund transaction ID`}
          required
          error={fieldError(recordRefund.error, 'reference') ?? (touched && referenceBad ? 'Enter the refund’s transaction ID (3–100 characters).' : undefined)}
          help={`As your ${wallet} merchant panel shows it.`}
        >
          <Input value={reference} onChange={(e) => setReference(e.target.value)} maxLength={100} />
        </Field>
        <Field
          label="Why"
          required
          error={fieldError(recordRefund.error, 'reason') ?? (touched && reasonBad ? 'Write at least 3 characters.' : undefined)}
          help="Saved in the audit log."
        >
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="For example: order cancelled, refunded from the merchant panel" />
        </Field>
        {recordRefund.error ? <ProblemNotice error={recordRefund.error} compact handledFields={['reference', 'reason', 'amount_minor']} /> : null}
      </form>
    </Dialog>
  )
}

/** Parcel tracking: newest event first, with the courier's own words and where each update came from. */
export function TrackingTimeline({ shipment }: { shipment: Shipment }) {
  const events = [...(shipment.events ?? [])].sort((a, b) => new Date(b.at).getTime() - new Date(a.at).getTime())
  const SOURCE: Record<string, string> = {
    booking: 'when booked',
    webhook: 'sent by the courier',
    poll: 'from a tracking check',
    manual: 'entered by a teammate',
    seed: 'demo data',
  }
  if (!events.length) return <p className="text-sm text-fg-subtle">No tracking update yet.</p>
  return (
    <ol className="relative flex flex-col" aria-label={`Tracking for ${shipment.tracking_code ?? shipment.merchant_ref}`}>
      {events.map((e, i) => {
        const st = SHIPMENT_STATUS[e.status]
        const Icon = st?.icon
        const first = i === 0
        return (
          <li key={`${e.at}-${i}`} className="relative flex gap-3 pb-4 last:pb-0">
            {i < events.length - 1 ? <span aria-hidden="true" className="absolute left-[11px] top-6 bottom-0 w-px bg-line-strong" /> : null}
            <span
              className={cn(
                'relative z-[1] flex size-6 shrink-0 items-center justify-center rounded-full border',
                first ? 'border-transparent bg-[var(--shield-ink)] text-white' : 'border-line-strong bg-surface text-fg-muted',
              )}
            >
              {Icon ? <Icon className="size-3.5" aria-hidden="true" strokeWidth={2} /> : null}
            </span>
            <div className="min-w-0 pt-0.5">
              <p className={cn('text-sm', first ? 'font-medium text-fg' : 'text-fg')}>
                {courierStatusLabel(e.courier_status) || st?.label || e.status}
                {st && courierStatusLabel(e.courier_status) !== st.label ? (
                  <>
                    {' '}
                    <span className="ml-1 text-xs font-normal text-fg-subtle">({st.label.toLowerCase()})</span>
                  </>
                ) : null}
              </p>
              {e.note ? (
                <Bn as="p" className="text-sm text-fg-muted">
                  {e.note}
                </Bn>
              ) : null}
              <p className="text-xs text-fg-subtle">
                <DateTime value={e.at} />, {SOURCE[e.source] ?? e.source}
              </p>
            </div>
          </li>
        )
      })}
    </ol>
  )
}

/** Compact parcel summary (order hub). */
export function ShipmentSummary({ shipment }: { shipment: Shipment }) {
  const st = SHIPMENT_STATUS[shipment.status]
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium text-fg">{courierLabel(shipment.courier)}</span>
        {st ? <LabelPill label={st} /> : null}
        {shipment.needs_attention ? <span className="text-xs font-medium text-fg">Needs attention</span> : null}
      </div>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted">
        {shipment.tracking_code ? (
          <span className="inline-flex items-center gap-1">
            Tracking <span className="font-mono text-fg">{shipment.tracking_code}</span>
            <CopyButton text={shipment.tracking_code} size="xs" label="Copy tracking code" />
          </span>
        ) : null}
        <span>
          COD <Money minor={shipment.cod_amount_minor} currency={shipment.currency} fraction="auto" className="text-fg" />
        </span>
        <span>
          Fee <Money minor={shipment.delivery_fee_minor} currency={shipment.currency} fraction="auto" className="text-fg" />
        </span>
      </div>
    </div>
  )
}
