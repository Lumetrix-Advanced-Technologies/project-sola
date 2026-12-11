// Unit tests of the Owletly n8n node's request building and webhook signature check (Node 24 runs TypeScript with
// type stripping; no n8n runtime needed). Run: node --test (in integrations/apps/n8n).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createHmac } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { idempotencyKey, operations, triggerEvents, verifySignature } from '../nodes/Owletly/shared.ts'

test('operations build Owletly API requests', () => {
  const create = operations['order:create']!
  assert.equal(create.method, 'POST')
  assert.equal(create.path({}), '/v1/sales/orders')
  assert.deepEqual(create.body!({ customerName: 'Rina', customerPhone: '01712345678', addressLine1: 'House 1', district: 'Dhaka', sku: 'PANJ-M', qty: 2 }).lines,
    [{ sku: 'PANJ-M', qty: '2' }])
  assert.equal(operations['order:get']!.path({ number: 'SO 1' }), '/v1/sales/orders/by-number/SO%201')
  assert.deepEqual(operations['product:search']!.query!({ query: 'panjabi', limit: 5 }), { q: 'panjabi', limit: 5 })
  assert.equal(operations['stock:adjust']!.body!({ productId: 'p', warehouseId: 'w', qty: -2, reason: 'damaged' }).note, 'damaged')
  assert.ok(create.idempotent && operations['stock:adjust']!.idempotent)
})

test('idempotency keys: the mapped reference, else unique', () => {
  assert.equal(idempotencyKey(' row-17 '), 'n8n-row-17')
  assert.notEqual(idempotencyKey(''), idempotencyKey(''))
})

test('deliveries are accepted only with a valid, recent signature', () => {
  const raw = '{"id":"evt_1","type":"sales.order.created"}'
  const t = 1796600000
  const sig = `t=${t},v1=` + createHmac('sha256', 'whsec_x').update(`${t}.${raw}`).digest('hex')
  assert.equal(verifySignature('whsec_x', sig, raw, t), true)
  assert.equal(verifySignature('whsec_x', sig, raw, t + 301), false)
  assert.equal(verifySignature('whsec_y', sig, raw, t), false)
  assert.equal(verifySignature('whsec_x', undefined, raw, t), false)
})

test('the package meets n8n verification basics', () => {
  const pkg = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'))
  assert.match(pkg.name, /^n8n-nodes-/)
  assert.ok(pkg.keywords.includes('n8n-community-node-package'))
  assert.equal(pkg.license, 'MIT')
  assert.equal(pkg.dependencies, undefined, 'no runtime dependencies')
  assert.equal(pkg.n8n.nodes.length, 2)
  assert.ok(triggerEvents.every((e) => /^[a-z]+\.[a-z_.]+$/.test(e.value)))
})
