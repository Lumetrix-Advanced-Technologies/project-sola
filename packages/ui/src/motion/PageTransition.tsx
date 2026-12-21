import type { ReactNode } from 'react'
import { flushSync } from 'react-dom'
import { cn } from '../lib/cn'
import { prefersReducedMotion } from './reducedMotion'

export interface PageTransitionProps {
  /** Change it to play the entrance (typically location.pathname). */
  transitionKey: string
  children: ReactNode
  className?: string
}

/**
 * A gentle page entrance: the new page fades up 4 px over 200 ms (ease-out). No exit animation, so the old page
 * never lingers and nothing waits on motion. The wrapper is keyed by `transitionKey`, which remounts its children:
 * wrap the route outlet, not a component that holds state you want to keep.
 *
 *   <PageTransition transitionKey={location.pathname}><Outlet /></PageTransition>
 *
 * Reduced motion: a 120 ms cross-fade only (opacity helps comprehension, movement is dropped).
 */
export function PageTransition({ transitionKey, children, className }: PageTransitionProps) {
  return (
    <div key={transitionKey} className={cn('owl-page', className)}>
      {children}
    </div>
  )
}

type ViewTransitionDocument = Document & {
  startViewTransition?: (update: () => void) => { finished: Promise<void> }
}

/**
 * Run a DOM update inside a CSS View Transition where the browser supports it (Chrome, Edge, Safari 18+), so the
 * old and new page cross-fade (styled by `::view-transition-*` in @owletly/ui/styles.css). Falls back to a plain update
 * elsewhere and under reduced motion. Use it for navigation, not for keyboard-driven, repeated actions.
 *
 *   startViewTransition(() => navigate('/orders'))
 */
export function startViewTransition(update: () => void): void {
  const doc = typeof document === 'undefined' ? undefined : (document as ViewTransitionDocument)
  if (!doc?.startViewTransition || prefersReducedMotion()) {
    update()
    return
  }
  doc.startViewTransition(() => {
    // React must commit synchronously so the browser snapshots the new state
    flushSync(update)
  })
}
