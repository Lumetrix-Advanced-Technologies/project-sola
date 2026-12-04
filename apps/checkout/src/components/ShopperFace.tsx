import { useId } from 'react'
import { cn } from '@owletly/ui'

/**
 * The shopper pages' small companion: a round face in the SHOP's colour (currentColor) with two eye holes, like the
 * neutral OwlSpinner grown up. No beak, no ear tufts, no owl teal: it reads as a friendly pair of eyes, never as
 * owletly's logo (brand §9, D-587). CSS/SVG only, transform and opacity only (checkout budget).
 *
 *   wait   the eyes glance left and right and blink at each glance while the face bobs over its shadow
 *          (waiting for a payment to be confirmed, a game or a 3D model to load)
 *   happy  the eyes close into smiling crescents and the face hops once (an order placed, a payment confirmed)
 *   still  no motion
 *
 * Reduced motion (CSS): no glance, blink, bob or hop; "happy" still smiles.
 * Decorative: the words next to it carry the meaning (wrap a waiting face in a role="status" with a label).
 */
export type FaceMood = 'wait' | 'happy' | 'still'

const EYE_X = 18.5
const EYE_Y = -2.9
const EYE_R = 18
const PUPIL_R = 9.8

export function ShopperFace({ mood = 'wait', size = 64, className }: { mood?: FaceMood; size?: number; className?: string }) {
  const mask = `sf${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  return (
    <span className={cn('sf inline-flex flex-col items-center', className)} data-mood={mood} aria-hidden="true">
      <svg viewBox="-52 -52 104 104" width={size} height={size} className="overflow-visible" focusable="false">
        {mood === 'happy' ? <circle className="sf-ring" r="50" fill="none" stroke="currentColor" strokeWidth="3" /> : null}
        <g className="sf-body">
          <mask id={mask}>
            <circle r="50" fill="#fff" />
            <circle cx={-EYE_X} cy={EYE_Y} r={EYE_R} fill="#000" />
            <circle cx={EYE_X} cy={EYE_Y} r={EYE_R} fill="#000" />
          </mask>
          <circle r="50" fill="currentColor" mask={`url(#${mask})`} />
          <clipPath id={`${mask}c`}>
            <circle r={EYE_R + 1} />
          </clipPath>
          {([-1, 1] as const).map((sx) => (
            <g key={sx} transform={`translate(${sx * EYE_X} ${EYE_Y})`}>
              <g clipPath={`url(#${mask}c)`}>
                <circle className="sf-pupil" cx={sx * 1.5} cy={2} r={PUPIL_R} fill="currentColor" />
                {/* upper lid: drops from the top of the eye (blink); lower lid: rises into a smiling crescent */}
                <rect className="sf-lid" x={-EYE_R - 1} y={-EYE_R - 1} width={2 * EYE_R + 2} height={2 * EYE_R + 2} fill="currentColor" />
                <circle className="sf-smile" cx="0" cy={16} r={24} fill="currentColor" />
              </g>
            </g>
          ))}
        </g>
      </svg>
      {mood === 'wait' ? <span className="sf-shadow" style={{ width: size * 0.56 }} /> : null}
    </span>
  )
}
