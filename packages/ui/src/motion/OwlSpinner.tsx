import { useId } from 'react'
import { cn } from '../lib/cn'
import { OWL } from '../brand/owl.generated'

const [EYE_DX, EYE_DY, EYE_R] = OWL.eye
const [, , PUPIL_R] = OWL.pupil
const R = OWL.faceR

export interface OwlSpinnerProps {
  className?: string
  /** Accessible name. Without it the spinner is decorative (the busy control carries aria-busy). */
  label?: string
  /** px. Default: 1em-ish via the parent's [&_svg] sizing, else 16. */
  size?: number
}

/**
 * The button-sized loader: a one-colour owl face (currentColor, so it matches any button) whose pupils circle
 * inside its eye holes. Works at 14–20 px where a full owl would turn to mush. CSS only (no library), so it is safe
 * on the checkout's budget. Reduced motion: the pupils hold still and the face breathes in opacity instead.
 */
export function OwlSpinner({ className, label, size }: OwlSpinnerProps) {
  const mask = `ows${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  // pupils orbit the eye centre at this radius (owl units)
  const orbit = EYE_R - PUPIL_R * 1.15 - 2
  return (
    <svg
      viewBox={`${-R - 1} ${-R - 1} ${2 * R + 2} ${2 * R + 2}`}
      width={size}
      height={size}
      fill="none"
      role={label ? 'img' : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
      focusable="false"
      className={cn('owl-spinner shrink-0', size === undefined && !/\bsize-/.test(className ?? '') && 'size-4', className)}
    >
      {label ? <title>{label}</title> : null}
      <mask id={mask}>
        <circle r={R} fill="#fff" />
        <circle cx={-EYE_DX} cy={EYE_DY} r={EYE_R} fill="#000" />
        <circle cx={EYE_DX} cy={EYE_DY} r={EYE_R} fill="#000" />
      </mask>
      <circle className="owl-spinner-face" r={R} fill="currentColor" mask={`url(#${mask})`} />
      {([-1, 1] as const).map((sx) => (
        <g key={sx} transform={`translate(${sx * EYE_DX} ${EYE_DY})`}>
          <g className="owl-spinner-orbit">
            <circle cx={orbit} cy={0} r={PUPIL_R * 1.15} fill="currentColor" />
          </g>
        </g>
      ))}
    </svg>
  )
}
