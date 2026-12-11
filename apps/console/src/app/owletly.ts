import { createAuthStore, createClient } from '@owletly/sdk'
import { createOwletlyQueryClient } from '@owletly/sdk/react'
import { setSignOutReason } from './signout'

/** Console singletons: one session, one API client, one query cache. */
export const auth = createAuthStore({ storageKey: 'owletly.console.session' })

export const queryClient = createOwletlyQueryClient()

export const client = createClient({
  // Same origin: Vite proxies /v1, /public and /hooks to owletly-core in dev.
  baseUrl: import.meta.env.VITE_OWLETLY_API_URL ?? '',
  getToken: () => auth.getToken(),
  onUnauthorized: (err) => {
    // taken off the alpha's access list (A-14): the sign-in page says so instead of a bare sign-in form
    setSignOutReason(err.code)
    auth.clear()
    queryClient.clear()
  },
})

export const THEME_KEY = 'owletly.console.theme'
