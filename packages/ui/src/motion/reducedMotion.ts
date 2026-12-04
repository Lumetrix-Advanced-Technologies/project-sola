import { useSyncExternalStore } from 'react'

const QUERY = '(prefers-reduced-motion: reduce)'

function mql(): MediaQueryList | null {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return null
  try {
    return window.matchMedia(QUERY)
  } catch {
    return null
  }
}

/** Current value, outside React (event handlers, view transitions). SSR / no matchMedia → false. */
export function prefersReducedMotion(): boolean {
  return mql()?.matches ?? false
}

function subscribe(onChange: () => void): () => void {
  const m = mql()
  if (!m) return () => {}
  if (typeof m.addEventListener === 'function') {
    m.addEventListener('change', onChange)
    return () => m.removeEventListener('change', onChange)
  }
  // Safari < 14
  m.addListener?.(onChange)
  return () => m.removeListener?.(onChange)
}

/**
 * True when the viewer asked the OS for reduced motion. Re-renders when the setting changes.
 * CSS already stops every owl loop under the same media query; use this for JS-driven motion
 * (pointer following, view transitions, timers that wait for an exit animation).
 */
export function usePrefersReducedMotion(): boolean {
  return useSyncExternalStore(subscribe, prefersReducedMotion, () => false)
}
