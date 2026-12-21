import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Link } from '@owletly/sdk/modules/connect'
import type { ListingDraft, ListingJob } from '@owletly/sdk/modules/developer'
import type { ProductDetail } from '@owletly/sdk/modules/stock'
import { fakeApi, me, renderAt, type Handler } from '../../../connect/test/harness'
import { conn } from '../../../connect/test/fixtures'
import { ProductChannels } from './ProductChannels'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const VIEWER = { roles: ['viewer'], permissions: ['*.read'] }

const product = {
  id: 'p1',
  sku: 'DT-3PC-001',
  name: 'Lawn Three-Piece',
  parent_id: null,
  attributes: {},
  variants: [
    { id: 'v1', sku: 'DT-3PC-001-MINT', name: 'Lawn Three-Piece (Mint)', parent_id: 'p1', attributes: { color: 'Mint' } },
    { id: 'v2', sku: 'DT-3PC-001-NAVY', name: 'Lawn Three-Piece (Navy)', parent_id: 'p1', attributes: { color: 'Navy' } },
  ],
} as unknown as ProductDetail

const shopify = conn()
const daraz = conn({ id: 'c2', platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' })
const ali = conn({ id: 'c3', platform: 'aliexpress', platform_name: 'AliExpress', display_name: 'AliExpress sourcing', capabilities: ['sourcing'] })

const link = (over: Partial<Link> = {}): Link =>
  ({
    id: 'l1',
    connection_id: 'c1',
    external_listing_id: 'L-1',
    external_variant_id: 'V-mint',
    external_title: 'Lawn Three-Piece (Mint)',
    product_id: 'v1',
    status: 'linked',
    paused: false,
    push_dirty: false,
    last_pushed_qty: '18',
    push_failures: 0,
    channel_held: false,
    issues: [],
    created_at: '',
    updated_at: '',
    ...over,
  }) as Link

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
  attributes: { color: 'Mint, Navy' },
  warnings: [],
  provider: 'template',
  edited: false,
  stale: false,
  limits: { title: 40, bullets: 5, bullet: 200, description: 5000, html: true, source: 'Shopify product title limit' },
  created_by: 'user:u1',
  created_at: '2026-12-04T10:00:00Z',
  updated_at: '2026-12-04T10:00:00Z',
  version: 1,
  ...over,
})

function api(who: { roles: string[]; permissions: string[] }, extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/connect/connections' ? { body: { data: [shopify, daraz, ali] } } : undefined),
    ({ path }) =>
      path === '/v1/connect/connections/c1/links'
        ? { body: { data: [link(), link({ id: 'l2', product_id: 'v2', external_variant_id: 'V-navy', paused: true, paused_reason: 'oversell', issues: [{ code: 'x', severity: 'disapproved', message: 'Image too small.' }] }), link({ id: 'l9', product_id: 'other' })] } }
        : undefined,
    ({ path }) => (path === '/v1/connect/connections/c2/links' ? { body: { data: [] } } : undefined),
    ...extra,
  ])
}

const job = (over: Partial<ListingJob> = {}): ListingJob => ({
  id: 'j1',
  status: 'running',
  product_ids: ['p1'],
  connection_ids: ['c1'],
  languages: ['en'],
  total: 1,
  done: 0,
  failed: 0,
  drafts: 0,
  progress: 0,
  errors: [],
  created_by: 'user:u1',
  created_at: '2026-12-04T10:00:00Z',
  ...over,
})

