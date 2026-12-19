import { describe, expect, it } from 'vitest'
import type { EventRecord, IntegrationsView } from '@owletly/sdk/modules/ops'
import {
  billingTiles,
  catalogPlans,
  foldInvoiceEvents,
  merchantCredentials,
  monthlyRevenueMinor,
  overrideProviders,
  overrideWithheld,
  paymentCell,
  providerList,
  providerState,
  railLabel,
  subscriptionStatus,
} from './billing'

const ev = (type: string, at: string, data: Record<string, unknown>): EventRecord => ({
  id: `${type}-${at}`,
  type,
  tenant_id: 't1',
  source: 'billing',
  subject: String(data.invoice_id ?? ''),
  version: 1,
  correlation_id: '',
  causation_id: '',
  data,
  occurred_at: at,
  created_at: at,
  attempts: 0,
})

describe('subscription facts', () => {
  it('counts MRR the way the overview does', () => {
    const base = { amount: { minor: 499000, currency: 'BDT' }, currency: 'BDT', interval: 'month' }
    expect(monthlyRevenueMinor({ ...base, status: 'active' })).toEqual({ minor: 499000, currency: 'BDT' })
    expect(monthlyRevenueMinor({ ...base, status: 'past_due' }).minor).toBe(499000)
    expect(monthlyRevenueMinor({ ...base, status: 'grace' }).minor).toBe(499000)
    expect(monthlyRevenueMinor({ ...base, status: 'trialing' }).minor).toBe(0)
    expect(monthlyRevenueMinor({ ...base, status: 'suspended' }).minor).toBe(0)
    expect(monthlyRevenueMinor({ ...base, status: 'cancelled' }).minor).toBe(0)
    // yearly prices / 12, rounded down like the server's integer division
    expect(monthlyRevenueMinor({ amount: { minor: 11900, currency: 'usd' }, currency: 'USD', interval: 'year', status: 'active' })).toEqual({ minor: 991, currency: 'USD' })
  })
  it('labels statuses and rails in plain words', () => {
    expect(subscriptionStatus('past_due')).toMatchObject({ label: 'Past due', tone: 'degraded' })
    expect(subscriptionStatus('suspended').tone).toBe('down')
    expect(subscriptionStatus('brand_new').label).toBe('brand_new')
    expect(railLabel('bkash')).toBe('bKash')
    expect(railLabel('stripe')).toBe('Stripe')
    expect(railLabel('nagad')).toBe('Nagad')
    expect(railLabel('sslcommerz')).toBe('SSLCommerz')
    expect(railLabel('')).toBe('None')
  })
})

describe('overview tiles', () => {
  it('groups dunning statuses and orders MRR by size', () => {
    const t = billingTiles({
      subscriptions: { active: 4, trialing: 2, past_due: 1, grace: 2, suspended: 1, none: 9 },
      mrr_minor: { USD: 3900, BDT: 1996000, AUD: 0 },
      source: 'per_tenant',
      complete: true,
    })
    expect(t).toMatchObject({ active: 4, trialing: 2, pastDue: 3, grace: 2, suspended: 1, complete: true })
    expect(t.mrr).toEqual([
      ['BDT', 1996000],
      ['USD', 3900],
    ])
  })
})

describe('invoices folded from billing events', () => {
  it('keeps one row per invoice with the latest state, whatever order events arrive in', () => {
    const issued = { invoice_id: 'i1', number: 'OWL-BD-2026-000007', kind: 'renewal', plan: 'growth', rail: 'bkash', status: 'open', currency: 'BDT', amount_minor: 499000, period_start: '2026-11-20T18:00:00Z', period_end: '2026-12-20T18:00:00Z', due_at: '2026-11-20T18:00:00Z' }
    const rows = foldInvoiceEvents([
      ev('billing.invoice.paid', '2026-11-25T10:00:00Z', { ...issued, status: 'paid', paid_at: '2026-11-25T10:00:00Z' }),
      ev('billing.invoice.issued', '2026-11-20T18:00:00Z', issued),
      ev('billing.invoice.issued', '2026-12-01T09:00:00Z', { ...issued, invoice_id: 'i2', number: 'OWL-BD-2026-000009', kind: 'subscribe', period_start: '2026-12-01T09:00:00Z' }),
      ev('billing.subscription.updated', '2026-12-01T09:00:00Z', { plan: 'scale' }),
    ])
    expect(rows.map((r) => [r.number, r.status])).toEqual([
      ['OWL-BD-2026-000009', 'open'],
      ['OWL-BD-2026-000007', 'paid'],
    ])
    expect(rows[1]?.paid_at).toBe('2026-11-25T10:00:00Z')
  })
  it('takes the status from the event type when the payload has none', () => {
    const rows = foldInvoiceEvents([
      ev('billing.invoice.issued', '2026-11-20T18:00:00Z', { invoice_id: 'i1', number: 'N1', amount_minor: 100 }),
      ev('billing.invoice.voided', '2026-11-21T18:00:00Z', { invoice_id: 'i1', reason: 'ops: comp' }),
    ])
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({ number: 'N1', status: 'void', amount_minor: 100, reason: 'ops: comp' })
  })
})

