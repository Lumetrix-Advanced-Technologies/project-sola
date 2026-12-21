'use strict'
// Unit tests of the Owletly Zapier integration without the Zapier runtime: a fake `z` records the requests.
// Run: node --test integrations/apps/zapier/test/
const test = require('node:test')
const assert = require('node:assert/strict')
const crypto = require('node:crypto')
const app = require('../index')
const { addAuth, handleErrors, verifySignature } = require('../lib/owletly')

class ZError extends Error {
  constructor(message, code, status) {
    super(message)
    this.code = code
    this.status = status
  }
}

function fakeZ(responses = []) {
  const calls = []
  return {
    calls,
    errors: { Error: ZError, ThrottledError: class extends Error {} },
    console: { log() {} },
    request: async (req) => {
      calls.push(typeof req === 'string' ? { url: req } : req)
      const next = responses.length > 1 ? responses.shift() : responses[0] || { status: 200, data: {} }
      return next
    },
  }
}

test('every trigger, action and search is described the way Zapier reviews it', () => {
  for (const [kind, prefix] of [['triggers', 'Triggers when'], ['creates', /^(Creates|Adds)/], ['searches', 'Finds']]) {
    for (const [key, def] of Object.entries(app[kind])) {
      assert.equal(def.key, key)
      assert.ok(def.noun && def.display.label, `${key} label`)
      assert.match(def.display.label, /^[A-Z][a-z]*( [A-Z][a-z]*)*$/, `${key} label in title case`)
      assert.ok(typeof prefix === 'string' ? def.display.description.startsWith(prefix) : prefix.test(def.display.description), `${key} description`)
      assert.ok(def.operation.sample, `${key} sample`)
    }
  }
  assert.equal(app.authentication.fields.find((f) => f.key === 'api_key').type, 'password')
  assert.doesNotMatch(app.authentication.connectionLabel, /api_key\b(?!\.name)/)
})

test('requests carry the key as a bearer token and go to the https API only', () => {
  const r = addAuth({ url: '/v1/identity/me', headers: {} }, null, { authData: { api_key: 'owletly_sk_x' } })
  assert.equal(r.url, 'https://api.owletly.com/v1/identity/me')
  assert.equal(r.headers.Authorization, 'Bearer owletly_sk_x')
  const staging = addAuth({ url: '/v1/x' }, null, { authData: { api_key: 'k', api_url: 'https://api.staging.owletly.com/' } })
  assert.equal(staging.url, 'https://api.staging.owletly.com/v1/x')
  assert.throws(() => addAuth({ url: '/v1/x' }, null, { authData: { api_url: 'http://api.owletly.com' } }), /https/)
})

test('problem answers become readable errors; 401 is an authentication error', () => {
  const z = fakeZ()
  assert.throws(() => handleErrors({ status: 401, json: { detail: 'invalid or revoked API key' } }, z), (e) => e.code === 'AuthenticationError')
  assert.throws(() => handleErrors({ status: 422, json: { code: 'insufficient_stock', detail: 'only 1 left' } }, z), /only 1 left/)
  assert.equal(handleErrors({ status: 200 }, z).status, 200)
})

test('a REST hook subscribes one event type and unsubscribes by endpoint id', async () => {
  const z = fakeZ([{ status: 201, data: { endpoint: { id: 'ep 1' }, secret: 'whsec_x' } }])
  const t = app.triggers.new_order.operation
  const sub = await t.performSubscribe(z, { targetUrl: 'https://hooks.zapier.com/1' })
  assert.deepEqual(z.calls[0].body.event_types, ['sales.order.created'])
  assert.equal(z.calls[0].body.url, 'https://hooks.zapier.com/1')
  await t.performUnsubscribe(z, { subscribeData: sub })
  assert.equal(z.calls[1].method, 'DELETE')
  assert.equal(z.calls[1].url, '/v1/connect/webhook-endpoints/ep%201')
})

test('a delivery is accepted only with a valid signature', async () => {
  const secret = 'whsec_test'
  const env = { id: 'evt_1', type: 'sales.order.created', created_at: '2026-12-07T10:00:00Z', data: { order_id: 'o1', number: 'SO-1' } }
  const raw = JSON.stringify(env)
  const t = Math.floor(Date.now() / 1000)
  const sig = 't=' + t + ',v1=' + crypto.createHmac('sha256', secret).update(t + '.' + raw).digest('hex')
  const perform = app.triggers.new_order.operation.perform
  const ok = await perform(fakeZ(), { subscribeData: { secret }, cleanedRequest: env, rawRequest: { content: raw, headers: { 'Http-X-Owletly-Signature': sig } } })
  assert.deepEqual(ok, [{ id: 'evt_1', type: 'sales.order.created', created_at: '2026-12-07T10:00:00Z', order_id: 'o1', number: 'SO-1' }])
  const forged = await perform(fakeZ(), { subscribeData: { secret }, cleanedRequest: env, rawRequest: { content: raw, headers: { 'Http-X-Owletly-Signature': 't=' + t + ',v1=00' } } })
  assert.deepEqual(forged, [])
  assert.equal(verifySignature(secret, sig, raw, t + 301), false, 'an old delivery is refused')
  // two signatures during a rotation: either secret's passes
  const both = sig + ',v1=' + crypto.createHmac('sha256', 'whsec_old').update(t + '.' + raw).digest('hex')
  assert.equal(verifySignature('whsec_old', both, raw, t), true)
})

test('create order is idempotent and names the line by SKU', async () => {
  const z = fakeZ([{ status: 201, data: { id: 'o1', number: 'SO-1' } }])
  const out = await app.creates.create_order.operation.perform(z, { inputData: { customer_name: 'Rina', customer_phone: '01712345678',
    address_line1: 'House 1', district: 'Dhaka', sku: 'PANJ-M', qty: 2, idempotency_key: 'row-17' } })
  assert.equal(out.number, 'SO-1')
  assert.equal(z.calls[0].headers['Idempotency-Key'], 'row-17')
  assert.deepEqual(z.calls[0].body.lines, [{ sku: 'PANJ-M', qty: '2' }])
  const z2 = fakeZ([{ status: 201, data: {} }])
  await app.creates.adjust_stock.operation.perform(z2, { inputData: { product_id: 'p', warehouse_id: 'w', qty: -2, reason: 'damaged' } })
  assert.match(z2.calls[0].headers['Idempotency-Key'], /^zapier-/)
  assert.equal(z2.calls[0].body.lines[0].qty, '-2')
})

test('find order answers nothing for an unknown number', async () => {
  const z = fakeZ([{ status: 404, data: {} }])
  assert.deepEqual(await app.searches.find_order.operation.perform(z, { inputData: { number: 'SO-404' } }), [])
})
