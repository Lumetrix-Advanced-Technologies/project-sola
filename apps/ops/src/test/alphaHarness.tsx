import type { ReactNode } from 'react'
import { vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router'
import { render } from '@testing-library/react'
import { createAuthStore, createClient, type AuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'

export interface Call {
  method: string
  path: string
  body: unknown
  headers: Record<string, string>
  query: URLSearchParams
}
export type Handler = (req: { method: string; path: string; body: unknown; headers: Record<string, string>; query: URLSearchParams }) => { status?: number; body: unknown } | undefined

const b64 = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_')
/** A JWT-shaped token with these claims (the apps only decode it). */
export const tokenWith = (claims: Record<string, unknown>) => `${b64({ alg: 'none' })}.${b64({ sub: 'u1', exp: Math.floor(Date.now() / 1000) + 3600, ...claims })}.sig`

export const problem = (status: number, code: string) => ({ status, body: { type: `urn:Owletly:problem:${code}`, title: code, status, code, detail: code } })

/** Fake owletly-core for ops pages: handlers in order, anything else 404. Records every call with its headers. */
export function fakeCore(handlers: Handler[]) {
  const calls: Call[] = []
  const json = (status: number, body: unknown) =>
    new Response(status === 204 ? null : JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    const headers = Object.fromEntries(new Headers(init?.headers).entries())
    calls.push({ method, path: url.pathname, body, headers, query: url.searchParams })
    for (const h of handlers) {
      const r = h({ method, path: url.pathname, body, headers, query: url.searchParams })
      if (r) return json(r.status ?? 200, r.body)
    }
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

export function renderOps(ui: ReactNode, opts: { core: ReturnType<typeof fakeCore>; path?: string; route?: string; auth?: AuthStore }) {
  const auth = opts.auth ?? createAuthStore({ persist: false })
  render(
    <MemoryRouter initialEntries={[opts.path ?? '/']}>
      <OwletlyProvider client={opts.core.client} auth={auth} queryClient={createOwletlyQueryClient()}>
        <ToastProvider>
          <Routes>
            <Route path={opts.route ?? '*'} element={ui} />
            <Route path="/" element={<p>ops home</p>} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return { auth }
}

/** The operator behind the session, with these permissions. */
export const opsMe = (permissions: string[]): Handler => ({ path }) =>
  path === '/ops/v1/me' ? { body: { user_id: 'u1', name: 'Ops lead', email: 'ops@owletly.com', read_only: false, permissions } } : undefined

/** A manifest action's result (POST /ops/v1/modules/{m}/actions/{key}). */
export const opsAction = (key: string, result: unknown | ((body: { input: Record<string, unknown>; tenant_id: string | null; confirm?: boolean; reason?: string }) => unknown)): Handler => ({ path, method, body }) =>
  method === 'POST' && path.endsWith(`/actions/${key}`)
    ? { body: { action: key, module_id: key.split('.')[0], ok: true, result: typeof result === 'function' ? (result as (b: unknown) => unknown)(body) : result, tenant_id: null, dangerous: false, duration_ms: 3 } }
    : undefined

/** POSTs and PATCHes to the given action keys (what an operator changed). */
export const actionCalls = (calls: Call[], key: string) => calls.filter((c) => c.method === 'POST' && c.path.endsWith(`/actions/${key}`))

/** jsdom has no <dialog> modal methods. */
export function stubDialogs() {
  const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
}
