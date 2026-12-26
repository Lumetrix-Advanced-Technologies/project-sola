import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { bringToLife, filterRules, isListBody, keyParts, lookup, narrowList, writeKey, type FixtureFile, type RecordedResponse } from '../fixtures'
import { Overlay, STORE_PREFIX, neverKept, shapeOf, type StorageLike } from './overlay'
import { newId, withReferences } from './records'

const ok = (body: unknown, status = 200): RecordedResponse => ({ status, type: 'application/json', body })
const NOW = '2026-12-12T09:30:00.000Z'

const contact = (id: string, name: string, lifecycle: string, extra: Record<string, unknown> = {}) => ({
  id,
  kind: 'person',
  name,
  phone: '',
  lifecycle,
  source_channel: 'whatsapp',
  tags: [] as string[],
  notes: `${name} likes jamdani`,
  owner_user_id: null,
  stats: { orders_count: 3, ltv_minor: 0, currency: 'BDT' },
  version: 4,
  first_seen_at: '2026-11-02T08:00:00Z',
  created_at: '2026-11-02T08:00:00Z',
  updated_at: '2026-11-20T08:00:00Z',
  ...extra,
})

const A = '01a267b3-7c0d-7ef6-b1bc-e4f1ece26083'
const B = '01a267b3-7c0e-7aa1-91bc-e4f1ece26084'
const C = '53c6ff78-6774-59b4-b90b-6a91c6f3c191'
const STAGE_NEW = '01a267b3-808f-73f2-a5d8-43e4bcc7860e'
const STAGE_WON = '01a267b3-8090-7108-a94e-732a509530e6'

function recording(): Record<string, RecordedResponse> {
  const contacts = [contact(A, 'Imran Chowdhury', 'lead'), contact(B, 'Afsana Mimi', 'customer', { tags: ['vip'], phone: '+8801000000001' }), contact(C, 'Puja Saha', 'customer')]
  return {
    'GET /v1/crm/contacts?limit=50': ok({ data: contacts, next_cursor: null }),
    [`GET /v1/crm/contacts/${B}`]: ok({ ...contacts[1], identities: [{ id: 'i-1', contact_id: B, channel: 'messenger' }] }),
    [`GET /v1/crm/contacts/${B}/timeline`]: ok({ data: [{ id: 't-1', kind: 'note' }], next_cursor: 'x' }),
    [`GET /v1/crm/contacts/${B}/summary`]: ok({ contact_id: B, lifecycle: 'customer', orders: 3, spent_minor: 575000, last_note: 'Called back', currency: 'BDT', last_order_at: '2026-11-30T10:00:00Z' }),
    [`GET /v1/crm/contacts/${C}/summary`]: ok({ contact_id: C, lifecycle: 'customer', orders: 0, spent_minor: 0, last_note: '', currency: 'BDT', last_order_at: null }),
    // a collection whose single record answers under `data`
    'GET /v1/stock/warehouses': ok({ data: [{ id: 'w-1', code: 'DHK', name: 'Dhaka main', kind: 'main' }], next_cursor: null }),
    'GET /v1/stock/warehouses/w-1': ok({ data: { id: 'w-1', code: 'DHK', name: 'Dhaka main', kind: 'main', bins: 12 } }),
    // a collection with references to records elsewhere in the recording
    'GET /v1/crm/deals?pipeline_id=p-1': ok({
      data: [{ id: 'd-1', title: 'Eid order', contact_id: A, contact: { id: A, name: 'Imran Chowdhury' }, stage_id: STAGE_NEW, stage_name: 'New', value_minor: 1000, expires_at: '2099-01-01T00:00:00Z' }],
    }),
    'GET /v1/crm/pipelines': ok({ data: [{ id: 'p-1', name: 'Sales', stages: [{ id: STAGE_NEW, name: 'New' }, { id: STAGE_WON, name: 'Won' }] }] }),
    'GET /v1/closer/settings': ok({ settings: { auto_reply: true, greeting: 'Hello' }, updated_by: 'u-1' }),
    'GET /v1/identity/api-keys': ok({ data: [] }),
    'GET /v1/billing/refunds': ok({ data: [{ id: 'r-1', amount_minor: 100 }] }),
    'POST /v1/crm/segments/preview': ok({ count: 4 }),
    // records that are archived, not deleted
    'GET /v1/stock/products?limit=50': ok({ data: [product('p-1', 'Jamdani Saree', 'DT-SAR-001'), product('p-2', 'Lawn Three-Piece', 'DT-3PC-001')], next_cursor: null }),
    'GET /v1/stock/products?include_archived=true&limit=50': ok({ data: [product('p-1', 'Jamdani Saree', 'DT-SAR-001'), product('p-2', 'Lawn Three-Piece', 'DT-3PC-001')], next_cursor: null }),
    'GET /v1/stock/products/p-1': ok(product('p-1', 'Jamdani Saree', 'DT-SAR-001')),
    // a filter owletly-core applies by a rule of its own ("open" includes "monitoring")
    'GET /ops/v1/incidents?status=open': ok({ data: [{ id: 'inc-1', title: 'Courier lag', status: 'monitoring', severity: 'minor' }] }),
    // records whose money owletly-core works out from their lines, and a collection whose POST answers something else
    'GET /v1/sales/orders?limit=50': ok({ data: [order('o-1', 'SO-2026-000001'), order('o-2', 'SO-2026-000002')], next_cursor: null }),
    'GET /v1/stock/moves?limit=50': ok({ data: [{ id: 'm-1', operation_id: 'op-1', product_id: 'p-1', qty: '1', kind: 'adjustment', ref: '', note: '', unit_cost_minor: 230000 }] }),
    // a record with lines that carry no money of its own (a campaign and its prizes), its stats under it
    'GET /v1/play/campaigns?limit=50': ok({ data: [campaign('pc-1', 'Monsoon Spin', 'ended'), { ...campaign('pc-2', 'Winter Wheel', 'active'), created_at: '2026-11-20T00:00:00Z' }] }),
    'GET /v1/play/campaigns/pc-1': ok({ ...campaign('pc-1', 'Monsoon Spin', 'ended'), prizes: [{ id: 'pz-1', campaign_id: 'pc-1', label: '5% off', value: 500, awarded_count: 4, min_order_minor: 80000 }] }),
    'GET /v1/play/campaigns/pc-1/stats': ok({ campaign_id: 'pc-1', status: 'ended', plays: 12, wins: 7, vouchers: { issued: 7, redeemed: 3 }, cost: { currency: 'BDT', budget_minor: 1500000, spent_minor: 65000 } }),
  }
}

