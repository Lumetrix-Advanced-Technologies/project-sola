import { createAuthStore, createClient } from '@owletly/sdk'
import { createOwletlyQueryClient } from '@owletly/sdk/react'
import { runtime } from './runtime'

/** Ops singletons: one session, one API client, one query cache. */
export const auth = createAuthStore({ storageKey: 'owletly.ops.session' })

export const queryClient = createOwletlyQueryClient()

export const client = createClient({
  // owletly-config.json, else the build's VITE_OWLETLY_API_URL (./runtime.ts); '' is the same origin (Vite proxies
  // /ops, /v1, /public and /hooks to owletly-core in dev; production serves ops same-origin only, A-13)
  baseUrl: runtime.apiUrl,
  getToken: () => auth.getToken(),
  onUnauthorized: () => {
    auth.clear()
    queryClient.clear()
  },
})

export const THEME_KEY = 'owletly.ops.theme'
