import { useEffect, useState } from 'react'
import { Timer } from 'lucide-react'
import { cn } from '@owletly/ui'
import { formatCountdown } from '../lib/dates'
import { formatQty } from '../lib/qty'

/** A clock that ticks every `ms` while mounted (TTL countdowns). */
export function useNow(ms = 1000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [ms])
  return now
}

/**
 * On hand split into available (olive) and reserved (violet) with a 2 px surface gap; `max` scales bars across a
 * table. The numbers sit next to it in the row, so the bar is supplementary (a hover title repeats them).
 */
export function StockBar({ available, reserved, max, className }: { available: number; reserved: number; max: number; className?: string }) {
  const avail = Math.max(0, available)
  const res = Math.max(0, reserved)
  const total = avail + res
  const scale = max > 0 ? Math.min(1, total / max) : 0
  const availPct = total > 0 ? (avail / total) * scale * 100 : 0
  const resPct = total > 0 ? (res / total) * scale * 100 : 0
  return (
    <div
      role="img"
      aria-label={`${formatQty(avail)} available, ${formatQty(res)} reserved`}
      title={`${formatQty(avail)} available, ${formatQty(res)} reserved`}
      className={cn('flex h-2 w-full min-w-16 items-stretch gap-[2px] overflow-hidden rounded-[3px] bg-surface-2', className)}
    >
      {availPct > 0 ? <span className="rounded-l-[3px] bg-[var(--stock-season)] last:rounded-r-[3px]" style={{ width: `${availPct}%` }} /> : null}
      {resPct > 0 ? <span className="rounded-r-[3px] bg-[var(--stock-flash)] first:rounded-l-[3px]" style={{ width: `${resPct}%` }} /> : null}
    </div>
  )
}

export function StockLegend({ className }: { className?: string }) {
  return (
    <ul className={cn('flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-muted', className)} aria-label="Legend">
      <li className="flex items-center gap-1.5">
        <span aria-hidden="true" className="h-2 w-4 rounded-[3px] bg-[var(--stock-season)]" />
        Available
      </li>
      <li className="flex items-center gap-1.5">
        <span aria-hidden="true" className="h-2 w-4 rounded-[3px] bg-[var(--stock-flash)]" />
        Reserved for orders
      </li>
    </ul>
  )
}

/** Time left on a hold. Urgent under 5 minutes; "Expiring" once past due (the expiry job runs within a minute). */
export function Countdown({ until, now }: { until: string | null; now: number }) {
  if (!until) return <span className="whitespace-nowrap text-fg-subtle">No expiry</span>
  const left = new Date(until).getTime() - now
  if (left <= 0)
    return (
      <span className="inline-flex items-center gap-1 whitespace-nowrap text-degraded">
        <Timer className="size-3.5" aria-hidden="true" />
        Expiring
      </span>
    )
  const urgent = left < 5 * 60_000
  return (
    <span className={cn('inline-flex items-center gap-1 whitespace-nowrap tabular-nums', urgent ? 'font-medium text-degraded' : 'text-fg')}>
      <Timer className={cn('size-3.5', urgent ? '' : 'text-fg-subtle')} aria-hidden="true" />
      {formatCountdown(left)}
    </span>
  )
}

/** Countdown with its own clock, so only the cell re-renders each second. */
export function LiveCountdown({ until }: { until: string | null }) {
  const now = useNow(1000)
  return <Countdown until={until} now={now} />
}