function product(id: string, name: string, sku: string) {
  return { id, name, sku, list_price_minor: 42000, tax_rate_bp: 1500, variant_count: 2, archived_at: null, version: 3, created_at: '2026-10-01T08:00:00Z', updated_at: '2026-11-01T08:00:00Z' }
}

function order(id: string, number: string) {
  return {
    id,
    number,
    status: 'ready_for_dispatch',
    contact_id: A,
    items_total_minor: 325000,
    tax_minor: 42391,
    total_minor: 331000,
    source: number.endsWith('1') ? { marketplace: { platform: 'daraz', connection_id: C } } : {},
    lines: [{ id: `${id}-l1`, product_id: 'p-1', name: 'Jamdani Saree', qty: '1', unit_price_minor: 325000, tax_minor: 42391 }],
    created_at: '2026-11-02T08:00:00Z',
  }
}

function campaign(id: string, name: string, status: string) {
  return { id, kind: 'spin_wheel', name, status, budget_minor: 1500000, spent_minor: 65000, max_plays_per_contact: 1, plays_count: 12, theme: { brand_name: 'Dhaka Threads', title: `${name} surprise` }, created_at: '2026-09-06T00:00:00Z', updated_at: '2026-10-11T00:00:00Z' }
}

function memoryStore(): StorageLike & { map: Map<string, string> } {
  const map = new Map<string, string>()
  return { map, getItem: (k) => map.get(k) ?? null, setItem: (k, v) => void map.set(k, v), removeItem: (k) => void map.delete(k) }
}

function setup(store: StorageLike | null = memoryStore(), responses = recording()) {
  const overlay = new Overlay({ app: 'console', responses, live: (b) => structuredClone(b), store, now: () => NOW })
  // what start.ts does with a read: this tab's own answer, else the recording (narrowed when it is another query's)
  const get = (path: string, search = '') => {
    const own = overlay.read(path, search)
    if (own) return own
    const m = lookup(responses, 'GET', path, search)
    if (!m) return null
    const body = m.kind === 'similar' ? narrowList(structuredClone(m.response.body), search) : structuredClone(m.response.body)
    return { ...m.response, body: overlay.after(path, search, body) }
  }
  const names = (search = '?limit=50') => (get('/v1/crm/contacts', search)?.body as { data: { name: string }[] }).data.map((c) => c.name)
  return { overlay, get, names, responses }
}

