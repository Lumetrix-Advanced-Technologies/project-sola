import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  DEMO_DONE_TEXT,
  PLACEHOLDER,
  bodyHash,
  bringToLife,
  canonicalJson,
  daysSince,
  demoWriteAccepted,
  filterRules,
  fixtureKey,
  isApiPath,
  isListBody,
  keyParts,
  listQuery,
  lookup,
  narrowList,
  normaliseQuery,
  notInDemoProblem,
  shiftDate,
  writeKey,
  type FixtureFile,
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

  it('serves a recorded further page asked for under another access reason, and ends at the page after it', () => {
    const paged: Record<string, RecordedResponse> = {
      'GET /ops/v1/audit?limit=50&reason=Demo+walk-through': ok({ data: ['a1'], next_cursor: 'c1' }),
      'GET /ops/v1/audit?cursor=c1&limit=50&reason=Demo+walk-through': ok({ data: ['a2'], next_cursor: null }),
    }
    const page2 = lookup(paged, 'GET', '/ops/v1/audit', '?cursor=c1&limit=50&reason=Checking+a+support+ticket')
    expect(page2?.kind).toBe('similar')
    expect(page2?.response.body).toEqual({ data: ['a2'], next_cursor: null })
    const page3 = lookup(paged, 'GET', '/ops/v1/audit', '?cursor=c2&limit=50&reason=Checking+a+support+ticket')
    expect(page3?.kind).toBe('last-page')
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

  it('accepts a write without keeping or sending anything', () => {
    const w = demoWriteAccepted()
    expect(w.status).toBe(202)
    expect(w.body).toMatchObject({ demo: true, saved: false, detail: 'Demo: done in this tab only — nothing is sent.' })
    expect(DEMO_DONE_TEXT).toBe('Demo: done in this tab only — nothing is sent.')
  })
})

describe('canonicalJson', () => {
  it('sorts keys at every depth, drops undefined members and has no whitespace', () => {
    expect(canonicalJson({ b: 1, a: { d: [3, { y: 1, x: 2 }], c: 'x' } })).toBe('{"a":{"c":"x","d":[3,{"x":2,"y":1}]},"b":1}')
    expect(canonicalJson({ a: undefined, b: null })).toBe('{"b":null}')
    expect(canonicalJson([1, undefined, 'x'])).toBe('[1,null,"x"]')
    expect(canonicalJson('তাঁত')).toBe('"তাঁত"')
    expect(canonicalJson(undefined)).toBe('')
    expect(canonicalJson(JSON.parse('{"__proto__":{"x":1},"a":1}'))).toBe('{"__proto__":{"x":1},"a":1}')
    expect(canonicalJson({ at: new Date('2026-12-12T00:00:00Z'), n: Number.NaN })).toBe('{"at":"2026-12-12T00:00:00.000Z","n":null}')
  })
})

describe('bodyHash', () => {
  it('is FNV-1a 64-bit as 16 lowercase hex characters', () => {
    // the published FNV-1a 64 test vectors: "" and "a" are not JSON, so their text is hashed as it is
    expect(bodyHash('')).toBe('cbf29ce484222325')
    expect(bodyHash('a')).toBe('af63dc4c8601ec8c')
    expect(bodyHash('foobar')).toBe('85944171f73967e8')
    expect(bodyHash('{"plan":"growth"}')).toMatch(/^[0-9a-f]{16}$/)
  })

  it('names a JSON body by what it means, not how it is written', () => {
    expect(bodyHash('{"plan":"growth","period":"yearly"}')).toBe(bodyHash('{ "period": "yearly",\n  "plan": "growth" }'))
    expect(bodyHash('{"plan":"growth"}')).toBe(bodyHash(canonicalJson({ plan: 'growth', note: undefined })))
    expect(bodyHash('{"plan":"growth"}')).not.toBe(bodyHash('{"plan":"starter"}'))
    // UTF-8 bytes, not UTF-16 code units
    expect(bodyHash('{"name":"তাঁত"}')).not.toBe(bodyHash('{"name":"তাত"}'))
  })
})

