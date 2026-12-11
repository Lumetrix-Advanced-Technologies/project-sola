'use strict'
// Structure checks of the Owletly Make app against Make's review prerequisites (every file parses; a universal module;
// labels and descriptions; searches limited; the key never logged; the connection tested on /v1/identity/me), and the
// signature function. Run: node --test (in integrations/apps/make).
const test = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const crypto = require('node:crypto')
const verify = require('../functions/verifyOwletlySignature')

const root = path.join(__dirname, '..')
const read = (...p) => JSON.parse(fs.readFileSync(path.join(root, ...p), 'utf8'))

test('every definition file is JSON', () => {
  const walk = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(path.join(dir, e.name)) : [path.join(dir, e.name)]))
  const files = walk(root).filter((f) => /\.(imljson|json)$/.test(f) && !f.includes('node_modules'))
  assert.ok(files.length >= 20, 'files ' + files.length)
  for (const f of files) assert.doesNotThrow(() => JSON.parse(fs.readFileSync(f, 'utf8')), f)
})

test('modules follow the review prerequisites', () => {
  const modules = fs.readdirSync(path.join(root, 'modules'))
  assert.ok(modules.includes('makeApiCall'), 'a universal module')
  for (const m of modules) {
    const meta = read('modules', m, 'metadata.json')
    assert.equal(meta.name, m)
    assert.ok(meta.label && meta.description && meta.connection === 'owletly-api-key', m)
    assert.ok(fs.existsSync(path.join(root, 'modules', m, 'interface.imljson')), m + ' interface')
    if (meta.type === 'search') {
      const params = read('modules', m, 'mappable-parameters.imljson')
      assert.ok(params.some((p) => p.name === 'limit' && p.required), m + ' needs a limit')
      assert.ok(read('modules', m, 'communication.imljson').response.limit, m + ' honours it')
    }
    if (meta.type === 'instant_trigger') assert.equal(meta.webhook, 'owletly-events')
  }
  const create = read('modules', 'createOrder', 'communication.imljson')
  assert.match(create.headers['Idempotency-Key'], /parameters\.idempotencyKey/)
})

test('the key is sent as a bearer token, never logged, and the connection is verified', () => {
  const base = read('base.imljson')
  assert.equal(base.baseUrl, 'https://api.owletly.com')
  assert.equal(base.headers.Authorization, 'Bearer {{connection.apiKey}}')
  assert.deepEqual(base.log.sanitize, ['request.headers.authorization'])
  const conn = read('connections', 'apiKey', 'communication.imljson')
  assert.match(conn.url, /\/v1\/identity\/me$/)
  assert.deepEqual(conn.log.sanitize, ['request.headers.authorization'])
  assert.equal(read('connections', 'apiKey', 'parameters.imljson')[0].type, 'password')
  const attach = read('webhooks', 'events', 'attach.imljson')
  assert.equal(attach.url, '/v1/connect/webhook-endpoints')
  assert.equal(read('webhooks', 'events', 'detach.imljson').method, 'DELETE')
})

test('the webhook signature function accepts Owletly deliveries only', () => {
  const raw = '{"id":"evt_1"}'
  const t = 1796600000
  const sig = 't=' + t + ',v1=' + crypto.createHmac('sha256', 's3cret').update(t + '.' + raw).digest('hex')
  assert.equal(verify('s3cret', sig, raw, t), true)
  assert.equal(verify('s3cret', sig, raw + ' ', t), false)
  assert.equal(verify('other', sig, raw, t), false)
  assert.equal(verify('s3cret', sig, raw, t + 400), false)
})
