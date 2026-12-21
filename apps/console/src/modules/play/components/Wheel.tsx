import { useMemo } from 'react'
import { cn } from '@owletly/ui'
import { textOn } from '../lib/color'

export interface WheelSegment {
  id: string
  label: string
  color: string
}

const pt = (cx: number, cy: number, r: number, deg: number) => {
  const a = (deg * Math.PI) / 180
  return [cx + r * Math.sin(a), cy - r * Math.cos(a)] as const
}

function slice(cx: number, cy: number, r: number, a0: number, a1: number): string {
  const [x0, y0] = pt(cx, cy, r, a0)
  const [x1, y1] = pt(cx, cy, r, a1)
  const large = a1 - a0 > 180 ? 1 : 0
  return `M${cx} ${cy}L${x0.toFixed(2)} ${y0.toFixed(2)}A${r} ${r} 0 ${large} 1 ${x1.toFixed(2)} ${y1.toFixed(2)}Z`
}

function clip(label: string, max: number): string {
  const s = label.trim()
  return s.length > max ? `${s.slice(0, max - 1)}…` : s
}

/**
 * The wheel the customer sees: equal segments in display order (the public page never shows weights), a fixed
 * pointer at the top, and the owletly dot as the hub. `rotation` is the wheel's clockwise turn in degrees; with
 * `spinning` it eases there like the real page (segmentAngle in the SDK gives the stop for a segment).
 */
export function Wheel({
  segments,
  rotation = 0,
  spinning = false,
  size = 280,
  rim = 'var(--color-fg)',
  hub = 'var(--color-product)',
  lang,
  className,
  onSpinEnd,
}: {
  segments: WheelSegment[]
  rotation?: number
  spinning?: boolean
  size?: number
  rim?: string
  hub?: string
  lang?: 'bn' | 'en'
  className?: string
  onSpinEnd?: () => void
}) {
  const c = 100
  const r = 92
  const n = segments.length
  const step = n ? 360 / n : 360
  const font = n <= 4 ? 9 : n <= 6 ? 8 : n <= 10 ? 6.6 : 5.4
  const maxChars = n <= 4 ? 16 : n <= 8 ? 13 : 10
  const paths = useMemo(
    () =>
      segments.map((s, i) => ({
        ...s,
        d: n === 1 ? '' : slice(c, c, r, i * step, (i + 1) * step),
        mid: i * step + step / 2,
        ink: textOn(s.color) === 'light' ? '#fff' : 'var(--color-ink)',
      })),
    [segments, n, step],
  )
  const description = n
    ? `Wheel with ${n} equal segments: ${segments.map((s) => s.label).join(', ')}.`
    : 'Empty wheel: add prizes to see it.'
  return (
    <svg viewBox="0 0 200 212" width={size} height={(size * 212) / 200} role="img" aria-label={description} className={cn('max-w-full select-none', className)}>
      <g transform="translate(0 10)">
        <circle cx={c} cy={c} r={r + 5} style={{ fill: rim }} />
        <g
          style={{
            transform: `rotate(${rotation}deg)`,
            transformOrigin: `${c}px ${c}px`,
            transition: spinning ? 'transform 4.2s cubic-bezier(0.12, 0.62, 0.08, 1)' : 'none',
          }}
          onTransitionEnd={onSpinEnd}
          className="motion-reduce:transition-none!"
        >
          {n === 0 ? (
            <circle cx={c} cy={c} r={r} style={{ fill: 'var(--color-surface-2)' }} />
          ) : n === 1 ? (
            <circle cx={c} cy={c} r={r} style={{ fill: paths[0]!.color }} />
          ) : (
            paths.map((p) => <path key={p.id} d={p.d} style={{ fill: p.color, stroke: rim, strokeWidth: 1.2 }} />)
          )}
          {paths.map((p) => (
            <g key={`t-${p.id}`} transform={`rotate(${n === 1 ? 0 : p.mid} ${c} ${c})`}>
              <text
                x={c}
                y={c - r * 0.6}
                transform={`rotate(-90 ${c} ${c - r * 0.6})`}
                textAnchor="middle"
                dominantBaseline="central"
                lang={lang === 'bn' ? 'bn' : undefined}
                style={{ fill: p.ink, fontSize: font, fontWeight: 600, letterSpacing: lang === 'bn' ? 0 : undefined }}
              >
                {clip(p.label, maxChars)}
              </text>
            </g>
          ))}
          {/* rim pegs at the segment boundaries */}
          {n > 1
            ? paths.map((p, i) => {
                const [x, y] = pt(c, c, r + 1.5, i * step)
                return <circle key={`peg-${p.id}`} cx={x} cy={y} r={1.6} style={{ fill: 'var(--color-surface)' }} />
              })
            : null}
        </g>
        {/* hub: the owletly dot */}
        <circle cx={c} cy={c} r={15} style={{ fill: 'var(--color-surface)', stroke: rim, strokeWidth: 2 }} />
        <circle cx={c} cy={c} r={7.5} style={{ fill: hub }} />
      </g>
      {/* pointer, fixed at the top */}
      <path d={`M${c - 9} 2 L${c + 9} 2 L${c} 24 Z`} style={{ fill: rim, stroke: 'var(--color-surface)', strokeWidth: 2, strokeLinejoin: 'round' }} />
    </svg>
  )
}