describe('writeKey', () => {
  it('is the fixture key and the body hash', () => {
    const k = writeKey('post', '/v1/billing/quote', '?_=1', '{"plan":"growth"}')
    expect(k).toBe(`POST /v1/billing/quote #${bodyHash('{"plan":"growth"}')}`)
    expect(keyParts(k)).toMatchObject({ method: 'POST', path: '/v1/billing/quote', byBody: true })
    expect(keyParts('GET /v1/sales/orders?limit=50')).toMatchObject({ method: 'GET', path: '/v1/sales/orders', byBody: false })
    expect(keyParts(writeKey('POST', '/v1/x', '?b=2&a=1', '{}')).query.get('a')).toBe('1')
  })
})

describe('lookup of a write by its body', () => {
  const growth = { plan: 'growth', period: 'monthly' }
  const responses: Record<string, RecordedResponse> = {
    'POST /v1/billing/quote': ok({ total: 1 }),
    [writeKey('POST', '/v1/billing/quote', '', JSON.stringify(growth))]: ok({ total: 1 }),
    [writeKey('POST', '/v1/billing/quote', '', '{"plan":"starter","period":"monthly"}')]: ok({ total: 2 }),
  }

  it('answers the very body first, however it is written', () => {
    const m = lookup(responses, 'POST', '/v1/billing/quote', '', '{"period":"monthly","plan":"starter"}')
    expect(m?.kind).toBe('body')
    expect(m?.response.body).toEqual({ total: 2 })
  })

  it('falls back to the plain key for another body, and for a fixture without body keys', () => {
    const m = lookup(responses, 'POST', '/v1/billing/quote', '', '{"plan":"scale"}')
    expect(m?.kind).toBe('exact')
    expect(m?.response.body).toEqual({ total: 1 })
    expect(lookup({ 'POST /v1/x': ok(1) }, 'POST', '/v1/x', '', '{"a":1}')?.kind).toBe('exact')
  })

  it('never answers a read, or another path, from a body key', () => {
    const only = { [writeKey('POST', '/v1/billing/quote', '', '{}')]: ok({ total: 3 }) }
    expect(lookup(only, 'POST', '/v1/billing/quote', '', '{"plan":"x"}')).toBeNull()
    expect(lookup(only, 'GET', '/v1/billing/quote', '')).toBeNull()
    expect(lookup(only, 'POST', '/v1/billing/quote', '', '{}')?.kind).toBe('body')
  })
})

