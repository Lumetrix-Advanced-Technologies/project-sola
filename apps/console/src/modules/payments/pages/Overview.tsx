import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { ArrowRight, CircleAlert, Hourglass, PlugZap, Scale } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentAttempt, type ProviderStats } from '@owletly/sdk/modules/payments'
import { Card, CardBody, CardHeader, DataTable, EmptyState, Money, Select, Skeleton, buttonClass, cn, type Column } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { MoneySplit } from '../components/MoneySplit'
import { ModeBadge, PaymentStatusPill } from '../components/bits'
import { useWorkspace } from '../lib/access'
import { providerLabel, purposeLabel, reasonText } from '../lib/labels'
import { orderCurrencies, pctText, totalsByCurrency } from '../lib/money'
import { ProblemNotice } from '../lib/problem'
import { availableProviders, useProviders, withheldProviders } from '../lib/queries'
import { When } from '../lib/time'

const RANGES = [
  { value: '7', label: 'Last 7 days' },
  { value: '30', label: 'Last 30 days' },
  { value: '90', label: 'Last 90 days' },
]

/** Payments overview: what shoppers paid online, where it went, per provider, and what needs a look. */
export function Component() {
  const ws = useWorkspace()
  const navigate = useNavigate()
  const [search, setSearch] = useSearchParams()
  const days = RANGES.some((r) => r.value === search.get('range')) ? Number(search.get('range')) : 30
  // the range is anchored when the page opens (a moving "now" would refetch on every render)
  const [now] = useState(() => Date.now())
  const range = useMemo(() => ({ from: new Date(now - days * 86_400_000).toISOString() }), [now, days])

  const stats = useOwletlyQuery(paymentsKeys.stats(range), (c, { signal }) => payments.stats(c, range, { signal }))
  const providers = useProviders()
  const recent = useOwletlyQuery(paymentsKeys.attempts({ limit: 6 }), (c, { signal }) => payments.listAttempts(c, { limit: 6 }, { signal }))

  const offered = availableProviders(providers.data?.data)
  const mode = offered.find((p) => p.default)?.mode ?? offered[0]?.mode
  const totals = useMemo(() => orderCurrencies(totalsByCurrency(stats.data?.by_provider ?? []), ws.currency), [stats.data, ws.currency])
  const [pickedCurrency, setPickedCurrency] = useState<string | null>(null)
  const current = totals.find((t) => t.currency === pickedCurrency) ?? totals[0]
  // a provider an operator override withholds is not offered, but the shop must still be told it is paused (BUG-0481)
  const notReady = [...offered.filter((p) => !p.ready || !p.enabled), ...withheldProviders(providers.data?.data)]

  const byStatus = stats.data?.by_status ?? {}
  const waiting = (byStatus.created ?? 0) + (byStatus.requires_action ?? 0) + (byStatus.authorised ?? 0)
  const failed = (byStatus.failed ?? 0) + (byStatus.expired ?? 0) + (byStatus.cancelled ?? 0)
  const openDisputes = stats.data?.open_disputes ?? 0

  const rangeLabel = RANGES.find((r) => r.value === String(days))?.label.toLowerCase() ?? `last ${days} days`

  return (
    <PaymentsPage
      title="Online payments"
      description={railLine(ws.pack?.checkout_payment_providers, ws.pack?.cash_on_delivery)}
      meta={mode ? <ModeBadge mode={mode} withHint /> : null}
      actions={
        <Select
          aria-label="Period"
          size="sm"
          value={String(days)}
          options={RANGES}
          onChange={(e) => {
            const next = new URLSearchParams(search)
            next.set('range', e.target.value)
            setSearch(next, { replace: true })
          }}
        />
      }
    >
      {stats.error ? <ProblemNotice error={stats.error} onRetry={() => void stats.refetch()} /> : null}

      {notReady.length > 0 ? (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-degraded/30 bg-degraded/6 px-4 py-3 text-sm">
          <PlugZap className="size-4 shrink-0 text-degraded" aria-hidden="true" />
          <p className="min-w-0 flex-1 text-fg">
            {notReady
              .map((p) => `${providerLabel(p.name)}: ${(!p.available ? reasonText(p.reason) : !p.enabled ? 'switched off.' : reasonText(p.reason)) ?? 'not ready.'}`)
              .join(' ')}
          </p>
          <Link to="/payments/providers" className={buttonClass({ size: 'sm', variant: 'secondary' })}>
            Set up providers
          </Link>
        </div>
      ) : null}

      <section aria-labelledby="pay-volume" className="rounded-xl border border-line bg-surface px-5 py-5 sm:px-6">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 id="pay-volume" className="text-sm text-fg-muted">
              Paid online, {rangeLabel}
            </h2>
            {stats.isPending ? (
              <Skeleton className="mt-2 h-10 w-48" />
            ) : (
              <p className="mt-1 font-display text-4xl font-semibold tracking-[-0.02em] text-fg">
                <Money minor={current?.volume ?? 0} currency={current?.currency ?? ws.currency} fraction="auto" tabular={false} />
              </p>
            )}
          </div>
          <div className="flex flex-col items-end gap-2">
            {totals.length > 1 ? (
              <Select
                aria-label="Currency"
                size="sm"
                value={current?.currency}
                options={totals.map((t) => ({ value: t.currency, label: t.currency }))}
                onChange={(e) => setPickedCurrency(e.target.value)}
              />
            ) : null}
            {current ? (
              <p className="text-sm text-fg-muted">
                {current.paid} of {current.attempts} payment{current.attempts === 1 ? '' : 's'} completed
                {current.attempts > 0 ? <span className="text-fg-subtle"> ({pctText(current.paid / current.attempts)})</span> : null}
              </p>
            ) : null}
          </div>
        </div>
        {stats.isPending ? (
          <Skeleton className="mt-6 h-3 w-full rounded-full" />
        ) : current && current.volume > 0 ? (
          <MoneySplit
            className="mt-6"
            currency={current.currency}
            volume={current.volume}
            net={current.net}
            fees={current.fees}
            refunded={current.refunded}
            disputeLost={current.disputeLost}
          />
        ) : (
          <EmptyState
            size="sm"
            className="py-6"
            title="No online payments in this period"
            description={
              ws.pack?.cash_on_delivery
                ? 'Shoppers who choose bKash at checkout pay straight into your bKash merchant account. Cash on delivery orders do not show here.'
                : notReady.length === 0 && offered.length > 0
                  ? 'Card payments appear here as soon as a shopper pays at checkout.'
                  : 'Card payments appear here once your Stripe account is connected and switched on.'
            }
            action={
              <Link to="/payments/providers" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                Check providers
              </Link>
            }
          />
        )}
        {current && current.applicationFees > 0 ? (
          <p className="mt-4 text-xs text-fg-subtle">
            Includes an Owletly platform fee of <Money minor={current.applicationFees} currency={current.currency} fraction="auto" /> taken by Stripe on Owletly&rsquo;s behalf.
          </p>
        ) : null}
      </section>

      <div className="grid grid-cols-[minmax(0,1fr)] gap-6 xl:grid-cols-[minmax(0,1fr)_320px]">
        <Card>
          <CardHeader title="By provider" description={`Payments started ${rangeLabel}.`} />
          <ProviderTable rows={current?.providers} loading={stats.isPending} />
        </Card>

        <Card>
          <CardHeader title="Needs a look" />
          <CardBody className="flex flex-col gap-1 pb-3">
            <AttentionRow
              icon={<Scale />}
              tone={openDisputes > 0 ? 'down' : 'neutral'}
              count={openDisputes}
              label={openDisputes === 1 ? 'open dispute' : 'open disputes'}
              to="/payments/disputes?status=open"
              loading={stats.isPending}
            />
            <AttentionRow
              icon={<Hourglass />}
              tone={waiting > 0 ? 'info' : 'neutral'}
              count={waiting}
              label={waiting === 1 ? 'payment waiting for the shopper' : 'payments waiting for the shopper'}
              to="/payments/transactions?status=open"
              loading={stats.isPending}
            />
            <AttentionRow
              icon={<CircleAlert />}
              tone="neutral"
              count={failed}
              label={failed === 1 ? 'payment failed or expired' : 'payments failed or expired'}
              to="/payments/transactions?status=unpaid"
              loading={stats.isPending}
            />
          </CardBody>
        </Card>
      </div>

      <Card>
        <CardHeader
          title="Latest payments"
          actions={
            <Link to="/payments/transactions" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              All transactions <ArrowRight aria-hidden="true" />
            </Link>
          }
        />
        {recent.error ? (
          <CardBody>
            <ProblemNotice error={recent.error} compact onRetry={() => void recent.refetch()} />
          </CardBody>
        ) : (
          <DataTable<PaymentAttempt>
            className="rounded-none border-x-0 border-b-0"
            columns={recentColumns(ws.timeZone)}
            rows={recent.data?.data}
            loading={recent.isPending}
            getRowId={(r) => r.id}
            onRowClick={(r) => navigate(`/payments/transactions/${r.id}`)}
            caption="Latest payments"
            empty={<p className="px-4 py-8 text-center text-sm text-fg-muted">No payments yet.</p>}
          />
        )}
      </Card>
    </PaymentsPage>
  )
}

