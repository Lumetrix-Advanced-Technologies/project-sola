import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ScrollText } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type Decision, type OverrideDecision } from '@owletly/sdk/modules/shield'
import { Button, Dialog, Field, Input, Textarea, cn, formatMoney, parseMoneyInput, useToast } from '@owletly/ui'
import { DECISION, OVERRIDE } from '../lib/labels'
import { ProblemNotice, fieldError } from '../lib/problem'

const ORDER: OverrideDecision[] = ['auto_approve', 'voice_confirm', 'advance_fee', 'cancel']

/** Which overrides the server accepts from this order status (shield verification.go override()). */
export function allowedOverrides(status: OrderStatus | string | undefined): OverrideDecision[] {
  if (status === 'advance_required') return ['auto_approve', 'advance_fee', 'cancel']
  if (status === 'pending_verification' || status === 'voice_confirming') return ORDER
  return []
}

/**
 * The audited override (D-046: the merchant decides). The reason is required and lands in the audit log;
 * the confirm button names exactly what will happen.
 */
export function OverrideDialog({
  open,
  onClose,
  orderId,
  orderNumber,
  status,
  current,
  currency = 'BDT',
}: {
  open: boolean
  onClose: () => void
  orderId: string
  orderNumber?: string
  status: OrderStatus | string | undefined
  current?: Decision | null
  currency?: string
}) {
  if (!open) return null
  return <Body onClose={onClose} orderId={orderId} orderNumber={orderNumber} status={status} current={current} currency={currency} />
}

function Body({
  onClose,
  orderId,
  orderNumber,
  status,
  current,
  currency,
}: {
  onClose: () => void
  orderId: string
  orderNumber?: string
  status: OrderStatus | string | undefined
  current?: Decision | null
  currency: string
}) {
  const allowed = allowedOverrides(status)
  const [decision, setDecision] = useState<OverrideDecision>(() => allowed.find((d) => d !== current) ?? allowed[0] ?? 'auto_approve')
  const [reason, setReason] = useState('')
  const [amount, setAmount] = useState('')
  const [touched, setTouched] = useState(false)
  const qc = useQueryClient()
  const { toast } = useToast()
  const amountMinor = amount.trim() ? parseMoneyInput(amount, currency) : null
  const amountInvalid = amount.trim() !== '' && (amountMinor === null || amountMinor <= 0n)
  const reasonInvalid = reason.trim().length < 3 || reason.trim().length > 500

  const save = useOwletlyMutation((c, v: { decision: OverrideDecision; reason: string; amount_minor?: number }) => shield.override(c, orderId, v), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.all })
      toast({ tone: 'ok', title: OVERRIDE[decision].done, description: `${orderNumber ?? 'The order'}. ${OVERRIDE[decision].help}` })
      onClose()
    },
  })

  const submit = () => {
    setTouched(true)
    if (reasonInvalid || amountInvalid) return
    save.mutate({ decision, reason: reason.trim(), ...(decision === 'advance_fee' && amountMinor ? { amount_minor: Number(amountMinor) } : {}) })
  }

  const reasonErr = fieldError(save.error, 'reason') ?? (touched && reasonInvalid ? 'Write at least 3 characters (up to 500).' : undefined)
  const amountErr = fieldError(save.error, 'amount_minor') ?? (touched && amountInvalid ? 'Enter an amount in taka, like 120.' : undefined)

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={`Change the decision${orderNumber ? ` for ${orderNumber}` : ''}`}
      description={current ? `Shield decided: ${DECISION[current].label}. Your choice replaces it.` : 'Your choice replaces shield’s decision.'}
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Keep shield’s decision
          </Button>
          <Button variant={decision === 'cancel' ? 'danger' : 'primary'} onClick={submit} loading={save.isPending} disabled={!allowed.length}>
            {OVERRIDE[decision].action}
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
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1.5 text-sm font-medium text-fg">What should happen</legend>
          {ORDER.map((d) => {
            const ok = allowed.includes(d)
            const id = `ovr-${d}`
            return (
              <label
                key={d}
                htmlFor={id}
                className={cn(
                  'flex cursor-pointer items-start gap-3 rounded-md border px-3 py-2.5 transition-colors',
                  decision === d ? 'border-fg bg-surface-2/60' : 'border-line hover:border-line-strong',
                  !ok && 'cursor-not-allowed opacity-50',
                )}
              >
                <input
                  id={id}
                  type="radio"
                  name="override-decision"
                  value={d}
                  checked={decision === d}
                  disabled={!ok}
                  onChange={() => setDecision(d)}
                  className="mt-0.5 size-4 accent-[var(--shield-ink)]"
                />
                <span className="min-w-0">
                  <span className="block text-sm font-medium text-fg">
                    {OVERRIDE[d].action}
                    {current === d ? <span className="ml-1.5 text-xs font-normal text-fg-subtle">(current)</span> : null}
                  </span>
                  <span className="block text-xs text-fg-muted">
                    {ok ? OVERRIDE[d].help : 'Not possible once the advance link went out.'}
                  </span>
                </span>
              </label>
            )
          })}
        </fieldset>

        {decision === 'advance_fee' ? (
          <Field
            label="Advance amount"
            help={`Leave empty to use your advance-fee setting. Example: ${formatMoney(12000, { currency, fraction: 'auto' })}`}
            error={amountErr}
          >
            <Input
              inputMode="decimal"
              value={amount}
              onChange={(e) => setAmount(e.target.value)}
              leading={<span className="text-fg-subtle">৳</span>}
              placeholder="120"
            />
          </Field>
        ) : null}

        <Field label="Why" required help={`${reason.trim().length}/500. Saved in the audit log with your name.`} error={reasonErr}>
          <Textarea
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            rows={3}
            maxLength={500}
            placeholder="For example: regular customer, confirmed on Messenger"
          />
        </Field>

        <p className="flex items-start gap-2 rounded-md bg-surface-2/60 px-3 py-2 text-xs text-fg-muted">
          <ScrollText className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          Overrides are audited: who, when, the old and new decision and your reason. They do not change the score.
        </p>

        {save.error ? <ProblemNotice error={save.error} compact handledFields={['reason', 'amount_minor']} /> : null}
      </form>
    </Dialog>
  )
}
