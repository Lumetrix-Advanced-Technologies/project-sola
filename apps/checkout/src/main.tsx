import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createClient, loadRuntimeConfig, pageApiOrigin, RUNTIME_CONFIG_FILE } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import { App } from './App'
import { initialLang } from './lib/lang'
import { initTheme } from './lib/theme'
import './index.css'

const root = document.getElementById('root')
if (!root) throw new Error('#root missing from index.html')

document.documentElement.lang = initialLang()
initTheme()

// The shareable demo only (VITE_OWLETLY_DEMO=1, apps/demo, kb/runbooks/demo.md): the recorded API and the demo payment
// link under /pay/. Every other build drops this line and never loads apps/demo.
if (import.meta.env.VITE_OWLETLY_DEMO === '1') await (await import('@owletly/demo/checkout')).startCheckoutDemo()

/**
 * Where the API is, read before the client exists (kb/architecture/hosting-topology.md WEB-2; web-hosting.md §3.3): a
 * production build fetches owletly-config.json next to its index.html (deploy/web/configure.mjs rewrites it on a host),
 * falling back to the build's VITE_OWLETLY_API_URL; the API index.html names (<meta name="owletly-api-origin">, moved by
 * configure.mjs with the page's policy) comes first. Dev, tests and the demo read the build value only.
 */
const runtime = await loadRuntimeConfig({
  build: { apiUrl: import.meta.env.VITE_OWLETLY_API_URL, consoleUrl: import.meta.env.VITE_OWLETLY_CONSOLE_URL, siteUrl: import.meta.env.VITE_OWLETLY_SITE_URL },
  page: pageApiOrigin(),
  url: import.meta.env.PROD && import.meta.env.VITE_OWLETLY_DEMO !== '1' ? `${import.meta.env.BASE_URL}${RUNTIME_CONFIG_FILE}` : undefined,
  // read again only when the file names another API than this page (no service worker here: a mismatch is the host's)
  pageUrl: `${import.meta.env.BASE_URL}index.html`,
  storageKey: 'owletly.checkout.runtime-config',
})
if (runtime.configMismatch || runtime.stale) {
  console.error(
    `owletly: ${RUNTIME_CONFIG_FILE} names another API than this page allows (${runtime.apiUrl || 'this origin'}): ` +
      'run deploy/web/configure.mjs on this site (kb/runbooks/web-hosting.md §3.3)',
  )
}

/**
 * Public pages carry no credentials: every call is `auth: false` and the link token is the only secret.
 * Same origin by default (the dev / preview proxy, or a reverse proxy in production).
 */
const client = createClient({ baseUrl: runtime.apiUrl, timeoutMs: 20_000, retries: 1 })

createRoot(root).render(
  <StrictMode>
    <OwletlyProvider client={client}>
      <App />
    </OwletlyProvider>
  </StrictMode>,
)
