import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Info } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type BlacklistReasonCode, type ReportInput } from '@owletly/sdk/modules/shield'
import { Button, Dialog, Field, Input, Select, Textarea, cn, useToast } from '@owletly/ui'
import { REPORT_REASON, REPORT_REASONS } from '../lib/labels'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useShieldSettings } from '../lib/queries'

type Mode = 'order' | 'phone'

/**
 * Report a customer to the owletly network. Reports that cite a refused or returned order are verified from
 * that evidence and count for other shops; reports by phone stay with you until owletly trust & safety
 * checks them. Reporters are never shown to anyone.
 */
export function ReportDialog({ onClose, preset }: { onClose: () => void; preset?: { orderId: string; label: string } }) {
  const [mode, setMode] = useState<Mode>('order')
  const [orderId, setOrderId] = useState(preset?.orderId ?? '')
  const [phone, setPhone] = useState('')
  const [reason, setReason] = useState<BlacklistReasonCode>('refused_delivery')
  const [note, setNote] = useState('')
  const [touched, setTouched] = useState(false)
  const qc = useQueryClient()
  const { toast } = useToast()
  const ttl = useShieldSettings().data?.settings.blacklist_report_ttl_days ?? 365

  const refused = useOwletlyQuery(
    salesKeys.orders({ status: 'refused,returned', limit: 100 }),
    (c, { signal }) => sales.listOrders(c, { status: 'refused,returned', limit: 100 }, { signal }),
    {
      enabled: !preset,
      staleTime: 60_000,
    },
  )

  const save = useOwletlyMutation((c, v: ReportInput) => shield.report(c, v), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      toast({
        tone: 'ok',
        title: 'Customer reported',
        description: r.verified
          ? 'Verified from the refused order: it now counts for other shops on the network.'
          : 'Saved. It counts for your shop now and for others once verified.',
      })
      onClose()
    },
  })

  const missing = preset ? false : mode === 'order' ? !orderId : phone.trim().length < 10
  const submit = () => {
    setTouched(true)
    if (missing) return
    const input: ReportInput = { reason_code: reason, ...(note.trim() ? { note: note.trim() } : {}) }
    if (preset || mode === 'order') input.order_id = orderId
    else input.phone = phone.trim()
    save.mutate(input)
  }

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="Report a customer"
      description="Other shops see only that a number was reported, never by whom."
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" onClick={submit} loading={save.isPending}>
            Report customer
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
        {preset ? (
          <p className="rounded-md bg-surface-2/60 px-3 py-2 text-sm text-fg">
            <span className="text-fg-subtle">Order </span>
            {preset.label}
          </p>
        ) : (
          <>
            <div role="group" aria-label="Who to report" className="inline-flex w-fit rounded-md border border-line-strong bg-surface p-0.5">
              {(
                [
                  ['order', 'From a refused order'],
                  ['phone', 'By phone number'],
                ] as const
              ).map(([m, label]) => (
                <button
                  key={m}
                  type="button"
                  aria-pressed={mode === m}
                  onClick={() => setMode(m)}
                  className={cn(
                    'h-7 rounded-[5px] px-2.5 text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]',
                    mode === m ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
                  )}
                >
                  {label}
                </button>
              ))}
            </div>
            {mode === 'order' ? (
              <Field
                label="Order"
                required
                help="Refused and returned orders. Shield verifies the report from the courier outcome."
                error={fieldError(save.error, 'order_id') ?? (touched && !orderId ? 'Pick the order the customer refused.' : undefined)}
              >
                <Select
                  value={orderId}
                  onChange={(e) => setOrderId(e.target.value)}
                  placeholder={refused.isPending ? 'Loading orders…' : refused.data?.data.length ? 'Choose an order' : 'No refused or returned orders'}
                  options={(refused.data?.data ?? []).map((o) => ({
                    value: o.id,
                    label: `${o.number}, ${o.pii_erased_at ? 'erased customer' : o.customer.name} (${o.status === 'refused' ? 'refused' : 'returned'})`,
                  }))}
                />
              </Field>
            ) : (
              <Field
                label="Customer phone"
                required
                help="Bangladesh mobile number, like 01712345678."
                error={fieldError(save.error, 'phone') ?? (touched && phone.trim().length < 10 ? 'Enter the full mobile number.' : undefined)}
              >
                <Input type="tel" inputMode="tel" autoComplete="off" value={phone} onChange={(e) => setPhone(e.target.value)} placeholder="01712345678" />
              </Field>
            )}
          </>
        )}
        <Field label="What happened" required error={fieldError(save.error, 'reason_code')}>
          <Select
            value={reason}
            onChange={(e) => setReason(e.target.value as BlacklistReasonCode)}
            options={REPORT_REASONS.map((r) => ({ value: r, label: REPORT_REASON[r] }))}
          />
        </Field>
        <Field label="Note for your team" help={`${note.length}/500. Stays in your workspace; it is never shared.`} error={fieldError(save.error, 'note')}>
          <Textarea
            rows={2}
            maxLength={500}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="For example: refused at the door twice, phone off afterwards"
          />
        </Field>
        <p className="flex items-start gap-2 rounded-md bg-surface-2/60 px-3 py-2 text-xs text-fg-muted">
          <Info className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          Reports raise this number's score at every shop on the network for {ttl} days, so report only what you saw. You can withdraw it any time.
        </p>
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['order_id', 'phone', 'reason_code', 'note']} /> : null}
      </form>
    </Dialog>
  )
}
