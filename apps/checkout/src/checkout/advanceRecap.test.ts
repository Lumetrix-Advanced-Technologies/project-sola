import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient } from '@tanstack/react-query'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { createClient, ProblemError } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import { shieldKeys, type AdvanceView } from '@owletly/sdk/modules/shield'
import { payRefusalOf } from './advance'
import { AdvancePay } from './AdvancePay'
import { paymentReturn } from './status'
import { STATUS_COPY } from './statusCopy'

// BUG-1011: a link sent before the shop recorded a payment kept asking the original advance. Shield now replaces such an
// advance when the shopper pays (409 advance_amount_changed, or payment_closed when nothing is left to pay). With
// checkout, the replacement's link supersedes (revokes) the link being paid on, so reloading it answers link_revoked:
// the page goes to the new link the 409 names (payment_url) instead, which shows the new amount and says why.
describe('an advance replaced after a payment (BUG-1011)', () => {
  const changed = (extra: Record<string, unknown>) => ({ type: 'about:blank', title: 'Conflict', status: 409, code: 'advance_amount_changed', ...extra })

  it('goes to the new link shield names, marked so the new page says why', () => {
    const why = payRefusalOf(changed({ amount_minor: 5000, currency: 'BDT', payment_url: 'https://pay.owletly.test/o/NEWtoken_42' }))
    expect(why).toEqual({ kind: 'moved', path: '/o/NEWtoken_42?payment=changed' })
    expect(paymentReturn('?payment=changed')).toBe('changed')
  })

  it('says the new amount when there is no link this page can open', () => {
    // shield's own page (checkout absent, or its link could not be issued), or an older server without payment_url
    for (const url of ['https://core.owletly.test/public/v1/shield/advance/sa1.x.y', undefined]) {
      expect(payRefusalOf(changed({ amount_minor: 5000, currency: 'BDT', payment_url: url }))).toEqual({ kind: 'changed', amountMinor: 5000, currency: 'BDT' })
    }
    expect(payRefusalOf(changed({}))).toEqual({ kind: 'changed', amountMinor: null, currency: null })
  })

  it('tells a closed advance from a page that could not be opened', () => {
    expect(payRefusalOf({ code: 'payment_closed' })).toEqual({ kind: 'closed' })
    expect(payRefusalOf({ code: 'payments_unavailable' })).toEqual({ kind: 'failed' })
    expect(payRefusalOf(undefined)).toEqual({ kind: 'failed' })
  })

  it('says so in both languages, with the amount when known', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(t.advReturn.changed).toBeTruthy()
      expect(t.advAmountChanged('৳50.00')).toContain('৳50.00')
      expect(t.advAmountChanged(null)).toBeTruthy()
    }
  })
})

// The reviewer's case: the advance page reloaded shield's view of a link that checkout had revoked; react-query kept the
// old view (৳120) next to the error, so the page offered the old amount and the next click failed as "could not open".
describe('the advance page on a link that no longer opens (BUG-1011)', () => {
  const view: AdvanceView = {
    order_number: 'SO-2026-000123',
    amount_minor: 12000,
    currency: 'BDT',
    status: 'awaiting_payment',
    providers: ['bkash'],
    provider: 'bkash',
    expires_at: '2026-12-19T08:00:00Z',
    merchant: 'Dhaka Threads',
    message: '',
    rail: 'payments',
    country: 'BD',
    disclosures: [],
  } as AdvanceView

  function render(seed: (qc: QueryClient) => void): string {
    const qc = new QueryClient()
    seed(qc)
    const pay = createElement(AdvancePay, { token: 'OLDtoken_41', amountMinor: 12000, currency: 'BDT', lang: 'en' })
    return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), queryClient: qc, children: pay }))
  }

  beforeAll(() => vi.stubGlobal('window', { location: { search: '', pathname: '/o/OLDtoken_41', href: 'https://pay.owletly.test/o/OLDtoken_41' } }))
  afterAll(() => vi.unstubAllGlobals())

  it('offers the advance while its link opens', () => {
    const html = render((qc) => qc.setQueryData(shieldKeys.advance('OLDtoken_41'), view))
    expect(html).toContain(STATUS_COPY.en.payWith('bKash'))
    expect(html).not.toContain(STATUS_COPY.en.advClosed)
  })

  it('never offers the old amount once the link was revoked, though the old view is still cached', () => {
    const html = render((qc) => {
      qc.setQueryData(shieldKeys.advance('OLDtoken_41'), view)
      qc.getQueryCache()
        .find({ queryKey: shieldKeys.advance('OLDtoken_41') })!
        .setState({ status: 'error', fetchStatus: 'idle', errorUpdatedAt: Date.now(), error: new ProblemError({ type: 'about:blank', title: 'Not Found', status: 404, code: 'link_revoked' }) })
    })
    expect(html).toContain(STATUS_COPY.en.advClosed)
    expect(html).not.toContain(STATUS_COPY.en.payWith('bKash'))
  })
})