describe('narrowList', () => {
  const items = [
    { id: 'a', name: 'Afsana Mimi', status: 'open', channel: 'whatsapp', tags: ['eid', 'vip'], total: 5, archived: false },
    { id: 'b', name: 'Tanvir Hasan', status: 'closed', channel: 'messenger', tags: [], total: 7, archived: true },
    { id: 'c', name: 'Rumana Akter', status: 'open', channel: 'messenger', tags: ['vip'], total: 9, archived: false, note: { text: 'Prefers Tangail tant' } },
  ]
  const list = { data: items, next_cursor: null, total: 3 }
  const ids = (body: unknown) => (body as { data: { id: string }[] }).data.map((i) => i.id)

  it('filters on a parameter that is a field of the items, comma lists and repeats as OR, ignoring case', () => {
    expect(ids(narrowList(list, '?status=open'))).toEqual(['a', 'c'])
    expect(ids(narrowList(list, '?status=OPEN&channel=messenger'))).toEqual(['c'])
    expect(ids(narrowList(list, '?status=open,closed'))).toEqual(['a', 'b', 'c'])
    expect(ids(narrowList(list, '?channel=whatsapp&channel=messenger'))).toEqual(['a', 'b', 'c'])
    expect(ids(narrowList(list, '?tags=vip'))).toEqual(['a', 'c'])
    expect(ids(narrowList(list, '?archived=true'))).toEqual(['b'])
    expect(ids(narrowList(list, '?total=7'))).toEqual(['b'])
  })

  it('searches the text of the items for q or search', () => {
    expect(ids(narrowList(list, '?q=tanvir'))).toEqual(['b'])
    expect(ids(narrowList(list, '?search=TANGAIL'))).toEqual(['c'])
    expect(ids(narrowList(list, '?q=nobody'))).toEqual([])
    expect(ids(narrowList(list, '?q=%20'))).toEqual(['a', 'b', 'c'])
  })

  it('cuts to limit and keeps total in step with the filter', () => {
    expect(ids(narrowList(list, '?limit=2'))).toEqual(['a', 'b'])
    expect(narrowList(list, '?limit=2')).toMatchObject({ total: 3 })
    expect(narrowList(list, '?status=open&limit=1')).toMatchObject({ data: [{ id: 'a' }], total: 2 })
  })

  it('leaves unknown parameters, "all" and presentation parameters alone', () => {
    for (const q of ['?from=2026-12-01&to=2026-12-31', '?include_archived=true', '?status=all', '?status=', '?sort=name&order=desc', '?cursor=c1']) {
      expect(narrowList(list, q)).toBe(list)
    }
    const money = { data: [{ id: 'x', currency: 'AUD', amount: 1 }] }
    expect(narrowList(money, '?currency=USD')).toBe(money)
  })

  it('returns anything that is not a list as it is', () => {
    expect(narrowList({ revenue: 1 }, '?status=open')).toEqual({ revenue: 1 })
    expect(narrowList([1, 2], '?limit=1')).toEqual([1, 2])
    expect(narrowList(null, '?q=x')).toBeNull()
  })

  it('reads the filters a request asks of a list', () => {
    expect(listQuery('?status=open,Closed&q=Mimi&limit=20&from=2026-01-01', items)).toEqual({ fields: [{ name: 'status', values: ['open', 'closed'], prefix: false }], text: 'mimi', limit: 20 })
    expect(listQuery('?limit=0&limit=abc', items).limit).toBeNull()
  })

  const events = {
    data: [
      { id: 'e1', type: 'billing.invoice.issued', action: 'ops.tenant_data.viewed', status: 'open' },
      { id: 'e2', type: 'billing.invoice.paid', action: 'ops.tenant.viewed', status: 'monitoring' },
      { id: 'e3', type: 'billing.refund.paid', action: 'books.entry.posted', status: 'resolved' },
    ],
  }

  it('takes a value ending in "." as a prefix (an event family)', () => {
    expect(ids(narrowList(events, '?type=billing.invoice.'))).toEqual(['e1', 'e2'])
    expect(ids(narrowList(events, '?type=billing.'))).toEqual(['e1', 'e2', 'e3'])
    expect(ids(narrowList(events, '?type=billing.invoice'))).toEqual([])
  })

  it('applies a parameter by the rule the recording shows, and never one of owletly-core’s own', () => {
    const rules = new Map([
      ['action', 'prefix' as const],
      ['status', 'own' as const],
    ])
    expect(ids(narrowList(events, '?action=ops.tenant', { rules }))).toEqual(['e1', 'e2'])
    expect(ids(narrowList(events, '?status=open', { rules }))).toEqual(['e1', 'e2', 'e3'])
    expect(ids(narrowList(events, '?status=open'))).toEqual(['e1'])
  })

  it('leaves alone what the answering recording carried already (owletly-core applied it)', () => {
    const recorded = new URLSearchParams('action=ops.tenant&limit=50&reason=Demo+walk-through')
    // another access reason typed: the same recording, nothing filtered again
    expect(ids(narrowList(events, '?action=ops.tenant&limit=50&reason=checking', { recorded }))).toEqual(['e1', 'e2', 'e3'])
    // a filter the recording did not carry is still applied, and limit still cuts
    expect(ids(narrowList(events, '?action=ops.tenant&type=billing.refund.&limit=50', { recorded }))).toEqual(['e3'])
    expect(ids(narrowList(events, '?action=ops.tenant&limit=1', { recorded }))).toEqual(['e1'])
    // the same search as the recording's is not searched again
    expect(ids(narrowList(list, '?q=MIMI', { recorded: new URLSearchParams('q=mimi') }))).toEqual(['a', 'b', 'c'])
  })
})

