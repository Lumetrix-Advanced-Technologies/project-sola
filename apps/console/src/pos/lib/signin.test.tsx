import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { takeSignOutReason } from '../../app/signout'
import { fakeApi } from '../../modules/connect/test/harness'
import { RequireTillAuth } from '../RequireTillAuth'
import { LAPSED_GRACE_MS, lapsedGraceMs, markTillSession, noteMaxOfflineHours, renewDue, renewTillSignIn, tillSignInLapsed, watchTillSession } from './signin'

const HOUR = 60 * 60 * 1000
const b64 = (o: object) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_')
const token = (iat: number, exp: number, sub = 'u1') => `${b64({ alg: 'none' })}.${b64({ sub, tid: 't1', iat: Math.floor(iat / 1000), exp: Math.floor(exp / 1000) })}.sig`

const setOnline = (on: boolean) => {
  Object.defineProperty(window.navigator, 'onLine', { configurable: true, get: () => on })
  window.dispatchEvent(new Event(on ? 'online' : 'offline'))
}

afterEach(() => {
  window.localStorage.clear()
  window.sessionStorage.clear()
  setOnline(true)
})

describe("the till's sign-in (BUG-1333)", () => {
  it('is renewed once a tenth of its life has passed, never once expired', () => {
    const iat = Date.now()
    const auth = createAuthStore({ persist: false, now: () => iat })
    const s = auth.setToken(token(iat, iat + 12 * HOUR))!
    expect(renewDue(s, iat + 30 * 60 * 1000)).toBe(false)
    expect(renewDue(s, iat + 2 * HOUR)).toBe(true)
    expect(renewDue(s, iat + 12 * HOUR)).toBe(false)
  })

  it('renews through switch-tenant to its own workspace and keeps the new token', async () => {
    const iat = Date.now() - 2 * HOUR
    const auth = createAuthStore({ persist: false })
    auth.setToken(token(iat, iat + 12 * HOUR))
    const fresh = token(Date.now(), Date.now() + 12 * HOUR)
    const api = fakeApi([
      ({ method, path }) => (method === 'POST' && path === '/v1/identity/auth/switch-tenant' ? { body: { access_token: fresh, token_type: 'Bearer' } } : undefined),
    ])
    expect(await renewTillSignIn(api.client, auth)).toBe(true)
    expect(api.calls.map((c) => [c.method, c.path, c.body])).toEqual([['POST', '/v1/identity/auth/switch-tenant', { tenant_id: 't1' }]])
    expect(auth.getToken()).toBe(fresh)
    // not due again: no call
    expect(await renewTillSignIn(api.client, auth)).toBe(false)
    expect(api.calls).toHaveLength(1)
  })

  it('keeps the current token when the renewal cannot be had (offline)', async () => {
    const iat = Date.now() - 2 * HOUR
    const auth = createAuthStore({ persist: false })
    const before = token(iat, iat + 12 * HOUR)
    auth.setToken(before)
    const api = fakeApi([
      () => {
        throw new TypeError('Failed to fetch')
      },
    ])
    expect(await renewTillSignIn(api.client, auth)).toBe(false)
    expect(auth.getToken()).toBe(before)
  })

  it('lapses only by running out: a sign-out before the expiry forgets the mark', () => {
    const now = Date.now()
    const auth = createAuthStore({ persist: false })
    const stop = watchTillSession(auth)
    markTillSession(auth, auth.setToken(token(now - HOUR, now + HOUR)))
    expect(tillSignInLapsed(now)).toBe(false) // not expired yet
    expect(tillSignInLapsed(now + 2 * HOUR)).toBe(true)
    expect(tillSignInLapsed(now + HOUR + LAPSED_GRACE_MS)).toBe(false) // too long ago
    auth.clear() // signed out at `now`, an hour before the expiry
    expect(tillSignInLapsed(now + 2 * HOUR)).toBe(false)
    stop()
  })

  // the review's case: the store drops a session 30 s before its exp (its skew), on whatever reads it then (a render, a
  // request's token); that is the session running out, never a sign-out
  it('lapses when the real store drops the session inside its skew window before exp', async () => {
    const start = Math.floor(Date.now() / 1000) * 1000
    const exp = start + 12 * HOUR
    let clock = start
    const auth = createAuthStore({ persist: false, now: () => clock })
    const stop = watchTillSession(auth, () => clock)
    markTillSession(auth, auth.setToken(token(start, exp)))
    clock = exp - 10_000 // within the store's 30 s skew
    expect(auth.getSession()).toBeNull()
    await Promise.resolve() // the store tells its listeners in a microtask
    expect(window.localStorage.getItem('owletly.pos.session-expires')).toBe(String(exp - 30_000))
    expect(tillSignInLapsed(clock)).toBe(true) // the till keeps selling offline at once
    expect(tillSignInLapsed(exp + 60_000)).toBe(true)
    expect(auth.getToken()).toBeNull() // read again (a request): still a lapse
    await Promise.resolve()
    expect(tillSignInLapsed(exp + 60_000)).toBe(true)
    stop()
  })

  it('is a sign-out when the session is cleared just before the store would drop it', () => {
    const start = Math.floor(Date.now() / 1000) * 1000
    const exp = start + 12 * HOUR
    let clock = start
    const auth = createAuthStore({ persist: false, now: () => clock })
    const stop = watchTillSession(auth, () => clock)
    markTillSession(auth, auth.setToken(token(start, exp)))
    clock = exp - 31_000 // a second before the store's end
    auth.clear()
    expect(tillSignInLapsed(exp + 60_000)).toBe(false)
    stop()
  })

  it('falls back to the expiry for a store that does not say when it ends', () => {
    const now = Date.now()
    const real = createAuthStore({ persist: false })
    const s = real.setToken(token(now, now + HOUR))!
    markTillSession({ ...real, endsAt: undefined }, s)
    expect(window.localStorage.getItem('owletly.pos.session-expires')).toBe(String(s.expiresAt))
  })
})

