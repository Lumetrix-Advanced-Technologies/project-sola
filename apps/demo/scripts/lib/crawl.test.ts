import { readFileSync, readdirSync } from 'node:fs'
import { request } from 'node:http'
import { join } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bodyHash, fixtureKey, lookup, writeKey, type RecordedResponse } from '../../src/fixtures.ts'
import { Scrubber } from '../../src/scrub.ts'
import { pathOf } from './crawl.ts'
import {
  Capture,
  HOLD_BINDING,
  ShapeBudget,
  installWalkGuard,
  keyFor,
  outsideBlocker,
  readOnlyWrite,
  recordedAs,
  risky,
  scrubKey,
  settled,
  shapeOf,
  timeboxed,
  walkable,
} from './capture'

const ROOT = join(import.meta.dirname, '../../../..')
const ok = (body: unknown): RecordedResponse => ({ status: 200, type: 'application/json', body })
const err = (status = 500): RecordedResponse => ({ status, type: 'application/problem+json', body: { code: 'x' } })

describe('readOnlyWrite', () => {
  it('lets through the quotes, previews and ops list actions', () => {
    expect(readOnlyWrite('POST', '/v1/billing/quote')).toBe(true)
    expect(readOnlyWrite('post', '/public/v1/checkout/links/abc123/quote')).toBe(true)
    expect(readOnlyWrite('POST', '/v1/crm/segments/preview')).toBe(true)
    expect(readOnlyWrite('POST', '/v1/closer/broadcasts/audience-preview')).toBe(true)
    expect(readOnlyWrite('POST', '/v1/sales/quote')).toBe(true)
  })

  it('lets an ops list action through only when its body asks for nothing to be done', () => {
    const action = (key: string) => `/ops/v1/modules/${key.split('.')[0]}/actions/${key}`
    const body = (input: unknown, extra: Record<string, unknown> = {}) => JSON.stringify({ input, tenant_id: null, ...extra })
    expect(readOnlyWrite('POST', action('billing.list_refunds'), body({}))).toBe(true)
    expect(readOnlyWrite('POST', action('billing.withholding_queue'), body({ limit: 50 }))).toBe(true)
    expect(readOnlyWrite('POST', action('identity.oauth_clients'), body(null))).toBe(true)
    expect(readOnlyWrite('POST', action('books.tax_rate_changes'), body({ run: false }))).toBe(true)
    // books.tax_rate_changes with run: true runs the tax-rate switch (services/core/internal/modules/books/taxrate_switch.go)
    expect(readOnlyWrite('POST', action('books.tax_rate_changes'), body({ run: true }))).toBe(false)
    expect(readOnlyWrite('POST', action('billing.list_refunds'), body({}, { confirm: 'REFUND' }))).toBe(false)
    // a body the guard cannot read is held
    expect(readOnlyWrite('POST', action('billing.list_refunds'))).toBe(false)
    expect(readOnlyWrite('POST', action('billing.list_refunds'), 'not json')).toBe(false)
  })

  it('is told the input the way ops sends it (apps/ops/src/lib/actions.ts)', () => {
    const ops = readFileSync(join(ROOT, 'apps/ops/src/lib/actions.ts'), 'utf8')
    expect(ops).toMatch(/runAction\(c, module, key, \{\s*input,/)
    expect(readFileSync(join(ROOT, 'apps/ops/src/components/TaxRateSchedule.tsx'), 'utf8')).toContain("'books.tax_rate_changes', { run: true }")
  })

  it('holds back everything that changes something', () => {
    expect(readOnlyWrite('POST', '/public/v1/checkout/links/abc123/submit')).toBe(false)
    expect(readOnlyWrite('POST', '/v1/billing/tokens/packs/starter/checkout')).toBe(false)
    expect(readOnlyWrite('PUT', '/v1/billing/quote')).toBe(false)
    expect(readOnlyWrite('POST', '/ops/v1/modules/billing/actions/billing.refund_pack')).toBe(false)
    expect(readOnlyWrite('POST', '/ops/v1/modules/identity/actions/identity.disable_user')).toBe(false)
    expect(readOnlyWrite('POST', '/ops/v1/modules/billing/actions/billing.fetch_fx_rates')).toBe(false)
    expect(readOnlyWrite('POST', '/ops/v1/modules/notify/actions/notify.feedback_cluster_merge')).toBe(false)
    expect(readOnlyWrite('POST', '/v1/edu/lessons/abc/dismiss')).toBe(false)
    // the agent's sandbox runs a real turn (and every visitor's body differs): never recorded by pressing
    expect(readOnlyWrite('POST', '/v1/closer/sandbox/messages')).toBe(false)
  })
})

describe('walkable', () => {
  it('drops the paths a half-built link makes', () => {
    expect(walkable('/crm/contacts/01a267b3-8efa-7e03-9c2c-661b446adee6')).toBe(true)
    expect(walkable('/sales/orders?status=paid')).toBe(true)
    expect(walkable('/undefined-plans')).toBe(true)
    expect(walkable('/crm/contacts/undefined')).toBe(false)
    expect(walkable('/stock/products/null/edit')).toBe(false)
    expect(walkable('/sales/orders?customer=undefined')).toBe(false)
    expect(walkable('/sales/orders?a=1&b=null#x')).toBe(false)
  })
})

describe('risky', () => {
  it('names that save, send, pay, delete or leave', () => {
    for (const n of ['Save changes', 'Delete order', 'Sign out', 'Send reply', 'Buy Starter with bKash', 'Not now: hide the tip', 'Refund', 'Mark as paid', 'Export CSV', 'Close period', 'Fetch now', 'Push stock again', 'Move “Getting started” up', 'Install missing starter lessons'])
      expect(risky(n), n).toBe(true)
  })

  it('names that only open or show something', () => {
    for (const n of ['Filters', 'More actions', 'Show details', 'Monthly', 'Columns', 'View timeline', 'Actions for order #1042', 'Help'])
      expect(risky(n), n).toBe(false)
  })
})

describe('recordedAs', () => {
  it('keeps JSON parsed, text as text and an empty answer as null', () => {
    expect(recordedAs(200, 'application/json; charset=utf-8', '{"a":1}')).toEqual({ status: 200, type: 'application/json', body: { a: 1 } })
    expect(recordedAs(404, 'application/problem+json', '{"code":"x"}')?.body).toEqual({ code: 'x' })
    expect(recordedAs(200, 'text/plain', 'hi')).toEqual({ status: 200, type: 'text/plain', body: 'hi' })
    expect(recordedAs(204, '', '')).toEqual({ status: 204, type: 'application/json', body: null })
  })

  it('drops downloads, unchanged answers and live streams', () => {
    expect(recordedAs(200, 'application/pdf', '%PDF')).toBeNull()
    expect(recordedAs(304, 'application/json', '')).toBeNull()
    expect(recordedAs(200, 'text/event-stream', 'data: 1')).toBeNull()
  })
})

describe('Capture keys', () => {
  it('keeps a read’s first answer, unless it was an error', () => {
    const c = new Capture('http://127.0.0.1:5291')
    c.record('GET', '/v1/orders', '?limit=5', null, err())
    c.record('GET', '/v1/orders', '?limit=5', null, ok({ n: 1 }))
    c.record('GET', '/v1/orders', '?limit=5', null, ok({ n: 2 }))
    expect(c.responses.get(fixtureKey('GET', '/v1/orders', '?limit=5'))?.body).toEqual({ n: 1 })
    expect(c.bodyKeyed).toBe(0)
  })

  it('keeps each body of a write under its own key, and the first answer under the plain one', () => {
    const c = new Capture('http://127.0.0.1:5291')
    const monthly = JSON.stringify({ tiers: ['erp'], interval: 'month' })
    const yearly = JSON.stringify({ interval: 'year', tiers: ['erp'] })
    c.record('POST', '/v1/billing/quote', '', monthly, ok({ total: 100 }))
    c.record('POST', '/v1/billing/quote', '', yearly, ok({ total: 1000 }))
    expect(c.responses.get(fixtureKey('POST', '/v1/billing/quote'))?.body).toEqual({ total: 100 })
    expect(c.responses.get(writeKey('POST', '/v1/billing/quote', '', monthly))?.body).toEqual({ total: 100 })
    expect(c.responses.get(writeKey('POST', '/v1/billing/quote', '', yearly))?.body).toEqual({ total: 1000 })
    expect(c.bodyKeyed).toBe(2)
    // the same body in another key order is the same body
    expect(writeKey('POST', '/v1/billing/quote', '', '{"tiers":["erp"],"interval":"year"}')).toBe(writeKey('POST', '/v1/billing/quote', '', yearly))
  })

  it('a body’s later success replaces its error; the plain key takes the first success', () => {
    const c = new Capture('http://127.0.0.1:5291')
    const body = '{"lines":[],"address":{"district":"dhaka"}}'
    c.record('POST', '/public/v1/checkout/links/t/quote', '', body, err(422))
    c.record('POST', '/public/v1/checkout/links/t/quote', '', body, ok({ total: 5 }))
    expect(c.responses.get(writeKey('POST', '/public/v1/checkout/links/t/quote', '', body))?.status).toBe(200)
    expect(c.responses.get(fixtureKey('POST', '/public/v1/checkout/links/t/quote'))?.body).toEqual({ total: 5 })
  })

  it('records what the mock layer looks up: a body’s answer first, then the plain key', () => {
    const c = new Capture('http://127.0.0.1:5291')
    const a = '{"district":"dhaka"}'
    const b = '{"district":"sylhet"}'
    c.record('POST', '/q', '', a, ok('dhaka'))
    c.record('POST', '/q', '', b, ok('sylhet'))
    const all = Object.fromEntries(c.responses)
    expect(lookup(all, 'POST', '/q', '', b)?.response.body).toBe('sylhet')
    expect(lookup(all, 'POST', '/q', '', '{"district":"bogura"}')?.response.body).toBe('dhaka')
  })

  it('an empty write body has a key of its own', () => {
    const c = new Capture('http://127.0.0.1:5291')
    c.record('POST', '/v1/x', '', null, ok(1))
    expect(c.responses.has(`${fixtureKey('POST', '/v1/x')} #${bodyHash('')}`)).toBe(true)
  })

  it('keeps a rate limit nowhere and a server error under no body', () => {
    const c = new Capture('http://127.0.0.1:5293')
    const path = '/public/v1/checkout/links/t/quote'
    const sylhet = '{"district":"sylhet"}'
    const khulna = '{"district":"khulna"}'
    c.record('POST', path, '', '{"district":"dhaka"}', ok({ total: 5 }))
    c.record('POST', path, '', sylhet, err(429))
    c.record('POST', path, '', khulna, err(503))
    expect(c.responses.has(writeKey('POST', path, '', sylhet))).toBe(false)
    expect(c.responses.has(writeKey('POST', path, '', khulna))).toBe(false)
    expect([...c.dropped.values()].sort()).toEqual([429, 503])
    // the demo answers those bodies from the plain key: a price, never "too many attempts"
    expect(lookup(Object.fromEntries(c.responses), 'POST', path, '', sylhet)?.response.body).toEqual({ total: 5 })
    expect(c.bodyKeyed).toBe(1)
    // a read that was rate limited is not kept either; its server error is, until a success comes
    c.record('GET', '/public/v1/checkout/links/t', '', null, err(429))
    c.record('GET', '/public/v1/x', '', null, err(500))
    expect(c.responses.has(fixtureKey('GET', '/public/v1/checkout/links/t'))).toBe(false)
    expect(c.responses.get(fixtureKey('GET', '/public/v1/x'))?.status).toBe(500)
  })
})

describe('the write guard', () => {
  it('holds every write while holding, except the ones that only read; never a read or another origin', () => {
    const c = new Capture('http://127.0.0.1:5291')
    const at = (p: string) => `http://127.0.0.1:5291${p}`
    expect(c.shouldHold('POST', at('/v1/edu/lessons/abc/start'), '{}')).toBe(false)
    c.holding = true
    expect(c.shouldHold('POST', at('/v1/edu/lessons/abc/start'), '{}')).toBe(true)
    expect(c.shouldHold('delete', at('/v1/crm/contacts/1'), null)).toBe(true)
    expect(c.shouldHold('POST', at('/v1/billing/quote'), '{}')).toBe(false)
    expect(c.shouldHold('GET', at('/v1/sales/orders'), null)).toBe(false)
    expect(c.shouldHold('POST', 'http://127.0.0.1:5292/v1/x', '{}')).toBe(false)
    expect(c.shouldHold('POST', at('/src/main.tsx'), '{}')).toBe(false)
    expect(Object.fromEntries(c.held)).toEqual({ 'POST /v1/edu/lessons/abc/start': 1, 'DELETE /v1/crm/contacts/1': 1 })
  })

  describe('in the page (installWalkGuard)', () => {
    afterEach(() => {
      vi.unstubAllGlobals()
    })

    const page = (hold: (method: string, url: string, body: string | null) => Promise<boolean>) => {
      const sent: string[] = []
      vi.stubGlobal('location', { href: 'http://127.0.0.1:5291/sales/orders' })
      vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
        sent.push(`${init?.method ?? 'GET'} ${String(input)}`)
        return new Response('{"sent":true}', { status: 200, headers: { 'content-type': 'application/json' } })
      })
      vi.stubGlobal(HOLD_BINDING, hold)
      installWalkGuard(HOLD_BINDING)
      return sent
    }

    it('answers a held write itself: it never reaches the network, so it is never recorded', async () => {
      const asked: string[] = []
      const sent = page(async (m, u, b) => {
        asked.push(`${m} ${u} ${b}`)
        return true
      })
      const res = await fetch('/v1/edu/lessons/abc/start', { method: 'POST', body: '{"x":1}' })
      expect(res.status).toBe(202)
      expect(res.headers.get('x-owletly-walk-held')).toBe('1')
      expect(await res.json()).toMatchObject({ demo: true, saved: false })
      expect(sent).toEqual([])
      expect(asked).toEqual(['POST http://127.0.0.1:5291/v1/edu/lessons/abc/start {"x":1}'])
    })

    it('sends what the recorder lets through, and reads without asking', async () => {
      let asked = 0
      const sent = page(async () => {
        asked++
        return false
      })
      expect((await fetch('/v1/billing/quote', { method: 'post', body: '{}' })).status).toBe(200)
      expect((await fetch('/v1/sales/orders')).status).toBe(200)
      expect(sent).toEqual(['post /v1/billing/quote', 'GET /v1/sales/orders'])
      expect(asked).toBe(1)
    })

    it('holds a write when the recorder cannot be asked (the page is going away)', async () => {
      const sent = page(async () => {
        throw new Error('Target page, context or browser has been closed')
      })
      expect((await fetch(new Request('http://127.0.0.1:5291/v1/x', { method: 'PATCH', body: '{}' }))).status).toBe(202)
      expect(sent).toEqual([])
    })
  })

  it('sees every API request: the apps send them with fetch only', () => {
    const others: string[] = []
    for (const dir of ['apps/console/src', 'apps/ops/src', 'apps/checkout/src', 'packages/sdk/src', 'packages/ui/src']) {
      for (const f of readdirSync(join(ROOT, dir), { recursive: true, encoding: 'utf8' })) {
        if (!/\.(?:ts|tsx)$/.test(f) || /\.test\.tsx?$/.test(f)) continue
        // a comment naming them (the console's CSP lists what the SDK may call over) is not a call
        const code = readFileSync(join(ROOT, dir, f), 'utf8').replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, '')
        if (/XMLHttpRequest|sendBeacon/.test(code)) others.push(`${dir}/${f}`)
      }
    }
    expect(others).toEqual([])
  })
})

