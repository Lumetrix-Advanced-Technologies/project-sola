import { Check } from 'lucide-react'
import { cn } from '@owletly/ui'
import type { Subscription } from '@owletly/sdk/modules/billing'
import { dunningStages, periodProgress } from '../lib/state'
import { formatWhen } from '../../payments/lib/time'

/**
 * The billing period as a ruler: start, today, renewal. The one visual on the billing page: where you are in what
 * you paid for (or in the trial), so "next invoice on 21 Dec" has a picture.
 */
export function PeriodRuler({ sub, now, timeZone }: { sub: Subscription; now: number; timeZone: string }) {
  const end = sub.status === 'trialing' ? sub.trial_end ?? sub.current_period_end : sub.current_period_end
  const p = periodProgress(sub.current_period_start, end, now)
  if (!p || !end) return null
  const pct = Math.round(p.elapsed * 1000) / 10
  const endLabel = sub.status === 'trialing' ? 'Trial ends' : sub.cancel_at_period_end ? 'Plan ends' : 'Renews'
  const left = p.daysLeft === 0 ? 'Last day' : `${p.daysLeft} day${p.daysLeft === 1 ? '' : 's'} left`
  return (
    <div>
      <div
        className="relative h-2 rounded-full bg-sunken"
        role="meter"
        aria-label={sub.status === 'trialing' ? 'Trial used' : 'Billing period used'}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        aria-valuetext={`${left} until ${formatWhen(end, 'date', timeZone)}`}
      >
        <div className="absolute inset-y-0 left-0 rounded-full bg-fg/80" style={{ width: `${pct}%` }} />
        <span
          aria-hidden="true"
          className="absolute top-1/2 size-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-surface bg-accent shadow-sm"
          style={{ left: `${pct}%` }}
        />
      </div>
      <div className="mt-2 flex items-start justify-between gap-3 text-xs text-fg-subtle">
        <span>
          Started <span className="text-fg-muted">{formatWhen(sub.current_period_start, 'date', timeZone)}</span>
        </span>
        <span className="whitespace-nowrap font-medium text-fg">{left}</span>
        <span className="text-right">
          {endLabel} <span className="text-fg-muted">{formatWhen(end, 'date', timeZone)}</span>
        </span>
      </div>
    </div>
  )
}

/** Due, overdue, final notice, suspended: where an unpaid workspace stands, with the dates owletly knows. */
export function DunningTrack({ sub, timeZone }: { sub: Subscription; timeZone: string }) {
  const stages = dunningStages(sub)
  if (!stages) return null
  return (
    <ol className="grid grid-cols-4 gap-1" aria-label="Payment reminders">
      {stages.map((s, i) => (
        <li key={s.key} className="min-w-0" aria-current={s.state === 'current' ? 'step' : undefined}>
          <div className="flex items-center">
            <span
              aria-hidden="true"
              className={cn(
                'flex size-5 shrink-0 items-center justify-center rounded-full border-2 text-[10px] [&_svg]:size-3',
                s.state === 'done' && 'border-fg bg-fg text-bg',
                s.state === 'current' && (s.key === 'suspended' || s.key === 'final' ? 'border-down bg-down text-white' : 'border-degraded bg-degraded text-white'),
                s.state === 'next' && 'border-line-strong bg-surface',
              )}
            >
              {s.state === 'done' ? <Check strokeWidth={3} /> : null}
            </span>
            {i < stages.length - 1 ? <span aria-hidden="true" className={cn('h-0.5 flex-1', s.state === 'done' ? 'bg-fg' : 'bg-line-strong')} /> : null}
          </div>
          <p className={cn('mt-1.5 truncate pr-1 text-xs', s.state === 'current' ? 'font-medium text-fg' : 'text-fg-subtle')}>
            {s.label}
            {s.state === 'current' ? <span className="sr-only"> (now)</span> : null}
          </p>
          {s.at ? <p className="truncate pr-1 text-xs text-fg-subtle">{formatWhen(s.at, 'date', timeZone)}</p> : null}
        </li>
      ))}
    </ol>
  )
}
