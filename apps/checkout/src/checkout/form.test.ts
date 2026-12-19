import { describe, expect, it } from 'vitest'
import type { PublicLink } from '@owletly/sdk/modules/checkout'
import {
  choiceLine,
  clampQty,
  districtIdFor,
  effectiveDistrict,
  groupCode,
  initialState,
  localDelivery,
  localItems,
  normalizeBdMobile,
  preQuoteTotal,
  quoteRequest,
  requestLines,
  shopperOptions,
  submitRequest,
  taxShown,
  validate,
} from './form'
import copyEn from './copy.en'
import copyBn from './copy.bn'
import { paymentReturn, pollDelay, progressOf } from './status'
import { serverErrors, serverFieldKey } from './submitErrors'

/** Shaped like GET /public/v1/checkout/links/{token} for the seeded Dhaka Threads cart link. */
function cartLink(over: Partial<PublicLink> = {}): PublicLink {
  return {
    link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
    merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '#F26B0F' },
    lines: [
      {
        product_id: 'p-l', sku: 'DT-3PC-002-L', name: 'Three-Piece (L)', name_bn: 'থ্রি-পিস (L)', qty: '3', max_qty: '10', editable: true, currency: 'BDT',
        unit_price_minor: 325000, list_price_minor: 325000, line_total_minor: 975000, available: true, pre_order: false,
      },
      {
        product_id: 'p-m', name: 'Three-Piece (M)', qty: '1', max_qty: '10', editable: true, currency: 'BDT',
        unit_price_minor: 325000, list_price_minor: 325000, line_total_minor: 325000, available: true, pre_order: false,
      },
    ],
    totals: { currency: 'BDT', item_count: 4, items_minor: 1300000, discount_minor: 0 },
    delivery: { currency: 'BDT', inside_dhaka_minor: 7000, outside_dhaka_minor: 13000 },
    districts: [
      { id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা', division: 'dhaka' },
      { id: 'sylhet', name: 'Sylhet', name_bn: 'সিলেট', division: 'sylhet' },
      { id: 'cox-s-bazar', name: "Cox's Bazar", name_bn: 'কক্সবাজার', division: 'chattogram' },
    ],
    divisions: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা' }],
    payment: { default: 'cod', options: [{ method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }] },
    prefill: { name: 'Tanvir Ahmed', phone_masked: '01•••••0004', has_phone: true, address: { line1_hint: 'Road•••', area: 'Gulshan 2', district: 'Dhaka' }, has_address: true },
    rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: true, vouchers_enabled: true, min_address_length: 5, min_name_length: 2 },
    ...over,
  }
}

describe('normalizeBdMobile', () => {
  it.each([
    ['01712345678', '01712345678'],
    ['+880 1712-345678', '01712345678'],
    ['8801912345678', '01912345678'],
    ['(017) 1234.5678', '01712345678'],
    ['১৭১২৩৪৫৬৭৮', '01712345678'],
    ['০১৭১২৩৪৫৬৭৮', '01712345678'],
  ])('%s → %s', (raw, want) => expect(normalizeBdMobile(raw)).toBe(want))
  it.each(['0171234567', '01212345678', '1712345', 'abc', ''])('rejects %s', (raw) => expect(normalizeBdMobile(raw)).toBeNull())
})

describe('districts', () => {
  const link = cartLink()
  it('resolves ids, English and Bengali names', () => {
    expect(districtIdFor('Dhaka', link.districts)).toBe('dhaka')
    expect(districtIdFor('sylhet', link.districts)).toBe('sylhet')
    expect(districtIdFor('কক্সবাজার', link.districts)).toBe('cox-s-bazar')
    expect(districtIdFor('Atlantis', link.districts)).toBe('')
  })
  it('prices delivery inside / outside Dhaka from the page zones', () => {
    expect(localDelivery(link, 'dhaka')).toBe(7000)
    expect(localDelivery(link, 'sylhet')).toBe(13000)
    expect(localDelivery(link, '')).toBeNull()
  })
})

