import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ShopView } from '@owletly/sdk/modules/checkout'
import { fakeApi, me, renderAt, type Handler } from '../../payments/test/harness'
import { LinkDrawer } from '../components/LinkDrawer'
import { ShopSetupNotice } from '../components/ShopSetupNotice'
import { blankWords, blanksIn, checklistSummary, inBangladesh, publishBlocker } from '../lib/shop'
import { Component as ShopPage } from './Shop'

// BUG-0600 (founders' default for Q73): the merchant writes its shop's details and policies, or starts from a plain
// template it must fill and review; the checklist says what is missing; nothing is filled in for it.

const KEYS = ['legal_name', 'address', 'phone', 'email', 'identity_number', 'policy.terms', 'policy.refund', 'policy.privacy', 'policy.delivery'] as const

function view(over: Partial<ShopView> = {}): ShopView {
  return {
    seller_name: 'Dhaka Threads',
    details: { legal_name: '', address: '', phone: '', email: '' },
    identity: { type: '', number: '' },
    policies: [],
    checklist: KEYS.map((key) => ({ key, done: false, module: key === 'identity_number' ? 'shield' : 'checkout' })),
    complete: false,
    card_needs_complete: true,
    ...over,
  }
}

const TEMPLATE = 'Returns: within [[number of days]] days of delivery.\n\nRefunds: within [[number of working days]] working days.'

function shopApi(roles: string[], permissions: string[], extra: Handler[] = [], shop: ShopView = view()) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles, permissions, pack: 'BD' }) } : undefined),
    ({ method, path }) => (method === 'GET' && path === '/v1/checkout/shop' ? { body: shop } : undefined),
    ({ method, path, url }) =>
      method === 'GET' && path === '/v1/checkout/shop/templates'
        ? {
            body: {
              lang: url.searchParams.get('lang'),
              templates: ['terms', 'refund', 'privacy', 'delivery'].map((kind) => ({ kind, body: kind === 'refund' ? TEMPLATE : `${kind} [[x]]`, blanks: 2 })),
            },
          }
        : undefined,
  ])
}

