import { Link } from 'react-router'
import type { GroupFunnel, TryAnalytics } from '@owletly/sdk/modules/try'
import { EmptyState, Skeleton, StatTile, cn } from '@owletly/ui'
import { TryPage } from '../components/TryPage'
import { Section } from '../../pulse/components/AreaFrame'
import { RangePicker } from '../../pulse/components/RangePicker'
import { DailyChart, InlineBar } from '../../pulse/components/charts'
import { bpPct, count } from '../../pulse/lib/labels'
import { ProblemNotice } from '../../pulse/lib/problem'
import { rangeLabel, shortDay, useRange } from '../../pulse/lib/range'
import { validZone, zonePlace } from '../../../lib/zone'
import { DEVICE, OS, duration } from '../lib/labels'
import { useAnalytics, useCatalog } from '../lib/queries'
import { ProductThumb } from '../components/bits'

export function Component() {
  const range = useRange()
  const q = useAnalytics(range.range)
  return (
    <TryPage
      title="Try-on analytics"
      description="Whether seeing the product in 3D or AR helps it sell: visits, AR launches, order-button taps and orders."
      filters={<RangePicker state={range} />}
    >
      {q.isPending ? (
        <AnalyticsSkeleton />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="Try-on analytics did not load" onRetry={() => q.refetch()} />
      ) : q.data.totals.views === 0 ? (
        <div className="rounded-lg border border-line bg-surface">
          <EmptyState title="No try-on visits in these days" description="Visits appear when customers open a try-on link. Issue a link from a product with try-on files, or pick a longer range." />
        </div>
      ) : (
        <AnalyticsBody data={q.data} dim={q.isPlaceholderData} label={rangeLabel(range.range)} />
      )}
    </TryPage>
  )
}

