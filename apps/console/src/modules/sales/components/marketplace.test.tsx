import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { OrderLink, SourcingOrder } from '@owletly/sdk/modules/connect'
import type { Order } from '@owletly/sdk/modules/sales'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { conn } from '../../connect/test/fixtures'
import { resetRtsQueueForTests } from '../../connect/lib/rtsQueue'
import { Component as OrderDetail } from '../pages/OrderDetail'
import { Component as Orders } from '../pages/Orders'

const OWNER = { roles: ['owner'], permissions: ['*'] }

function order(over: Partial<Order> = {}, marketplace: Record<string, unknown> | null = {}): Order {
  return {
    id: 'o1',
    number: 'SO-2026-000151',
    status: 'ready_for_dispatch',
    status_reason: '',
    channel: (marketplace ? 'marketplace' : 'messenger') as Order['channel'],
    contact_id: null,
    customer: { name: 'Tanvir Hasan', phone: '' },
    shipping_address: { line1: 'House 1', district: 'Rajshahi' },
    delivery_zone: 'outside_dhaka',
    payment_method: 'prepaid',
    payment_provider: 'daraz',
    currency: 'BDT',
    vat_inclusive: true,
    items_total_minor: 325000,
    subtotal_minor: 282609,
    discount_minor: 0,
    manual_discount_minor: 0,
    voucher_discount_minor: 0,
    delivery_charge_minor: 6000,
    delivery_charge_override_minor: 6000,
    tax_minor: 42391,
    total_minor: 331000,
    advance_paid_minor: 0,
    paid_minor: 0,
    // run 4 API: nothing is due from the buyer on a platform-collected order; the channel owes the total
    due_minor: marketplace && marketplace.platform_collected !== false ? 0 : 331000,
    channel_due_minor: marketplace && marketplace.platform_collected !== false ? 331000 : 0,
    refund_due_minor: 0,
    cod_collected_minor: 0,
    taxes: [],
    risk_score: null,
    risk_decision: '',
    risk_assessment_id: null,
    courier: '',
    tracking_id: '',
    reservation_ref: '',
    reservation_status: 'active',
    source: marketplace
      ? ({
          marketplace: {
            connection_id: 'c2',
            platform: 'daraz',
            external_order_id: 'daraz-O-1',
            external_number: '#DA-2369',
            platform_collected: true,
            fulfilled_by_channel: true,
            payment_method: 'cod',
            ...marketplace,
          },
        } as Order['source'])
      : {},
    voucher_applied: false,
    voucher_redeemed: false,
    gift_product_id: null,
    invoice_id: null,
    invoice_number: '',
    notes: '',
    has_pre_order: false,
    cancel_reason: '',
    seeded: false,
    pii_erased_at: null,
    confirmed_at: '2026-12-04T12:48:00Z',
    ready_at: null,
    dispatched_at: null,
    delivered_at: null,
    refused_at: null,
    returned_at: null,
    cancelled_at: null,
    created_at: '2026-12-04T12:48:00Z',
    updated_at: '2026-12-04T12:48:00Z',
    version: 3,
    allowed_transitions: ['dispatched', 'cancelled'],
    lines: [],
    history: [],
    ...over,
  } as Order
}

const daraz = conn({ id: 'c2', platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' })
const ali = conn({ id: 'c3', platform: 'aliexpress', platform_name: 'AliExpress', display_name: 'AliExpress sourcing', capabilities: ['sourcing'] })

const link = (over: Partial<OrderLink> = {}): OrderLink => ({
  id: 'ol1',
  connection_id: 'c2',
  external_order_id: 'daraz-O-1',
  external_number: '#DA-2369',
  order_id: 'o1',
  state: 'imported',
  external_status: 'processing',
  payment_status: 'cod',
  payment_method: 'daraz_cod',
  platform_collected: true,
  fulfilled_by_channel: true,
  total_minor: 331000,
  currency: 'BDT',
  payment_recorded: false,
  attempts: 1,
  last_synced_at: '2026-12-04T12:48:00Z',
  created_at: '2026-12-04T12:48:00Z',
  tax_minor: 0,
  fee_minor: 0,
  ...over,
})

function api(o: Order, extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/sales/orders/o1' ? { body: o } : undefined),
    ({ path }) => (path === '/v1/connect/connections/c2' ? { body: daraz } : undefined),
    ({ path }) => (path === '/v1/connect/connections' ? { body: { data: [daraz, ali] } } : undefined),
    ...extra,
  ])
}

