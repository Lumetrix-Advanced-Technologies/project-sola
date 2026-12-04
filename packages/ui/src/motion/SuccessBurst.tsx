import { useEffect, type CSSProperties, type ReactNode } from 'react'
import { cn } from '../lib/cn'
import { OwlMark } from '../brand/OwlMark'
import type { ProductId } from '../brand/products'
import { usePrefersReducedMotion } from './reducedMotion'

/** Six particles: three beak-gold sparkles and three feathers in the owl's colour, fanned around the owl. */
const PARTICLES: ReadonlyArray<{ kind: 'spark' | 'feather'; angle: number; dist: number; rot: number; delay: number }> = [
  { kind: 'spark', angle: -150, dist: 0.95, rot: 0, delay: 40 },
  { kind: 'feather', angle: -105, dist: 1.05, rot: -40, delay: 0 },
  { kind: 'spark', angle: -60, dist: 1.0, rot: 0, delay: 70 },
  { kind: 'feather', angle: -20, dist: 0.9, rot: 35, delay: 30 },
  { kind: 'spark', angle: 160, dist: 0.85, rot: 0, delay: 90 },
  { kind: 'feather', angle: 20, dist: 0.85, rot: 70, delay: 60 },
]

const SPARK = 'M0-6C.6-1.6 1.6-.6 6 0 1.6.6.6 1.6 0 6-.6 1.6-1.6.6-6 0-1.6-.6-.6-1.6 0-6Z'
const FEATHER = 'M0-7C3-4 3 3 0 7-3 3-3-4 0-7Z'

export interface SuccessBurstProps {
  /** Owl height in px. Default 56. */
  size?: number
  product?: ProductId
  /** Change to play it again (each new key = one more hop). */
  playKey?: string | number
  /** Announced once for screen readers, e.g. "Order confirmed". Visible text stays the caller's job. */
  label?: string
  /** Called when the burst has finished (immediately under reduced motion). */
  onDone?: () => void
  /** Show only the feathers and sparkles (around a button or a checkmark) without the owl. */
  particlesOnly?: boolean
  children?: ReactNode
  className?: string
}

/**
 * The success moment: the owl hops once with smiling eyes and a wing flap while a few feathers and sparkles
 * puff out and fade (≈600 ms, once). For rare, earned moments only — first order, payout settled, setup finished —
 * never for routine saves. Reduced motion: a still, smiling owl and the announcement.
 */
export function SuccessBurst({ size = 56, product, playKey, label, onDone, particlesOnly = false, children, className }: SuccessBurstProps) {
  const reduced = usePrefersReducedMotion()
  useEffect(() => {
    if (!onDone) return
    const t = setTimeout(onDone, reduced ? 0 : 640)
    return () => clearTimeout(t)
  }, [onDone, reduced, playKey])
  return (
    <span className={cn('owl-burst relative inline-flex items-center justify-center', className)} style={{ '--burst-r': `${size * 0.75}px` } as CSSProperties}>
      {particlesOnly ? children : <OwlMark size={size} state="happy-hop" product={product} playKey={playKey} />}
      {reduced ? null : (
        <span key={playKey} aria-hidden="true" className="pointer-events-none absolute inset-0 flex items-center justify-center">
          {PARTICLES.map((p, i) => {
            const rad = (p.angle * Math.PI) / 180
            const style = {
              '--dx': `calc(var(--burst-r) * ${(Math.cos(rad) * p.dist).toFixed(3)})`,
              '--dy': `calc(var(--burst-r) * ${(Math.sin(rad) * p.dist).toFixed(3)})`,
              '--rot': `${p.rot}deg`,
              animationDelay: `${p.delay}ms`,
            } as CSSProperties
            return (
              <svg key={i} viewBox="-8 -8 16 16" className="owl-particle absolute size-3" style={style}>
                <path d={p.kind === 'spark' ? SPARK : FEATHER} fill={p.kind === 'spark' ? 'var(--color-beak, #FCBF5A)' : 'var(--color-owl, #239588)'} />
              </svg>
            )
          })}
        </span>
      )}
      {label ? (
        <span className="sr-only" role="status" aria-live="polite">
          {label}
        </span>
      ) : null}
    </span>
  )
}
