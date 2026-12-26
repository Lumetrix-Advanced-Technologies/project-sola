// @vitest-environment jsdom
import { createElement } from 'react'
import { QueryClient } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { PublicSite } from '@owletly/sdk/modules/checkout'
import { NETWORK_NOTICE_VERSION } from '../lib/networkNotice'
import { SITE } from '../lib/siteCopy'
import { AdvancePay } from './AdvancePay'
import { loadCheckoutCopy } from './copy'
import { STATUS_COPY } from './statusCopy'

// BUG-0600 (review): the advance page, clicked through as a shopper does. Unticked, the pay button pays nothing; ticked,
// the consent (the versions the page shows) is recorded with checkout BEFORE shield's pay is called; a consent the shop
// overtook (409 policies_changed) or one shield does not find (422 consent_required) unticks the box and asks again.

const at = '2026-12-19T06:00:00Z'
const site: PublicSite = {
  policies: [
    { kind: 'terms', version: 3, published_at: at },
    { kind: 'refund', version: 2, published_at: at },
    { kind: 'delivery', version: 1, published_at: at },
  ],
  consent_policies: ['terms', 'refund'],
}
const view = {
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
}

type Call = { method: string; path: string; body: unknown }
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
const problem = (status: number, code: string) =>
  new Response(JSON.stringify({ type: 'about:blank', title: 'Refused', status, code }), { status, headers: { 'Content-Type': 'application/problem+json' } })

function page(answer: { consent?: () => Response; pay?: () => Response } = {}) {
  const calls: Call[] = []
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const u = new URL(String(input))
    const method = init?.method ?? 'GET'
    calls.push({ method, path: u.pathname, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    if (method === 'GET' && u.pathname === '/public/v1/shield/advance/ADVtoken_1') return json(200, view)
    if (u.pathname === '/public/v1/checkout/links/ADVtoken_1/consent') return answer.consent?.() ?? json(200, { recorded: true, policies: [] })
    if (u.pathname === '/public/v1/shield/advance/ADVtoken_1/pay') return answer.pay?.() ?? json(200, { provider: 'bkash', rail: 'payments', redirect_url: '', payment_id: 'a1' })
    return json(200, {})
  }
  const client = createClient({ baseUrl: 'https://api.test', fetch })
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(createElement(OwletlyProvider, { client, queryClient: qc, children: createElement(AdvancePay, { token: 'ADVtoken_1', amountMinor: 12000, lang: 'en', site }) }))
  const posts = () => calls.filter((c) => c.method === 'POST').map((c) => c.path)
  return { calls, posts }
}

beforeAll(async () => {
  await loadCheckoutCopy('en')
})
afterEach(() => cleanup())

describe('the advance page’s consent, clicked through', () => {
  it('pays nothing until the box is ticked, then records the consent before paying', async () => {
    const user = userEvent.setup()
    const p = page()
    const button = await screen.findByRole('button', { name: new RegExp(STATUS_COPY.en.payWith('bKash')) })
    const box = screen.getByRole<HTMLInputElement>('checkbox')
    expect(box.checked).toBe(false)

    await user.click(button)
    expect(await screen.findByText(SITE.en.consentRequired)).toBeTruthy()
    expect(p.posts()).toEqual([])

    await user.click(box)
    await user.click(button)
    await waitFor(() => expect(p.posts()).toEqual(['/public/v1/checkout/links/ADVtoken_1/consent', '/public/v1/shield/advance/ADVtoken_1/pay']))
    expect(p.calls.find((c) => c.path.endsWith('/consent'))?.body).toEqual({
      accept_terms: true,
      accepted_policies: [
        { kind: 'terms', version: 3 },
        { kind: 'refund', version: 2 },
      ],
      // the fraud-check notice the page shows goes with the consent (D-1686)
      network_notice_version: NETWORK_NOTICE_VERSION,
    })
  })

  it('never pays when the consent is refused because the shop changed a policy meanwhile', async () => {
    const user = userEvent.setup()
    const p = page({ consent: () => problem(409, 'policies_changed') })
    const button = await screen.findByRole('button', { name: new RegExp(STATUS_COPY.en.payWith('bKash')) })
    await user.click(screen.getByRole('checkbox'))
    await user.click(button)
    expect(await screen.findByText(SITE.en.consentChanged)).toBeTruthy()
    expect(p.posts()).toEqual(['/public/v1/checkout/links/ADVtoken_1/consent'])
    expect(screen.getByRole<HTMLInputElement>('checkbox').checked).toBe(false)
  })

  it('asks again when shield finds no consent to the policies published now', async () => {
    const user = userEvent.setup()
    page({ pay: () => problem(422, 'consent_required') })
    const button = await screen.findByRole('button', { name: new RegExp(STATUS_COPY.en.payWith('bKash')) })
    await user.click(screen.getByRole('checkbox'))
    await user.click(button)
    expect(await screen.findByText(SITE.en.consentChanged)).toBeTruthy()
    expect(screen.getByRole<HTMLInputElement>('checkbox').checked).toBe(false)
  })
})
