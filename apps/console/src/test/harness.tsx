import type { ReactNode } from 'react'
import { vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router'
import { render } from '@testing-library/react'
import { createAuthStore, createClient } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'

interface Call {
  method: string
  path: string
  body: unknown
  headers: Record<string, string>
  /** fetch `credentials` (the SDK sends 'include' only on connect's Start and reconnect to a cross-origin API). */
  credentials?: RequestCredentials
}

export type Handler = (req: { method: string; path: string; url: URL; body: unknown }) => { status?: number; body: unknown } | undefined

const b64 = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_')

/** An owner of the workspace: every permission. */
export const OWNER = { roles: ['owner'], permissions: ['*'] }

/** A signed-in session whose token carries `roles` (the shell falls back to them when /me is refused). */
export function fakeAuth(roles: string[]) {
  const auth = createAuthStore({ persist: false })
  auth.setToken(`${b64({ alg: 'none' })}.${b64({ sub: 'u1', tid: 't1', roles, exp: Math.floor(Date.now() / 1000) + 3600 })}.sig`)
  return auth
}

/** The /me answer for a workspace on a pack. */
export function me(opts: { roles: string[]; permissions: string[]; pack: 'BD' | 'INTL'; timezone?: string; branch_ids?: string[] | null }) {
  const bd = opts.pack === 'BD'
  return {
    user: { id: 'u1', email: 'owner@test', name: 'Owner', is_platform_admin: false, created_at: '', last_login_at: null },
    api_key: null,
    tenant: {
      id: 't1',
      slug: 'shop',
      name: bd ? 'Dhaka Threads Ltd.' : 'Harbour Goods Pty Ltd',
      country: bd ? 'BD' : 'AU',
      currency: bd ? 'BDT' : 'AUD',
      timezone: opts.timezone ?? (bd ? 'Asia/Dhaka' : 'Australia/Sydney'),
      locale: 'en',
      pack: {
        code: opts.pack,
        name: bd ? 'Bangladesh' : 'International',
        version: '1',
        checkout_methods: bd ? ['cod', 'bkash'] : ['card'],
        default_checkout_method: bd ? 'cod' : 'card',
        checkout_payment_providers: bd ? ['bkash'] : ['stripe'],
        default_checkout_provider: bd ? 'bkash' : 'stripe',
        cash_on_delivery: bd,
        cards_at_checkout: !bd,
        billing_rail: bd ? 'bkash' : 'stripe',
        billing_currency: bd ? 'BDT' : 'AUD',
      },
    },
    tenants: [],
    roles: opts.roles,
    permissions: opts.permissions,
    platform_admin: false,
    modules: [],
    // the branches the session is narrowed to (B2); null = every branch
    branch_ids: opts.branch_ids ?? null,
  }
}

/** Fake owletly-core: routes by handler; unknown paths answer 404 problem+json. Records every call. */
export function fakeApi(handlers: Handler[]) {
  const calls: Call[] = []
  const json = (status: number, body: unknown) =>
    new Response(status === 204 ? null : JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://core.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    const headers = Object.fromEntries(new Headers(init?.headers).entries())
    calls.push({ method, path: url.pathname + url.search, body, headers, credentials: init?.credentials })
    for (const h of handlers) {
      const r = h({ method, path: url.pathname, url, body })
      if (r) return json(r.status ?? 200, r.body)
    }
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://core.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

/** Renders `ui` at `path` inside the providers the console gives every page. */
export function renderAt(ui: ReactNode, opts: { path: string; route?: string; client: ReturnType<typeof fakeApi>['client']; roles: string[] }) {
  const auth = fakeAuth(opts.roles)
  const qc = createOwletlyQueryClient()
  return render(
    <MemoryRouter initialEntries={[opts.path]}>
      <OwletlyProvider client={opts.client} auth={auth} queryClient={qc}>
        <ToastProvider>
          <Routes>
            <Route path={opts.route ?? '*'} element={ui} />
            <Route path="*" element={<p>elsewhere</p>} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
}
