import { useMemo, useState } from 'react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys, type PosMethod, type Return, type Sale } from '@owletly/sdk/modules/pos'
import { Button, Checkbox, EmptyState, Field, Input, OwlLoader, Select, cn, formatDateTime, formatMoney } from '@owletly/ui'
import { useQueryClient } from '@tanstack/react-query'
import { formatQty, parseQty } from '../lib/pricing'
import { usePosCopy } from '../lib/i18n'
import { useTill } from '../till'

/**
 * Takes a sale back at the counter (POST /v1/pos/sales/{id}/returns): the goods back on the shelf unless they are
 * damaged, the refund paid back the way the customer paid (newest payment first, across methods) or by one method the
 * sale was paid with; idempotent on the till's client_id. Online only: a return needs the sale as the server holds it.
 */
export function Component() {
  const t = useTill()
  const c = usePosCopy().returns
  const [q, setQ] = useState('')
  const [picked, setPicked] = useState<string | null>(null)
  const sales = useOwletlyQuery(posKeys.sales({ register_id: t.registerId }), (cl, { signal }) => pos.listSales(cl, { register_id: t.registerId, limit: 50 }, { signal }), {
    enabled: t.online,
    retry: false,
  })
  const needle = q.trim().toLowerCase()
  const matches = (s: Sale) =>
    !needle || [s.number, s.order_number, s.provisional_number ?? ''].some((n) => n.toLowerCase().includes(needle))
  const local = (sales.data?.data ?? []).filter(matches)
  // an older sale than the last 50, by the number on its receipt (the provisional one of an offline receipt too)
  const byNumber = useOwletlyQuery(posKeys.sales({ number: needle }), (cl, { signal }) => pos.listSales(cl, { number: q.trim(), limit: 5 }, { signal }), {
    enabled: t.online && needle.length >= 4 && Boolean(sales.data) && local.length === 0,
    retry: false,
  })
  if (!t.online) return <EmptyState title={c.needsServer} description={c.needsServerHelp} />
  if (!t.session) return <EmptyState title={c.noSession} description={c.noSessionHelp} />
  const list = local.length > 0 ? local : (byNumber.data?.data ?? [])
  const sale = [...(sales.data?.data ?? []), ...(byNumber.data?.data ?? [])].find((s) => s.id === picked)
  return (
    <main className="grid w-full flex-1 gap-4 p-4 lg:grid-cols-[360px_minmax(0,1fr)]">
      <section aria-label={c.recent} className="space-y-3">
        <Input aria-label={c.find} placeholder={c.findPlaceholder} value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
        {sales.isPending ? (
          <OwlLoader label={c.loading} />
        ) : (
          <ul className="max-h-[70vh] space-y-2 overflow-y-auto">
            {list.map((s) => (
              <li key={s.id}>
                <button
                  type="button"
                  onClick={() => setPicked(s.id)}
                  className={cn('w-full rounded-lg border bg-surface p-3 text-left text-sm', picked === s.id ? 'border-accent' : 'border-line')}
                >
                  <span className="flex justify-between font-medium">
                    {s.number}
                    <span className="tabular-nums">{formatMoney(s.total_minor, { currency: s.currency })}</span>
                  </span>
                  <span className="text-xs text-fg-subtle">
                    {formatDateTime(s.sold_at, 'datetime')}
                    {s.provisional_number && ` · ${c.provisional(s.provisional_number)}`}
                  </span>
                </button>
              </li>
            ))}
            {list.length === 0 && !byNumber.isFetching && <li className="text-sm text-fg-subtle">{c.noMatch}</li>}
          </ul>
        )}
      </section>
      {sale ? <ReturnForm key={sale.id} sale={sale} /> : <EmptyState title={c.pick} description={c.pickHelp} />}
    </main>
  )
}

