// @vitest-environment jsdom
import { createElement } from 'react'
import { QueryClient } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PaymentOption, PublicLink } from '@owletly/sdk/modules/checkout'
import { DEVICE_KEY_STORAGE } from '../lib/deviceKey'
import { NETWORK_NOTICE_VERSION } from '../lib/networkNotice'
import { CheckoutForm } from './CheckoutForm'
import { loadCheckoutCopy } from './copy'

// Beta D6: placing an order with a shop that checks devices (rules.device_check) sends the browser's remembered device
// code with the notice version that names it; any other shop's order goes without one, and no code is made.

const cod: PaymentOption = { method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }
const link: PublicLink = {
  link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
  merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '', show_powered_by: false },
  lines: [
    { product_id: 'p-l', name: 'Three-Piece (L)', qty: '1', max_qty: '10', editable: false, currency: 'BDT', unit_price_minor: 325000, list_price_minor: 325000,
      line_total_minor: 325000, available: true, pre_order: false },
  ],
  totals: { currency: 'BDT', item_count: 1, items_minor: 325000, discount_minor: 0 },
  delivery: { currency: 'BDT', inside_dhaka_minor: 7000, outside_dhaka_minor: 13000 },
  districts: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা', division: 'dhaka' }],
  divisions: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা' }],
  payment: { default: 'cod', options: [cod] },
  // the customer's details are on file: the form is complete as it opens
  prefill: { name: 'Nusrat Jahan', has_phone: true, phone_masked: '01•••••5678', has_address: true, address: { area: 'Dhanmondi', district: 'Dhaka' } },
  rules: { allow_qty_edit: false, max_qty_per_line: 10, require_address_area: false, vouchers_enabled: false, min_address_length: 5, min_name_length: 2, device_check: true },
}

function page(l: PublicLink = link) {
  const submits: Record<string, unknown>[] = []
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const u = new URL(String(input))
    if (init?.method === 'POST' && u.pathname === '/public/v1/checkout/links/tok_1/submit') {
      submits.push(JSON.parse(String(init.body)))
      return new Response(JSON.stringify({ type: 'about:blank', title: 'Try again', status: 503, code: 'unavailable' }), {
        status: 503,
        headers: { 'Content-Type': 'application/problem+json' },
      })
    }
    const totals = { currency: 'BDT', item_count: 1, items_minor: 325000, discount_minor: 0, delivery_minor: 7000, total_minor: 332000, paid_minor: 0, due_minor: 332000 }
    const quote = { lines: [], totals, delivery_known: true, district: 'dhaka', voucher_applied: false, payment_method: 'cod' }
    return new Response(JSON.stringify(quote), { status: 200, headers: { 'Content-Type': 'application/json' } })
  }
  const client = createClient({ baseUrl: 'https://api.test', fetch })
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  render(
    createElement(OwletlyProvider, {
      client,
      queryClient: qc,
      children: createElement(CheckoutForm, { token: 'tok_1', link: l, lang: 'en', onLang: () => {}, onPlaced: () => {}, onDead: () => {} }),
    }),
  )
  return submits
}

beforeAll(async () => {
  await loadCheckoutCopy('en')
  // the refused submit scrolls its banner into view; jsdom has no layout
  Element.prototype.scrollIntoView = () => {}
})
beforeEach(() => localStorage.clear())
afterEach(() => cleanup())

describe('the order carries the device code', () => {
  it('sends the remembered code with the notice version that names it', async () => {
    localStorage.setItem(DEVICE_KEY_STORAGE, '0123456789abcdef0123456789abcdef')
    const user = userEvent.setup()
    const submits = page()
    await user.click((await screen.findAllByRole('button', { name: /Place order/ }))[0]!)
    await waitFor(() => expect(submits.length).toBeGreaterThan(0))
    expect(submits[0]).toMatchObject({ device_key: '0123456789abcdef0123456789abcdef', network_notice_version: NETWORK_NOTICE_VERSION })
  })

  it('makes one on the first order and keeps it', async () => {
    const user = userEvent.setup()
    const submits = page()
    await user.click((await screen.findAllByRole('button', { name: /Place order/ }))[0]!)
    await waitFor(() => expect(submits.length).toBeGreaterThan(0))
    expect(submits[0]!.device_key).toMatch(/^[0-9a-f]{32}$/)
    expect(localStorage.getItem(DEVICE_KEY_STORAGE)).toBe(submits[0]!.device_key)
  })

  it('sends none, and makes none, for a shop that does not check devices', async () => {
    const user = userEvent.setup()
    const submits = page({ ...link, rules: { ...link.rules!, device_check: false } })
    await user.click((await screen.findAllByRole('button', { name: /Place order/ }))[0]!)
    await waitFor(() => expect(submits.length).toBeGreaterThan(0))
    expect(submits[0]).not.toHaveProperty('device_key')
    expect(submits[0]).toMatchObject({ network_notice_version: NETWORK_NOTICE_VERSION })
    expect(localStorage.getItem(DEVICE_KEY_STORAGE)).toBeNull()
  })
})