describe('plans catalog', () => {
  it('reads codes, names and nested prices, and survives a broken catalog', () => {
    expect(catalogPlans({ plans: [{ code: 'growth', name: 'Growth', prices: { BDT: { amount_minor: 499000, interval: 'month' } } }, { name: 'no code' }, 7] })).toEqual([
      { code: 'growth', name: 'Growth', prices: { BDT: { amount_minor: 499000, interval: 'month' } } },
    ])
    expect(catalogPlans({ plans: 'nope' })).toEqual([])
    expect(catalogPlans(undefined)).toEqual([])
  })
})

describe('payment providers', () => {
  // BUG-0481: an operator override withholds a provider the pack offers; it keeps only what the pack allows
  it('names a provider withheld by an operator override and builds the override from the pack’s providers only', () => {
    expect(providerState({ available: false, enabled: true, ready: true, mode: 'simulator', reason: 'operator_override' })).toEqual({
      label: 'Withheld by an operator override',
      tone: 'neutral',
    })
    expect(paymentCell('operator_override')?.label).toBe('Withheld by an operator override')
    expect(providerList([], 'no online provider')).toBe('no online provider')
    expect(providerList(['bkash'], '')).toBe('bKash')
    expect(providerList(['bkash', 'sslcommerz'], '')).toBe('bKash and SSLCommerz')
    const chosen = new Set(['sslcommerz', 'stripe'])
    expect(overrideProviders(['bkash', 'sslcommerz'], chosen)).toEqual(['sslcommerz']) // never Stripe for a BD pack
    expect(overrideWithheld(['bkash', 'sslcommerz'], chosen)).toEqual(['bkash'])
    expect(overrideProviders(['bkash'], new Set())).toEqual([])
  })

  it('says ready with the mode, or why not', () => {
    expect(providerState({ available: true, enabled: true, ready: true, mode: 'simulator' })).toEqual({ label: 'Ready, simulator', tone: 'info' })
    expect(providerState({ available: true, enabled: true, ready: true, mode: 'live' }).tone).toBe('ok')
    expect(providerState({ available: false, enabled: false, ready: true, mode: 'simulator', reason: 'not_in_country_pack' }).label).toBe('Not offered in this country')
    expect(providerState({ available: true, enabled: true, ready: false, mode: 'live', reason: 'credentials_missing' })).toEqual({ label: 'Credentials missing', tone: 'degraded' })
    expect(providerState({ available: true, enabled: false, ready: true, mode: 'simulator' }).label).toBe('Turned off for this tenant')
  })
  it('reads the all-tenants matrix cells', () => {
    expect(paymentCell('ready (simulator)')).toEqual({ label: 'Ready, simulator', tone: 'info' })
    expect(paymentCell('ready (live)')?.tone).toBe('ok')
    expect(paymentCell('not_in_country_pack')).toEqual({ label: 'Not offered in this country', tone: 'neutral' })
    expect(paymentCell('provider_killed')).toEqual({ label: 'Kill switch engaged', tone: 'degraded' })
    expect(paymentCell(undefined)).toBeNull()
  })
  it('shows the payments module’s credentials only, never billing’s platform ones, once per path', () => {
    const view: Pick<IntegrationsView, 'modules'> = {
      modules: [
        {
          module_id: 'payments',
          providers: [
            { key: 'payment.bkash', kind: 'payment', name: 'bkash', mode: 'simulator', configured: true, credentials: [{ path: 'credentials.bkash.app_key', configured: false }, { path: 'credentials.bkash.app_key', configured: true, masked: '••••1234' }] },
            { key: 'payment.stripe', kind: 'payment', name: 'stripe', mode: 'simulator', configured: false, credentials: [{ path: 'stripe.secret_key', configured: false }] },
          ],
          other_credentials: [],
        },
        {
          module_id: 'billing',
          providers: [{ key: 'payment.bkash', kind: 'payment', name: 'bkash', mode: 'simulator', configured: true, credentials: [{ path: 'credentials.bkash.username', configured: true, masked: '••••team' }] }],
          other_credentials: [],
        },
      ],
    }
    expect(merchantCredentials(view, 'bkash')).toEqual([{ path: 'credentials.bkash.app_key', configured: true, masked: '••••1234' }])
    expect(merchantCredentials(view, 'stripe')).toEqual([{ path: 'stripe.secret_key', configured: false }])
    expect(merchantCredentials(undefined, 'bkash')).toEqual([])
  })
})
