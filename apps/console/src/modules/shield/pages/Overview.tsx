import { useMemo, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueries } from '@tanstack/react-query'
import { ArrowRight, FlaskConical, Hourglass, PackageCheck, PhoneMissed, ShieldAlert, TriangleAlert, type LucideIcon } from 'lucide-react'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type Stats } from '@owletly/sdk/modules/shield'
import { Card, CardBody, CardHeader, Money, Skeleton, StatTile, buttonClass, cn } from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { NetworkNoticeCard } from '../components/NetworkNoticeCard'
import { WorkspaceFiguresNotice, useWorkspaceFigures } from '../components/WorkspaceFigures'
import { DecisionBands, RefusalTrend, type TrendPoint } from '../components/Charts'
import { ProblemNotice } from '../lib/problem'
import { BASIS, CALL_STATUS, SHIPMENT_STATUS } from '../lib/labels'
import { addDays, count, evidence, periodWindow, pct, weeklyWindows } from '../lib/format'
import { useShieldSettings } from '../lib/queries'

const PERIODS = [
  { days: 7, label: '7 days' },
  { days: 30, label: '30 days' },
  { days: 90, label: '90 days' },
] as const

const WEEKS = 12

function useStats(from: string, to: string, enabled: boolean) {
  return useOwletlyQuery(shieldKeys.stats({ from, to }), (c, { signal }) => shield.stats(c, { from, to }, { signal }), { enabled })
}

