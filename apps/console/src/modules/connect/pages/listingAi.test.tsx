import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Link } from '@owletly/sdk/modules/connect'
import type { ListingDraft } from '@owletly/sdk/modules/developer'
import { fakeApi, me, renderAt, type Handler } from '../test/harness'
import { conn } from '../test/fixtures'
import { Component as Detail } from './ConnectionDetail'

/** Apps & channels → a connection → Listings: the AI listing writer per product and in the publish dialog. */

const OWNER = { roles: ['owner'], permissions: ['*'] }
const VIEWER = { roles: ['sales'], permissions: ['connect.read', 'sales.read'] }

const LINK: Link = {
  id: 'l1',
  connection_id: 'c1',
  external_listing_id: 'x1',
  external_variant_id: 'v1',
  external_title: 'Lawn Three-Piece (Mint)',
  external_sku: 'DT-1',
  status: 'linked',
  match_method: 'sku',
  product_id: 'p1',
  paused: false,
  push_dirty: false,
  last_pushed_qty: '18',
  push_failures: 0,
  channel_held: false,
  issues: [],
  created_at: '',
  updated_at: '',
}

const draft = (over: Partial<ListingDraft> = {}): ListingDraft => ({
  id: 'd1',
  connection_id: 'c1',
  platform: 'shopify',
  product_id: 't1',
  language: 'en',
  status: 'draft',
  title: 'Lawn Three-Piece, Printed Unstitched',
  bullets: ['Colour: Mint'],
  description: 'Unstitched printed lawn.',
  category_hint: 'Three-Piece',
  attributes: {},
  warnings: [],
  provider: 'template',
  edited: false,
  stale: false,
  limits: { title: 255, bullets: 5, bullet: 200, description: 5000, html: true, source: 'Shopify product title limit' },
  created_by: 'user:u1',
  created_at: '2026-12-04T10:00:00Z',
  updated_at: '2026-12-04T10:00:00Z',
  version: 1,
  ...over,
})

const variant = { id: 'p1', sku: 'DT-1', name: 'Lawn Three-Piece (Mint)', parent_id: 't1', variant_count: 0, archived_at: null, type: 'stockable', attributes: { color: 'Mint' }, variants: [] }
const template = (id: string, name: string) => ({ id, sku: id.toUpperCase(), name, parent_id: null, variant_count: 2, archived_at: null, type: 'stockable', attributes: {}, variants: [] })

function api(who: { roles: string[]; permissions: string[] }, drafts: () => ListingDraft[], extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/connect/platforms' ? { body: { data: [], mode: 'simulator' } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections' && method === 'GET' ? { body: { data: [conn()] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn() } : undefined),
    ({ path }) => (path === '/v1/connect/connections/c1/links' ? { body: { data: [LINK] } } : undefined),
    ({ path }) => (path === '/v1/connect/alerts' ? { body: { data: [] } } : undefined),
    ({ path }) => (path.endsWith('/runs') ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path, url }) => (path === '/v1/connect/listing-drafts' && url.searchParams.get('connection_id') === 'c1' ? { body: { data: drafts(), enabled: true } } : undefined),
    ({ path, url }) =>
      path === '/v1/stock/products'
        ? { body: { data: url.searchParams.get('include_variants') === 'true' ? [variant] : [template('t1', 'Lawn Three-Piece'), template('t2', 'Eid Cotton Panjabi')], next_cursor: null } }
        : undefined,
    ({ path }) => (path === '/v1/stock/products/p1' ? { body: variant } : undefined),
    ({ path }) => (path === '/v1/stock/products/t1' ? { body: template('t1', 'Lawn Three-Piece') } : undefined),
  ])
}

