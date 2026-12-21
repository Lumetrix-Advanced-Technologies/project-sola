import { useMemo, useRef, useState, type ReactNode } from 'react'
import { Tooltip, cn, formatDateTime } from '@owletly/ui'
import type { PriceEventKind } from '@owletly/sdk/modules/stock'
import { EVENT_KIND } from '../lib/labels'
import { monthShort, normalizeMonths } from '../lib/season'
import { addDays, dhakaDate, dhakaDayStart, monthStart } from '../lib/dates'

export interface TimelineBar {
  id: string
  label: ReactNode
  /** Secondary line under the label (scope, discount). */
  sub?: ReactNode
  kind: PriceEventKind
  start: string
  end: string
  /** Tooltip body. */
  detail?: ReactNode
  /** Dimmed (e.g. outranked by a higher-priority event). */
  muted?: boolean
  onSelect?: () => void
}

export interface YearTimelineProps {
  bars: TimelineBar[]
  /** First Dhaka day shown ("YYYY-MM-01"). Default: first of the current month. */
  from?: string
  months?: number
  /** Draw the product's season as a band row on top. */
  seasonMonths?: number[] | null
  seasonLabel?: ReactNode
  /** The date being previewed (product editor), drawn as a cursor. */
  previewDate?: string | null
  /** Clicking the plot picks a date (product editor's quote preview). */
  onPickDate?: (date: string) => void
  now?: Date
  emptyHint?: ReactNode
  className?: string
}

/** Fraction of the window [from, to) at an instant. */
function frac(t: number, t0: number, t1: number) {
  return Math.min(1, Math.max(0, (t - t0) / (t1 - t0)))
}

/**
 * A rolling year as a Gantt: month columns with hairline gridlines, one row per price event, bars coloured by
 * kind (legend above; the row label is the direct label), today as an ink hairline. With `onPickDate` the plot is a
 * scrubber: hover shows the date under the pointer, click previews it.
 */