export function Component() {
  const [params, setParams] = useSearchParams()
  const days = Number(params.get('days')) || 30
  const period = useMemo(() => periodWindow(days), [days])
  // the same number of days just before the period, for the deltas
  const prevWindow = useMemo(() => periodWindow(days, addDays(period.from, -1)), [days, period.from])

  // the figures are the whole workspace's: a branch-scoped member is refused them (BUG-1502) and is not asked
  const figures = useWorkspaceFigures()
  const stats = useStats(period.from, period.to, figures.allowed)
  const prev = useStats(prevWindow.from, prevWindow.to, figures.allowed)
  const settings = useShieldSettings()

  const client = useOwletlyClient()
  const weeks = useMemo(() => weeklyWindows(WEEKS), [])
  const trend = useQueries({
    queries: weeks.map((w) => ({
      queryKey: shieldKeys.stats({ from: w.from, to: w.to }),
      queryFn: ({ signal }: { signal: AbortSignal }) => shield.stats(client, { from: w.from, to: w.to }, { signal }),
      staleTime: 5 * 60_000,
      enabled: figures.allowed,
    })),
    combine: (results) => ({
      pending: results.some((r) => r.isPending),
      error: results.find((r) => r.error)?.error ?? null,
      points: results.map((r, i): TrendPoint => {
        const d = r.data
        const finished = d ? d.delivered + d.refused + d.returned : 0
        return { label: weeks[i]!.label, finished, refused: d ? d.refused + d.returned : 0, rate: d && finished ? d.refusal_rate : null }
      }),
    }),
  })

  const s = stats.data
  const p = prev.data
  const finished = s ? s.delivered + s.refused + s.returned : 0
  const prevFinished = p ? p.delivered + p.refused + p.returned : 0
  // a rate moves in percentage points, not percent of itself
  const rateDelta = s && p && finished && prevFinished ? s.refusal_rate - p.refusal_rate : undefined
  const assessedDelta = s && p && p.assessed > 0 ? (s.assessed - p.assessed) / p.assessed : undefined

  if (figures.ready && !figures.allowed) {
    return (
      <ShieldPage title="Order risk" description="The cash-on-delivery orders of your branches waiting on a call, a review or an advance payment.">
        <div className="grid grid-cols-1 items-start gap-6 min-[85rem]:grid-cols-[minmax(0,1fr)_320px]">
          <WorkspaceFiguresNotice what="The risk numbers" />
          <NeedsYou />
        </div>
      </ShieldPage>
    )
  }

  return (
    <ShieldPage
      title="Order risk"
      description="How Order risk scored your cash-on-delivery orders, what it asked customers to do, and what came back."
      actions={
        <div role="group" aria-label="Period" className="inline-flex rounded-md border border-line-strong bg-surface p-0.5">
          {PERIODS.map((o) => (
            <button
              key={o.days}
              type="button"
              aria-pressed={days === o.days}
              onClick={() =>
                setParams(
                  (prev) => {
                    const n = new URLSearchParams(prev)
                    if (o.days === 30) n.delete('days')
                    else n.set('days', String(o.days))
                    return n
                  },
                  { replace: true },
                )
              }
              className={cn(
                'h-7 rounded-[5px] px-2.5 text-xs font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]',
                days === o.days ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
              )}
            >
              {o.label}
            </button>
          ))}
        </div>
      }
    >
      {stats.error ? <ProblemNotice error={stats.error} title="The risk numbers did not load" onRetry={() => void stats.refetch()} /> : null}

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 min-[85rem]:grid-cols-4">
        <StatTile
          label="Orders assessed"
          loading={stats.isPending}
          value={s ? count(s.assessed) : '—'}
          delta={assessedDelta !== undefined ? { value: assessedDelta, period: `vs previous ${days} days` } : undefined}
          hint={s && s.assessed ? `avg score ${Math.round(s.avg_score)}` : undefined}
        />
        <StatTile
          label="Refusal rate"
          loading={stats.isPending}
          value={s ? (finished ? pct(s.refusal_rate) : '—') : '—'}
          delta={rateDelta !== undefined ? { value: rateDelta, period: `points vs previous ${days} days`, goodWhen: 'down' } : undefined}
          hint={s ? `${count(s.refused + s.returned)} of ${count(finished)} came back` : undefined}
        />
        <StatTile
          label="Savings (estimate)"
          loading={stats.isPending}
          value={s ? <Money minor={s.savings_estimate_minor} currency={s.currency} compact tabular={false} /> : '—'}
          hint={
            s ? (
              <span title="Σ refusal probability of the orders cancelled during verification, times the average return cost">
                ≈ {evidence(Math.round(s.prevented_rto * 10) / 10)} returns avoided
              </span>
            ) : undefined
          }
        />
        <StatTile
          label="Advance fees collected"
          loading={stats.isPending}
          value={s ? <Money minor={s.advance_fees.collected_minor} currency={s.currency} compact tabular={false} /> : '—'}
          hint={s ? `${count(s.advance_fees.paid)} of ${count(s.advance_fees.requested)} paid` : undefined}
        />
      </div>

      <div className="grid grid-cols-1 items-start gap-6 min-[85rem]:grid-cols-[minmax(0,1fr)_320px]">
        <div className="flex min-w-0 flex-col gap-6">
          <Card>
            <CardHeader
              title="Decisions and outcomes"
              description={
                s ? `${count(s.assessed)} orders assessed ${period.label}. "Came back" counts parcels that finished in the period.` : 'Loading the period…'
              }
            />
            <CardBody>
              {stats.isPending ? (
                <div className="flex flex-col gap-3">
                  {[0, 1, 2].map((i) => (
                    <Skeleton key={i} className="h-6 w-full" />
                  ))}
                </div>
              ) : s ? (
                <>
                  <DecisionBands stats={s} />
                  <BasisLine stats={s} />
                </>
              ) : null}
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Refusal rate by week" description={`Refused and returned parcels as a share of those that finished, last ${WEEKS} weeks.`} />
            <CardBody>
              {trend.error ? (
                <ProblemNotice error={trend.error} compact />
              ) : trend.pending ? (
                <Skeleton className="h-[200px] w-full" />
              ) : trend.points.every((t) => t.finished === 0) ? (
                <p className="py-10 text-center text-sm text-fg-subtle">No parcel has finished in the last {WEEKS} weeks yet.</p>
              ) : (
                <RefusalTrend points={trend.points} prior={settings.data?.settings.prior_refusal_rate} />
              )}
            </CardBody>
          </Card>
        </div>
        <div className="flex min-w-0 flex-col gap-6">
          <NeedsYou />
          <SavingsCard stats={s} loading={stats.isPending} />
        </div>
      </div>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-3">
        <FunnelCard
          title="Voice confirmation"
          loading={stats.isPending}
          link={{ to: '/shield/verification', label: 'Open calls' }}
          rows={
            s ? (['confirmed', 'no_answer', 'declined', 'failed'] as const).map((k) => ({ label: CALL_STATUS[k].label, value: s.voice_calls[k] ?? 0 })) : []
          }
          empty="No calls were placed in this period."
        />
        <FunnelCard
          title="Advance payments"
          loading={stats.isPending}
          link={{ to: '/shield/verification?tab=advance', label: 'Open payments' }}
          rows={
            s
              ? [
                  { label: 'Requested', value: s.advance_fees.requested },
                  { label: 'Paid', value: s.advance_fees.paid },
                  { label: 'Expired', value: s.advance_fees.expired },
                  { label: 'Refunded', value: s.advance_fees.refunded },
                  ...(s.advance_fees.unallocated ? [{ label: 'Paid late or twice', value: s.advance_fees.unallocated }] : []),
                ]
              : []
          }
          empty="No advance was requested in this period."
        />
        <FunnelCard
          title="Parcels booked"
          loading={stats.isPending}
          link={{ to: '/shield/dispatch?tab=parcels', label: 'Open parcels' }}
          rows={
            s
              ? (['booked', 'in_transit', 'delivered', 'returned', 'cancelled'] as const).map((k) => ({
                  label: SHIPMENT_STATUS[k].label,
                  value: s.shipments[k] ?? 0,
                }))
              : []
          }
          empty="No parcel was booked in this period."
        />
      </div>

      {s && !s.network_participation ? (
        <p className="rounded-lg border border-line bg-surface-2/60 px-4 py-3 text-sm text-fg-muted">
          This workspace does not share outcomes with the Owletly network, so scores use only courier history and your own orders.
        </p>
      ) : null}
      <NetworkNoticeCard />
    </ShieldPage>
  )
}

