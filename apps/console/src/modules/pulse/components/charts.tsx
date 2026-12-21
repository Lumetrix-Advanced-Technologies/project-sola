import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { cn } from '@owletly/ui'
import { shortDay, weekday } from '../lib/range'

/** Width of an element, tracked with a ResizeObserver (charts draw in real pixels so text never scales). */
export function useWidth<T extends HTMLElement>(initial = 640): [React.RefObject<T | null>, number] {
  const ref = useRef<T>(null)
  const [w, setW] = useState(initial)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    setW(Math.max(240, Math.round(el.getBoundingClientRect().width)))
    const ro = new ResizeObserver(([e]) => e && setW(Math.max(240, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return [ref, w]
}

/** Clean axis ticks (0 / 2,000 / 4,000) covering [lo, hi]; always includes 0. */
export function niceTicks(lo: number, hi: number, target = 4): number[] {
  const min = Math.min(0, lo)
  const max = Math.max(0, hi)
  if (min === max) return [0, 1]
  const raw = (max - min) / target
  const pow = 10 ** Math.floor(Math.log10(raw))
  const step = ([1, 2, 2.5, 5, 10].find((m) => m * pow >= raw) ?? 10) * pow
  const start = Math.floor(min / step) * step
  const end = Math.ceil(max / step) * step
  const out: number[] = []
  for (let v = start; v <= end + step / 2; v += step) out.push(Math.round(v * 1e6) / 1e6)
  return out
}

export interface ChartSeries {
  key: string
  label: string
  values: number[]
  /** A CSS colour (token var); marks only, never text. */
  color: string
  kind: 'column' | 'line'
  /** Shown beside the legend swatch (e.g. the range total). */
  legendValue?: string
}

export interface DailyChartProps {
  /** Workspace days (the range's `timezone`), oldest first. */
  days: string[]
  series: ChartSeries[]
  /** Full value for tooltips and the table ("৳1,250"). */
  format: (v: number) => string
  /** Compact value for the axis ("৳12.5K"). */
  formatAxis: (v: number) => string
  /** One-sentence summary for screen readers. */
  summary: string
  height?: number
  /** Hold the previous render while new data loads. */
  dim?: boolean
  /** Extra columns for the table view only. */
  tableExtra?: { label: string; values: ReactNode[] }[]
  /** Caption of the table view. */
  caption: string
  className?: string
}

/**
 * Columns per workspace day (negatives hang below a zero baseline), with an optional line on the same axis. One
 * y-scale only: callers never mix units. Hover or focus a day for every series; arrow keys walk the days; a
 * table view carries the same numbers.
 */
export function DailyChart({ days, series, format, formatAxis, summary, height = 220, dim, tableExtra, caption, className }: DailyChartProps) {
  const [wrap, width] = useWidth<HTMLDivElement>()
  const [active, setActive] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  const liveId = useId()
  const columns = series.filter((s) => s.kind === 'column')
  const lines = series.filter((s) => s.kind === 'line')
  const n = days.length

  const all = series.flatMap((s) => s.values)
  const ticks = niceTicks(Math.min(0, ...all), Math.max(0, ...all))
  const lo = ticks[0]!
  const hi = ticks[ticks.length - 1]!
  const tickW = Math.max(...ticks.map((t) => formatAxis(t).length)) * 6.4 + 10
  const pad = { l: Math.max(30, tickW), r: 10, t: 10, b: 24 }
  const innerW = Math.max(10, width - pad.l - pad.r)
  const innerH = height - pad.t - pad.b
  const band = innerW / Math.max(n, 1)
  const gap = 2
  const groupW = Math.max(1, Math.min(columns.length * 24 + (columns.length - 1) * gap, band - Math.min(6, band * 0.35)))
  const colW = columns.length ? Math.max(1, (groupW - (columns.length - 1) * gap) / columns.length) : 0
  const y = (v: number) => pad.t + ((hi - v) / (hi - lo || 1)) * innerH
  const y0 = y(0)
  const cx = (i: number) => pad.l + band * i + band / 2
  const labelEvery = Math.max(1, Math.ceil(n / Math.max(2, Math.floor(innerW / 56))))

  // 4 px rounded data-end, square at the zero baseline (downwards for negatives).
  const col = (x: number, v: number) => {
    if (!v) return ''
    const y1 = y(v)
    const h = Math.abs(y0 - y1)
    const r = Math.min(4, colW / 2, h)
    if (v > 0) return `M${x},${y0}V${y1 + r}Q${x},${y1} ${x + r},${y1}H${x + colW - r}Q${x + colW},${y1} ${x + colW},${y1 + r}V${y0}Z`
    return `M${x},${y0}V${y1 - r}Q${x},${y1} ${x + r},${y1}H${x + colW - r}Q${x + colW},${y1} ${x + colW},${y1 - r}V${y0}Z`
  }
  const linePath = (vals: number[]) => vals.map((v, i) => `${i ? 'L' : 'M'}${cx(i).toFixed(1)},${y(v).toFixed(1)}`).join('')

  const onKey = (e: KeyboardEvent) => {
    if (!n) return
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft' || e.key === 'Home' || e.key === 'End') {
      e.preventDefault()
      setActive((cur) => {
        const c = cur ?? n - 1
        if (e.key === 'Home') return 0
        if (e.key === 'End') return n - 1
        return Math.max(0, Math.min(n - 1, c + (e.key === 'ArrowRight' ? 1 : -1)))
      })
    } else if (e.key === 'Escape') setActive(null)
  }

  const a = active !== null && active < n ? active : null
  const tipLeft = a !== null ? Math.min(Math.max(cx(a), 90), width - 90) : 0

  return (
    <div className={cn('flex flex-col gap-3', className)}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        {series.length > 1 ? (
          <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted" aria-label="Legend">
            {series.map((s) => (
              <li key={s.key} className="inline-flex items-center gap-1.5">
                {s.kind === 'line' ? (
                  <span className="h-0.5 w-3.5 rounded-full" style={{ background: s.color }} aria-hidden="true" />
                ) : (
                  <span className="size-2.5 rounded-[3px]" style={{ background: s.color }} aria-hidden="true" />
                )}
                {s.label}
                {s.legendValue ? <span className="font-medium tabular-nums text-fg">{s.legendValue}</span> : null}
              </li>
            ))}
          </ul>
        ) : (
          <span />
        )}
        <button
          type="button"
          onClick={() => setTable((t) => !t)}
          aria-pressed={table}
          className="rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
        >
          {table ? 'Show chart' : 'Show as table'}
        </button>
      </div>
      {table ? (
        <div className="owletly-scroll relative max-h-80 overflow-auto rounded-md border border-line">
          <table className="w-full text-sm">
            <caption className="sr-only">{caption}</caption>
            <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  Day
                </th>
                {series.map((s) => (
                  <th key={s.key} scope="col" className="px-3 py-1.5 text-right font-medium">
                    {s.label}
                  </th>
                ))}
                {tableExtra?.map((x) => (
                  <th key={x.label} scope="col" className="px-3 py-1.5 text-right font-medium">
                    {x.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {days
                .map((d, i) => ({ d, i }))
                .reverse()
                .map(({ d, i }) => (
                  <tr key={d} className="border-t border-line">
                    <th scope="row" className="whitespace-nowrap px-3 py-1.5 text-left font-normal text-fg">
                      {weekday(d)}
                    </th>
                    {series.map((s) => (
                      <td key={s.key} className={cn('px-3 py-1.5 text-right tabular-nums', (s.values[i] ?? 0) < 0 && 'text-down')}>
                        {format(s.values[i] ?? 0)}
                      </td>
                    ))}
                    {tableExtra?.map((x) => (
                      <td key={x.label} className="px-3 py-1.5 text-right tabular-nums text-fg-muted">
                        {x.values[i]}
                      </td>
                    ))}
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div
          ref={wrap}
          className={cn('relative rounded-md outline-none transition-opacity duration-200 focus-visible:ring-2 focus-visible:ring-[var(--area-ink)] focus-visible:ring-offset-2 focus-visible:ring-offset-surface', dim && 'opacity-55')}
          tabIndex={0}
          role="group"
          aria-label={`${summary} Use the left and right arrow keys to read each day, or “Show as table”.`}
          aria-describedby={liveId}
          onKeyDown={onKey}
          onBlur={() => setActive(null)}
          onFocus={() => setActive((c) => c ?? (n ? n - 1 : null))}
        >
          <svg width={width} height={height} className="block max-w-full overflow-visible" aria-hidden="true" onPointerLeave={() => setActive(null)}>
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke={t === 0 ? 'var(--color-chart-axis)' : 'var(--color-chart-grid)'} strokeWidth={1} strokeOpacity={t === 0 ? 0.55 : 1} />
                <text x={pad.l - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-fg-subtle text-[11px] tabular-nums">
                  {formatAxis(t)}
                </text>
              </g>
            ))}
            {a !== null ? <rect x={pad.l + band * a} y={pad.t} width={band} height={innerH} fill="var(--color-fg)" fillOpacity={0.045} /> : null}
            {columns.map((s, si) =>
              s.values.map((v, i) => {
                const x = cx(i) - groupW / 2 + si * (colW + gap)
                return <path key={`${s.key}${i}`} d={col(x, v)} fill={s.color} fillOpacity={a === null || a === i ? 1 : 0.55} />
              }),
            )}
            {lines.map((s) => (
              <g key={s.key}>
                <path d={linePath(s.values)} fill="none" stroke={s.color} strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
                {(a !== null ? [a] : [n - 1]).map((i) =>
                  i >= 0 && s.values[i] !== undefined ? <circle key={i} cx={cx(i)} cy={y(s.values[i]!)} r={4} fill={s.color} stroke="var(--color-surface)" strokeWidth={2} /> : null,
                )}
              </g>
            ))}
            {days.map((d, i) =>
              (n - 1 - i) % labelEvery === 0 ? (
                <text key={d} x={cx(i)} y={height - 6} textAnchor="middle" className="fill-fg-subtle text-[11px]">
                  {shortDay(d)}
                </text>
              ) : null,
            )}
            {/* hit areas: the whole day band, bigger than any mark */}
            {days.map((d, i) => (
              <rect key={`hit${d}`} x={pad.l + band * i} y={0} width={band} height={height} fill="transparent" onPointerEnter={() => setActive(i)} onPointerMove={() => setActive(i)} />
            ))}
          </svg>
          {a !== null ? (
            <div
              className="pointer-events-none absolute top-0 z-10 min-w-40 -translate-x-1/2 -translate-y-[calc(100%+6px)] rounded-md bg-inverse px-2.5 py-2 text-xs text-on-inverse shadow-popover"
              style={{ left: tipLeft }}
              aria-hidden="true"
            >
              <p className="mb-1 opacity-70">{weekday(days[a]!)}</p>
              <ul className="flex flex-col gap-0.5">
                {series.map((s) => (
                  <li key={s.key} className="flex items-center justify-between gap-4">
                    <span className="inline-flex items-center gap-1.5 opacity-80">
                      <span className="h-0.5 w-3 rounded-full" style={{ background: s.color }} />
                      {s.label}
                    </span>
                    <span className="font-semibold tabular-nums">{format(s.values[a] ?? 0)}</span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
          <p id={liveId} className="sr-only" aria-live="polite">
            {a !== null ? `${weekday(days[a]!)}: ${series.map((s) => `${s.label} ${format(s.values[a] ?? 0)}`).join(', ')}` : ''}
          </p>
        </div>
      )}
    </div>
  )
}

/** A thin inline bar for table cells: share of the column's largest value. */
export function InlineBar({ value, max, color = 'var(--area-mark)', className, label }: { value: number; max: number; color?: string; className?: string; label?: string }) {
  const pct = max > 0 ? Math.max(0, Math.min(100, (value / max) * 100)) : 0
  return (
    <span className={cn('relative block h-1.5 w-full overflow-hidden rounded-full bg-fg/8', className)} role={label ? 'img' : undefined} aria-label={label} aria-hidden={label ? undefined : true}>
      <span className="absolute inset-y-0 left-0 rounded-full" style={{ width: `${pct}%`, background: color, minWidth: value > 0 ? 3 : 0 }} />
    </span>
  )
}
