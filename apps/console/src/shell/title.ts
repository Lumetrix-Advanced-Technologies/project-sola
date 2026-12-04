import type { NavEntry } from './nav'

/** The owletly name in every tab title (always lowercase, brand §3.2). */
export const BRAND_NAME = 'owletly'

/** Pages that are not module nav entries. */
const SHELL_TITLES: Record<string, string> = {
  '/settings': 'Workspace settings',
  '/login': 'Sign in',
}

/**
 * Browser tab title for a path: "<page> – owletly", using the nav entry that matches the path exactly, else the
 * deepest nav entry it sits under ("/sales/orders/123" → "Orders – owletly"). Home and unknown paths read "owletly".
 */
export function pageTitle(pathname: string, entries: readonly Pick<NavEntry, 'to' | 'label'>[]): string {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  if (SHELL_TITLES[path]) return `${SHELL_TITLES[path]} – ${BRAND_NAME}`
  let best: { to: string; label: string } | undefined
  for (const e of entries) {
    const to = e.to.split(/[?#]/)[0]!
    if (path === to || path.startsWith(`${to}/`)) {
      if (!best || to.length > best.to.length) best = { to, label: e.label }
    }
  }
  return best ? `${best.label} – ${BRAND_NAME}` : BRAND_NAME
}
