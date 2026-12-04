import { useEffect, useRef, useState, type ReactNode } from 'react'
import { cn, formatMoney, formatMoneyCompact } from '@owletly/ui'
import { monthLabel } from '../lib/revenue'

export interface ColumnSeries {
  key: string
  /** Legend and table header ("bKash"). */
  label: string
  /** The series' fixed categorical slot (the settlement account's colour). */
  color: string
}

export interface MonthPoint {
  /** YYYY-MM */
  month: string
  /** Minor units of `currency`, one per series (same order as `series`). */
  values: number[]
}

export interface MonthlyColumnsProps {
  points: MonthPoint[]
  /** One series = plain columns; more = columns stacked in series order with a legend. */
  series: ColumnSeries[]
  currency: string
  /** What the bars measure ("Collected"), used in the accessible name and the table header. */
  measure: string
  /** Extra lines for the hover readout of one month. */
  details?: (month: string) => ReactNode
  height?: number
  className?: string
}

function useWidth(min = 240) {
  const ref = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(560)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => e && setWidth(Math.max(min, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [min])
  return [ref, width] as const
}

/** 1-2-2.5-5 steps: the smallest "nice" top at or above v (minor units, so ticks land on round amounts). */
export function niceCeil(v: number): number {
  if (v <= 0) return 1
  const p = 10 ** Math.floor(Math.log10(v))
  for (const m of [1, 2, 2.5, 5, 10]) if (v <= m * p) return m * p
  return 10 * p
}

/** Positive values stack up from the baseline, negative ones down, each in series order. */
export function stackSegments(values: readonly number[]): Array<{ index: number; from: number; to: number }> {
  let up = 0
  let down = 0
  const out: Array<{ index: number; from: number; to: number }> = []
  values.forEach((v, index) => {
    if (!v) return
    if (v > 0) {
      out.push({ index, from: up, to: up + v })
      up += v
    } else {
      out.push({ index, from: down, to: down + v })
      down += v
    }
  })
  return out
}

/**
 * One holder's months in its own currency: thin columns with a rounded data end on a recessive grid, stacked by
 * settlement account (2px surface gap between segments). Each chart is one currency (holders never share an axis:
 * different currencies, different legal entities). Hover or focus a month for its figures; "Show as table" carries
 * the same numbers.
 */
export function MonthlyColumns({ points, series, currency, measure, details, height = 168, className }: MonthlyColumnsProps) {
  const [wrap, width] = useWidth()
  const [hover, setHover] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  const pad = { l: 56, r: 8, t: 12, b: 24 }
  const innerW = width - pad.l - pad.r
  const innerH = height - pad.t - pad.b
  const sums = points.map((p) => p.values.reduce((s, v) => s + v, 0))
  const ups = points.map((p) => p.values.filter((v) => v > 0).reduce((s, v) => s + v, 0))
  const downs = points.map((p) => p.values.filter((v) => v < 0).reduce((s, v) => s + v, 0))
  const max = Math.max(0, ...ups)
  const min = Math.min(0, ...downs)
  const top = niceCeil(max)
  const bottom = min < 0 ? -niceCeil(-min) : 0
  const span = top - bottom || 1
  const y = (v: number) => pad.t + innerH - ((v - bottom) / span) * innerH
  const band = points.length ? innerW / points.length : innerW
  const barW = Math.max(4, Math.min(28, band * 0.56))
  const cx = (i: number) => pad.l + band * i + band / 2
  const ticks = bottom < 0 ? [bottom, 0, top] : [0, top / 2, top]
  const labelEvery = Math.max(1, Math.ceil(points.length / Math.max(2, Math.floor(innerW / 44))))
  const total = sums.reduce((s, v) => s + v, 0)
  const h = hover !== null ? points[hover] : undefined
  const compact = (v: number) => formatMoneyCompact(Math.round(v), { currency })
  const stacked = series.length > 1

  return (
    <div className={cn('flex flex-col gap-2', className)}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-xs text-fg-subtle">
        <span>
          {measure} per month, {currency}
        </span>
        {stacked ? (
          <ul className="flex flex-wrap items-center gap-x-3 gap-y-1" aria-label="Accounts">
            {series.map((s) => (
              <li key={s.key} className="flex items-center gap-1.5 text-fg-muted">
                <span className="size-2 rounded-[2px]" style={{ background: s.color }} aria-hidden="true" />
                {s.label}
              </li>
            ))}
          </ul>
        ) : null}
        <button
          type="button"
          onClick={() => setTable((t) => !t)}
          aria-pressed={table}
          className="ml-auto rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
        >
          {table ? 'Show chart' : 'Show as table'}
        </button>
      </div>
      {table ? (
        <div className="owletly-scroll max-h-64 overflow-auto rounded-md border border-line">
          <table className="w-full text-sm">
            <caption className="sr-only">
              {measure} per month in {currency}
            </caption>
            <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  Month
                </th>
                {stacked
                  ? series.map((s) => (
                      <th key={s.key} scope="col" className="px-3 py-1.5 text-right font-medium">
                        {s.label}
                      </th>
                    ))
                  : null}
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  {stacked ? 'Total' : measure}
                </th>
              </tr>
            </thead>
            <tbody>
              {points
                .map((p, i) => ({ p, sum: sums[i] ?? 0 }))
                .reverse()
                .map(({ p, sum }) => (
                  <tr key={p.month} className="border-t border-line">
                    <th scope="row" className="px-3 py-1.5 text-left font-normal text-fg">
                      {monthLabel(p.month)}
                    </th>
                    {stacked
                      ? series.map((s, si) => (
                          <td key={s.key} className="px-3 py-1.5 text-right tabular-nums text-fg-muted">
                            {formatMoney(p.values[si] ?? 0, { currency })}
                          </td>
                        ))
                      : null}
                    <td className="px-3 py-1.5 text-right tabular-nums">{formatMoney(sum, { currency })}</td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div ref={wrap} className="relative">
          <svg
            width={width}
            height={height}
            role="img"
            aria-label={`${measure} per month in ${currency}${stacked ? ` by account (${series.map((s) => s.label).join(', ')})` : ''}, ${points.length} months, ${formatMoney(total, { currency })} in total. Use “Show as table” for every month.`}
            className="block max-w-full overflow-visible"
            onPointerLeave={() => setHover(null)}
            onPointerMove={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              const px = ((e.clientX - r.left) / r.width) * width
              const i = Math.floor((px - pad.l) / band)
              setHover(i >= 0 && i < points.length ? i : null)
            }}
          >
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke={t === 0 ? 'var(--color-chart-axis)' : 'var(--color-chart-grid)'} strokeWidth={1} />
                <text x={pad.l - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-fg-subtle text-[11px] tabular-nums">
                  {compact(t)}
                </text>
              </g>
            ))}
            {hover !== null ? <rect x={pad.l + band * hover} y={pad.t} width={band} height={innerH} fill="var(--color-fg)" opacity={0.04} /> : null}
            {points.map((p, i) => {
              const segs = stackSegments(p.values)
              const x0 = cx(i) - barW / 2
              const lastUp = segs.filter((s) => s.to > 0).at(-1)
              const lastDown = segs.filter((s) => s.to < 0).at(-1)
              return (
                <g key={p.month} opacity={hover === null || hover === i ? 1 : 0.55}>
                  {segs.map((sg) => {
                    const ya = y(sg.from)
                    const yb = y(sg.to)
                    // 2px surface gap between stacked segments (trimmed off the segment's outer end)
                    const outer = sg === lastUp || sg === lastDown
                    const gap = outer ? 0 : 2
                    const up = sg.to > sg.from
                    const top = up ? yb + gap : ya
                    const hgt = Math.max(1, Math.abs(yb - ya) - gap)
                    const fill = series[sg.index]?.color ?? 'var(--color-fg-faint)'
                    if (!outer) return <rect key={sg.index} x={x0} y={top} width={barW} height={hgt} fill={fill} />
                    // rounded data end only (the end away from the baseline), square toward the axis
                    const r = Math.min(4, barW / 2, hgt)
                    const yIn = ya
                    const yOut = yb
                    const d = up
                      ? `M${x0} ${yIn}V${yOut + r}Q${x0} ${yOut} ${x0 + r} ${yOut}H${x0 + barW - r}Q${x0 + barW} ${yOut} ${x0 + barW} ${yOut + r}V${yIn}Z`
                      : `M${x0} ${yIn}V${yOut - r}Q${x0} ${yOut} ${x0 + r} ${yOut}H${x0 + barW - r}Q${x0 + barW} ${yOut} ${x0 + barW} ${yOut - r}V${yIn}Z`
                    return <path key={sg.index} d={d} fill={fill} />
                  })}
                </g>
              )
            })}
            {points.map((p, i) =>
              i % labelEvery === 0 || i === points.length - 1 ? (
                <text key={p.month} x={cx(i)} y={height - 6} textAnchor="middle" className="fill-fg-subtle text-[11px]">
                  {monthLabel(p.month, true)}
                </text>
              ) : null,
            )}
          </svg>
          {/* screen readers get every month as a list (the svg is one image) */}
          <div className="sr-only">
            <ul aria-label={`${measure} by month`}>
              {points.map((p, i) => (
                <li key={p.month}>
                  {monthLabel(p.month)}: {formatMoney(sums[i] ?? 0, { currency })}
                  {stacked ? ` (${series.map((s, si) => `${s.label} ${formatMoney(p.values[si] ?? 0, { currency })}`).join(', ')})` : ''}
                </li>
              ))}
            </ul>
          </div>
          {h ? (
            <div
              role="status"
              className="pointer-events-none absolute z-10 min-w-48 rounded-md bg-inverse px-2.5 py-1.5 text-xs text-on-inverse shadow-popover"
              style={{ left: Math.min(Math.max(cx(hover!) - 96, 0), Math.max(0, width - 216)), top: -4, transform: 'translateY(-100%)' }}
            >
              <p className="font-medium">{monthLabel(h.month)}</p>
              {stacked
                ? series.map((s, si) => (
                    <p key={s.key} className="mt-0.5 flex items-center justify-between gap-3 tabular-nums">
                      <span className="flex items-center gap-1.5 opacity-75">
                        <span className="size-2 rounded-[2px]" style={{ background: s.color }} aria-hidden="true" />
                        {s.label}
                      </span>
                      <span>{formatMoney(h.values[si] ?? 0, { currency })}</span>
                    </p>
                  ))
                : null}
              <p className="mt-0.5 flex justify-between gap-3 tabular-nums">
                <span className="opacity-75">{stacked ? `${measure}, total` : measure}</span>
                <span className="font-semibold">{formatMoney(sums[hover!] ?? 0, { currency })}</span>
              </p>
              {details ? <div className="mt-1 border-t border-white/15 pt-1">{details(h.month)}</div> : null}
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}
