import { useState, type FormEvent } from 'react'
import { CalendarRange } from 'lucide-react'
import { Button, Input, cn } from '@owletly/ui'
import { MAX_RANGE_DAYS, PRESETS, isDay, rangeDays, rangeLabel, type RangeState } from '../lib/range'
import { zonePlace } from '../../../lib/zone'

/**
 * Date range first, presets before a custom range (one row above everything it scopes). The range lives in the
 * URL so every tab shows the same slice.
 */
export function RangePicker({ state, className }: { state: RangeState; className?: string }) {
  const [custom, setCustom] = useState(state.preset === 'custom')
  const [from, setFrom] = useState(state.range.from)
  const [to, setTo] = useState(state.range.to)
  const invalid =
    !isDay(from) || !isDay(to) ? 'Pick both days.' : from > to ? 'The start must be on or before the end.' : to > state.today ? 'The end cannot be after today.' : rangeDays({ from, to }) > MAX_RANGE_DAYS ? `At most ${MAX_RANGE_DAYS} days.` : null

  const apply = (e: FormEvent) => {
    e.preventDefault()
    if (!invalid) state.setCustom({ from, to })
  }

  return (
    <div className={cn('flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2', className)}>
      <div role="group" aria-label="Date range" className="inline-flex rounded-md border border-line-strong bg-surface p-0.5 shadow-xs">
        {PRESETS.map((p) => {
          const on = !custom && state.preset === p.id
          return (
            <button
              key={p.id}
              type="button"
              aria-pressed={on}
              onClick={() => {
                setCustom(false)
                state.setPreset(p.id)
              }}
              className={cn(
                'h-7 rounded-[5px] px-2.5 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]',
                on ? 'bg-fg text-bg font-medium' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
              )}
            >
              {p.label}
            </button>
          )
        })}
        <button
          type="button"
          aria-pressed={custom || state.preset === 'custom'}
          aria-expanded={custom}
          onClick={() => {
            setFrom(state.range.from)
            setTo(state.range.to)
            setCustom((c) => !c)
          }}
          className={cn(
            'inline-flex h-7 items-center gap-1 rounded-[5px] px-2.5 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]',
            custom || state.preset === 'custom' ? 'bg-fg text-bg font-medium' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
          )}
        >
          <CalendarRange className="size-3.5" aria-hidden="true" />
          Custom
        </button>
      </div>
      {custom ? (
        <form onSubmit={apply} className="flex flex-wrap items-center gap-2" aria-label="Custom date range">
          <label className="sr-only" htmlFor="range-from">
            From
          </label>
          <Input id="range-from" type="date" size="sm" value={from} max={state.today} onChange={(e) => setFrom(e.target.value)} className="w-[9.5rem]" aria-invalid={Boolean(invalid)} />
          <span className="text-xs text-fg-subtle" aria-hidden="true">
            to
          </span>
          <label className="sr-only" htmlFor="range-to">
            To
          </label>
          <Input id="range-to" type="date" size="sm" value={to} max={state.today} onChange={(e) => setTo(e.target.value)} className="w-[9.5rem]" aria-invalid={Boolean(invalid)} />
          <Button type="submit" size="sm" variant="secondary" disabled={Boolean(invalid)}>
            Apply
          </Button>
          {invalid ? (
            <span className="text-xs text-down" role="status">
              {invalid}
            </span>
          ) : null}
        </form>
      ) : (
        <span className="text-sm text-fg-muted">
          {rangeLabel(state.range)}
          <span className="text-fg-subtle"> ({zonePlace(state.timeZone)})</span>
        </span>
      )}
    </div>
  )
}
