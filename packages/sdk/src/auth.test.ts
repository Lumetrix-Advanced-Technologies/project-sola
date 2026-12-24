import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createAuthStore, decodeJwt, hasRole } from './auth'

/** Unsigned test JWT — the client never verifies signatures, the server does. */
function jwt(payload: object): string {
  const enc = (o: object) => btoa(String.fromCharCode(...new TextEncoder().encode(JSON.stringify(o)))).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_')
  return `${enc({ alg: 'HS256', typ: 'JWT' })}.${enc(payload)}.fake-signature`
}

const NOW = Date.UTC(2026, 10, 17, 12, 0, 0)

describe('decodeJwt', () => {
  it('decodes claims including UTF-8 names', () => {
    const t = jwt({ sub: 'u1', tid: 't1', roles: ['owner'], pa: false, name: 'রহিম', exp: 1 })
    expect(decodeJwt(t)).toMatchObject({ sub: 'u1', tid: 't1', roles: ['owner'], name: 'রহিম' })
  })
  it('returns null for API keys and garbage', () => {
    expect(decodeJwt('owletly_sk_abc')).toBeNull()
    expect(decodeJwt('a.b.c')).toBeNull()
    expect(decodeJwt(jwt({ no: 'sub' }))).toBeNull()
  })
})

describe('createAuthStore', () => {
  beforeEach(() => localStorage.clear())

  it('keeps the token in memory and localStorage, and notifies subscribers', () => {
    const s = createAuthStore({ storageKey: 'k', now: () => NOW })
    const fn = vi.fn()
    s.subscribe(fn)
    const token = jwt({ sub: 'u1', roles: ['sales'], exp: NOW / 1000 + 3600 })
    const session = s.setToken(token)
    expect(session?.claims.sub).toBe('u1')
    expect(session?.expiresAt).toBe(NOW + 3_600_000)
    expect(s.getToken()).toBe(token)
    expect(localStorage.getItem('k')).toBe(token)
    expect(fn).toHaveBeenCalledTimes(1)
    expect(hasRole(s.getSession(), 'owner', 'sales')).toBe(true)

    // a new store (page reload) restores it
    expect(createAuthStore({ storageKey: 'k', now: () => NOW }).getToken()).toBe(token)

    s.clear()
    expect(s.getToken()).toBeNull()
    expect(localStorage.getItem('k')).toBeNull()
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('drops expired tokens (with skew) on read and on restore', () => {
    let now = NOW
    const s = createAuthStore({ storageKey: 'k', now: () => now, skewMs: 30_000 })
    s.setToken(jwt({ sub: 'u1', exp: NOW / 1000 + 60 }))
    expect(s.getToken()).not.toBeNull()
    now = NOW + 31_000 // inside the 30 s skew window before exp
    expect(s.getToken()).toBeNull()
    expect(localStorage.getItem('k')).toBeNull()

    localStorage.setItem('k2', jwt({ sub: 'u1', exp: NOW / 1000 - 10 }))
    expect(createAuthStore({ storageKey: 'k2', now: () => NOW }).getToken()).toBeNull()
    expect(localStorage.getItem('k2')).toBeNull()
  })

  it('says when it stops counting a session as signed in: the expiry less the skew', () => {
    let now = NOW
    const s = createAuthStore({ storageKey: 'k', now: () => now, skewMs: 30_000 })
    const session = s.setToken(jwt({ sub: 'u1', exp: NOW / 1000 + 60 }))!
    expect(s.endsAt?.(session)).toBe(NOW + 30_000)
    now = NOW + 30_000 - 1
    expect(s.getSession()).not.toBeNull()
    now = NOW + 30_000
    expect(s.getSession()).toBeNull()
    expect(s.endsAt?.(s.setToken(jwt({ sub: 'u1' }))!)).toBeNull() // no exp: never ends by itself
  })

  it('works when localStorage throws (private mode)', () => {
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('QuotaExceededError')
    })
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('SecurityError')
    })
    const s = createAuthStore({ storageKey: 'k' })
    const token = jwt({ sub: 'u1' })
    expect(() => s.setToken(token)).not.toThrow()
    expect(s.getToken()).toBe(token)
    spy.mockRestore()
    get.mockRestore()
  })

  it('rejects tokens it cannot decode', () => {
    const s = createAuthStore({ storageKey: 'k' })
    expect(s.setToken('not-a-jwt')).toBeNull()
    expect(s.getToken()).toBeNull()
  })

  it('syncs from other tabs via the storage event', () => {
    const s = createAuthStore({ storageKey: 'k', now: () => NOW })
    const fn = vi.fn()
    s.subscribe(fn)
    const token = jwt({ sub: 'u2' })
    window.dispatchEvent(new StorageEvent('storage', { key: 'k', newValue: token }))
    expect(s.getToken()).toBe(token)
    window.dispatchEvent(new StorageEvent('storage', { key: 'k', newValue: null }))
    expect(s.getToken()).toBeNull()
    expect(fn).toHaveBeenCalledTimes(2)
  })
})
