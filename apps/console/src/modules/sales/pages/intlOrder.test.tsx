import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Order, SalesMeta } from '@owletly/sdk/modules/sales'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { addressLine, cleanAddress } from '../../crm/shared/AddressFields'
import { ShippingSetting, shippingUpdate } from '../../checkout/components/ShippingSetting'
import { looksLikeIntlPhone } from '../components/IntlAddressFields'
import { EditDeliveryDialog } from '../components/OrderDialogs'
import { zoneLabel } from '../lib/labels'
import { DeliveryNote } from './Dashboard'
import { Component as NewOrder } from './NewOrder'

const OWNER = { roles: ['owner'], permissions: ['*'] }

/** An Australian workspace's sales meta (BUG-0490): the international address and the shop's own shipping. */
const auMeta = {
  statuses: [],
  transitions: {},
  channels: ['manual'],
  payment_methods: [],
  return_states: {},
  settings: {
    order_prefix: 'SO',
    delivery_charge_inside_dhaka_minor: 7_000,
    delivery_charge_outside_dhaka_minor: 13_000,
    inside_dhaka_districts: ['Dhaka'],
    free_delivery_over_minor: 20_000,
    vat_inclusive: true,
    default_tax_bps: 0,
    verification_mode: 'auto_approve',
    allow_manual_discounts: true,
    max_lines_per_order: 50,
    tax_regime: 'AU_GST',
    tax_name: 'GST',
    tax_computed: true,
    tax_warnings: [],
    address_model: 'international',
    delivery_model: 'merchant_shipping',
    shipping_flat_rate_minor: 995,
    pickup_enabled: true,
    ship_to_countries: ['AU', 'NZ'],
    address_countries: [
      {
        country: 'AU', known: true, city_label: 'Suburb / town', region_label: 'State / territory', region_required: true,
        regions: [{ code: 'NSW', name: 'New South Wales' }, { code: 'VIC', name: 'Victoria' }],
        postcode_label: 'Postcode', postcode_pattern: '^[0-9]{4}$', postcode_required: true, postcode_example: '2000',
      },
      { country: 'NZ', known: false, city_label: 'City', region_label: 'State / province / region', region_required: false, postcode_label: 'Postcode / ZIP', postcode_required: false },
    ],
  },
  features: { returns: true, vouchers: false },
} as unknown as SalesMeta

function api(extra: Parameters<typeof fakeApi>[0] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'INTL' }) } : undefined),
    ({ path }) => (path === '/v1/sales/meta' ? { body: auMeta } : undefined),
    ...extra,
  ])
}