describe('payment choices for shoppers (founders 2026-12-07: Nagad pays Owletly’s own subscriptions only)', () => {
  const nagad = { method: 'online:nagad', kind: 'online', label: 'Nagad', label_bn: 'নগদ', provider: 'nagad', channel: 'nagad' } as never
  const bkash = { method: 'online:bkash', kind: 'online', label: 'bKash', label_bn: 'বিকাশ', provider: 'bkash', channel: 'bkash' } as never
  const cod = { method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' } as never

  it('never shows Nagad, even when a stale setting or an old server offers it', () => {
    expect(shopperOptions([cod, nagad, bkash])).toEqual([cod, bkash])
    expect(shopperOptions([{ method: 'nagad', kind: 'advance', label: 'x', label_bn: 'x' } as never])).toEqual([])
    expect(shopperOptions(undefined)).toEqual([])
  })

  it('never preselects a choice the shopper cannot see', () => {
    expect(initialState(cartLink({ payment: { default: 'online:nagad' as never, options: [nagad, bkash, cod] } })).payment).toBe('online:bkash')
    expect(initialState(cartLink({ payment: { default: 'cod', options: [nagad, cod] } })).payment).toBe('cod')
    expect(initialState(cartLink({ payment: { default: 'online:nagad' as never, options: [nagad] } })).payment).toBe('cod')
  })
})

describe('initial state and requests', () => {
  it('keeps the saved address and phone by default and prefills the name', () => {
    const link = cartLink()
    const s = initialState(link)
    expect(s.addressMode).toBe('saved')
    expect(s.name).toBe('Tanvir Ahmed')
    expect(s.district).toBe('dhaka')
    expect(effectiveDistrict(s, link)).toBe('dhaka')
    expect(validate(s, link)).toEqual({})
    const req = submitRequest(s, link)
    expect(req.address).toBeUndefined() // blank line1 + district = keep the address on file
    expect(req.phone).toBeUndefined() // blank = keep the number on file
    expect(req.lines).toEqual([
      { product_id: 'p-l', qty: '3', expected_unit_price_minor: 325000 },
      { product_id: 'p-m', qty: '1', expected_unit_price_minor: 325000 },
    ])
  })

  it('sends a new address with district id and normalised phone', () => {
    const link = cartLink()
    const s = { ...initialState(link), addressMode: 'new' as const, district: 'sylhet', area: 'Zindabazar', line1: 'House 4, Road 2', phone: '+880 1712-345678' }
    expect(validate(s, link)).toEqual({})
    const req = submitRequest(s, link)
    expect(req.address).toEqual({ line1: 'House 4, Road 2', area: 'Zindabazar', district: 'sylhet' })
    expect(req.phone).toBe('01712345678')
    expect(quoteRequest(s, link).address).toEqual({ district: 'sylhet' })
  })

  it('leaves removed lines out and edits quantities', () => {
    const link = cartLink()
    const s = initialState(link)
    s.lines = [
      { ...s.lines[0]!, qty: 2 },
      { ...s.lines[1]!, removed: true },
    ]
    expect(requestLines(s, link)).toEqual([{ product_id: 'p-l', qty: '2', expected_unit_price_minor: 325000 }])
    expect(localItems(s, link)).toEqual({ itemsMinor: 650000, itemCount: 2 })
  })

  it('omits lines on a fixed cart (live lock, draft order)', () => {
    const link = cartLink({ rules: { ...cartLink().rules!, allow_qty_edit: false } })
    expect(requestLines(initialState(link), link)).toBeUndefined()
  })

  it('sends the chosen variant instead of the template line, without a price expectation', () => {
    const base = cartLink()
    const link = cartLink({ lines: [{ ...base.lines![0]!, variant_required: true, variants: [{ product_id: 'v-red', sku: 'R', name: 'Red', available: true }] }] })
    const s = initialState(link)
    expect(validate(s, link)['variant:p-l']).toEqual({ kind: 'required' })
    s.lines[0]!.variantId = 'v-red'
    expect(requestLines(s, link)).toEqual([{ product_id: 'v-red', qty: '3' }])
  })
})

describe('validate', () => {
  it('flags every missing field of a new address', () => {
    const link = cartLink({ prefill: { has_phone: false, has_address: false } })
    const s = { ...initialState(link), name: 'A' }
    expect(validate(s, link)).toEqual({ name: { kind: 'required' }, phone: { kind: 'required' }, line1: { kind: 'required' }, district: { kind: 'required' }, area: { kind: 'required' } })
  })
  it('rejects a malformed phone even when one is on file', () => {
    const link = cartLink()
    expect(validate({ ...initialState(link), phone: '12345' }, link).phone).toEqual({ kind: 'invalid' })
  })
  it('asks for the area on a saved address only when the shop requires it and none is on file', () => {
    const link = cartLink({ prefill: { has_phone: true, has_address: true, address: { district: 'Dhaka' } } })
    const s = { ...initialState(link), area: '' }
    expect(validate(s, link).area).toEqual({ kind: 'required' })
  })
})

describe('server field errors', () => {
  it('maps dotted and bracketed paths onto fields', () => {
    expect(serverFieldKey('address.line1')).toBe('line1')
    expect(serverFieldKey('address.district')).toBe('district')
    expect(serverFieldKey('lines[0].qty')).toBe('lines')
    expect(serverFieldKey('lines.1.product_id')).toBe('lines')
    expect(serverFieldKey('payment_method')).toBe('payment')
    expect(serverFieldKey('nonsense')).toBeNull()
  })
  it('turns problem errors into form issues with copy kinds', () => {
    const errs = serverErrors({
      errors: [
        { field: 'phone', code: 'invalid_phone', message: 'enter a Bangladesh mobile number like 01712345678' },
        { field: 'address.district', code: 'unknown_district', message: 'choose your district' },
        { field: 'mystery', code: 'x', message: 'odd' },
      ],
    })
    expect(errs.phone).toEqual({ kind: 'invalid', message: 'enter a Bangladesh mobile number like 01712345678' })
    expect(errs.district?.kind).toBe('required')
    expect(errs.lines).toEqual({ kind: 'x', message: 'odd' })
  })
})

describe('misc', () => {
  it('clamps quantities and groups codes', () => {
    expect(clampQty(0, 3)).toBe(1)
    expect(clampQty(9, 3)).toBe(3)
    expect(clampQty(2.6, 10)).toBe(3)
    expect(groupCode('k7m2 9qxt')).toBe('K7M2-9QXT')
  })
})

describe('order status', () => {
  it('maps stages onto the four steps', () => {
    expect(progressOf('verifying')).toEqual({ done: 1, current: 1, off: false })
    expect(progressOf('awaiting_payment').current).toBe(1)
    expect(progressOf('shipped')).toEqual({ done: 3, current: 3, off: false })
    expect(progressOf('delivered')).toEqual({ done: 4, current: null, off: false })
    expect(progressOf('cancelled').off).toBe(true)
  })
  it('polls on the server cadence and stops at 0', () => {
    expect(pollDelay({ poll_after_seconds: 10 })).toBe(10_000)
    expect(pollDelay({ poll_after_seconds: 1 })).toBe(3_000)
    expect(pollDelay({ poll_after_seconds: 0 })).toBe(false)
    expect(pollDelay(undefined)).toBe(5_000)
  })
  it('reads shield return markers', () => {
    expect(paymentReturn('?payment=paid')).toBe('paid')
    expect(paymentReturn('?payment=weird')).toBeNull()
    expect(paymentReturn('')).toBeNull()
  })
})

describe('the line under a payment choice', () => {
  const text = { cod: 'COD text', advance: 'Advance text', online: { bkash: 'bKash text', card: 'Card text', other: 'Other text' } }
  const sslcommerz = {
    kind: 'online' as const,
    channel: 'card',
    note: 'You pay the shop directly on SSLCommerz’s secure page. Your card details never reach Owletly.',
    note_bn: 'আপনি SSLCommerz-এর নিরাপদ পেজে সরাসরি দোকানকে পেমেন্ট করবেন।',
  }
  it('uses the server’s note on who is paid for the card contingency, in the page’s language', () => {
    expect(choiceLine(sslcommerz, 'en', text)).toBe(sslcommerz.note)
    expect(choiceLine(sslcommerz, 'bn', text)).toBe(sslcommerz.note_bn)
    expect(choiceLine({ ...sslcommerz, note_bn: '' }, 'bn', text)).toBe(sslcommerz.note)
  })
  it('falls back to the method’s own line', () => {
    expect(choiceLine({ kind: 'online', channel: 'bkash' }, 'en', text)).toBe('bKash text')
    expect(choiceLine({ kind: 'online', channel: 'card', note: ' ' }, 'en', text)).toBe('Card text')
    expect(choiceLine({ kind: 'online', channel: 'qr' }, 'en', text)).toBe('Other text')
    expect(choiceLine({ kind: 'cod' }, 'en', text)).toBe('COD text')
    expect(choiceLine({ kind: 'advance', channel: 'bkash' }, 'en', text)).toBe('Advance text')
  })
})

// BUG-0549: the page printed a fixed "Prices include VAT." (an Australian shopper saw VAT, a shopper in a country with no
// regime saw a tax line although none was computed); the line now follows the server's totals.tax_label
describe('the tax line', () => {
  const totals = { tax_minor: 16957, tax_included: true, tax_label: 'GST' }
  it('names the tax the server sends, in English and Bengali', () => {
    const gst = taxShown(totals)!
    expect(gst).toEqual({ label: 'GST', minor: 16957, included: true })
    expect(copyEn.taxIncluded(gst.label)).toBe('Prices include GST.')
    expect(copyBn.taxIncluded('VAT')).toBe('দামের মধ্যে ভ্যাট ধরা আছে।')
    expect(copyBn.taxIncluded('GST')).toBe('দামের মধ্যে জিএসটি ধরা আছে।')
    expect(copyEn.taxIncluded('VAT')).not.toBe(copyEn.taxIncluded('GST'))
  })
  it('says nothing where no tax is computed or the tax has no name', () => {
    expect(taxShown({ ...totals, tax_label: '' })).toBeNull()
    expect(taxShown({ ...totals, tax_label: '  ' })).toBeNull()
    expect(taxShown({ ...totals, tax_minor: 0 })).toBeNull() // e.g. a Bangladeshi seller not registered for VAT
    expect(taxShown({ tax_minor: 500 })).toBeNull() // totals from a server that predates the label
    expect(taxShown(undefined)).toBeNull()
  })
  it('gives a tax added on top of the prices its own line, so the total adds up', () => {
    expect(taxShown({ tax_minor: 1500, tax_included: false, tax_label: 'VAT' })).toEqual({ label: 'VAT', minor: 1500, included: false })
    expect(copyEn.taxLine('VAT')).toBe('VAT')
    expect(copyBn.taxLine('VAT')).toBe('ভ্যাট')
    const unnamed = taxShown({ tax_minor: 1500, tax_included: false, tax_label: '' })!
    expect(copyEn.taxLine(unnamed.label)).toBe('Tax')
    expect(copyBn.taxLine(unnamed.label)).toBe('কর')
  })
})

// BUG-1054: before the first quote (or with quoting off) the summary called the page's own items − discount + delivery
// the "Total", leaving out a tax added on top of the prices; only the server's quote knows the tax
describe('the total before a server quote', () => {
  it('shows the server total once quoted, a dash while the first quote loads, and a labelled subtotal without one', () => {
    expect(preQuoteTotal(true, false)).toBe('quoted')
    expect(preQuoteTotal(true, true)).toBe('quoted') // a later failure keeps the last quote on screen
    expect(preQuoteTotal(false, false)).toBe('pending')
    expect(preQuoteTotal(false, true)).toBe('partial') // link.quote_error, or the quote failed
  })
  it('never calls the page’s own sum the total, in English or Bengali', () => {
    expect(copyEn.totalBeforeTax).toBe('Subtotal, before any added tax')
    expect(copyEn.totalBeforeTax).not.toBe(copyEn.total)
    expect(copyBn.totalBeforeTax).toMatch(/কর/)
    expect(copyBn.totalBeforeTax).not.toBe(copyBn.total)
  })
})
