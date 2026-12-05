import { useMemo } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ArrowRight } from 'lucide-react'
import type { ChannelRow, Channels as ChannelsData } from '@owletly/sdk/modules/pulse'
import { EmptyState, Money, Skeleton, cn } from '@owletly/ui'
import { PulsePage } from '../components/PulsePage'
import { Section } from '../components/AreaFrame'
import { InlineBar } from '../components/charts'
import { bpPct, channelLabel, count, money } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { useChannels } from '../lib/queries'
import { rangeLabel, rangeSearch, useRange } from '../lib/range'

/**
 * Channel breakdown: where orders were placed, what came home, and what each channel left as profit. Orders are
 * counted by the day they were placed (cohort), so outcomes keep filling in as parcels arrive.
 */
export function Component() {
  const range = useRange()
  const q = useChannels(range.range)
  return (
    <PulsePage title="Channels" description="Where orders were placed, how many were delivered, and what each channel left you." range={range}>
      {q.isPending ? (
        <ChannelsSkeleton />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="The channel breakdown did not load" onRetry={() => q.refetch()} />
      ) : (
        <ChannelsBody data={q.data} dim={q.isPlaceholderData} />
      )}
    </PulsePage>
  )
}

/** Outcome segments, in reading order. Colours are marks only; every segment is named in the legend and the row, and the four differ in lightness as well as hue. */
const OUTCOMES = [
  { key: 'delivered', label: 'Delivered', color: 'var(--area-mark)' },
  { key: 'in_flight', label: 'On the way or waiting', color: 'color-mix(in oklab, var(--area-mark) 32%, var(--color-surface))' },
  // ink, not red: red sits next to pulse magenta and the two would read as one colour
  { key: 'refused', label: 'Refused or returned', color: 'var(--color-fg-muted)' },
  { key: 'cancelled', label: 'Cancelled', color: 'var(--color-fg-faint)' },
] as const

type OutcomeKey = (typeof OUTCOMES)[number]['key']

