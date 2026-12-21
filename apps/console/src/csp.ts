/**
 * The console's Content-Security-Policy directives. deploy/web/headers.ts is the one source of truth for the web apps'
 * security headers (kb/runbooks/web-hosting.md): it takes these directives as POLICIES.console and renders everything
 * from them, so nothing else in the console sets a policy (deploy/web/headers.test.ts fails if vite.config.ts does):
 *  - the `<meta http-equiv>` tag in production builds, and the Content-Security-Policy header (this policy plus
 *    `frame-ancestors 'none'`, which a meta policy ignores) on the dev and preview servers (deploy/web/vite.ts), in
 *    dist/_headers and in the nginx, Caddy and Envoy configs (deploy/web/hosts.ts, deploy/web/hosts/console/);
 *  - in dev only, what Vite's HMR needs on top: 'unsafe-inline' script (React Fast Refresh's preamble), ws: / wss:;
 *  - the opener policy: `same-origin-allow-popups`, because Meta's dialog opens in a popup that must keep its opener
 *    (`same-origin` would cut it off).
 * This file holds the directives because they are the console's own: the Meta origins live Meta connect needs.
 *
 * Strict by default (security.md threat T: `script-src 'self'`, no inline script, no eval). The only third party is
 * Meta, and only what live Meta connect needs (kb/architecture/integrations/meta.md §4-§5): Facebook Login for Business
 * and WhatsApp Embedded Signup v4 run through the Facebook JS SDK (connect/lib/metaSdk.ts), which
 *  - loads from connect.facebook.net/en_US/ (sdk.js, then its own hashed sdk.js?hash=… bundle): script-src;
 *  - opens Meta's dialog in a popup (not governed by CSP) or, on some phones and in-app browsers, in an iframe on
 *    www / web / business.facebook.com: frame-src;
 *  - checks the login status and reports its own errors over XHR to those hosts, graph.facebook.com and
 *    connect.facebook.net: connect-src.
 * Embedded Signup posts its WA_EMBEDDED_SIGNUP messages from the same facebook.com origins (metaSdk META_ORIGINS);
 * postMessage itself needs no CSP. img-src stays first-party: a blocked SDK log pixel does not break the login.
 *
 * src/csp.test.ts pins the policy; deploy/web/headers.test.ts checks the console sends exactly it, as meta tag and
 * header. `npm run build -w @owletly/console` then `npm run preview -w @owletly/console` serves it for a browser check.
 */

/** Where the Facebook JS SDK lives. A path source: it matches /en_US/sdk.js and nothing outside /en_US/. */
export const META_SCRIPT_SOURCE = 'https://connect.facebook.net/en_US/'
/** Meta's dialog origins (Facebook Login for Business, WhatsApp Embedded Signup). */
export const META_FRAME_SOURCES = ['https://www.facebook.com', 'https://web.facebook.com', 'https://business.facebook.com'] as const
/** What the SDK calls over XHR / fetch / sendBeacon. */
export const META_CONNECT_SOURCES = [...META_FRAME_SOURCES, 'https://graph.facebook.com', 'https://connect.facebook.net'] as const

export interface PolicyOptions {
  /** Origin of a cross-origin API (VITE_OWLETLY_API_URL at build time); '' when the API is same-origin. */
  apiOrigin?: string
  /** Allow live Meta connect (default true). */
  meta?: boolean
}

/** The policy's directives, in order. */
export function consoleDirectives({ apiOrigin = '', meta = true }: PolicyOptions = {}): [string, string[]][] {
  const m = <T extends readonly string[]>(xs: T) => (meta ? [...xs] : [])
  return [
    ['default-src', ["'self'"]],
    ['script-src', ["'self'", ...(meta ? [META_SCRIPT_SOURCE] : [])]],
    ['style-src', ["'self'", "'unsafe-inline'", 'https://fonts.googleapis.com']],
    ['font-src', ["'self'", 'https://fonts.gstatic.com']],
    ['img-src', ["'self'", 'data:', 'blob:']],
    ['connect-src', ["'self'", ...(apiOrigin ? [apiOrigin] : []), ...m(META_CONNECT_SOURCES)]],
    ['frame-src', ["'self'", ...m(META_FRAME_SOURCES)]],
    ['base-uri', ["'self'"]],
    ['form-action', ["'self'"]],
    ['object-src', ["'none'"]],
  ]
}

/** The policy as one string, as the meta tag and (with frame-ancestors) the header carry it (deploy/web/headers.ts). */
export function consolePolicy(opts: PolicyOptions = {}): string {
  return consoleDirectives(opts)
    .map(([name, sources]) => `${name} ${sources.join(' ')}`)
    .join('; ')
}