function railLine(providers: string[] | undefined, cod: boolean | undefined): string {
  const names = (providers ?? []).map(providerLabel)
  if (!names.length) return 'Money shoppers pay online goes straight to your own account. Owletly never holds it.'
  const list = names.join(' and ')
  return cod
    ? `Shoppers pay by cash on delivery or ${list}. Online payments go straight to your own ${list} account; Owletly never holds the money.`
    : `Shoppers pay by card through ${list}. Money goes straight to your own ${list} account; Owletly never holds it.`
}

function AttentionRow({
  icon,
  tone,
  count,
  label,
  to,
  loading,
}: {
  icon: ReactNode
  tone: 'down' | 'info' | 'neutral'
  count: number
  label: string
  to: string
  loading?: boolean
}) {
  return (
    <Link
      to={to}
      className="-mx-2 flex items-center gap-3 rounded-md px-2 py-2.5 text-sm outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
    >
      <span
        aria-hidden="true"
        className={cn(
          'flex size-8 shrink-0 items-center justify-center rounded-full [&_svg]:size-4',
          tone === 'down' ? 'bg-down/10 text-down' : tone === 'info' ? 'bg-info/10 text-info' : 'bg-fg/6 text-fg-subtle',
        )}
      >
        {icon}
      </span>
      {loading ? (
        <Skeleton className="h-4 w-40" />
      ) : (
        <span className="min-w-0 flex-1">
          <span className="font-display text-md font-semibold text-fg tabular-nums">{count}</span> <span className="text-fg-muted">{label}</span>
        </span>
      )}
      <ArrowRight className="size-4 shrink-0 text-fg-faint" aria-hidden="true" />
    </Link>
  )
}