describe('the shop details and policies page', () => {
  it('lists what is missing and says the SSLCommerz card waits for all of it', async () => {
    const api = shopApi(['owner'], ['*'])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    expect(await screen.findByText('0 of 9 done')).toBeInTheDocument()
    expect(screen.getByText(/Card payments through SSLCommerz are offered on your checkout pages only once every item is done/)).toBeInTheDocument()
    expect(screen.getByText('Trade licence or other registration number')).toBeInTheDocument()
    expect(screen.getAllByText('Not published')).toHaveLength(4)
  })

  it('saves the details the merchant typed', async () => {
    const api = shopApi(['owner'], ['*'], [
      ({ method, path, body }) =>
        method === 'PUT' && path === '/v1/checkout/shop/details' ? { body: view({ details: body as ShopView['details'] }) } : undefined,
    ])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    await userEvent.type(await screen.findByLabelText('Legal name of the business'), 'Dhaka Threads Ltd')
    await userEvent.type(screen.getByLabelText('E-mail address for shoppers'), 'shop@dhakathreads.test')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save details' })).toBeEnabled())
    await userEvent.click(screen.getByRole('button', { name: 'Save details' }))
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ legal_name: 'Dhaka Threads Ltd', address: '', phone: '', email: 'shop@dhakathreads.test' }),
    )
  })

  it('publishes a template only once its blanks are filled and the merchant confirmed the review', async () => {
    const api = shopApi(['owner'], ['*'], [
      ({ method, path, body }) =>
        method === 'PUT' && path === '/v1/checkout/shop/policies/refund'
          ? { body: view({ policies: [{ kind: 'refund', version: 1, body: (body as { body: string }).body, source: 'template', published_at: '2026-12-19T06:00:00Z' }] }) }
          : undefined,
    ])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    const refund = within(await screen.findByRole('region', { name: 'Refund and return policy' }))
    await waitFor(() => expect(refund.getByRole('button', { name: 'English' })).toBeEnabled())
    await userEvent.click(refund.getByRole('button', { name: 'English' }))
    const text = screen.getByRole('textbox', { name: 'Refund and return policy text' }) as HTMLTextAreaElement
    await waitFor(() => expect(text.value).toBe(TEMPLATE))
    expect(api.calls.some((c) => c.path === '/v1/checkout/shop/templates?lang=en')).toBe(true)
    const publish = refund.getByRole('button', { name: 'Publish' })
    expect(publish).toBeDisabled()
    expect(refund.getByText('Fill in the 2 blanks marked [[…]] with your shop’s own facts.')).toBeInTheDocument()

    await userEvent.clear(text)
    await userEvent.type(text, 'Returns: within 7 days of delivery. Refunds: within 10 working days.')
    expect(publish).toBeDisabled() // not reviewed yet
    const box = refund.getByRole('checkbox', { name: 'I have read this text, and it is my shop’s policy.' })
    expect(box).not.toBeChecked()
    await userEvent.click(box)
    await waitFor(() => expect(publish).toBeEnabled())
    await userEvent.click(publish)
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'PUT' && c.path === '/v1/checkout/shop/policies/refund')?.body).toEqual({
        body: 'Returns: within 7 days of delivery. Refunds: within 10 working days.',
        source: 'template',
        reviewed: true,
      }),
    )
  })

  // BUG-0600 (review): a blank whose closing brackets were deleted published, and shoppers read a placeholder
  it('keeps publishing off while what is left of a blank remains', async () => {
    const api = shopApi(['owner'], ['*'])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    const refund = within(await screen.findByRole('region', { name: 'Refund and return policy' }))
    await waitFor(() => expect(refund.getByRole('button', { name: 'English' })).toBeEnabled())
    await userEvent.click(refund.getByRole('button', { name: 'English' }))
    const text = screen.getByRole('textbox', { name: 'Refund and return policy text' }) as HTMLTextAreaElement
    await waitFor(() => expect(text.value).toBe(TEMPLATE))
    await userEvent.clear(text)
    await userEvent.type(text, 'Returns: within [[[[number of days days of delivery. Refunds: within 10 working days.')
    await userEvent.click(refund.getByRole('checkbox', { name: 'I have read this text, and it is my shop’s policy.' }))
    expect(refund.getByRole('button', { name: 'Publish' })).toBeDisabled()
    expect(refund.getByText('Fill in the 1 blank marked [[…]] with your shop’s own facts.')).toBeInTheDocument()
  })

  // BUG-0600 (review): a template read within 30 s of saving the details kept the old legal name and contacts
  it('reads the template again after the details were saved', async () => {
    let saved = ''
    const api = shopApi(['owner'], ['*'], [
      ({ method, path, body }) => {
        if (method !== 'PUT' || path !== '/v1/checkout/shop/details') return undefined
        saved = (body as ShopView['details']).legal_name
        return { body: view({ details: body as ShopView['details'] }) }
      },
      ({ method, path }) =>
        method === 'GET' && path === '/v1/checkout/shop/templates'
          ? { body: { lang: 'en', templates: [{ kind: 'terms', body: `Seller: ${saved || '[[your business’s legal name]]'}.`, blanks: saved ? 0 : 1 }] } }
          : undefined,
    ])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    const terms = within(await screen.findByRole('region', { name: 'Terms and conditions' }))
    const text = screen.getByRole('textbox', { name: 'Terms and conditions text' }) as HTMLTextAreaElement
    await waitFor(() => expect(terms.getByRole('button', { name: 'English' })).toBeEnabled())
    await userEvent.click(terms.getByRole('button', { name: 'English' }))
    await waitFor(() => expect(text.value).toBe('Seller: [[your business’s legal name]].'))

    await userEvent.type(screen.getByLabelText('Legal name of the business'), 'Dhaka Threads Ltd')
    await userEvent.click(screen.getByRole('button', { name: 'Save details' }))
    await waitFor(() => expect(saved).toBe('Dhaka Threads Ltd'))
    await userEvent.click(terms.getByRole('button', { name: 'English' }))
    await waitFor(() => expect(text.value).toBe('Seller: Dhaka Threads Ltd.'))
    expect(api.calls.filter((c) => c.path === '/v1/checkout/shop/templates?lang=en')).toHaveLength(2)
  })

  it('asks for no registration number outside Bangladesh', async () => {
    const intl = view({
      country: 'AU',
      identity_required: false,
      card_needs_complete: false,
      checklist: KEYS.filter((k) => k !== 'identity_number').map((key) => ({ key, done: false, module: 'checkout' as const })),
    })
    const api = shopApi(['owner'], ['*'], [], intl)
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    expect(await screen.findByText('0 of 8 done')).toBeInTheDocument()
    expect(screen.queryByText('Trade licence or other registration number')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save number' })).not.toBeInTheDocument()
    expect(screen.queryByText('As on your trade licence.')).not.toBeInTheDocument()
    expect(screen.queryByText(/inside Dhaka/)).not.toBeInTheDocument()
    expect(screen.queryByText(/SSLCommerz/)).not.toBeInTheDocument()
  })

  it('saves the registration number through shield (one number on every page)', async () => {
    const api = shopApi(['owner'], ['*'], [({ method, path }) => (method === 'PUT' && path === '/v1/shield/settings' ? { body: { settings: {}, overrides: [] } } : undefined)])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['owner'] })
    await userEvent.type(await screen.findByLabelText('Number'), 'TRAD/DNCC/012345/2024')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save number' })).toBeEnabled())
    await userEvent.click(screen.getByRole('button', { name: 'Save number' }))
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'PUT' && c.path === '/v1/shield/settings')?.body).toEqual({
        merchant_identity_type: 'trade_licence',
        merchant_identity_number: 'TRAD/DNCC/012345/2024',
      }),
    )
  })

  it('is read-only without checkout.settings.manage', async () => {
    const api = shopApi(['viewer'], ['checkout.read'])
    renderAt(<ShopPage />, { path: '/checkout/shop', client: api.client, roles: ['viewer'] })
    expect(await screen.findByLabelText('Legal name of the business')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save details' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save number' })).toBeDisabled()
    expect(screen.getByText('Only the owner, admins and sales staff can change these.')).toBeInTheDocument()
  })
})

