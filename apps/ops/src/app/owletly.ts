import { createAuthStore, createClient } from '@owletly/sdk'
import { createOwletlyQueryClient } from '@owletly/sdk/react'

/** Ops singletons: one session, one API client, one query cache. */
export const auth = createAuthStore({ storageKey: 'owletly.ops.session' })

export const queryClient = createOwletlyQueryClient()

export const client = createClient({
  // Same origin: Vite proxies /ops, /v1, /public and /hooks to owletly-core in dev.
  baseUrl: import.meta.env.VITE_OWLETLY_API_URL ?? '',
  getToken: () => auth.getToken(),
  onUnauthorized: () => {
    auth.clear()
    queryClient.clear()
  },
})

export const THEME_KEY = 'owletly.ops.theme'