describe('Product → Channels', () => {
  it('shows where the product is listed, per connection, and publishes it to a channel it is not on', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/listing-drafts' ? { body: { data: [], enabled: true } } : undefined),
      ({ path, method }) => (path === '/v1/connect/connections/c2/publish' && method === 'POST' ? { body: { published: 1, links: [] } } : undefined),
    ])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1?tab=channels', client, roles: OWNER.roles })

    expect(await screen.findByText('2 listings of this product')).toBeInTheDocument()
    expect(screen.getByText('Available stock · now showing 18')).toBeInTheDocument()
    expect(screen.getByText('Paused: oversold')).toBeInTheDocument()
    expect(screen.getByText(/Image too small/)).toBeInTheDocument()
    // AliExpress is sourcing only: not a listing channel
    expect(screen.queryByText('AliExpress sourcing')).toBeNull()
    expect(screen.getByText('Not listed here')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Publish to Daraz' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/connections/c2/publish')?.body).toEqual({ product_ids: ['p1'] }))
  })

  it('pauses one listing on its channel', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/listing-drafts' ? { body: { data: [], enabled: true } } : undefined),
      ({ path, method }) => (path === '/v1/connect/links/l1' && method === 'PATCH' ? { body: link({ paused: true }) } : undefined),
    ])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Pause Mint on Shopify' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ paused: true }))
  })

  it('writes drafts as a listing job with progress, then lists them for review', async () => {
    const user = userEvent.setup()
    let finished = false
    let polls = 0
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/listing-drafts' && method === 'GET' ? { body: { data: finished ? [draft(), draft({ id: 'd2', language: 'bn', title: 'লন থ্রি-পিস' })] : [], enabled: true } } : undefined),
      ({ path, method }) => (path === '/v1/connect/listing-drafts/generate' && method === 'POST' ? { status: 202, body: { data: [], job: job() } } : undefined),
      ({ path }) => {
        if (path !== '/v1/connect/listing-jobs/j1') return undefined
        polls++
        if (polls === 1) return { body: job({ drafts: 1, progress: 0.5 }) }
        finished = true
        return { body: job({ status: 'succeeded', done: 1, drafts: 2, progress: 1, finished_at: '2026-12-04T10:00:05Z' }) }
      },
    ])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    expect(await screen.findByText(/Facts only\./)).toBeInTheDocument()
    expect(await screen.findByText('No drafts yet')).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: 'Bangla' }))
    await user.click(screen.getByRole('button', { name: 'Write drafts' }))

    await waitFor(() =>
      expect(calls.find((c) => c.path === '/v1/connect/listing-drafts/generate')?.body).toEqual({ product_ids: ['p1'], connection_ids: ['c1', 'c2'], languages: ['en', 'bn'], tone: 'neutral' }),
    )
    expect(await screen.findByText('Writing drafts…')).toBeInTheDocument()
    expect(screen.getByText('1 draft so far.')).toBeInTheDocument()
    expect(await screen.findByText('Done: 2 drafts to review below.', undefined, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Listing drafts written' })).toHaveAttribute('aria-valuenow', '100')
    expect(await screen.findByRole('heading', { name: 'Dhaka Threads on Shopify · Bangla' })).toBeInTheDocument()
  })

  it('edits a draft within the channel’s limits, approves it and publishes it', async () => {
    const user = userEvent.setup()
    let current = draft()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/listing-drafts' && method === 'GET' ? { body: { data: [current], enabled: true } } : undefined),
      ({ path, method, body }) => {
        if (path !== '/v1/connect/listing-drafts/d1' || method !== 'PATCH') return undefined
        current = { ...current, ...(body as object), edited: true, version: 2 }
        return { body: current }
      },
      ({ path }) => {
        if (path !== '/v1/connect/listing-drafts/d1/approve') return undefined
        current = { ...current, status: 'approved', version: 3 }
        return { body: current }
      },
      ({ path }) => {
        if (path !== '/v1/connect/listing-drafts/d1/publish') return undefined
        current = { ...current, status: 'published', published_at: '2026-12-04T10:05:00Z', version: 4 }
        return { body: current }
      },
    ])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    // the card remounts when the draft's version changes: look it up again after each step
    const card = async () => (await screen.findByRole('heading', { name: 'Dhaka Threads on Shopify · English' })).closest('article') as HTMLElement
    await user.click(within(await card()).getByRole('button', { name: 'Edit' }))
    const title = within(await card()).getByRole('textbox', { name: 'Title' })
    await user.clear(title)
    await user.type(title, 'A title that is far too long for this test channel')
    expect(within(await card()).getByText(/characters too long/)).toBeInTheDocument()
    expect(within(await card()).getByRole('button', { name: 'Save changes' })).toBeDisabled()
    await user.clear(title)
    await user.type(title, 'Lawn Three-Piece, unstitched')
    await user.click(within(await card()).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ title: 'Lawn Three-Piece, unstitched', version: 1 }))

    await waitFor(async () => within(await card()).getByRole('button', { name: 'Approve' }))
    await user.click(within(await card()).getByRole('button', { name: 'Approve' }))
    await waitFor(async () => within(await card()).getByRole('button', { name: 'Publish to Shopify' }))
    await user.click(within(await card()).getByRole('button', { name: 'Publish to Shopify' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/listing-drafts/d1/publish')).toBe(true))
    await waitFor(async () => expect(within(await card()).getByText(/Live on Dhaka Threads on Shopify/)).toBeInTheDocument())
  })

  it('edits a draft’s channel attributes and sends them whole', async () => {
    const user = userEvent.setup()
    let current = draft({ attributes: { material: 'Lawn' } })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/listing-drafts' && method === 'GET' ? { body: { data: [current], enabled: true } } : undefined),
      ({ path, method, body }) => {
        if (path !== '/v1/connect/listing-drafts/d1' || method !== 'PATCH') return undefined
        current = { ...current, ...(body as object), edited: true, version: 2 }
        return { body: current }
      },
    ])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    const card = async () => (await screen.findByRole('heading', { name: 'Dhaka Threads on Shopify · English' })).closest('article') as HTMLElement
    expect(within(await card()).getByText(/fill only what Channel details leave empty/)).toBeInTheDocument()
    await user.click(within(await card()).getByRole('button', { name: 'Edit' }))
    const c = await card()
    expect(within(c).getByRole('textbox', { name: 'Value of material' })).toHaveValue('Lawn')
    await user.click(within(c).getByRole('button', { name: 'Add an attribute' }))
    await user.type(within(c).getByRole('textbox', { name: 'Attribute 2 name' }), 'material')
    expect(within(c).getByText('This name is already used above.')).toBeInTheDocument()
    expect(within(c).getByRole('button', { name: 'Save changes' })).toBeDisabled()
    const name2 = within(c).getByRole('textbox', { name: 'Attribute 2 name' })
    await user.clear(name2)
    await user.type(name2, 'color_family')
    await user.type(within(c).getByRole('textbox', { name: 'Value of color_family' }), 'Green')
    await user.clear(within(c).getByRole('textbox', { name: 'Value of material' }))
    await user.click(within(c).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((x) => x.method === 'PATCH')?.body).toEqual({ attributes: { color_family: 'Green' }, version: 1 }))
    await waitFor(async () => expect(within(await card()).getByText('color_family:')).toBeInTheDocument())
  })

  it('a role that may only look reads drafts but cannot write or publish them', async () => {
    const { client } = api(VIEWER, [({ path }) => (path === '/v1/connect/listing-drafts' ? { body: { data: [draft({ status: 'approved' })], enabled: true } } : undefined)])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: VIEWER.roles })
    expect(await screen.findByText(/Only the owner or an admin can write new drafts/)).toBeInTheDocument()
    expect(await screen.findByText('Only the owner or an admin can change drafts.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Publish to Shopify' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Publish to Daraz' })).toBeDisabled()
  })

  it('says when the writer is switched off', async () => {
    const { client } = api(OWNER, [({ path }) => (path === '/v1/connect/listing-drafts' ? { body: { data: [], enabled: false } } : undefined)])
    renderAt(<ProductChannels product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    expect(await screen.findByText(/switched off for this workspace by the Owletly team/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Write drafts' })).toBeNull()
  })
})
