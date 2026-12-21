import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PaymentOption, PublicLink, PublicSite } from '@owletly/sdk/modules/checkout'
import ShopFooter, { telHref } from '../components/ShopFooter'
import { PolicyText } from '../components/PolicySheet'
import { SITE, listOf } from '../lib/siteCopy'
import { ConsentBox } from './ConsentBox'
import { consentPolicies, isBangla, needsConsent, paragraphsOf } from './consent'
import { loadCheckoutCopy } from './copy'
import { CheckoutForm } from './CheckoutForm'
import { consentAsked, initialState, submitRequest, validate } from './form'
import { merchantOfLink } from './merchantOf'
import { serverErrors } from './submitErrors'

// BUG-0600 (founders' default for Q73): the shop's own content on its pages, and the UNCHECKED box agreeing to its
// terms, refund and privacy policies before paying online.

const at = '2026-12-19T06:00:00Z'
const site = (over: Partial<PublicSite> = {}): PublicSite => ({
  legal_name: 'Dhaka Threads Ltd',
  address: 'House 12, Road 5, Dhanmondi, Dhaka 1205',
  phone: '+880 1712-345678',
  email: 'shop@dhakathreads.test',
  identity: { type: 'trade_licence', label: 'Trade licence', label_bn: 'ট্রেড লাইসেন্স', number: 'TRAD/DNCC/012345/2024' },
  policies: [
    { kind: 'terms', version: 1, published_at: at },
    { kind: 'refund', version: 2, published_at: at },
    { kind: 'privacy', version: 1, published_at: at },
    { kind: 'delivery', version: 1, published_at: at },
  ],
  consent_policies: ['terms', 'refund', 'privacy'],
  ...over,
})

const cod: PaymentOption = { method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }
const bkash: PaymentOption = { method: 'online:bkash', kind: 'online', label: 'Pay now with bKash', label_bn: 'বিকাশে', provider: 'bkash', channel: 'bkash', mode: 'simulator' }

function cartLink(over: Partial<PublicLink> = {}): PublicLink {
  return {
    link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
    merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '' },
    lines: [
      { product_id: 'p-l', name: 'Three-Piece (L)', qty: '1', max_qty: '10', editable: true, currency: 'BDT', unit_price_minor: 325000, list_price_minor: 325000,
        line_total_minor: 325000, available: true, pre_order: false },
    ],
    totals: { currency: 'BDT', item_count: 1, items_minor: 325000, discount_minor: 0 },
    delivery: { currency: 'BDT', inside_dhaka_minor: 7000, outside_dhaka_minor: 13000 },
    districts: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা', division: 'dhaka' }],
    divisions: [{ id: 'dhaka', name: 'Dhaka', name_bn: 'ঢাকা' }],
    payment: { default: 'online:bkash', options: [cod, bkash] },
    prefill: { name: 'Tanvir Ahmed', phone_masked: '01•••••0004', has_phone: true, address: { line1_hint: 'Road•••', area: 'Gulshan 2', district: 'Dhaka' }, has_address: true },
    rules: { allow_qty_edit: true, max_qty_per_line: 10, require_address_area: false, vouchers_enabled: false, min_address_length: 5, min_name_length: 2 },
    site: site(),
    ...over,
  }
}

const withProvider = (node: ReturnType<typeof createElement>) => renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: node }))

beforeAll(async () => {
  await loadCheckoutCopy('en')
})

describe('which policies the box names', () => {
  it('names the published terms, refund and privacy policies the server lists, and nothing without them', () => {
    expect(consentPolicies(site())).toEqual(['terms', 'refund', 'privacy'])
    expect(consentPolicies(site({ consent_policies: ['refund'] }))).toEqual(['refund'])
    // never a policy the page cannot open
    expect(consentPolicies(site({ policies: [{ kind: 'refund', version: 1, published_at: at }] }))).toEqual(['refund'])
    expect(consentPolicies(undefined)).toEqual([])
    expect(needsConsent(site(), true)).toBe(true)
    expect(needsConsent(site(), false)).toBe(false)
    expect(needsConsent(site({ consent_policies: [] }), true)).toBe(false)
  })
})

describe('the form asks for the box only before paying online', () => {
  it('starts unticked, is required to pay online and is sent with the order', () => {
    const link = cartLink()
    const s = initialState(link)
    expect(s.consent).toBe(false)
    expect(s.payment).toBe('online:bkash')
    expect(consentAsked(s, link)).toBe(true)
    expect(validate(s, link).accept_terms).toEqual({ kind: 'required' })
    expect(submitRequest(s, link).accept_terms).toBeUndefined()
    const ticked = { ...s, consent: true }
    expect(validate(ticked, link).accept_terms).toBeUndefined()
    expect(submitRequest(ticked, link).accept_terms).toBe(true)
  })

  it('is not asked for cash on delivery, a shop without policies or a draft-order link', () => {
    const link = cartLink()
    const codState = { ...initialState(link), payment: 'cod' as const, consent: true }
    expect(consentAsked(codState, link)).toBe(false)
    expect(validate({ ...codState, consent: false }, link).accept_terms).toBeUndefined()
    // ticked, then switched to cash on delivery: the box the shopper no longer sees is not sent
    expect(submitRequest(codState, link).accept_terms).toBeUndefined()
    const bare = cartLink({ site: undefined })
    expect(consentAsked(initialState(bare), bare)).toBe(false)
    const draft = cartLink({ payment: undefined, link: { ...cartLink().link, kind: 'order' } })
    expect(consentAsked({ ...initialState(draft), payment: 'online:bkash' }, draft)).toBe(false)
  })

  it('maps the server field error onto the box', () => {
    expect(serverErrors({ errors: [{ field: 'accept_terms', code: 'required', message: 'tick the box' }] })).toEqual({ accept_terms: { kind: 'required', message: 'tick the box' } })
  })
})