function Where() {
  const loc = useLocation()
  return <p>at {loc.pathname}</p>
}

function renderGate(auth: ReturnType<typeof createAuthStore>) {
  render(
    <MemoryRouter initialEntries={['/pos/r/r1']}>
      <OwletlyProvider client={fakeApi([]).client} auth={auth} queryClient={createOwletlyQueryClient()}>
        <Routes>
          <Route path="/login" element={<Where />} />
          <Route
            path="/pos/*"
            element={
              <RequireTillAuth>
                <p>the till</p>
              </RequireTillAuth>
            }
          />
        </Routes>
      </OwletlyProvider>
    </MemoryRouter>,
  )
}

describe('<RequireTillAuth>', () => {
  it('keeps a till whose sign-in ran out offline selling, and sends it to the sign-in page with the reason once online', () => {
    window.localStorage.setItem('owletly.pos.session-expires', String(Date.now() - HOUR))
    setOnline(false)
    renderGate(createAuthStore({ persist: false }))
    expect(screen.getByText('the till')).toBeInTheDocument()
    act(() => setOnline(true))
    expect(screen.getByText('at /login')).toBeInTheDocument()
    expect(takeSignOutReason()).toBe('till_session_expired')
  })

  it('sends a till that was signed out (not lapsed) to the sign-in page, offline too', () => {
    setOnline(false)
    renderGate(createAuthStore({ persist: false }))
    expect(screen.getByText('at /login')).toBeInTheDocument()
    expect(takeSignOutReason()).toBeNull()
  })

  it('keeps an offline till selling when the real store drops its session inside the skew window before exp', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      const start = Math.floor(Date.now() / 1000) * 1000
      const exp = start + 12 * HOUR
      const auth = createAuthStore({ persist: false })
      const stop = watchTillSession(auth)
      auth.setToken(token(start, exp))
      setOnline(false)
      renderGate(auth)
      expect(screen.getByText('the till')).toBeInTheDocument()
      vi.setSystemTime(exp - 10_000)
      await act(async () => {
        auth.getToken() // a request in the last seconds: the store drops the session and tells its listeners
        await Promise.resolve()
      })
      expect(screen.getByText('the till')).toBeInTheDocument()
      act(() => setOnline(true))
      expect(screen.getByText('at /login')).toBeInTheDocument()
      expect(takeSignOutReason()).toBe('till_session_expired')
      stop()
    } finally {
      vi.useRealTimers()
    }
  })

  it('runs the till with a session and remembers when it runs out', () => {
    const now = Date.now()
    const auth = createAuthStore({ persist: false })
    auth.setToken(token(now, now + 12 * HOUR))
    renderGate(auth)
    expect(screen.getByText('the till')).toBeInTheDocument()
    // the store's end: the expiry less its 30 s skew
    expect(Number(window.localStorage.getItem('owletly.pos.session-expires'))).toBe(Math.floor((now + 12 * HOUR) / 1000) * 1000 - 30_000)
  })
})

describe('the lapse grace follows the register', () => {
  afterEach(() => noteMaxOfflineHours(undefined))
  it('never outlasts max_offline_hours, and never exceeds 72 h', () => {
    expect(lapsedGraceMs()).toBe(LAPSED_GRACE_MS)
    noteMaxOfflineHours(12)
    expect(lapsedGraceMs()).toBe(12 * 60 * 60 * 1000)
    noteMaxOfflineHours(200)
    expect(lapsedGraceMs()).toBe(LAPSED_GRACE_MS)
    noteMaxOfflineHours(undefined)
    expect(lapsedGraceMs()).toBe(LAPSED_GRACE_MS)
  })
})
