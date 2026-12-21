// The node classes load without the n8n runtime (type-only imports) and describe themselves the way n8n's linter
// expects: names, credentials, a trigger webhook.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { Owletly } from '../nodes/Owletly/Owletly.node.ts'
import { OwletlyTrigger } from '../nodes/OwletlyTrigger/OwletlyTrigger.node.ts'
import { OwletlyApi } from '../credentials/OwletlyApi.credentials.ts'

test('node descriptions', () => {
  const n = new Owletly().description
  assert.equal(n.name, 'owletly')
  assert.deepEqual(n.credentials, [{ name: 'owletlyApi', required: true }])
  const tr = new OwletlyTrigger().description
  assert.equal(tr.webhooks?.[0]?.httpMethod, 'POST')
  const c = new OwletlyApi()
  assert.equal(c.name, 'owletlyApi')
  assert.equal(c.test.request.url, '/v1/identity/me')
  assert.equal((c.properties[0]!.typeOptions as { password: boolean }).password, true)
})
