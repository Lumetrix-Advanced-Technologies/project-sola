import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowRight, RefreshCw, TriangleAlert } from 'lucide-react'
import { describeError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { pulse, pulseKeys, type Alert, type Overview as OverviewData, type SyncResult } from '@owletly/sdk/modules/pulse'
import { Badge, Button, DateTime, EmptyState, Money, Skeleton, StatTile, Tooltip, cn, formatPercent, formatRelative, useToast } from '@owletly/ui'
import { PulsePage } from '../components/PulsePage'
import { Section } from '../components/AreaFrame'
import { ProfitBridge } from '../components/ProfitBridge'
import { DailyChart, InlineBar } from '../components/charts'
import { ALERT_KIND, bpPct, buildBridge, change, channelLabel, count, money, moneyCompact, ratio } from '../lib/labels'
import { PERM, NO_PERMISSION, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useAdAccounts, useAlerts, useCampaigns, useChannels, useOverview } from '../lib/queries'
import { rangeSearch, shortDay, useRange } from '../lib/range'
import { BranchSelect } from '../../stock/components/BranchSelect'

export function Component() {
  const range = useRange()
  const [params, setParams] = useSearchParams()
  const branchId = params.get('branch') ?? ''
  const ov = useOverview(range.range, branchId)
  const perms = usePermissions()
  const canSync = perms.can(PERM.pulseManage)
  const setBranch = (id: string) =>
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (id) p.set('branch', id)
        else p.delete('branch')
        return p
      },
      { replace: true },
    )

  return (
    <PulsePage
      title="Profit"
      description={
        branchId
          ? 'One branch’s orders: what they sold for and cost, with the ad cost allocated to them. Chats and carts are not an outlet’s and are left out.'
          : 'Ad spend matched to delivered, paid orders: the money you actually keep.'
      }
      range={range}
      actions={<SyncAds canSync={canSync} loading={perms.loading} />}
      filters={<BranchSelect size="sm" value={branchId} onChange={setBranch} className="w-48" />}
    >
      {ov.isPending ? (
        <OverviewSkeleton />
      ) : ov.isError ? (
        <ProblemNotice error={ov.error} title="Profit figures did not load" onRetry={() => ov.refetch()} />
      ) : (
        <OverviewBody data={ov.data} dim={ov.isPlaceholderData} />
      )}
    </PulsePage>
  )
}

