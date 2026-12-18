import { useEffect, useId, useRef, type CSSProperties, type RefObject, type SVGProps } from 'react'
import { cn } from '../lib/cn'
import { usePrefersReducedMotion } from '../motion/reducedMotion'
import { OWL } from './owl.generated'
import { markColor, type ProductId } from './products'

/**
 * The owl's moods (kb/brand/motion.md §2). All CSS/SVG, transform and opacity only.
 *  - idle-blink      default: a 150 ms blink every ~5 s
 *  - look-around     pupils glance left and right, small head tilt (loaders)
 *  - follow-pointer  pupils follow the pointer (sign-in)
 *  - thinking        pupils up, head tilts back and forth (AI is composing a reply)
 *  - happy-hop       one hop with smiling eyes and a wing flap (success)
 *  - sleepy-awake    lids droop, then snap open: the owl that never sleeps (empty states)
 *  - wink            one wink (playful confirmations)
 *  - shy             eyes closed while you type a password
 *  - static          no motion at all
 * prefers-reduced-motion shows the static owl for every state.
 */
export type OwlState =
  | 'idle-blink'
  | 'look-around'
  | 'follow-pointer'
  | 'thinking'
  | 'happy-hop'
  | 'sleepy-awake'
  | 'wink'
  | 'shy'
  | 'static'

export const OWL_STATES: readonly OwlState[] = [
  'idle-blink',
  'look-around',
  'follow-pointer',
  'thinking',
  'happy-hop',
  'sleepy-awake',
  'wink',
  'shy',
  'static',
]

const SIZES = { xs: 16, sm: 24, md: 32, lg: 48, xl: 72, '2xl': 112, '3xl': 160 } as const
export type OwlSize = keyof typeof SIZES

const [EYE_DX, EYE_DY, EYE_R] = OWL.eye
const [PUPIL_DX, PUPIL_DY, PUPIL_R] = OWL.pupil
const [GLINT_DX, GLINT_DY, GLINT_R] = OWL.glint
const [BEAK_TOP, BEAK_HW, BEAK_H] = OWL.beak
const [EAR_TIP, EAR_INNER, EAR_OUTER] = OWL.ear
const R = OWL.faceR
/** How far the pupils may travel when following the pointer (owl units). */
const PUPIL_TRAVEL = 6

/** Deterministic 0..1 from a string, so two owls on a page do not blink in unison. */
function phase(id: string): number {
  let h = 2166136261
  for (let i = 0; i < id.length; i++) h = Math.imul(h ^ id.charCodeAt(i), 16777619)
  return ((h >>> 0) % 1000) / 1000
}

function earPath(sx: 1 | -1): string {
  const pts = [EAR_TIP, EAR_INNER, [-20, -20], EAR_OUTER] as const
  return 'M' + pts.map(([x, y]) => `${x * sx} ${y}`).join('L') + 'Z'
}

const WING_L = 'M-38 6C-52 6-62 18-61 32C-54 29-46 24-40 18Z'

export interface OwlFigureProps {
  /** Face (and ear) fill. */
  face: string
  ears?: boolean
  /** Unique id prefix for the clip paths. */
  uid: string
  /** Show the wings (they pop out in happy-hop). */
  wings?: boolean
  eye?: string
  pupil?: string
  beak?: string
}

/**
 * The owl in owl units (face radius 50 centred on 0,0; y down), as an SVG group. Used by <OwlMark/> and by
 * <Wordmark/> (scaled into the "o"), so the logo's owl and the mascot are the same drawing.
 */
