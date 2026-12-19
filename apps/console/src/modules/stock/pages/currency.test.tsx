import { describe, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryRouter } from 'react-router'
import type { PriceEvent, Product, PurchaseOrder } from '@owletly/sdk/modules/stock'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, me, renderAt, type Handler } from '../../connect/test/harness'
import { eventDiscount } from '../components/PricePreview'
import { OperationDialog } from '../components/OperationDialog'
import { Component as ProductEdit } from './ProductEdit'
import { Component as PriceEvents } from './PriceEvents'
import { Component as PurchaseOrderDetail } from './PurchaseOrderDetail'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const tee: Product = {
  id: 'p1',
  parent_id: null,
  sku: 'HG-TEE',
  name: 'Harbour Tee',
  name_bn: null,
  description: null,
  category_id: null,
  type: 'stockable',
  uom: 'pcs',
  list_price_minor: 4_550,
  cost_minor: 2_000,
  currency: 'AUD',
  tax_rate_bp: 0,
  barcode: null,
  tracking: 'none',
  images: [],
  codes: [],
  is_seasonal: false,
  active_months: [],
  off_season_price_minor: null,
  off_season_behavior: 'off_season_price',
  variant_count: 0,
  version: 2,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  archived_at: null,
} as unknown as Product

/** ProductEdit at `path` (its leave-page guard needs a data router). */
function renderProduct(path: string, pack: 'BD' | 'INTL') {
  const api = fakeApi([
    ({ path: p }) => (p === '/v1/identity/me' ? { body: me({ ...OWNER, pack }) } : undefined),
    ({ path: p }) => (p === '/v1/stock/products/p1' ? { body: { ...tee, variants: [], stock: [], variant_stock: {} } } : undefined),
    ({ path: p }) => (p === '/v1/stock/categories' || p === '/v1/stock/price-events' ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path: p, method }) => (p === '/v1/stock/products' && method === 'POST' ? { status: 201, body: { ...tee, id: 'p2', variants: [], stock: [] } } : undefined),
  ])
  const router = createMemoryRouter(
    [
      { path: '/stock/products/new', element: <ProductEdit /> },
      { path: '/stock/products/:productId', element: <ProductEdit /> },
    ],
    { initialEntries: [path] },
  )
  render(
    <OwletlyProvider client={api.client} auth={fakeAuth(OWNER.roles)} queryClient={createOwletlyQueryClient()}>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </OwletlyProvider>,
  )
  return api
}

const leadingMark = (label: string) => screen.getByLabelText(new RegExp(`^${label}`)).parentElement!.textContent