describe('the way there from the Checkout links page', () => {
  it('says how much is done and leads to the page', async () => {
    const api = shopApi(['owner'], ['*'])
    renderAt(<ShopSetupNotice />, { path: '/checkout', client: api.client, roles: ['owner'] })
    const link = await screen.findByRole('link', { name: /Shop details and policies/ })
    expect(link).toHaveAttribute('href', '/checkout/shop')
    expect(link).toHaveTextContent('0 of 9 done')
    expect(link).toHaveTextContent('card payments through SSLCommerz need all of it')
  })

  // BUG-0600 (review): outside Bangladesh no registration number is asked for, so a complete list does not claim one
  it.each([
    ['in Bangladesh', view({ complete: true, country: 'BD', identity_required: true, identity: { type: 'trade_licence', number: 'TRAD/1' } }), 'Your legal name, contacts, registration number and policies are on your checkout pages.'],
    ['outside Bangladesh', view({ complete: true, country: 'AU', identity_required: false, card_needs_complete: false }), 'Your legal name, contacts and policies are on your checkout pages.'],
    ['outside Bangladesh with a number given anyway', view({ complete: true, country: 'AU', identity_required: false, identity: { type: 'tin', number: '12 345 678' } }), 'Your legal name, contacts, registration number and policies are on your checkout pages.'],
  ])('says what a complete list puts on the pages %s', async (_where, shop, done) => {
    const api = shopApi(['owner'], ['*'], [], shop)
    renderAt(<ShopSetupNotice />, { path: '/checkout', client: api.client, roles: ['owner'] })
    expect(await screen.findByRole('link', { name: /Shop details and policies/ })).toHaveTextContent(done)
  })
})

