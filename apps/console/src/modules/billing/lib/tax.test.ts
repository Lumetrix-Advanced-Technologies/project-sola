import { describe, expect, it } from 'vitest'
import type { Invoice } from '@owletly/sdk/modules/billing'
import { collectionAgentLine, creditNoteSeller, invoiceTax, legalNameOf, lineTax, missingText, pct } from './tax'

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
        issuer: { name: 'Lumetrix · Owletly team', id_label: 'BIN', id: '000123456-0101', abn: '12345678901' },
        buyer: { name: 'Dhaka Threads Ltd.', business_status: 'business', id_label: 'BIN' },
        buyer_details_required: false,
        buyer_details_missing: ['tax_id'],
        verified_by_adviser: false,
      },
    })
    expect(t).toMatchObject({ title: 'Tax Invoice', titleLocal: 'কর চালানপত্র', form: 'Mushak-6.3', taxName: 'VAT', rateText: 'VAT 15%', net: 433913, tax: 65087, due: 433913, withheld: 65087, legacy: false, verified: false })
    expect(t.issuerId).toEqual({ label: 'BIN', value: '000123456-0101' })
    expect(t.issuerAbn).toBe('12345678901')
    expect(t.buyer?.missing).toEqual(['tax_id'])
    // a snapshot without the ADR-0028 seller fields (issued before 2026-12-22) prints no legal name, email or agent
    expect(t.issuerLegalName).toBeNull()
    expect(t.issuerEmail).toBeNull()
    expect(t.collectionAgent).toBeNull()
  })

  it('prints the seller as Lumetrix (ADR-0028): legal name, email and the collection agent line on Bangladesh invoices only', () => {
    const seller = { name: 'Lumetrix · Owletly team', legal_name: 'Lumetrix Pty Ltd', id_label: 'BIN', id: '000123456-0101', abn: '12345678901', email: ' billing@example.test ' }
    const agent = { name: 'Test Collections Ltd', address: 'House 1, Road 1, Dhaka 1212', country: 'BD', id_label: 'BIN', id: '123456789' }
    const bd = invoiceTax({
      ...base,
      tax_status: 'computed',
      tax: { status: 'computed', regime: 'BD_VAT', country: 'BD', tax_name: 'VAT', title: 'Tax Invoice', tax_invoice: true, code: 'VAT15', rate_bps: 1500, inclusive: true, decision_required: true, issuer: seller, collection_agent: agent, buyer: { name: 'Dhaka Threads Ltd.', business_status: 'business' }, buyer_details_required: false, verified_by_adviser: false },
    })
    expect(bd.issuerLegalName).toBe('Lumetrix Pty Ltd')
    expect(bd.issuerEmail).toBe('billing@example.test')
    expect(bd.collectionAgent).toEqual({ text: 'Collected on behalf of the seller by Test Collections Ltd, BIN 123456789', address: 'House 1, Road 1, Dhaka 1212' })
    // the international rail: same seller, never an agent
    const au = invoiceTax({
      ...base,
      rail: 'stripe',
      currency: 'AUD',
      legal_issuer: { name: 'Lumetrix · Owletly team', country: 'AU', registration_id: '12345678901' },
      tax_status: 'computed',
      tax: { status: 'computed', regime: 'AU_GST', country: 'AU', tax_name: 'GST', title: 'Tax invoice', tax_invoice: true, code: 'GST', rate_bps: 1000, inclusive: true, decision_required: false, issuer: { ...seller, id_label: 'ABN', id: '12345678901' }, buyer: { name: 'Sydney Co', business_status: 'business' }, buyer_details_required: false, verified_by_adviser: false },
    })
    expect(au.issuerLegalName).toBe('Lumetrix Pty Ltd')
    expect(au.collectionAgent).toBeNull()
    // the legal name is only an extra line when it differs from the public line; an agent without a BIN prints its name alone
    expect(legalNameOf({ name: 'Lumetrix', legal_name: 'Lumetrix' }, 'Lumetrix')).toBeNull()
    expect(legalNameOf(undefined, 'Lumetrix · Owletly team')).toBeNull()
    expect(collectionAgentLine({ name: 'Test Collections Ltd' })).toEqual({ text: 'Collected on behalf of the seller by Test Collections Ltd' })
    expect(collectionAgentLine({ name: ' ' })).toBeNull()
    // a credit note names the same seller; one recorded before 2026-12-22 has no seller line
    expect(creditNoteSeller({ issuer: seller, collection_agent: agent })).toEqual(['Issued by Lumetrix Pty Ltd, BIN 000123456-0101', 'Collected on behalf of the seller by Test Collections Ltd, BIN 123456789'])
    expect(creditNoteSeller({ issuer: { name: 'Lumetrix · Owletly team', id_label: 'ABN', id: '12345678901' } })).toEqual(['Issued by Lumetrix · Owletly team, ABN 12345678901'])
    expect(creditNoteSeller({})).toEqual([])
  })

  it('prints the ABN once on an Australian tax invoice (it is the registration) and not at all when unset', () => {
    const au = invoiceTax({
      ...base,
      rail: 'stripe',
      currency: 'AUD',
      legal_issuer: { name: 'Lumetrix · Owletly team', country: 'AU', registration_id: '' },
      tax_status: 'computed',
      tax: { status: 'computed', regime: 'AU_GST', country: 'AU', tax_name: 'GST', title: 'Tax invoice', tax_invoice: true, code: 'GST', rate_bps: 1000, inclusive: true, decision_required: false, issuer: { name: 'Lumetrix · Owletly team', id_label: 'ABN', id: '12345678901', abn: '12345678901' }, buyer: { name: 'Sydney Co', business_status: 'business' }, buyer_details_required: false, verified_by_adviser: false },
    })
    expect(au.issuerId).toEqual({ label: 'ABN', value: '12345678901' })
    expect(au.issuerAbn).toBeNull()
    const noAbn = invoiceTax({ ...base, tax_status: 'computed', tax: { status: 'computed', regime: 'BD_VAT', country: 'BD', tax_name: 'VAT', title: 'Tax Invoice', tax_invoice: true, rate_bps: 1500, inclusive: true, decision_required: true, issuer: { name: 'Lumetrix · Owletly team', id_label: 'BIN', id: '' }, buyer: { name: 'x', business_status: 'unknown' }, buyer_details_required: false, verified_by_adviser: false } })
    expect(noAbn.issuerId).toEqual({ label: 'BIN', value: '000123456-0101' })
    expect(noAbn.issuerAbn).toBeNull()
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
