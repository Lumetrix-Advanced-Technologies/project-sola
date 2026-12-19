import { useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { payments, paymentsKeys, type AttemptDetail, type PaymentRefund } from '@owletly/sdk/modules/payments'
import { Button, Dialog, Field, Input, Money, Textarea, cn, currencySymbol, formatMoney, useToast } from '@owletly/ui'
import { checkRefund, type RefundMode } from '../lib/money'
import { providerLabel } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'

/**
 * Refund all or part of a paid payment. The money goes back through the provider to the shopper's bKash wallet
 * or card; owletly records it when the provider confirms. One idempotency key per dialog opening, so a double
 * click or a retry after a network drop never refunds twice.
 */
export function RefundDialog({
  attempt,
  open,
  onClose,
  partialAllowed = true,
}: {
  attempt: AttemptDetail
  open: boolean
  onClose: () => void
  /** The provider's `refund_partial` capability. */
  partialAllowed?: boolean
}) {
  // Mounted only while open so the form, key and errors reset each time.
  return open ? <RefundForm attempt={attempt} onClose={onClose} partialAllowed={partialAllowed} /> : null
}

function RefundForm({ attempt, onClose, partialAllowed }: { attempt: AttemptDetail; onClose: () => void; partialAllowed: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [mode, setMode] = useState<RefundMode>('full')
  const [typed, setTyped] = useState('')
  const [reason, setReason] = useState('')
  const [touched, setTouched] = useState(false)
  const [key] = useState(() => newIdempotencyKey())
  const refundable = attempt.amount_refundable
  const check = checkRefund(mode, typed, refundable, partialAllowed)

  const refund = useOwletlyMutation(
    (c, input: { amount?: { minor: number; currency: string }; reason?: string }) => payments.refund(c, attempt.id, input, { idempotencyKey: key }),
    {
      onSuccess: (r: PaymentRefund) => {
        void qc.invalidateQueries({ queryKey: paymentsKeys.all })
        const amount = formatMoney(r.amount.minor, { currency: r.amount.currency, fraction: 'auto' })
        const provider = providerLabel(attempt.provider)
        // a pending MANUAL refund is not being processed by the provider: on one without a refund API (Nagad) the
        // merchant makes it in the panel; on one with an API, Owletly asked and lost the answer, so it may be made
        // already and the merchant looks before refunding — "refund it there" could refund the shopper twice (BUG-1002)
        const manual = r.status === 'pending' && r.origin === 'manual'
        toast(
          r.status === 'succeeded'
            ? { tone: 'ok', title: `Refunded ${amount}`, description: `${provider} sends it back to the shopper.` }
            : manual && attempt.refund_mode === 'api'
              ? {
                  tone: 'degraded',
                  title: `Refund of ${amount} waiting for you`,
                  description: `Owletly asked ${provider} for it but lost its answer, so it may already be made. Look for it in your ${provider} merchant panel before refunding, then confirm or withdraw it below.`,
                }
              : manual
                ? { tone: 'info', title: `Refund of ${amount} recorded`, description: `Refund it in your ${provider} merchant panel, then confirm it below.` }
                : { tone: 'info', title: `Refund of ${amount} requested`, description: `${provider} is processing it. This page updates when it is done.` },
        )
        onClose()
      },
    },
  )

  function submit() {
    setTouched(true)
    if (check.error || refund.isPending) return
    refund.mutate({ amount: check.amount, reason: reason.trim() || undefined })
  }

  const sym = currencySymbol(refundable.currency).trim()
  return (
    <Dialog
      open
      onClose={() => !refund.isPending && onClose()}
      title="Refund payment"
      description={
        <>
          Up to <Money minor={refundable.minor} currency={refundable.currency} fraction="auto" className="font-medium text-fg" /> can go back to the shopper through{' '}
          {providerLabel(attempt.provider)}.
        </>
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={refund.isPending}>
            Cancel
          </Button>
          <Button variant="primary" onClick={submit} loading={refund.isPending} disabled={touched && Boolean(check.error)}>
            {check.preview && !check.error ? `Refund ${formatMoney(check.preview.minor, { currency: check.preview.currency, fraction: 'auto' })}` : 'Refund'}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-fg">How much</legend>
          <ModeOption
            checked={mode === 'full'}
            onSelect={() => setMode('full')}
            title="Everything still refundable"
            detail={<Money minor={refundable.minor} currency={refundable.currency} fraction="auto" />}
          />
          <ModeOption
            checked={mode === 'partial'}
            onSelect={() => setMode('partial')}
            disabled={!partialAllowed}
            title="Part of it"
            detail={partialAllowed ? 'For a returned item or a discount after delivery.' : `${providerLabel(attempt.provider)} only refunds the full amount.`}
          />
        </fieldset>

        {mode === 'partial' ? (
          <Field label={`Amount (${refundable.currency})`} error={touched ? check.error : undefined} required>
            <Input
              inputMode="decimal"
              autoComplete="off"
              autoFocus
              leading={<span className="text-fg-subtle">{sym}</span>}
              placeholder="0.00"
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              onBlur={() => setTouched(true)}
            />
          </Field>
        ) : null}

        <Field label="Reason" help="Kept with the payment for your team. Do not type card or wallet numbers.">
          <Textarea rows={2} maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Returned item, size exchange, out of stock…" />
        </Field>

        {touched && mode === 'full' && check.error ? <p className="text-sm text-down">{check.error}</p> : null}
        {refund.error ? <ProblemNotice error={refund.error} compact /> : null}
        <p className="text-xs text-fg-subtle">Refunds cannot be undone. Provider fees are usually not returned to you.</p>
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

function ModeOption({
  checked,
  onSelect,
  title,
  detail,
  disabled,
}: {
  checked: boolean
  onSelect: () => void
  title: string
  detail: ReactNode
  disabled?: boolean
}) {
  return (
    <label
      className={cn(
        'flex cursor-pointer items-start gap-3 rounded-lg border px-3 py-2.5 text-sm transition-colors',
        checked ? 'border-fg/40 bg-surface-2' : 'border-line hover:border-line-strong',
        disabled && 'cursor-not-allowed opacity-60',
        'has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
      )}
    >
      <input type="radio" name="refund-mode" className="mt-0.5 size-4 accent-[var(--color-fg)]" checked={checked} disabled={disabled} onChange={onSelect} />
      <span className="min-w-0">
        <span className="block font-medium text-fg">{title}</span>
        <span className="block text-fg-muted">{detail}</span>
      </span>
    </label>
  )
}
