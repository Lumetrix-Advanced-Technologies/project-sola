import { describe, expect, it } from 'vitest'
import {
  PLACEHOLDER,
  bringToLife,
  daysSince,
  demoWriteAccepted,
  fixtureKey,
  isApiPath,
  lookup,
  normaliseQuery,
  notInDemoProblem,
  shiftDate,
  type RecordedResponse,
} from './fixtures'

const ok = (body: unknown): RecordedResponse => ({ status: 200, type: 'application/json', body })

describe('fixtureKey', () => {
  it('sorts the query and drops cache busters', () => {
    expect(fixtureKey('get', '/v1/sales/orders', '?status=open&limit=50&_=123')).toBe('GET /v1/sales/orders?limit=50&status=open')
    expect(fixtureKey('GET', '/v1/x', '?b=2&a=1&a=0')).toBe('GET /v1/x?a=0&a=1&b=2')
    expect(fixtureKey('POST', '/v1/x', '')).toBe('POST /v1/x')
    expect(normaliseQuery('?t=1')).toBe('')
  })
})

describe('isApiPath', () => {
  it('knows owletly-core’s API from pages and assets', () => {
    for (const p of ['/v1/identity/me', '/public/v1/checkout/links/abc', '/ops/v1/modules', '/hooks/x', '/mcp', '/mcp/tools']) expect(isApiPath(p)).toBe(true)
    for (const p of ['/', '/app/', '/ops/', '/ops/modules', '/app/assets/index.js', '/pay/o/abc', '/v1x']) expect(isApiPath(p)).toBe(false)
  })
})

describe('lookup', () => {
  const responses: Record<string, RecordedResponse> = {
    'GET /v1/sales/orders?limit=50': ok({ data: ['all'], next_cursor: 'c1' }),
    'GET /v1/sales/orders?limit=50&status=open': ok({ data: ['open'], next_cursor: null }),
    'GET /v1/pulse/summary?from=2026-12-04&to=2026-12-11': ok({ revenue: 1 }),
    'POST /public/v1/identity/auth/login': ok({ access_token: PLACEHOLDER.token }),
  }

  it('answers the very request when it was recorded', () => {
    const m = lookup(responses, 'GET', '/v1/sales/orders', '?status=open&limit=50')
    expect(m?.kind).toBe('exact')
    expect(m?.response.body).toEqual({ data: ['open'], next_cursor: null })
  })

  it('answers an unrecorded query with the closest recording of the same path', () => {
    const m = lookup(responses, 'GET', '/v1/pulse/summary', '?from=2026-12-20&to=2026-12-27')
    expect(m?.kind).toBe('similar')
    expect(m?.response.body).toEqual({ revenue: 1 })
    expect(lookup(responses, 'GET', '/v1/sales/orders', '?limit=50&status=closed')?.response.body).toEqual({ data: ['all'], next_cursor: 'c1' })
  })

  it('never answers page one again for a further page (an infinite "load more")', () => {
    const m = lookup(responses, 'GET', '/v1/sales/orders', '?limit=50&cursor=c1')
    expect(m?.kind).toBe('last-page')
    expect(m?.response.body).toEqual({ data: [], next_cursor: null })
  })

  it('matches writes by method and path', () => {
    expect(lookup(responses, 'POST', '/public/v1/identity/auth/login')?.kind).toBe('exact')
    expect(lookup(responses, 'POST', '/v1/sales/orders')).toBeNull()
    expect(lookup(responses, 'GET', '/v1/books/accounts')).toBeNull()
  })
})

describe('dates', () => {
  it('counts whole days since the recording', () => {
    const rec = '2026-12-11T10:00:00Z'
    expect(daysSince(rec, Date.parse('2026-12-11T23:00:00Z'))).toBe(0)
    expect(daysSince(rec, Date.parse('2026-12-14T10:00:01Z'))).toBe(3)
    expect(daysSince(rec, Date.parse('2026-12-01T00:00:00Z'))).toBe(0)
    expect(daysSince('not a date')).toBe(0)
  })

  it('moves dates and date-times forward, keeping their format', () => {
    expect(shiftDate('2026-12-11', 3)).toBe('2026-12-14')
    expect(shiftDate('2026-12-30T18:00:00Z', 3)).toBe('2027-01-02T18:00:00Z')
    expect(shiftDate('2026-12-11T10:45:02.196373Z', 1)).toBe('2026-12-12T10:45:02.196373Z')
    expect(shiftDate('2026-12-11T10:45:02+06:00', 1)).toBe('2026-12-12T10:45:02+06:00')
    expect(shiftDate('2026-12', 3)).toBe('2026-12')
    expect(shiftDate('SO-2026-000066', 3)).toBe('SO-2026-000066')
    expect(shiftDate('2026-12-11', 0)).toBe('2026-12-11')
  })
})

describe('bringToLife', () => {
  it('fills in the placeholders and moves dates, without touching the recording', () => {
    const body = { token: PLACEHOLDER.token, url: `${PLACEHOLDER.origin}/o/demo-link-1`, at: '2026-12-11T10:00:00Z', n: 3, list: ['2026-12-11'], nil: null }
    const live = bringToLife(body, { token: 'fake.jwt.demo', origin: 'https://demo.example', days: 2 })
    expect(live).toEqual({ token: 'fake.jwt.demo', url: 'https://demo.example/o/demo-link-1', at: '2026-12-13T10:00:00Z', n: 3, list: ['2026-12-13'], nil: null })
    expect(body.token).toBe(PLACEHOLDER.token)
  })
})

describe('answers outside the recording', () => {
  it('is a problem the SDK reads (code, title, detail)', () => {
    const p = notInDemoProblem('GET', '/v1/books/accounts')
    expect(p.status).toBe(404)
    expect(p.type).toBe('application/problem+json')
    expect(p.body).toMatchObject({ code: 'not_in_demo', title: 'Not in the demo', status: 404, instance: '/v1/books/accounts' })
  })

  it('accepts a write without saving it', () => {
    const w = demoWriteAccepted()
    expect(w.status).toBe(202)
    expect(w.body).toMatchObject({ demo: true, saved: false, detail: 'Demo: changes are not saved.' })
  })
})
