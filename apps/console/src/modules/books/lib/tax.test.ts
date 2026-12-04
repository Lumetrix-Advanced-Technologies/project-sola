import { describe, expect, it } from 'vitest'
import type { TaxRegime, TaxRegimeRate } from '@owletly/sdk/modules/books'
import { addableRates, codeState, codesOf, rateLabel, regimeTitle, registrationLabel, registrationOptions, returnLabel, returnLabelTitle, taxNameFor } from './tax'

const rate = (code: string, scope: 'sales' | 'purchase', rate_bps: number): TaxRegimeRate => ({
  code,
  name: code,
  rate_bps,
  scope,
  treatment: rate_bps ? 'taxable' : 'exempt',
  seed: true,
  overridden: false,
  confidence: 'high',
  verified_by_adviser: false,
})

const regime = { rates: [rate('VAT15', 'sales', 1500), rate('VAT7_5', 'sales', 750), rate('VATEX', 'sales', 0), rate('VAT15P', 'purchase', 1500)] } as Pick<TaxRegime, 'rates'>

describe('country-locked tax codes', () => {
  it('offers only the regime codes the books do not hold, sales first', () => {
    expect(addableRates(regime, [{ code: 'VAT15' }, { code: 'vatex' }]).map((r) => r.code)).toEqual(['VAT7_5', 'VAT15P'])
    expect(addableRates(undefined, [])).toEqual([])
  })

  it('classifies a code against the regime', () => {
    expect(codeState({ in_regime: true, rate_bps: 1500, regime_rate_bps: 1500, locked: false })).toBe('ok')
    expect(codeState({ in_regime: true, rate_bps: 1500, regime_rate_bps: 1600, locked: false })).toBe('drift')
    expect(codeState({ in_regime: false, rate_bps: 1000, regime_rate_bps: null, locked: false })).toBe('outside')
    expect(codeState({ in_regime: false, rate_bps: 1500, regime_rate_bps: null, locked: true })).toBe('locked')
  })

  it('lists a scope highest rate first and hides archived codes unless asked', () => {
    const codes = [
      { code: 'VAT5', scope: 'sales' as const, rate_bps: 500, archived_at: null },
      { code: 'VAT15', scope: 'sales' as const, rate_bps: 1500, archived_at: null },
      { code: 'VAT10', scope: 'sales' as const, rate_bps: 1000, archived_at: '2026-12-02T00:00:00Z' },
      { code: 'VAT15P', scope: 'purchase' as const, rate_bps: 1500, archived_at: null },
    ]
    expect(codesOf(codes, 'sales', false).map((c) => c.code)).toEqual(['VAT15', 'VAT5'])
    expect(codesOf(codes, 'sales', true).map((c) => c.code)).toEqual(['VAT15', 'VAT10', 'VAT5'])
  })

  it('names the regime by the workspace country, never another', () => {
    expect(regimeTitle({ configured: true, country: 'BD', regime: { tax_name: 'VAT' } })).toBe('Bangladesh VAT')
    expect(regimeTitle({ configured: true, country: 'AU', regime: { tax_name: 'GST' } })).toBe('Australian GST')
    expect(regimeTitle({ configured: false, country: 'KE', regime: { tax_name: '' } })).toBe('No tax regime')
    expect(taxNameFor('AU_GST')).toBe('GST')
    expect(taxNameFor('BD')).toBe('VAT')
    expect(taxNameFor('UNCONFIGURED')).toBe('Tax')
  })

  it('offers only the regime’s own registration statuses', () => {
    const r = {
      registration: {
        id_label: 'ABN',
        statuses: [
          { code: 'not_registered', meaning: 'below A$75,000', charges_tax: false, tax_invoice: false, default_sales_code: '', default_purchase_code: '' },
          { code: 'registered_gst', meaning: 'GST registered', charges_tax: true, tax_invoice: true, default_sales_code: 'GST10', default_purchase_code: 'GST10P' },
        ],
      },
    } as Pick<TaxRegime, 'registration'>
    expect(registrationOptions(r).map((o) => o.value)).toEqual(['not_registered', 'registered_gst'])
    expect(registrationLabel('registered_vat')).toBe('VAT registered')
    expect(registrationLabel('')).toBe('Not declared')
  })

  it('labels rates and return lines per regime', () => {
    expect(rateLabel(750)).toBe('7.5%')
    expect(rateLabel(1500)).toBe('15%')
    expect(returnLabel('BD', '9.1-note-4')).toBe('Note 4')
    expect(returnLabel('AU', 'G1')).toBe('G1')
    expect(returnLabelTitle('BD')).toBe('Mushak-9.1')
    expect(returnLabelTitle('AU')).toBe('BAS label')
  })
})