describe('a record made in this tab', () => {
  it('is built from a recorded item, answers 201 in the item GET’s shape and leads the list', () => {
    const { overlay, get, names } = setup()
    const made = overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam', phone: '01712345678', lifecycle: 'lead', tags: ['new'] }))
    expect(made?.status).toBe(201)
    const rec = made?.body as Record<string, unknown>
    // bare, like GET /v1/crm/contacts/<id>; a UUID of the template's version (7)
    expect(rec.id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(rec).toMatchObject({ name: 'Nadia Islam', phone: '01712345678', tags: ['new'], kind: 'person', source_channel: 'whatsapp', owner_user_id: null })
    // a new record's own times are now, its counters empty, the template's own words gone, the detail fields there
    expect(rec).toMatchObject({ created_at: NOW, updated_at: NOW, first_seen_at: NOW, version: 1, notes: '', identities: [] })
    expect(rec.stats).toEqual({ orders_count: 0, ltv_minor: 0, currency: 'BDT' })
    expect(names()).toEqual(['Nadia Islam', 'Imran Chowdhury', 'Afsana Mimi', 'Puja Saha'])
    expect(get(`/v1/crm/contacts/${String(rec.id)}`)?.body).toEqual(rec)
    expect(overlay.changed).toBe(true)
  })

  it('shows only where the list’s filters let it', () => {
    const { overlay, names } = setup()
    overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam', lifecycle: 'lead' }))
    expect(names('?limit=50&lifecycle=customer')).toEqual(['Afsana Mimi', 'Puja Saha'])
    expect(names('?limit=50&lifecycle=lead')).toEqual(['Nadia Islam', 'Imran Chowdhury'])
    expect(names('?limit=50&q=nadia')).toEqual(['Nadia Islam'])
    expect(names('?limit=2')).toEqual(['Nadia Islam', 'Imran Chowdhury'])
    // a further page never repeats it
    expect(names('?limit=50&cursor=c2')).toEqual([])
  })

  it('answers what sits under it with a recorded sibling as a new record has it (no activity yet)', () => {
    const { overlay, get } = setup()
    const id = String((overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))?.body as { id: string }).id)
    expect(get(`/v1/crm/contacts/${id}/timeline`)?.body).toEqual({ data: [], next_cursor: null })
    // its own fields (lifecycle) from the record, numbers 0, the sibling's words gone, kinds of value as recorded
    expect(get(`/v1/crm/contacts/${id}/summary`)?.body).toEqual({ contact_id: id, lifecycle: 'lead', orders: 0, spent_minor: 0, last_note: '', currency: 'BDT', last_order_at: null })
    expect(get(`/v1/crm/contacts/${id}/never-recorded`)).toBeNull()
  })

  it('answers a single read asked about it (?product_id=<it>) as for a new record, never another record’s', () => {
    const responses = recording()
    const quote = (id: string, minor: number, available = true) => ({ product_id: id, price: { minor, currency: 'BDT' }, available, rule: 'regular', valid_until: '2099-01-31T18:00:00Z', at: '2026-12-01T10:00:00Z', detail: 'Eid offer' })
    // the first recorded product is out of season (not available); most are
    responses['GET /v1/stock/quote?product_id=p-1'] = ok(quote('p-1', 24500, false))
    responses['GET /v1/stock/quote?product_id=p-2'] = ok(quote('p-2', 39000))
    responses['GET /v1/stock/quote?product_id=p-3'] = ok(quote('p-3', 12000))
    const { overlay, get } = setup(memoryStore(), responses)
    const id = String((overlay.write('POST', '/v1/stock/products', JSON.stringify({ name: 'Tangail Tant', list_price_minor: 180000 }))?.body as { id: string }).id)
    // its own price, its id, the time it was made; available as most are; how long the price holds stays; the other
    // product's words gone
    expect(get('/v1/stock/quote', `?product_id=${id}`)?.body).toEqual({ product_id: id, price: { minor: 180000, currency: 'BDT' }, available: true, rule: 'regular', valid_until: '2099-01-31T18:00:00Z', at: NOW, detail: '' })
    // a recorded product is answered from the recording as before
    expect(get('/v1/stock/quote', '?product_id=p-2')?.body).toEqual(quote('p-2', 39000))
  })

  it('answers in the shape of the collection’s item GET ({data: …})', () => {
    const { overlay, get } = setup()
    const made = overlay.write('POST', '/v1/stock/warehouses', JSON.stringify({ code: 'CTG', name: 'Chattogram' }))
    const rec = (made?.body as { data: Record<string, unknown> }).data
    expect(rec).toMatchObject({ code: 'CTG', name: 'Chattogram', kind: 'main', bins: 12 })
    expect(String(rec.id)).toMatch(/^w-|^demo-/)
    expect(get(`/v1/stock/warehouses/${String(rec.id)}`)?.body).toEqual({ data: rec })
    expect((get('/v1/stock/warehouses')?.body as { data: unknown[] }).data[0]).toEqual(rec)
  })

  it('follows the references the request picks (a contact, a stage) and keeps future times', () => {
    const { overlay } = setup()
    const made = overlay.write('POST', '/v1/crm/deals', JSON.stringify({ title: 'Wedding order', contact_id: B, stage_id: STAGE_WON }))
    // money the body does not give is 0, never the sample's
    expect(made?.body).toMatchObject({ title: 'Wedding order', contact_id: B, contact: { id: B, name: 'Afsana Mimi' }, stage_id: STAGE_WON, stage_name: 'Won', value_minor: 0, expires_at: '2099-01-01T00:00:00Z' })
    // no item GET recorded for deals: its detail answers as before (outside the recording), never a half record
    const id = String((made?.body as { id: string }).id)
    expect(overlay.read(`/v1/crm/deals/${id}`)).toBeNull()
    // a reference the body leaves to the template shows the template's (its stage and that stage's name, together)
    expect(overlay.write('POST', '/v1/crm/deals', JSON.stringify({ title: 'Gift box', contact_id: B }))?.body).toMatchObject({ stage_id: STAGE_NEW, stage_name: 'New' })
  })

  it('makes nothing twice for a retried request (Idempotency-Key)', () => {
    const { overlay, names } = setup()
    const body = JSON.stringify({ name: 'Nadia Islam' })
    const first = overlay.write('POST', '/v1/crm/contacts', body, { idempotencyKey: 'k-1' })
    const again = overlay.write('POST', '/v1/crm/contacts', body, { idempotencyKey: 'k-1' })
    expect(again?.body).toEqual(first?.body)
    expect(names().filter((n) => n === 'Nadia Islam')).toHaveLength(1)
  })
})