describe('keyFor', () => {
  const scrubber = () => {
    const s = new Scrubber({ origins: ['http://127.0.0.1:5293'] })
    s.collectLinkTokens('http://127.0.0.1:5293/o/realLinkToken123456789')
    return s
  }

  it('names a write by its body as the demo’s page will send it: scrubbed like the recording it was shown', () => {
    const c = new Capture('http://127.0.0.1:5291')
    // shield's what-if score carries the order's phone number; the demo's page sends it as the fixture shows it
    const body = JSON.stringify({ phone: '+8801711000001', email: 'someone.real@gmail.com', total_minor: 250000 })
    c.record('POST', '/v1/shield/simulate', '', body, ok({ score: 41 }))
    const [k] = [...c.sent.keys()]
    const s = scrubber()
    const shown = s.value(JSON.parse(body))
    expect(shown).not.toEqual(JSON.parse(body))
    expect(keyFor(k!, c.sent.get(k!), s)).toBe(writeKey('POST', '/v1/shield/simulate', '', JSON.stringify(shown)))
    expect(keyFor(k!, c.sent.get(k!), s)).not.toBe(k)
  })

  it('scrubs the request itself, and leaves a read’s key and an unknown body hash as they are', () => {
    const c = new Capture('http://127.0.0.1:5293')
    c.record('POST', '/public/v1/checkout/links/realLinkToken123456789/quote', '', '{"district":"dhaka"}', ok({ total: 5 }))
    const [k] = [...c.sent.keys()]
    const s = scrubber()
    expect(keyFor(k!, c.sent.get(k!), s)).toBe(writeKey('POST', '/public/v1/checkout/links/demo-link-1/quote', '', '{"district":"dhaka"}'))
    expect(keyFor('GET /public/v1/checkout/links/realLinkToken123456789', undefined, s)).toBe('GET /public/v1/checkout/links/demo-link-1')
    expect(keyFor('POST /x #00ff00ff00ff00ff', undefined, s)).toBe('POST /x #00ff00ff00ff00ff')
  })
})