describe('filterRules', () => {
  it('learns from the recording how owletly-core applies each list parameter', () => {
    const responses: Record<string, RecordedResponse> = {
      'GET /ops/v1/incidents?status=open': ok({ data: [{ id: 'i1', status: 'open' }, { id: 'i2', status: 'monitoring' }] }),
      'GET /ops/v1/incidents?status=resolved': ok({ data: [{ id: 'i3', status: 'resolved' }] }),
      'GET /ops/v1/audit?action=ops.tenant': ok({ data: [{ id: 'a1', action: 'ops.tenant_data.viewed' }] }),
      'GET /ops/v1/audit?action=billing.': ok({ data: [{ id: 'a2', action: 'billing.refund.issued' }] }),
      'GET /v1/crm/contacts?lifecycle=customer': ok({ data: [{ id: 'c1', lifecycle: 'customer' }] }),
      'GET /v1/crm/contacts?lifecycle=lead': ok({ data: [] }),
      'POST /v1/crm/contacts?lifecycle=x': ok({ data: [{ id: 'c2', lifecycle: 'customer' }] }),
    }
    const rules = filterRules(responses)
    expect(rules.get('/ops/v1/incidents')?.get('status')).toBe('own')
    expect(rules.get('/ops/v1/audit')?.get('action')).toBe('prefix')
    expect(rules.get('/v1/crm/contacts')?.get('lifecycle')).toBe('exact')
  })
})

describe('the committed recording', () => {
  // fixtures/<app>.json as recorded: whatever a new recording holds, narrowing must never drop what owletly-core sent
  const recording = (app: string) => JSON.parse(readFileSync(fileURLToPath(new URL(`../fixtures/${app}.json`, import.meta.url)), 'utf8')) as FixtureFile

  it('keeps every item of every recorded list narrowed by its own query', () => {
    for (const app of ['console', 'ops', 'checkout']) {
      const { responses } = recording(app)
      const rules = filterRules(responses)
      for (const [key, r] of Object.entries(responses)) {
        const { method, path, query, byBody } = keyParts(key)
        if (method !== 'GET' || byBody || r.status >= 300 || !isListBody(r.body)) continue
        const search = `?${query.toString()}`
        expect([key, (narrowList(r.body, search, { rules: rules.get(path) }) as { data: unknown[] }).data.length]).toEqual([key, r.body.data.length])
        expect([key, (narrowList(r.body, search, { rules: rules.get(path), recorded: query }) as { data: unknown[] }).data.length]).toEqual([key, r.body.data.length])
      }
    }
  })

  it('serves ops’ audited reads whole whatever access reason is typed', () => {
    const { responses } = recording('ops')
    const rules = filterRules(responses)
    let audited = 0
    for (const [key, r] of Object.entries(responses)) {
      const { method, path, query, byBody } = keyParts(key)
      if (method !== 'GET' || byBody || !query.has('reason') || r.status >= 300 || !isListBody(r.body)) continue
      query.set('reason', 'Checking a support ticket')
      const search = `?${query.toString()}`
      const m = lookup(responses, 'GET', path, search)
      expect(m?.kind).toBe('similar')
      if (m?.kind !== 'similar') continue
      audited++
      const served = narrowList(m.response.body, search, { rules: rules.get(path), recorded: keyParts(m.key).query }) as { data: unknown[] }
      expect([key, served.data.length]).toEqual([key, r.body.data.length])
    }
    expect(audited).toBeGreaterThan(0)
  })
})
