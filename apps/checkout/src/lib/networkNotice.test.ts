import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PaymentOption, PublicLink } from '@owletly/sdk/modules/checkout'
import { Shell } from '../components/Shell'
import { CheckoutForm } from '../checkout/CheckoutForm'
import { loadCheckoutCopy } from '../checkout/copy'
import { initialState, submitRequest } from '../checkout/form'
import { NETWORK_NOTICE, NETWORK_NOTICE_VERSION, NOTICE_PRIVACY_URL, noticeParts } from './networkNotice'

// D-1686 (beta plan D1): the shopper fraud-check notice, the EN and BN text of the legal footer draft §3, at the foot of
// every shopper page, and its version sent with the order so shield may share it with the network.

const withProvider = (node: ReturnType<typeof createElement>) => renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: node }))

const cod: PaymentOption = { method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }
const link: PublicLink = {
  link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
  merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '', show_powered_by: false },
  lines: [
    { product_id: 'p-l', name: 'Three-Piece (L)', qty: '1', max_qty: '10', editable: true, currency: 'BDT', unit_price_minor: 325000, list_price_minor: 325000,
      line_total_minor: 325000, available: true, pre_order: false },
  ],
  totals: { currency: 'BDT', item_count: 1, items_minor: 325000, discount_minor: 0 },
  delivery: { currency: 'BDT', inside_dhaka_minor: 7000, outside_dhaka_minor: 13000 },
  districts: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা', division: 'dhaka' }],
  divisions: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা' }],
  payment: { default: 'cod', options: [cod] },
  rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: false, vouchers_enabled: false, min_address_length: 5, min_name_length: 2 },
}

beforeAll(async () => {
  await loadCheckoutCopy('en')
  await loadCheckoutCopy('bn')
})

describe('the notice text', () => {
  it('is the draft’s §3, the shop named wherever {shop} stands, in both languages', () => {
    for (const lang of ['en', 'bn'] as const) {
      const parts = noticeParts(lang, ' Dhaka Threads ')
      expect(parts.filter((p) => p.kind === 'shop').map((p) => p.text)).toEqual(['Dhaka Threads', 'Dhaka Threads', 'Dhaka Threads'])
      expect(parts.map((p) => p.text).join('')).toBe(NETWORK_NOTICE[lang].text.replaceAll('{shop}', 'Dhaka Threads'))
    }
    expect(NETWORK_NOTICE.en.text).toContain('protected (pseudonymised) form')
    expect(NETWORK_NOTICE.bn.text).toContain('সুরক্ষিত (ছদ্মনাম) আকারে')
    // version 2026-12-25 (beta D6) names the checkout page's device code and how long it is kept
    expect(NETWORK_NOTICE.en.text).toContain('a random code that page keeps in your browser to recognise the device')
    expect(NETWORK_NOTICE.en.text).toContain('kept for 30 days')
    // only where the shop turned the device check on (shield.device_reuse): the page sends a code for no other shop
    expect(NETWORK_NOTICE.en.text).toContain('if {shop} has turned on the device check of its Owletly checkout page')
    expect(NETWORK_NOTICE.bn.text).toContain('{shop} তার Owletly চেকআউট পেজে ডিভাইস যাচাই চালু রাখলে')
    expect(NETWORK_NOTICE.bn.text).toContain('৩০ দিন রাখা হয়')
    expect(noticeParts('bn', '')[0]).toEqual({ kind: 'shop', text: 'এই দোকান' })
    expect(NETWORK_NOTICE_VERSION).toMatch(/^[0-9a-z][0-9a-z.-]{0,31}$/)
  })
})

describe('every shopper page shows it', () => {
  const frame = (lang: 'en' | 'bn', poweredBy: boolean) =>
    withProvider(createElement(Shell, { merchant: { name: 'Dhaka Threads', poweredBy }, lang, onLang: () => {}, children: createElement('p', null, 'page') }))

  it('at the foot of the page frame (checkout, advance fee, tracking, try, play), whatever the Powered-by choice', () => {
    for (const poweredBy of [true, false]) {
      const html = frame('en', poweredBy)
      expect(html).toContain(`data-notice-version="${NETWORK_NOTICE_VERSION}"`)
      expect(html).toContain('id="privacy"')
      expect(html).toContain(NETWORK_NOTICE.en.heading)
      expect(html).toContain('<strong class="font-medium text-fg-muted">Dhaka Threads</strong><span> uses Owletly to manage its orders.')
      expect(html).toContain(`href="${NOTICE_PRIVACY_URL}"`)
    }
    const bn = frame('bn', false)
    expect(bn).toContain(NETWORK_NOTICE.bn.heading)
    expect(bn).toContain('অন্য কোনো দোকান আপনার নম্বর, নাম, ঠিকানা বা এই কোড দেখতে পায় না।')
    expect(bn).toContain('lang="bn"')
  })

  it('not before the shop is known (a dead or unknown link collects nothing)', () => {
    const html = withProvider(createElement(Shell, { merchant: null, lang: 'en', onLang: () => {}, children: null }))
    expect(html).not.toContain('id="privacy"')
  })

  it('on the checkout form, in English and Bangla', () => {
    for (const lang of ['en', 'bn'] as const) {
      const html = withProvider(createElement(CheckoutForm, { token: 'tok_1', link, lang, onLang: () => {}, onPlaced: () => {}, onDead: () => {} }))
      expect(html).toContain(NETWORK_NOTICE[lang].heading)
      expect(html).toContain(NETWORK_NOTICE[lang].link)
      expect(html).toContain(`data-notice-version="${NETWORK_NOTICE_VERSION}"`)
    }
  })
})

describe('the order carries the version shown', () => {
  it('sends network_notice_version with every submit, cash on delivery included', () => {
    expect(submitRequest(initialState(link), link).network_notice_version).toBe(NETWORK_NOTICE_VERSION)
  })
})