function BasisLine({ stats }: { stats: Stats }) {
  const parts = Object.entries(stats.decision_basis)
    .filter(([, n]) => (n ?? 0) > 0)
    .map(([b, n]) => `${count(n ?? 0)} ${BASIS[b as keyof typeof BASIS] ?? b}`)
  if (!parts.length) return null
  return <p className="mt-3 text-xs text-fg-subtle">Decided {parts.join(', ')}. Predicted is the model's average refusal probability for those orders.</p>
}

function SavingsCard({ stats, loading }: { stats: Stats | undefined; loading: boolean }) {
  return (
    <Card>
      <CardHeader title="What refusals cost" description="The estimate counts orders cancelled during verification, before a parcel was booked." />
      <CardBody className="flex flex-col gap-4">
        {loading || !stats ? (
          <Skeleton className="h-24 w-full" />
        ) : (
          <>
            <dl className="grid grid-cols-2 gap-3">
              <div className="rounded-md bg-surface-2/60 px-3 py-2.5">
                <dt className="text-xs text-fg-subtle">Saved (estimate)</dt>
                <dd className="mt-0.5 text-lg font-semibold text-fg">
                  <Money minor={stats.savings_estimate_minor} currency={stats.currency} fraction="auto" tabular={false} />
                </dd>
              </div>
              <div className="rounded-md bg-surface-2/60 px-3 py-2.5">
                <dt className="text-xs text-fg-subtle">Return fees paid</dt>
                <dd className="mt-0.5 text-lg font-semibold text-fg">
                  <Money minor={stats.return_fees_minor} currency={stats.currency} fraction="auto" tabular={false} />
                </dd>
              </div>
            </dl>
            <p className="text-sm text-fg-muted">
              {stats.prevented_rto > 0 ? (
                <>
                  Orders cancelled during verification (declined on the call, advance not paid, or cancelled by you) had {evidence(Math.round(stats.prevented_rto * 100) / 100)} expected returns. At{' '}
                  <Money minor={stats.return_cost_minor} currency={stats.currency} fraction="auto" /> per returned parcel, that is the estimate above.
                </>
              ) : (
                <>
                  No order was cancelled during verification in this period, so there is nothing to count yet. Each parcel that comes back costs you about{' '}
                  <Money minor={stats.return_cost_minor} currency={stats.currency} fraction="auto" /> in return fees.
                </>
              )}
            </p>
          </>
        )}
      </CardBody>
    </Card>
  )
}

