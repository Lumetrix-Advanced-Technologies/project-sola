import { describe, expect, it } from 'vitest'
import type { Link } from '@owletly/sdk/modules/connect'
import type { ListingDraft, ListingLimits } from '@owletly/sdk/modules/developer'
import { conn } from '../../connect/test/fixtures'
import { approvedDrafts, attrRows, attrsFromRows, checkAttrs, checkDraft, currentDrafts, draftDiff, draftSummary, draftsByProduct, fallbackText, linksOf, providerLabel, publishBlock, renderedDescription, stockLine, warningText, writable } from './channels'

const SHOPIFY: ListingLimits = { title: 255, bullets: 5, bullet: 200, description: 5000, html: true, source: 'Shopify' }
const DARAZ: ListingLimits = { title: 150, bullets: 6, bullet: 150, description: 3000, html: true, source: 'Daraz' }
const AMAZON: ListingLimits = { title: 200, bullets: 5, bullet: 200, description: 2000, html: false, source: 'Amazon' }

const draft = (over: Partial<ListingDraft> = {}): ListingDraft => ({
  id: 'd1',
  connection_id: 'c1',
  platform: 'shopify',
  product_id: 'p1',
  language: 'en',
  status: 'draft',
  title: 'Lawn Three-Piece',
  bullets: ['Available colors: Mint, Navy'],
  description: 'Unstitched printed lawn.',
  category_hint: 'Three-Piece',
  attributes: {},
  warnings: [],
  provider: 'template',
  edited: false,
  stale: false,
  limits: SHOPIFY,
  created_by: 'user:u1',
  created_at: '2026-12-04T10:00:00Z',
  updated_at: '2026-12-04T10:00:00Z',
  version: 1,
  ...over,
})

describe('channel listing rules', () => {
  it('says why a product cannot be published to a connection', () => {
    expect(publishBlock(conn())).toBeNull()
    expect(publishBlock(conn({ status: 'paused' }))).toMatch(/paused/)
    expect(publishBlock(conn({ settings: { ...conn().settings, catalog_source: 'channel' } }))).toMatch(/leads its own catalog/)
    expect(publishBlock(conn({ settings: { ...conn().settings, sync: { ...conn().settings.sync, catalog: false } } }))).toMatch(/Catalog sync is off/)
    expect(publishBlock(conn({ capabilities: ['sourcing'] }))).toMatch(/cannot take products/)
    expect(publishBlock(conn({ ops_killed: true }))).toMatch(/Owletly team/)
  })

  it('writes listings only for catalog channels (never AliExpress sourcing)', () => {
    expect(writable(conn())).toBe(true)
    expect(writable(conn({ platform: 'aliexpress', capabilities: ['sourcing'] }))).toBe(false)
    expect(writable(conn({ status: 'disconnected' }))).toBe(false)
  })

  it('keeps the listings of the product and its variants', () => {
    const l = (id: string, product_id?: string, status: Link['status'] = 'linked') => ({ id, product_id, status }) as Link
    expect(linksOf([l('a', 'v1'), l('b', 'v9'), l('c'), l('d', 'v2', 'ignored')], new Set(['p1', 'v1', 'v2'])).map((x) => x.id)).toEqual(['a'])
  })

  it('says what stock a listing shows', () => {
    const l = { paused: false, channel_held: false } as Link
    expect(stockLine({ ...l, last_pushed_qty: '18' }, 0)).toBe('Available stock · now showing 18')
    expect(stockLine({ ...l, buffer_qty: '2', max_qty: '10' }, 0)).toBe('Available − 2, at most 10')
    expect(stockLine(l, 3)).toBe('Available − 3')
    expect(stockLine({ ...l, paused: true }, 0)).toMatch(/shows 0/)
    expect(stockLine({ ...l, channel_held: true }, 0)).toMatch(/never pushes/)
  })
})

