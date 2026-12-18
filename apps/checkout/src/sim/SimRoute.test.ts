import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { paymentsKeys, type SimPage } from '@owletly/sdk/modules/payments'
import { SIM_COPY } from './copy'
import SimRoute from './SimRoute'

const t = SIM_COPY.en
const token = 'sim_eyJ2IjoxfQ.portal'

const page = (over: Partial<SimPage> = {}): SimPage => ({
  token,
  kind: 'portal',
  provider: 'stripe',
  owner: 'billing',
  status: 'open',
  amount: { minor: 0, currency: 'AUD' },
  description: 'Manage your subscription (TEST)',
  methods: ['card'],
  merchant: 'Dhaka Threads',
  redirect_url: 'https://console.test/billing?tab=plan',
  expires_at: new Date(Date.now() + 3_600_000).toISOString(),
  outcomes: [],
  test: true,
  notice: 'TEST',
  finished: false,
  mode: 'simulator',
  ...over,
})

/** The page's first render with the session already loaded (no effect runs, no request is sent). */
function render(p: SimPage): string {
  const qc = createOwletlyQueryClient()
  qc.setQueryData(paymentsKeys.simSession(p.token), p)
  const route = createElement(SimRoute, { token: p.token, lang: 'en', onLang: () => {} })
  return renderToStaticMarkup(createElement(OwletlyProvider, { client: createClient(), queryClient: qc, children: route }))
}

// BUG-0492: the simulator's billing portal is a TEST page on /pay/sim/<token> with nothing to choose and no amount:
// its only action is the way back to the console (the signed return URL), never an Approve / Decline / Cancel button.
describe('the billing portal TEST page', () => {
  it('leads back to the console and offers no outcome', () => {
    const html = render(page())
    expect(html).toContain(t.title.portal)
    expect(html).toContain(t.question.portal)
    expect(html).toContain('href="https://console.test/billing?tab=plan"')
    expect(html).toContain(t.portalBack)
    for (const o of ['approve', 'decline', 'cancel']) expect(html).not.toContain(`>${t.outcome[o]}<`)
    expect(html).not.toContain(t.payee) // no "Paid to", no amount, no currency row
    expect(html).not.toContain(t.currency)
  })
  it('says how to leave when the return URL is not a web address', () => {
    const html = render(page({ redirect_url: 'javascript:alert(1)' }))
    expect(html).not.toContain('javascript:')
    expect(html).toContain(t.closeHint)
  })
  it('keeps the outcome buttons on a payment page', () => {
    const html = render(page({ kind: 'payment', amount: { minor: 4900, currency: 'AUD' }, outcomes: ['approve', 'decline', 'cancel'], redirect_url: '' }))
    expect(html).toContain(t.outcome.approve)
    expect(html).not.toContain(t.portalBack)
  })
})
