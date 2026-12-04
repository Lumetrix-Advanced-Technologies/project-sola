import { useLayoutEffect, useRef, type RefObject } from 'react'
import { prefersReducedMotion } from '@owletly/ui'

/**
 * FLIP for a reordered list (motion.md: spatial consistency, transform only): call `capture()` right before the
 * order changes; every child carrying `data-flip="<key>"` that moved then glides from its old place to the new one
 * in 220 ms (ease-out), so an author sees where the course or lesson went. WAAPI, no library.
 *
 * Moves made from the keyboard stay instant (pass `fromPointer(event)`), like every keyboard action, and nothing
 * moves under reduced motion. `order` is the list's keys in order: the effect runs only when it changes.
 */
export function useFlip(container: RefObject<HTMLElement | null>, order: readonly string[]): (animate: boolean) => void {
  const before = useRef<Map<string, number> | null>(null)
  const key = order.join('|')

  // called from event handlers only (never while rendering)
  const capture = (animate: boolean) => {
    const root = container.current
    if (!root || !animate || prefersReducedMotion() || typeof Element === 'undefined' || !('animate' in Element.prototype)) {
      before.current = null
      return
    }
    const m = new Map<string, number>()
    for (const n of root.querySelectorAll<HTMLElement>('[data-flip]')) m.set(n.dataset.flip ?? '', n.getBoundingClientRect().top)
    before.current = m
  }

  useLayoutEffect(() => {
    const root = container.current
    const prev = before.current
    before.current = null
    if (!root || !prev) return
    for (const n of root.querySelectorAll<HTMLElement>('[data-flip]')) {
      const was = prev.get(n.dataset.flip ?? '')
      if (was === undefined) continue
      const dy = was - n.getBoundingClientRect().top
      if (Math.abs(dy) < 1) continue
      n.animate([{ transform: `translateY(${dy}px)` }, { transform: 'translateY(0)' }], { duration: 220, easing: 'cubic-bezier(0.23, 1, 0.32, 1)' })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs when the order changes
  }, [key])

  return capture
}

/** A click that came from the keyboard (Enter / Space on a button) has no pointer: `detail` is 0. */
export function fromPointer(e: { detail: number }): boolean {
  return e.detail > 0
}
