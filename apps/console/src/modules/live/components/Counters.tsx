import type { ReactNode } from 'react'
import type { LiveComment, LiveStats } from '@owletly/sdk/modules/live'
import { Money, Skeleton, Sparkline, cn } from '@owletly/ui'
import { bpPercent, duration } from '../lib/format'

/** Comments per minute over the last `minutes`, oldest first (for the feed-rate sparkline). */
export function perMinute(comments: LiveComment[], now: number, minutes = 20): number[] {
  const out = new Array<number>(minutes).fill(0)
  const start = now - minutes * 60_000
  for (const c of comments) {
    const t = Date.parse(c.commented_at)
    // newer than `now` (it ticks every few seconds, and the server clock may run ahead): the current minute
    if (!Number.isFinite(t) || t < start) continue
    const i = Math.min(minutes - 1, Math.floor((t - start) / 60_000))
    out[i] = (out[i] ?? 0) + 1
  }
  return out
}

function Cell({ label, value, sub, aside, className }: { label: string; value: ReactNode; sub?: ReactNode; aside?: ReactNode; className?: string }) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-1 px-4 py-3', className)}>
      <span className="text-xs text-fg-subtle">{label}</span>
      <div className="flex items-end justify-between gap-2">
        {/* tabular figures on purpose: these tick while you watch, proportional digits would jitter */}
        <span className="truncate text-[22px] font-semibold leading-7 tracking-[-0.01em] text-fg tabular-nums">{value}</span>
        {aside}
      </div>
      <span className="min-h-4 truncate text-xs text-fg-muted">{sub}</span>
    </div>
  )
}

/**
 * The session's numbers in one dense band: what came in (comments, viewers), what is held right now, what
 * converted, and the money. Values come from the stream's `stats` events; the feed-rate line from the comments
 * the console holds in memory.
 */
export function Counters({ stats, rate, live }: { stats: LiveStats | null; rate: number[]; live: boolean }) {
  if (!stats) {
    return (
      <div className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-3 xl:grid-cols-6" aria-busy="true">
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="flex flex-col gap-2 bg-surface px-4 py-3">
            <Skeleton className="h-3 w-16" />
            <Skeleton className="h-7 w-20" />
            <Skeleton className="h-3 w-24" />
          </div>
        ))}
      </div>
    )
  }
  const lastMinute = rate[rate.length - 1] ?? 0
  return (
    <section aria-label="Session numbers" className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-3 xl:grid-cols-6 [&>*]:bg-surface">
      <Cell
        label="Comments"
        value={stats.comments.toLocaleString('en-IN')}
        sub={live ? `${lastMinute} in the last minute` : `${(stats.comments_by_action?.claimed ?? 0) + (stats.comments_by_action?.duplicate ?? 0)} were claims`}
        aside={live && rate.some((v) => v > 0) ? <Sparkline data={rate} width={72} height={26} format={(v) => `${v} per min`} className="mb-0.5 shrink-0" /> : null}
      />
      <Cell label="Viewers who commented" value={stats.viewers.toLocaleString('en-IN')} sub={`${stats.replies_sent} replies sent${stats.replies_failed ? `, ${stats.replies_failed} failed` : ''}`} />
      <Cell
        label="Held now"
        value={stats.locked.toLocaleString('en-IN')}
        sub={stats.locked ? <Money minor={stats.locked_value_minor} currency={stats.currency} compact /> : 'Nothing waiting'}
      />
      <Cell
        label="Ordered"
        value={stats.ordered.toLocaleString('en-IN')}
        sub={
          <>
            of {stats.claims} holds{stats.expired ? `, ${stats.expired} expired` : ''}
          </>
        }
      />
      <Cell
        label="Conversion"
        value={stats.claims ? bpPercent(stats.conversion_bp) : '—'}
        sub={stats.avg_lock_to_order_seconds !== null ? `${duration(stats.avg_lock_to_order_seconds)} from hold to order` : 'of holds ordered'}
      />
      <Cell
        label="Revenue"
        value={<Money minor={stats.revenue_minor} currency={stats.currency} fraction="auto" tabular />}
        sub={
          <>
            {stats.orders} {stats.orders === 1 ? 'order' : 'orders'}, <Money minor={stats.claimed_value_minor} currency={stats.currency} compact /> claimed
          </>
        }
      />
    </section>
  )
}
