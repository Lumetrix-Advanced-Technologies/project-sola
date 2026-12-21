import { useEffect, useMemo, useRef, useState } from 'react'
import type { CheckoutStats, FunnelRow } from '@owletly/sdk/modules/checkout'
import { cn } from '@owletly/ui'
import { pct } from '../lib/labels'

/** "2026-11-27" (a day of the workspace's zone, `timezone`; a date-only key, so the zone it is shown in does not matter) → "27 Nov". */
export function shortDay(key: string): string {
  const d = new Date(`${key}T12:00:00+06:00`)
  return Number.isNaN(d.getTime()) ? key : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', timeZone: 'Asia/Dhaka' }).format(d)
}

/**
 * Issued → opened → ordered as three bars of one series (one hue, no legend: the labels say it all).
 * Step rates sit beside each bar so the drop-off reads without arithmetic.
 */
export function FunnelBars({ stats }: { stats: CheckoutStats }) {
  const f = stats.funnel
  const max = Math.max(f.issued, 1)
  const rows = [
    { label: 'Links sent', value: f.issued, note: null as string | null },
    { label: 'Opened', value: f.opened, note: f.issued ? `${pct(stats.rates.open_rate)} of sent` : null },
    { label: 'Ordered', value: f.submitted, note: f.opened ? `${pct(stats.rates.submit_rate)} of opened` : null },
  ]
  return (
    <div className="flex flex-col gap-3" role="list" aria-label="Checkout funnel">
      {rows.map((r) => (
        <div key={r.label} role="listitem" className="grid grid-cols-[84px_1fr] items-center gap-3 sm:grid-cols-[96px_1fr_120px]">
          <span className="text-sm text-fg-muted">{r.label}</span>
          <div className="flex min-w-0 items-center gap-2">
            <div className="h-5 min-w-1 rounded-r-[4px] bg-[var(--color-chart-1)] transition-[width] duration-500 ease-enter motion-reduce:transition-none" style={{ width: `${(r.value / max) * 100}%` }} />
            <span className="shrink-0 text-sm font-semibold tabular-nums text-fg">{r.value.toLocaleString('en-IN')}</span>
          </div>
          <span className="col-start-2 -mt-2 text-xs text-fg-subtle sm:col-start-3 sm:mt-0 sm:text-right">{r.note ?? ''}</span>
        </div>
      ))}
    </div>
  )
}

function niceMax(v: number): number {
  if (v <= 4) return 4
  const pow = 10 ** Math.floor(Math.log10(v))
  for (const m of [1, 2, 2.5, 5, 10]) if (m * pow >= v) return m * pow
  return 10 * pow
}

const SERIES = [
  { key: 'submitted', label: 'Orders placed', color: 'var(--color-chart-1)' },
  { key: 'issued', label: 'Links sent', color: 'var(--color-chart-2)' },
] as const

/**
 * Per workspace day: orders placed next to links sent (grouped columns, 2 px gap, 4 px rounded tops, square at
 * the baseline). Hover or focus a day for every count; a table view carries the same numbers.
 */