function OverviewBody({ data, dim }: { data: OverviewData; dim: boolean }) {
  const t = data.totals
  const prev = data.previous_totals
  const cur = data.currency
  const days = data.range.days
  const period = `vs previous ${days} ${days === 1 ? 'day' : 'days'}`
  const p = t.profit
  const pp = prev.profit
  const labels = useMemo(() => data.series.map((d) => shortDay(d.date)), [data.series])
  const pick = (f: (d: OverviewData['series'][number]) => number) => data.series.map(f)

  const nothing = t.orders === 0 && t.ad_spend_minor === 0 && t.conversations === 0 && (p?.net_revenue_minor ?? 0) === 0

  return (
    <>
      <Freshness data={data} />
      <AlertsStrip />
      {nothing ? (
        <EmptyState
          title="No orders or ad spend in these days"
          description="pulse fills in as orders are placed and ad spend syncs from Meta. Pick a longer range, or connect an ad account in the pulse settings."
        />
      ) : null}

      {p ? (
        <>
          <div className="grid gap-6 xl:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
            <Section
              id="bridge-h"
              title="Where the money went"
              description="Revenue counts only when the parcel is delivered. Every cost below is subtracted, including the ad spend that brought no order."
            >
              <HeroProfit data={data} />
              <div className="mt-5">
                <ProfitBridge steps={buildBridge(t, p)} currency={cur} dim={dim} />
              </div>
            </Section>
            <div className="flex min-w-0 flex-col gap-6">
              <OrderFacts data={data} />
              <DailySection data={data} dim={dim} />
            </div>
          </div>
          <div className={cn('grid grid-cols-1 gap-3 transition-opacity min-[420px]:grid-cols-2 lg:grid-cols-3', dim && 'opacity-55')} role="group" aria-label="Money in and out, against the previous period">
            <StatTile
              label="Placed order value"
              hint="GMV"
              value={moneyCompact(t.gmv_minor, cur)}
              delta={deltaOf(t.gmv_minor, prev.gmv_minor, period)}
              trend={pick((d) => d.gmv_minor)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
            <StatTile
              label="Delivered revenue"
              hint="ex VAT"
              value={moneyCompact(p.net_revenue_minor, cur)}
              delta={deltaOf(p.net_revenue_minor, pp?.net_revenue_minor, period)}
              trend={pick((d) => d.profit?.net_revenue_minor ?? 0)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
            <StatTile
              label="Cost of goods"
              value={moneyCompact(p.cogs_minor, cur)}
              delta={deltaOf(p.cogs_minor, pp?.cogs_minor, period, 'down')}
              trend={pick((d) => d.profit?.cogs_minor ?? 0)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
            <StatTile
              label="Ad spend"
              hint="Meta"
              value={moneyCompact(t.ad_spend_minor, cur)}
              delta={deltaOf(t.ad_spend_minor, prev.ad_spend_minor, period, 'down')}
              trend={pick((d) => d.ad_spend_minor)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
            <StatTile
              label="Courier fees"
              value={moneyCompact(p.shipping_minor, cur)}
              delta={deltaOf(p.shipping_minor, pp?.shipping_minor, period, 'down')}
              trend={pick((d) => d.profit?.shipping_minor ?? 0)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
            <StatTile
              label="Return courier (RTO)"
              value={moneyCompact(p.rto_cost_minor, cur)}
              delta={deltaOf(p.rto_cost_minor, pp?.rto_cost_minor, period, 'down')}
              trend={pick((d) => d.profit?.rto_cost_minor ?? 0)}
              trendLabels={labels}
              formatTrend={(v) => moneyCompact(v, cur)}
            />
          </div>
        </>
      ) : (
        <>
          <ProfitOff data={data} period={period} />
          <DailySection data={data} dim={dim} />
        </>
      )}


      <div className="grid gap-6 lg:grid-cols-2">
        <CampaignsGlance />
        <ChannelsGlance />
      </div>
    </>
  )
}

function deltaOf(cur: number, prev: number | undefined, period: string, goodWhen: 'up' | 'down' = 'up') {
  if (prev === undefined) return undefined
  const v = change(cur, prev)
  return v === undefined ? undefined : { value: v, period, goodWhen }
}

/** The one number the page leads with, then two plain sentences about it. */
function HeroProfit({ data }: { data: OverviewData }) {
  const p = data.totals.profit!
  const pp = data.previous_totals.profit
  const cur = data.currency
  const d = pp ? change(p.net_profit_minor, pp.net_profit_minor) : undefined
  const refused = data.totals.refused
  const sentences: string[] = []
  if (d !== undefined && Math.abs(d) >= 0.005) {
    sentences.push(`${d > 0 ? 'Up' : 'Down'} ${formatPercent(Math.abs(d))} on the previous ${data.range.days} days (${money(pp!.net_profit_minor, cur)}).`)
  }
  if (refused > 0) {
    sentences.push(`${refused} ${refused === 1 ? 'parcel was' : 'parcels were'} refused or returned; bringing them back cost ${money(p.rto_cost_minor, cur)}.`)
  } else if (data.totals.delivered > 0) {
    sentences.push('No parcel was refused or returned in these days.')
  }
  return (
    <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-0">
        <p className="text-sm text-fg-muted">Net realised profit</p>
        <p className={cn('mt-1 text-[44px] font-semibold leading-[1.05] tracking-[-0.025em] sm:text-5xl', p.net_profit_minor < 0 ? 'text-down' : 'text-fg')}>
          <Money minor={p.net_profit_minor} currency={cur} fraction="auto" tabular={false} />
        </p>
        {sentences.length ? <p className="mt-2 max-w-[56ch] text-sm text-fg-muted">{sentences.join(' ')}</p> : null}
      </div>
      <dl className="flex gap-6 text-sm">
        <div>
          <dt className="text-fg-subtle">Margin</dt>
          <dd className="mt-0.5 text-lg font-semibold text-fg">{bpPct(p.margin_bp)}</dd>
        </div>
        <div>
          <Tooltip content="Delivered revenue (ex VAT) for every ৳1 of ad spend.">
            <dt tabIndex={0} className="cursor-help rounded-sm text-fg-subtle underline decoration-line-strong decoration-dotted underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]">
              Return on ads
            </dt>
          </Tooltip>
          <dd className="mt-0.5 text-lg font-semibold text-fg">{data.totals.ad_spend_minor > 0 ? ratio(p.roas) : '—'}</dd>
        </div>
      </dl>
    </div>
  )
}

/** Counts that explain the money: how many orders, how many came home. */
function OrderFacts({ data }: { data: OverviewData }) {
  const t = data.totals
  const items = [
    { label: 'Orders placed', value: count(t.orders) },
    { label: 'Delivered', value: count(t.delivered) },
    { label: 'Refused or returned', value: `${count(t.refused)} (${bpPct(t.rto_rate_bp, 0)})` },
    { label: 'Ad spend per order', value: t.orders ? money(t.cpa_minor, data.currency) : '—' },
  ]
  return (
    <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-4">
      {items.map((it) => (
        <div key={it.label} className="bg-surface px-3 py-2.5">
          <dt className="text-xs text-fg-subtle">{it.label}</dt>
          <dd className="mt-0.5 text-md font-semibold tabular-nums text-fg">{it.value}</dd>
        </div>
      ))}
    </dl>
  )
}

/** With the profit dashboard flag off the server omits every profit field: show what is still true. */
function ProfitOff({ data, period }: { data: OverviewData; period: string }) {
  const t = data.totals
  const prev = data.previous_totals
  return (
    <div className="flex flex-col gap-3">
      <p className="rounded-lg border border-line bg-surface-2/60 px-4 py-3 text-sm text-fg-muted">
        The profit dashboard is turned off for this workspace, so costs and net profit are hidden. Orders and ad spend still show below.
      </p>
      <div className="grid grid-cols-1 gap-3 min-[420px]:grid-cols-2 lg:grid-cols-4">
        <StatTile label="Placed order value" value={moneyCompact(t.gmv_minor, data.currency)} delta={deltaOf(t.gmv_minor, prev.gmv_minor, period)} />
        <StatTile label="Ad spend" value={moneyCompact(t.ad_spend_minor, data.currency)} delta={deltaOf(t.ad_spend_minor, prev.ad_spend_minor, period, 'down')} />
        <StatTile label="Orders placed" value={count(t.orders)} delta={deltaOf(t.orders, prev.orders, period)} />
        <StatTile label="Delivery rate" value={bpPct(t.delivery_rate_bp)} hint="of finished parcels" />
      </div>
    </div>
  )
}

type DailyView = 'profit' | 'orders'

function DailySection({ data, dim }: { data: OverviewData; dim: boolean }) {
  const profitOn = Boolean(data.totals.profit)
  const [view, setView] = useState<DailyView>(profitOn ? 'profit' : 'orders')
  const v = profitOn ? view : 'orders'
  const cur = data.currency
  const days = data.series.map((d) => d.date)
  const sum = (f: (d: OverviewData['series'][number]) => number) => data.series.reduce((n, d) => n + f(d), 0)
  return (
    <Section
      id="daily-h"
      title={v === 'profit' ? 'Profit by day' : 'Orders by day'}
      description={
        v === 'profit'
          ? 'Each day counts revenue on the delivery day, courier fees on the dispatch day and ad spend on the day Meta billed it.'
          : 'Orders placed on each day, and parcels delivered that day.'
      }
      actions={
        profitOn ? (
          <div role="group" aria-label="Chart" className="inline-flex rounded-md border border-line p-0.5">
            {(['profit', 'orders'] as const).map((k) => (
              <button
                key={k}
                type="button"
                aria-pressed={v === k}
                onClick={() => setView(k)}
                className={cn(
                  'h-7 rounded-[5px] px-2.5 text-xs outline-none focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]',
                  v === k ? 'bg-surface-2 font-medium text-fg' : 'text-fg-muted hover:text-fg',
                )}
              >
                {k === 'profit' ? 'Profit and ad spend' : 'Orders'}
              </button>
            ))}
          </div>
        ) : null
      }
    >
      {v === 'profit' ? (
        <DailyChart
          days={days}
          dim={dim}
          caption="Net realised profit and ad spend per day"
          summary={`Net realised profit per day over ${days.length} days, ${money(data.totals.profit?.net_profit_minor ?? 0, cur)} in total, against ${money(data.totals.ad_spend_minor, cur)} of ad spend.`}
          format={(x) => money(x, cur)}
          formatAxis={(x) => moneyCompact(x, cur)}
          series={[
            { key: 'profit', label: 'Net realised profit', kind: 'column', color: 'var(--area-mark)', values: data.series.map((d) => d.profit?.net_profit_minor ?? 0), legendValue: moneyCompact(data.totals.profit?.net_profit_minor ?? 0, cur) },
            { key: 'ads', label: 'Ad spend', kind: 'line', color: 'var(--area-mark-2)', values: data.series.map((d) => d.ad_spend_minor), legendValue: moneyCompact(data.totals.ad_spend_minor, cur) },
          ]}
          tableExtra={[
            { label: 'Delivered revenue', values: data.series.map((d) => money(d.profit?.net_revenue_minor ?? 0, cur)) },
            { label: 'Orders', values: data.series.map((d) => d.orders) },
          ]}
        />
      ) : (
        <DailyChart
          days={days}
          dim={dim}
          caption="Orders placed and parcels delivered per day"
          summary={`${data.totals.orders} orders placed and ${data.totals.delivered} delivered over ${days.length} days.`}
          format={(x) => count(x)}
          formatAxis={(x) => count(x)}
          series={[
            { key: 'orders', label: 'Orders placed', kind: 'column', color: 'var(--area-mark)', values: data.series.map((d) => d.orders), legendValue: count(sum((d) => d.orders)) },
            { key: 'delivered', label: 'Delivered', kind: 'line', color: 'var(--area-mark-2)', values: data.series.map((d) => d.delivered), legendValue: count(sum((d) => d.delivered)) },
          ]}
          tableExtra={[
            { label: 'Conversations', values: data.series.map((d) => d.conversations) },
            { label: 'Refused', values: data.series.map((d) => d.refused) },
          ]}
        />
      )}
    </Section>
  )
}

/** Sync state of the ad accounts: the honest small print under every profit number. */
function Freshness({ data }: { data: OverviewData }) {
  const f = data.freshness
  if (!f.ad_accounts) {
    return (
      <p className="text-sm text-fg-muted">
        No Meta ad account is connected, so ad spend is zero and every order counts as organic. An owner, admin or marketer can connect one in the pulse settings.
      </p>
    )
  }
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-fg-muted">
      {f.ad_account_errors ? (
        <Badge tone="degraded" icon={<TriangleAlert />}>
          {f.ad_account_errors} of {f.ad_accounts} ad {f.ad_accounts === 1 ? 'account' : 'accounts'} failing to sync
        </Badge>
      ) : null}
      <span>
        Ad spend synced {f.ads_synced_at ? formatRelative(f.ads_synced_at) : 'never'}
        {f.ads_synced_through ? `, complete through ${shortDay(f.ads_synced_through)}` : ''} from {f.ad_accounts} Meta {f.ad_accounts === 1 ? 'account' : 'accounts'}.
      </span>
      {f.kpis_computed_at ? (
        <span className="text-fg-subtle">
          Figures recomputed <DateTime value={f.kpis_computed_at} format="relative" />.
        </span>
      ) : null}
    </div>
  )
}

function AlertsStrip() {
  const alerts = useAlerts()
  const list = (alerts.data?.data ?? []).slice(0, 3)
  if (!list.length) return null
  return (
    <ul className="flex flex-col divide-y divide-line overflow-hidden rounded-lg border border-degraded/30 bg-degraded/6" aria-label="pulse alerts">
      {list.map((a) => (
        <AlertRow key={a.id} alert={a} />
      ))}
    </ul>
  )
}

function AlertRow({ alert }: { alert: Alert }) {
  const k = ALERT_KIND[alert.kind] ?? { title: alert.kind, action: '' }
  const d = alert.detail as Record<string, unknown>
  const num = (key: string) => (typeof d[key] === 'number' ? (d[key] as number) : null)
  const facts: string[] = []
  if (num('net_profit_minor') !== null) facts.push(`net ${money(num('net_profit_minor')!)}`)
  if (num('ad_spend_minor') !== null) facts.push(`ad spend ${money(num('ad_spend_minor')!)}`)
  if (num('roas') !== null) facts.push(`ROAS ${ratio(num('roas'))}`)
  return (
    <li className="flex flex-wrap items-start gap-x-3 gap-y-1 px-4 py-2.5 text-sm">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="text-fg">
          <span className="font-medium">{k.title}</span>
          <span className="text-fg-muted">
            {' '}
            on {shortDay(alert.date)}
            {alert.campaign_name ? `, ${alert.campaign_name}` : ''}
            {facts.length ? ` (${facts.join(', ')})` : ''}.
          </span>
        </p>
        {k.action ? <p className="text-fg-muted">{k.action}</p> : null}
      </div>
      {alert.campaign_id ? (
        <Link to="/pulse/campaigns" className="shrink-0 text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">
          Open campaigns
        </Link>
      ) : null}
    </li>
  )
}

/** "Sync ads now" for every active account (pulse.settings.manage); readers see when it last ran instead. */
function SyncAds({ canSync, loading }: { canSync: boolean; loading: boolean }) {
  const accounts = useAdAccounts()
  const qc = useQueryClient()
  const { toast } = useToast()
  const active = (accounts.data?.data ?? []).filter((a) => a.status !== 'paused')
  const sync = useOwletlyMutation(
    async (c) => {
      const out: SyncResult[] = []
      for (const a of active) out.push(await pulse.syncAdAccount(c, a.id))
      return out
    },
    {
      onSuccess: (res) => {
        const failed = res.filter((r) => r.status === 'failed')
        const spend = res.reduce((n, r) => n + r.spend_base_minor, 0)
        toast(
          failed.length
            ? { tone: 'down', title: 'Some ad accounts did not sync', description: failed.map((f) => `${f.external_id}: ${f.error ?? 'failed'}`).join('; ') }
            : { tone: 'ok', title: 'Ad spend synced', description: `${res.length} ${res.length === 1 ? 'account' : 'accounts'}, ${money(spend)} of spend from ${shortDay(res[0]?.from ?? '')} to ${shortDay(res[0]?.to ?? '')}.` },
        )
        void qc.invalidateQueries({ queryKey: pulseKeys.all })
      },
      onError: (e) => toast({ tone: 'down', title: 'Ad spend did not sync', description: describeError(e) }),
    },
  )
  if (!active.length && !accounts.isPending) return null
  const button = (
    <Button variant="secondary" icon={<RefreshCw />} loading={sync.isPending} disabled={!canSync || loading || accounts.isPending} onClick={() => sync.mutate()}>
      Sync ad spend
    </Button>
  )
  return canSync || loading ? button : <Tooltip content={NO_PERMISSION}>{<span tabIndex={0}>{button}</span>}</Tooltip>
}

/** Top campaigns by spend: what the ads claim against what was delivered. */
function CampaignsGlance() {
  const range = useRange()
  const [params] = useSearchParams()
  const q = useCampaigns(range.range)
  const rows = (q.data?.data ?? []).slice(0, 4)
  const max = Math.max(1, ...rows.map((r) => Math.max(r.roas, r.true_roas)))
  return (
    <Section
      id="camp-glance-h"
      title="Campaigns: claimed against delivered"
      description="ROAS counts every live order; true ROAS only the delivered ones."
      actions={
        <Link to={`/pulse/campaigns${rangeSearch(params)}`} className="inline-flex items-center gap-1 text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">
          All campaigns <ArrowRight className="size-3.5" aria-hidden="true" />
        </Link>
      }
    >
      {q.isPending ? (
        <div className="flex flex-col gap-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-10" />
          ))}
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} compact onRetry={() => q.refetch()} />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">No campaign spent money in these days.</p>
      ) : (
        <ul className={cn('flex flex-col divide-y divide-line', q.isPlaceholderData && 'opacity-55')}>
          {rows.map((r) => (
            <li key={r.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 py-2.5 first:pt-0 last:pb-0">
              <span className="min-w-0 truncate text-sm font-medium text-fg" title={r.name}>
                {r.name}
              </span>
              <span className="text-right text-sm tabular-nums text-fg-muted">
                <Money minor={r.spend_minor} currency={q.data!.currency} fraction="auto" /> spent
              </span>
              <span className="col-span-2 grid grid-cols-[4.5rem_minmax(0,1fr)_3rem] items-center gap-x-2 gap-y-1 text-xs text-fg-subtle">
                <span>ROAS</span>
                <InlineBar value={r.roas} max={max} color="var(--color-fg-faint)" />
                <span className="text-right tabular-nums text-fg-muted">{ratio(r.roas)}</span>
                <span>True ROAS</span>
                <InlineBar value={r.true_roas} max={max} />
                <span className="text-right font-medium tabular-nums text-fg">{ratio(r.true_roas)}</span>
              </span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

function ChannelsGlance() {
  const range = useRange()
  const [params] = useSearchParams()
  const q = useChannels(range.range)
  const rows = q.data?.data ?? []
  const max = Math.max(1, ...rows.map((r) => r.orders))
  return (
    <Section
      id="chan-glance-h"
      title="Orders by channel"
      description="Where orders were placed, and how many of them were delivered."
      actions={
        <Link to={`/pulse/channels${rangeSearch(params)}`} className="inline-flex items-center gap-1 text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">
          Channel breakdown <ArrowRight className="size-3.5" aria-hidden="true" />
        </Link>
      }
    >
      {q.isPending ? (
        <div className="flex flex-col gap-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-6" />
          ))}
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} compact onRetry={() => q.refetch()} />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-muted">No orders in these days.</p>
      ) : (
        <ul className={cn('flex flex-col gap-2.5', q.isPlaceholderData && 'opacity-55')}>
          {rows.map((r) => (
            <li key={r.channel} className="grid grid-cols-[6.5rem_minmax(0,1fr)_auto] items-center gap-3 text-sm sm:grid-cols-[8rem_minmax(0,1fr)_9rem]">
              <span className="truncate text-fg">{channelLabel(r.channel)}</span>
              <InlineBar value={r.orders} max={max} label={`${r.orders} ${r.orders === 1 ? 'order' : 'orders'}`} />
              <span className="text-right tabular-nums text-fg-muted">
                <span className="font-medium text-fg">{r.orders}</span> {r.orders === 1 ? 'order' : 'orders'},{' '}
                {r.delivered + r.refused > 0 ? `${bpPct(r.delivery_rate_bp, 0)} delivered` : 'none finished yet'}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

function OverviewSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading profit figures">
      <Skeleton className="h-5 w-2/3" />
      <div className="grid gap-6 xl:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
        <div className="flex flex-col gap-3 rounded-lg border border-line bg-surface p-5">
          <Skeleton className="h-4 w-40" />
          <Skeleton className="h-12 w-64" />
          {Array.from({ length: 7 }, (_, i) => (
            <Skeleton key={i} className="h-6" />
          ))}
        </div>
        <div className="grid grid-cols-2 gap-3">
          {Array.from({ length: 6 }, (_, i) => (
            <StatTile key={i} label=" " value="" loading />
          ))}
        </div>
      </div>
      <Skeleton className="h-64" />
    </div>
  )
}