function FunnelCard({
  title,
  rows,
  loading,
  empty,
  link,
}: {
  title: string
  rows: { label: string; value: number }[]
  loading: boolean
  empty: string
  link: { to: string; label: string }
}) {
  const max = Math.max(1, ...rows.map((r) => r.value))
  const total = rows.reduce((n, r) => n + r.value, 0)
  return (
    <Card className="flex flex-col">
      <CardHeader
        title={title}
        actions={
          <Link to={link.to} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            {link.label}
            <ArrowRight className="size-3.5" aria-hidden="true" />
          </Link>
        }
      />
      <CardBody className="flex-1">
        {loading ? (
          <Skeleton className="h-24 w-full" />
        ) : total === 0 ? (
          <p className="py-4 text-sm text-fg-subtle">{empty}</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {rows.map((r) => (
              <li key={r.label} className="grid grid-cols-[116px_1fr_40px] items-center gap-2 text-sm">
                <span className="truncate text-fg-muted">{r.label}</span>
                <span className="h-2 min-w-0">
                  <span
                    className="block h-full rounded-r-[4px] bg-[var(--shield-mark)]"
                    style={{ width: `${(r.value / max) * 100}%`, opacity: r.value ? 1 : 0 }}
                  />
                </span>
                <span className="text-right font-medium tabular-nums text-fg">{count(r.value)}</span>
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  )
}

/** Work waiting on the merchant right now (not windowed): review, unpaid advances, parcels, ready orders. */
function NeedsYou() {
  const queue = useOwletlyQuery(
    shieldKeys.verifications(['manual_review', 'awaiting_payment', 'advance_pending', 'retry_wait', 'exhausted', 'voice_pending', 'calling']),
    (c, { signal }) =>
      shield.listVerifications(
        c,
        { limit: 200, state: ['manual_review', 'awaiting_payment', 'advance_pending', 'retry_wait', 'exhausted', 'voice_pending', 'calling'] },
        { signal },
      ),
    { refetchInterval: 60_000 },
  )
  const attention = useOwletlyQuery(shieldKeys.shipments({ needs_attention: true, limit: 50 }), (c, { signal }) =>
    shield.listShipments(c, { needs_attention: true, limit: 50 }, { signal }),
  )
  const ready = useOwletlyQuery(salesKeys.orders({ status: 'ready_for_dispatch', limit: 200 }), (c, { signal }) =>
    sales.listOrders(c, { status: 'ready_for_dispatch', limit: 200 }, { signal }),
  )
  const by = (states: string[]) => queue.data?.data.filter((v) => states.includes(v.state)).length ?? 0
  const items: { icon: LucideIcon; label: string; n: number | undefined; to: string; note: string; loading: boolean }[] = [
    {
      icon: ShieldAlert,
      label: 'Needs your review',
      n: by(['manual_review']),
      to: '/shield/verification?tab=review',
      note: 'Approve, cancel or ask for an advance',
      loading: queue.isPending,
    },
    {
      icon: Hourglass,
      label: 'Awaiting advance payment',
      n: by(['awaiting_payment', 'advance_pending']),
      to: '/shield/verification?tab=advance',
      note: 'Links sent by bKash or Nagad',
      loading: queue.isPending,
    },
    {
      icon: PhoneMissed,
      label: 'Confirmation calls in progress',
      n: by(['retry_wait', 'exhausted', 'voice_pending', 'calling']),
      to: '/shield/verification',
      note: 'Scheduled, ringing or calling again',
      loading: queue.isPending,
    },
    { icon: PackageCheck, label: 'Ready to ship', n: ready.data?.data.length, to: '/shield/dispatch', note: 'Book a courier', loading: ready.isPending },
    {
      icon: TriangleAlert,
      label: 'Parcels needing attention',
      n: attention.data?.data.length,
      to: '/shield/dispatch?tab=parcels&attention=1',
      note: 'Tracking failed or courier cancelled',
      loading: attention.isPending,
    },
  ]
  return (
    <Card>
      <CardHeader title="Waiting on you" description="Right now, not limited to the period." />
      <CardBody className="px-2 pb-2">
        {queue.error ? <ProblemNotice error={queue.error} compact className="mx-3 mb-2" /> : null}
        <ul className="flex flex-col">
          {items.map((it) => (
            <QueueLink key={it.label} {...it} />
          ))}
        </ul>
        <div className="mx-3 mt-2 border-t border-line pt-3">
          <Link
            to="/shield/simulate"
            className="inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-muted underline decoration-line-strong underline-offset-4 outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
          >
            <FlaskConical className="size-4" aria-hidden="true" strokeWidth={1.75} />
            Try a what-if score
          </Link>
        </div>
      </CardBody>
    </Card>
  )
}

function QueueLink({
  icon: Icon,
  label,
  n,
  to,
  note,
  loading,
}: {
  icon: LucideIcon
  label: string
  n: number | undefined
  to: string
  note: ReactNode
  loading: boolean
}) {
  const has = (n ?? 0) > 0
  return (
    <li>
      <Link
        to={to}
        className="group flex items-center gap-3 rounded-md px-3 py-2.5 outline-none transition-colors hover:bg-surface-2/70 focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
      >
        <Icon className={cn('size-4 shrink-0', has ? 'text-fg' : 'text-fg-faint')} aria-hidden="true" strokeWidth={1.75} />
        <span className="min-w-0 flex-1">
          <span className={cn('block text-sm', has ? 'font-medium text-fg' : 'text-fg-muted')}>{label}</span>
          <span className="block truncate text-xs text-fg-subtle">{note}</span>
        </span>
        {loading ? (
          <Skeleton className="h-5 w-6" />
        ) : (
          <span
            className={cn('min-w-6 rounded-sm px-1.5 py-0.5 text-center text-sm tabular-nums', has ? 'bg-product-soft font-semibold text-fg' : 'text-fg-faint')}
          >
            {n ?? 0}
          </span>
        )}
      </Link>
    </li>
  )
}