export function DailyChart({ rows }: { rows: FunnelRow[] }) {
  const wrap = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(640)
  const [hover, setHover] = useState<number | null>(null)
  const [table, setTable] = useState(false)
  useEffect(() => {
    const el = wrap.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => e && setWidth(Math.max(280, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const height = 184
  const pad = { l: 28, r: 4, t: 8, b: 22 }
  const innerW = width - pad.l - pad.r
  const innerH = height - pad.t - pad.b
  const top = niceMax(Math.max(1, ...rows.map((r) => Math.max(r.issued, r.submitted))))
  const ticks = [0, top / 2, top].map((t) => Math.round(t))
  const band = innerW / Math.max(rows.length, 1)
  const colW = Math.max(2, Math.min(12, (band - 6) / 2))
  const y = (v: number) => pad.t + innerH - (v / top) * innerH
  const labelEvery = Math.ceil(rows.length / Math.max(2, Math.floor(innerW / 64)))
  const totals = useMemo(() => ({ issued: rows.reduce((n, r) => n + r.issued, 0), submitted: rows.reduce((n, r) => n + r.submitted, 0) }), [rows])
  const h = hover !== null ? rows[hover] : undefined

  // Column path: 4 px rounded data-end, square at the baseline.
  const col = (x: number, v: number) => {
    if (v <= 0) return ''
    const y0 = pad.t + innerH
    const y1 = y(v)
    const r = Math.min(4, colW / 2, y0 - y1)
    return `M${x},${y0}V${y1 + r}Q${x},${y1} ${x + r},${y1}H${x + colW - r}Q${x + colW},${y1} ${x + colW},${y1 + r}V${y0}Z`
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-muted" aria-label="Legend">
          {SERIES.map((s) => (
            <li key={s.key} className="inline-flex items-center gap-1.5">
              <span className="size-2.5 rounded-[3px]" style={{ background: s.color }} aria-hidden="true" />
              {s.label} <span className="font-medium tabular-nums text-fg">{totals[s.key].toLocaleString('en-IN')}</span>
            </li>
          ))}
        </ul>
        <button type="button" onClick={() => setTable((t) => !t)} aria-pressed={table} className="rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
          {table ? 'Show chart' : 'Show as table'}
        </button>
      </div>
      {table ? (
        <div className="owletly-scroll relative max-h-72 overflow-auto rounded-md border border-line">
          <table className="w-full text-sm">
            <caption className="sr-only">Checkout links per day</caption>
            <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-3 py-1.5 text-left font-medium">Day</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Sent</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Opened</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Ordered</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Expired</th>
              </tr>
            </thead>
            <tbody>
              {[...rows].reverse().map((r) => (
                <tr key={r.key} className="border-t border-line">
                  <th scope="row" className="px-3 py-1.5 text-left font-normal text-fg">{shortDay(r.key)}</th>
                  <td className="px-3 py-1.5 text-right tabular-nums">{r.issued}</td>
                  <td className="px-3 py-1.5 text-right tabular-nums">{r.opened}</td>
                  <td className="px-3 py-1.5 text-right tabular-nums">{r.submitted}</td>
                  <td className="px-3 py-1.5 text-right tabular-nums text-fg-muted">{r.expired}</td>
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
            aria-label={`Per day over ${rows.length} days: ${totals.issued} links sent, ${totals.submitted} orders placed. Use “Show as table” for every day.`}
            onPointerLeave={() => setHover(null)}
            className="block max-w-full overflow-visible"
          >
            {ticks.map((t) => (
              <g key={t}>
                <line x1={pad.l} x2={width - pad.r} y1={y(t)} y2={y(t)} stroke="var(--color-chart-grid)" strokeWidth={1} />
                <text x={pad.l - 6} y={y(t)} dy="0.32em" textAnchor="end" className="fill-fg-subtle text-[11px] tabular-nums">
                  {t}
                </text>
              </g>
            ))}
            {rows.map((r, i) => {
              const x0 = pad.l + i * band + (band - colW * 2 - 2) / 2
              return (
                <g key={r.key} opacity={hover === null || hover === i ? 1 : 0.45}>
                  <path d={col(x0, r.submitted)} fill={SERIES[0].color} />
                  <path d={col(x0 + colW + 2, r.issued)} fill={SERIES[1].color} />
                  {(i % labelEvery === 0 && rows.length - 1 - i >= labelEvery / 2) || i === rows.length - 1 ? (
                    <text x={pad.l + i * band + band / 2} y={height - 6} textAnchor="middle" className="fill-fg-subtle text-[11px]">
                      {shortDay(r.key)}
                    </text>
                  ) : null}
                  {/* hit area: the whole day band, larger than the marks */}
                  <rect
                    x={pad.l + i * band}
                    y={pad.t}
                    width={band}
                    height={innerH}
                    fill="transparent"
                    tabIndex={0}
                    aria-label={`${shortDay(r.key)}: ${r.issued} sent, ${r.opened} opened, ${r.submitted} ordered`}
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
              className="pointer-events-none absolute top-0 z-10 w-44 rounded-md bg-inverse px-3 py-2 text-xs text-on-inverse shadow-popover"
              style={{ left: Math.min(Math.max(0, pad.l + hover * band + band / 2 - 88), width - 176) }}
              role="status"
            >
              <p className="mb-1 font-semibold">{shortDay(h.key)}</p>
              {[
                ['Links sent', h.issued, SERIES[1].color],
                ['Opened', h.opened, null],
                ['Orders placed', h.submitted, SERIES[0].color],
                ['Expired unused', h.expired, null],
              ].map(([label, v, c]) => (
                <p key={label as string} className="flex items-center justify-between gap-3">
                  <span className="inline-flex items-center gap-1.5 opacity-80">
                    {c ? <span className="size-2 rounded-[2px]" style={{ background: c as string }} aria-hidden="true" /> : <span className="size-2" aria-hidden="true" />}
                    {label}
                  </span>
                  <span className={cn('tabular-nums', c && 'font-semibold')}>{v as number}</span>
                </p>
              ))}
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}

/** Channel breakdown as a table with an inline conversion meter (one hue; the number is always printed). */
export function ChannelTable({ rows, label }: { rows: FunnelRow[]; label: (key: string) => string }) {
  const sorted = [...rows].sort((a, b) => b.issued - a.issued)
  if (sorted.length === 0) return <p className="text-sm text-fg-subtle">No links in this period.</p>
  return (
    <table className="w-full text-sm">
      <caption className="sr-only">Checkout links by channel</caption>
      <thead className="text-xs text-fg-subtle">
        <tr className="border-b border-line">
          <th scope="col" className="py-2 pr-3 text-left font-medium">Channel</th>
          <th scope="col" className="px-2 py-2 text-right font-medium">Sent</th>
          <th scope="col" className="hidden px-2 py-2 text-right font-medium sm:table-cell">Opened</th>
          <th scope="col" className="px-2 py-2 text-right font-medium">Ordered</th>
          <th scope="col" className="py-2 pl-3 text-left font-medium">Conversion</th>
        </tr>
      </thead>
      <tbody>
        {sorted.map((r) => {
          const conv = r.issued ? r.submitted / r.issued : null
          return (
            <tr key={r.key} className="border-b border-line last:border-0">
              <th scope="row" className="py-2 pr-3 text-left font-normal text-fg">{label(r.key)}</th>
              <td className="px-2 py-2 text-right tabular-nums">{r.issued}</td>
              <td className="hidden px-2 py-2 text-right tabular-nums sm:table-cell">{r.opened}</td>
              <td className="px-2 py-2 text-right tabular-nums">{r.submitted}</td>
              <td className="py-2 pl-3">
                <span className="flex items-center gap-2">
                  <span className="relative h-1.5 w-16 overflow-hidden rounded-full bg-fg/8" aria-hidden="true">
                    <span className="absolute inset-y-0 left-0 rounded-full bg-[var(--color-chart-1)]" style={{ width: `${(conv ?? 0) * 100}%` }} />
                  </span>
                  <span className="tabular-nums text-fg">{pct(conv)}</span>
                </span>
              </td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