describe('an edit in this tab', () => {
  it('merges into the recorded record, in the record’s types, and every read shows it', () => {
    const { overlay, get, names } = setup()
    const saved = overlay.write('PATCH', `/v1/crm/contacts/${B}`, JSON.stringify({ name: 'Afsana Rahman', phone: null, version: 4 }))
    expect(saved?.status).toBe(200)
    expect(saved?.body).toMatchObject({ id: B, name: 'Afsana Rahman', phone: '', version: 5, updated_at: NOW, identities: [{ id: 'i-1' }] })
    expect(get(`/v1/crm/contacts/${B}`)?.body).toMatchObject({ name: 'Afsana Rahman', version: 5 })
    expect(names()).toContain('Afsana Rahman')
    // a second edit builds on the first
    overlay.write('PATCH', `/v1/crm/contacts/${B}`, JSON.stringify({ lifecycle: 'lead' }))
    expect(get(`/v1/crm/contacts/${B}`)?.body).toMatchObject({ name: 'Afsana Rahman', lifecycle: 'lead', version: 6 })
    expect(names('?limit=50&lifecycle=customer')).toEqual(['Puja Saha'])
  })

  it('moves a record to another stage with that stage’s name', () => {
    const { overlay, get } = setup()
    overlay.write('PATCH', '/v1/crm/deals/d-1', JSON.stringify({ stage_id: STAGE_WON }))
    expect((get('/v1/crm/deals', '?pipeline_id=p-1')?.body as { data: unknown[] }).data[0]).toMatchObject({ stage_id: STAGE_WON, stage_name: 'Won' })
  })

  it('edits a record made in this tab', () => {
    const { overlay, get } = setup()
    const id = String((overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))?.body as { id: string }).id)
    overlay.write('PUT', `/v1/crm/contacts/${id}`, JSON.stringify({ name: 'Nadia Hossain' }))
    expect(get(`/v1/crm/contacts/${id}`)?.body).toMatchObject({ name: 'Nadia Hossain', version: 2 })
  })

  it('merges into a recorded resource that is not a list (settings), into the member that holds the fields', () => {
    const { overlay, get } = setup()
    const saved = overlay.write('PATCH', '/v1/closer/settings', JSON.stringify({ greeting: 'Assalamu alaikum' }))
    expect(saved?.body).toEqual({ settings: { auto_reply: true, greeting: 'Assalamu alaikum' }, updated_by: 'u-1' })
    expect(get('/v1/closer/settings')?.body).toEqual(saved?.body)
  })
})

describe('a delete in this tab', () => {
  it('leaves the record out of the lists and makes its item GET a 404', () => {
    const { overlay, get, names } = setup()
    const gone = overlay.write('DELETE', `/v1/crm/contacts/${B}`, '')
    expect(gone?.status).toBe(200)
    expect(names()).toEqual(['Imran Chowdhury', 'Puja Saha'])
    expect(get(`/v1/crm/contacts/${B}`)).toMatchObject({ status: 404, body: { code: 'not_found' } })
  })

  it('removes a record made in this tab', () => {
    const { overlay, get, names } = setup()
    const id = String((overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))?.body as { id: string }).id)
    overlay.write('DELETE', `/v1/crm/contacts/${id}`, '')
    expect(names()).not.toContain('Nadia Islam')
    expect(get(`/v1/crm/contacts/${id}`)?.status).toBe(404)
  })
})

describe('what is never kept', () => {
  it('leaves actions, money, messages, identity and unknown shapes to the recorded answer or the 202', () => {
    const { overlay } = setup()
    expect(overlay.write('POST', `/v1/crm/contacts/${B}/restore`, '')).toBeNull()
    expect(overlay.write('POST', '/v1/billing/refunds', JSON.stringify({ amount_minor: 100 }))).toBeNull()
    expect(overlay.write('POST', '/v1/identity/api-keys', JSON.stringify({ name: 'k' }))).toBeNull()
    expect(overlay.write('POST', '/v1/crm/segments/preview', JSON.stringify({ rules: [] }))).toBeNull()
    // a body that is not JSON, not an object, or not about the collection's records
    expect(overlay.write('POST', '/v1/crm/contacts', 'name=Nadia')).toBeNull()
    expect(overlay.write('POST', '/v1/crm/contacts', '["Nadia"]')).toBeNull()
    expect(overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ csv_url: 'x', mapping: {}, dry_run: true }))).toBeNull()
    expect(overlay.write('PATCH', '/v1/crm/contacts/nobody', JSON.stringify({ name: 'x' }))).toBeNull()
    expect(overlay.changed).toBe(false)
  })

  it('knows the paths whose writes stay accepted only', () => {
    for (const p of [
      '/v1/payments/attempts',
      '/v1/billing/token-packs/buy',
      '/v1/closer/conversations/x/messages',
      '/v1/closer/broadcasts',
      '/v1/connect/connections/x/sync',
      '/public/v1/checkout/orders',
      '/v1/identity/users',
      '/v1/shield/shipments',
      '/v1/live/sessions',
      '/v1/stock/moves',
      '/v1/books/bank-statements',
      '/v1/books/bank-statement-lines/x/match',
      '/v1/shield/blacklist',
      '/v1/pulse/ad-accounts',
      '/v1/closer/channel-accounts',
      '/v1/stock/products/import',
      '/v1/stock/reorder-rules/run',
      '/v1/closer/conversations/x/reply',
    ]) {
      expect([p, neverKept(p)]).toEqual([p, true])
    }
    for (const p of ['/v1/crm/contacts', '/v1/closer/quick-replies', '/v1/stock/categories', '/v1/sales/orders/x', '/v1/stock/products/x/restore', '/v1/books/accounts']) {
      expect([p, neverKept(p)]).toEqual([p, false])
    }
  })

  it('keeps the recording’s own answer for this very body, and a recorded error keeps nothing', () => {
    const responses = recording()
    const made = contact('c-rec', 'Recorded Person', 'lead')
    responses[writeKey('POST', '/v1/crm/contacts', '', '{"name":"Recorded Person"}')] = ok(made, 201)
    const { overlay, names } = setup(memoryStore(), responses)
    const answer = overlay.write('POST', '/v1/crm/contacts', '{"name":"Recorded Person"}', { recorded: ok(made, 201) })
    expect(answer).toMatchObject({ status: 201, body: made })
    expect(names()[0]).toBe('Recorded Person')
    expect(overlay.write('PATCH', `/v1/crm/contacts/${B}`, '{"name":"x"}', { recorded: ok({ code: 'version_conflict' }, 409) })).toBeNull()
  })
})