describe('the link drawer', () => {
  it('shows the policy versions the shopper agreed to before paying', async () => {
    const detail = {
      id: 'l1', kind: 'cart', purpose: 'checkout', state: 'submitted', channel: 'whatsapp', cart: [], source: {}, uses: 1, max_uses: 1, open_count: 1,
      created_by: 'system:closer', created_at: '2026-12-19T05:00:00Z', expires_at: '2026-12-22T05:00:00Z', submitted_at: '2026-12-19T06:00:00Z',
      submissions: [{ id: 's1', link_id: 'l1', outcome: 'order_created', order_id: 'o1', order_number: 'DT-1001', payment_method: 'online:bkash', payload: {}, submitted_at: '2026-12-19T06:00:00Z' }],
      consents: [
        { id: 'c1', link_id: 'l1', submission_id: 's1', order_id: 'o1', context: 'checkout_submit', payment_method: 'online:bkash',
          policies: [{ kind: 'terms', version: 1 }, { kind: 'refund', version: 2 }], network_notice_version: '2026-12-07', created_at: '2026-12-19T06:00:00Z' },
        // cash on delivery with nothing to agree to: the page's fraud-check notice alone (D-1686)
        { id: 'c2', link_id: 'l1', submission_id: 's1', order_id: 'o1', context: 'checkout_submit', payment_method: 'cod',
          policies: [], network_notice_version: '2026-12-07', created_at: '2026-12-19T06:00:00Z' },
      ],
    }
    const api = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/checkout/links/l1' ? { body: detail } : undefined),
    ])
    renderAt(<LinkDrawer id="l1" onClose={() => {}} />, { path: '/checkout/l/l1', client: api.client, roles: ['owner'] })
    const section = await screen.findByRole('region', { name: 'Consent record' })
    const items = within(section).getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('Agreed to Terms and conditions (version 1), Refund and return policy (version 2)')
    expect(items[0]).toHaveTextContent('Shown the fraud-check notice (version 2026-12-07)')
    expect(items[1]).not.toHaveTextContent('Agreed to')
    expect(items[1]).toHaveTextContent('Shown the fraud-check notice (version 2026-12-07)')
  })
})

describe('the page’s own rules', () => {
  it('counts blanks and says why a policy cannot be published yet', () => {
    expect(blanksIn(TEMPLATE)).toBe(2)
    expect(blanksIn('no blanks [here]')).toBe(0)
    // what is left of a blank whose brackets were partly deleted, and a lone [[ or ]] (BUG-0600 review)
    const words = blankWords(TEMPLATE)
    expect(words).toEqual(['number of days', 'number of working days'])
    expect(blanksIn('within [[number of days days of delivery', words)).toBe(1)
    expect(blanksIn('within [number of days] days', words)).toBe(1)
    expect(blanksIn('within Number Of Days]] days', words)).toBe(1)
    expect(blanksIn('Ask us [[ anything.')).toBe(1)
    expect(blanksIn('Ask us ]] anything. Or [[ that.')).toBe(2)
    expect(blanksIn('within 7 days, records [paper and digital] kept', words)).toBe(0)
    expect(publishBlocker('Refunds within [number of working days] working days.', undefined, true, words)).toBe('blanks')
    expect(inBangladesh({ country: 'AU', identity_required: false })).toBe(false)
    expect(inBangladesh({ country: 'BD', identity_required: true })).toBe(true)
    expect(inBangladesh({})).toBe(true) // a server before 2026-12-19 only knew Bangladesh
    expect(publishBlocker('  ', undefined, true)).toBe('empty')
    expect(publishBlocker('Same text', 'Same text ', true)).toBe('unchanged')
    expect(publishBlocker(TEMPLATE, undefined, true)).toBe('blanks')
    expect(publishBlocker('Refunds within 7 days.', undefined, false)).toBe('review')
    expect(publishBlocker('Refunds within 7 days.', 'Old', true)).toBe('')
    expect(checklistSummary(view({ checklist: [{ key: 'phone', done: true, module: 'checkout' }, { key: 'email', done: false, module: 'checkout' }] }))).toEqual({
      done: 1,
      total: 2,
    })
  })
})
