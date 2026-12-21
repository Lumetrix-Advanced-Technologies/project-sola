import { useMemo, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Landmark, Scale } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, payoutBalances, type ClearingView, type Payout, type SettleClearing } from '@owletly/sdk/modules/connect'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  Checkbox,
  DataTable,
  DateTime,
  Dialog,
  Drawer,
  Field,
  Input,
  KeyValue,
  Money,
  SkeletonText,
  StatusPill,
  useToast,
  type Column,
} from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf, remittedTaxNote } from '../../lib/platforms'
import { fieldError, ProblemNotice } from '../../lib/problem'
import { Stat } from '../../components/bits'
import { Settlements } from '../../components/Settlements'
import type { DetailProps } from './types'

/** "1,234.50" → 123450 (minor units, 2 decimals). null when it is not an amount. */
export function parseMajor(raw: string): number | null {
  const v = raw.replace(/[,\s৳]/g, '')
  if (!v) return 0
  if (!/^\d+(\.\d{1,2})?$/.test(v)) return null
  const [a, b = ''] = v.split('.')
  return Number(a) * 100 + Number(b.padEnd(2, '0'))
}

const BUCKETS: { key: keyof ClearingView['buckets']; label: string }[] = [
  { key: '0_7', label: '0–7 days' },
  { key: '8_14', label: '8–14 days' },
  { key: '15_30', label: '15–30 days' },
  { key: '31_60', label: '31–60 days' },
  { key: '61_plus', label: 'Over 60 days' },
]

const PAYOUT_STATUS: Record<string, string> = { scheduled: 'Scheduled', in_transit: 'On its way', paid: 'Paid', failed: 'Failed', pending: 'Pending' }
const POSTING: Record<Payout['posting_status'], { label: string; pill: 'ok' | 'neutral' | 'down' | 'degraded' }> = {
  posted: { label: 'Booked', pill: 'ok' },
  pending: { label: 'Not booked yet', pill: 'neutral' },
  failed: { label: 'Booking failed', pill: 'down' },
  reversed: { label: 'Reversed', pill: 'degraded' },
}