describe('archiving in this tab', () => {
  it('archives a record that has archived_at instead of deleting it, and Restore brings it back', () => {
    const { overlay, get } = setup()
    const listed = (search = '?limit=50') => (get('/v1/stock/products', search)?.body as { data: { id: string; archived_at: string | null }[] }).data
    const gone = overlay.write('DELETE', '/v1/stock/products/p-1', '')
    expect(gone).toMatchObject({ status: 200, body: { id: 'p-1', archived_at: NOW, version: 4 } })
    // its page still opens, archived; the lists leave it out unless they ask for archived records too
    expect(get('/v1/stock/products/p-1')).toMatchObject({ status: 200, body: { id: 'p-1', archived_at: NOW } })
    expect(listed().map((p) => p.id)).toEqual(['p-2'])
    expect(listed('?include_archived=true&limit=50').find((p) => p.id === 'p-1')?.archived_at).toBe(NOW)
    const back = overlay.write('POST', '/v1/stock/products/p-1/restore', '')
    expect(back).toMatchObject({ status: 200, body: { id: 'p-1', archived_at: null } })
    expect(listed().map((p) => p.id)).toEqual(['p-1', 'p-2'])
  })

  it('archives a record made in this tab the same way', () => {
    const { overlay, get } = setup()
    const id = String((overlay.write('POST', '/v1/stock/products', JSON.stringify({ name: 'Tangail Tant', sku: 'DT-TNT-001', list_price_minor: 180000 }))?.body as { id: string }).id)
    overlay.write('DELETE', `/v1/stock/products/${id}`, '')
    expect((get('/v1/stock/products', '?limit=50')?.body as { data: { id: string }[] }).data.map((p) => p.id)).toEqual(['p-1', 'p-2'])
    expect(get(`/v1/stock/products/${id}`)?.body).toMatchObject({ name: 'Tangail Tant', archived_at: NOW })
  })
})

describe('what a new record does not take from its sample', () => {
  it('starts counts and money at 0, its own code empty, kinds of value as recorded', () => {
    const { overlay } = setup()
    const rec = overlay.write('POST', '/v1/stock/products', JSON.stringify({ name: 'Tangail Tant' }))?.body as Record<string, unknown>
    expect(rec).toMatchObject({ name: 'Tangail Tant', sku: '', list_price_minor: 0, variant_count: 0, tax_rate_bp: 1500, archived_at: null, version: 1 })
  })

  it('keeps a value most samples share, and leaves out a nested member most samples go without', () => {
    const { overlay, get } = setup()
    const made = overlay.write('POST', '/v1/play/campaigns', JSON.stringify({ kind: 'spin_wheel', name: 'Eid Spin', prizes: [{ label: '10% off', value: 1000 }] }))
    const rec = made?.body as Record<string, unknown>
    // built on the newest recorded campaign (its status), not the first listed
    expect(rec).toMatchObject({ name: 'Eid Spin', status: 'active', budget_minor: 0, spent_minor: 0, plays_count: 0, max_plays_per_contact: 1, theme: { brand_name: 'Dhaka Threads', title: '' } })
    // a prize built on a recorded one: a new id, no awards yet, its money 0
    expect(rec.prizes).toEqual([{ id: expect.stringMatching(/^demo-/) as unknown, campaign_id: rec.id, label: '10% off', value: 1000, awarded_count: 0, min_order_minor: 0 }])
    // what sits under it: its own status, no plays, no money
    expect(get(`/v1/play/campaigns/${String(rec.id)}/stats`)?.body).toEqual({
      campaign_id: rec.id,
      status: 'active',
      plays: 0,
      wins: 0,
      vouchers: { issued: 0, redeemed: 0 },
      cost: { currency: 'BDT', budget_minor: 0, spent_minor: 0 },
    })
  })

  it('never keeps a secret the body carries', () => {
    const store = memoryStore()
    const { overlay } = setup(store)
    const made = overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam', password: 'hunter22', meta: { access_token: 'EAAB-secret', page: 'x' } }))
    expect(made?.body).toMatchObject({ name: 'Nadia Islam', meta: { page: 'x' } })
    expect(made?.body).not.toHaveProperty('password')
    overlay.write('PATCH', `/v1/crm/contacts/${B}`, JSON.stringify({ name: 'Afsana Rahman', api_key: 'owletly_sk_x' }))
    expect([...store.map.values()].join('')).not.toMatch(/hunter22|EAAB-secret|owletly_sk_x/)
  })
})

