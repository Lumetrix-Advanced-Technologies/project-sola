import type { ReactNode } from 'react'
import { cn } from '@owletly/ui'

export interface BarRow {
  key: string
  label: ReactNode
  value: number
  /** Formatted value printed at the end of the bar. */
  display: ReactNode
  /** Secondary figure under the value (e.g. order count beside GMV). */
  note?: ReactNode
}

/**
 * One series of horizontal bars (one hue, no legend: each row names itself). Bars are `accent-strong`
 * (≥ 3:1 on every surface) with 4 px rounded data-ends and a square baseline; values are direct labels
 * in text colour, so nothing depends on the bar colour.
 */
export function BarList({ rows, label, className, labelWidth = 132 }: { rows: BarRow[]; label: string; className?: string; labelWidth?: number }) {
  const max = Math.max(1, ...rows.map((r) => r.value))
  return (
    <ul className={cn('flex flex-col gap-2', className)} aria-label={label}>
      {rows.map((r) => (
        <li key={r.key} className="grid items-center gap-3" style={{ gridTemplateColumns: `minmax(0, ${labelWidth}px) 1fr` }}>
          <span className="min-w-0 truncate text-sm text-fg-muted">{r.label}</span>
          <div className="flex min-w-0 items-center gap-2">
            <div
              className="h-4 rounded-r-[4px] bg-accent-strong transition-[width] duration-500 ease-enter motion-reduce:transition-none"
              style={{ width: r.value > 0 ? `max(2px, ${(r.value / max) * 82}%)` : '0px' }}
              aria-hidden="true"
            />
            <span className="flex shrink-0 items-baseline gap-1.5 text-sm font-medium tabular-nums text-fg">
              {r.display}
              {r.note ? <span className="text-xs font-normal text-fg-subtle">{r.note}</span> : null}
            </span>
          </div>
        </li>
      ))}
    </ul>
  )
}