describe('scrubKey', () => {
  it('scrubs the request and keeps the body hash', () => {
    const scrub = (s: string) => s.replace('secret-token', 'demo-link-1')
    expect(scrubKey('GET /public/v1/checkout/links/secret-token', scrub)).toBe('GET /public/v1/checkout/links/demo-link-1')
    expect(scrubKey('POST /public/v1/checkout/links/secret-token/quote #00ff00ff00ff00ff', scrub)).toBe('POST /public/v1/checkout/links/demo-link-1/quote #00ff00ff00ff00ff')
    expect(scrubKey('POST /x #secret-token', scrub)).toBe('POST /x #secret-token')
  })
})

describe('shapeOf', () => {
  it('names screens by their shape', () => {
    expect(shapeOf('/sales/orders/01a267b3-8efa-7e03-9c2c-661b446adee6')).toBe('/sales/orders/:id')
    expect(shapeOf('/sales/orders?status=paid&page=2')).toBe('/sales/orders?page&status')
    expect(shapeOf('/incidents/1042')).toBe('/incidents/:id')
    expect(shapeOf('/billing/products')).toBe('/billing/products')
  })
})

describe('ShapeBudget', () => {
  it('takes the first screens of a shape, then only rows of a status not seen yet', () => {
    const b = new ShapeBudget(2, 2)
    expect(b.admit('/orders/:id', 'Paid')).toBe(true)
    expect(b.admit('/orders/:id', 'Paid')).toBe(true)
    expect(b.admit('/orders/:id', 'Paid')).toBe(false)
    expect(b.admit('/orders/:id', '')).toBe(false)
    expect(b.admit('/orders/:id', 'Refunded')).toBe(true)
    expect(b.admit('/orders/:id', 'Refunded')).toBe(false)
    expect(b.admit('/orders/:id', 'Cancelled')).toBe(true)
    expect(b.admit('/orders/:id', 'Returned')).toBe(false)
    expect(b.admit('/contacts/:id')).toBe(true)
  })
})