describe('Apps & channels: AI listing copy', () => {
  it('writes drafts for a listing’s product on this channel only, from the Listings tab', async () => {
    const user = userEvent.setup()
    let list: ListingDraft[] = []
    const { client, calls } = api(OWNER, () => list, [
      ({ path, method }) => {
        if (path !== '/v1/connect/listing-drafts/generate' || method !== 'POST') return undefined
        list = [draft()]
        return { status: 201, body: { data: list } }
      },
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Write listing copy with AI for Lawn Three-Piece (Mint)' }))
    // the variant's template is what drafts are written for
    const drawer = await screen.findByRole('dialog', { name: 'Listing copy: Lawn Three-Piece' })
    expect(within(drawer).getByText(/For Dhaka Threads on Shopify/)).toBeInTheDocument()
    expect(within(drawer).queryByRole('group', { name: 'Channels' })).toBeNull()
    expect(within(drawer).getByText(/Facts only/)).toBeInTheDocument()
    await user.click(within(drawer).getByRole('button', { name: 'Write drafts' }))
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/connect/listing-drafts/generate')?.body).toEqual({
        product_ids: ['t1'],
        connection_ids: ['c1'],
        languages: ['en'],
        tone: 'neutral',
      }),
    )
    expect(await within(drawer).findByText('Lawn Three-Piece, Printed Unstitched')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Approve' })).toBeInTheDocument()
    // the listing row now says a draft waits for review
    await user.click(within(drawer).getByRole('button', { name: 'Close' }))
    expect(await screen.findByText('AI draft to review')).toBeInTheDocument()
  })

  it('a role that cannot write sees AI copy only where drafts exist, read-only', async () => {
    const user = userEvent.setup()
    const { client } = api(VIEWER, () => [draft({ status: 'published', published_at: '2026-12-04T11:00:00Z' })])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: VIEWER.roles })
    expect(await screen.findByText('AI copy live')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Write listing copy with AI/ })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'See the AI listing copy for Lawn Three-Piece (Mint)' }))
    const drawer = await screen.findByRole('dialog', { name: 'Listing copy: Lawn Three-Piece' })
    expect(await within(drawer).findByText(/Only the owner or an admin can write new drafts/)).toBeInTheDocument()
    expect(within(drawer).queryByRole('button', { name: /Publish/ })).toBeNull()
  })

  it('publish dialog: writes copy for the picked products, then publishes approved drafts with their copy', async () => {
    const user = userEvent.setup()
    let list: ListingDraft[] = [draft({ status: 'approved', approved_at: '2026-12-04T10:05:00Z' })]
    const { client, calls } = api(OWNER, () => list, [
      ({ path, method }) => {
        if (path !== '/v1/connect/listing-drafts/generate' || method !== 'POST') return undefined
        list = [...list, draft({ id: 'd2', product_id: 't2', title: 'Eid Cotton Panjabi, Off-White' })]
        return { status: 202, body: { data: [], job: { id: 'j1', status: 'queued', product_ids: ['t1', 't2'], connection_ids: ['c1'], languages: ['en'], total: 2, done: 0, failed: 0, drafts: 0, progress: 0, errors: [], created_by: 'u1', created_at: '' } } }
      },
      ({ path }) =>
        path === '/v1/connect/listing-jobs/j1'
          ? { body: { id: 'j1', status: 'succeeded', product_ids: ['t1', 't2'], connection_ids: ['c1'], languages: ['en'], total: 2, done: 2, failed: 0, drafts: 2, progress: 1, errors: [], created_by: 'u1', created_at: '' } }
          : undefined,
      ({ path, method }) => (path === '/v1/connect/connections/c1/publish' && method === 'POST' ? { body: { published: 1, links: [] } } : undefined),
      ({ path, method }) => (path === '/v1/connect/listing-drafts/d1/publish' && method === 'POST' ? { body: draft({ status: 'published' }) } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Publish products' }))
    const dialog = await screen.findByRole('dialog', { name: 'Publish products to Shopify' })
    await user.click(await within(dialog).findByRole('checkbox', { name: /Lawn Three-Piece/ }))
    await user.click(within(dialog).getByRole('checkbox', { name: /Eid Cotton Panjabi/ }))
    await user.click(within(dialog).getByRole('button', { name: 'Write with AI' }))

    expect(await within(dialog).findByText(/Approved so far: 1 of 2/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Write drafts for 2 products' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/listing-drafts/generate')?.body).toMatchObject({ product_ids: ['t1', 't2'], connection_ids: ['c1'] }))
    // the job finishes, the drafts are re-read and shown under each product
    expect(await within(dialog).findByText('Eid Cotton Panjabi, Off-White')).toBeInTheDocument()
    expect(within(dialog).getByRole('heading', { name: 'Eid Cotton Panjabi' })).toBeInTheDocument()
    // the dialog publishes; the drafts inside it do not
    expect(within(dialog).queryByRole('button', { name: /Publish to Shopify/ })).toBeNull()

    await user.click(within(dialog).getByRole('button', { name: 'Publish 2 products' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/listing-drafts/d1/publish')).toBe(true))
    // the product with an approved draft goes through it; the other through a plain publish
    expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/connect/connections/c1/publish')?.body).toEqual({ product_ids: ['t2'] })
    const done = await screen.findByRole('dialog', { name: 'Published' })
    expect(within(done).getByText('2 of 2 products published to Shopify.')).toBeInTheDocument()
    expect(within(done).getByText('1 went out with the AI listing copy you approved.')).toBeInTheDocument()
  })

  it('publish dialog: a channel that refuses the approved copy keeps the dialog open with its reason', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, () => [draft({ status: 'approved' })], [
      ({ path, method }) =>
        path === '/v1/connect/listing-drafts/d1/publish' && method === 'POST'
          ? { status: 409, body: { type: 'about:blank', title: 'Conflict', status: 409, code: 'draft_not_approved', detail: 'approve the draft first' } }
          : undefined,
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Publish products' }))
    const dialog = await screen.findByRole('dialog', { name: 'Publish products to Shopify' })
    await user.click(await within(dialog).findByRole('checkbox', { name: /Lawn Three-Piece/ }))
    await user.click(within(dialog).getByRole('button', { name: 'Publish 1' }))
    expect(await within(dialog).findByText('Nothing was published')).toBeInTheDocument()
  })
})
