import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router'
import { OwletlyProvider } from '@owletly/sdk/react'
import { ToastProvider, initTheme } from '@owletly/ui'
import { auth, client, queryClient, THEME_KEY } from './app/owletly'
import { router } from './app/router'
import { AccessReasonProvider } from './lib/access'
import './index.css'

initTheme(THEME_KEY, 'dark')

const root = document.getElementById('root')
if (!root) throw new Error('#root missing from index.html')

// The shareable demo only (VITE_OWLETLY_DEMO=1, apps/demo, kb/runbooks/demo.md): the recorded API, the demo operator
// signed in and the router under /ops/. Every other build drops this line and never loads apps/demo.
const appRouter = import.meta.env.VITE_OWLETLY_DEMO === '1' ? await (await import('@owletly/demo/ops')).startOpsDemo({ auth, router }) : router

createRoot(root).render(
  <StrictMode>
    <OwletlyProvider client={client} auth={auth} queryClient={queryClient}>
      <AccessReasonProvider>
        <ToastProvider>
          <RouterProvider router={appRouter} />
        </ToastProvider>
      </AccessReasonProvider>
    </OwletlyProvider>
  </StrictMode>,
)