function ReturnForm({ sale }: { sale: Sale }) {
  const t = useTill()
  const copy = usePosCopy()
  const c = copy.returns
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const returns = useOwletlyQuery(posKeys.returns(sale.id), (c, { signal }) => pos.listReturns(c, sale.id, { signal }), { retry: false })
  const [qty, setQty] = useState<Record<string, string>>({})
  const [reason, setReason] = useState('')
  const [restock, setRestock] = useState(true)
  const [method, setMethod] = useState<'' | PosMethod>('')
  const [clientId] = useState(() => newIdempotencyKey())
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [done, setDone] = useState<Return | null>(null)
  const m = (minor: number) => formatMoney(minor, { currency: sale.currency })

  const left = useMemo(() => {
    const out = new Map<string, bigint>()
    for (const l of sale.lines) out.set(l.product_id, (out.get(l.product_id) ?? 0n) + (parseQty(l.qty) ?? 0n))
    for (const r of returns.data?.data ?? []) for (const l of r.lines) out.set(l.product_id, (out.get(l.product_id) ?? 0n) - (parseQty(l.qty) ?? 0n))
    return out
  }, [sale.lines, returns.data])
  const methods = [...new Set(sale.payments.filter((p) => p.kind === 'payment').map((p) => p.method))]
  const lines = Object.entries(qty)
    .map(([product_id, v]) => ({ product_id, qty: v.trim() }))
    .filter((l) => (parseQty(l.qty) ?? 0n) > 0n)
  const tooMany = lines.some((l) => (parseQty(l.qty) ?? 0n) > (left.get(l.product_id) ?? 0n))

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await pos.takeBack(client, sale.id, { client_id: clientId, register_id: t.registerId, lines, reason: reason.trim(), restock, refund_method: method || undefined })
      setDone(r)
      await qc.invalidateQueries({ queryKey: posKeys.returns(sale.id) })
    } catch (err) {
      setError(ProblemError.is(err) ? err.message : c.failed)
    } finally {
      setBusy(false)
    }
  }

  if (done) {
    return (
      <section className="space-y-3 rounded-xl border border-line bg-surface p-4" aria-label={c.recorded(done.return_number)}>
        <h2 className="font-display text-lg font-semibold">{c.recorded(done.return_number)}</h2>
        <p className="text-sm">{c.payBack(m(done.refund_minor))}</p>
        <ul className="text-sm">
          {done.refunds.map((r) => (
            <li key={r.method}>
              {copy.method[r.method]}: <strong className="tabular-nums">{m(r.amount_minor)}</strong>
              {r.method !== 'cash' && c.ownTerminal}
            </li>
          ))}
        </ul>
      </section>
    )
  }
  return (
    <form
      className="space-y-4 rounded-xl border border-line bg-surface p-4"
      aria-label={c.returnOf(sale.number)}
      onSubmit={(e) => {
        e.preventDefault()
        void submit()
      }}
    >
      <h2 className="font-display text-lg font-semibold">{c.takeBackFrom(sale.number)}</h2>
      <ul className="divide-y divide-line">
        {sale.lines.map((l) => (
          <li key={l.id} className="flex flex-wrap items-center justify-between gap-3 py-2 text-sm">
            <span>
              {l.name} <span className="text-fg-subtle">{c.returnable(formatQty(left.get(l.product_id) ?? 0n), l.qty)}</span>
            </span>
            <span className="w-20">
              <Input
                size="sm"
                className="text-center"
                aria-label={c.howMany(l.name)}
                inputMode="decimal"
                value={qty[l.product_id] ?? ''}
                placeholder="0"
                onChange={(e) => setQty((x) => ({ ...x, [l.product_id]: e.target.value }))}
              />
            </span>
          </li>
        ))}
      </ul>
      <Field label={c.reason}>
        <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder={c.reasonPlaceholder} />
      </Field>
      <Checkbox checked={restock} onChange={(e) => setRestock(e.target.checked)} label={c.restock} />
      <Field label={c.payBackBy} help={c.payBackHelp}>
        <Select
          value={method}
          onChange={(e) => setMethod(e.target.value as '' | PosMethod)}
          options={[{ value: '', label: c.asPaid }, ...methods.map((x) => ({ value: x, label: c.allBy(copy.method[x]) }))]}
        />
      </Field>
      {tooMany && (
        <p role="alert" className="text-sm text-down">
          {c.tooMany}
        </p>
      )}
      {error && (
        <p role="alert" className="text-sm text-down">
          {error}
        </p>
      )}
      <Button type="submit" variant="accent" loading={busy} disabled={lines.length === 0 || tooMany}>
        {c.submit}
      </Button>
    </form>
  )
}