describe('lines and their money', () => {
  it('leaves a record priced from its lines to owletly-core (an order: 202)', () => {
    const { overlay } = setup()
    expect(overlay.write('POST', '/v1/sales/orders', JSON.stringify({ contact_id: B, lines: [{ product_id: 'p-2', qty: 1 }], submit: false }))).toBeNull()
    // and an edit of its lines, though other edits of it are kept
    expect(overlay.write('PATCH', '/v1/sales/orders/o-1', JSON.stringify({ lines: [{ product_id: 'p-2', qty: 2 }] }))).toBeNull()
    expect(overlay.write('PATCH', '/v1/sales/orders/o-1', JSON.stringify({ number: 'SO-2026-000001', status: 'ready_for_dispatch' }))?.status).toBe(200)
  })

  it('keeps a product with sizes: each built on a recorded size, with the product’s price and category', () => {
    const responses = recording()
    const size = (id: string, sku: string, label: string) => ({ id, parent_id: 'p-2', sku, name: `Lawn Three-Piece (${label})`, attributes: { size: label }, list_price_minor: 42000, category_id: 'cat-1', category_name: 'Sarees', version: 2, created_at: '2026-10-01T08:00:00Z' })
    responses['GET /v1/stock/products/p-1'] = ok({ ...product('p-1', 'Jamdani Saree', 'DT-SAR-001'), variants: [] })
    responses['GET /v1/stock/products/p-2'] = ok({ ...product('p-2', 'Lawn Three-Piece', 'DT-3PC-001'), variants: [size('v-1', 'DT-3PC-001-57', 'M'), size('v-2', 'DT-3PC-001-58', 'L')] })
    responses['GET /v1/stock/categories'] = ok({ data: [{ id: 'cat-1', name: 'Sarees' }, { id: 'cat-2', name: 'Tangail tant' }] })
    const { overlay } = setup(memoryStore(), responses)
    const sizes = ['S', 'M', 'L'].map((s) => ({ attributes: { size: s } }))
    const rec = overlay.write('POST', '/v1/stock/products', JSON.stringify({ name: 'Tangail Tant', sku: 'DT-TNT-001', list_price_minor: 180000, category_id: 'cat-2', variants: sizes }))?.body as Record<string, unknown>
    expect(rec).toMatchObject({ name: 'Tangail Tant', variant_count: 3 })
    const made = rec.variants as Record<string, unknown>[]
    expect(made.map((v) => v.attributes)).toEqual(sizes.map((s) => s.attributes))
    for (const v of made) {
      // its own sku and name left to owletly-core (never the sample's, nor its running number moved on)
      expect(v).toMatchObject({ parent_id: rec.id, sku: '', name: '', list_price_minor: 180000, category_id: 'cat-2', category_name: 'Tangail tant', version: 1, created_at: NOW })
      expect(String(v.id)).toMatch(/^demo-/)
    }
  })

  it('leaves a body whose lines the records do not hold (a stock operation) to the 202', () => {
    const { overlay } = setup()
    // /stock/moves is never kept either; the lines alone would refuse it on another path
    expect(neverKept('/v1/stock/moves')).toBe(true)
    const responses = recording()
    responses['GET /v1/stock/operations?limit=50'] = responses['GET /v1/stock/moves?limit=50']!
    const other = setup(memoryStore(), responses)
    expect(other.overlay.write('POST', '/v1/stock/operations', JSON.stringify({ kind: 'adjustment', ref: 'R1', note: 'n', lines: [{ product_id: 'p-2', qty: '2' }] }))).toBeNull()
    expect(overlay.changed).toBe(false)
  })
})

describe('the lists’ filters', () => {
  it('shows an edited record wherever owletly-core’s own rule would (an "open" incident being monitored)', () => {
    const { overlay, get } = setup()
    overlay.write('PATCH', '/ops/v1/incidents/inc-1', JSON.stringify({ title: 'Courier lag (Pathao)' }))
    expect((get('/ops/v1/incidents', '?status=open')?.body as { data: unknown[] }).data).toEqual([{ id: 'inc-1', title: 'Courier lag (Pathao)', status: 'monitoring', severity: 'minor' }])
  })
})