function ProviderTable({ rows, loading }: { rows: ProviderStats[] | undefined; loading: boolean }) {
  type Row = ProviderStats
  const columns: Column<Row>[] = [
    { id: 'provider', header: 'Provider', cell: (r) => <span className="font-medium text-fg">{providerLabel(r.provider)}</span> },
    {
      id: 'paid',
      header: 'Completed',
      align: 'right',
      cell: (r) => (
        <span className="whitespace-nowrap tabular-nums">
          {r.paid}/{r.attempts} <span className="text-fg-subtle">({pctText(r.conversion_rate)})</span>
        </span>
      ),
    },
    { id: 'volume', header: 'Paid', align: 'right', cell: (r) => <Money minor={r.volume.minor} currency={r.volume.currency} fraction="auto" /> },
    { id: 'fees', header: 'Fees', align: 'right', hideOnMobile: true, cell: (r) => <Money minor={r.fees.minor} currency={r.fees.currency} fraction="auto" /> },
    {
      id: 'refunded',
      header: 'Refunded',
      align: 'right',
      hideOnMobile: true,
      cell: (r) => (
        <span>
          <Money minor={r.refunded.minor} currency={r.refunded.currency} fraction="auto" />
          {r.refund_rate > 0 ? <span className="ml-1 text-xs text-fg-subtle">({pctText(r.refund_rate)})</span> : null}
        </span>
      ),
    },
    { id: 'net', header: 'Kept', align: 'right', cell: (r) => <Money minor={r.net.minor} currency={r.net.currency} fraction="auto" className="font-medium" /> },
  ]
  return (
    <DataTable<Row>
      className="rounded-none border-x-0 border-b-0"
      columns={columns}
      rows={rows ?? (loading ? undefined : [])}
      loading={loading}
      getRowId={(r) => `${r.provider}:${r.currency}`}
      caption="Payments by provider"
      density="compact"
      empty={<p className="px-4 py-6 text-center text-sm text-fg-muted">No payments in this period.</p>}
    />
  )
}

function recentColumns(timeZone: string): Column<PaymentAttempt>[] {
  return [
    {
      id: 'what',
      header: 'Payment',
      cell: (r) => (
        <Link to={`/payments/transactions/${r.id}`} onClick={(e) => e.stopPropagation()} className="block min-w-0 outline-none hover:underline focus-visible:underline">
          <span className="block truncate font-medium text-fg">{r.description || purposeLabel(r.purpose)}</span>
          <span className="block text-xs text-fg-subtle">
            {providerLabel(r.provider)}, <When value={r.created_at} timeZone={timeZone} format="relative" />
          </span>
          <PaymentStatusPill status={r.status} className="mt-1 md:hidden" />
        </Link>
      ),
    },
    { id: 'status', header: 'Status', hideOnMobile: true, cell: (r) => <PaymentStatusPill status={r.status} /> },
    { id: 'amount', header: 'Amount', align: 'right', cell: (r) => <Money minor={r.amount.minor} currency={r.amount.currency} fraction="auto" className="font-medium" /> },
  ]
}