describe('timeboxed', () => {
  it('gives the value of work that ends in time', async () => {
    expect(await timeboxed(1000, Promise.resolve(7))).toEqual({ timedOut: false, value: 7 })
  })

  it('gives up on work that does not, and swallows its later failure', async () => {
    let fail: (e: Error) => void = () => undefined
    const work = new Promise<number>((_r, reject) => (fail = reject))
    expect(await timeboxed(10, work)).toEqual({ timedOut: true })
    fail(new Error('too late'))
    await new Promise((r) => setTimeout(r, 5))
  })

  it('passes a failure in time on', async () => {
    await expect(timeboxed(1000, Promise.reject(new Error('no')))).rejects.toThrow('no')
  })
})

describe('settled', () => {
  it('says how the work ended: done, failed or out of time', async () => {
    expect(await settled(1000, Promise.resolve(3))).toEqual({ kind: 'done', value: 3 })
    const failed = await settled(1000, Promise.reject(new Error('quote screen gone')))
    expect(failed.kind === 'failed' && failed.error.message).toBe('quote screen gone')
    expect(await settled(10, new Promise(() => undefined))).toEqual({ kind: 'timedOut' })
  })
})

describe('outsideBlocker', () => {
  it('refuses whatever is sent through it, and counts it by host', async () => {
    const b = await outsideBlocker()
    try {
      expect(b.proxy.bypass.split(',')).toEqual(['127.0.0.1', 'localhost', '[::1]'])
      const port = Number(new URL(b.proxy.server).port)
      const status = await new Promise<number>((resolve, reject) => {
        const req = request({ host: '127.0.0.1', port, method: 'GET', path: 'http://fonts.example.test/css?family=x' }, (res) => {
          res.resume()
          resolve(res.statusCode ?? 0)
        })
        req.on('error', reject)
        req.end()
      })
      expect(status).toBe(403)
      expect(Object.fromEntries(b.refused)).toEqual({ 'fonts.example.test': 1 })
    } finally {
      await b.close()
    }
  })
})

describe('pathOf', () => {
  it('reads the app’s own path under its base', () => {
    const dev = { origin: 'http://127.0.0.1:5291', base: '' }
    const site = { origin: 'http://localhost:8766', base: '/app' }
    expect(pathOf('http://127.0.0.1:5291/sales/orders?x=1', dev)).toBe('/sales/orders?x=1')
    expect(pathOf('http://localhost:8766/app/sales/orders', site)).toBe('/sales/orders')
    expect(pathOf('http://localhost:8766/app', site)).toBe('/')
    expect(pathOf('http://localhost:8766/application', site)).toBeNull()
    expect(pathOf('http://localhost:8766/ops/x', site)).toBeNull()
    expect(pathOf('https://example.test/app/x', site)).toBeNull()
  })
})
