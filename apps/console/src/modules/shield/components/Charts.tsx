import { useEffect, useRef, useState } from 'react'
import type { Decision, Stats } from '@owletly/sdk/modules/shield'
import { cn } from '@owletly/ui'
import { DECISION, DECISIONS } from '../lib/labels'
import { count, pct } from '../lib/format'

export interface TrendPoint {
  label: string
  finished: number
  /** Refused + returned. */
  refused: number
  /** null when nothing finished that week. */
  rate: number | null
}

/** Weeks with fewer finished orders than this are drawn hollow: the rate is too noisy to read. */
export const SMALL_SAMPLE = 5

function useWidth(min = 280) {
  const ref = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(640)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => e && setWidth(Math.max(min, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [min])
  return [ref, width] as const
}

function niceTop(v: number): number {
  for (const t of [0.1, 0.2, 0.25, 0.4, 0.5, 0.6, 0.8, 1]) if (v <= t) return t
  return 1
}

/**
 * Weekly refusal rate (refused + returned ÷ finished) as one 2 px line in the shield mark colour. Weeks
 * with no finished order leave a gap; small weeks are hollow. Hover or focus a week for its counts; a table
 * view carries the same numbers.
 */
export function RefusalTrend({ points, prior }: { points: TrendPoint[]; prior?: number }) {
  const [wrap, width] = useWidth()
  const [hover, setHover] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  const height = 200
  const pad = { l: 40, r: 12, t: 14, b: 24 }
  const innerW = width - pad.l - pad.r
  const innerH = height - pad.t - pad.b
  const rates = points.map((p) => p.rate).filter((r): r is number => r !== null)
  const top = niceTop(Math.max(0.1, prior ?? 0, ...rates))
  const ticks = [0, top / 2, top]
  const step = points.length > 1 ? innerW / (points.length - 1) : 0
  const x = (i: number) => pad.l + i * step
  const y = (v: number) => pad.t + innerH - (v / top) * innerH
  // line segments break at weeks without data
  const segments: string[] = []
  let cur = ''
  points.forEach((p, i) => {
    if (p.rate === null) {
      if (cur) segments.push(cur)
      cur = ''
      return
    }
    cur += `${cur ? 'L' : 'M'}${x(i).toFixed(1)} ${y(p.rate).toFixed(1)}`
  })
  if (cur) segments.push(cur)
  const labelEvery = Math.max(1, Math.ceil(points.length / Math.max(2, Math.floor(innerW / 72))))
  // the latest week is always labelled; the regular tick just before it is dropped when they would touch
  const lastTick = points.length - 1
  const showTick = (i: number) => i === lastTick || (i % labelEvery === 0 && lastTick - i >= labelEvery)
  const last = [...points].reverse().find((p) => p.rate !== null)
  const lastIdx = last ? points.lastIndexOf(last) : -1
  const h = hover !== null ? points[hover] : undefined
  const totalFinished = points.reduce((n, p) => n + p.finished, 0)
  const totalRefused = points.reduce((n, p) => n + p.refused, 0)

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-fg-subtle">
        <span>
          {count(totalRefused)} of {count(totalFinished)} finished parcels came back over {points.length} weeks
          {prior !== undefined ? `; dashed level: your model's starting belief (${pct(prior, 0)})` : ''}
        </span>
        <button
          type="button"
          onClick={() => setTable((t) => !t)}
          aria-pressed={table}
          className="rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
        >
          {table ? 'Show chart' : 'Show as table'}
        </button>
      </div>
      {table ? (
        <div className="owletly-scroll relative max-h-72 overflow-auto rounded-md border border-line">
          <table className="w-full text-sm">
            <caption className="sr-only">Weekly refusal rate</caption>
            <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  Week
                </th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  Finished
                </th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  Came back
                </th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  Rate
                </th>
              </tr>
            </thead>
            <tbody>
              {[...points].reverse().map((p) => (
                <tr key={p.label} className="border-t border-line">
                  <th scope="row" className="px-3 py-1.5 text-left font-normal text-fg">
                    {p.label}
                  </th>
                  <td className="px-3 py-1.5 text-right tabular-nums">{p.finished}</td>
                  <td className="px-3 py-1.5 text-right tabular-nums">{p.refused}</td>
                  <td className="px-3 py-1.5 text-right tabular-nums">{p.rate === null ? '—' : pct(p.rate)}</td>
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
            aria-label={`Weekly refusal rate over ${points.length} weeks; latest ${last?.rate !== null && last ? pct(last.rate) : 'no data'}. Use “Show as table” for every week.`}
            className="block max-w-full overflow-visible"
            onPointerLeave={() => setHover(null)}
            onPointerMove={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              const px = ((e.clientX - r.left) / r.width) * width
              const i = step ? Math.round((px - pad.l) / step) : 0
              setHover(Math.max(0, Math.min(points.length - 1, i)))
            }}
          >
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke="var(--color-chart-grid)" strokeWidth={1} />
                <text x={pad.l - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-fg-subtle text-[11px] tabular-nums">
                  {pct(t, 0)}
                </text>
              </g>
            ))}
            {prior !== undefined && prior <= top ? (
              <g>
                <line x1={pad.l} x2={width - pad.r} y1={y(prior)} y2={y(prior)} stroke="var(--color-fg-faint)" strokeWidth={1} strokeDasharray="2 4" />
              </g>
            ) : null}
            {points.map((p, i) =>
              showTick(i) ? (
                <text
                  key={p.label}
                  x={x(i)}
                  y={height - 6}
                  textAnchor={i === 0 ? 'start' : i === points.length - 1 ? 'end' : 'middle'}
                  className="fill-fg-subtle text-[11px]"
                >
                  {p.label.split(' – ')[1] ?? p.label}
                </text>
              ) : null,
            )}
            {h ? <line x1={x(hover!)} x2={x(hover!)} y1={pad.t} y2={pad.t + innerH} stroke="var(--color-line-strong)" strokeWidth={1} /> : null}
            {segments.map((d, i) => (
              <path key={i} d={d} fill="none" stroke="var(--shield-mark)" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
            ))}
            {points.map((p, i) => {
              if (p.rate === null) return null
              const small = p.finished < SMALL_SAMPLE
              const emphasise = i === lastIdx || i === hover
              if (!emphasise && !small) return null
              return (
                <circle
                  key={p.label}
                  cx={x(i)}
                  cy={y(p.rate)}
                  r={4}
                  fill={small ? 'var(--color-surface)' : 'var(--shield-mark)'}
                  stroke={small ? 'var(--shield-mark)' : 'var(--color-surface)'}
                  strokeWidth={2}
                />
              )
            })}
            {last && last.rate !== null && hover === null ? (
              <text x={x(lastIdx)} y={y(last.rate) - 10} textAnchor="end" className="fill-fg text-[12px] font-medium tabular-nums">
                {pct(last.rate)}
              </text>
            ) : null}
          </svg>
          {h ? (
            <div
              className="pointer-events-none absolute z-10 min-w-36 rounded-md bg-inverse px-2.5 py-1.5 text-xs text-on-inverse shadow-popover"
              style={{ left: Math.min(Math.max(x(hover!) - 72, 0), width - 160), top: 0 }}
            >
              <div className="font-medium">{h.label}</div>
              <div className="tabular-nums opacity-85">{h.rate === null ? 'Nothing finished' : `${pct(h.rate)} came back (${h.refused} of ${h.finished})`}</div>
              {h.rate !== null && h.finished < SMALL_SAMPLE ? <div className="opacity-70">Few parcels: read with care</div> : null}
            </div>
          ) : null}
          <div className="sr-only" aria-live="polite">
            {h ? `${h.label}: ${h.rate === null ? 'nothing finished' : `${pct(h.rate)}, ${h.refused} of ${h.finished}`}` : ''}
          </div>
          {/* keyboard: step through weeks */}
          <div className="mt-1 flex justify-end">
            <label className="sr-only" htmlFor="trend-week">
              Week
            </label>
            <input
              id="trend-week"
              type="range"
              min={0}
              max={points.length - 1}
              value={hover ?? points.length - 1}
              onChange={(e) => setHover(Number(e.target.value))}
              onBlur={() => setHover(null)}
              className="sr-only focus:not-sr-only focus:w-full focus:accent-[var(--shield-ink)]"
              aria-valuetext={h ? `${h.label}: ${h.rate === null ? 'nothing finished' : pct(h.rate)}` : undefined}
            />
          </div>
        </div>
      )}
    </div>
  )
}

