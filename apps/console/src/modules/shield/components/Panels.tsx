import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ExternalLink, Hash, Keyboard, MapPin } from 'lucide-react'
import { useSolaMutation } from '@sola/sdk/react'
import { salesKeys } from '@sola/sdk/modules/sales'
import { shield, shieldKeys, type AdvancePayment, type Shipment, type VoiceCall } from '@sola/sdk/modules/shield'
import { Button, CopyButton, DateTime, Dialog, Field, Input, Money, Textarea, cn, formatMoney, parseMoneyInput, useToast } from '@sola/ui'
import { ADVANCE_STATUS, CALL_STATUS, SHIPMENT_STATUS, VOICE_OUTCOME, WALLET, courierLabel, courierStatusLabel } from '../lib/labels'
import { duration } from '../lib/format'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useNow } from '../lib/time'
import { Bn, LabelPill } from './bits'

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
export function AdvanceCard({ payment, canRefund }: { payment: AdvancePayment; canRefund: boolean }) {
  const [refund, setRefund] = useState(false)
  const st = ADVANCE_STATUS[payment.status]
  const now = useNow()
  const open = payment.status === 'initiated'
  // a closed link would only confuse: show it while the customer can still pay
  const link = open ? (payment.link_url ?? payment.payment_url) : null
  const expired = open && new Date(payment.expires_at).getTime() < now
  return (
    <div className="rounded-md border border-line bg-surface px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Money minor={payment.amount_minor} currency={payment.currency} fraction="auto" className="text-sm font-semibold" />
        <span className="text-xs text-fg-muted">{WALLET[payment.provider] ?? payment.provider}</span>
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
      {link || payment.trx_id || payment.refunded_at ? (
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
          {payment.failure_code ? <span>Wallet said: {payment.failure_code}</span> : null}
        </div>
      ) : null}
      {payment.status === 'paid' && canRefund ? (
        <div className="mt-2.5 flex justify-end border-t border-line pt-2.5">
          <Button size="sm" variant="secondary" onClick={() => setRefund(true)}>
            Refund to the customer
          </Button>
        </div>
      ) : null}
      {refund ? <RefundDialog payment={payment} onClose={() => setRefund(false)} /> : null}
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
  const refund = useSolaMutation((c, v: { reason: string; amount_minor?: number }) => shield.refundAdvance(c, payment.id, v), {
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.all })
      toast({
        tone: 'ok',
        title: 'Refund sent',
        description: `${formatMoney(res.refunded_amount_minor ?? minor ?? left, { currency: payment.currency, fraction: 'auto' })} back to the customer's ${WALLET[payment.provider]}.`,
      })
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
      description={`The customer paid ${formatMoney(paid, { currency: payment.currency, fraction: 'auto' })} by ${WALLET[payment.provider]}. Refunds go back to the same wallet and cannot be undone.`}
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={refund.isPending}>
            Keep the payment
          </Button>
          <Button variant="primary" onClick={submit} loading={refund.isPending}>
            Refund {formatMoney(minor && !amountBad ? minor : left, { currency: payment.currency, fraction: 'auto' })}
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