function ChannelsBody({ data, dim }: { data: ChannelsData; dim: boolean }) {
  const [params] = useSearchParams()
  const rows = data.data
  const cur = data.currency
  const profitOn = data.profit_enabled
  const total = useMemo(
    () =>
      rows.reduce(
        (t, r) => ({
          orders: t.orders + r.orders,
          delivered: t.delivered + r.delivered,
          refused: t.refused + r.refused,
          cancelled: t.cancelled + r.cancelled,
          in_flight: t.in_flight + r.in_flight,
          gmv: t.gmv + r.gmv_minor,
          revenue: t.revenue + r.revenue_delivered_minor,
          profit: t.profit + (r.net_profit_minor ?? 0),
        }),
        { orders: 0, delivered: 0, refused: 0, cancelled: 0, in_flight: 0, gmv: 0, revenue: 0, profit: 0 },
      ),
    [rows],
  )
  const maxOrders = Math.max(1, ...rows.map((r) => r.orders))
  const search = rangeSearch(params)
  const drill = (channel: string) => `/pulse/orders${search ? `${search}&` : '?'}channel=${encodeURIComponent(channel)}`

  if (rows.length === 0) {
    return (
      <div className="rounded-lg border border-line bg-surface">
        <EmptyState
          title="No orders in these days"
          description="Orders from Messenger, Instagram, WhatsApp, the web checkout and live streams appear here once they are placed. Pick a longer range to see history."
        />
      </div>
    )
  }

  const insights = channelInsights(rows, total.profit, profitOn, cur)

  return (
    <div className={cn('flex flex-col gap-6 transition-opacity', dim && 'opacity-55')}>
      {insights.length ? (
        <ul className="flex flex-col gap-1 rounded-lg border border-line bg-surface px-4 py-3 text-sm text-fg-muted sm:px-5" aria-label="What stands out">
          {insights.map((s) => (
            <li key={s}>{s}</li>
          ))}
        </ul>
      ) : null}

      <Section
        id="channels-h"
        title="Orders and outcomes by channel"
        description={`${rangeLabel(data.range)}, by the day each order was placed. Select a channel for the profit of each of its orders.`}
        actions={<OutcomeLegend />}
      >
        <div className="owletly-scroll relative -mx-4 overflow-x-auto sm:-mx-5">
          <table className="w-full min-w-[880px] border-collapse text-sm">
            <caption className="sr-only">Orders, outcomes and money per sales channel, {rangeLabel(data.range)}</caption>
            <thead>
              <tr className="border-y border-line bg-surface-2/60 text-xs text-fg-subtle">
                <th scope="col" className="sticky left-0 z-[1] bg-surface-2 py-2 pl-4 pr-3 text-left font-medium sm:pl-5">
                  Channel
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Orders
                </th>
                <th scope="col" className="min-w-[220px] px-3 py-2 text-left font-medium">
                  What happened to them
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Delivery rate
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Placed value
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Delivered revenue
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Average order
                </th>
                {profitOn ? (
                  <th scope="col" className="py-2 pl-3 pr-4 text-right font-medium sm:pr-5">
                    Net profit
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.channel} className="group border-b border-line last:border-0 hover:bg-surface-2/60">
                  <th scope="row" className="sticky left-0 z-[1] bg-surface py-3 pl-4 pr-3 text-left font-normal group-hover:bg-surface-2 sm:pl-5">
                    <Link
                      to={drill(r.channel)}
                      className="inline-flex items-center gap-1 rounded-sm font-medium text-fg outline-none underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
                    >
                      {channelLabel(r.channel)}
                      <ArrowRight className="size-3.5 text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
                    </Link>
                    <span className="block text-xs text-fg-subtle">{bpPct(r.share_bp, 0)} of orders</span>
                  </th>
                  <td className="px-3 py-3 text-right">
                    <span className="font-medium tabular-nums text-fg">{count(r.orders)}</span>
                    <InlineBar value={r.orders} max={maxOrders} className="ml-auto mt-1.5 w-16" />
                  </td>
                  <td className="px-3 py-3">
                    <OutcomeBar row={r} />
                  </td>
                  <td className="px-3 py-3 text-right tabular-nums">
                    {r.delivered + r.refused > 0 ? bpPct(r.delivery_rate_bp, 0) : <span className="text-fg-subtle">none finished</span>}
                  </td>
                  <td className="px-3 py-3 text-right">
                    <Money minor={r.gmv_minor} currency={cur} fraction="auto" />
                  </td>
                  <td className="px-3 py-3 text-right">
                    <Money minor={r.revenue_delivered_minor} currency={cur} fraction="auto" />
                  </td>
                  <td className="px-3 py-3 text-right">
                    <Money minor={r.aov_minor} currency={cur} fraction="auto" className="text-fg-muted" />
                  </td>
                  {profitOn ? (
                    <td className="py-3 pl-3 pr-4 text-right sm:pr-5">
                      <Money minor={r.net_profit_minor ?? 0} currency={cur} fraction="auto" className={cn('font-medium', (r.net_profit_minor ?? 0) < 0 && 'text-down')} />
                      {r.orders > 0 ? <span className="block text-xs text-fg-subtle">{money(Math.round((r.net_profit_minor ?? 0) / r.orders), cur)} per order</span> : null}
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr className="border-t border-line-strong bg-surface-2/50 font-medium">
                <th scope="row" className="sticky left-0 z-[1] bg-surface-2 py-3 pl-4 pr-3 text-left sm:pl-5">
                  All channels
                </th>
                <td className="px-3 py-3 text-right tabular-nums">{count(total.orders)}</td>
                <td className="px-3 py-3 text-xs font-normal text-fg-muted">
                  {count(total.delivered)} delivered, {count(total.refused)} refused or returned, {count(total.in_flight)} on the way, {count(total.cancelled)} cancelled
                </td>
                <td className="px-3 py-3 text-right tabular-nums">
                  {total.delivered + total.refused > 0 ? bpPct(Math.round((total.delivered / (total.delivered + total.refused)) * 10000), 0) : '—'}
                </td>
                <td className="px-3 py-3 text-right">
                  <Money minor={total.gmv} currency={cur} fraction="auto" />
                </td>
                <td className="px-3 py-3 text-right">
                  <Money minor={total.revenue} currency={cur} fraction="auto" />
                </td>
                <td className="px-3 py-3 text-right">
                  {total.orders ? <Money minor={Math.round(total.gmv / total.orders)} currency={cur} fraction="auto" /> : '—'}
                </td>
                {profitOn ? (
                  <td className="py-3 pl-3 pr-4 text-right sm:pr-5">
                    <Money minor={total.profit} currency={cur} fraction="auto" className={cn(total.profit < 0 && 'text-down')} />
                  </td>
                ) : null}
              </tr>
            </tfoot>
          </table>
        </div>
      </Section>

      {profitOn ? <ProfitShare rows={rows} total={total.profit} currency={cur} /> : null}

      <p className="px-1 text-sm text-fg-muted">
        Placed value counts every order that was not cancelled. Delivered revenue and profit count only parcels the customer accepted and paid for, so the
        newest days keep filling in. Channel profit leaves out ad spend that fell on days when no order could carry it; that spend still counts on the Profit
        tab, so the channels can add up to more than the net realised profit there.
      </p>
    </div>
  )
}

function OutcomeLegend() {
  return (
    <ul className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-fg-muted" aria-label="Outcome legend">
      {OUTCOMES.map((o) => (
        <li key={o.key} className="inline-flex items-center gap-1.5">
          <span className="size-2.5 rounded-[3px]" style={{ background: o.color }} aria-hidden="true" />
          {o.label}
        </li>
      ))}
    </ul>
  )
}

/** One 100 % bar per channel: delivered, on the way, refused, cancelled. 2 px surface gaps keep segments apart. */
function OutcomeBar({ row }: { row: ChannelRow }) {
  const total = row.delivered + row.in_flight + row.refused + row.cancelled
  const label = `${row.delivered} delivered, ${row.in_flight} on the way or waiting, ${row.refused} refused or returned, ${row.cancelled} cancelled`
  if (!total) return <span className="text-xs text-fg-subtle">No orders</span>
  return (
    <div className="flex flex-col gap-1">
      <span className="flex h-2.5 w-full gap-[2px] overflow-hidden rounded-[4px]" role="img" aria-label={label}>
        {OUTCOMES.map((o) => {
          const v = row[o.key as OutcomeKey]
          if (!v) return null
          return <span key={o.key} className="h-full first:rounded-l-[4px] last:rounded-r-[4px]" style={{ flexGrow: v, flexBasis: 0, minWidth: 3, background: o.color }} title={`${o.label}: ${v}`} />
        })}
      </span>
      <span className="text-xs tabular-nums text-fg-subtle" aria-hidden="true">
        {row.delivered} delivered
        {row.refused ? `, ${row.refused} refused` : ''}
        {row.in_flight ? `, ${row.in_flight} on the way` : ''}
        {row.cancelled ? `, ${row.cancelled} cancelled` : ''}
      </span>
    </div>
  )
}

/** Share of orders against share of net profit: which channels pull their weight. */
function ProfitShare({ rows, total, currency }: { rows: ChannelRow[]; total: number; currency: string }) {
  if (total <= 0) return null
  const sorted = [...rows].sort((a, b) => (b.net_profit_minor ?? 0) - (a.net_profit_minor ?? 0))
  return (
    <Section id="share-h" title="Share of orders against share of profit" description="A channel whose profit share is smaller than its order share is costing more per order: more refusals, longer routes or deeper discounts.">
      <ul className="flex flex-col gap-3">
        {sorted.map((r) => {
          const profitShare = Math.round(((r.net_profit_minor ?? 0) / total) * 10000)
          return (
            <li key={r.channel} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 sm:grid-cols-[9rem_minmax(0,1fr)_12rem]">
              <span className="truncate text-sm font-medium text-fg">{channelLabel(r.channel)}</span>
              <span className="text-right text-xs tabular-nums text-fg-muted sm:order-last">
                <Money minor={r.net_profit_minor ?? 0} currency={currency} fraction="auto" className={cn('font-medium text-fg', (r.net_profit_minor ?? 0) < 0 && 'text-down')} />
              </span>
              <span className="col-span-2 grid grid-cols-[5.5rem_minmax(0,1fr)_3rem] items-center gap-x-2 gap-y-1 text-xs text-fg-subtle sm:col-span-1" role="img" aria-label={`${channelLabel(r.channel)}: ${bpPct(r.share_bp, 0)} of orders, ${bpPct(profitShare, 0)} of net profit`}>
                <span>Orders</span>
                <InlineBar value={r.share_bp} max={10000} color="var(--color-fg-faint)" />
                <span className="text-right tabular-nums text-fg-muted">{bpPct(r.share_bp, 0)}</span>
                <span>Net profit</span>
                <InlineBar value={Math.max(0, profitShare)} max={10000} />
                <span className="text-right font-medium tabular-nums text-fg">{bpPct(profitShare, 0)}</span>
              </span>
            </li>
          )
        })}
      </ul>
    </Section>
  )
}

/** Two plain sentences: the biggest channel and the weakest delivery rate. Numbers first, then the cause. */
function channelInsights(rows: ChannelRow[], totalProfit: number, profitOn: boolean, cur: string): string[] {
  const out: string[] = []
  const top = [...rows].sort((a, b) => b.orders - a.orders)[0]
  if (top && top.orders > 0) {
    let s = `${channelLabel(top.channel)} brought ${bpPct(top.share_bp, 0)} of orders`
    if (profitOn && totalProfit > 0 && top.net_profit_minor !== undefined) s += ` and ${bpPct(Math.round((top.net_profit_minor / totalProfit) * 10000), 0)} of net profit (${money(top.net_profit_minor, cur)})`
    out.push(`${s}.`)
  }
  const judged = rows.filter((r) => r.delivered + r.refused >= 3)
  if (judged.length >= 2) {
    const worst = [...judged].sort((a, b) => a.delivery_rate_bp - b.delivery_rate_bp)[0]!
    const best = [...judged].sort((a, b) => b.delivery_rate_bp - a.delivery_rate_bp)[0]!
    if (worst.channel !== best.channel && best.delivery_rate_bp - worst.delivery_rate_bp >= 500) {
      out.push(
        `${channelLabel(worst.channel)} has the lowest delivery rate: ${bpPct(worst.delivery_rate_bp, 0)} of finished parcels against ${bpPct(best.delivery_rate_bp, 0)} on ${channelLabel(best.channel)} (${worst.refused} refused or returned).`,
      )
    }
  }
  return out
}

function ChannelsSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading the channel breakdown">
      <Skeleton className="h-14" />
      <div className="flex flex-col gap-3 rounded-lg border border-line bg-surface p-5">
        <Skeleton className="h-5 w-64" />
        {Array.from({ length: 5 }, (_, i) => (
          <Skeleton key={i} className="h-10" />
        ))}
      </div>
    </div>
  )
}
