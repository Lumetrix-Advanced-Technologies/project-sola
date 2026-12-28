/**
 * What the console and ops (src/app/runtime.ts, src/app/router.tsx) share to run from one build at any base path and
 * against any API (kb/architecture/hosting-topology.md WEB-2, WEB-7, WEB-8; kb/runbooks/web-hosting.md §3.3). Browser
 * code (no Node import, no package: the result fits @owletly/sdk's loadRuntimeConfig), kept with the rest of the web
 * apps' hosting rather than in the SDK's public surface.
 */

/** The runtime file, next to index.html (RUNTIME_CONFIG_FILE in packages/sdk/src/runtime.ts, CONFIG_FILE in configure.mjs). */
const RUNTIME_CONFIG_FILE = 'owletly-config.json'

/**
 * The router's basename (WEB-7): the build's base path (`vite build --base /app/`, import.meta.env.BASE_URL) without its
 * trailing slash, so the same build works at the root of a host or under a path (one CDN domain serving /app/ and
 * /ops/, a reverse proxy under a prefix, the shareable demo). None at the root, and none for a relative base ('./'),
 * which a single-page app's routes cannot use.
 */
export function basenameOf(base: string): string | undefined {
  if (!base || base.startsWith('.')) return undefined
  return `/${base.replace(/^\/+|\/+$/g, '')}`.replace(/^\/$/, '') || undefined
}

/** The part of a Vite build's import.meta.env the runtime configuration reads. */
interface AppBuildEnv {
  readonly PROD: boolean
  readonly BASE_URL: string
  readonly VITE_OWLETLY_DEMO?: string
  readonly VITE_OWLETLY_API_URL?: string
  readonly VITE_OWLETLY_CONSOLE_URL?: string
  readonly VITE_OWLETLY_SITE_URL?: string
  readonly VITE_OWLETLY_CHECKOUT_URL?: string
}

/**
 * loadRuntimeConfig's build values and file locations for an app's build: a production build fetches
 * `owletly-config.json` next to its index.html (every build writes it; `deploy/web/configure.mjs` rewrites it on a
 * host, so one build serves any API) and falls back per key to the build's VITE_OWLETLY_* values. Dev, tests and the
 * shareable demo read the build values only.
 */
export function appRuntimeConfig(env: AppBuildEnv): {
  build: Record<'apiUrl' | 'consoleUrl' | 'siteUrl' | 'checkoutUrl', string | undefined>
  url: string | undefined
  pageUrl: string
} {
  return {
    build: {
      apiUrl: env.VITE_OWLETLY_API_URL,
      consoleUrl: env.VITE_OWLETLY_CONSOLE_URL,
      siteUrl: env.VITE_OWLETLY_SITE_URL,
      checkoutUrl: env.VITE_OWLETLY_CHECKOUT_URL,
    },
    url: env.PROD && env.VITE_OWLETLY_DEMO !== '1' ? `${env.BASE_URL}${RUNTIME_CONFIG_FILE}` : undefined,
    // read again only when the file names another API than this page: an older page (stale) or a misconfigured host
    pageUrl: `${env.BASE_URL}index.html`,
  }
}

/** Says on the console what an operator must fix: values left out, or a host whose file and page name different APIs. */
export function reportRuntimeConfig(runtime: { ignored: string[]; configMismatch: boolean; apiUrl: string }): void {
  if (runtime.ignored.length > 0) {
    console.warn(`owletly: ${RUNTIME_CONFIG_FILE}: ignored ${runtime.ignored.join(', ')} (not an http(s) URL; the API URL must be an origin)`)
  }
  if (runtime.configMismatch) {
    console.error(
      `owletly: ${RUNTIME_CONFIG_FILE} names another API than this page allows (${runtime.apiUrl || 'this origin'}): ` +
        'run deploy/web/configure.mjs on this site (kb/runbooks/web-hosting.md §3.3)',
    )
  }
}
