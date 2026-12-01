import { NAVIGATE_EVENT, parseRoute } from './route'

/** Client-side navigation within this app. */
export function navigate(path: string, opts: { replace?: boolean } = {}): void {
  if (opts.replace) history.replaceState(null, '', path)
  else history.pushState(null, '', path)
  window.dispatchEvent(new Event(NAVIGATE_EVENT))
  window.scrollTo({ top: 0 })
}

/**
 * Follow a link the server issued. Links to one of this app's routes stay in the app (and on this origin, so a
 * page served from a preview host keeps working); anything else is a full navigation.
 */
export function openIssuedLink(url: string): void {
  let path = url
  try {
    path = new URL(url, window.location.href).pathname
  } catch {
    /* not a URL: treat as a path */
  }
  if (parseRoute(path).name !== 'none') navigate(path)
  else window.location.assign(url)
}
