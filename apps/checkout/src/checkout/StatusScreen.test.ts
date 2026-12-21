import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { NextAction, PublicOrderTotals, PublicStatus } from '@owletly/sdk/modules/checkout'
import { loadCheckoutCopy } from './copy'
import { StatusScreen } from './StatusScreen'
import { STATUS_COPY } from './statusCopy'

const t = STATUS_COPY.en

const status = (next_action: NextAction, totals: Partial<PublicOrderTotals> = {}): PublicStatus => ({
  order_number: 'SO-2026-000123',
  status: 'advance_required',
  stage: 'awaiting_payment',
  next_action,
  poll_after_seconds: 5,
  payment_method: 'cod',
  totals: {
    currency: 'BDT',
    item_count: 1,
    items_minor: 130000,
    discount_minor: 0,
    tax_minor: 16957,
    tax_included: true,
    tax_label: 'VAT',
    delivery_minor: 7000,
    total_minor: 137000,
    paid_minor: 0,
    due_minor: 137000,
    ...totals,
  },
  lines: [{ product_id: 'p1', name: 'Three-Piece', qty: '1', unit_price_minor: 130000, line_total_minor: 130000 }],
  placed_at: '2026-12-13T08:00:00Z',
  updated_at: '2026-12-13T08:00:00Z',
})

/** The screen's first render, as the shopper's browser gets it (no effect runs, no request is sent). */
function render(s: PublicStatus): string {
  const page = createElement(StatusScreen, { token: 'tok_1', merchant: { name: 'Dhaka Threads' }, lang: 'en', onLang: () => {}, initial: s })
  return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: page }))
}

beforeAll(async () => {
  // the screen reads its return markers from the address bar while rendering
  vi.stubGlobal('window', { location: { search: '', href: 'https://shop.example.test/o/tok_1' } })
  await loadCheckoutCopy('en') // the copy chunk loads lazily; loaded first, the render does not suspend
})
afterAll(() => vi.unstubAllGlobals())

// BUG-0563: pay_advance without a link (shield still issuing it) told the shopper the request had expired
describe('the advance fee on the status screen', () => {
  it('waits for the payment link while shield issues it', () => {
    const html = render(status({ type: 'pay_advance' }))
    expect(html).toContain(t.payPreparing)
    expect(html).toContain(t.payTitle)
    expect(html).not.toContain(t.payExpired)
  })
  it('says the request expired only when every link lapsed', () => {
    const html = render(status({ type: 'advance_expired' }))
    expect(html).toContain(t.payExpiredTitle)
    expect(html).toContain(t.payExpired)
    expect(html).not.toContain(t.payPreparing)
  })
})

// BUG-0549: the tax line follows totals.tax_label instead of a fixed "VAT"
describe('the tax line on the status screen', () => {
  it('names the workspace’s tax, and none where no tax is computed', () => {
    expect(render(status({ type: 'none' }, { tax_label: 'GST' }))).toContain('Prices include GST.')
    const none = render(status({ type: 'none' }, { tax_label: '', tax_minor: 0 }))
    expect(none).not.toContain('Prices include')
  })
})
