import { loadRuntimeConfig, pageApiOrigin } from '@owletly/sdk'
import { appRuntimeConfig, reportRuntimeConfig } from '../../../../deploy/web/runtime'

/**
 * Where the console finds its API and its sibling apps, read before anything else runs (kb/architecture/hosting-topology.md
 * WEB-2, WEB-8; kb/runbooks/web-hosting.md §3.3): a production build fetches `owletly-config.json` next to its index.html
 * (every build writes it; `deploy/web/configure.mjs` rewrites it on a host, so one build serves any API), and falls
 * back per key to the build's VITE_OWLETLY_* values. The API is the one index.html names first (`<meta
 * name="owletly-api-origin">`, moved by configure.mjs with the page's policy), so a slow or failed fetch never sends the
 * app to the API it was built for. Dev, tests and the shareable demo read the build values only (deploy/web/runtime.ts).
 */
export const runtime = await loadRuntimeConfig({
  ...appRuntimeConfig(import.meta.env),
  page: pageApiOrigin(),
  // the POS till's pages come from the service worker's precache (src/pos/lib/sw.ts)
  servedByWorker: typeof navigator !== 'undefined' && !!navigator.serviceWorker?.controller,
  storageKey: 'owletly.console.runtime-config',
})

reportRuntimeConfig(runtime)