export function OwlFigure({ face, ears = true, uid, wings = false, eye = 'var(--color-owl-eye, #FFFFFF)', pupil = 'var(--color-owl-pupil, #0E2E32)', beak = 'var(--color-beak, #FCBF5A)' }: OwlFigureProps) {
  return (
    <g className="owl-body">
      {wings ? (
        <g className="owl-wings" fill={face}>
          <path className="owl-wing owl-wing-l" d={WING_L} />
          {/* mirrored by the parent group: CSS animates the path's own transform, which would replace an attribute */}
          <g transform="scale(-1 1)">
            <path className="owl-wing owl-wing-r" d={WING_L} />
          </g>
        </g>
      ) : null}
      {ears ? (
        <g fill={face}>
          <path className="owl-ear owl-ear-l" d={earPath(-1)} />
          <path className="owl-ear owl-ear-r" d={earPath(1)} />
        </g>
      ) : null}
      <circle className="owl-face" r={R} fill={face} />
      {([-1, 1] as const).map((sx) => {
        const ex = sx * EYE_DX
        const px = sx * (EYE_DX - PUPIL_DX)
        const py = EYE_DY + PUPIL_DY
        const clip = `${uid}-eye${sx}`
        const lidClip = `${uid}-lid${sx}`
        return (
          <g key={sx} className={cn('owl-eye', sx < 0 ? 'owl-eye-l' : 'owl-eye-r')}>
            <clipPath id={clip}>
              <circle cx={ex} cy={EYE_DY} r={EYE_R} />
            </clipPath>
            {/* lids clip to a slightly larger circle so a closed eye leaves no anti-aliased white ring */}
            <clipPath id={lidClip}>
              <circle cx={ex} cy={EYE_DY} r={EYE_R + 1.5} />
            </clipPath>
            <circle cx={ex} cy={EYE_DY} r={EYE_R} fill={eye} />
            <g clipPath={`url(#${clip})`}>
              <g className="owl-look">
                <g className="owl-pupil" data-side={sx < 0 ? 'l' : 'r'}>
                  <circle cx={px} cy={py} r={PUPIL_R} fill={pupil} />
                  <circle cx={px + GLINT_DX} cy={py + GLINT_DY} r={GLINT_R} fill={eye} />
                </g>
              </g>
            </g>
            <g clipPath={`url(#${lidClip})`}>
              <rect className="owl-lid" x={ex - EYE_R - 2} y={EYE_DY - 3 * EYE_R - 2} width={2 * EYE_R + 4} height={2 * EYE_R + 2} fill={face} />
              <circle className="owl-lid-low" cx={ex} cy={EYE_DY + EYE_R + 22} r={21} fill={face} />
            </g>
            {/* a closed eye reads as a soft ‿ line (shown while "shy") */}
            <path
              className="owl-closed"
              d={`M${ex - 10} ${EYE_DY + 1}Q${ex} ${EYE_DY + 9} ${ex + 10} ${EYE_DY + 1}`}
              fill="none"
              stroke={pupil}
              strokeWidth={3.6}
              strokeLinecap="round"
            />
          </g>
        )
      })}
      <path className="owl-beak" d={`M${-BEAK_HW} ${BEAK_TOP}L${BEAK_HW} ${BEAK_TOP}L0 ${BEAK_TOP + BEAK_H}Z`} fill={beak} />
    </g>
  )
}

export interface OwlMarkProps extends Omit<SVGProps<SVGSVGElement>, 'children' | 'color'> {
  /** Rendered height in px (ear tips to chin), or a preset. Default md (32). */
  size?: OwlSize | number
  state?: OwlState
  /** Ear tufts (the parent mark and the mascot have them; the wordmark's "o" does not). Default true. */
  ears?: boolean
  /** Face colour. Default: the product's colour, else the theme's owl colour (teal). */
  color?: string
  product?: ProductId
  /** Accessible name. Without it the owl is decorative (aria-hidden). */
  title?: string
  /** Change to replay a one-shot state (happy-hop, wink). */
  playKey?: string | number
}

/**
 * The owletly owl, animated with CSS (no animation library), reduced-motion aware.
 *
 *   <OwlMark />                              blinking owl, 32 px
 *   <OwlMark state="thinking" size="sm" />   the AI is composing
 *   <OwlMark state="happy-hop" playKey={n} />  hop once per success
 */
