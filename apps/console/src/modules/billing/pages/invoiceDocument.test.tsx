import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { Invoice, Subscription } from '@owletly/sdk/modules/billing'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { Component as InvoiceDetail } from './InvoiceDetail'

// E13: a Bangladesh invoice offers its Mushak-6.3 PDF (the signed public link the server derives), in English and in
// Bangla; an invoice without a document (international, provider) shows no download.
const invoice: Invoice = {
  id: 'inv1',
  subscription_id: 's1',
  number: 'OWL-BD-2026-000007',
  rail: 'bkash',
  kind: 'renewal',
  plan_code: 'growth',
  period_start: '2026-11-20T18:00:00Z',
  period_end: '2026-12-20T18:00:00Z',
  lines: [{ description: 'Owletly suite: Growth (21 Nov 2026 – 21 Dec 2026)', quantity: 1, unit_amount_minor: 499000, amount_minor: 499000 }],
  amount_minor: 499000,
  currency: 'BDT',
  status: 'paid',
  issued_at: '2026-11-20T18:00:00Z',
  due_at: '2026-11-20T18:00:00Z',
  paid_at: '2026-11-21T06:00:00Z',
  legal_issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh' },
  provider: 'bkash',
  payment_attempts: 1,
  document_url: 'http://core.test/public/v1/billing/document/tok?lang=en',
  document_urls: { bn: 'http://core.test/public/v1/billing/document/tok?lang=bn', en: 'http://core.test/public/v1/billing/document/tok?lang=en' },
  created_at: '2026-11-20T18:00:00Z',
  updated_at: '2026-11-21T06:00:00Z',
}

const sub: Subscription = {
  id: 's1',
  plan: 'growth',
  plan_name: 'Owletly suite: Growth',
  status: 'active',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 499000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-11-20T18:00:00Z',
  current_period_end: '2026-12-20T18:00:00Z',
  cancel_at_period_end: false,
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh', timezone: 'Asia/Dhaka' },
  banner: { state: 'none' },
  entitlements: { plan: 'growth', status: 'active', modules: ['books'], limits: { seats: 5 } },
  notifications: [],
  portal_available: false,
  provider_mode: 'simulator',
}

const OWNER = { roles: ['owner'], permissions: ['*'] }

function api(inv: Invoice) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/billing/subscription' ? { body: sub } : undefined),
    ({ path }) => (path === '/v1/billing/invoices/inv1' ? { body: inv } : undefined),
  ])
}

describe('Invoice document download (Mushak-6.3 PDF)', () => {
  it('offers the English and the Bangla PDF of a Bangladesh invoice', async () => {
    const { client } = api(invoice)
    renderAt(<InvoiceDetail />, { path: '/billing/invoices/inv1', route: '/billing/invoices/:invoiceId', client, roles: OWNER.roles })
    await screen.findByRole('article', { name: 'Invoice OWL-BD-2026-000007' })
    const en = screen.getByRole('link', { name: 'Download PDF' })
    expect(en).toHaveAttribute('href', invoice.document_url)
    expect(en).toHaveAttribute('download')
    const bn = screen.getByRole('link', { name: 'Download the Bangla PDF (Mushak-6.3)' })
    expect(bn).toHaveAttribute('href', invoice.document_urls!.bn)
    expect(bn).toHaveAttribute('lang', 'bn')
  })

  it('shows no download when the invoice has no document', async () => {
    const { client } = api({ ...invoice, document_url: undefined, document_urls: undefined })
    renderAt(<InvoiceDetail />, { path: '/billing/invoices/inv1', route: '/billing/invoices/:invoiceId', client, roles: OWNER.roles })
    await screen.findByRole('article', { name: 'Invoice OWL-BD-2026-000007' })
    expect(screen.queryByRole('link', { name: 'Download PDF' })).toBeNull()
    expect(screen.queryByRole('link', { name: /Bangla PDF/ })).toBeNull()
  })
})