describe('BUG-0490: international orders in the console', () => {
  it('formats and cleans an international address', () => {
    const au = { line1: '1 George Street', line2: 'Level 3', city: 'Sydney', region: 'NSW', post_code: '2000', country: 'AU' }
    expect(addressLine(au)).toBe('1 George Street, Level 3, Sydney NSW 2000, AU')
    expect(addressLine({ line1: 'House 12, Road 5', area: 'Mirpur 10', district: 'Dhaka', post_code: '1216', country: 'BD' })).toBe('House 12, Road 5, Mirpur 10, Dhaka 1216')
    expect(cleanAddress({ ...au, line2: ' ', district: '' })).toEqual({ line1: '1 George Street', city: 'Sydney', region: 'NSW', post_code: '2000', country: 'AU' })
    expect(looksLikeIntlPhone('+61 412 345 678')).toBe(true)
    expect(looksLikeIntlPhone('0412 345 678')).toBe(true)
    expect(looksLikeIntlPhone('call me')).toBe(false)
    expect([zoneLabel('shipping'), zoneLabel('pickup'), zoneLabel('inside_dhaka')]).toEqual(['Shipping', 'Pickup', 'Inside Dhaka'])
  })

  it('a new order asks for an international address, an optional phone, and offers pickup', async () => {
    const user = userEvent.setup()
    const { client } = api()
    renderAt(<NewOrder />, { path: '/sales/orders/new', client, roles: OWNER.roles })
    expect(await screen.findByLabelText(/^Suburb \/ town/)).toBeInTheDocument()
    expect(screen.queryByLabelText('District')).toBeNull()
    expect(screen.getByLabelText('Phone (optional)')).not.toBeRequired()
    expect(screen.getByLabelText('Country')).toHaveValue('AU')
    const state = screen.getByLabelText(/^State \/ territory/)
    await user.selectOptions(state, 'NSW')
    expect(state).toHaveValue('NSW')
    expect(screen.getByText(/Your shipping:/).textContent).toMatch(/A\$9\.95 per order, free over A\$200/)
    await user.selectOptions(screen.getByLabelText('Payment'), 'advance')
    expect(screen.getByText('Usually the delivery charge: A$9.95.')).toBeInTheDocument()
    // pickup: no address at all
    await user.selectOptions(screen.getByLabelText('How it reaches the customer'), 'pickup')
    expect(screen.queryByLabelText(/^Suburb \/ town/)).toBeNull()
    expect(screen.queryByLabelText(/^Street address/)).toBeNull()
    expect(document.body.textContent).not.toMatch(/district/i)
  })

  it('editing an order keeps the international address and can switch to pickup', async () => {
    const user = userEvent.setup()
    const order = {
      id: 'o1', number: 'SO-2026-000301', status: 'pending_verification', version: 4, currency: 'AUD', notes: '',
      customer: { name: 'Olivia Brown', phone: '' },
      shipping_address: { line1: '1 George Street', city: 'Sydney', region: 'NSW', post_code: '2000', country: 'AU' },
      delivery_zone: 'shipping', delivery_charge_minor: 995, delivery_charge_override_minor: null, total_minor: 5495,
    } as unknown as Order
    const { client, calls } = api([({ method, path }) => (method === 'PATCH' && path === '/v1/sales/orders/o1' ? { body: { ...order, delivery_zone: 'pickup' } } : undefined)])
    renderAt(<EditDeliveryDialog order={order} open onClose={() => {}} />, { path: '/', client, roles: OWNER.roles })
    expect(await screen.findByLabelText('Suburb / town')).toHaveValue('Sydney')
    expect(screen.getByLabelText('Phone (optional)')).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('How it reaches the customer'), 'pickup')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')).toBeTruthy())
    const body = calls.find((c) => c.method === 'PATCH')!.body as Record<string, unknown>
    expect(body.delivery_method).toBe('pickup')
    expect(body.shipping_address).toBeUndefined()
  })

  it('the shop sets its own shipping on the Checkout links page', async () => {
    const user = userEvent.setup()
    const saved = {
      model: 'merchant_shipping', country: 'AU', currency: 'AUD', editable: true, shipping_flat_rate_minor: 995, free_delivery_over_minor: 0,
      pickup_enabled: false, pickup_instructions: '', ship_to_countries: ['AU'], delivery_charge_inside_dhaka_minor: 7000, delivery_charge_outside_dhaka_minor: 13000,
    }
    const { client, calls } = fakeApi([
      ({ method, path, body }) =>
        path === '/v1/sales/settings/shipping' ? { body: method === 'PUT' ? { ...saved, ...(body as object) } : saved } : undefined,
    ])
    renderAt(<ShippingSetting canChange />, { path: '/', client, roles: OWNER.roles })
    const flat = await screen.findByLabelText('Flat rate per order (AUD)')
    expect(flat).toHaveValue('9.95')
    await user.clear(flat)
    await user.type(flat, '12.50')
    await user.type(screen.getByLabelText('Free shipping over (AUD)'), '150')
    await user.click(screen.getByRole('button', { name: 'Save shipping' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeTruthy())
    expect(calls.find((c) => c.method === 'PUT')!.body).toEqual({
      shipping_flat_rate_minor: 1250, free_delivery_over_minor: 15000, pickup_enabled: false, pickup_instructions: '', ship_to_countries: [],
    })
    expect(shippingUpdate({ flat: 'abc', freeOver: '', pickup: false, instructions: '', countries: [] }, 'AUD')).toEqual({ field: 'flat' })
  })

  it('BUG-0490 review: settings that cannot be read are reported, not hidden; a role without sales access sees nothing', async () => {
    const unavailable = { type: 'about:blank', title: 'Service Unavailable', status: 503, code: 'workspace_unavailable', detail: "the workspace's address and delivery model could not be read; try again" }
    const { client } = fakeApi([({ path }) => (path === '/v1/sales/settings/shipping' ? { status: 503, body: unavailable } : undefined)])
    renderAt(<ShippingSetting canChange />, { path: '/', client, roles: OWNER.roles })
    expect(await screen.findByText('Could not load your shipping settings', {}, { timeout: 8_000 })).toBeInTheDocument()
    expect(screen.getByText(/could not be read; try again/)).toBeInTheDocument()

    const forbidden = fakeApi([
      ({ path }) => (path === '/v1/sales/settings/shipping' ? { status: 403, body: { type: 'about:blank', title: 'Forbidden', status: 403, code: 'forbidden' } } : undefined),
    ])
    const { container } = renderAt(<ShippingSetting canChange />, { path: '/', client: forbidden.client, roles: OWNER.roles })
    await waitFor(() => expect(forbidden.calls.length).toBe(1))
    await waitFor(() => expect(container.textContent).toBe(''))
  }, 15_000)

  it('BUG-0490 review: the sales dashboard names the shop’s own shipping, not the Dhaka charges', () => {
    const { client } = fakeApi([])
    const { container, unmount } = renderAt(
      <DeliveryNote charge={{ model: 'merchant_shipping', currency: 'AUD', shipping_flat_rate_minor: 995, free_delivery_over_minor: 20_000, pickup_enabled: true }} currency="BDT" />,
      { path: '/', client, roles: OWNER.roles },
    )
    expect(container.textContent).not.toMatch(/Dhaka/)
    expect(container.textContent).toMatch(/^Shipping: .*9\.95 per order, free over .*200.* pickup offered\. Change it on the Checkout links page\.$/)
    expect(screen.getByRole('link', { name: 'Checkout links' })).toHaveAttribute('href', '/checkout')
    unmount()

    const free = renderAt(<DeliveryNote charge={{ model: 'merchant_shipping', currency: 'AUD', shipping_flat_rate_minor: 0, free_delivery_over_minor: 0 }} currency="AUD" />, {
      path: '/', client, roles: OWNER.roles,
    })
    expect(free.container.textContent).toMatch(/^Shipping: free\. Change it on the Checkout links page\.$/)
    free.unmount()

    // Bangladesh is unchanged (also from a server that sends no model); nothing while the model is unknown
    const bd = renderAt(<DeliveryNote charge={{ inside_dhaka_minor: 7_000, outside_dhaka_minor: 13_000 }} currency="BDT" />, { path: '/', client, roles: OWNER.roles })
    expect(bd.container.textContent).toMatch(/^Delivery charge: .*70 inside Dhaka, .*130 outside\. Change it in workspace settings\.$/)
    bd.unmount()
    const unknown = renderAt(<DeliveryNote charge={{ model: '', currency: '' }} currency="BDT" />, { path: '/', client, roles: OWNER.roles })
    expect(unknown.container.textContent).toBe('')
  })

  it('a Bangladeshi workspace shows no shipping form (its zones are the Owletly team’s)', async () => {
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/sales/settings/shipping' ? { body: { model: 'bd_zones', country: 'BD', currency: 'BDT', editable: false, ship_to_countries: ['BD'] } } : undefined),
    ])
    const { container } = renderAt(<ShippingSetting canChange />, { path: '/', client, roles: OWNER.roles })
    await waitFor(() => expect(container.textContent).toBe(''))
    expect(screen.queryByRole('button', { name: 'Save shipping' })).toBeNull()
  })
})
