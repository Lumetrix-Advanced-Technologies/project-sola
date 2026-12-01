import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router'
import { SolaProvider } from '@sola/sdk/react'
import { ToastProvider, initTheme } from '@sola/ui'
import { auth, client, queryClient, THEME_KEY } from './app/sola'
import { router } from './app/router'
import { AccessReasonProvider } from './lib/access'
import './index.css'

initTheme(THEME_KEY, 'dark')

const root = document.getElementById('root')
if (!root) throw new Error('#root missing from index.html')

createRoot(root).render(
  <StrictMode>
    <SolaProvider client={client} auth={auth} queryClient={queryClient}>
      <AccessReasonProvider>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </AccessReasonProvider>
    </SolaProvider>
  </StrictMode>,
)
