import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createClient } from '@owletly/sdk'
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
 * Public pages carry no credentials: every call is `auth: false` and the link token is the only secret.
 * Same origin by default (the dev / preview proxy, or a reverse proxy in production).
 */
const client = createClient({ baseUrl: import.meta.env.VITE_OWLETLY_API_URL ?? '', timeoutMs: 20_000, retries: 1 })

createRoot(root).render(
  <StrictMode>
    <OwletlyProvider client={client}>
      <App />
    </OwletlyProvider>
  </StrictMode>,
)
