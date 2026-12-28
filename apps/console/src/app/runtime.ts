import { loadRuntimeConfig, pageApiOrigin, RUNTIME_CONFIG_FILE } from '@owletly/sdk'

/**
 * Where the console finds its API and its sibling apps, read before anything else runs (kb/architecture/hosting-topology.md
 * WEB-2, WEB-8; kb/runbooks/web-hosting.md §3.3): a production build fetches `owletly-config.json` next to its index.html
 * (every build writes it; `deploy/web/configure.mjs` rewrites it on a host, so one build serves any API), and falls
 * back per key to the build's VITE_OWLETLY_* values. The API is the one index.html names first (`<meta
 * name="owletly-api-origin">`, moved by configure.mjs with the page's policy), so a slow or failed fetch never sends the
 * app to the API it was built for. Dev, tests and the shareable demo read the build values only.
 */
export const runtime = await loadRuntimeConfig({
  build: {
    apiUrl: import.meta.env.VITE_OWLETLY_API_URL,
    consoleUrl: import.meta.env.VITE_OWLETLY_CONSOLE_URL,
    siteUrl: import.meta.env.VITE_OWLETLY_SITE_URL,
    checkoutUrl: import.meta.env.VITE_OWLETLY_CHECKOUT_URL,
  },
  page: pageApiOrigin(),
  url: import.meta.env.PROD && import.meta.env.VITE_OWLETLY_DEMO !== '1' ? `${import.meta.env.BASE_URL}${RUNTIME_CONFIG_FILE}` : undefined,
  // read again only when the file names another API than this page: an older page (stale) or a misconfigured host
  pageUrl: `${import.meta.env.BASE_URL}index.html`,
  // the POS till's pages come from the service worker's precache (src/pos/lib/sw.ts)
  servedByWorker: typeof navigator !== 'undefined' && !!navigator.serviceWorker?.controller,
  storageKey: 'owletly.console.runtime-config',
})

if (runtime.ignored.length > 0) console.warn(`owletly: ${RUNTIME_CONFIG_FILE}: ignored ${runtime.ignored.join(', ')} (not an http(s) URL; the API URL must be an origin)`)
if (runtime.configMismatch) console.error(`owletly: ${RUNTIME_CONFIG_FILE} names another API than this page allows (${runtime.apiUrl || 'this origin'}): run deploy/web/configure.mjs on this site (kb/runbooks/web-hosting.md §3.3)`)
