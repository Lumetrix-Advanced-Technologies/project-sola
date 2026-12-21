import type { CSSProperties } from 'react'
import { OwlMark, type OwlState, type ProductId } from '@owletly/ui'

/**
 * The owlEDU owl on its branch (the same branch as the empty states and the sign-in panel), for the academy's
 * hero moments. Decorative: the words beside it carry the meaning.
 */
export function Perch({ size = 64, state = 'idle-blink', product = 'edu' }: { size?: number; state?: OwlState; product?: ProductId }) {
  return (
    <div className="flex shrink-0 flex-col items-center" aria-hidden="true">
      <OwlMark size={size} state={state} product={product} />
      <svg viewBox="0 0 120 10" className="-mt-1 overflow-visible" style={{ width: size * 1.7 } as CSSProperties}>
        <path d="M6 5.5h108" stroke="var(--color-line-strong)" strokeWidth="2.5" strokeLinecap="round" />
        <path d="M52 2.5v3M68 2.5v3" stroke="var(--color-beak, #FCBF5A)" strokeWidth="2.5" strokeLinecap="round" />
      </svg>
    </div>
  )
}
