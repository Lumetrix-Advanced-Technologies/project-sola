import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Order, SalesMeta, SalesReturn } from '@owletly/sdk/modules/sales'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { EditDeliveryDialog } from '../components/OrderDialogs'
import { CreateReturnDialog, ReturnDrawer } from '../components/ReturnParts'
import { Component as NewOrder } from './NewOrder'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const meta = {
  statuses: [],
  transitions: {},
  channels: ['manual'],
  payment_methods: [],
  return_states: {},
  settings: {
    order_prefix: 'SO',
    delivery_charge_inside_dhaka_minor: 1_000,
    delivery_charge_outside_dhaka_minor: 1_500,
    inside_dhaka_districts: ['Dhaka'],
    free_delivery_over_minor: 0,
    vat_inclusive: true,
    default_tax_bps: 0,
    verification_mode: 'auto_approve',
    allow_manual_discounts: true,
    max_lines_per_order: 50,
    tax_regime: 'AU_GST',
    tax_name: 'GST',
    tax_computed: true,
    tax_warnings: [],
  },
  features: { returns: true, vouchers: false },
} as unknown as SalesMeta

function renderNewOrder(pack: 'BD' | 'INTL') {
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack }) } : undefined),
    ({ path }) => (path === '/v1/sales/meta' ? { body: meta } : undefined),
  ])
  renderAt(<NewOrder />, { path: '/sales/orders/new', client, roles: OWNER.roles })
}

// BUG-1024: the new-order form labelled every amount "(৳)" and asked for "an amount in taka", whatever the workspace
describe('New order: amounts in the workspace’s currency', () => {
  it('an Australian workspace types its amounts in A$', async () => {
    const user = userEvent.setup()
    renderNewOrder('INTL')
    expect(await screen.findByLabelText('Delivery charge by hand (A$)')).toBeInTheDocument()
    expect(screen.getByLabelText('Order discount (A$)')).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Payment'), 'advance')
    expect(screen.getByLabelText('Advance received (A$)')).toBeInTheDocument()
    // the delivery-charge hint and placeholder are in dollars and cents, not taka and paisa
    expect(screen.getByText('Usually the delivery charge: A$15.')).toBeInTheDocument()
    expect(document.body.textContent).toMatch(/The district sets the charge: A\$10 inside Dhaka, A\$15 outside\./)
    expect(screen.getByLabelText('Delivery charge by hand (A$)')).toHaveAttribute('placeholder', '15')
    await user.type(screen.getByLabelText('Order discount (A$)'), 'abc')
    expect(screen.getByText('Enter an amount, like 100 or 100.50')).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/৳|taka/)
  })

  it('a Bangladeshi workspace keeps the taka sign', async () => {
    renderNewOrder('BD')
    expect(await screen.findByLabelText('Order discount (৳)')).toBeInTheDocument()
    expect(screen.getByLabelText('Delivery charge by hand (৳)')).toBeInTheDocument()
    expect(document.body.textContent).toMatch(/The district sets the charge: ৳10 inside Dhaka, ৳15 outside\./)
  })
})

const audOrder = {
  id: 'o1',
  number: 'SO-2026-000201',
  status: 'delivered',
  customer: { name: 'Mia Chen', phone: '' },
  shipping_address: { line1: '2 Harbour St', district: '' },
  currency: 'AUD',
  delivery_charge_minor: 1_500,
  delivery_charge_override_minor: null,
  total_minor: 6_050,
  notes: '',
  version: 4,
  lines: [{ id: 'l1', product_id: 'p1', sku: 'HG-TEE', name: 'Harbour Tee', qty: '1', unit_price_minor: 4_550, price_rule: 'base' }],
} as unknown as Order

