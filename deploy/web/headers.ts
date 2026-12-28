/**
 * owletly's web security headers: the ONE source of truth for the console, ops, checkout and the owletly.com site
 * (ADR-0016, ADR-0018, kb/architecture/security.md §2.1.1, kb/runbooks/web-hosting.md). Host-agnostic:
 *
 *  - `vite dev` and `vite preview` send these headers (deploy/web/vite.ts), so a page behaves locally as it will in
 *    production: framed nowhere, the console's Meta popup kept, the same CSP (dev adds only what Vite's HMR needs);
 *  - `vite build` puts the meta-tag CSP into index.html (a static host without headers still gets a strict policy) and
 *    writes dist/_headers for Netlify / Cloudflare Pages;
 *  - deploy/web/hosts.ts renders the same set for nginx, Caddy and Envoy (the reference files in deploy/web/hosts/).
 *
 * The header CSP is the meta-tag CSP plus what only a header can carry (`frame-ancestors`; a meta policy ignores it).
 * Browsers enforce both policies, so they must not drift apart: deploy/web/headers.test.ts fails if they do.
 *
 * Per app:
 *  - console: its CSP lives in apps/console/src/csp.ts (Meta's JS SDK for live Meta connect, pinned by its own test).
 *    COOP `same-origin-allow-popups`: Facebook Login for Business and WhatsApp Embedded Signup open Meta's dialog in a
 *    popup that must keep its opener (`same-origin` would cut it off).
 *  - ops: no third party but Google Fonts; COOP `same-origin`; no referrer outside ops; not indexed.
 *  - checkout (shopper pages: /o, /try, /play, /pay/sim): opened from chats as top-level pages, never embedded, so
 *    `frame-ancestors 'none'` (a framed "Confirm order" button is a clickjacking target); payments leave by top-level
 *    redirect, never by popup, so COOP `same-origin`; `no-referrer` (the link token is in the path); the try page's AR
 *    (model-viewer WebXR) keeps `xr-spatial-tracking` for itself; merchant images and 3D assets over https.
 *  - site (owletly.com, apps/site): static pages with no script at all, rendered at build time (the landing and the
 *    legal pages). Everything is 'none' but its own stylesheet, fonts and images; no form (the waitlist is an email
 *    link); indexed (the one public marketing page), never framed, COOP same-origin.
 */
import { consoleDirectives } from '../../apps/console/src/csp.js'

export const WEB_APPS = ['console', 'ops', 'checkout', 'site'] as const
export type WebApp = (typeof WEB_APPS)[number]

/** dev = `vite` (HMR), preview = `vite preview` of a production build over http, production = the real host (https). */
export type Stage = 'dev' | 'preview' | 'production'

export interface HeaderOptions {
  /** Origin of a cross-origin API (VITE_OWLETLY_API_URL at build time); '' when the API is same-origin. */
  apiOrigin?: string
  /** Default production. */
  stage?: Stage
  /**
   * The console's live Meta connect origins (Meta's JS SDK, its dialogs and XHR hosts; apps/console/src/csp.ts). Default
   * true. A deployment without live Meta builds with `OWLETLY_WEB_META=off` (deploy/web/vite.ts) and leaves Meta's script
   * out of the policy (founders NEW-15, kb/runbooks/deploy.md): the console loads the SDK in live mode only.
   */
  meta?: boolean
}

/** A CSP as ordered directives: [name, sources]. */
export type Directives = [name: string, sources: string[]][]

/** Directives a `<meta http-equiv>` policy ignores: only the header can carry them. */
export const HEADER_ONLY_DIRECTIVES = ['frame-ancestors'] as const

type Coop = 'same-origin' | 'same-origin-allow-popups'

interface AppPolicy {
  /** The CSP every response carries: the meta tag and the header (header-only directives are added separately). */
  csp: (apiOrigin: string, opts?: { meta?: boolean }) => Directives
  /** Who may frame the app (clickjacking): header only. */
  frameAncestors: string[]
  coop: Coop
  referrer: string
  /** Permissions-Policy features: '()' = nobody, '(self)' = this origin only. */
  permissions: Record<string, string>
  /** X-Robots-Tag (ops and the shopper pages are never indexed). */
  robots?: string
}

/** Powerful features none of the apps uses (camera, microphone, location, payment handlers, devices, ad topics). */
const DENY: Record<string, string> = {
  accelerometer: '()',
  'browsing-topics': '()',
  camera: '()',
  'display-capture': '()',
  geolocation: '()',
  gyroscope: '()',
  hid: '()',
  magnetometer: '()',
  microphone: '()',
  midi: '()',
  payment: '()',
  serial: '()',
  usb: '()',
}

