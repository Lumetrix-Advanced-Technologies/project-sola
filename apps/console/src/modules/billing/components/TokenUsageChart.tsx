import { useEffect, useMemo, useRef, useState } from 'react'
import { cn } from '@owletly/ui'
import { formatTokens, type DayBar } from '../lib/tokens'

/** The chart's fixed categorical order (design tokens, validated light and dark): colour follows the action, never its rank. */
const PALETTE = Array.from({ length: 8 }, (_, i) => `var(--color-chart-${i + 1})`)

/** "2026-12-09" → "9 Dec" (a calendar date, read as such). */
export function shortDate(key: string): string {
  const d = new Date(`${key}T12:00:00Z`)
  return Number.isNaN(d.getTime()) ? key : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' }).format(d)
}

/**
 * Tokens used per day, one stacked column per day and one segment per action. Each action keeps its colour by the
 * catalogue's action order (`order`), so a period with fewer actions never repaints the others; a ninth action and beyond
 * fold into "Other". A legend with each action's total, a hover readout per day and a table view (same numbers) keep
 * identity off colour alone.
 */
export function TokenUsageChart({ days, order, nameOf }: { days: DayBar[]; order: readonly string[]; nameOf: (code: string) => string }) {
  const wrap = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(640)
  const [hover, setHover] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  useEffect(() => {
    const el = wrap.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(([e]) => e && setWidth(Math.max(280, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [table])

  // actions present in the span, in catalogue order (unknown ones after), each with its fixed colour
  const series = useMemo(() => {
    const used = new Map<string, number>()
    for (const d of days) for (const p of d.parts) used.set(p.action, (used.get(p.action) ?? 0) + p.tokens)
    const rank = (code: string) => {
      const i = order.indexOf(code)
      return i < 0 ? order.length : i
    }
    const codes = [...used.keys()].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
    return codes.map((code) => {
      const i = rank(code)
      return { code, name: nameOf(code), total: used.get(code) ?? 0, color: i < PALETTE.length ? PALETTE[i]! : 'var(--color-fg-subtle)' }
    })
  }, [days, order, nameOf])
  const total = series.reduce((n, s) => n + s.total, 0)

  const height = 196
  const pad = { l: 44, r: 4, t: 8, b: 22 }
  const innerW = width - pad.l - pad.r
  const innerH = height - pad.t - pad.b
  const top = niceMax(Math.max(1, ...days.map((d) => d.total)))
  const ticks = [0, top / 2, top]
  const band = innerW / Math.max(days.length, 1)
  const colW = Math.max(3, Math.min(18, band - 4))
  const y = (v: number) => pad.t + innerH - (v / top) * innerH
  const labelEvery = Math.ceil(days.length / Math.max(2, Math.floor(innerW / 64)))
  const h = hover !== null ? days[hover] : undefined

  // a segment; the topmost of a column gets the 4 px rounded data end, the rest stay square
  const seg = (x: number, y0: number, y1: number, rounded: boolean) => {
    if (y0 - y1 <= 0) return ''
    if (!rounded) return `M${x},${y0}V${y1}H${x + colW}V${y0}Z`
    const r = Math.min(4, colW / 2, y0 - y1)
    return `M${x},${y0}V${y1 + r}Q${x},${y1} ${x + r},${y1}H${x + colW - r}Q${x + colW},${y1} ${x + colW},${y1 + r}V${y0}Z`
  }

  if (!total) {
    return <p className="rounded-md border border-dashed border-line px-4 py-8 text-center text-sm text-fg-muted">No tokens used in this period.</p>
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted" aria-label="Legend">
          {series.map((s) => (
            <li key={s.code} className="inline-flex items-center gap-1.5">
              <span className="size-2.5 rounded-[3px]" style={{ background: s.color }} aria-hidden="true" />
              {s.name} <span className="font-medium tabular-nums text-fg">{formatTokens(s.total)}</span>
            </li>
          ))}
        </ul>
        <button
          type="button"
          onClick={() => setTable((t) => !t)}
          aria-pressed={table}
          className="rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg"
        >
          {table ? 'Show chart' : 'Show as table'}
        </button>
      </div>
      {table ? (
        <div className="owletly-scroll relative max-h-72 overflow-auto rounded-md border border-line">
          <table className="w-full text-sm">
            <caption className="sr-only">Tokens used per day and action</caption>
            <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  Day
                </th>
                {series.map((s) => (
                  <th key={s.code} scope="col" className="px-3 py-1.5 text-right font-medium">
                    {s.name}
                  </th>
                ))}
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  Total
                </th>
              </tr>
            </thead>
            <tbody>
              {[...days].reverse().map((d) => (
                <tr key={d.date} className="border-t border-line">
                  <th scope="row" className="px-3 py-1.5 text-left font-normal text-fg">
                    {shortDate(d.date)}
                  </th>
                  {series.map((s) => (
                    <td key={s.code} className="px-3 py-1.5 text-right tabular-nums text-fg-muted">
                      {formatTokens(d.parts.find((p) => p.action === s.code)?.tokens ?? 0)}
                    </td>
                  ))}
                  <td className="px-3 py-1.5 text-right font-medium tabular-nums text-fg">{formatTokens(d.total)}</td>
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
            aria-label={`Tokens used per day over ${days.length} days: ${formatTokens(total)} in all. Use “Show as table” for every day.`}
            onPointerLeave={() => setHover(null)}
            className="block max-w-full overflow-visible"
          >
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke="var(--color-chart-grid)" strokeWidth={1} />
                <text x={pad.l - 6} y={y(t)} dy="0.32em" textAnchor="end" className="fill-fg-subtle text-[11px] tabular-nums">
                  {formatTokens(t)}
                </text>
              </g>
            ))}
            {days.map((d, i) => {
              const x0 = pad.l + i * band + (band - colW) / 2
              const parts = series.map((s) => ({ s, v: d.parts.find((p) => p.action === s.code)?.tokens ?? 0 })).filter((p) => p.v > 0)
              let acc = 0
              return (
                <g key={d.date} opacity={hover === null || hover === i ? 1 : 0.45}>
                  {parts.map((p, j) => {
                    const y0 = y(acc)
                    acc += p.v
                    // a 2 px surface gap between stacked segments (taken from the upper one)
                    const gap = j > 0 ? 2 : 0
                    return <path key={p.s.code} d={seg(x0, y0 - gap, y(acc), j === parts.length - 1)} fill={p.s.color} />
                  })}
                  {(i % labelEvery === 0 && days.length - 1 - i >= labelEvery / 2) || i === days.length - 1 ? (
                    <text x={pad.l + i * band + band / 2} y={height - 6} textAnchor="middle" className="fill-fg-subtle text-[11px]">
                      {shortDate(d.date)}
                    </text>
                  ) : null}
                  <rect
                    x={pad.l + i * band}
                    y={pad.t}
                    width={band}
                    height={innerH}
                    fill="transparent"
                    tabIndex={0}
                    aria-label={`${shortDate(d.date)}: ${formatTokens(d.total)} tokens${parts.length ? `, ${parts.map((p) => `${p.s.name} ${formatTokens(p.v)}`).join(', ')}` : ''}`}
                    onPointerEnter={() => setHover(i)}
                    onFocus={() => setHover(i)}
                    onBlur={() => setHover(null)}
                    className="outline-none focus-visible:stroke-focus focus-visible:stroke-2"
                  />
                </g>
              )
            })}
            <line x1={pad.l} x2={width - pad.r} y1={pad.t + innerH} y2={pad.t + innerH} stroke="var(--color-line-strong)" strokeWidth={1} />
          </svg>
          {h && hover !== null ? (
            <div
              className="pointer-events-none absolute top-0 z-10 w-52 rounded-md bg-inverse px-3 py-2 text-xs text-on-inverse shadow-popover"
              style={{ left: Math.min(Math.max(0, pad.l + hover * band + band / 2 - 104), width - 208) }}
              role="status"
            >
              <p className="mb-1 flex justify-between font-semibold">
                <span>{shortDate(h.date)}</span>
                <span className="tabular-nums">{formatTokens(h.total)}</span>
              </p>
              {series.map((s) => {
                const v = h.parts.find((p) => p.action === s.code)?.tokens ?? 0
                return (
                  <p key={s.code} className={cn('flex items-center justify-between gap-3', !v && 'opacity-60')}>
                    <span className="inline-flex items-center gap-1.5">
                      <span className="size-2 rounded-[2px]" style={{ background: s.color }} aria-hidden="true" />
                      {s.name}
                    </span>
                    <span className="tabular-nums">{formatTokens(v)}</span>
                  </p>
                )
              })}
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}

/** A round top for the axis: 1, 2 or 5 × a power of ten. */
function niceMax(v: number): number {
  const p = 10 ** Math.floor(Math.log10(v))
  for (const m of [1, 2, 5, 10]) if (m * p >= v) return m * p
  return 10 * p
}
