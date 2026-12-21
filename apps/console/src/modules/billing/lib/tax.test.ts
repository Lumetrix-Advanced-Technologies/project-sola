import { describe, expect, it } from 'vitest'
import type { Invoice } from '@owletly/sdk/modules/billing'
import { invoiceTax, lineTax, missingText, pct } from './tax'

const base: Invoice = {
  id: 'i',
  subscription_id: 's',
  number: 'OWL-BD-2026-000010',
  rail: 'bkash',
  kind: 'subscribe',
  plan_code: 'growth',
  period_start: '2026-12-01T00:00:00Z',
  period_end: '2027-01-01T00:00:00Z',
  lines: [{ description: 'Growth', quantity: 1, unit_amount_minor: 499000, amount_minor: 499000, tax_code: 'VAT15', tax_rate_bps: 1500, net_minor: 433913, tax_minor: 65087, gross_minor: 499000 }],
  amount_minor: 499000,
  currency: 'BDT',
  status: 'open',
  issued_at: '2026-12-01T00:00:00Z',
  due_at: '2026-12-01T00:00:00Z',
  legal_issuer: { name: 'Lumetrix · Owletly team', country: 'BD', registration_id: '000123456-0101' },
  provider: 'bkash',
  payment_attempts: 0,
  created_at: '',
  updated_at: '',
}

describe('tax on Owletly invoices', () => {
  it('prints a Bangladeshi tax invoice: title, form, issuer BIN, VAT and the amount after VDS', () => {
    const t = invoiceTax({
      ...base,
      net_minor: 433913,
      tax_minor: 65087,
      tax_status: 'computed',
      vds_withheld_minor: 65087,
      amount_due_minor: 433913,
      tax: {
        status: 'computed',
        regime: 'BD_VAT',
        country: 'BD',
        tax_name: 'VAT',
        title: 'Tax Invoice',
        title_local: 'কর চালানপত্র',
        form: 'Mushak-6.3',
        tax_invoice: true,
        code: 'VAT15',
        rate_bps: 1500,
        inclusive: true,
        decision_required: true,
        issuer: { name: 'Lumetrix · Owletly team', id_label: 'BIN', id: '000123456-0101' },
        buyer: { name: 'Dhaka Threads Ltd.', business_status: 'business', id_label: 'BIN' },
        buyer_details_required: false,
        buyer_details_missing: ['tax_id'],
        verified_by_adviser: false,
      },
    })
    expect(t).toMatchObject({ title: 'Tax Invoice', titleLocal: 'কর চালানপত্র', form: 'Mushak-6.3', taxName: 'VAT', rateText: 'VAT 15%', net: 433913, tax: 65087, due: 433913, withheld: 65087, legacy: false, verified: false })
    expect(t.issuerId).toEqual({ label: 'BIN', value: '000123456-0101' })
    expect(t.buyer?.missing).toEqual(['tax_id'])
  })

  it('reads a pre-0.2 invoice as a plain invoice with no tax', () => {
    const t = invoiceTax({ ...base, lines: [{ description: 'x', quantity: 1, unit_amount_minor: 100, amount_minor: 100 }], amount_minor: 100, tax_status: 'legacy' })
    expect(t).toMatchObject({ title: 'Invoice', taxName: '', tax: 0, net: 100, legacy: true })
    expect(t.notes[0]).toMatch(/before Owletly computed tax/)
  })

  it('splits lines and formats rates', () => {
    expect(lineTax(base.lines[0]!)).toEqual({ net: 433913, tax: 65087, gross: 499000, rate: '15%' })
    expect(lineTax({ description: 'x', quantity: 1, unit_amount_minor: 5, amount_minor: 5 })).toEqual({ net: 5, tax: 0, gross: 5, rate: '' })
    expect(pct(750)).toBe('7.5%')
    expect(pct(1000)).toBe('10%')
    expect(missingText(['legal_name', 'tax_id'])).toBe('legal name, tax ID (BIN / ABN)')
  })
})