const FONTS = {
  style: ["'self'", "'unsafe-inline'", 'https://fonts.googleapis.com'],
  font: ["'self'", 'https://fonts.gstatic.com'],
}

/** ops: same-origin only, Google Fonts; the API origin when it is cross-origin. */
function opsDirectives(apiOrigin: string): Directives {
  return [
    ['default-src', ["'self'"]],
    ['script-src', ["'self'"]],
    ['style-src', [...FONTS.style]],
    ['font-src', [...FONTS.font]],
    ['img-src', ["'self'", 'data:', 'blob:']],
    ['connect-src', ["'self'", ...(apiOrigin ? [apiOrigin] : [])]],
    ['base-uri', ["'self'"]],
    ['form-action', ["'self'"]],
    ['object-src', ["'none'"]],
  ]
}

/**
 * checkout: the try page loads merchant assets straight from their CDN (https only, try.md §10): models and decoders
 * over connect-src (plus blob: / data: for embedded textures that three.js reads back through fetch()), posters and
 * photos over img-src. model-viewer's Draco / KTX2 decoders compile WebAssembly inside blob: workers, hence
 * 'wasm-unsafe-eval' and worker-src blob: (never 'unsafe-eval'). An https API origin is already covered by https:.
 */
function checkoutDirectives(apiOrigin: string): Directives {
  return [
    ['default-src', ["'self'"]],
    ['script-src', ["'self'", "'wasm-unsafe-eval'"]],
    ['worker-src', ["'self'", 'blob:']],
    ['style-src', [...FONTS.style]],
    ['font-src', [...FONTS.font]],
    ['img-src', ["'self'", 'data:', 'blob:', 'https:']],
    // a plain-http API (a LAN test host) right after 'self', where every app puts it (deploy/web/configure.mjs moves it)
    ['connect-src', ["'self'", ...(apiOrigin && !apiOrigin.startsWith('https:') ? [apiOrigin] : []), 'https:', 'blob:', 'data:']],
    ['base-uri', ["'self'"]],
    ['form-action', ["'self'"]],
    ['object-src', ["'none'"]],
  ]
}

/**
 * site: no script, no connection, no form, no frame. Its CSS, self-hosted fonts and images come from its own origin
 * (inline SVG needs nothing; data: covers CSS-embedded images). Deliberately no script-src or connect-src: default-src
 * 'none' covers them, and nothing is added for dev either (the dev server renders the same static pages, no HMR).
 */
function siteDirectives(): Directives {
  return [
    ['default-src', ["'none'"]],
    ['style-src', ["'self'"]],
    ['font-src', ["'self'"]],
    ['img-src', ["'self'", 'data:']],
    ['base-uri', ["'none'"]],
    ['form-action', ["'none'"]],
  ]
}

const POLICIES: Record<WebApp, AppPolicy> = {
  console: {
    csp: (apiOrigin, { meta = true } = {}) => consoleDirectives({ apiOrigin, meta }),
    frameAncestors: ["'none'"],
    coop: 'same-origin-allow-popups',
    referrer: 'strict-origin-when-cross-origin',
    // for this origin only, the POS app's devices (track B4, D-1680): the camera scans barcodes (BarcodeDetector or
    // zxing), WebUSB reaches the till's ESC/POS receipt printer and its cash drawer (Web Bluetooth needs no entry: its
    // default is this origin). The keyboard-wedge scanner needs nothing. Every other powerful feature stays off.
    permissions: { ...DENY, camera: '(self)', usb: '(self)', 'xr-spatial-tracking': '()' },
  },
  ops: {
    csp: opsDirectives,
    frameAncestors: ["'none'"],
    coop: 'same-origin',
    referrer: 'same-origin',
    permissions: { ...DENY, 'xr-spatial-tracking': '()' },
    robots: 'noindex, nofollow',
  },
  checkout: {
    csp: checkoutDirectives,
    frameAncestors: ["'none'"],
    coop: 'same-origin',
    referrer: 'no-referrer',
    permissions: { ...DENY, 'xr-spatial-tracking': '(self)' },
    robots: 'noindex, nofollow',
  },
  site: {
    csp: siteDirectives,
    frameAncestors: ["'none'"],
    coop: 'same-origin',
    referrer: 'strict-origin-when-cross-origin',
    permissions: { ...DENY, 'xr-spatial-tracking': '()' },
  },
}

/** HSTS on the production host only (https; ADR-0018 puts TLS at the edge). One year, this host and its subdomains. */
export const HSTS = 'max-age=31536000; includeSubDomains'

export const cspString = (d: Directives): string => d.map(([name, sources]) => `${name} ${sources.join(' ')}`).join('; ')

