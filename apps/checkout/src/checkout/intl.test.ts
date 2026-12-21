import { describe, expect, it } from 'vitest'
import type { PublicLink } from '@owletly/sdk/modules/checkout'
import copyEn from './copy.en'
import copyBn from './copy.bn'
import { initialState, localDelivery, quoteRequest, submitRequest, validate, type FormState } from './form'
import { countryName, intlIssueText, isInternational, statusDeliveryLabel } from './intl'
import { serverErrors } from './submitErrors'

/**
 * BUG-0490: an Australian workspace's page (GET /public/v1/checkout/links/{token}): the international address with
 * Australia's rules and New Zealand shipped to, the shop's flat-rate shipping and pickup, no districts or Dhaka zones.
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
    payment: { default: 'online:stripe', options: [{ method: 'online:stripe', kind: 'online', label: 'Pay now by card', label_bn: '', provider: 'stripe', channel: 'card' }] },
    prefill: { has_phone: false, has_address: false },
    rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: true, vouchers_enabled: false, min_address_length: 5, min_name_length: 2 },
    ...over,
  }
}

function filled(link: PublicLink, over: Partial<FormState> = {}): FormState {
  return { ...initialState(link), name: 'Olivia Brown', line1: '1 George Street', city: 'Sydney', region: 'NSW', postcode: '2000', ...over }
}

describe('international checkout (BUG-0490)', () => {
  const link = auLink()

  it('opens on the workspace country, shipping, no district', () => {
    expect(isInternational(link)).toBe(true)
    const s = initialState(link)
    expect(s.country).toBe('AU')
    expect(s.delivery).toBe('ship')
    expect(s.district).toBe('')
    // a draft-order link keeps its method
    expect(initialState(auLink({ shipping: { ...link.shipping!, method: 'pickup' } })).delivery).toBe('pickup')
    expect(isInternational({ address_form: { model: 'bd_district', country: 'BD', phone_required: true } })).toBe(false)
    expect(isInternational({})).toBe(false) // an older server: Bangladesh
  })

  it('quotes the delivery method, never an address', () => {
    const q = quoteRequest(filled(link, { district: 'dhaka' }), link)
    expect(q.address).toBeUndefined()
    expect(q.delivery_method).toBe('ship')
    expect(quoteRequest(filled(link, { delivery: 'pickup' }), link).delivery_method).toBe('pickup')
  })

  it('submits the international address and the phone as typed', () => {
    const req = submitRequest(filled(link, { phone: ' 0412 345 678 ', line2: ' Level 3 ', postcode: '2000' }), link)
    expect(req.address).toEqual({ country: 'AU', line1: '1 George Street', line2: 'Level 3', city: 'Sydney', region: 'NSW', post_code: '2000' })
    expect(req.phone).toBe('0412 345 678')
    expect(req.delivery_method).toBe('ship')
    // pickup sends no address
    const pick = submitRequest(filled(link, { delivery: 'pickup' }), link)
    expect(pick.address).toBeUndefined()
    expect(pick.delivery_method).toBe('pickup')
  })

  it("checks Australia's rules; the phone is optional; pickup asks for no address", () => {
    expect(validate(filled(link), link)).toEqual({})
    expect(validate(filled(link, { postcode: '200' }), link).post_code?.kind).toBe('invalid_postcode')
    expect(validate(filled(link, { region: '' }), link).region?.kind).toBe('required')
    expect(validate(filled(link, { region: 'Dhaka' }), link).region?.kind).toBe('unknown_region')
    expect(validate(filled(link, { region: 'victoria' }), link).region).toBeUndefined()
    expect(validate(filled(link, { city: '' }), link).city?.kind).toBe('required')
    expect(validate(filled(link, { line1: '1' }), link).line1?.kind).toBe('required_intl')
    expect(validate(filled(link, { country: 'US' }), link).country?.kind).toBe('not_shipped')
    expect(validate(filled(link, { phone: 'call me' }), link).phone?.kind).toBe('invalid_intl')
    expect(validate(filled(link, { phone: '+61 412 345 678' }), link).phone).toBeUndefined()
    // New Zealand: no known rules, region and postcode optional
    expect(validate(filled(link, { country: 'NZ', region: '', postcode: '' }), link)).toEqual({})
    // pickup: name only
    expect(validate(filled(link, { delivery: 'pickup', line1: '', city: '', region: '', postcode: '' }), link)).toEqual({})
    // no Bangladeshi rules: no district, no area even though the store setting asks for it
    const e = validate(filled(link), link)
    expect(e.district).toBeUndefined()
    expect(e.area).toBeUndefined()
  })

  it('shows the flat rate or free pickup before the quote lands', () => {
    expect(localDelivery(link, '', 'ship')).toBe(995)
    expect(localDelivery(link, '', 'pickup')).toBe(0)
    expect(localDelivery(auLink({ shipping: undefined }), '', 'ship')).toBeNull()
  })

  it('maps server field errors and gives them international copy', () => {
    const errs = serverErrors({
      errors: [
        { field: 'address.city', code: 'required', message: 'enter your suburb / town' },
        { field: 'address.region', code: 'unknown_region', message: '' },
        { field: 'address.post_code', code: 'invalid_postcode', message: 'enter a 4-digit postcode' },
        { field: 'address.country', code: 'not_shipped', message: '' },
        { field: 'delivery_method', code: 'not_available', message: '' },
        { field: 'phone', code: 'invalid_phone', message: '' },
      ],
    })
    expect(Object.keys(errs).sort()).toEqual(['city', 'country', 'delivery', 'phone', 'post_code', 'region'])
    for (const t of [copyEn, copyBn]) {
      expect(intlIssueText(t, 'post_code', errs.post_code)).toBe(t.intl.err.post_code?.invalid_postcode)
      expect(intlIssueText(t, 'country', errs.country)).toBe(t.intl.err.country?.not_shipped)
      expect(intlIssueText(t, 'delivery', errs.delivery)).toBe(t.intl.err.delivery?.required)
      expect(intlIssueText(t, 'phone', errs.phone)).toBe(t.intl.err.phone?.invalid)
      expect(intlIssueText(t, 'name', { kind: 'required' })).toBeUndefined() // the page's usual copy
    }
  })

  it('names the delivery on the status page', () => {
    expect(statusDeliveryLabel({ delivery_method: 'pickup' }, copyEn, 'en')).toBe('Pickup')
    expect(statusDeliveryLabel({ delivery_method: 'ship', delivery_city: 'Sydney' }, copyEn, 'en')).toBe('Delivery to Sydney')
    expect(statusDeliveryLabel({ delivery_district: 'Dhaka' }, copyEn, 'en')).toBe('Delivery to Dhaka')
    expect(statusDeliveryLabel({ delivery_district: 'Dhaka' }, copyBn, 'bn')).toBe(copyBn.deliveryLine)
  })

  it('names countries in the shopper language', () => {
    expect(countryName('AU', 'en')).toBe('Australia')
    expect(countryName('ZZ-not-a-code', 'en')).toBe('ZZ-not-a-code')
  })
})
