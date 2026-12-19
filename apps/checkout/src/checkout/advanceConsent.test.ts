import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient } from '@tanstack/react-query'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { createClient, ProblemError } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PublicLink, PublicSite, PublicStatus } from '@owletly/sdk/modules/checkout'
import { shieldKeys, type AdvanceView } from '@owletly/sdk/modules/shield'
import { SITE } from '../lib/siteCopy'
import { AdvancePay } from './AdvancePay'
import { AdvanceScreen } from './AdvanceScreen'
import { consentVersions, isConsentStale, payAfterConsent } from './consent'
import { loadCheckoutCopy } from './copy'
import { StatusScreen } from './StatusScreen'
import { STATUS_COPY } from './statusCopy'
import { explainSubmitError } from './submitErrors'
import { initialState, submitRequest } from './form'

// BUG-0600 (review): the advance-fee page's consent. The shopper ticks the UNCHECKED box agreeing to the shop's
// published terms, refund and privacy policies; the page records that consent with checkout (the versions it shows)
// BEFORE shield's pay, which refuses without it (422 consent_required). These tests fail if the box goes, if pay runs
// without the tick, or if the consent call is dropped or comes after pay.

const at = '2026-12-19T06:00:00Z'
const site: PublicSite = {
  legal_name: 'Dhaka Threads Ltd',
  policies: [
    { kind: 'terms', version: 3, published_at: at },
    { kind: 'refund', version: 2, published_at: at },
    { kind: 'privacy', version: 1, published_at: at },
    { kind: 'delivery', version: 4, published_at: at },
  ],
  consent_policies: ['terms', 'refund', 'privacy'],
}
const problem = (code: string, status = 409) => new ProblemError({ type: 'about:blank', title: 'Conflict', status, code })

describe('paying the advance after the consent', () => {
  it('names the versions this page shows, never the delivery times', () => {
    expect(consentVersions(site)).toEqual([
      { kind: 'terms', version: 3 },
      { kind: 'refund', version: 2 },
      { kind: 'privacy', version: 1 },
    ])
    expect(consentVersions(undefined)).toEqual([])
  })

  it('pays nothing while the box is unticked', async () => {
    const calls: string[] = []
    const step = await payAfterConsent({ site, ticked: false, record: async () => void calls.push('record'), pay: () => void calls.push('pay') })
    expect(step).toEqual({ kind: 'required' })
    expect(calls).toEqual([])
  })

  it('records the consent first, then pays', async () => {
    const calls: string[] = []
    let sent: unknown
    const step = await payAfterConsent({
      site,
      ticked: true,
      record: async (accepted) => {
        sent = accepted
        await Promise.resolve()
        calls.push('record')
      },
      pay: () => void calls.push('pay'),
    })
    expect(step).toEqual({ kind: 'paying' })
    expect(calls).toEqual(['record', 'pay'])
    expect(sent).toEqual(consentVersions(site))
  })

  it('pays nothing when the consent could not be saved, or the shop changed a policy meanwhile', async () => {
    for (const [err, kind] of [
      [new Error('offline'), 'failed'],
      [problem('policies_changed'), 'changed'],
    ] as const) {
      const calls: string[] = []
      const step = await payAfterConsent({ site, ticked: true, record: () => Promise.reject(err), pay: () => void calls.push('pay') })
      expect(step.kind).toBe(kind)
      expect(calls).toEqual([])
    }
  })

  it('pays at once where the shop published nothing to agree to', async () => {
    const calls: string[] = []
    for (const s of [undefined, { ...site, consent_policies: [] }]) {
      await payAfterConsent({ site: s, ticked: false, record: async () => void calls.push('record'), pay: () => void calls.push('pay') })
    }
    expect(calls).toEqual(['pay', 'pay'])
  })

  it('asks again when checkout or shield says the agreement no longer covers what is published', () => {
    expect(isConsentStale(problem('policies_changed'))).toBe(true)
    expect(isConsentStale(problem('consent_required', 422))).toBe(true)
    expect(isConsentStale(problem('payment_closed'))).toBe(false)
    expect(isConsentStale(new Error('x'))).toBe(false)
  })
})

