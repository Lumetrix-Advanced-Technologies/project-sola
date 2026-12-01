import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createClient } from '@sola/sdk'
import { SolaProvider } from '@sola/sdk/react'
import { App } from './App'
import { initialLang } from './lib/lang'
import { initTheme } from './lib/theme'
import './index.css'

const root = document.getElementById('root')
if (!root) throw new Error('#root missing from index.html')

document.documentElement.lang = initialLang()
initTheme()

/**
 * Public pages carry no credentials: every call is `auth: false` and the link token is the only secret.
 * Same origin by default (the dev / preview proxy, or a reverse proxy in production).
 */
const client = createClient({ baseUrl: import.meta.env.VITE_SOLA_API_URL ?? '', timeoutMs: 20_000, retries: 1 })

createRoot(root).render(
  <StrictMode>
    <SolaProvider client={client}>
      <App />
    </SolaProvider>
  </StrictMode>,
)