/** Channel money: what the channel still owes (the clearing account, aged) and its payouts, booked when paid. */
export default function MoneyTab({ connection: c, canManage }: DetailProps) {
  const name = infoOf(c.platform).short
  const clearing = useOwletlyQuery(connectKeys.clearing(c.id), (cl, { signal }) => connect.clearing(cl, c.id, { signal }), { staleTime: 15_000 })
  const payouts = useOwletlyQuery(connectKeys.payouts(c.id), (cl, { signal }) => connect.listPayouts(cl, { connection_id: c.id }, { signal }), { staleTime: 15_000 })
  const [open, setOpen] = useState<Payout | null>(null)
  const [settling, setSettling] = useState(false)
  const view = clearing.data?.data.find((v) => v.connection_id === c.id)
  const currency = view?.currency ?? c.currency ?? 'BDT'

  const columns: Column<Payout>[] = [
    {
      id: 'payout',
      header: 'Payout',
      cell: (p) => (
        <div className="min-w-0">
          <p className="truncate font-mono text-xs text-fg">{p.external_payout_id}</p>
          <p className="text-xs text-fg-subtle">{p.paid_at ? <DateTime value={p.paid_at} format="date" /> : 'Not paid yet'}</p>
        </div>
      ),
    },
    { id: 'status', header: `On ${name}`, cell: (p) => <Badge tone={p.status === 'paid' ? 'ok' : p.status === 'failed' ? 'down' : 'info'}>{PAYOUT_STATUS[p.status] ?? p.status}</Badge> },
    { id: 'gross', header: 'Sales', align: 'right', cell: (p) => <Money minor={p.gross_minor} currency={p.currency} />, hideOnMobile: true },
    { id: 'fees', header: 'Fees', align: 'right', cell: (p) => <Money minor={-p.fees_minor} currency={p.currency} />, hideOnMobile: true },
    { id: 'net', header: 'To your bank', align: 'right', cell: (p) => <Money minor={p.net_minor} currency={p.currency} className="font-medium" /> },
    {
      id: 'booked',
      header: 'In books',
      cell: (p) => <StatusPill status={POSTING[p.posting_status].pill} label={`${POSTING[p.posting_status].label}${p.posting_version > 1 ? ` (v${p.posting_version})` : ''}`} />,
    },
  ]

  return (
    <div className="flex flex-col gap-6">
      <p className="max-w-prose text-sm text-fg-muted">
        {name} collects the buyers’ money and pays it out to you. Owletly never holds it: it records each payment on {name}’s clearing account and books every payout to your bank once {name} marks it paid.
        {remittedTaxNote(c.platform) ? ` ${remittedTaxNote(c.platform)}` : ''}
      </p>

      <Settlements connection={c} canManage={canManage} />

      <Card>
        <CardHeader
          title={`What ${name} still owes you`}
          description={view ? `Clearing account ${view.account_code}` : undefined}
          actions={
            view && view.orders.length > 0 ? (
              <Button size="sm" icon={<Scale />} disabled={!canManage} title={!canManage ? NO_PERMISSION : undefined} onClick={() => setSettling(true)}>
                Record a settlement
              </Button>
            ) : null
          }
        />
        <CardBody>
          {clearing.isPending ? (
            <SkeletonText lines={3} label="Loading the clearing balance" />
          ) : clearing.isError ? (
            <ProblemNotice error={clearing.error} compact onRetry={() => void clearing.refetch()} />
          ) : !view ? (
            <p className="text-sm text-fg-muted">Nothing collected by {name} yet.</p>
          ) : (
            <div className="flex flex-col gap-4">
              <LedgerNote view={view} platformName={name} />
              <dl className="grid grid-cols-2 gap-2 md:grid-cols-4">
                <Stat label="Owed to you" value={<Money minor={view.outstanding_minor} currency={currency} />} hint={`${view.orders.length} ${view.orders.length === 1 ? 'order' : 'orders'}`} />
                <Stat
                  label={view.books_available ? 'Ledger balance' : 'Balance from orders'}
                  value={<Money minor={view.balance_minor} currency={currency} />}
                  hint={view.books_available ? 'In books' : 'Not read from books'}
                />
                <Stat label="Oldest unpaid" value={view.orders.length ? `${view.oldest_days} ${view.oldest_days === 1 ? 'day' : 'days'}` : '—'} tone={view.oldest_days > 30 ? 'down' : view.oldest_days > 14 ? 'degraded' : undefined} />
                <Stat
                  label="Not explained"
                  value={<Money minor={view.unexplained_minor} currency={currency} />}
                  hint={view.unexplained_minor > 0 ? 'More than its orders explain' : view.unexplained_minor < 0 ? 'More paid out than collected' : 'Everything matches'}
                  tone={view.unexplained_minor ? 'degraded' : undefined}
                />
              </dl>
              {view.outstanding_minor > 0 ? <Ageing view={view} currency={currency} /> : <p className="text-sm text-fg-muted">Nothing outstanding: every collected order is settled.</p>}
              <p className="text-xs text-fg-subtle">{clearingBasis(view, name)}</p>
              {Object.keys(view.by_method).length ? (
                <p className="text-xs text-fg-subtle">
                  By payment method:{' '}
                  {Object.entries(view.by_method)
                    .map(([m, v]) => `${m.replace(/_/g, ' ')} ${(v / 100).toLocaleString('en-IN')}`)
                    .join(' · ')}
                </p>
              ) : null}
            </div>
          )}
        </CardBody>
      </Card>

      <section aria-labelledby="payouts-h" className="flex flex-col gap-3">
        <h2 id="payouts-h" className="flex items-center gap-2 text-md font-semibold text-fg">
          <Landmark className="size-4 text-fg-subtle" aria-hidden="true" />
          Payouts
        </h2>
        {payouts.isError ? (
          <ProblemNotice error={payouts.error} title="Payouts could not be loaded" onRetry={() => void payouts.refetch()} />
        ) : (
          <DataTable
            columns={columns}
            rows={payouts.data?.data}
            getRowId={(p) => p.id}
            loading={payouts.isPending}
            onRowClick={setOpen}
            selectedId={open?.id}
            caption={`Payouts from ${name}`}
            empty={<p className="py-8 text-center text-sm text-fg-muted">No payouts from {name} yet. Owletly reads them on a schedule; payouts from before you connected are not imported.</p>}
          />
        )}
      </section>
      <PayoutDrawer payout={open} onClose={() => setOpen(null)} platformName={name} />
      {settling && view ? <SettleDialog connectionId={c.id} view={view} platformName={name} onClose={() => setSettling(false)} /> : null}
    </div>
  )
}