describe('the order form sends what the page showed', () => {
  const link = {
    link: { purpose: 'checkout', kind: 'cart', state: 'open', channel: 'whatsapp', expires_at: '2026-12-27T06:03:26Z', expires_in_seconds: 1000 },
    merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '' },
    lines: [],
    payment: {
      default: 'online:bkash',
      options: [{ method: 'online:bkash', kind: 'online', label: 'Pay now with bKash', label_bn: 'বিকাশে', provider: 'bkash', channel: 'bkash', mode: 'simulator' }],
    },
    site,
  } as unknown as PublicLink

  it('names the versions it shows with the ticked box', () => {
    const req = submitRequest({ ...initialState(link), consent: true }, link)
    expect(req.accept_terms).toBe(true)
    expect(req.accepted_policies).toEqual(consentVersions(site))
  })

  it('unticks the box and asks again when the shop changed a policy meanwhile', async () => {
    const copy = await loadCheckoutCopy('en')
    const why = explainSubmitError(problem('policies_changed'), copy)
    expect(why).toMatchObject({ kind: 'consent', errors: { accept_terms: { kind: 'changed' } } })
  })
})

describe('the box on the advance-fee pages', () => {
  const view: AdvanceView = {
    order_number: 'SO-2026-000123',
    amount_minor: 12000,
    currency: 'BDT',
    status: 'awaiting_payment',
    providers: ['bkash'],
    provider: 'bkash',
    expires_at: '2026-12-21T08:00:00Z',
    merchant: 'Dhaka Threads',
    message: '',
    rail: 'payments',
    country: 'BD',
    disclosures: [],
  } as AdvanceView

  function render(node: ReturnType<typeof createElement>, token = 'ADVtoken_1'): string {
    const qc = new QueryClient()
    qc.setQueryData(shieldKeys.advance(token), view)
    return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), queryClient: qc, children: node }))
  }
  const box = /<input[^>]*type="checkbox"[^>]*name="accept_terms"/

  beforeAll(async () => {
    vi.stubGlobal('window', { location: { search: '', pathname: '/o/ADVtoken_1', href: 'https://pay.owletly.test/o/ADVtoken_1' } })
    await loadCheckoutCopy('en')
  })
  afterAll(() => vi.unstubAllGlobals())

  it('shows the unticked box above the pay buttons when the shop published policies', () => {
    const html = render(createElement(AdvancePay, { token: 'ADVtoken_1', amountMinor: 12000, lang: 'en', site }))
    expect(html).toMatch(box)
    expect(html).not.toMatch(/name="accept_terms"[^>]*\schecked=""/)
    expect(html.search(box)).toBeLessThan(html.indexOf(STATUS_COPY.en.payWith('bKash')))
    for (const k of ['terms', 'refund', 'privacy'] as const) expect(html).toContain(SITE.en.policyInSentence[k])
    // without policies there is nothing to agree to
    expect(render(createElement(AdvancePay, { token: 'ADVtoken_1', amountMinor: 12000, lang: 'en' }))).not.toMatch(box)
  })

  it('is on the advance link’s own page', () => {
    const link = {
      link: { purpose: 'advance_fee', kind: 'advance', state: 'open', expires_at: '2026-12-21T08:00:00Z', expires_in_seconds: 1000 },
      merchant: { name: 'Dhaka Threads', initials: 'DT', logo_color: '' },
      advance: { amount_minor: 12000, currency: 'BDT', methods: ['bkash'] },
      site,
    } as unknown as PublicLink
    const html = render(createElement(AdvanceScreen, { token: 'ADVtoken_1', link, merchant: { name: 'Dhaka Threads' }, lang: 'en', onLang: () => {} }))
    expect(html).toMatch(box)
  })

  it('is on the order status page’s advance block, read with the advance link', () => {
    const status = {
      order_number: 'SO-2026-000123',
      status: 'advance_required',
      stage: 'awaiting_payment',
      next_action: { type: 'pay_advance', payment_url: 'https://pay.owletly.test/o/ADVtoken_1', amount_minor: 12000, currency: 'BDT' },
      poll_after_seconds: 5,
      payment_method: 'cod',
      totals: { currency: 'BDT', item_count: 1, items_minor: 130000, discount_minor: 0, delivery_minor: 7000, total_minor: 137000, paid_minor: 0, due_minor: 137000 },
      lines: [],
      placed_at: at,
      updated_at: at,
    } as unknown as PublicStatus
    const merchant = { name: 'Dhaka Threads', site: { ...site, token: 'STATUStoken_1' } }
    const html = render(createElement(StatusScreen, { token: 'STATUStoken_1', merchant, lang: 'en', onLang: () => {}, initial: status }))
    expect(html).toMatch(box)
    expect(html).toContain(STATUS_COPY.en.payWith('bKash'))
  })
})
