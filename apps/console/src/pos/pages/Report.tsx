import { useState } from 'react'
import { useParams } from 'react-router'
import { Printer } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys } from '@owletly/sdk/modules/pos'
import { Badge, Button, Dialog, EmptyState, Field, Input, OwlLoader, Select, formatDateTime, formatMoney } from '@owletly/ui'
import { useQueryClient } from '@tanstack/react-query'
import { MoneyInput } from '../../lib/MoneyInput'
import { parseAmount } from '../../lib/money'
import { usePosCopy } from '../lib/i18n'
import { useTill } from '../till'

/**
 * The session report (GET /v1/pos/sessions/{id}/report): the shift's sales and VAT, payments and refunds by method,
 * the cash (float, sales, refunds, paid in and out, expected, counted, variance), the sales sold past the stock and
 * those synced after the close (late: the server restated the cash). Cash is paid in or out here while it is open.
 */
export function Component() {
  const { sessionId = '' } = useParams()
  const t = useTill()
  const copy = usePosCopy()
  const c = copy.report
  const r = useOwletlyQuery(posKeys.report(sessionId), (c, { signal }) => pos.report(c, sessionId, { signal }), { enabled: t.online, retry: false })
  const [moving, setMoving] = useState(false)
  if (!t.online) return <EmptyState title={c.needsServer} description={c.needsServerHelp} />
  if (r.isPending) return <OwlLoader label={c.loading} />
  if (r.isError) return <EmptyState title={c.failed} description={r.error.message} />
  const d = r.data
  const s = d.session
  const m = (minor: number) => formatMoney(minor, { currency: s.currency })
  const open = s.status === 'open'
  return (
    <main className="mx-auto w-full max-w-3xl space-y-4 p-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="font-display text-xl font-semibold">{c.title}</h1>
          <p className="text-sm text-fg-subtle">
            {formatDateTime(s.opened_at, 'datetime')}
            {s.closed_at ? c.to(formatDateTime(s.closed_at, 'datetime')) : c.open}
            {s.opened_by_name && ` · ${s.opened_by_name}`}
          </p>
        </div>
        <div className="flex gap-2">
          {open && t.can('pos.session.manage') && <Button onClick={() => setMoving(true)}>{c.cashInOut}</Button>}
          <Button icon={<Printer />} onClick={() => window.print()}>
            {copy.common.print}
          </Button>
        </div>
      </header>
      <section className="grid gap-3 sm:grid-cols-4" aria-label={c.sales}>
        <Stat label={c.sales} value={String(d.sales_count)} />
        <Stat label={c.taken} value={m(d.sales_total_minor)} />
        <Stat label={c.vat} value={m(d.tax_total_minor)} />
        <Stat label={c.refunds} value={`${d.returns_count} · ${m(d.refunds_minor)}`} />
      </section>
      <div className="flex flex-wrap gap-2">
        {d.oversold_sales > 0 && <Badge tone="degraded">{c.oversold(d.oversold_sales)}</Badge>}
        {d.late_sales > 0 && <Badge tone="info">{c.late(d.late_sales)}</Badge>}
        {d.discount_minor > 0 && <Badge tone="neutral">{c.discounts(m(d.discount_minor))}</Badge>}
      </div>
      <section className="rounded-xl border border-line bg-surface p-4">
        <h2 className="mb-2 font-medium">{c.byMethod}</h2>
        <table className="w-full text-sm">
          <thead className="text-left text-fg-subtle">
            <tr>
              <th scope="col">{c.method}</th>
              <th scope="col" className="text-right">
                {c.payments}
              </th>
              <th scope="col" className="text-right">
                {c.refunds}
              </th>
              <th scope="col" className="text-right">
                {c.net}
              </th>
            </tr>
          </thead>
          <tbody>
            {d.by_method.map((x) => (
              <tr key={x.method}>
                <td>{copy.method[x.method] ?? x.method}</td>
                <td className="text-right tabular-nums">{m(x.payments_minor)}</td>
                <td className="text-right tabular-nums">{m(x.refunds_minor)}</td>
                <td className="text-right font-medium tabular-nums">{m(x.net_minor)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
      <section className="rounded-xl border border-line bg-surface p-4">
        <h2 className="mb-2 font-medium">{c.cash}</h2>
        <dl className="grid grid-cols-2 gap-1 text-sm">
          <dt className="text-fg-subtle">{c.float}</dt>
          <dd className="text-right tabular-nums">{m(d.cash.opening_float_minor)}</dd>
          <dt className="text-fg-subtle">{c.cashSales}</dt>
          <dd className="text-right tabular-nums">{m(d.cash.cash_sales_minor)}</dd>
          <dt className="text-fg-subtle">{c.cashRefunds}</dt>
          <dd className="text-right tabular-nums">−{m(d.cash.cash_refunds_minor)}</dd>
          <dt className="text-fg-subtle">{c.paidIn}</dt>
          <dd className="text-right tabular-nums">{m(d.cash.paid_in_minor)}</dd>
          <dt className="text-fg-subtle">{c.paidOut}</dt>
          <dd className="text-right tabular-nums">−{m(d.cash.paid_out_minor)}</dd>
          <dt className="font-medium">{c.expected}</dt>
          <dd className="text-right font-semibold tabular-nums">{m(d.cash.expected_minor)}</dd>
          {d.counted_cash_minor !== null && (
            <>
              <dt className="font-medium">{c.counted}</dt>
              <dd className="text-right font-semibold tabular-nums">{m(d.counted_cash_minor)}</dd>
              <dt className="font-medium">{c.variance}</dt>
              <dd className={`text-right font-semibold tabular-nums ${(d.variance_minor ?? 0) < 0 ? 'text-down' : ''}`}>{m(d.variance_minor ?? 0)}</dd>
            </>
          )}
        </dl>
        {d.cash_movements.length > 0 && (
          <ul className="mt-3 space-y-1 text-sm" aria-label={c.movements}>
            {d.cash_movements.map((x) => (
              <li key={x.id} className="flex justify-between gap-3">
                <span>
                  {x.kind === 'in' ? c.in : c.out}: {x.reason}
                  {x.account_code && ` (${x.account_code})`}
                </span>
                <span className="tabular-nums">{m(x.amount_minor)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>
      {moving && <CashMovement sessionId={s.id} currency={s.currency} onClose={() => setMoving(false)} />}
    </main>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-xl border border-line bg-surface p-3">
      <p className="text-xs text-fg-subtle">{label}</p>
      <p className="font-display text-lg font-semibold tabular-nums">{value}</p>
    </div>
  )
}

/** Cash paid into or out of the drawer, with a reason (an account only for a posted movement; pos.md §3). */
function CashMovement({ sessionId, currency, onClose }: { sessionId: string; currency: string; onClose: () => void }) {
  const copy = usePosCopy()
  const c = copy.report
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const [kind, setKind] = useState<'in' | 'out'>('out')
  const [amount, setAmount] = useState('')
  const [reason, setReason] = useState('')
  const [account, setAccount] = useState('')
  const [error, setError] = useState('')
  const v = parseAmount(amount, currency)
  const save = async () => {
    if (!v || !reason.trim()) return
    try {
      await pos.addMovement(client, sessionId, { kind, amount_minor: v, reason: reason.trim(), account_code: account.trim() || undefined })
      await qc.invalidateQueries({ queryKey: posKeys.report(sessionId) })
      onClose()
    } catch (err) {
      setError(ProblemError.is(err) ? err.message : c.recordFailed)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={c.cashInOut}
      footer={
        <>
          <Button onClick={onClose}>{copy.common.cancel}</Button>
          <Button variant="accent" disabled={!v || !reason.trim()} onClick={() => void save()}>
            {c.record}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label={c.kind}>
          <Select value={kind} onChange={(e) => setKind(e.target.value as 'in' | 'out')} options={[{ value: 'out', label: c.paidOutOf }, { value: 'in', label: c.paidInto }]} />
        </Field>
        <Field label={c.amount} error={error || undefined}>
          <MoneyInput currency={currency} value={amount} onChange={(e) => setAmount(e.target.value)} autoFocus />
        </Field>
        <Field label={c.reason} required>
          <Input value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
        <Field label={c.account} help={c.accountHelp}>
          <Input value={account} onChange={(e) => setAccount(e.target.value)} inputMode="numeric" placeholder="1110" />
        </Field>
      </div>
    </Dialog>
  )
}
