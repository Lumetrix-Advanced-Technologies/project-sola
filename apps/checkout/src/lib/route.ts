import { useSyncExternalStore } from 'react'

/**
 * The public app serves four link shapes, matching the paths the backend puts in issued links
 * (`link_path_prefix` settings): checkout `/o/<token>`, try `/try/<token>`, play `/play/<token>`, and the payment
 * simulator's TEST page `/pay/sim/<token>` (simulator mode only; `sim_<payload>.<mac>`, so dots are allowed).
 * Tokens are opaque URL-safe strings (signed + expiring server-side); the server is the judge of validity.
 */
export type RouteName = 'order' | 'try' | 'play' | 'sim'
export type Route = { name: RouteName; token: string } | { name: 'none' }

const SHAPES: Array<[RegExp, RouteName]> = [
  [/^\/o\/([A-Za-z0-9_-]{4,256})\/?$/, 'order'],
  [/^\/try\/([A-Za-z0-9_-]{4,256})\/?$/, 'try'],
  [/^\/play\/([A-Za-z0-9_-]{4,256})\/?$/, 'play'],
  [/^\/pay\/sim\/([A-Za-z0-9_-][A-Za-z0-9_.-]{3,2047})\/?$/, 'sim'],
]

export function parseRoute(pathname: string): Route {
  for (const [re, name] of SHAPES) {
    const m = re.exec(pathname)
    if (m?.[1]) return { name, token: m[1] }
  }
  return { name: 'none' }
}

/** Kept for callers that only care about checkout links. */
export function matchOrderToken(pathname: string): string | null {
  const r = parseRoute(pathname)
  return r.name === 'order' ? r.token : null
}

/** Fired by lib/navigate after a client-side route change. */
export const NAVIGATE_EVENT = 'Owletly:navigate'

export function usePathname(): string {
  return useSyncExternalStore(
    (cb) => {
      window.addEventListener('popstate', cb)
      window.addEventListener(NAVIGATE_EVENT, cb)
      return () => {
        window.removeEventListener('popstate', cb)
        window.removeEventListener(NAVIGATE_EVENT, cb)
      }
    },
    () => window.location.pathname,
    () => '/',
  )
}

/** The in-app path for a link URL the server returned (status_url, payment_url), or null when it is not ours. */
export function appPathOf(url: string | undefined | null): string | null {
  if (!url) return null
  try {
    const path = new URL(url, 'http://x').pathname
    return parseRoute(path).name === 'none' ? null : path
  } catch {
    return null
  }
}