/** Parses a policy string back into directives (for tests and checks; the first occurrence of a directive wins). */
export function parseCsp(policy: string): Directives {
  const out: Directives = []
  for (const part of policy.split(';')) {
    const [name, ...sources] = part.trim().split(/\s+/)
    if (name && !out.some(([n]) => n === name.toLowerCase())) out.push([name.toLowerCase(), sources])
  }
  return out
}

/** The policy of the `<meta http-equiv="Content-Security-Policy">` tag in a production build. */
export function metaDirectives(app: WebApp, { apiOrigin = '', meta = true }: HeaderOptions = {}): Directives {
  return POLICIES[app].csp(apiOrigin, { meta })
}

/**
 * The policy of the Content-Security-Policy header: the meta policy plus `frame-ancestors`. In dev, Vite needs an inline
 * module script (React Fast Refresh's preamble) and its HMR websocket, so dev adds 'unsafe-inline' to script-src and
 * ws: / wss: to connect-src; nothing else differs.
 */
export function headerDirectives(app: WebApp, opts: HeaderOptions = {}): Directives {
  const d: Directives = metaDirectives(app, opts).map(([n, s]) => [n, [...s]])
  if (opts.stage === 'dev') {
    for (const [name, sources] of d) {
      if (name === 'script-src') sources.push("'unsafe-inline'")
      if (name === 'connect-src') sources.push('ws:', 'wss:')
    }
  }
  d.push(['frame-ancestors', [...POLICIES[app].frameAncestors]])
  return d
}

const permissionsPolicy = (app: WebApp): string =>
  Object.entries(POLICIES[app].permissions)
    .map(([feature, allow]) => `${feature}=${allow}`)
    .join(', ')

/** Every security header the app's responses carry at this stage, in order. Names are canonical (Title-Case). */
export function securityHeaders(app: WebApp, opts: HeaderOptions = {}): [name: string, value: string][] {
  const p = POLICIES[app]
  const stage = opts.stage ?? 'production'
  const h: [string, string][] = [
    ['Content-Security-Policy', cspString(headerDirectives(app, { ...opts, stage }))],
    ['Cross-Origin-Opener-Policy', p.coop],
  ]
  // legacy fallback for old Android WebViews that predate frame-ancestors (newer browsers ignore it when both exist);
  // it can only say "nobody" or "this origin"
  const fa = p.frameAncestors.join(' ')
  if (fa === "'none'" || fa === "'self'") h.push(['X-Frame-Options', fa === "'none'" ? 'DENY' : 'SAMEORIGIN'])
  h.push(['X-Content-Type-Options', 'nosniff'], ['Referrer-Policy', p.referrer], ['Permissions-Policy', permissionsPolicy(app)])
  if (p.robots) h.push(['X-Robots-Tag', p.robots])
  if (stage === 'production') h.push(['Strict-Transport-Security', HSTS])
  return h
}

/**
 * Caching (kb/runbooks/web-hosting.md §1): Vite's content-hashed files under /assets/ are cached for a year and never
 * revalidated; everything else (index.html above all, deep links get it too) revalidates on every use, or a deploy would
 * leave browsers on an index.html whose chunks are gone. Every host config sends exactly these values.
 */
export const ASSET_PATH = '/assets/'
export const ASSET_CACHE = 'public, max-age=31536000, immutable'
export const HTML_CACHE = 'no-cache'
/**
 * What Netlify and Cloudflare Pages send when `_headers` sets no Cache-Control (both document it): it revalidates every
 * use too. `_headers` cannot give index.html HTML_CACHE: a rule cannot leave /assets/ out, and both hosts join the
 * values of every rule that matches a path, so a Cache-Control under `/*` would end up inside the assets' one.
 */
export const PAGES_DEFAULT_CACHE = 'public, max-age=0, must-revalidate'

/**
 * The API origin a build calls (VITE_OWLETLY_API_URL), '' when the API is same-origin. Throws on a malformed URL and on
 * one with a path, a query or a fragment: owletly-core sits at the root of its own origin (hosting-topology.md EDGE-13),
 * and the client joins request paths to the value as it is. A trailing slash is fine.
 */
export function apiOriginOf(url: string | undefined | null): string {
  if (!url || !url.trim()) return ''
  const u = new URL(url.trim())
  if ((u.protocol !== 'https:' && u.protocol !== 'http:') || u.pathname.replace(/\/+$/, '') !== '' || u.search || u.hash || u.username || u.password || /[?#]/.test(url)) {
    throw new Error(`VITE_OWLETLY_API_URL must be an http(s) origin with no path (the API sits at the root of its own origin), got ${JSON.stringify(url)}`)
  }
  return u.origin
}