describe('Order dialogs: amounts in the order’s currency (BUG-1024)', () => {
  it('the delivery charge by hand of an AUD order is typed in A$', async () => {
    const user = userEvent.setup()
    const { client } = fakeApi([({ path }) => (path === '/v1/sales/meta' ? { body: meta } : undefined)])
    renderAt(<EditDeliveryDialog order={audOrder} open onClose={() => undefined} />, { path: '/sales/orders/o1', client, roles: OWNER.roles })
    await user.click(await screen.findByLabelText(/Set the delivery charge by hand/))
    expect(screen.getByLabelText('Delivery charge (A$)')).toHaveValue('15')
    await user.clear(screen.getByLabelText('Delivery charge (A$)'))
    await user.type(screen.getByLabelText('Delivery charge (A$)'), '15.255')
    expect(screen.getByText('Enter an amount, like 70 or 70.50')).toBeInTheDocument()
  })

  it('a return’s different refund is typed in A$', async () => {
    const user = userEvent.setup()
    const { client } = fakeApi([])
    renderAt(<CreateReturnDialog order={audOrder} returns={[] as SalesReturn[]} open onClose={() => undefined} />, { path: '/sales/orders/o1', client, roles: OWNER.roles })
    await user.click(await screen.findByLabelText(/Refund a different amount/))
    expect(screen.getByLabelText('Refund (A$)')).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/৳|taka/)
  })
})

// BUG-1024 (review): recording a return's refund still typed the amount as taka, whatever the return's currency
describe('Return drawer: the refund recorded in the return’s currency', () => {
  const ret = {
    id: 'r1',
    number: 'RET-2026-000031',
    order_id: 'o1',
    order_number: 'SO-2026-000201',
    state: 'received',
    origin: 'customer',
    reason: 'Wrong size',
    restock: true,
    currency: 'AUD',
    refund_minor: 4_550,
    notes: '',
    rejection_reason: '',
    requested_at: '2026-12-10T00:00:00Z',
    received_at: '2026-12-11T00:00:00Z',
    refunded_at: null,
    rejected_at: null,
    created_at: '2026-12-10T00:00:00Z',
    updated_at: '2026-12-11T00:00:00Z',
    version: 2,
    allowed_states: ['refunded'],
    lines: [{ id: 'rl1', order_line_id: 'l1', product_id: 'p1', sku: 'HG-TEE', name: 'Harbour Tee', qty: '1', refund_minor: 4_550 }],
  } as unknown as SalesReturn

  it('an AUD return’s refund is shown and typed in A$, refused when unreadable and sent in cents, even in a taka workspace', async () => {
    const user = userEvent.setup()
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path, method }) => (path === '/v1/sales/returns/r1' && method === 'GET' ? { body: ret } : undefined),
      ({ path, method }) => (path === '/v1/sales/returns/r1/refund' && method === 'POST' ? { body: { ...ret, state: 'refunded', allowed_states: [], version: 3 } } : undefined),
    ])
    renderAt(<ReturnDrawer returnId="r1" onClose={() => undefined} />, { path: '/sales/returns', client, roles: OWNER.roles })
    expect((await screen.findAllByText('A$45.50')).length).toBeGreaterThan(0)
    const open = screen.getByRole('button', { name: 'Record refund' })
    await waitFor(() => expect(open).toBeEnabled())
    await user.click(open)
    const dialog = await screen.findByRole('dialog', { name: 'Record the refund' })
    const amount = within(dialog).getByLabelText('Amount refunded (A$)')
    expect(amount).toHaveValue('45.50')
    await user.clear(amount)
    await user.type(amount, '40.255')
    expect(within(dialog).getByText('Enter an amount, like 450 or 450.50')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Record refund' })).toBeDisabled()
    await user.clear(amount)
    await user.type(amount, 'A$40.25')
    await user.click(within(dialog).getByRole('button', { name: 'Record refund' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/sales/returns/r1/refund')?.body).toEqual({ refund_minor: 4_025, version: 2 }))
    expect(dialog.textContent).not.toMatch(/৳|taka/)
  })
})
