import { Info } from 'lucide-react'
import { Money, Tooltip, cn } from '@owletly/ui'
import { bpPct, type BridgeStep } from '../lib/labels'

/**
 * The profit bridge: delivered revenue at the top, each cost hanging off the running total, net realised profit
 * at the bottom. Every row carries its words and its amount, so the bars only add the shape (they are hidden from
 * screen readers). Negative levels extend left of a zero rule.
 */
export function ProfitBridge({ steps, currency, dim, compact }: { steps: BridgeStep[]; currency: string; dim?: boolean; compact?: boolean }) {
  const revenue = steps.find((s) => s.key === 'revenue')?.amount ?? 0
  // running level after each row (totals reset it)
  const rows: { step: BridgeStep; from: number; to: number }[] = []
  let level = 0
  for (const s of steps) {
    if (s.total) {
      rows.push({ step: s, from: 0, to: s.amount })
      level = s.amount
    } else {
      rows.push({ step: s, from: level, to: level + s.amount })
      level += s.amount
    }
  }
  const lo = Math.min(0, ...rows.flatMap((r) => [r.from, r.to]))
  const hi = Math.max(0, ...rows.flatMap((r) => [r.from, r.to]))
  const span = hi - lo || 1
  const pct = (v: number) => ((v - lo) / span) * 100
  const zero = pct(0)

  return (
    <ol className={cn('flex flex-col transition-opacity duration-200', dim && 'opacity-55')} aria-label="From delivered revenue to net realised profit">
      {rows.map(({ step, from, to }, i) => {
        const isNet = step.key === 'net'
        const isRevenue = step.key === 'revenue'
        const left = pct(Math.min(from, to))
        const width = Math.max(Math.abs(pct(to) - pct(from)), step.amount !== 0 ? 0.6 : 0)
        const share = revenue > 0 && !isRevenue ? Math.round((Math.abs(step.amount) / revenue) * 10000) : null
        return (
          <li
            key={step.key}
            className={cn(
              'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1 py-1.5 sm:grid-cols-[minmax(8.5rem,12rem)_minmax(0,1fr)_7.5rem]',
              isNet && 'mt-1.5 border-t border-line pt-3',
              compact && 'py-1',
            )}
          >
            <span className={cn('flex min-w-0 items-center gap-1.5 text-sm', isNet || isRevenue ? 'font-medium text-fg' : 'text-fg-muted')}>
              <span className="truncate">{step.label}</span>
              <Tooltip content={step.hint}>
                <button type="button" aria-label={`About ${step.label}`} className="inline-flex shrink-0 rounded-full text-fg-faint outline-none hover:text-fg-muted focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]">
                  <Info className="size-3.5" aria-hidden="true" />
                </button>
              </Tooltip>
            </span>
            <span className="relative order-last col-span-2 h-5 sm:order-none sm:col-span-1" aria-hidden="true">
              {lo < 0 ? <span className="absolute inset-y-[-6px] w-px bg-chart-axis/50" style={{ left: `${zero}%` }} /> : null}
              {i > 0 && !step.total ? <span className="absolute -top-2 h-2 w-px bg-line-strong" style={{ left: `${pct(from)}%` }} /> : null}
              {isNet ? <span className="absolute -top-2 h-2 w-px bg-line-strong" style={{ left: `${pct(to)}%` }} /> : null}
              <span
                className={cn('absolute inset-y-0.5 rounded-[4px] transition-[left,width] duration-500 ease-enter motion-reduce:transition-none', isRevenue && 'bg-fg-muted', !step.total && 'bg-fg-faint/55')}
                style={{ left: `${left}%`, width: `${width}%`, ...(isNet ? { background: 'var(--area-mark)' } : null) }}
              />
            </span>
            <span className="flex flex-col items-end text-right leading-tight">
              <Money
                minor={step.amount}
                currency={currency}
                fraction="auto"
                className={cn('text-sm', isNet ? 'text-base font-semibold text-fg' : isRevenue ? 'font-medium text-fg' : 'text-fg-muted', isNet && step.amount < 0 && 'text-down')}
              />
              {share !== null && !compact ? <span className="text-2xs text-fg-subtle">{bpPct(share)} of revenue</span> : null}
            </span>
          </li>
        )
      })}
    </ol>
  )
}
