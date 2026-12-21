import { CircleCheck, CircleDashed, CircleX, SkipForward } from 'lucide-react'
import { cn } from '@owletly/ui'

export interface DeliveryCounts {
  sent: number
  skipped: number
  failed: number
  pending: number
}

export function countsOf(stats: Record<string, unknown> | null | undefined): DeliveryCounts & { recipients: number } {
  const n = (k: string) => {
    const v = stats?.[k]
    return typeof v === 'number' && Number.isFinite(v) ? v : 0
  }
  const c = { sent: n('sent'), skipped: n('skipped'), failed: n('failed'), pending: n('pending') }
  const recipients = n('recipients') || c.sent + c.skipped + c.failed + c.pending
  return { ...c, recipients }
}

// Delivery outcomes are states, so they wear the status palette (with an icon and a word, never colour alone).
const SEGMENTS = [
  { key: 'sent', label: 'Sent', cls: 'bg-ok', icon: CircleCheck },
  { key: 'skipped', label: 'Skipped', cls: 'bg-degraded', icon: SkipForward },
  { key: 'failed', label: 'Failed', cls: 'bg-down', icon: CircleX },
  { key: 'pending', label: 'Waiting', cls: 'bg-fg-faint', icon: CircleDashed },
] as const

/**
 * Where a broadcast's recipients ended up: one stacked bar (2 px surface gaps between segments) and a
 * legend that carries every count, so the bar never has to be read on colour alone.
 */
export function DeliveryBar({ counts, size = 'md', className }: { counts: DeliveryCounts; size?: 'sm' | 'md'; className?: string }) {
  const total = counts.sent + counts.skipped + counts.failed + counts.pending
  const summary = SEGMENTS.map((s) => `${counts[s.key]} ${s.label.toLowerCase()}`).join(', ')
  if (total === 0) {
    return <div className={cn('rounded-full bg-fg/8', size === 'sm' ? 'h-1.5' : 'h-2.5', className)} role="img" aria-label="No recipients yet" />
  }
  return (
    <div className={cn('flex flex-col gap-2', className)}>
      <div role="img" aria-label={`Delivery: ${summary}`} className={cn('flex w-full gap-0.5 overflow-hidden', size === 'sm' ? 'h-1.5 rounded-full' : 'h-2.5 rounded-full')}>
        {SEGMENTS.map((s) =>
          counts[s.key] > 0 ? (
            <span key={s.key} className={cn('h-full first:rounded-l-full last:rounded-r-full', s.cls)} style={{ width: `${(counts[s.key] / total) * 100}%`, minWidth: 4 }} title={`${s.label}: ${counts[s.key]}`} />
          ) : null,
        )}
      </div>
      {size === 'md' ? (
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted">
          {SEGMENTS.map((s) => {
            const Icon = s.icon
            return (
              <li key={s.key} className="inline-flex items-center gap-1.5">
                <span className={cn('size-2 rounded-full', s.cls)} aria-hidden="true" />
                <Icon className="size-3.5 text-fg-subtle" aria-hidden="true" />
                {s.label} <span className="font-medium tabular-nums text-fg">{counts[s.key].toLocaleString('en-IN')}</span>
              </li>
            )
          })}
        </ul>
      ) : null}
    </div>
  )
}