describe('the tab’s store', () => {
  it('keeps the changes across a reload of the tab and forgets every part’s on reset', () => {
    const store = memoryStore()
    setup(store).overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))
    store.setItem(`${STORE_PREFIX}ops`, '{"v":1,"collections":{},"resources":{},"idem":{}}')
    const again = setup(store)
    expect(again.names()[0]).toBe('Nadia Islam')
    again.overlay.reset()
    expect(store.map.size).toBe(0)
    expect(again.names()[0]).toBe('Imran Chowdhury')
    expect(setup(store).overlay.changed).toBe(false)
  })

  it('starts clean when the changes were made on another recording, and tells whether any part holds changes', () => {
    const store = memoryStore()
    const make = (recordedAt: string) => new Overlay({ app: 'console', responses: recording(), recordedAt, live: (b) => structuredClone(b), store, now: () => NOW })
    make('2026-12-11T00:00:00Z').write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))
    expect(Overlay.storedChanges(store)).toBe(true)
    expect(make('2026-12-11T00:00:00Z').changed).toBe(true)
    // a new recording deployed: the old changes are dropped from the store too
    expect(make('2026-12-20T00:00:00Z').changed).toBe(false)
    expect(Overlay.storedChanges(store)).toBe(false)
    // another part's changes show on this part's banner (Reset demo forgets them all)
    store.setItem(`${STORE_PREFIX}ops`, JSON.stringify({ v: 1, collections: { '/ops/v1/incidents': { created: [], patched: { x: { title: 'y' } }, deleted: [] } }, resources: {}, idem: {} }))
    expect(Overlay.storedChanges(store)).toBe(true)
    expect(Overlay.storedChanges(null)).toBe(false)
  })

  it('works in memory when the browser refuses storage, and survives a store it cannot read', () => {
    const refusing: StorageLike = {
      getItem: () => {
        throw new Error('SecurityError')
      },
      setItem: () => {
        throw new Error('QuotaExceededError')
      },
      removeItem: () => {
        throw new Error('SecurityError')
      },
    }
    const { overlay, names } = setup(refusing)
    overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Nadia Islam' }))
    expect(names()[0]).toBe('Nadia Islam')
    expect(() => overlay.reset()).not.toThrow()
    expect(setup(null).names()[0]).toBe('Imran Chowdhury')

    const garbled = memoryStore()
    garbled.setItem(`${STORE_PREFIX}console`, '{"v":1,"collections":{"/v1/crm/contacts":{"created":"oops"}},"resources":{},"idem":{}}')
    const odd = setup(garbled)
    expect(odd.names()).toEqual(['Imran Chowdhury', 'Afsana Mimi', 'Puja Saha'])
    expect(odd.overlay.changed).toBe(true)
    garbled.setItem(`${STORE_PREFIX}console`, 'not json')
    expect(setup(garbled).overlay.changed).toBe(false)
  })
})

describe('shapes and ids', () => {
  it('finds how an answer holds one record', () => {
    expect(shapeOf({ id: 'x', name: 'n' })).toEqual({ key: null, rest: {} })
    expect(shapeOf({ data: { id: 'x' }, meta: 1 }, 'x')).toEqual({ key: 'data', rest: { meta: 1 } })
    expect(shapeOf({ data: { id: 'x' } }, 'y')).toBeNull()
    expect(shapeOf({ a: { id: 1 }, b: { id: 2 } })).toBeNull()
    expect(shapeOf([{ id: 'x' }])).toBeNull()
  })

  it('makes an id in the template’s format', () => {
    expect(newId('53c6ff78-6774-59b4-b90b-6a91c6f3c191')).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(newId(41, [7, 52])).toBe(53)
    expect(newId('17', ['3', '9'])).toBe('18')
    expect(newId('cus_8f2a1c')).toMatch(/^cus_[0-9a-f]{12}$/)
    expect(newId('w-1')).toMatch(/^demo-[0-9a-f]{12}$/)
  })

  it('fills in what a picked reference shows, and leaves fields the body sets', () => {
    const record = { contact_id: 'a', contact: { id: 'a', name: 'A', phone: '1' }, stage_id: 's', stage_name: 'New' }
    const find = (id: string) => (id === 'b' ? { id: 'b', name: 'B', phone: '2', email: 'x' } : null)
    expect(withReferences(record, { contact_id: 'b' }, find)).toEqual({ contact_id: 'b', contact: { id: 'b', name: 'B', phone: '2' } })
    expect(withReferences(record, { contact_id: 'zz', stage_id: 'zz' }, find)).toEqual({ contact_id: 'zz', contact: { id: 'zz', name: '', phone: '' }, stage_id: 'zz', stage_name: '' })
    expect(withReferences(record, { contact_id: null }, find)).toEqual({ contact_id: null, contact: null })
    expect(withReferences(record, { contact_id: 'a' }, find)).toEqual({ contact_id: 'a' })
    expect(withReferences(record, { stage_id: 'b', stage_name: 'Mine' }, find)).toEqual({ stage_id: 'b', stage_name: 'Mine' })
  })
})

