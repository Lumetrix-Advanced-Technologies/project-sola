import { useMemo, useRef, useState } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { Button, Dialog, Field, IconButton, Input, QrCode, formatMoney } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { pos, type PosMethod, type Register, type TenderInput } from '@owletly/sdk/modules/pos'
import { MoneyInput } from '../../lib/MoneyInput'
import { amountText, parseAmount } from '../../lib/money'
import { usePosCopy } from '../lib/i18n'
import { quickTenders, registerMethods, settle } from '../lib/tender'

export interface CustomerInfo {
  contactId?: string
  name?: string
  phone?: string
}

interface Row {
  method: PosMethod
  amount: string
  reference: string
}

/**
 * Takes the payment (D-1679: record-only). Cash gives change; the customer pays the merchant's own bKash QR or merchant
 * number (the register's, shown here) or the merchant's own card terminal, and the cashier records the TrxID or the
 * approval code. Owletly never takes, holds or settles the money (D-587). Split payments add a row.
 */
export function PayDialog({ open, onClose, totalMinor, currency, register, online, onComplete }: {
  open: boolean
  onClose: () => void
  totalMinor: number
  currency: string
  register: Register
  online: boolean
  onComplete: (payments: TenderInput[], customer: CustomerInfo) => void
}) {
  const copy = usePosCopy()
  const c = copy.pay
  const methods = registerMethods(register.payment_methods)
  const [rows, setRows] = useState<Row[]>(() => [{ method: methods[0] ?? 'cash', amount: amountText(totalMinor, currency), reference: '' }])
  const [phone, setPhone] = useState('')
  // the contact a lookup found, with the number it was looked up by: it goes with the sale only while that number is
  // still the one in the field (a cashier who types another number has not looked that one up)
  const [customer, setCustomer] = useState<CustomerInfo & { query?: string }>({})
  // the lookup's answer (known, unknown, failed) with the number it answers for: it shows only while that number is the
  // one in the field (BUG-1344: "unknown customer" stayed under a number nobody had looked up)
  const [lookup, setLookup] = useState<{ text: string; query: string }>({ text: '', query: '' })
  const typed = useRef('')
  const client = useOwletlyClient()

  const payments: TenderInput[] = useMemo(
    () => rows.map((r) => ({ method: r.method, amount_minor: parseAmount(r.amount, currency) ?? 0, reference: r.reference.trim() || undefined })),
    [rows, currency],
  )
  const st = settle(totalMinor, payments)
  const m = (minor: number) => formatMoney(minor, { currency })
  const set = (i: number, patch: Partial<Row>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  const complete = () => {
    if (st.problem) return
    const number = phone.trim()
    const found = customer.query !== undefined && customer.query === number
    onComplete(payments, found ? { contactId: customer.contactId, name: customer.name, phone: number } : { phone: number || undefined })
  }

  const changePhone = (v: string) => {
    setPhone(v)
    typed.current = v.trim()
    if (customer.query !== undefined && customer.query !== v.trim()) setCustomer({})
    if (lookup.text && lookup.query !== v.trim()) setLookup({ text: '', query: '' })
  }

  const find = async () => {
    const query = phone.trim()
    setLookup({ text: '', query: '' })
    try {
      const found = await pos.findCustomer(client, query)
      if (typed.current !== query) return // the number changed while the lookup ran
      setCustomer({ contactId: found.contact_id, name: found.name, phone: found.phone, query })
      setLookup({ text: c.known(found.name), query })
    } catch (err) {
      if (typed.current !== query) return
      setCustomer({})
      setLookup({ text: ProblemError.is(err) && err.status === 404 ? c.unknownCustomer : c.lookupFailed, query })
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title={c.title(m(totalMinor))}
      description={c.help}
      footer={
        <>
          <Button onClick={onClose}>{c.back}</Button>
          <Button variant="accent" size="lg" disabled={Boolean(st.problem)} onClick={complete}>
            {c.complete}
          </Button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          complete()
        }}
        className="space-y-4"
      >
        {rows.map((r, i) => (
          <fieldset key={i} className="space-y-3 rounded-lg border border-line p-3">
            <legend className="sr-only">{c.payment(i + 1)}</legend>
            <div className="flex flex-wrap gap-2" role="radiogroup" aria-label={c.methodOf(i + 1)}>
              {methods.map((meth) => (
                <Button
                  key={meth}
                  type="button"
                  size="sm"
                  role="radio"
                  aria-checked={r.method === meth}
                  variant={r.method === meth ? 'primary' : 'secondary'}
                  onClick={() => set(i, { method: meth })}
                >
                  {copy.method[meth]}
                </Button>
              ))}
              {rows.length > 1 && (
                <IconButton type="button" size="sm" variant="ghost" aria-label={c.removePayment(i + 1)} className="ml-auto" onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))}>
                  <Trash2 />
                </IconButton>
              )}
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label={r.method === 'cash' ? c.cashHanded : c.amount}>
                <MoneyInput currency={currency} value={r.amount} onChange={(e) => set(i, { amount: e.target.value })} autoFocus={i === 0} />
              </Field>
              {r.method !== 'cash' && (
                <Field label={r.method === 'merchant_card_terminal' ? c.approval : c.trxid} required>
                  <Input value={r.reference} onChange={(e) => set(i, { reference: e.target.value })} autoComplete="off" />
                </Field>
              )}
            </div>
            {r.method === 'cash' && i === rows.length - 1 && (
              <div className="flex flex-wrap gap-2" aria-label={c.quick}>
                {quickTenders(Math.max(totalMinor - payments.slice(0, i).reduce((n, p) => n + (p.method === 'cash' ? 0 : p.amount_minor), 0), 0)).map((v) => (
                  <Button key={v} type="button" size="sm" variant="ghost" onClick={() => set(i, { amount: amountText(v, currency) })}>
                    {m(v)}
                  </Button>
                ))}
              </div>
            )}
            {r.method === 'merchant_bkash_qr' && (
              <div className="flex flex-wrap items-center gap-4 rounded-md bg-sunken p-3">
                {register.bkash_qr_payload ? <QrCode value={register.bkash_qr_payload} size={148} label={c.qrLabel} /> : null}
                <div className="text-sm text-fg-muted">
                  {register.bkash_merchant_number ? (
                    <p>
                      {c.paysNumber(register.bkash_merchant_number, Boolean(register.bkash_qr_payload))[0]}
                      <strong className="text-fg">{register.bkash_merchant_number}</strong>
                      {c.paysNumber(register.bkash_merchant_number, Boolean(register.bkash_qr_payload))[2]}
                    </p>
                  ) : register.bkash_qr_payload ? (
                    <p>{c.scansQr}</p>
                  ) : (
                    <p>{c.noBkash}</p>
                  )}
                  <p>{c.enterTrx}</p>
                </div>
              </div>
            )}
            {r.method === 'merchant_card_terminal' && <p className="text-sm text-fg-muted">{c.card}</p>}
          </fieldset>
        ))}
        <Button type="button" size="sm" variant="ghost" icon={<Plus />} onClick={() => setRows((rs) => [...rs, { method: methods.find((x) => x !== 'cash') ?? 'cash', amount: amountText(Math.max(st.dueMinor, 0), currency), reference: '' }])}>
          {c.split}
        </Button>
        <dl className="grid grid-cols-2 gap-x-6 gap-y-1 rounded-lg bg-sunken p-3 text-sm sm:grid-cols-4">
          <dt className="text-fg-subtle">{c.total}</dt>
          <dd className="text-right font-semibold tabular-nums">{m(totalMinor)}</dd>
          <dt className="text-fg-subtle">{c.tendered}</dt>
          <dd className="text-right tabular-nums">{m(st.tendered)}</dd>
          <dt className="text-fg-subtle">{st.dueMinor > 0 ? c.due : c.change}</dt>
          <dd className="text-right font-display text-lg font-semibold tabular-nums" aria-live="polite" data-testid="change">
            {m(st.dueMinor > 0 ? st.dueMinor : st.change)}
          </dd>
        </dl>
        {st.problem && st.tendered > 0 && (
          <p role="alert" className="text-sm text-down">
            {c.problem[st.problem]}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-end">
          <Field label={c.phone} help={lookup.text || c.phoneHelp}>
            <Input value={phone} onChange={(e) => changePhone(e.target.value)} inputMode="tel" autoComplete="off" />
          </Field>
          <Button type="button" disabled={!online || phone.trim().length < 6} onClick={() => void find()}>
            {c.find}
          </Button>
        </div>
        {/* Enter completes the sale from any field */}
        <button type="submit" hidden aria-hidden tabIndex={-1} />
      </form>
    </Dialog>
  )
}