describe('the consent box', () => {
  it('is unchecked, names each published policy and labels the checkbox with the whole sentence', () => {
    const html = withProvider(createElement(ConsentBox, { site: site(), token: 'tok_1', lang: 'en', checked: false, onChange: () => {} }))
    expect(html).toMatch(/<input[^>]*type="checkbox"[^>]*name="accept_terms"/)
    expect(html).not.toMatch(/<input[^>]*\schecked=""/)
    for (const k of ['terms', 'refund', 'privacy'] as const) expect(html).toContain(SITE.en.policyInSentence[k])
    expect(html).not.toContain(SITE.en.policyInSentence.delivery)
    expect(html).toContain(SITE.en.consentBefore)
    const id = /aria-labelledby="([^"]+)"/.exec(html)?.[1]
    expect(id && html.includes(`id="${id}"`)).toBe(true)
    expect(html).not.toMatch(/owletly/i) // shopper copy never names the vendor (D-587)
  })

  it('says why when the shopper tries to pay without it, in Bangla too', () => {
    const html = withProvider(createElement(ConsentBox, { site: site(), token: 'tok_1', lang: 'bn', checked: false, onChange: () => {}, error: 'required' }))
    expect(html).toContain(SITE.bn.consentRequired)
    expect(html).toContain('aria-invalid="true"')
    expect(html).toContain(SITE.bn.consentAfter.trim())
  })

  it('renders nothing when the shop published nothing to agree to', () => {
    expect(withProvider(createElement(ConsentBox, { site: site({ consent_policies: [] }), token: 'tok_1', lang: 'en', checked: false, onChange: () => {} }))).toBe('')
  })

  it('sits under the payment choices of the order form while paying online, not for cash on delivery', () => {
    const page = (link: PublicLink) =>
      withProvider(createElement(CheckoutForm, { token: 'tok_1', link, lang: 'en', onLang: () => {}, onPlaced: () => {}, onDead: () => {} }))
    expect(page(cartLink())).toMatch(/name="accept_terms"/)
    expect(page(cartLink({ payment: { default: 'cod', options: [cod, bkash] } }))).not.toMatch(/name="accept_terms"/)
    expect(page(cartLink({ site: undefined }))).not.toMatch(/name="accept_terms"/)
  })

  it('joins the names in each language', () => {
    expect(listOf(['a', 'b', 'c'], 'en')).toBe('a, b and c')
    expect(listOf(['a', 'b'], 'bn')).toBe('a ও b')
    expect(listOf(['a'], 'en')).toBe('a')
  })
})

describe('the shop footer', () => {
  it('shows the published policies and the seller exactly as the shop entered them', () => {
    const html = withProvider(createElement(ShopFooter, { site: { ...site(), token: 'tok_1' }, lang: 'en' }))
    for (const k of ['terms', 'refund', 'privacy', 'delivery'] as const) expect(html).toContain(SITE.en.policy[k])
    expect(html).toContain('Dhaka Threads Ltd')
    expect(html).toContain('Trade licence')
    expect(html).toContain('TRAD/DNCC/012345/2024')
    expect(html).toContain('House 12, Road 5, Dhanmondi, Dhaka 1205')
    expect(html).toContain('href="tel:+8801712345678"')
    expect(html).toContain('href="mailto:shop@dhakathreads.test"')
    expect(html).not.toMatch(/owletly/i)
  })

  it('shows only what the shop gave', () => {
    const html = withProvider(
      createElement(ShopFooter, { site: { policies: [{ kind: 'refund', version: 1, published_at: at }], consent_policies: ['refund'], token: 'tok_1' }, lang: 'bn' }),
    )
    expect(html).toContain(SITE.bn.policy.refund)
    expect(html).not.toContain(SITE.bn.policy.terms)
    expect(html).not.toContain('<address')
  })

  it('dials a number written in Bengali digits', () => {
    expect(telHref('০১৭১২-৩৪৫৬৭৮')).toBe('tel:01712345678')
    expect(telHref('+880 1712-345678')).toBe('tel:+8801712345678')
  })

  it('travels with the seller of every checkout screen, read with the link’s token', () => {
    expect(merchantOfLink(cartLink(), 'tok_9').site?.token).toBe('tok_9')
    expect(merchantOfLink(cartLink({ site: undefined }), 'tok_9').site).toBeUndefined()
  })
})

describe('a policy as the shop wrote it', () => {
  it('keeps its paragraphs and line breaks and marks Bangla text', () => {
    expect(paragraphsOf('One.\nStill one.\r\n\r\n\nTwo.  \n\n')).toEqual(['One.\nStill one.', 'Two.'])
    const html = renderToStaticMarkup(createElement(PolicyText, { body: 'রিটার্ন: ৭ দিনের মধ্যে।\n\nRefunds in 7 days.' }))
    expect(html).toContain('lang="bn"')
    expect((html.match(/<p /g) ?? []).length).toBe(2)
    expect(isBangla('Refunds in 7 days.')).toBe(false)
  })
})
