import { createAuthStore, createClient } from '@sola/sdk'
import { createSolaQueryClient } from '@sola/sdk/react'

/** Console singletons: one session, one API client, one query cache. */
export const auth = createAuthStore({ storageKey: 'sola.console.session' })

export const queryClient = createSolaQueryClient()

export const client = createClient({
  // Same origin: Vite proxies /v1, /public and /hooks to sola-core in dev.
  baseUrl: import.meta.env.VITE_SOLA_API_URL ?? '',
  getToken: () => auth.getToken(),
  onUnauthorized: () => {
    auth.clear()
    queryClient.clear()
  },
})

export const THEME_KEY = 'sola.console.theme'