/**
 * Decision mix and calibration in one table-chart: per decision, its share of assessed orders (a bar in the
 * band's ordinal fill, count and percent printed), then what actually happened to the finished ones: the
 * refusal rate next to the model's average predicted probability.
 */
export function DecisionBands({ stats }: { stats: Stats }) {
  const total = Math.max(1, stats.assessed)
  const byBand = new Map(stats.bands.map((b) => [b.decision, b]))
  return (
    <>
      {/* phones: one block per decision, same numbers */}
      <ul className="flex flex-col gap-4 sm:hidden" aria-label="Decisions and what happened to the orders">
        {DECISIONS.map((d: Decision) => {
          const n = stats.decisions[d] ?? 0
          const share = n / total
          const band = byBand.get(d)
          const Icon = DECISION[d].icon
          return (
            <li key={d} className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2 text-sm">
                <span className="inline-flex items-center gap-1.5 font-medium text-fg">
                  <Icon className="size-3.5 text-fg-muted" aria-hidden="true" strokeWidth={1.75} />
                  {DECISION[d].label}
                </span>
                <span className="tabular-nums">
                  <span className="font-medium">{count(n)}</span> <span className="text-fg-subtle">{pct(share, 0)}</span>
                </span>
              </div>
              <div className="h-2.5">
                <div className="h-full rounded-r-[4px] bg-[var(--shield-mark)]" style={{ width: `${Math.max(share * 100, n ? 1 : 0)}%` }} />
              </div>
              <p className="text-xs text-fg-subtle">
                {band && band.finished
                  ? `${pct(band.refusal_rate, 0)} came back (${band.refused} of ${band.finished} finished); predicted ${pct(band.avg_probability, 0)}`
                  : 'None finished yet'}
              </p>
            </li>
          )
        })}
      </ul>
      <div className="owletly-scroll relative hidden overflow-x-auto sm:block">
        <table className="w-full min-w-[560px] text-sm">
          <caption className="sr-only">Decisions and what happened to the orders</caption>
          <thead className="text-xs text-fg-subtle">
            <tr className="border-b border-line">
              <th scope="col" className="w-36 py-2 pr-3 text-left font-medium">
                Decision
              </th>
              <th scope="col" className="py-2 pr-3 text-left font-medium">
                Share of assessed orders
              </th>
              <th scope="col" className="w-24 py-2 pr-3 text-right font-medium">
                Finished
              </th>
              <th scope="col" className="w-28 py-2 pr-3 text-right font-medium">
                Came back
              </th>
              <th scope="col" className="w-28 py-2 text-right font-medium">
                Predicted
              </th>
            </tr>
          </thead>
          <tbody>
            {DECISIONS.map((d: Decision) => {
              const n = stats.decisions[d] ?? 0
              const share = n / total
              const band = byBand.get(d)
              const Icon = DECISION[d].icon
              return (
                <tr key={d} className="border-b border-line last:border-0">
                  <th scope="row" className="py-2.5 pr-3 text-left font-normal">
                    <span className="inline-flex items-center gap-1.5 font-medium text-fg">
                      <Icon className="size-3.5 text-fg-muted" aria-hidden="true" strokeWidth={1.75} />
                      {DECISION[d].label}
                    </span>
                  </th>
                  <td className="py-2.5 pr-3">
                    <div className="flex items-center gap-2.5">
                      <div className="h-3 min-w-0 flex-1">
                        <div
                          className="h-full rounded-r-[4px] transition-[width] duration-500 ease-enter motion-reduce:transition-none"
                          style={{ width: `${Math.max(share * 100, n ? 1 : 0)}%`, background: 'var(--shield-mark)' }}
                        />
                      </div>
                      <span className="w-24 shrink-0 text-right tabular-nums text-fg">
                        <span className="font-medium">{count(n)}</span> <span className="text-fg-subtle">{pct(share, 0)}</span>
                      </span>
                    </div>
                  </td>
                  <td className="py-2.5 pr-3 text-right tabular-nums text-fg-muted">{band ? count(band.finished) : '0'}</td>
                  <td className={cn('py-2.5 pr-3 text-right tabular-nums', band && band.finished ? 'text-fg' : 'text-fg-faint')}>
                    {band && band.finished ? (
                      <>
                        <span className="font-medium">{pct(band.refusal_rate, 0)}</span> <span className="text-fg-subtle">({band.refused})</span>
                      </>
                    ) : (
                      '—'
                    )}
                  </td>
                  <td className="py-2.5 text-right tabular-nums text-fg-muted">{band && band.finished ? pct(band.avg_probability, 0) : '—'}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </>
  )
}