describe('listing drafts', () => {
  it('renders the description the way the channel receives it', () => {
    expect(renderedDescription('shopify', true, 'Line one\n\nLine <two>', ['A & B'])).toBe('<p>Line one</p><p>Line &lt;two&gt;</p><ul><li>A &amp; B</li></ul>')
    // Daraz puts bullets in its short description instead
    expect(renderedDescription('daraz', true, 'Text', ['Bullet'])).toBe('<p>Text</p>')
    expect(renderedDescription('amazon', false, 'Text', ['One', 'Two'])).toBe('Text\n\n• One\n• Two')
    expect(renderedDescription('amazon', false, '', ['One'])).toBe('• One')
  })

  it('checks the channel limits live, counting Bangla and emoji as one character each', () => {
    expect(checkDraft('shopify', SHOPIFY, { title: 'লন থ্রি-পিস', bullets: ['a'], description: 'd' }).ok).toBe(true)
    const long = checkDraft('daraz', DARAZ, { title: 'x'.repeat(152), bullets: ['ok', '', 'y'.repeat(151)], description: '' })
    expect(long.titleError).toBe('2 characters too long.')
    expect(long.bulletErrors).toEqual([undefined, 'Empty: write something or remove it.', '1 character too long.'])
    expect(long.ok).toBe(false)
    expect(checkDraft('amazon', AMAZON, { title: 'T', bullets: ['a', 'b', 'c', 'd', 'e', 'f'], description: '' }).bulletsError).toBe('At most 5 bullet points here.')
    const desc = checkDraft('amazon', AMAZON, { title: 'T', bullets: ['b'.repeat(100)], description: 'd'.repeat(1950) })
    expect(desc.description).toBe(1950 + 2 + 2 + 100)
    expect(desc.descriptionError).toMatch(/takes 2000/)
    expect(checkDraft('shopify', SHOPIFY, { title: '  ', bullets: [], description: '' }).titleError).toBe('A title is needed.')
  })

  it('patches only what changed', () => {
    const d = draft()
    expect(draftDiff(d, { title: ' Lawn Three-Piece ', bullets: ['Available colors: Mint, Navy'], description: 'Unstitched printed lawn.', category_hint: 'Three-Piece' })).toEqual({})
    expect(draftDiff(d, { title: 'New', bullets: ['Available colors: Mint, Navy', 'Two'], description: 'Unstitched printed lawn.', category_hint: 'Lawn' })).toEqual({
      title: 'New',
      bullets: ['Available colors: Mint, Navy', 'Two'],
      category_hint: 'Lawn',
    })
  })

  it('patches the attributes whole, and only when they changed', () => {
    const d = draft({ attributes: { material: 'Lawn', color_family: 'Green' } })
    const base = { title: d.title, bullets: d.bullets, description: d.description, category_hint: d.category_hint }
    // same attributes in another order, padded: no change; not edited at all: no change
    expect(draftDiff(d, { ...base, attributes: [{ key: ' color_family ', value: 'Green ' }, { key: 'material', value: 'Lawn' }] })).toEqual({})
    expect(draftDiff(d, base)).toEqual({})
    // a cleared value drops that attribute (the API replaces the map), a new row adds one
    expect(draftDiff(d, { ...base, attributes: [{ key: 'material', value: '' }, { key: 'color_family', value: 'Green' }, { key: 'fabric_weight', value: '120 GSM' }] })).toEqual({
      attributes: { color_family: 'Green', fabric_weight: '120 GSM' },
    })
    expect(draftDiff(d, { ...base, attributes: [] })).toEqual({ attributes: {} })
    expect(attrRows({ a: '1' })).toEqual([{ key: 'a', value: '1' }])
    expect(attrsFromRows([{ key: '', value: 'orphan' }, { key: 'x', value: ' ' }])).toEqual({})
  })

  it('checks attributes like the API: names, duplicates, 500 characters, 30 at most', () => {
    expect(checkAttrs([{ key: 'material', value: 'Lawn' }]).ok).toBe(true)
    expect(checkAttrs([{ key: '', value: 'x' }]).rows[0]).toBe('Give it a name.')
    expect(checkAttrs([{ key: '9lives', value: 'x' }]).rows[0]).toMatch(/start with a letter/)
    expect(checkAttrs([{ key: 'a/b', value: 'x' }]).rows[0]).toMatch(/start with a letter/)
    expect(checkAttrs([{ key: 'Color', value: 'x' }, { key: 'color', value: 'y' }]).rows).toEqual([undefined, 'This name is already used above.'])
    expect(checkAttrs([{ key: 'note', value: 'ব'.repeat(501) }]).rows[0]).toMatch(/At most 500 characters \(this is 501\)/)
    expect(checkAttrs([{ key: 'note', value: 'ব'.repeat(500) }]).ok).toBe(true)
    // an empty row is fine (it is simply not sent)
    expect(checkAttrs([{ key: '', value: '' }]).ok).toBe(true)
    const many = Array.from({ length: 31 }, (_, i) => ({ key: `k${i}`, value: 'v' }))
    expect(checkAttrs(many)).toMatchObject({ ok: false, list: 'At most 30 attributes (31 now).' })
  })

  it('shows the newest draft per channel and language, hiding rejected and replaced ones', () => {
    const list = [
      draft({ id: 'old', created_at: '2026-12-04T09:00:00Z', status: 'superseded' }),
      draft({ id: 'new', created_at: '2026-12-04T11:00:00Z' }),
      draft({ id: 'bn', language: 'bn', created_at: '2026-12-04T10:00:00Z', status: 'rejected' }),
      draft({ id: 'daraz', connection_id: 'c2', platform: 'daraz', created_at: '2026-12-04T10:30:00Z', status: 'published' }),
    ]
    expect(currentDrafts(list).map((d) => d.id)).toEqual(['new', 'daraz'])
    expect(currentDrafts(list, true).map((d) => d.id)).toEqual(['new', 'daraz', 'bn', 'old'])
  })

  it('keeps one current draft per product, channel and language (several products at once)', () => {
    const list = [
      draft({ id: 'p1-en', created_at: '2026-12-04T11:00:00Z' }),
      draft({ id: 'p2-en', product_id: 'p2', created_at: '2026-12-04T10:00:00Z' }),
      draft({ id: 'p2-old', product_id: 'p2', created_at: '2026-12-04T09:00:00Z' }),
    ]
    expect(currentDrafts(list).map((d) => d.id)).toEqual(['p1-en', 'p2-en'])
    expect([...draftsByProduct(list).entries()].map(([p, ds]) => [p, ds.map((d) => d.id)])).toEqual([
      ['p1', ['p1-en']],
      ['p2', ['p2-en']],
    ])
  })

  it('sums a product’s drafts on a channel up by the next step', () => {
    expect(draftSummary([])).toBeNull()
    expect(draftSummary([draft({ status: 'rejected' })])).toBeNull()
    expect(draftSummary([draft()])).toEqual({ label: 'AI draft to review', tone: 'degraded' })
    expect(draftSummary([draft({ status: 'published' })])?.label).toBe('AI copy live')
    expect(draftSummary([draft({ status: 'published' }), draft({ id: 'bn', language: 'bn', status: 'approved' })])).toEqual({ label: 'AI copy approved', tone: 'info', approvedId: 'bn' })
  })

  it('finds the approved draft to publish per product on one connection', () => {
    const list = [
      draft({ id: 'a1', status: 'approved', approved_at: '2026-12-04T10:00:00Z' }),
      draft({ id: 'a2', status: 'approved', language: 'bn', approved_at: '2026-12-04T11:00:00Z' }),
      draft({ id: 'other-conn', connection_id: 'c9', product_id: 'p2', status: 'approved' }),
      draft({ id: 'review', product_id: 'p3' }),
      draft({ id: 'live', product_id: 'p4', status: 'published' }),
    ]
    const m = approvedDrafts(list, 'c1', ['p1', 'p2', 'p3', 'p4'])
    expect([...m.entries()].map(([p, d]) => [p, d.id])).toEqual([['p1', 'a2']])
    expect(approvedDrafts(list, 'c1', ['p2']).size).toBe(0)
  })

  it('names the writer honestly and explains its notes', () => {
    expect(providerLabel('template')).toMatch(/no AI/)
    expect(providerLabel('anthropic', 'claude-x')).toBe('AI model (claude-x)')
    expect(fallbackText('guardrail')).toMatch(/not in your product’s facts/)
    expect(fallbackText('llm_timeout')).toMatch(/did not answer/)
    expect(fallbackText(undefined)).toBeNull()
    expect(warningText('bn_translation_unavailable: facts are kept in their original language')).toMatch(/Bangla/)
    expect(warningText('something_new: a new note')).toBe('a new note')
  })
})