export function YearTimeline({ bars, from, months = 12, seasonMonths, seasonLabel, previewDate, onPickDate, now = new Date(), emptyHint, className }: YearTimelineProps) {
  const start = from ?? monthStart(now)
  const end = monthStart(dhakaDayStart(start), months)
  const t0 = dhakaDayStart(start).getTime()
  const t1 = dhakaDayStart(end).getTime()
  const plotRef = useRef<HTMLDivElement>(null)
  const [hover, setHover] = useState<{ x: number; date: string } | null>(null)

  const columns = useMemo(() => {
    const out: Array<{ key: string; label: string; year: number; left: number; width: number; month: number }> = []
    for (let i = 0; i < months; i++) {
      const a = monthStart(dhakaDayStart(start), i)
      const b = monthStart(dhakaDayStart(start), i + 1)
      const [y, m] = a.split('-').map(Number) as [number, number]
      const left = frac(dhakaDayStart(a).getTime(), t0, t1)
      const right = frac(dhakaDayStart(b).getTime(), t0, t1)
      out.push({ key: a, label: monthShort(m), year: y, left, width: right - left, month: m })
    }
    return out
  }, [start, months, t0, t1])

  const season = normalizeMonths(seasonMonths)
  const seasonSet = new Set(season)
  const todayX = frac(now.getTime(), t0, t1)
  const showToday = now.getTime() >= t0 && now.getTime() < t1
  const previewX = previewDate ? frac(dhakaDayStart(previewDate).getTime() + 12 * 3600_000, t0, t1) : null
  const kinds = [...new Set(bars.map((b) => b.kind))]

  function dateAt(e: { clientX: number }) {
    const el = plotRef.current
    if (!el) return null
    const r = el.getBoundingClientRect()
    const x = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width))
    return { x, date: dhakaDate(t0 + x * (t1 - t0)) }
  }

  const gridlines = (
    <div aria-hidden="true" className="pointer-events-none absolute inset-0">
      {columns.map((c, i) =>
        i === 0 ? null : <span key={c.key} className="absolute inset-y-0 w-px bg-[var(--color-chart-grid)]" style={{ left: `${c.left * 100}%` }} />,
      )}
    </div>
  )

  const rowLabel = 'min-w-0 py-0.5 pr-3'

  return (
    <div className={cn('flex flex-col gap-3', className)}>
      {kinds.length > 1 || seasonMonths ? (
        <ul className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-muted" aria-label="Legend">
          {seasonMonths ? (
            <li className="flex items-center gap-1.5">
              <span aria-hidden="true" className="h-2.5 w-4 rounded-[3px] bg-fg/15" />
              Product in season
            </li>
          ) : null}
          {(['festival', 'flash', 'season'] as const)
            .filter((k) => kinds.includes(k))
            .map((k) => (
              <li key={k} className="flex items-center gap-1.5">
                <span aria-hidden="true" className="h-2.5 w-4 rounded-[3px]" style={{ background: EVENT_KIND[k].series }} />
                {EVENT_KIND[k].label}
              </li>
            ))}
        </ul>
      ) : null}

      <div className="grid grid-cols-[minmax(96px,30%)_1fr] sm:grid-cols-[minmax(160px,24%)_1fr]">
        {/* month header */}
        <div />
        {/* two bands: the "Today" flag on top, month labels underneath, so they never collide */}
        <div className="relative h-10 border-b border-line">
          {columns.map((c, i) => (
            <span
              key={c.key}
              className={cn('absolute bottom-1 truncate pl-1 text-2xs tabular-nums text-fg-subtle', i % 2 === 1 && 'max-sm:hidden')}
              style={{ left: `${c.left * 100}%`, width: `${c.width * 100}%` }}
            >
              {c.label}
              {i === 0 || c.month === 1 ? <span className="ml-0.5 text-fg-faint">{String(c.year).slice(2)}</span> : null}
            </span>
          ))}
        </div>

        {/* plot rows share one positioned column so the cursor, today line and gridlines span them all */}
        <div className="flex flex-col">
          {seasonMonths ? (
            <div className={cn(rowLabel, 'flex h-10 flex-col justify-center text-sm')}>
              <span className="truncate font-medium text-fg">{seasonLabel ?? 'Season'}</span>
            </div>
          ) : null}
          {bars.map((b) => (
            <div key={b.id} className={cn(rowLabel, 'flex h-10 flex-col justify-center')}>
              <span className={cn('truncate text-sm', b.muted ? 'text-fg-subtle' : 'font-medium text-fg')}>{b.label}</span>
              {b.sub ? <span className="truncate text-2xs text-fg-subtle">{b.sub}</span> : null}
            </div>
          ))}
        </div>
        <div
          ref={plotRef}
          className={cn('relative', onPickDate && 'cursor-crosshair')}
          onPointerMove={onPickDate ? (e) => setHover(dateAt(e)) : undefined}
          onPointerLeave={onPickDate ? () => setHover(null) : undefined}
          onClick={
            onPickDate
              ? (e) => {
                  const d = dateAt(e)
                  if (d) onPickDate(d.date)
                }
              : undefined
          }
        >
          {gridlines}
          {seasonMonths ? (
            <div className="relative h-10 border-b border-line/60" aria-label={`Season row`}>
              {columns.map((c) =>
                seasonSet.has(c.month) ? (
                  <span
                    key={c.key}
                    className="absolute top-1/2 h-4 -translate-y-1/2 bg-fg/15"
                    style={{ left: `calc(${c.left * 100}% + 1px)`, width: `calc(${c.width * 100}% - 2px)` }}
                  />
                ) : null,
              )}
            </div>
          ) : null}
          {bars.map((b) => {
            const bs = new Date(b.start).getTime()
            const be = new Date(b.end).getTime()
            const left = frac(bs, t0, t1)
            const right = frac(be, t0, t1)
            const visible = be > t0 && bs < t1
            const width = Math.max(right - left, 0.006)
            const range = `${formatDateTime(b.start, 'date')} to ${formatDateTime(new Date(be - 1), 'date')}`
            return (
              <div key={b.id} className="relative h-10 border-b border-line/60 last:border-0">
                {visible ? (
                  <Tooltip
                    content={
                      <span className="flex flex-col gap-0.5">
                        <span className="font-medium">{b.label}</span>
                        <span>{range} (Dhaka)</span>
                        {b.detail}
                      </span>
                    }
                  >
                    <button
                      type="button"
                      onClick={(e) => {
                        if (b.onSelect) {
                          e.stopPropagation()
                          b.onSelect()
                        }
                      }}
                      aria-label={`${typeof b.label === 'string' ? b.label : EVENT_KIND[b.kind].label}: ${range}`}
                      className={cn(
                        'absolute top-1/2 h-3.5 -translate-y-1/2 rounded-[4px] outline-none transition-[filter,opacity] duration-150',
                        'hover:brightness-110 focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)] focus-visible:ring-offset-2 focus-visible:ring-offset-surface',
                        b.muted && 'opacity-40',
                        !b.onSelect && !onPickDate && 'cursor-default',
                        bs < t0 && 'rounded-l-none',
                        be > t1 && 'rounded-r-none',
                      )}
                      style={{ left: `${left * 100}%`, width: `max(${width * 100}%, 6px)`, background: EVENT_KIND[b.kind].series }}
                    />
                  </Tooltip>
                ) : (
                  <span className="absolute inset-y-0 left-1 flex items-center text-2xs text-fg-faint">
                    {be <= t0 ? 'Ended' : `Starts ${formatDateTime(b.start, 'date')}`}
                  </span>
                )}
              </div>
            )
          })}
          {bars.length === 0 && !seasonMonths ? <div className="flex h-16 items-center px-3 text-sm text-fg-subtle">{emptyHint ?? 'No price events in this window.'}</div> : null}

          {showToday ? (
            <div aria-hidden="true" className="pointer-events-none absolute -top-10 bottom-0 z-[1]" style={{ left: `${todayX * 100}%` }}>
              <span className="absolute bottom-0 top-1 w-px bg-fg" />
              <span className={cn('absolute top-0.5 whitespace-nowrap rounded-xs bg-fg px-1 text-2xs font-medium text-bg', todayX > 0.85 ? 'right-1' : 'left-1')}>Today</span>
            </div>
          ) : null}
          {previewX !== null && previewDate && previewDate !== dhakaDate(now) ? (
            <div aria-hidden="true" className="pointer-events-none absolute inset-y-0 z-[1]" style={{ left: `${previewX * 100}%` }}>
              <span className="absolute inset-y-0 w-0.5 -translate-x-1/2 bg-[var(--stock-ink)]" />
            </div>
          ) : null}
          {hover ? (
            <div aria-hidden="true" className="pointer-events-none absolute inset-y-0 z-[2]" style={{ left: `${hover.x * 100}%` }}>
              <span className="absolute inset-y-0 w-px bg-line-strong" />
              <span
                className={cn(
                  'absolute bottom-1 whitespace-nowrap rounded-md bg-inverse px-1.5 py-0.5 text-2xs text-on-inverse shadow-popover',
                  hover.x > 0.7 ? 'right-1.5' : 'left-1.5',
                )}
              >
                {formatDateTime(dhakaDayStart(hover.date), 'date')}
              </span>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  )
}

/** The window that starts at the first of this month (Dhaka). */
export function rollingYear(now = new Date()): { from: string; to: string } {
  const from = monthStart(now)
  return { from, to: addDays(monthStart(now, 12), -1) }
}
