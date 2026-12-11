import { describe, expect, it } from 'vitest'
import { decodeJwt } from '@owletly/sdk'
import { checkoutPath, inScopeUrl } from './parts'
import { DEMO_SESSION_DAYS, fakeJwt } from './session'

describe('fakeJwt', () => {
  it('is a token the apps decode into the recorded claims, unsigned and unmistakably the demo’s', () => {
    const now = Date.parse('2026-12-11T10:00:00Z')
    const token = fakeJwt({ sub: 'u-1', tid: 't-1', roles: ['owner'], name: 'Nusrat Jahan' }, now)
    const [header, , signature] = token.split('.')
    expect(JSON.parse(Buffer.from(header!, 'base64url').toString())).toEqual({ alg: 'none', typ: 'JWT' })
    expect(signature).toBe('demo')
    const claims = decodeJwt(token)
    expect(claims).toMatchObject({ sub: 'u-1', tid: 't-1', roles: ['owner'], name: 'Nusrat Jahan', iss: 'owletly-demo' })
    expect(claims?.exp).toBe(now / 1000 + DEMO_SESSION_DAYS * 86_400)
  })

  it('carries the operator flag and non-Latin names', () => {
    const claims = decodeJwt(fakeJwt({ sub: 'op-1', pa: true, name: 'নুসরাত' }))
    expect(claims).toMatchObject({ sub: 'op-1', pa: true, name: 'নুসরাত' })
  })
})

describe('checkoutPath', () => {
  it('opens the demo payment link at /pay/', () => {
    expect(checkoutPath('/pay/', '/pay/', '/o/demo-link-1')).toBe('/o/demo-link-1')
    expect(checkoutPath('/pay', '/pay/', '/o/demo-link-1')).toBe('/o/demo-link-1')
    expect(checkoutPath('/pay/', '/pay/', undefined)).toBeNull()
  })

  it('shows the shopper pages at their own paths', () => {
    expect(checkoutPath('/pay/o/demo-link-2', '/pay/', '/o/demo-link-1')).toBe('/o/demo-link-2')
    expect(checkoutPath('/pay/try/demo-try-1', '/pay/', undefined)).toBe('/try/demo-try-1')
    expect(checkoutPath('/pay/play/demo-play-1', '/pay/', undefined)).toBe('/play/demo-play-1')
  })

  it('leaves the payment simulator and already-root paths alone', () => {
    expect(checkoutPath('/pay/sim/sim_demo1.demo', '/pay/', '/o/demo-link-1')).toBeNull()
    expect(checkoutPath('/o/demo-link-1', '/pay/', '/o/demo-link-1')).toBeNull()
  })
})

describe('inScopeUrl', () => {
  const at = (pathname: string, search = '', hash = '') => ({ pathname, search, hash })

  it('sends a part opened without its trailing slash into the worker’s scope', () => {
    expect(inScopeUrl(at('/app'), '/app/')).toBe('/app/')
    expect(inScopeUrl(at('/ops', '?tab=1', '#x'), '/ops/')).toBe('/ops/?tab=1#x')
    expect(inScopeUrl(at('/pay'), '/pay/')).toBe('/pay/')
  })

  it('leaves pages in scope alone', () => {
    for (const p of ['/app/', '/app/sales/orders', '/app/index.html']) expect(inScopeUrl(at(p), '/app/')).toBeNull()
    expect(inScopeUrl(at('/o/demo-link-1'), '/pay/')).toBeNull()
    expect(inScopeUrl(at('/'), '/')).toBeNull()
  })
})
