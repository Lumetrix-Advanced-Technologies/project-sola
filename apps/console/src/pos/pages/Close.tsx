import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys } from '@owletly/sdk/modules/pos'
import { Button, EmptyState, Field, Textarea, buttonClass, formatMoney } from '@owletly/ui'
import { MoneyInput } from '../../lib/MoneyInput'
import { parseAmount } from '../../lib/money'
import { usePosCopy } from '../lib/i18n'
import { useTill } from '../till'

/**
 * A day's close (kb/runbooks/pos.md §2): send the queue first (a sale still on the till is not in the expected cash),
 * count the drawer, close. The variance (counted − expected) is posted to the books by the server.
 */
export function Component() {
  const t = useTill()
  const c = usePosCopy().close
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const session = t.session
  const currency = session?.currency ?? t.meta?.currency ?? 'BDT'
  const report = useOwletlyQuery(posKeys.report(session?.id ?? ''), (c, { signal }) => pos.report(c, session!.id, { signal }), {
    enabled: Boolean(session) && t.online,
    retry: false,
  })
  const [counted, setCounted] = useState('')
  const [note, setNote] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  if (!session) return <EmptyState title={c.none} description={c.noneHelp} />
  const pending = t.queue.filter((q) => q.status === 'pending').length
  const held = t.queue.filter((q) => q.status === 'held').length
  const m = (minor: number) => formatMoney(minor, { currency })
  const amount = parseAmount(counted, currency)

  const close = async () => {
    if (amount === null) return
    setBusy(true)
    setError('')
    try {
      await pos.closeSession(client, session.id, { counted_cash_minor: amount, note: note.trim() || undefined })
      await t.setSession(null)
      navigate(`/pos/r/${t.registerId}/sessions/${session.id}`)
    } catch (err) {
      setError(ProblemError.is(err) ? err.message : c.failed)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="mx-auto mt-8 w-full max-w-lg space-y-4 rounded-xl border border-line bg-surface p-6"
      onSubmit={(e) => {
        e.preventDefault()
        void close()
      }}
    >
      <h1 className="font-display text-xl font-semibold">{c.title}</h1>
      {pending > 0 && (
        <div role="alert" className="space-y-2 rounded-md bg-sunken p-3 text-sm">
          <p>{c.pending(pending)}</p>
          <Button size="sm" disabled={!t.online} onClick={() => void t.flush()}>
            {c.sendNow}
          </Button>
        </div>
      )}
      {held > 0 && (
        <p role="alert" className="text-sm text-degraded">
          {c.held(held)}{' '}
          <Link to={`/pos/r/${t.registerId}/manager`} className="underline">
            {c.settleFirst(held)}
          </Link>{' '}
          {c.orOver}
        </p>
      )}
      {report.data && (
        <dl className="grid grid-cols-2 gap-1 rounded-md bg-sunken p-3 text-sm">
          <dt className="text-fg-subtle">{c.float}</dt>
          <dd className="text-right tabular-nums">{m(report.data.cash.opening_float_minor)}</dd>
          <dt className="text-fg-subtle">{c.cashSales}</dt>
          <dd className="text-right tabular-nums">{m(report.data.cash.cash_sales_minor)}</dd>
          <dt className="text-fg-subtle">{c.cashRefunds}</dt>
          <dd className="text-right tabular-nums">−{m(report.data.cash.cash_refunds_minor)}</dd>
          <dt className="text-fg-subtle">{c.paidInOut}</dt>
          <dd className="text-right tabular-nums">
            {m(report.data.cash.paid_in_minor)} / −{m(report.data.cash.paid_out_minor)}
          </dd>
          <dt className="font-medium">{c.expected}</dt>
          <dd className="text-right font-semibold tabular-nums">{m(report.data.cash.expected_minor)}</dd>
        </dl>
      )}
      <Field label={c.counted} required error={error || undefined}>
        <MoneyInput currency={currency} value={counted} onChange={(e) => setCounted(e.target.value)} autoFocus />
      </Field>
      {report.data && amount !== null && (
        <p className="text-sm" aria-live="polite">
          {amount - report.data.cash.expected_minor === 0
            ? c.matches
            : amount > report.data.cash.expected_minor
              ? c.over(m(amount - report.data.cash.expected_minor))
              : c.short(m(report.data.cash.expected_minor - amount))}
        </p>
      )}
      <Field label={c.note}>
        <Textarea rows={2} value={note} onChange={(e) => setNote(e.target.value)} />
      </Field>
      <div className="flex flex-wrap gap-2">
        <Button type="submit" variant="accent" loading={busy} disabled={!t.online || pending > 0 || amount === null}>
          {c.submit}
        </Button>
        <Link to={`/pos/r/${t.registerId}`} className={buttonClass()}>
          {c.back}
        </Link>
      </div>
      {!t.online && <p className="text-sm text-fg-subtle">{c.offline}</p>}
    </form>
  )
}