// BUG-1024: the product editor's money inputs carried a fixed ৳ and parsed every amount as taka
describe('Stock: money in the workspace’s and the product’s currency', () => {
  it('an Australian workspace’s new product is priced in A$, and sent in cents', async () => {
    const user = userEvent.setup()
    const { calls } = renderProduct('/stock/products/new', 'INTL')
    await waitFor(() => expect(leadingMark('List price')).toBe('A$'))
    expect(leadingMark('Opening cost')).toBe('A$')
    expect(document.body.textContent).not.toMatch(/৳/)
    await user.type(screen.getByLabelText(/^Name/), 'Harbour Tee')
    await user.type(screen.getByLabelText(/^SKU/), 'HG-TEE')
    await user.type(screen.getByLabelText(/^List price/), 'abc')
    await user.click(screen.getByRole('button', { name: 'Create product' }))
    expect(await screen.findByText('Enter an amount, like 1450 or 1,450.50.')).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/taka/)
    await user.clear(screen.getByLabelText(/^List price/))
    await user.type(screen.getByLabelText(/^List price/), '45.50')
    await user.click(screen.getByRole('button', { name: 'Create product' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/products')?.body).toMatchObject({ list_price_minor: 4_550 }))
  })

  it('an existing product is edited in its own currency', async () => {
    renderProduct('/stock/products/p1', 'INTL')
    await waitFor(() => expect(screen.getByLabelText(/^List price/)).toHaveValue('45.50'))
    expect(leadingMark('List price')).toBe('A$')
    // the variant dialog prices a size or colour in the product's currency too
    await userEvent.setup().click(screen.getByRole('button', { name: 'Add variant' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a variant' })
    expect(within(dialog).getByLabelText('List price').parentElement!.textContent).toBe('A$')
  })

  // BUG-1024 (review): an unreadable variant price used to be dropped silently, so the variant took the product's price
  it('the variant dialog refuses an unreadable price and sends a readable one in the product’s minor units', async () => {
    const user = userEvent.setup()
    const { calls } = renderProduct('/stock/products/p1', 'INTL')
    await waitFor(() => expect(screen.getByLabelText(/^List price/)).toHaveValue('45.50'))
    await user.click(screen.getByRole('button', { name: 'Add variant' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a variant' })
    await user.type(within(dialog).getByLabelText('Attribute 1 value'), 'L')
    await user.type(within(dialog).getByLabelText('List price'), 'abc')
    expect(within(dialog).getByText('Enter an amount, like 1450 or 1,450.50.')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Add variant' })).toBeDisabled()
    await user.type(within(dialog).getByLabelText('List price'), '{Enter}')
    expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/variants'))).toBe(false)
    await user.clear(within(dialog).getByLabelText('List price'))
    await user.type(within(dialog).getByLabelText('List price'), 'A$39.90')
    expect(within(dialog).queryByText(/Enter an amount/)).toBeNull()
    await user.click(within(dialog).getByRole('button', { name: 'Add variant' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/products/p1/variants')?.body).toMatchObject({ attributes: { size: 'L' }, list_price_minor: 3_990 }))
  })

  it('a Bangladeshi workspace keeps the taka sign', async () => {
    renderProduct('/stock/products/new', 'BD')
    await waitFor(() => expect(leadingMark('List price')).toBe('৳'))
  })
})

// ── The other stock screens the bug named: price events, purchase orders and receipts (BUG-1024 review) ──────────────

const catalog = (...products: Product[]): Handler => ({ path }) => (path === '/v1/stock/products' ? { body: { data: products, next_cursor: null } } : undefined)
const workspace = (pack: 'BD' | 'INTL'): Handler => ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack }) } : undefined)
const empty = (...paths: string[]): Handler => ({ path }) => (paths.includes(path) ? { body: { data: [], next_cursor: null } } : undefined)
const markOf = (input: HTMLElement) => input.parentElement!.textContent

describe('eventDiscount: a fixed event price in the event’s own currency', () => {
  const base = { percent_off_bps: null, price_minor: null } as unknown as PriceEvent
  it('says “fixed A$45” for an AUD event and keeps ৳ for a taka one', () => {
    expect(eventDiscount({ ...base, price_minor: 4_500, currency: 'AUD' })).toBe('fixed A$45')
    expect(eventDiscount({ ...base, price_minor: 3_990, currency: 'AUD' })).toBe('fixed A$39.90')
    expect(eventDiscount({ ...base, price_minor: 129_000, currency: 'BDT' })).toBe('fixed ৳1,290')
    expect(eventDiscount({ ...base, price_minor: 1_450, currency: 'JPY' })).toBe('fixed ¥1,450')
    expect(eventDiscount({ ...base, percent_off_bps: 1_500, currency: 'AUD' })).toBe('15% off')
  })
})

describe('Price events: the fixed price in the event’s currency', () => {
  const soon = (days: number) => new Date(Date.now() + days * 86_400_000).toISOString()
  const sale = {
    id: 'e1',
    code: 'spring_sale',
    name: 'Spring sale',
    name_bn: '',
    kind: 'flash',
    starts_at: soon(1),
    ends_at: soon(8),
    price_minor: 4_500,
    percent_off_bps: null,
    currency: 'AUD',
    scope: 'product',
    product_id: 'p1',
    category_id: null,
    priority: 10,
    version: 3,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    archived_at: null,
  } as PriceEvent

  function renderEvents(pack: 'BD' | 'INTL', events: PriceEvent[]) {
    const api = fakeApi([
      workspace(pack),
      catalog(tee),
      empty('/v1/stock/categories'),
      ({ path, method }) => (path === '/v1/stock/price-events' && method === 'GET' ? { body: { data: events, next_cursor: null } } : undefined),
      ({ path, method, body }) => (path === '/v1/stock/price-events/e1' && method === 'PATCH' ? { body: { ...sale, ...(body as object), version: 4 } } : undefined),
    ])
    renderAt(<PriceEvents />, { path: '/stock/price-events', client: api.client, roles: OWNER.roles })
    return api
  }

  it('an AUD event reads “fixed A$45”, is edited in A$ and saved in cents, even in a taka workspace', async () => {
    const user = userEvent.setup()
    const { calls } = renderEvents('BD', [sale])
    const table = await screen.findByRole('table', { name: 'Price events' })
    expect(await within(table).findByText('fixed A$45')).toBeInTheDocument()
    await user.click(within(table).getByText('Spring sale'))
    const dialog = await screen.findByRole('dialog', { name: 'Edit Spring sale' })
    const price = within(dialog).getByLabelText(/^Event price/)
    expect(price).toHaveValue('45')
    expect(markOf(price)).toBe('A$')
    await user.clear(price)
    await user.type(price, '39.905')
    await user.click(within(dialog).getByRole('button', { name: 'Save event' }))
    expect(await within(dialog).findByText('Enter the event price, like 1450 or 1,450.50.')).toBeInTheDocument()
    await user.clear(price)
    await user.type(price, '39.90')
    await user.click(within(dialog).getByRole('button', { name: 'Save event' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH' && c.path === '/v1/stock/price-events/e1')?.body).toMatchObject({ price_minor: 3_990, version: 3 }))
    expect(document.body.textContent).not.toMatch(/taka/)
  })

  it('a new event in an Australian workspace is priced in A$ and rounds to A$1', async () => {
    const user = userEvent.setup()
    renderEvents('INTL', [])
    await user.click((await screen.findAllByRole('button', { name: 'New price event' }))[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'New price event' })
    await waitFor(() => expect(within(dialog).getByText('Rounded to the nearest A$1 by default (stock setting).')).toBeInTheDocument())
    await user.click(within(dialog).getByRole('button', { name: 'Fixed price' }))
    expect(markOf(within(dialog).getByLabelText(/^Event price/))).toBe('A$')
    expect(dialog.textContent).not.toMatch(/৳|taka/)
  })
})

describe('Purchase orders: costs and totals in the order’s currency', () => {
  const draft = {
    id: 'po1',
    number: 'PO-2026-0007',
    state: 'draft',
    vendor_contact_id: 'c1',
    vendor_name: 'Harbour Supplies',
    warehouse_id: 'w1',
    currency: 'AUD',
    total_minor: 5_000,
    expected_on: null,
    origin: 'manual',
    note: '',
    version: 2,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    sent_at: null,
    received_at: null,
    cancelled_at: null,
    lines: [{ id: 'pl1', line_no: 1, product_id: 'p1', sku: 'HG-TEE', qty: '4', qty_received: '0', unit_cost_minor: 1_250 }],
  } as PurchaseOrder

  it('an AUD order shows A$, is edited in A$ and saves the unit cost in cents, even in a taka workspace', async () => {
    const user = userEvent.setup()
    const api = fakeApi([
      workspace('BD'),
      catalog(tee),
      empty('/v1/stock/warehouses', '/v1/crm/contacts'),
      ({ path, method }) => (path === '/v1/stock/purchase-orders/po1' && method === 'GET' ? { body: draft } : undefined),
      ({ path, method, body }) => (path === '/v1/stock/purchase-orders/po1' && method === 'PATCH' ? { body: { ...draft, ...(body as object), version: 3 } } : undefined),
    ])
    renderAt(<PurchaseOrderDetail />, { path: '/stock/purchase-orders/po1', route: '/stock/purchase-orders/:poId', client: api.client, roles: OWNER.roles })
    expect(await screen.findAllByText('A$50')).not.toHaveLength(0)
    expect(screen.getByText('A$12.50')).toBeInTheDocument()
    // the send confirmation states the total in the order's currency
    await user.click(screen.getByRole('button', { name: 'Send to supplier' }))
    const send = await screen.findByRole('dialog', { name: /Send PO-2026-0007/ })
    expect(within(send).getByText(/Total A\$50\./)).toBeInTheDocument()
    await user.click(within(send).getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const cost = await screen.findByLabelText(/^Unit cost/)
    expect(cost).toHaveValue('12.50')
    expect(markOf(cost)).toBe('A$')
    await user.clear(cost)
    await user.type(cost, 'abc')
    await user.click(screen.getByRole('button', { name: 'Save draft' }))
    expect(await screen.findByText('Enter the unit cost, like 450 or 450.50.')).toBeInTheDocument()
    await user.clear(cost)
    await user.type(cost, '13.25')
    // the line and order totals follow the typed cost, in A$
    expect(screen.getAllByText('A$53')).toHaveLength(2)
    await user.click(screen.getByRole('button', { name: 'Save draft' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PATCH' && c.path === '/v1/stock/purchase-orders/po1')?.body).toMatchObject({ lines: [{ product_id: 'p1', qty: '4', unit_cost_minor: 1_325 }] }))
    expect(document.body.textContent).not.toMatch(/৳|taka/)
  })
})

describe('Receive stock: the unit cost in the product’s currency', () => {
  const shelf: Handler = ({ path }) =>
    path === '/v1/stock/warehouses'
      ? { body: { data: [{ id: 'w1', code: 'MAIN', name: 'Main', address: {}, is_default: true, created_at: '', updated_at: '', archived_at: null }], next_cursor: null } }
      : path === '/v1/stock/locations'
        ? { body: { data: [{ id: 'l1', warehouse_id: 'w1', code: 'MAIN-STOCK', name: 'Main stock', kind: 'internal', is_primary: true, created_at: '', archived_at: null }], next_cursor: null } }
        : path === '/v1/stock/quants'
          ? { body: { data: [], next_cursor: null } }
          : undefined
  const done: Handler = ({ path, method }) =>
    path === '/v1/stock/moves' && method === 'POST' ? { status: 201, body: { id: 'op1', kind: 'receipt', state: 'done', ref: '', moves: [{}] } } : undefined

  it('an AUD product’s receipt is costed in A$ and sent in cents, even in a taka workspace', async () => {
    const user = userEvent.setup()
    const api = fakeApi([workspace('BD'), catalog(tee), shelf, done])
    renderAt(<OperationDialog kind="receipt" productId="p1" onClose={() => undefined} />, { path: '/stock', client: api.client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: 'Receive stock' })
    const cost = within(dialog).getByLabelText(/^Unit cost/)
    await waitFor(() => expect(markOf(cost)).toBe('A$'))
    await waitFor(() => expect(within(dialog).getByLabelText(/^Location/)).toHaveValue('l1'))
    await user.type(within(dialog).getByLabelText(/^Quantity/), '4')
    await user.type(cost, 'abc')
    await user.click(within(dialog).getByRole('button', { name: 'Receive stock' }))
    expect(await within(dialog).findByText('Enter the unit cost, like 450 or 450.50.')).toBeInTheDocument()
    await user.clear(cost)
    await user.type(cost, '12.50')
    await user.click(within(dialog).getByRole('button', { name: 'Receive stock' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/moves')?.body).toMatchObject({ kind: 'receipt', lines: [{ product_id: 'p1', location_id: 'l1', qty: '4', unit_cost_minor: 1_250 }] }))
  })

  it('before a product is picked the cost is in the workspace’s currency', async () => {
    renderAt(<OperationDialog kind="receipt" onClose={() => undefined} />, { path: '/stock', client: fakeApi([workspace('INTL'), catalog(), shelf]).client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: 'Receive stock' })
    await waitFor(() => expect(markOf(within(dialog).getByLabelText(/^Unit cost/))).toBe('A$'))
  })
})