describe('the committed console recording', () => {
  // fixtures/console.json as recorded: what a visitor does on the real screens' collections
  const fixture = JSON.parse(readFileSync(fileURLToPath(new URL('../../fixtures/console.json', import.meta.url)), 'utf8')) as FixtureFile
  const make = () => {
    const responses = fixture.responses
    const rules = filterRules(responses)
    const live = (b: unknown) => bringToLife(b, { origin: 'https://demo.test', days: 0, token: 't' })
    const overlay = new Overlay({ app: 'console', responses, recordedAt: fixture.recordedAt, rules, live, store: memoryStore(), now: () => NOW })
    const get = (path: string, search = '') => {
      const own = overlay.read(path, search)
      if (own) return own
      const m = lookup(responses, 'GET', path, search)
      if (!m) return null
      const body = m.kind === 'similar' ? narrowList(live(m.response.body), search, { rules: rules.get(path), recorded: keyParts(m.key).query }) : live(m.response.body)
      return { ...m.response, body: overlay.after(path, search, body) }
    }
    return { overlay, get }
  }
  const first = (path: string) => {
    const key = Object.keys(fixture.responses).find((k) => k.startsWith(`GET ${path}?`) && isListBody(fixture.responses[k]!.body) && (fixture.responses[k]!.body as { data: unknown[] }).data.length)
    return (fixture.responses[key ?? '']?.body as { data: { id: string }[] } | undefined)?.data[0]
  }
  const numbers = (v: unknown): number[] => (typeof v === 'number' ? [v] : Array.isArray(v) ? v.flatMap(numbers) : v && typeof v === 'object' ? Object.values(v).flatMap(numbers) : [])

  it('leaves orders, stock operations, statements, reports to the network and provider accounts to the 202', () => {
    const { overlay } = make()
    const contact = first('/v1/crm/contacts')?.id
    const product = first('/v1/stock/products')?.id
    expect(contact && product).toBeTruthy()
    const line = { product_id: product, qty: 1 }
    expect(overlay.write('POST', '/v1/sales/orders', JSON.stringify({ channel: 'manual', contact_id: contact, lines: [line], payment_method: 'cod', submit: false }))).toBeNull()
    expect(overlay.write('POST', '/v1/sales/returns', JSON.stringify({ order_id: 'x', lines: [{ line_id: 'y', qty: 1 }] }))).toBeNull()
    expect(overlay.write('POST', '/v1/stock/purchase-orders', JSON.stringify({ vendor_id: contact, lines: [{ ...line, unit_cost_minor: 100 }] }))).toBeNull()
    expect(overlay.write('POST', '/v1/stock/moves', JSON.stringify({ kind: 'adjustment', ref: 'R1', lines: [line] }))).toBeNull()
    expect(overlay.write('POST', '/v1/books/bank-statements', JSON.stringify({ account_code: '1010', name: 'Dec', lines: [{ date: '2026-12-01', amount_minor: 100 }] }))).toBeNull()
    expect(overlay.write('POST', '/v1/shield/blacklist', JSON.stringify({ contact_id: contact, reason_code: 'refused_delivery', note: 'x' }))).toBeNull()
    expect(overlay.write('POST', '/v1/pulse/ad-accounts', JSON.stringify({ provider: 'meta', external_id: 'act_1', access_token: 'EAAB-secret' }))).toBeNull()
    expect(overlay.changed).toBe(false)
  })

  it('makes a contact with no activity, and a campaign whose stats are its own', () => {
    const { overlay, get } = make()
    const made = overlay.write('POST', '/v1/crm/contacts', JSON.stringify({ name: 'Rahim Uddin', phone: '+8801000000777' }))
    expect(made?.status).toBe(201)
    const rec = made?.body as { id: string; name: string; stats: Record<string, unknown> }
    expect(rec.name).toBe('Rahim Uddin')
    expect(numbers(rec.stats).every((n) => n === 0)).toBe(true)
    expect((get('/v1/crm/contacts', '?limit=50')?.body as { data: { id: string }[] }).data[0]?.id).toBe(rec.id)

    const campaign = overlay.write('POST', '/v1/play/campaigns', JSON.stringify({ kind: 'spin_wheel', name: 'Eid spin' }))?.body as { id: string; status: string; budget_minor: number }
    expect(campaign.budget_minor).toBe(0)
    const stats = get(`/v1/play/campaigns/${campaign.id}/stats`)?.body as Record<string, unknown> | undefined
    expect(stats).toBeTruthy()
    expect(numbers(stats).every((n) => n === 0)).toBe(true)
    if (stats && 'status' in stats) expect(stats.status).toBe(campaign.status)
  })

  it('makes a product with sizes that point at it and carry its price', () => {
    const { overlay, get } = make()
    const body = { sku: 'DT-TNT-009', name: 'Tangail Tant Saree', list_price_minor: 450000, variants: [{ attributes: { size: 'M' } }, { attributes: { size: 'L' } }] }
    const made = overlay.write('POST', '/v1/stock/products', JSON.stringify(body))
    expect(made?.status).toBe(201)
    const rec = made?.body as { id: string; variant_count: number; variants: Record<string, unknown>[] }
    expect(rec.variant_count).toBe(2)
    expect(rec.variants.map((v) => [v.parent_id, v.list_price_minor, v.sku, v.attributes])).toEqual(body.variants.map((v) => [rec.id, 450000, '', v.attributes]))
    expect(get(`/v1/stock/products/${rec.id}`)?.body).toEqual(rec)
    // its price now is its own list price, never a recorded product's
    const quote = get('/v1/stock/quote', `?product_id=${rec.id}`)?.body as { product_id: string; price: { minor: number } } | undefined
    expect(quote && [quote.product_id, quote.price.minor]).toEqual([rec.id, 450000])
  })

  it('archives a product, keeps its page, and restores it', () => {
    const { overlay, get } = make()
    const ids = () => (get('/v1/stock/products', '?limit=50')?.body as { data: { id: string }[] }).data.map((p) => p.id)
    // a listed product whose own page was recorded
    const id = ids().find((p) => fixture.responses[`GET /v1/stock/products/${p}`])!
    expect(id).toBeTruthy()
    expect(overlay.write('DELETE', `/v1/stock/products/${id}`, '')?.status).toBe(200)
    expect(ids()).not.toContain(id)
    expect(get(`/v1/stock/products/${id}`)).toMatchObject({ status: 200, body: { id, archived_at: NOW } })
    expect(overlay.write('POST', `/v1/stock/products/${id}/restore`, '')?.body).toMatchObject({ id, archived_at: null })
    expect(ids()).toContain(id)
  })
})