/**
 * How the clearing view is built, in one line: each order counts what the channel still owes for it (its total less the
 * fee the channel kept and what the channel took off after import, `reduced_minor`), matched order by order when the
 * channel's payouts name their orders (`per_order`), else newest first against the balance.
 */
export function clearingBasis(view: Pick<ClearingView, 'per_order' | 'books_available'>, platformName: string): string {
  const each = `Each order counts its total less the fee ${platformName} kept and anything ${platformName} took off it after it came in (items cancelled or refunded there).`
  if (view.per_order) return `${each} ${platformName}’s payouts list the orders they pay, so every order not paid out yet is owed.`
  if (!view.books_available) return `${each} Every order not paid out yet is counted as owed.`
  return `${each} ${platformName}’s payouts do not list their orders, so the balance is matched to the newest orders first.`
}

/**
 * Why the balance is not the books balance, when it is not: books keeps the clearing account in the workspace's
 * currency and this channel sells in another (a USD Whop shop in a BDT workspace: the view is built from the orders,
 * in the channel's currency), or books did not answer.
 */
export function ledgerNote(
  view: Pick<ClearingView, 'books_available' | 'currency' | 'ledger_balance_minor' | 'ledger_currency'>,
): { kind: 'currency'; ledgerCurrency: string; ledgerMinor: number } | { kind: 'unavailable' } | null {
  if (view.books_available) return null
  const lc = view.ledger_currency?.trim()
  if (lc && lc.toUpperCase() !== view.currency.toUpperCase()) return { kind: 'currency', ledgerCurrency: lc, ledgerMinor: view.ledger_balance_minor ?? 0 }
  return { kind: 'unavailable' }
}

function LedgerNote({ view, platformName }: { view: ClearingView; platformName: string }) {
  const n = ledgerNote(view)
  if (!n) return null
  if (n.kind === 'unavailable')
    return <p className="text-sm text-degraded">Books did not answer, so the balance below is worked out from {platformName}’s orders alone and may not match your books.</p>
  return (
    <p className="text-sm text-fg-muted">
      Books keeps {platformName}’s clearing account in {n.ledgerCurrency}, your workspace’s currency: it holds <Money minor={n.ledgerMinor} currency={n.ledgerCurrency} /> there.
      The amounts below are {platformName}’s own, in {view.currency}, worked out from its orders.
    </p>
  )
}

/** Outstanding money by age, as proportional bars (numbers always written beside them). */
function Ageing({ view, currency }: { view: ClearingView; currency: string }) {
  const max = Math.max(1, ...BUCKETS.map((b) => view.buckets[b.key] ?? 0))
  return (
    <div>
      <p className="mb-1.5 text-sm font-medium text-fg">Age of the money owed</p>
      <ul className="flex flex-col gap-1.5">
        {BUCKETS.map((b, i) => {
          const v = view.buckets[b.key] ?? 0
          return (
            <li key={b.key} className="grid grid-cols-[6.5rem_1fr_auto] items-center gap-2 text-xs">
              <span className="text-fg-muted">{b.label}</span>
              <span className="h-2 overflow-hidden rounded-full bg-fg/6" aria-hidden="true">
                <span className="block h-full origin-left rounded-full" style={{ transform: `scaleX(${v / max})`, background: i < 2 ? 'var(--color-chart-1)' : i < 3 ? 'var(--color-degraded)' : 'var(--color-down)' }} />
              </span>
              <Money minor={v} currency={currency} className="text-fg" />
            </li>
          )
        })}
      </ul>
    </div>
  )
}