function AnalyticsBody({ data, dim, label }: { data: TryAnalytics; dim: boolean; label: string }) {
  const t = data.totals
  const days = data.daily.map((d) => d.day)
  const labels = days.map(shortDay)
  const { catalog } = useCatalog()
  return (
    <div className={cn('flex flex-col gap-6 transition-opacity', dim && 'opacity-55')}>
      <div className="grid grid-cols-1 gap-3 min-[420px]:grid-cols-2 lg:grid-cols-5">
        <StatTile label="Visits" value={count(t.views)} hint={`${count(t.links)} links`} trend={data.daily.map((d) => d.views)} trendLabels={labels} formatTrend={count} />
        <StatTile label="Opened AR" value={bpPct(t.ar_rate_bp, 0)} hint={`${count(t.ar_launches)} launches`} trend={data.daily.map((d) => d.ar_sessions)} trendLabels={labels} formatTrend={(v) => `${v} visits`} />
        <StatTile label="Tapped order" value={bpPct(t.cta_rate_bp, 0)} hint={`${count(t.cta_clicks)} taps`} trend={data.daily.map((d) => d.cta_sessions)} trendLabels={labels} formatTrend={(v) => `${v} visits`} />
        <StatTile label="Orders" value={count(t.conversions)} hint={`${bpPct(t.conversion_rate_bp, 1)} of visits`} trend={data.daily.map((d) => d.conversions)} trendLabels={labels} formatTrend={count} />
        <StatTile label="Time on page" value={duration(t.avg_duration_ms)} hint="average visit" />
      </div>

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        <Section id="daily-h" title="Visits by day" description={`${label}, ${zonePlace(validZone(data.timezone))} days. The line is visits that opened AR.`}>
          <DailyChart
            days={days}
            caption="Try-on visits and AR visits per day"
            summary={`${t.views} try-on visits over ${days.length} days, ${t.ar_sessions} of them opened AR and ${t.conversions} ended in an order.`}
            format={count}
            formatAxis={count}
            series={[
              { key: 'views', label: 'Visits', kind: 'column', color: 'var(--area-mark)', values: data.daily.map((d) => d.views), legendValue: count(t.views) },
              { key: 'ar', label: 'Opened AR', kind: 'line', color: 'var(--area-mark-2)', values: data.daily.map((d) => d.ar_sessions), legendValue: count(t.ar_sessions) },
            ]}
            tableExtra={[
              { label: 'Tapped order', values: data.daily.map((d) => d.cta_sessions) },
              { label: 'Orders', values: data.daily.map((d) => d.conversions) },
            ]}
          />
        </Section>
        <Section id="of100-h" title="What visitors did" description="Share of all visits. Customers can tap the order button without opening AR, so this is not a strict funnel.">
          <ol className="flex flex-col gap-3">
            {[
              { label: 'Opened the page', n: t.views, bp: 10000 },
              { label: 'Opened AR', n: t.ar_sessions, bp: t.ar_rate_bp },
              { label: 'Tapped the order button', n: t.cta_sessions, bp: t.cta_rate_bp },
              { label: 'Ordered', n: t.conversions, bp: t.conversion_rate_bp },
            ].map((s) => (
              <li key={s.label} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1">
                <span className="text-sm text-fg">{s.label}</span>
                <span className="text-right text-sm tabular-nums text-fg-muted">
                  <span className="font-semibold text-fg">{count(s.n)}</span> ({bpPct(s.bp, 0)})
                </span>
                <InlineBar value={s.bp} max={10000} className="col-span-2 h-2.5" />
              </li>
            ))}
          </ol>
          {t.cta_sessions > 0 ? (
            <p className="mt-4 text-sm text-fg-muted">
              {bpPct(t.cta_conversion_rate_bp, 0)} of visitors who tapped the order button finished the order; the rest stopped at checkout.
            </p>
          ) : null}
        </Section>
      </div>

      <Section id="products-h" title="By product" description="Most visited first. Compare AR and order-button rates to see where 3D helps.">
        <div className="owletly-scroll relative -mx-4 overflow-x-auto border-t border-line sm:-mx-5">
          <table className="w-full min-w-[760px] border-collapse text-sm">
            <caption className="sr-only">Try-on funnel per product, {label}</caption>
            <thead>
              <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                <th scope="col" className="py-2 pl-4 pr-3 text-left font-medium sm:pl-5">
                  Product
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Visits
                </th>
                <th scope="col" className="min-w-[140px] px-3 py-2 text-left font-medium">
                  Opened AR
                </th>
                <th scope="col" className="min-w-[140px] px-3 py-2 text-left font-medium">
                  Tapped order
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Orders
                </th>
                <th scope="col" className="py-2 pl-3 pr-4 text-right font-medium sm:pr-5">
                  Time on page
                </th>
              </tr>
            </thead>
            <tbody>
              {data.products.map((p) => {
                const prod = catalog.byId.get(p.product_id)
                return (
                  <tr key={p.product_id} className="border-b border-line last:border-0">
                    <th scope="row" className="py-2.5 pl-4 pr-3 text-left font-normal sm:pl-5">
                      <Link to={`/try/products/${encodeURIComponent(p.product_id)}`} className="flex items-center gap-3 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]">
                        <ProductThumb product={prod ?? { name: p.name ?? '?', images: [] }} size={32} />
                        <span className="min-w-0">
                          <span className="block truncate font-medium text-fg underline-offset-4 hover:underline">{p.name ?? prod?.name ?? 'Product'}</span>
                          <span className="block truncate text-xs text-fg-subtle">
                            {p.sku ?? prod?.sku}
                            {p.links ? `, ${p.links} ${p.links === 1 ? 'link' : 'links'}` : ''}
                          </span>
                        </span>
                      </Link>
                    </th>
                    <td className="px-3 py-2.5 text-right font-medium tabular-nums">{count(p.views)}</td>
                    <td className="px-3 py-2.5">
                      <RateCell bp={p.ar_rate_bp} note={`${p.ar_launches} launches`} />
                    </td>
                    <td className="px-3 py-2.5">
                      <RateCell bp={p.cta_rate_bp} note={`${p.cta_clicks} taps`} />
                    </td>
                    <td className="px-3 py-2.5 text-right tabular-nums">
                      <span className="font-medium text-fg">{count(p.conversions)}</span>
                      <span className="block text-xs text-fg-subtle">{bpPct(p.conversion_rate_bp, 1)} of visits</span>
                    </td>
                    <td className="py-2.5 pl-3 pr-4 text-right tabular-nums text-fg-muted sm:pr-5">{duration(p.avg_duration_ms)}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </Section>

      <div className="grid gap-6 md:grid-cols-2">
        <GroupSection id="dev-h" title="By device" rows={data.devices} name={(k) => DEVICE[k as keyof typeof DEVICE] ?? k} total={t.views} />
        <GroupSection id="os-h" title="By system" rows={data.os} name={(k) => OS[k as keyof typeof OS] ?? k} total={t.views} note="AR on iPhone needs a .usdz file; on Android, a .glb." />
      </div>
    </div>
  )
}

function RateCell({ bp, note }: { bp: number; note: string }) {
  return (
    <span className="grid grid-cols-[minmax(0,1fr)_3rem] items-center gap-x-2">
      <InlineBar value={bp} max={10000} />
      <span className="text-right text-xs font-medium tabular-nums text-fg">{bpPct(bp, 0)}</span>
      <span className="col-span-2 text-xs text-fg-subtle">{note}</span>
    </span>
  )
}

function GroupSection({ id, title, rows, name, total, note }: { id: string; title: string; rows: GroupFunnel[]; name: (k: string) => string; total: number; note?: string }) {
  const sorted = [...rows].sort((a, b) => b.views - a.views)
  return (
    <Section id={id} title={title} description={note}>
      {sorted.length === 0 ? (
        <p className="text-sm text-fg-muted">No visits.</p>
      ) : (
        <ul className="flex flex-col gap-2.5">
          {sorted.map((r) => (
            <li key={r.key} className="grid grid-cols-[7.5rem_minmax(0,1fr)_auto] items-center gap-3 text-sm">
              <span className="truncate text-fg">{name(r.key)}</span>
              <InlineBar value={r.views} max={Math.max(1, total)} label={`${r.views} visits`} />
              <span className="text-right text-xs tabular-nums text-fg-muted">
                <span className="font-medium text-fg">{count(r.views)}</span> visits, {bpPct(r.ar_rate_bp, 0)} AR, {count(r.conversions)} {r.conversions === 1 ? 'order' : 'orders'}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

function AnalyticsSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading try-on analytics">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
        {Array.from({ length: 5 }, (_, i) => (
          <StatTile key={i} label=" " value="" loading />
        ))}
      </div>
      <Skeleton className="h-64" />
      <Skeleton className="h-48" />
    </div>
  )
}
