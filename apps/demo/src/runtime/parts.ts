import type { DemoApp } from '../fixtures'

/** The words on the demo banner (kb/runbooks/demo.md). */
export const BANNER_TEXT = 'Owletly demo — sample data, changes stay in this tab only'
/** The banner's words on a phone, where the long ones would be cut off before what matters. */
export const BANNER_SHORT = 'Demo · changes stay in this tab'

/** The banner's button that forgets the tab's changes (src/runtime/overlay.ts). */
export const RESET_LABEL = 'Reset demo'

/** Where each part of the demo lives on the one demo site (the banner's links; apps/demo/scripts/build.ts). */
export const DEMO_PARTS: { app: DemoApp | 'site'; label: string; href: string }[] = [
  { app: 'site', label: 'Website', href: '/' },
  { app: 'console', label: 'Console', href: '/app/' },
  { app: 'ops', label: 'Ops', href: '/ops/' },
  { app: 'checkout', label: 'Payment link', href: '/pay/' },
]

/**
 * The path the checkout app should show for a URL of the demo's /pay/ part, or null to leave it as it is: /pay/ itself
 * opens the demo payment link (`start`), /pay/o/<token> (and /pay/try/…, /pay/play/…) show as /o/<token>, the shopper
 * pages' own paths; /pay/sim/<token> is the payment simulator's own path already.
 */
export function checkoutPath(pathname: string, base: string, start: string | undefined): string | null {
  const root = base.replace(/\/+$/, '')
  if (pathname === root || pathname === `${root}/`) return start ?? null
  const m = new RegExp(`^${root.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(/(?:o|try|play)/.+)$`).exec(pathname)
  return m?.[1] ?? null
}

/**
 * Where a page outside its part's service worker scope should go instead, or null when it is in scope. A static host
 * may answer /app (no trailing slash) with /app/index.html itself (Netlify treats the two paths as one, so a redirect
 * rule between them never fires); the page at /app is outside the worker's scope /app/, so nothing would be mocked
 * and msw would reload it forever. Such a page opens /app/ instead, keeping the query and the hash.
 */
export function inScopeUrl(loc: { pathname: string; search: string; hash: string }, base: string): string | null {
  const root = base.replace(/\/+$/, '')
  if (!root || loc.pathname !== root) return null
  return `${root}/${loc.search}${loc.hash}`
}
