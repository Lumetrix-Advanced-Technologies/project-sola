import { useState, type ReactNode } from 'react'
import { cn } from '@sola/ui'
import { count } from '../lib/format'

export interface BarItem {
  key: string
  label: ReactNode
  value: number
  /** Optional trailing note (e.g. a status word). */
  aside?: ReactNode
}

export interface BarListProps {
  items: BarItem[]
  /** Accessible name of the chart ("Events published in the last 24 hours, by type"). */
  label: string
  /** One hue for the whole list: magnitude, not identity. */
  tone?: 'neutral' | 'accent' | 'product' | 'down'
  /** Show only the largest N; the rest fold into "Other". */
  max?: number
  empty?: ReactNode
  className?: string
  format?: (v: number) => string
}

const TONE = { neutral: 'bg-fg-muted', accent: 'bg-accent', product: 'bg-product', down: 'bg-down' } as const

/**
 * Ranked horizontal bars for one series. Every bar carries its value as text (direct labels), so the
 * list doubles as its own table; hovering or focusing a row shows its share of the total.
 */
export function BarList({ items, label, tone = 'neutral', max = 8, empty, className, format = count }: BarListProps) {
  const [active, setActive] = useState<string | null>(null)
  const sorted = [...items].filter((i) => i.value > 0).sort((a, b) => b.value - a.value)
  const head = sorted.slice(0, max)
  const rest = sorted.slice(max)
  const rows = rest.length ? [...head, { key: '__other', label: `Other (${rest.length})`, value: rest.reduce((s, i) => s + i.value, 0) }] : head
  const total = sorted.reduce((s, i) => s + i.value, 0)
  const top = rows[0]?.value ?? 0

  if (rows.length === 0) return <p className={cn('text-sm text-fg-subtle', className)}>{empty ?? 'Nothing recorded yet.'}</p>

  return (
    <ul aria-label={label} className={cn('flex flex-col gap-2', className)}>
      {rows.map((r) => {
        const share = total ? r.value / total : 0
        const on = active === r.key
        return (
          <li
            key={r.key}
            tabIndex={0}
            onPointerEnter={() => setActive(r.key)}
            onPointerLeave={() => setActive(null)}
            onFocus={() => setActive(r.key)}
            onBlur={() => setActive(null)}
            aria-label={`${typeof r.label === 'string' ? r.label : r.key}: ${format(r.value)} (${Math.round(share * 100)}%)`}
            className="group rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-accent/40"
          >
            <div className="flex items-baseline justify-between gap-3 text-sm">
              <span className="min-w-0 truncate text-fg-muted group-hover:text-fg">{r.label}</span>
              <span className="flex shrink-0 items-baseline gap-2 tabular-nums">
                {on ? <span className="text-xs text-fg-subtle">{(share * 100).toFixed(share < 0.1 ? 1 : 0)}%</span> : null}
                {'aside' in r && r.aside ? r.aside : null}
                <span className="font-medium text-fg">{format(r.value)}</span>
              </span>
            </div>
            <div className="mt-1 h-1.5 rounded-r-[3px] bg-sunken" aria-hidden="true">
              <div
                className={cn('h-full rounded-r-[3px] transition-opacity', TONE[tone], active && !on ? 'opacity-45' : 'opacity-100')}
                style={{ width: `${Math.max(2, (r.value / (top || 1)) * 100)}%` }}
              />
            </div>
          </li>
        )
      })}
    </ul>
  )
}

/**
 * One proportion bar (part-to-whole) with a legend of words + counts underneath, e.g. tenants by
 * status. Segments are separated by a 2px surface gap; meaning is in the legend, not the colour.
 */
export function ProportionBar({ parts, label }: { parts: { key: string; label: string; value: number; className: string }[]; label: string }) {
  const total = parts.reduce((s, p) => s + p.value, 0)
  const visible = parts.filter((p) => p.value > 0)
  return (
    <div>
      <div role="img" aria-label={`${label}: ${parts.map((p) => `${p.label} ${p.value}`).join(', ')}`} className="flex h-2 gap-0.5 overflow-hidden rounded-full bg-sunken">
        {total > 0
          ? visible.map((p) => <div key={p.key} className={cn('h-full first:rounded-l-full last:rounded-r-full', p.className)} style={{ width: `${(p.value / total) * 100}%` }} />)
          : null}
      </div>
      <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted">
        {parts.map((p) => (
          <li key={p.key} className="flex items-center gap-1.5">
            <span className={cn('size-2 rounded-full', p.className)} aria-hidden="true" />
            {p.label}
            <span className="tabular-nums text-fg">{count(p.value)}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}
