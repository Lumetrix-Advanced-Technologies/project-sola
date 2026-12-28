import { createAuthStore, createClient } from '@owletly/sdk'
import { createOwletlyQueryClient } from '@owletly/sdk/react'
import { runtime } from './runtime'
import { setSignOutReason } from './signout'
import { errorTrail } from './errorTrail'
import { watchTillSession } from '../pos/lib/signin'

/** Console singletons: one session, one API client, one query cache. */
export const auth = createAuthStore({ storageKey: 'owletly.console.session' })

export const queryClient = createOwletlyQueryClient()

export const client = createClient({
  // owletly-config.json, else the build's VITE_OWLETLY_API_URL (./runtime.ts); '' is the same origin (Vite proxies
  // /v1, /public and /hooks to owletly-core in dev)
  baseUrl: runtime.apiUrl,
  getToken: () => auth.getToken(),
  // failed calls are remembered (codes and request ids only) for the next feedback report's context
  fetch: errorTrail.fetch((input, init) => globalThis.fetch(input, init)),
  onUnauthorized: (err) => {
    // taken off the alpha's access list (A-14): the sign-in page says so instead of a bare sign-in form
    setSignOutReason(err.code)
    auth.clear()
    queryClient.clear()
  },
})

// a till keeps selling offline once its sign-in has run out, never after a sign-out (BUG-1333, pos/lib/signin.ts)
watchTillSession(auth)

export const THEME_KEY = 'owletly.console.theme'
