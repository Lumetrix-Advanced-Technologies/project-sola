import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { NextAction, PublicOnlinePayment } from '@owletly/sdk/modules/checkout'
import { loadCheckoutCopy } from './copy'
import { OnlinePay } from './OnlinePay'
import type { OnlineView } from './online'
import { STATUS_COPY } from './statusCopy'

const o = STATUS_COPY.en.online
const url = 'http://x/pay/sim/sim_1.2'

const pay = (over: Partial<PublicOnlinePayment> = {}): PublicOnlinePayment => ({
  state: 'awaiting_payment',
  provider: 'bkash',
  method: 'bkash',
  mode: 'simulator',
  amount_minor: 145000,
  currency: 'BDT',
  attempts: 1,
  can_retry: false,
  cod_available: false,
  ...over,
})
const act = (type: NextAction['type'], over: Partial<NextAction> = {}): NextAction => ({ type, provider: 'bkash', amount_minor: 145000, ...over })

/** The component's first render, as the shopper's browser gets it (no effect runs, no request is sent). */
function render(view: Exclude<OnlineView, null>, action: NextAction | undefined, payment: PublicOnlinePayment | undefined): string {
  const page = createElement(OnlinePay, { token: 'tok_1', view, action, payment, currency: 'BDT', lang: 'en' })
  return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), children: page }))
}

beforeAll(async () => {
  await loadCheckoutCopy('en') // the copy chunk loads lazily; loaded first, the render does not suspend
})

// BUG-0456: the server offers cash on delivery while an attempt is open (POST …/cod cancels it), but the pay view drew
// only the pay button; the fallback showed after a failure only. These render the component itself, so dropping the
// button from a view again fails here.
describe('the cash-on-delivery fallback on the status page', () => {
  it('shows beside the pay button while an attempt is open', () => {
    const html = render('pay', act('pay_online', { payment_url: url, cod_available: true }), pay({ cod_available: true }))
    expect(html).toContain(o.payWith.bkash!('৳1,450'))
    expect(html).toContain(o.useCod)
    expect(html).toContain(o.codHint)
    expect(html).not.toContain(o.tryAgain)
  })
  it('is absent from the pay view where the shop does not take cash on delivery', () => {
    const html = render('pay', act('pay_online', { payment_url: url }), pay())
    expect(html).toContain(o.payWith.bkash!('৳1,450'))
    expect(html).not.toContain(o.useCod)
  })
  it('shows after a failure, beside the retry', () => {
    const html = render('failed', act('payment_failed', { can_retry: true, cod_available: true }), pay({ state: 'failed', can_retry: true, cod_available: true }))
    expect(html).toContain(o.tryAgain)
    expect(html).toContain(o.useCod)
    expect(html).not.toContain(o.noRetry)
  })
  it('never shows while checking, once paid or under review', () => {
    const a = act('pay_online', { payment_url: url, cod_available: true })
    const p = pay({ cod_available: true })
    for (const view of ['checking', 'paid', 'review'] as const) {
      const html = render(view, a, p)
      expect(html, view).not.toContain(o.useCod)
      expect(html, view).not.toContain(o.payWith.bkash!('৳1,450'))
    }
  })
})
