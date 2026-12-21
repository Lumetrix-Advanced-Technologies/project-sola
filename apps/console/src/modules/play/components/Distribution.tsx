import { useState } from 'react'
import type { DistributionRow } from '@owletly/sdk/modules/play'
import { Money, cn } from '@owletly/ui'
import { bp } from '../lib/format'
import { PrizeTypeLabel } from './bits'

function niceMax(v: number): number {
  const steps = [1000, 2000, 2500, 4000, 5000, 6000, 8000, 10000]
  return steps.find((s) => s >= v) ?? 10000
}

/**
 * Award distribution, configured vs what happened, one row per prize: a thin bar for the share of plays it actually
 * came up in (text-safe gold) and an ink tick for its configured chance. Every value is also printed in the row, so
 * the chart is its own table view and nothing depends on colour or hover.
 */
export function Distribution({ rows, plays, currency }: { rows: DistributionRow[]; plays: number; currency: string }) {
  const [hover, setHover] = useState<string | null>(null)
  const max = niceMax(Math.max(1, ...rows.map((r) => Math.max(r.actual_bp, r.configured_bp))) * 1.08)
  const ticks = [0, max / 2, max]
  return (
    <div className="@container flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-muted" aria-hidden="true">
        <span className="inline-flex items-center gap-1.5">
          <span className="h-1.5 w-5 rounded-full bg-[var(--play-ink)]" />
          Share of plays won
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-3 w-0.5 rounded-full bg-fg" />
          Configured chance
        </span>
      </div>
      <div role="table" aria-label="Award distribution: configured chance vs actual share of plays" className="text-sm">
        <div role="row" className="hidden grid-cols-[minmax(0,1.3fr)_minmax(120px,2fr)_64px_72px_56px_64px] items-end gap-x-3 border-b border-line pb-1.5 text-xs text-fg-subtle @lg:grid">
          <span role="columnheader">Prize</span>
          <span role="columnheader" className="relative flex justify-between tabular-nums">
            {ticks.map((t) => (
              <span key={t}>{bp(t, 0)}</span>
            ))}
          </span>
          <span role="columnheader" className="text-right">
            Won
          </span>
          <span role="columnheader" className="text-right">
            Configured
          </span>
          <span role="columnheader" className="text-right">
            Draws
          </span>
          <span role="columnheader" className="text-right">
            Left
          </span>
        </div>
        {rows.map((r) => {
          const actual = Math.min(1, r.actual_bp / max)
          const configured = Math.min(1, r.configured_bp / max)
          const gap = r.actual_bp - r.configured_bp
          return (
            <div
              key={r.prize_id}
              role="row"
              tabIndex={0}
              onMouseEnter={() => setHover(r.prize_id)}
              onMouseLeave={() => setHover(null)}
              onFocus={() => setHover(r.prize_id)}
              onBlur={() => setHover(null)}
              className={cn(
                'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 border-b border-line py-2.5 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--play-ink)] @lg:grid-cols-[minmax(0,1.3fr)_minmax(120px,2fr)_64px_72px_56px_64px]',
                !r.active && 'opacity-60',
              )}
            >
              <div role="cell" className="flex min-w-0 flex-col">
                <span className="truncate font-medium text-fg">
                  {r.label}
                  {!r.active ? <span className="ml-1.5 text-xs font-normal text-fg-subtle">off</span> : null}
                </span>
                <PrizeTypeLabel type={r.type} className="truncate" />
              </div>
              <div role="cell" className="relative order-last col-span-2 h-6 @lg:order-none @lg:col-span-1">
                {/* recessive grid: the half and full marks */}
                <span aria-hidden="true" className="absolute inset-y-0 left-1/2 w-px bg-line" />
                <span aria-hidden="true" className="absolute inset-y-1 left-0 w-px bg-line-strong" />
                <span
                  aria-hidden="true"
                  className="absolute left-0 top-1/2 h-2 -translate-y-1/2 rounded-r-[4px] bg-[var(--play-ink)] transition-[width] duration-500 motion-reduce:transition-none"
                  style={{ width: `${actual * 100}%` }}
                />
                <span
                  aria-hidden="true"
                  className="absolute top-0 h-6 w-0.5 -translate-x-1/2 rounded-full bg-fg ring-2 ring-surface"
                  style={{ left: `${configured * 100}%` }}
                />
                {hover === r.prize_id ? (
                  <span className="pointer-events-none absolute bottom-full left-0 z-10 mb-1 whitespace-nowrap rounded-md bg-inverse px-2 py-1 text-xs text-on-inverse shadow-popover">
                    Won in {bp(r.actual_bp)} of {plays} plays, configured {bp(r.configured_bp)}
                    {plays > 0 ? `, ${gap >= 0 ? '+' : ''}${bp(gap)}` : ''}
                    {r.expected_cost_minor ? (
                      <>
                        , <Money minor={r.expected_cost_minor} currency={currency} fraction="auto" /> each
                      </>
                    ) : null}
                  </span>
                ) : null}
              </div>
              <span role="cell" className="text-right font-medium tabular-nums text-fg">
                <span className="@lg:hidden text-xs font-normal text-fg-subtle">won </span>
                {bp(r.actual_bp)}
              </span>
              <span role="cell" className="hidden text-right tabular-nums text-fg-muted @lg:block">
                {bp(r.configured_bp)}
              </span>
              <span role="cell" className="hidden text-right tabular-nums text-fg-muted @lg:block">
                {r.draws}
              </span>
              <span role="cell" className="hidden text-right tabular-nums text-fg-muted @lg:block">
                {r.max_awards === null ? 'No limit' : (r.remaining ?? 0)}
              </span>
              <span className="col-span-2 -mt-1 text-xs text-fg-subtle @lg:hidden">
                Configured {bp(r.configured_bp)}, {r.draws} draws, {r.max_awards === null ? 'no limit' : `${r.remaining ?? 0} left`}
              </span>
            </div>
          )
        })}
      </div>
    </div>
  )
}
