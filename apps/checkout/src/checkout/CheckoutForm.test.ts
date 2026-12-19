import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PublicLink } from '@owletly/sdk/modules/checkout'
import { loadCheckoutCopy } from './copy'
import copyEn from './copy.en'
import { CheckoutForm } from './CheckoutForm'

/** A cart link like the seeded Dhaka Threads one: ৳13,000 of items, the saved Dhaka address (৳70 delivery). */
function cartLink(over: Partial<PublicLink> = {}): PublicLink {
  return {
    link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
    merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '#F26B0F' },
    lines: [
      {
        product_id: 'p-l', name: 'Three-Piece (L)', qty: '4', max_qty: '10', editable: true, currency: 'BDT',
        unit_price_minor: 325000, list_price_minor: 325000, line_total_minor: 1300000, available: true, pre_order: false,
      },
    ],
    totals: { currency: 'BDT', item_count: 4, items_minor: 1300000, discount_minor: 0 },
    delivery: { currency: 'BDT', inside_dhaka_minor: 7000, outside_dhaka_minor: 13000 },
    districts: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা', division: 'dhaka' }],
    divisions: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা' }],
    payment: { default: 'cod', options: [{ method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }] },
    prefill: { name: 'Tanvir Ahmed', phone_masked: '01•••••0004', has_phone: true, address: { line1_hint: 'Road•••', area: 'Gulshan 2', district: 'Dhaka' }, has_address: true },
    rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: true, vouchers_enabled: true, min_address_length: 5, min_name_length: 2 },
    ...over,
  }
}

/** The form's first render, as the shopper's browser gets it: no quote has answered yet (no effect runs, nothing is sent). */
function render(link: PublicLink): string {
  const page = createElement(CheckoutForm, { token: 'tok_1', link, lang: 'en', onLang: () => {}, onPlaced: () => {}, onDead: () => {} })
  return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: page }))
}

/** The summary's last row: its label and amount. */
function totalRow(html: string): string {
  const at = html.indexOf('border-t border-line pt-3.5')
  return html.slice(at, html.indexOf('</dd>', at))
}

beforeAll(async () => {
  await loadCheckoutCopy('en') // the copy chunk loads lazily; loaded first, the render does not suspend
})

// BUG-1054: before the first quote the summary said "Total ৳13,070", the page's own items + delivery, leaving out a tax
// the workspace adds on top of the prices; once the quote landed the total jumped by the tax
describe('the summary total before a server quote', () => {
  it('shows a dash, not the page’s own sum, while the first quote loads', () => {
    const row = totalRow(render(cartLink()))
    expect(row).toContain(`>${copyEn.total}<`)
    expect(row).toContain('—')
    expect(row).not.toMatch(/13,070/)
  })

  it('labels the page’s own sum as before any added tax when the link cannot be quoted', () => {
    const html = render(cartLink({ quote_error: { code: 'currency_mismatch', message: 'mixed currencies' } }))
    const row = totalRow(html)
    expect(row).toContain(copyEn.totalBeforeTax)
    expect(row).not.toContain(`>${copyEn.total}<`)
    expect(row).toMatch(/13,070/)
  })
})