export function OwlMark({ size = 'md', state = 'idle-blink', ears = true, color, product, title, playKey, className, style, ...rest }: OwlMarkProps) {
  const uid = `owl${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  const reduced = usePrefersReducedMotion()
  const svgRef = useRef<SVGSVGElement>(null)
  const px = typeof size === 'number' ? size : SIZES[size]
  const face = color ?? (product ? markColor(product) : 'var(--color-owl, #239588)')
  const top = ears ? EAR_TIP[1] - 4 : -R - 2
  const vb = { x: -R - 6, y: top, w: 2 * R + 12, h: R + 2 - top }
  const width = (px * vb.w) / vb.h
  const effective: OwlState = reduced ? 'static' : state

  useFollowPointer(svgRef, effective === 'follow-pointer')

  return (
    <svg
      ref={svgRef}
      viewBox={`${vb.x} ${vb.y} ${vb.w} ${vb.h}`}
      width={Number(width.toFixed(2))}
      height={px}
      role={title ? 'img' : undefined}
      aria-label={title}
      aria-hidden={title ? undefined : true}
      focusable="false"
      data-owl={effective}
      className={cn('owl inline-block shrink-0 overflow-visible', className)}
      style={{ '--owl-phase': `${-Math.round(phase(uid) * 5200)}ms`, ...style } as CSSProperties}
      {...rest}
    >
      {title ? <title>{title}</title> : null}
      <OwlFigure key={playKey} face={face} ears={ears} uid={uid} wings={state === 'happy-hop'} />
    </svg>
  )
}

/**
 * Pupils follow the pointer with a critically-damped chase (no library): each frame moves 22% of the way to the
 * target, which settles in ~200 ms and never overshoots. Writes `transform` on the two pupil groups directly
 * (no React state, no CSS variables on ancestors). Stops when hidden or disabled.
 */
function useFollowPointer(ref: RefObject<SVGSVGElement | null>, enabled: boolean) {
  useEffect(() => {
    const svg = ref.current
    if (!enabled || !svg || typeof window === 'undefined') return
    const pupils = Array.from(svg.querySelectorAll<SVGGElement>('.owl-look'))
    let tx = 0
    let ty = 0
    let x = 0
    let y = 0
    let raf = 0
    const tick = () => {
      x += (tx - x) * 0.22
      y += (ty - y) * 0.22
      for (const p of pupils) p.style.transform = `translate(${x.toFixed(2)}px, ${y.toFixed(2)}px)`
      raf = Math.abs(tx - x) + Math.abs(ty - y) > 0.05 ? requestAnimationFrame(tick) : 0
    }
    const onMove = (e: PointerEvent) => {
      const r = svg.getBoundingClientRect()
      const cx = r.left + r.width / 2
      const cy = r.top + r.height * 0.62
      const dx = e.clientX - cx
      const dy = e.clientY - cy
      const dist = Math.hypot(dx, dy) || 1
      // ease toward full travel as the pointer moves away (full at ~3 owl heights)
      const k = Math.min(1, dist / (r.height * 3)) * PUPIL_TRAVEL
      tx = (dx / dist) * k
      ty = (dy / dist) * k
      if (!raf) raf = requestAnimationFrame(tick)
    }
    window.addEventListener('pointermove', onMove, { passive: true })
    return () => {
      window.removeEventListener('pointermove', onMove)
      if (raf) cancelAnimationFrame(raf)
      for (const p of pupils) p.style.transform = ''
    }
  }, [ref, enabled])
}

export interface OwlDotProps extends Omit<SVGProps<SVGSVGElement>, 'children' | 'color'> {
  /** Face colour. Default the owl teal (theme aware). */
  color?: string
  product?: ProductId
  /** Diameter in px. Default 10. */
  size?: number
  /** Gentle breathing (loading / live). Respects reduced motion. */
  pulse?: boolean
  /** Blink now and then (never under reduced motion). Default false (a dot is often repeated in lists). */
  blink?: boolean
  title?: string
}

/**
 * The owl face on its own — the product "dot" of the family (owlERP's green owl, owlKEEPER's teal owl, …).
 * Replaces the Owletly dot: favicon-sized markers, the AI badge in the inbox, product bullets.
 */
export function OwlDot({ color, product, size = 10, pulse = false, blink = false, title, className, style, ...rest }: OwlDotProps) {
  const uid = `owd${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  const reduced = usePrefersReducedMotion()
  const face = color ?? (product ? markColor(product) : 'var(--color-owl, #239588)')
  return (
    <svg
      viewBox="-51 -51 102 102"
      width={size}
      height={size}
      role={title ? 'img' : undefined}
      aria-label={title}
      aria-hidden={title ? undefined : true}
      focusable="false"
      data-owl={blink && !reduced ? 'idle-blink' : 'static'}
      className={cn('owl inline-block shrink-0', pulse && 'owl-breathe', className)}
      style={{ '--owl-phase': `${-Math.round(phase(uid) * 5200)}ms`, ...style } as CSSProperties}
      {...rest}
    >
      {title ? <title>{title}</title> : null}
      <OwlFigure face={face} ears={false} uid={uid} />
    </svg>
  )
}
