import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router'
import { OwletlyProvider } from '@owletly/sdk/react'
import { ToastProvider, initTheme } from '@owletly/ui'
import { auth, client, queryClient, THEME_KEY } from './app/owletly'
import { runtime } from './app/runtime'
import { createRouter } from './app/router'
import { installChunkRecovery } from './app/chunkRecovery'
import { ApiReachabilityBanner } from './shell/ApiReachability'
import './index.css'

initTheme(THEME_KEY, 'light')
installChunkRecovery() // a chunk of an older version gone after a deploy: reload once (web-hosting.md §6)

const root = document.getElementById('root')
if (!root) throw new Error('#root missing from index.html')

// The shareable demo only (VITE_OWLETLY_DEMO=1, apps/demo, kb/runbooks/demo.md): the recorded API, the demo owner
// signed in (the router then follows the demo's base, /app/). Every other build drops this line and never loads apps/demo.
if (import.meta.env.VITE_OWLETLY_DEMO === '1') await (await import('@owletly/demo/console')).startConsoleDemo({ auth })

// under the build's base path (/ in production, /app/ in the demo; hosting-topology.md WEB-7)
const appRouter = createRouter()

createRoot(root).render(
  <StrictMode>
    <OwletlyProvider client={client} auth={auth} queryClient={queryClient}>
      <ToastProvider>
        {/* a cross-origin API that does not answer this site, a page older than its host's configuration, or a host
            whose configuration and page disagree: said once, at the top (hosting-topology.md WEB-10, WEB-2) */}
        <ApiReachabilityBanner baseUrl={client.baseUrl} stale={runtime.stale} configMismatch={runtime.configMismatch} />
        <RouterProvider router={appRouter} />
      </ToastProvider>
    </OwletlyProvider>
  </StrictMode>,
)