beforeEach(() => resetRtsQueueForTests())

describe('Orders: marketplace source', () => {
  it('shows where the order came from, who ships it and who collects the money', async () => {
    const { client } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link()] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const card = (await screen.findByRole('heading', { name: 'From Daraz' })).closest('div.rounded-lg') as HTMLElement
    expect(within(card).getByText('#DA-2369')).toBeInTheDocument()
    expect(await within(card).findByText('processing')).toBeInTheDocument()
    expect(within(card).getByRole('link', { name: /Dhaka Threads on Daraz/ })).toHaveAttribute('href', '/apps/connections/c2?tab=orders')
    expect(within(card).getByText('Daraz ships it.')).toBeInTheDocument()
    expect(within(card).getByText(/Daraz collects the payment from the buyer in cash on delivery \(not your courier\)/)).toBeInTheDocument()
    expect(within(card).getByText('Buyer pays Daraz').nextElementSibling).toHaveTextContent('Cash on delivery')
    // the totals never ask the owner's courier to collect a marketplace's money: Daraz owes it, the buyer owes the shop nothing
    expect(screen.queryByText('To collect on delivery')).toBeNull()
    expect(screen.getByText('Daraz owes you').parentElement?.parentElement).toHaveTextContent('৳3,310')
    expect(screen.getByText('Due from the buyer to you').parentElement).toHaveTextContent('৳0')
    expect(screen.getByText('Daraz collects cash on delivery from the buyer and pays you out')).toBeInTheDocument()
  })

  it('finds the order’s channel record by its sales order id, whatever its age', async () => {
    const { client, calls } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link()], next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await screen.findByText('processing')
    const reads = calls.filter((c) => c.path.startsWith('/v1/connect/orders?'))
    expect(reads.length).toBeGreaterThan(0)
    // one request for the header, the totals and the card; never the connection's newest 100
    expect(new Set(reads.map((c) => c.path))).toEqual(new Set(['/v1/connect/orders?order_id=o1&limit=1']))
  })

  it('header: a Daraz COD order says Daraz collects cash on delivery and offers no hand-off to the courier', async () => {
    const { client } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link()] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await screen.findByRole('heading', { name: 'From Daraz' })
    // the badge in the header names the channel as the collector; the totals say what it owes
    expect(await screen.findByText('Daraz collects cash on delivery')).toBeInTheDocument()
    expect(screen.getByText('once it collects on delivery')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Hand to courier' })).toBeNull()
    expect(screen.getByText(/Daraz ships this order, so there is no hand-off to your courier/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'From Daraz' })).toHaveAttribute('href', '#marketplace-card')
  })

  it('an order imported before payment_method existed reads COD from the channel’s record, and never guesses without it', async () => {
    const { client } = api(order({}, { payment_method: undefined }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await screen.findByRole('heading', { name: 'From Daraz' })
    expect(await screen.findByText('Daraz collects the payment')).toBeInTheDocument()
    expect(screen.getByText('in its next payout')).toBeInTheDocument()
    expect(screen.queryByText(/^Paid/)).toBeNull()
    expect(screen.queryByText('To collect on delivery')).toBeNull()
  })

  it('a paid Daraz order reads collected by Daraz, never an advance delivery charge', async () => {
    const { client } = api(order({ paid_minor: 331000, advance_paid_minor: 331000, payment_method: 'prepaid' }, { payment_method: 'card' }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ payment_status: 'paid', payment_method: 'daraz_credit_card', payment_recorded: true })] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await screen.findByRole('heading', { name: 'From Daraz' })
    expect(await screen.findByText('Collected by Daraz')).toBeInTheDocument()
    expect(screen.getByText('Daraz collected it from the buyer and pays you out')).toBeInTheDocument()
    expect(screen.getByText('Daraz owes you')).toBeInTheDocument()
    expect(screen.queryByText('Advance delivery charge paid')).toBeNull()
    expect(screen.getByText('Recorded from Daraz')).toBeInTheDocument()
    expect(screen.queryByText('Paid in advance')).toBeNull()
  })

  it('a payout that settled the order says it was paid out', async () => {
    const { client } = api(order({ status: 'delivered', paid_minor: 331000, allowed_transitions: [] }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ payment_status: 'paid', settled_at: '2026-12-05T01:00:00Z', settlement: 'payout' })] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    // header badge and totals row
    expect((await screen.findAllByText('Paid out by Daraz')).length).toBe(2)
    expect(screen.getByText(/Daraz paid this order out to you/)).toBeInTheDocument()
  })

  it('shows tax the channel remits itself next to the total, not in it (Amazon marketplace facilitator)', async () => {
    const { client } = api(order({}, { platform: 'amazon', fulfilled_by_channel: true, channel_remitted_tax_minor: 1500 }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const card = (await screen.findByRole('heading', { name: 'From Amazon' })).closest('div.rounded-lg') as HTMLElement
    // the totals: beside the total, not in it
    const [inCard, inTotals] = [within(card).getByText('Tax Amazon remits itself'), screen.getAllByText('Tax Amazon remits itself').find((e) => !card.contains(e))!]
    const row = inTotals.closest('div') as HTMLElement
    expect(row).toHaveTextContent(/charged to the buyer, not in this total/)
    expect(row).toHaveTextContent('৳15')
    // the marketplace card: the amount and who pays it to the tax office
    const group = inCard.closest('div') as HTMLElement
    expect(group).toHaveTextContent('৳15')
    expect(group).toHaveTextContent(/paid to the tax office by Amazon: not in this order’s total or your tax/)
  })

  it('a channel that took items off a dispatched order: the card says so, and the totals show what it still owes', async () => {
    // after dispatch the order keeps its total and its invoice is credited (connect reductions.go): Daraz owes 3,310 − 500
    const o = order({ status: 'dispatched', allowed_transitions: [], paid_minor: 331000 }, { payment_method: 'card' })
    const { client } = api(o, [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ payment_status: 'paid', payment_method: 'daraz_card', payment_recorded: true, reduced_minor: 50000, rts_at: '2026-12-04T12:50:00Z' })] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const card = (await screen.findByRole('heading', { name: 'From Daraz' })).closest('div.rounded-lg') as HTMLElement
    const taken = (await within(card).findByText('Taken off by Daraz')).closest('div') as HTMLElement
    expect(taken).toHaveTextContent('−৳500')
    expect(taken).toHaveTextContent('Items Daraz cancelled or refunded after the order came in. owletly credited its invoice and refunded Daraz’s payment by it.')
    const totals = screen.getAllByText('Taken off by Daraz').find((e) => !card.contains(e))!
    expect(totals.parentElement?.parentElement).toHaveTextContent(/cancelled or refunded there, credited on the invoice.*−৳500/)
    expect(screen.getByText('Daraz owes you').parentElement?.parentElement).toHaveTextContent('৳2,810')
  })

  it('a channel that took items off before dispatch: the order itself was lowered, so the totals do not count it twice', async () => {
    // before dispatch the order is lowered to what the channel still owes (3,310 − 500): channel_due follows it
    const o = order({ total_minor: 281000, channel_due_minor: 281000 }, { payment_method: 'cod' })
    const { client } = api(o, [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ reduced_minor: 50000 })] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const card = (await screen.findByRole('heading', { name: 'From Daraz' })).closest('div.rounded-lg') as HTMLElement
    expect((await within(card).findByText('Taken off by Daraz')).closest('div')).toHaveTextContent('owletly lowered this order.')
    expect(screen.getAllByText('Taken off by Daraz')).toHaveLength(1)
    expect(screen.getByText('Daraz owes you').parentElement?.parentElement).toHaveTextContent('৳2,810')
  })

  it('shows the tax the channel put on the delivery', async () => {
    const { client } = api(order({}, { platform: 'shopify', fulfilled_by_channel: false, shipping_tax_minor: 900 }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await screen.findByRole('heading', { name: 'From Shopify' })
    expect(screen.getByText('Tax').parentElement).toHaveTextContent(/as Shopify charged it, ৳9 of it on delivery/)
  })

  it('a merchant-shipped marketplace order keeps Hand to courier', async () => {
    const { client } = api(order({ payment_method: 'cod', payment_provider: '' }, { platform: 'woocommerce', platform_collected: false, fulfilled_by_channel: false }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    expect(await screen.findByRole('button', { name: 'Hand to courier' })).toBeInTheDocument()
    expect(screen.getByText('To collect on delivery')).toBeInTheDocument()
    expect(screen.queryByText(/collects cash on delivery/)).toBeNull()
  })

  it('marks a channel-fulfilled Daraz order ready to ship and shows the tracking the channel allocated', async () => {
    const user = userEvent.setup()
    let shipped = false
    const { client, calls } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [shipped ? link({ rts_at: '2026-12-04T12:50:00Z', channel_tracking: 'DZ2DCB5B84D7', channel_carrier: 'Daraz Logistics', channel_label_ref: 'PKG-31F' }) : link()] } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/orders/o1/ready-to-ship' || method !== 'POST') return undefined
        shipped = true
        return { body: link({ rts_at: '2026-12-04T12:50:00Z', channel_tracking: 'DZ2DCB5B84D7', channel_carrier: 'Daraz Logistics', channel_label_ref: 'PKG-31F' }) }
      },
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Packed, ready to ship' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/orders/o1/ready-to-ship')).toBe(true))
    expect(await screen.findByText('DZ2DCB5B84D7')).toBeInTheDocument()
    expect(screen.getByText(/PKG-31F/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Packed, ready to ship' })).toBeNull()
  })

  it('a ready-to-ship the channel queued waits, then shows the tracking once the channel confirms', async () => {
    const user = userEvent.setup()
    let confirmed = false
    const { client, calls } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [confirmed ? link({ rts_at: '2026-12-04T12:52:00Z', channel_tracking: 'DZQ1', channel_carrier: 'Daraz Logistics' }) : link()] } } : undefined),
      ({ path, method }) => (path === '/v1/connect/orders/o1/ready-to-ship' && method === 'POST' ? { status: 202, body: { queued: true, order: link() } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Packed, ready to ship' }))
    expect(await screen.findByText('Waiting for Daraz to confirm')).toBeInTheDocument()
    // no second request while it waits, and the toast says it was queued, not that it is ready
    expect(screen.queryByRole('button', { name: 'Packed, ready to ship' })).toBeNull()
    expect(screen.getAllByText(/did not answer just now/).length).toBeGreaterThan(0)
    expect(calls.filter((c) => c.method === 'POST' && c.path === '/v1/connect/orders/o1/ready-to-ship')).toHaveLength(1)
    confirmed = true
    await user.click(screen.getByRole('button', { name: 'Check now' }))
    expect(await screen.findByText('DZQ1')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Waiting for Daraz to confirm')).toBeNull())
  })

  it('a ready-to-ship the server keeps queued (asked on another device) waits without asking again', async () => {
    const { client, calls } = api(order(), [
      // what connect's ReadyToShip leaves on the link when the channel did not answer: both fields (setRTSQueued)
      ({ path }) =>
        path === '/v1/connect/orders'
          ? { body: { data: [link({ rts_requested_at: '2026-12-04T12:50:00Z', rts_pending: true, rts_error: 'waiting for Daraz: channel_unavailable: Daraz did not answer' })] } }
          : undefined,
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    expect(await screen.findByText('Waiting for Daraz to confirm')).toBeInTheDocument()
    expect(screen.getByText('Last answer from Daraz: channel_unavailable: Daraz did not answer')).toBeInTheDocument()
    // waiting, never "refused" (before 2026-12-05 the waiting reason in rts_error read as a refusal)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(/did not take/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Check now' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Packed, ready to ship' })).toBeNull()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('a ready-to-ship owletly gave up on says the channel did not answer, and can be asked again', async () => {
    const { client } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ rts_error: 'gave up after retries: channel_unavailable: Daraz did not answer' })] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Daraz did not answer, so owletly stopped asking')
    expect(alert).toHaveTextContent('Last answer: channel_unavailable: Daraz did not answer.')
    expect(screen.getByRole('button', { name: 'Packed, ready to ship' })).toBeInTheDocument()
  })

  it('a ready-to-ship the channel refused in the end says why and can be asked again', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(order(), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [link({ rts_error: 'not ready to ship: daraz_rts_refused: package already handed over' })] } } : undefined),
      ({ path, method }) => (path === '/v1/connect/orders/o1/ready-to-ship' && method === 'POST' ? { status: 202, body: { queued: true, order: link() } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Daraz did not take “Packed, ready to ship”')
    expect(alert).toHaveTextContent('package already handed over')
    await user.click(screen.getByRole('button', { name: 'Packed, ready to ship' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/orders/o1/ready-to-ship')).toBe(true))
  })

  it('a merchant-shipped order has no ready-to-ship button', async () => {
    const { client } = api(order({}, { platform: 'shopify', fulfilled_by_channel: false, external_number: '#SH-1' }), [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'From Shopify' })).toBeInTheDocument()
    expect(screen.getByText('You ship it.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Packed, ready to ship' })).toBeNull()
  })

  it('drafts an AliExpress supplier order from the order and places it after the owner’s OK', async () => {
    const user = userEvent.setup()
    const so: SourcingOrder = { id: 's1', connection_id: 'c3', order_id: 'o1', offer_id: 'AE-100', quantity: 2, status: 'draft', tracking_attached: false, created_at: '', updated_at: '', version: 1 }
    let drafted = false
    const { client, calls } = api(order({}, null), [
      ({ path, method }) => (path === '/v1/connect/sourcing/orders' && method === 'GET' ? { body: { data: drafted ? [so] : [] } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/sourcing/orders' || method !== 'POST') return undefined
        drafted = true
        return { status: 201, body: { data: [so] } }
      },
      ({ path, method }) => (path === '/v1/connect/sourcing/orders/s1/confirm' && method === 'POST' ? { body: { ...so, status: 'confirmed' } } : undefined),
    ])
    renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
    expect(screen.queryByRole('heading', { name: /From / })).toBeNull()
    await user.click(await screen.findByRole('button', { name: 'Order from supplier' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/connect/sourcing/orders')?.body).toEqual({ connection_id: 'c3', order_id: 'o1' }))
    expect(await screen.findByText('Draft: needs your OK')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Place' }))
    const confirm = await screen.findByRole('dialog', { name: 'Place this supplier order?' })
    expect(within(confirm).getByText(/owletly never pays the supplier/)).toBeInTheDocument()
    await user.click(within(confirm).getByRole('button', { name: 'Place supplier order' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/sourcing/orders/s1/confirm')).toBe(true))
  })

  it('lists orders with their channel badge and filters one marketplace on the server', async () => {
    const user = userEvent.setup()
    const shop = order({ id: 'o2', number: 'SO-2026-000097' }, { platform: 'shopify', external_number: '#SH-3576', fulfilled_by_channel: false, payment_method: 'card' })
    const chat = order({ id: 'o3', number: 'SO-2026-000050' }, null)
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/connect/connections' ? { body: { data: [daraz, ali] } } : undefined),
      ({ path, url }) => {
        if (path !== '/v1/sales/orders') return undefined
        const p = url.searchParams
        const rows = p.get('platform') === 'shopify' ? [shop] : p.get('connection_id') === 'c2' ? [order()] : [order(), shop, chat]
        return { body: { data: rows, next_cursor: null } }
      },
    ])
    renderAt(<Orders />, { path: '/sales/orders', client, roles: OWNER.roles })
    expect(await screen.findByText('SO-2026-000097')).toBeInTheDocument()
    expect(screen.getAllByText('Daraz').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Shopify').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Daraz collects').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Via Shopify').length).toBeGreaterThan(0)

    await user.selectOptions(screen.getByRole('combobox', { name: 'Channel' }), 'platform:shopify')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/sales/orders?') && c.path.includes('platform=shopify'))).toBe(true))
    await waitFor(() => expect(screen.queryByText('SO-2026-000151')).toBeNull())
    expect(screen.getByText('SO-2026-000097')).toBeInTheDocument()
    expect(screen.getByText('1 order from Shopify')).toBeInTheDocument()
    // no client-side narrowing: the request carries no channel=marketplace plus a local check any more
    expect(calls.some((c) => c.path.includes('platform=shopify') && c.path.includes('channel='))).toBe(false)

    // one connected account (only those that send orders; the AliExpress sourcing one does not)
    const select = screen.getByRole('combobox', { name: 'Channel' })
    expect(within(select).queryByRole('option', { name: 'AliExpress sourcing' })).toBeNull()
    await user.selectOptions(select, 'connection:c2')
    await waitFor(() => expect(calls.some((c) => c.path.includes('connection_id=c2'))).toBe(true))
    expect(await screen.findByText('1 order from Dhaka Threads on Daraz')).toBeInTheDocument()
  })

  it('keeps old platform links working', async () => {
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/connect/connections' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/sales/orders' ? { body: { data: [order()], next_cursor: null } } : undefined),
    ])
    renderAt(<Orders />, { path: '/sales/orders?channel=marketplace:daraz', client, roles: OWNER.roles })
    expect(await screen.findByText('1 order from Daraz')).toBeInTheDocument()
    expect(calls.some((c) => c.path.includes('platform=daraz'))).toBe(true)
    expect(screen.getByRole('combobox', { name: 'Channel' })).toHaveValue('platform:daraz')
  })
})
