import { useState, type FormEvent } from 'react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { books, type Invoice, type PaymentDirection, type PaymentMethod } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Dialog, Field, Input, Money, Select, Textarea, useToast } from '@owletly/ui'
import { amountToMinor, minorToInput } from '../lib/amounts'
import { formatBizDate, todayDhaka } from '../lib/dates'
import { INVOICE_KIND, PAYMENT_METHOD, PAYMENT_METHODS } from '../lib/labels'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useBooksWritten } from '../lib/queries'

/** Money in for an invoice; money out for a bill, or a refund against a credit note. */
export function RegisterPaymentDialog({ invoice: inv, onClose }: { invoice: Invoice; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const customer = INVOICE_KIND[inv.kind].customer
  const direction: PaymentDirection = inv.kind === 'out_invoice' || inv.kind === 'in_refund' ? 'inbound' : 'outbound'
  const [method, setMethod] = useState<PaymentMethod>(customer ? 'bkash' : 'bank')
  const [amount, setAmount] = useState(minorToInput(inv.amount_due_minor))
  const [date, setDate] = useState(todayDhaka())
  const [ref, setRef] = useState('')
  const [memo, setMemo] = useState('')
  const [idemKey, setIdemKey] = useState(newIdempotencyKey)
  const minor = amountToMinor(amount)
  const tooMuch = minor !== null && minor > inv.amount_due_minor
  const invalid = amount.trim() !== '' && (minor === null || minor === 0)

  const pay = useOwletlyMutation(
    (c) =>
      books.registerPayment(
        c,
        inv.id,
        {
          direction,
          method,
          amount_minor: minor ?? 0,
          date,
          ref: ref.trim() || undefined,
          memo: memo.trim() || undefined,
          currency: inv.currency,
        },
        { idempotencyKey: idemKey },
      ),
    {
      onSuccess: (p) => {
        written()
        toast.toast({
          tone: 'ok',
          title: direction === 'inbound' ? 'Payment recorded' : 'Payment out recorded',
          description: `${p.number} for ${inv.number ?? 'the document'}.`,
        })
        onClose()
      },
      onError: (err) => {
        if (err instanceof ProblemError && err.status >= 400 && err.status < 500) setIdemKey(newIdempotencyKey())
      },
    },
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (minor && !tooMuch && !pay.isPending) pay.mutate()
  }
  const title =
    inv.kind === 'out_refund'
      ? 'Refund the customer'
      : inv.kind === 'in_invoice'
        ? 'Pay this bill'
        : inv.kind === 'in_refund'
          ? 'Record the supplier refund'
          : 'Register a payment'
  return (
    <Dialog
      open
      onClose={() => !pay.isPending && onClose()}
      title={title}
      description={
        <>
          {inv.number} for {inv.partner_name || 'this partner'}: <Money minor={inv.amount_due_minor} currency={inv.currency} className="font-medium text-fg" />{' '}
          still due.
        </>
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={pay.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="pay-form" loading={pay.isPending} disabled={!minor || tooMuch}>
            {direction === 'inbound' ? 'Record payment' : 'Record payment out'}
          </Button>
        </>
      }
    >
      <form id="pay-form" onSubmit={submit} className="flex flex-col gap-4">
        {pay.error ? <ProblemNotice error={pay.error} compact /> : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Method" error={fieldError(pay.error, 'method')}>
            <Select
              value={method}
              onChange={(e) => setMethod(e.target.value as PaymentMethod)}
              options={PAYMENT_METHODS.map((m) => ({
                value: m,
                label: PAYMENT_METHOD[m],
              }))}
            />
          </Field>
          <Field
            label={`Amount (${inv.currency})`}
            required
            error={
              tooMuch
                ? 'That is more than is still due.'
                : invalid
                  ? 'Enter an amount above zero, like 1,450 or 1450.50.'
                  : fieldError(pay.error, 'amount_minor')
            }
          >
            <Input inputMode="decimal" className="text-right tabular-nums" value={amount} onChange={(e) => setAmount(e.target.value)} />
          </Field>
          <Field label="Date" error={fieldError(pay.error, 'date')}>
            <Input type="date" value={date} max={todayDhaka()} onChange={(e) => setDate(e.target.value)} />
          </Field>
          <Field
            label="Reference"
            help={method === 'bkash' || method === 'nagad' ? 'The wallet TrxID. The same TrxID is never counted twice.' : 'Bank reference or receipt number'}
            error={fieldError(pay.error, 'ref')}
          >
            <Input value={ref} onChange={(e) => setRef(e.target.value)} autoComplete="off" spellCheck={false} className="font-mono text-xs" />
          </Field>
        </div>
        <Field label="Note" error={fieldError(pay.error, 'memo')}>
          <Input value={memo} onChange={(e) => setMemo(e.target.value)} />
        </Field>
      </form>
    </Dialog>
  )
}

/** Cancel a draft or an unsettled posted document (its entry is reversed). */
export function CancelInvoiceDialog({ invoice: inv, onClose }: { invoice: Invoice; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [reason, setReason] = useState('')
  const cancel = useOwletlyMutation((c) => books.cancelInvoice(c, inv.id, reason.trim()), {
    onSuccess: () => {
      written()
      toast.toast({
        tone: 'ok',
        title: `${INVOICE_KIND[inv.kind].short} cancelled`,
      })
      onClose()
    },
  })
  const posted = inv.state !== 'draft'
  return (
    <Dialog
      open
      onClose={() => !cancel.isPending && onClose()}
      title={`Cancel ${inv.number ?? `this draft ${INVOICE_KIND[inv.kind].short.toLowerCase()}`}?`}
      description={
        posted
          ? `Its journal entry is reversed and the number stays used (numbers are never reused). This cannot be undone. If the customer already paid, issue a credit note instead.`
          : 'The draft is kept as cancelled. Nothing was posted, so the ledger does not change.'
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={cancel.isPending}>
            Keep it
          </Button>
          <Button variant="danger" type="submit" form="cancel-form" loading={cancel.isPending} disabled={!reason.trim()}>
            Cancel {INVOICE_KIND[inv.kind].short.toLowerCase()}
          </Button>
        </>
      }
    >
      <form
        id="cancel-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (reason.trim() && !cancel.isPending) cancel.mutate()
        }}
        className="flex flex-col gap-4"
      >
        {cancel.error ? <ProblemNotice error={cancel.error} compact /> : null}
        <Field label="Reason" required help="Kept on the document and in the audit log." error={fieldError(cancel.error, 'reason')}>
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Issued to the wrong customer" />
        </Field>
      </form>
    </Dialog>
  )
}

/** Credit everything not yet credited: settles what is open, and what was already paid is owed back. */
export function CreditNoteDialog({ invoice: inv, onClose, onCreated }: { invoice: Invoice; onClose: () => void; onCreated: (id: string) => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [reason, setReason] = useState('')
  const credit = useOwletlyMutation((c) => books.creditNote(c, inv.id, reason.trim()), {
    onSuccess: (cn) => {
      written()
      toast.toast({
        tone: 'ok',
        title: `Credit note ${cn.number ?? ''} issued`,
        description: `Against ${inv.number}.`,
      })
      onClose()
      onCreated(cn.id)
    },
  })
  const paid = inv.amount_paid_minor
  return (
    <Dialog
      open
      onClose={() => !credit.isPending && onClose()}
      title={`Credit ${inv.number}?`}
      description="A credit note reverses the revenue and VAT of what is not credited yet. It posts at once and cannot be edited."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={credit.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="credit-form" loading={credit.isPending} disabled={!reason.trim()}>
            Issue credit note
          </Button>
        </>
      }
    >
      <form
        id="credit-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (reason.trim() && !credit.isPending) credit.mutate()
        }}
        className="flex flex-col gap-4"
      >
        {credit.error ? <ProblemNotice error={credit.error} compact /> : null}
        {paid > 0 ? (
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            <Money minor={paid} currency={inv.currency} className="font-medium text-fg" /> was already paid. That part stays due on the credit note until you
            register the refund against it.
          </p>
        ) : null}
        <Field label="Reason" required error={fieldError(credit.error, 'reason')}>
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Goods returned, wrong price" />
        </Field>
        <p className="text-xs text-fg-subtle">Dated today, {formatBizDate(todayDhaka())}.</p>
      </form>
    </Dialog>
  )
}