function PayoutDrawer({ payout, onClose, platformName }: { payout: Payout | null; onClose: () => void; platformName: string }) {
  const detail = useOwletlyQuery(connectKeys.payout(payout?.id ?? ''), (cl, { signal }) => connect.getPayout(cl, payout!.id, { signal }), { enabled: Boolean(payout) })
  const p = detail.data ?? payout
  return (
    <Drawer open={Boolean(payout)} onClose={onClose} title="Payout" description={p?.external_payout_id} width={520}>
      {p ? (
        <div className="flex flex-col gap-5 px-5 py-4">
          <KeyValue
            items={[
              { label: `On ${platformName}`, value: PAYOUT_STATUS[p.status] ?? p.status },
              { label: 'Paid', value: p.paid_at ? <DateTime value={p.paid_at} /> : 'Not yet' },
              { label: 'Sales', value: <Money minor={p.gross_minor} currency={p.currency} /> },
              { label: 'Fees', value: <Money minor={-p.fees_minor} currency={p.currency} /> },
              ...(p.prebooked_fees_minor ? [{ label: 'Fees already booked per order', value: <Money minor={p.prebooked_fees_minor} currency={p.currency} /> }] : []),
              ...(p.shipping_minor ? [{ label: 'Shipping', value: <Money minor={-p.shipping_minor} currency={p.currency} /> }] : []),
              ...(p.refunds_minor ? [{ label: 'Refunds', value: <Money minor={-p.refunds_minor} currency={p.currency} /> }] : []),
              ...(p.adjustments_minor ? [{ label: 'Adjustments', value: <Money minor={p.adjustments_minor} currency={p.currency} signDisplay="always" /> }] : []),
              { label: 'To your bank', value: <Money minor={p.net_minor} currency={p.currency} className="font-semibold" /> },
              { label: 'In books', value: `${POSTING[p.posting_status].label}${p.posting_version > 1 ? `, version ${p.posting_version}` : ''}` },
              ...(p.journal_entry_id ? [{ label: 'Journal entry', value: <Link className="text-accent-strong underline-offset-2 hover:underline" to={`/books/entries/${p.journal_entry_id}`}>Open in books</Link> }] : []),
              ...(p.posting_error ? [{ label: 'Booking error', value: <span className="text-down">{p.posting_error}</span> }] : []),
            ]}
          />
          {!payoutBalances(p) ? <p className="text-sm text-degraded">The parts do not add up to the net amount; the difference is booked as an adjustment.</p> : null}
          {p.posting_status === 'pending' && p.status !== 'paid' ? <p className="text-sm text-fg-muted">Booked once {platformName} marks it paid. Nothing is booked for a payout that is still on its way.</p> : null}
          {p.reversal_entry_ids?.length ? <p className="text-sm text-fg-muted">{platformName} changed this payout after it was booked, so Owletly reversed the old entry and booked it again.</p> : null}
          <div>
            <h3 className="mb-2 text-sm font-semibold text-fg">Lines</h3>
            {detail.isPending ? (
              <SkeletonText lines={3} label="Loading lines" />
            ) : detail.isError ? (
              <ProblemNotice error={detail.error} compact />
            ) : (detail.data?.lines ?? []).length === 0 ? (
              <p className="text-sm text-fg-muted">No lines.</p>
            ) : (
              <ul className="flex flex-col divide-y divide-line text-sm">
                {detail.data!.lines!.map((l) => (
                  <li key={l.line_no} className="flex items-center gap-3 py-1.5">
                    <span className="w-20 shrink-0 capitalize text-fg-muted">{l.type}</span>
                    <span className="min-w-0 flex-1 truncate text-fg-subtle">{l.external_order_id ?? l.description ?? ''}</span>
                    <Money minor={l.amount_minor} currency={p.currency} />
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      ) : null}
    </Drawer>
  )
}

/** Book money a gateway paid out directly (outside a payout): Dr bank + fees, Cr clearing. */
function SettleDialog({ connectionId, view, platformName, onClose }: { connectionId: string; view: ClearingView; platformName: string; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [picked, setPicked] = useState(() => new Set<string>())
  const [fees, setFees] = useState('')
  const [ref, setRef] = useState('')
  const [date, setDate] = useState('')
  const [touched, setTouched] = useState(false)
  const total = useMemo(() => view.orders.filter((o) => picked.has(o.external_order_id)).reduce((s, o) => s + o.amount_minor, 0), [picked, view.orders])
  const feesMinor = parseMajor(fees)
  const settle = useOwletlyMutation((cl, input: SettleClearing) => connect.settleClearing(cl, connectionId, input), {
    onSuccess: (r) => {
      toast({ tone: 'ok', title: 'Settlement booked', description: `${r.settled} ${r.settled === 1 ? 'order' : 'orders'} settled in books.` })
      void qc.invalidateQueries({ queryKey: connectKeys.all })
      onClose()
    },
  })
  const errs = {
    orders: touched && picked.size === 0 ? 'Choose the orders this settlement paid.' : null,
    fees: feesMinor === null ? 'An amount such as 120 or 120.50.' : feesMinor > total && picked.size ? 'Fees cannot be more than the orders’ total.' : null,
    ref: touched && !ref.trim() ? 'Enter the gateway’s settlement or bank reference.' : null,
  }
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (picked.size === 0 || feesMinor === null || !ref.trim() || (feesMinor ?? 0) > total) return
    settle.mutate({ external_order_ids: [...picked], fees_minor: feesMinor || undefined, reference: ref.trim(), settled_at: date ? new Date(`${date}T12:00:00Z`).toISOString() : undefined })
  }
  return (
    <Dialog
      open
      onClose={() => !settle.isPending && onClose()}
      size="lg"
      title="Record a settlement"
      description={`For money a payment gateway paid you directly for ${platformName} orders (for example a bKash app on your store), outside a ${platformName} payout.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={settle.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="settle" variant="primary" loading={settle.isPending}>
            Book settlement
          </Button>
        </>
      }
    >
      <form id="settle" onSubmit={submit} noValidate className="flex flex-col gap-4 pb-2">
        <fieldset>
          <legend className="text-sm font-medium text-fg">Orders paid</legend>
          {errs.orders ? <p className="text-sm text-down">{errs.orders}</p> : null}
          <ul className="mt-2 max-h-60 overflow-y-auto rounded-lg border border-line">
            {view.orders.map((o) => (
              <li key={o.order_link_id} className="flex items-center gap-3 border-b border-line px-3 py-2 last:border-b-0">
                <Checkbox
                  checked={picked.has(o.external_order_id)}
                  onChange={() =>
                    setPicked((s) => {
                      const n = new Set(s)
                      if (n.has(o.external_order_id)) n.delete(o.external_order_id)
                      else n.add(o.external_order_id)
                      return n
                    })
                  }
                  label={o.external_number || o.external_order_id}
                  description={`${o.payment_method ? `${o.payment_method.replace(/_/g, ' ')} · ` : ''}${o.age_days} ${o.age_days === 1 ? 'day' : 'days'} old`}
                  className="flex-1"
                />
                <Money minor={o.amount_minor} currency={o.currency} />
              </li>
            ))}
          </ul>
          <p className="mt-1.5 text-sm text-fg-muted" aria-live="polite">
            Selected: <Money minor={total} currency={view.currency} />
          </p>
        </fieldset>
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Fees the gateway kept" help={`In ${view.currency}`} error={errs.fees ?? fieldError(settle.error, 'fees_minor')}>
            <Input value={fees} onChange={(e) => setFees(e.target.value)} inputMode="decimal" placeholder="0" />
          </Field>
          <Field label="Reference" required error={errs.ref ?? fieldError(settle.error, 'reference')}>
            <Input value={ref} onChange={(e) => setRef(e.target.value)} maxLength={120} />
          </Field>
          <Field label="Settled on" help="Empty = today" error={fieldError(settle.error, 'settled_at')}>
            <Input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
          </Field>
        </div>
        <p className="text-xs text-fg-subtle">Books: your bank and the fees are debited, {platformName}’s clearing account is credited. Owletly never moves the money itself.</p>
        {settle.isError && !fieldError(settle.error, 'fees_minor', 'reference', 'settled_at') ? <ProblemNotice error={settle.error} compact /> : null}
      </form>
    </Dialog>
  )
}
