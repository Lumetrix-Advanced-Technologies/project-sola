import { useEffect, useRef, useState } from 'react'
import type { PublicPrize } from '@owletly/sdk/modules/play'
import { labelOn } from '../lib/contrast'
import { prefersReducedMotion } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { centreAngle, polar, slicePath, targetRotation, wrapLabel } from './wheel'

const SIZE = 320
const C = SIZE / 2
const R = 146
const SPIN_MS = 5200

export type WheelPhase = 'idle' | 'winding' | 'spinning' | 'stopped'

/**
 * The wheel. It never decides anything: `landOn` is the server's segment index, and the wheel spins to it.
 * While the play request is in flight it winds back a few degrees, so the tap feels answered at once.
 */
export function Wheel({ segments, landOn, phase, lang, onStopped }: { segments: PublicPrize[]; landOn: number | null; phase: WheelPhase; lang: Lang; onStopped: () => void }) {
  const f = fmtFor(lang)
  const n = Math.max(1, segments.length)
  const [rotation, setRotation] = useState(0)
  const [duration, setDuration] = useState(0)
  const [spins, setSpins] = useState(0)
  const [seen, setSeen] = useState<{ phase: WheelPhase; landOn: number | null }>({ phase: 'idle', landOn: null })
  const stopped = useRef(onStopped)
  useEffect(() => {
    stopped.current = onStopped
  })

  if (seen.phase !== phase || seen.landOn !== landOn) {
    setSeen({ phase, landOn })
    if (phase === 'winding') {
      setDuration(320)
      setRotation((r) => r - 14)
    } else if (phase === 'spinning' && landOn !== null) {
      const reduce = prefersReducedMotion()
      // Where inside the segment the pointer stops: varies per spin, fixed per render.
      const jitter = ((((landOn + 1) * 7919 + spins * 104729) % 1000) / 1000 - 0.5) * 0.6
      setSpins((k) => k + 1)
      setDuration(reduce ? 0 : SPIN_MS)
      setRotation((r) => targetRotation(r, landOn < 0 ? 0 : landOn, n, reduce ? 1 : 6, jitter))
    }
  }

  // Reduced motion: no transition runs, so no transitionend arrives; report the stop on the next tick.
  useEffect(() => {
    if (phase !== 'spinning' || landOn === null || !prefersReducedMotion()) return undefined
    const t = setTimeout(() => stopped.current(), 50)
    return () => clearTimeout(t)
  }, [phase, landOn])

  return (
    <div className="relative mx-auto aspect-square w-full max-w-[340px]">
      {/* Pointer: a notch in ink at 12 o'clock. */}
      <svg viewBox="0 0 40 44" className="absolute left-1/2 top-[-6px] z-10 w-9 -translate-x-1/2 drop-shadow-[0_2px_3px_rgb(28_25_23/0.25)]" aria-hidden="true">
        <path d="M20 42 L4 8 Q20 -4 36 8 Z" fill="var(--color-fg)" />
        <circle cx="20" cy="13" r="4.5" fill="var(--color-product)" />
      </svg>

      <svg viewBox={`0 0 ${SIZE} ${SIZE}`} className="size-full" role="img" aria-label={segments.map((s) => f.pick(s.label, s.label_bn)).join(', ')}>
        <circle cx={C} cy={C} r={C - 2} fill="var(--color-fg)" />
        <g
          style={{ transform: `rotate(${rotation}deg)`, transformOrigin: `${C}px ${C}px`, transition: duration ? `transform ${duration}ms ${phase === 'winding' ? 'cubic-bezier(0.3,0,0.4,1)' : 'cubic-bezier(0.12,0.62,0.08,1)'}` : 'none' }}
          onTransitionEnd={(e) => {
            if (e.target === e.currentTarget && phase === 'spinning') stopped.current()
          }}
        >
          {segments.map((s, i) => {
            const fill = s.color || 'var(--color-surface-2)'
            const label = labelOn(s.color)
            const ink = label?.on === 'white' ? 'white' : 'var(--color-ink)'
            const lines = wrapLabel(f.pick(s.label, s.label_bn), n > 6 ? 9 : 11)
            const a = centreAngle(i, n)
            const radial = n > 6
            const [lx, ly] = polar(C, C, R * (radial ? 0.6 : 0.64), a)
            return (
              <g key={s.id}>
                <path d={slicePath(i, n, C, C, R)} fill={fill} stroke="var(--color-surface)" strokeWidth={2} />
                <text
                  x={lx}
                  y={ly}
                  transform={`rotate(${radial ? a - 90 : a} ${lx} ${ly})`}
                  textAnchor="middle"
                  dominantBaseline="central"
                  fill={ink}
                  className={lang === 'bn' ? 'font-bengali' : 'font-display'}
                  style={{ fontSize: lang === 'bn' ? 15 : 14, fontWeight: 600, letterSpacing: lang === 'bn' ? 0 : '-0.01em' }}
                >
                  {lines.map((line, k) => (
                    <tspan key={k} x={lx} dy={k === 0 ? `${-(lines.length - 1) * 0.55}em` : '1.1em'}>
                      {line}
                    </tspan>
                  ))}
                </text>
              </g>
            )
          })}
          {/* Rim studs at the segment boundaries. */}
          {segments.map((s, i) => {
            const [x, y] = polar(C, C, R + 7, (i * 360) / n)
            return <circle key={`stud-${s.id}`} cx={x} cy={y} r={2.6} fill="var(--color-surface)" opacity={0.9} />
          })}
        </g>
        {/* Hub: the dot. */}
        <circle cx={C} cy={C} r={30} fill="var(--color-fg)" />
        <circle cx={C} cy={C} r={30} fill="none" stroke="var(--color-surface)" strokeOpacity={0.18} strokeWidth={2} />
        <circle cx={C} cy={C} r={11} fill="var(--color-product)" />
      </svg>
    </div>
  )
}
