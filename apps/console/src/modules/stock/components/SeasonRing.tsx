import { useId, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import { cn } from '@owletly/ui'
import { formatSeason, monthLong, monthShort, normalizeMonths, seasonRuns } from '../lib/season'

/*
 * The year as a dial: January starts at twelve o'clock and months run clockwise, so a winter season (Nov–Feb)
 * sits over the top as ONE unbroken arc — wrap-around is visible rather than explained. The track carries 12
 * hit areas (one per month); filled runs are drawn as continuous arcs on top of it.
 */

const TAU = Math.PI * 2

function polar(cx: number, cy: number, r: number, deg: number): [number, number] {
  const a = (deg / 360) * TAU
  return [cx + r * Math.sin(a), cy - r * Math.cos(a)]
}

/** Annular sector from a0 to a1 (degrees clockwise from 12 o'clock), a1 may exceed 360. */
function sector(cx: number, cy: number, r0: number, r1: number, a0: number, a1: number): string {
  const large = a1 - a0 > 180 ? 1 : 0
  const [x0, y0] = polar(cx, cy, r1, a0)
  const [x1, y1] = polar(cx, cy, r1, a1)
  const [x2, y2] = polar(cx, cy, r0, a1)
  const [x3, y3] = polar(cx, cy, r0, a0)
  const f = (n: number) => n.toFixed(2)
  return `M${f(x0)} ${f(y0)}A${r1} ${r1} 0 ${large} 1 ${f(x1)} ${f(y1)}L${f(x2)} ${f(y2)}A${r0} ${r0} 0 ${large} 0 ${f(x3)} ${f(y3)}Z`
}

function runArcs(months: number[]): Array<[number, number]> {
  return seasonRuns(months).map(([a, b]) => {
    const start = (a - 1) * 30
    let end = b * 30
    if (end <= start) end += 360
    return [start, end]
  })
}

export interface SeasonRingProps {
  value: number[]
  onChange?: (months: number[]) => void
  /** Current Dhaka month, marked on the rim. */
  nowMonth?: number
  disabled?: boolean
  size?: number
  className?: string
  'aria-describedby'?: string
}

/** Interactive season picker: click or drag across months, or arrow keys + Space. */
export function SeasonRing({ value, onChange, nowMonth, disabled, size = 240, className, ...rest }: SeasonRingProps) {
  const months = normalizeMonths(value)
  const set = new Set(months)
  const [focus, setFocus] = useState<number>(() => months[0] ?? nowMonth ?? 1)
  const [focusVisible, setFocusVisible] = useState(false)
  // a drag paints into its own working set, so fast moves between renders never drop a month
  const paint = useRef<{ on: boolean; seen: Set<number>; next: Set<number> } | null>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const labelId = useId()
  const interactive = Boolean(onChange) && !disabled

  const cx = 120
  const cy = 120
  const r0 = 70
  const r1 = 98
  const runs = runArcs(months)
  const summary = formatSeason(months)

  function apply(m: number, on: boolean, base: Set<number> = new Set(set)) {
    if (!onChange) return
    if (on) base.add(m)
    else base.delete(m)
    onChange(normalizeMonths([...base]))
  }

  function monthAt(e: PointerEvent<SVGSVGElement>): number | null {
    const svg = svgRef.current
    if (!svg) return null
    const r = svg.getBoundingClientRect()
    const x = ((e.clientX - r.left) / r.width) * 240 - cx
    const y = ((e.clientY - r.top) / r.height) * 240 - cy
    const dist = Math.hypot(x, y)
    if (dist < r0 - 14 || dist > r1 + 22) return null
    let deg = (Math.atan2(x, -y) * 360) / TAU
    if (deg < 0) deg += 360
    return Math.min(12, Math.floor(deg / 30) + 1)
  }

  function onPointerDown(e: PointerEvent<SVGSVGElement>) {
    if (!interactive) return
    const m = monthAt(e)
    if (m === null) return
    e.preventDefault()
    const on = !set.has(m)
    const next = new Set(set)
    paint.current = { on, seen: new Set([m]), next }
    setFocus(m)
    setFocusVisible(false)
    apply(m, on, next)
    svgRef.current?.setPointerCapture?.(e.pointerId)
  }

  function onPointerMove(e: PointerEvent<SVGSVGElement>) {
    const p = paint.current
    if (!p) return
    const m = monthAt(e)
    if (m === null || p.seen.has(m)) return
    p.seen.add(m)
    if (p.next.has(m) !== p.on) apply(m, p.on, p.next)
  }

  function endPaint() {
    paint.current = null
  }

  function onKeyDown(e: KeyboardEvent<SVGElement>) {
    if (!interactive) return
    let next: number | null = null
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') next = (focus % 12) + 1
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') next = ((focus + 10) % 12) + 1
    else if (e.key === 'Home') next = 1
    else if (e.key === 'End') next = 12
    else if (e.key === ' ' || e.key === 'Enter') {
      e.preventDefault()
      apply(focus, !set.has(focus))
      return
    }
    if (next === null) return
    e.preventDefault()
    setFocus(next)
    setFocusVisible(true)
    svgRef.current?.querySelector<SVGElement>(`[data-month="${next}"]`)?.focus()
  }

  return (
    <div className={cn('relative inline-flex select-none', className)} style={{ width: size, maxWidth: '100%' }}>
      <svg
        ref={svgRef}
        viewBox="0 0 240 240"
        width="100%"
        role="group"
        aria-labelledby={labelId}
        aria-describedby={rest['aria-describedby']}
        className={cn('overflow-visible', interactive ? 'cursor-pointer' : '', disabled && 'opacity-60')}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endPaint}
        onPointerCancel={endPaint}
        onLostPointerCapture={endPaint}
      >
        <title id={labelId}>{`Season months${summary ? `: in season ${summary}` : ': none selected'}`}</title>
        {/* track: one quiet segment per month, 2 px surface gap between them */}
        {Array.from({ length: 12 }, (_, i) => {
          const m = i + 1
          const on = set.has(m)
          return (
            <path
              key={m}
              data-month={m}
              d={sector(cx, cy, r0, r1, i * 30 + 0.9, (i + 1) * 30 - 0.9)}
              role={interactive ? 'checkbox' : undefined}
              aria-checked={interactive ? on : undefined}
              aria-label={interactive ? `${monthLong(m)}${on ? ', in season' : ''}` : undefined}
              tabIndex={interactive ? (m === focus ? 0 : -1) : undefined}
              onKeyDown={onKeyDown}
              onFocus={() => {
                setFocus(m)
              }}
              onKeyUp={() => setFocusVisible(true)}
              onBlur={() => setFocusVisible(false)}
              className="fill-surface-2 stroke-line outline-none [touch-action:none]"
              strokeWidth={1}
            />
          )
        })}
        {/* in-season runs: continuous arcs, a wrap-around season stays whole across Dec → Jan */}
        {runs.map(([a0, a1]) => (
          <path
            key={`${a0}-${a1}`}
            d={a1 - a0 >= 360 ? sector(cx, cy, r0 + 3, r1 - 3, 0, 359.99) : sector(cx, cy, r0 + 3, r1 - 3, a0 + 1.6, a1 - 1.6)}
            fill="var(--stock-season)"
            className="pointer-events-none transition-[d] duration-200"
          />
        ))}
        {/* hairline month ticks inside runs keep months countable */}
        {months.map((m) =>
          set.has((m % 12) + 1) && months.length < 12 ? (
            <line
              key={`t${m}`}
              x1={polar(cx, cy, r0 + 3, m * 30)[0]}
              y1={polar(cx, cy, r0 + 3, m * 30)[1]}
              x2={polar(cx, cy, r1 - 3, m * 30)[0]}
              y2={polar(cx, cy, r1 - 3, m * 30)[1]}
              stroke="var(--color-surface)"
              strokeOpacity={0.55}
              strokeWidth={1}
              className="pointer-events-none"
            />
          ) : null,
        )}
        {/* focus ring for the keyboard-focused month */}
        {interactive && focusVisible ? (
          <path
            d={sector(cx, cy, r0 - 3, r1 + 3, (focus - 1) * 30 + 0.5, focus * 30 - 0.5)}
            fill="none"
            stroke="var(--stock-ink)"
            strokeWidth={2}
            className="pointer-events-none"
          />
        ) : null}
        {/* month labels in text tokens (never the series colour) */}
        {Array.from({ length: 12 }, (_, i) => {
          const m = i + 1
          const [x, y] = polar(cx, cy, r1 + 13, i * 30 + 15)
          const isNow = m === nowMonth
          return (
            <text
              key={`l${m}`}
              x={x}
              y={y}
              textAnchor="middle"
              dominantBaseline="central"
              aria-hidden="true"
              className={cn('pointer-events-none fill-fg-subtle text-[10.5px]', set.has(m) && 'fill-fg', isNow && 'fill-fg font-semibold')}
            >
              {monthShort(m)}
            </text>
          )
        })}
        {nowMonth ? (
          <circle
            cx={polar(cx, cy, r0 - 9, (nowMonth - 1) * 30 + 15)[0]}
            cy={polar(cx, cy, r0 - 9, (nowMonth - 1) * 30 + 15)[1]}
            r={3.5}
            className="pointer-events-none fill-fg"
          >
            <title>{`Now: ${monthLong(nowMonth)}`}</title>
          </circle>
        ) : null}
      </svg>
      <div aria-hidden="true" className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-[23%] text-center">
        <span className={cn('font-display font-semibold leading-tight text-fg', summary.length > 12 ? 'text-sm' : 'whitespace-nowrap text-lg')}>{summary || 'No months'}</span>
        <span className="mt-0.5 text-2xs text-fg-subtle">{months.length === 12 ? 'every month' : months.length ? `${months.length} ${months.length === 1 ? 'month' : 'months'} in season` : 'Pick months'}</span>
      </div>
    </div>
  )
}

/** 16–24 px read-only glyph of the same dial, for catalog cards and tables. */
export function SeasonGlyph({ months, nowMonth, size = 18, className }: { months: number[]; nowMonth?: number; size?: number; className?: string }) {
  const ms = normalizeMonths(months)
  const set = new Set(ms)
  const label = ms.length ? `In season ${formatSeason(ms)}` : 'No season'
  return (
    <svg viewBox="0 0 24 24" width={size} height={size} role="img" aria-label={label} className={cn('shrink-0', className)}>
      {Array.from({ length: 12 }, (_, i) => {
        const m = i + 1
        return (
          <path
            key={m}
            d={sector(12, 12, 6.2, 11, i * 30 + 4, (i + 1) * 30 - 4)}
            fill={set.has(m) ? 'var(--stock-season)' : 'var(--color-line-strong)'}
          />
        )
      })}
      {nowMonth ? <circle cx={polar(12, 12, 3.2, (nowMonth - 1) * 30 + 15)[0]} cy={polar(12, 12, 3.2, (nowMonth - 1) * 30 + 15)[1]} r={1.6} className="fill-fg" /> : null}
    </svg>
  )
}
