import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PublicLink } from '@owletly/sdk/modules/checkout'
import { loadCheckoutCopy } from './copy'
import copyEn from './copy.en'
import { CheckoutForm } from './CheckoutForm'
import { initialState } from './form'
import { DeliveryChoice, IntlAddressFields } from './IntlAddress'

/**
 * BUG-0490: what an Australian shopper's page renders (static markup, as the browser first gets it): the international
 * address with Australia's labels and states, an optional phone, the shop's flat-rate shipping or pickup — and none of
 * Bangladesh's district picker, mobile-number hint or Dhaka zones.
 */
function auLink(over: Partial<PublicLink> = {}): PublicLink {
  return {
    link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'web', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
    merchant: { name: 'Bondi Knits', initials: 'BK', logo_color: '' },
    lines: [
      {
        product_id: 'p-tee', name: 'Merino Tee', qty: '1', max_qty: '10', editable: true, currency: 'AUD',
        unit_price_minor: 4500, list_price_minor: 4500, line_total_minor: 4500, available: true, pre_order: false,
      },
    ],
    totals: { currency: 'AUD', item_count: 1, items_minor: 4500, discount_minor: 0 },
    address_form: {
      model: 'international',
      country: 'AU',
      phone_required: false,
      countries: [
        {
          country: 'AU', known: true, city_label: 'Suburb / town', region_label: 'State / territory', region_required: true,
          regions: [{ code: 'NSW', name: 'New South Wales' }, { code: 'VIC', name: 'Victoria' }],
          postcode_label: 'Postcode', postcode_pattern: '^[0-9]{4}$', postcode_required: true, postcode_example: '2000', calling_code: '61',
        },
        { country: 'NZ', known: false, city_label: 'City', region_label: 'State / province / region', region_required: false, postcode_label: 'Postcode / ZIP', postcode_required: false },
      ],
    },
    shipping: { currency: 'AUD', ship_minor: 995, free_over_minor: 20000, pickup: true, pickup_instructions: 'Shop 3, 10 King St' },
    payment: { default: 'cod', options: [{ method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: '' }] },
    prefill: { has_phone: false, has_address: false },
    rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: true, vouchers_enabled: false, min_address_length: 5, min_name_length: 2 },
    ...over,
  }
}

const set = () => {}

beforeAll(async () => {
  await loadCheckoutCopy('en') // the copy chunk loads lazily; loaded first, the render does not suspend
})

describe('the international form (BUG-0490)', () => {
  it('the page has no district picker, Dhaka zones or required Bangladeshi mobile', () => {
    const page = createElement(CheckoutForm, { token: 'tok_1', link: auLink(), lang: 'en', onLang: () => {}, onPlaced: () => {}, onDead: () => {} })
    const html = renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: page }))
    expect(html).not.toContain('name="district"')
    expect(html).not.toContain('01XXXXXXXXX')
    expect(html).toContain(copyEn.intl.phone)
    expect(html).toContain(copyEn.intl.phonePlaceholder)
    expect(html).not.toMatch(/name="phone"[^>]*required/)
    expect(html).toContain(copyEn.intl.title)
  })

  it("labels the address with the country's rules and offers its states", () => {
    const link = auLink()
    const html = renderToStaticMarkup(createElement(IntlAddressFields, { t: copyEn, lang: 'en', link, state: initialState(link), set, errors: {} }))
    for (const label of ['Suburb / town', 'State / territory', 'Postcode', copyEn.intl.line1, copyEn.intl.country]) expect(html).toContain(label)
    expect(html).toContain('value="NSW"')
    expect(html).toContain('New South Wales')
    expect(html).toContain('Australia')
    expect(html).toContain('New Zealand')
    expect(html).toContain('inputMode="numeric"')
    expect(html).toContain('autoComplete="postal-code"')
    // pickup: no address at all
    const pick = renderToStaticMarkup(createElement(IntlAddressFields, { t: copyEn, lang: 'en', link, state: { ...initialState(link), delivery: 'pickup' }, set, errors: {} }))
    expect(pick).toBe('')
  })

  it('offers the flat rate or free pickup; a pickup draft says so', () => {
    const link = auLink()
    const html = renderToStaticMarkup(createElement(DeliveryChoice, { t: copyEn, lang: 'en', link, value: 'ship', set, errors: {} }))
    expect(html).toContain(copyEn.intl.ship)
    expect(html).toContain(copyEn.intl.pickup)
    expect(html).toContain('9.95')
    expect(html).toContain('Shop 3, 10 King St')
    expect(html).toContain('200')
    const draft = auLink({ shipping: { ...link.shipping!, method: 'pickup' } })
    const fixed = renderToStaticMarkup(createElement(DeliveryChoice, { t: copyEn, lang: 'en', link: draft, value: 'pickup', set, errors: {} }))
    expect(fixed).toContain('Shop 3, 10 King St')
    expect(fixed).not.toContain('type="radio"')
  })
})
