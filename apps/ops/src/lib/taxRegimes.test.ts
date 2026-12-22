import { describe, expect, it } from 'vitest'
import type { SettingsView, TaxSummaryRow } from '@owletly/sdk/modules/ops'
import { bpsLabel, issuersFromBilling, overridesSchema, parseCodeDescription, regimeCodeFromDescription, regimesFromSettings, taxByCountryPeriod, taxTotals } from './taxRegimes'

const code = (desc: string) => ({ type: 'object', description: desc })

/** The books settings schema as the server generates it from the registry (abridged). */
const booksView = (overrides: Record<string, unknown> = {}): Pick<SettingsView, 'schema' | 'effective'> => ({
  schema: {
    type: 'object',
    properties: {
      tax_rate_overrides: {
        type: 'object',
        properties: {
          AU: {
            type: 'object',
            description: 'AU_GST rate overrides (country-locked: only AU codes)',
            properties: {
              GST10: code('GST 10% (taxable, built-in 10%). Research, not tax advice: verify with an adviser.'),
              GST10P: code('GST on purchases 10% (taxable, built-in 10%). Research, not tax advice: verify with an adviser.'),
              GST_FREE: code('GST-free (gst_free, built-in 0%). Research, not tax advice: verify with an adviser.'),
            },
          },
          BD: {
            type: 'object',
            description: 'BD_VAT rate overrides (country-locked: only BD codes)',
            properties: {
              VAT15: code('VAT 15% (standard) (taxable, built-in 15%). Research, not tax advice: verify with an adviser.'),
              VAT7_5: code('VAT 7.5% (trading stage, goods) (taxable, built-in 7.5%). Research, not tax advice: verify with an adviser.'),
              VAT15P: code('Input VAT 15% (taxable, built-in 15%). Research, not tax advice: verify with an adviser.'),
              VATEX: code('VAT exempt (exempt, built-in 0%). Research, not tax advice: verify with an adviser.'),
            },
          },
        },
      },
    },
  },
  effective: { tax_rate_overrides: overrides },
})

describe('regimes from the books setting schema', () => {
  it('parses the generated code descriptions', () => {
    expect(parseCodeDescription('VAT 15% (standard) (taxable, built-in 15%). Research, not tax advice.')).toEqual({ name: 'VAT 15% (standard)', treatment: 'taxable', builtinBps: 1500 })
    expect(parseCodeDescription('VAT 7.5% (trading stage, goods) (taxable, built-in 7.5%). x')).toMatchObject({ builtinBps: 750 })
    expect(parseCodeDescription('Something else entirely')).toMatchObject({ treatment: '', builtinBps: null })
    expect(regimeCodeFromDescription('BD_VAT rate overrides (country-locked: only BD codes)', 'BD')).toBe('BD_VAT')
    expect(regimeCodeFromDescription('weird', 'KE')).toBe('KE_TAX')
  })

  it('lists one regime per country, Bangladesh first, sales codes before purchase codes', () => {
    const r = regimesFromSettings(booksView())
    expect(r.map((x) => [x.country, x.code])).toEqual([
      ['BD', 'BD_VAT'],
      ['AU', 'AU_GST'],
    ])
    expect(r[0]!.rates.map((x) => x.code)).toEqual(['VAT15', 'VAT7_5', 'VATEX', 'VAT15P'])
    expect(r[1]!.rates.map((x) => x.code)).toEqual(['GST10', 'GST_FREE', 'GST10P'])
    expect(r[0]!.rates.every((x) => x.provenance === 'schema' && !x.overridden && !x.verifiedByAdviser)).toBe(true)
    // the lock: a country's view never contains another country's code
    expect(r[0]!.rates.some((x) => x.code.startsWith('GST'))).toBe(false)
    expect(r[1]!.rates.some((x) => x.code.startsWith('VAT'))).toBe(false)
  })

  it('applies an override from its effective date and shows its provenance', () => {
    const o = {
      BD: {
        VAT15: { rate_bps: 1600, effective_from: '2027-07-01', source_url: 'https://nbr.gov.bd/sro', verified_at: '2027-06-01', confidence: 'high' },
        VAT7_5: { rate_bps: 800, source_ref: 'Finance Act 2027 s.3', confidence: 'medium', verified_by_adviser: true },
      },
    }
    const before = regimesFromSettings(booksView(o), '2027-06-30')[0]!
    const vat15 = before.rates.find((x) => x.code === 'VAT15')!
    expect(vat15).toMatchObject({ rateBps: 1500, builtinBps: 1500, overridden: true, effectiveFrom: '2027-07-01', provenance: 'override', confidence: 'high', sourceUrl: 'https://nbr.gov.bd/sro' })
    const after = regimesFromSettings(booksView(o), '2027-07-01')[0]!
    expect(after.rates.find((x) => x.code === 'VAT15')!.rateBps).toBe(1600)
    expect(after.rates.find((x) => x.code === 'VAT7_5')).toMatchObject({ rateBps: 800, verifiedByAdviser: true, sourceRef: 'Finance Act 2027 s.3' })
  })

  it('survives a missing or foreign-shaped settings view', () => {
    expect(regimesFromSettings(undefined)).toEqual([])
    expect(regimesFromSettings({ schema: {}, effective: {} })).toEqual([])
  })

  it('narrows the schema the generic settings form edits to tax_rate_overrides', () => {
    const s = overridesSchema(booksView()) as { properties: Record<string, unknown> }
    expect(Object.keys(s.properties)).toEqual(['tax_rate_overrides'])
    expect(overridesSchema({ schema: {} })).toBeNull()
  })

  it('labels basis points', () => {
    expect(bpsLabel(1500)).toBe('15%')
    expect(bpsLabel(750)).toBe('7.5%')
    expect(bpsLabel(0)).toBe('0%')
    expect(bpsLabel(null)).toBe('—')
  })
})

describe("Owletly's invoice rails (one issuer, Lumetrix; ADR-0028)", () => {
  it('reads both rail profiles with their country rule, every one issued by Lumetrix', () => {
    const i = issuersFromBilling({
      issuer_bd: { name: 'Lumetrix · Owletly team', country: 'BD', registration_id: '', tax_id: '000123', tax_registered: true, account_label: 'bKash merchant account' },
      issuer_intl: { name: 'Lumetrix · Owletly team', country: 'au', registration_id: '51 824 753 556', tax_registered: false },
      tax: { rules: { BD: { domestic_code: 'VAT15', withholding_at_source: true, verified_by_adviser: false }, AU: { domestic_code: 'GST10', foreign_code: 'GST_EXPORT' } } },
    })
    expect(i.map((x) => [x.rail, x.holder, x.country, x.registrationId, x.taxRegistered, x.rule?.domestic_code])).toEqual([
      ['bkash', 'lumetrix', 'BD', '000123', true, 'VAT15'],
      ['stripe', 'lumetrix', 'AU', '51 824 753 556', false, 'GST10'],
    ])
    expect(i.map((x) => x.accounts)).toEqual([['bkash', 'nagad'], ['stripe']])
    expect(issuersFromBilling(undefined)).toEqual([])
  })
})

describe('tax collected per country and period', () => {
  const r = (over: Partial<TaxSummaryRow>): TaxSummaryRow => ({
    holder: 'lumetrix',
    holder_entity: 'Lumetrix',
    country: 'BD',
    regime: 'BD_VAT',
    tax_name: 'VAT',
    code: 'VAT15',
    rate_bps: 1500,
    currency: 'BDT',
    period: '2026-11',
    invoices: 1,
    taxable_minor: 433913,
    tax_minor: 65087,
    tax_paid_minor: 65087,
    vat_withheld_minor: 0,
    certificates_pending: 0,
    credit_notes: 0,
    credit_note_tax_minor: 0,
    net_tax_minor: 65087,
    verified_by_adviser: false,
    ...over,
  })

  it('rolls codes up per country, currency and month; never across countries or currencies', () => {
    const rows = taxByCountryPeriod([
      r({}),
      r({ code: 'VAT5', rate_bps: 500, tax_minor: 100, net_tax_minor: 100, taxable_minor: 2000, vat_withheld_minor: 100, certificates_pending: 1 }),
      r({ period: '2026-10' }),
      r({ holder: 'lumetrix', country: 'AU', regime: 'AU_GST', tax_name: 'GST', code: 'GST10', rate_bps: 1000, currency: 'AUD', tax_minor: 536, net_tax_minor: 536, verified_by_adviser: true }),
      // a pre-2026-12-02 server's account id is read as its holder
      r({ holder: 'stripe', country: 'AU', regime: 'AU_GST', tax_name: 'GST', code: 'GST_EXPORT', rate_bps: 0, currency: 'USD', tax_minor: 0, net_tax_minor: 0, verified_by_adviser: true }),
    ])
    expect(rows.map((x) => [x.period, x.country, x.currency])).toEqual([
      ['2026-11', 'BD', 'BDT'],
      ['2026-11', 'AU', 'AUD'],
      ['2026-11', 'AU', 'USD'],
      ['2026-10', 'BD', 'BDT'],
    ])
    expect(rows[0]).toMatchObject({ tax_minor: 65187, invoices: 2, vat_withheld_minor: 100, certificates_pending: 1, codes: ['VAT15 15%', 'VAT5 5%'], verified: false })
    expect(rows[1]).toMatchObject({ verified: true, holders: ['lumetrix'] })
    expect(rows[2]).toMatchObject({ holders: ['lumetrix'] })
    const totals = taxTotals(rows)
    expect(totals.map((t) => [t.country, t.currency, t.net_tax_minor])).toEqual([
      ['BD', 'BDT', 65187 + 65087],
      ['AU', 'AUD', 536],
      ['AU', 'USD', 0],
    ])
  })

  // BUG-0990: a void of an invoice counted in an earlier month is a decreasing adjustment of the month it falls in
  it('carries voids as a decreasing adjustment, and reads an older server without them as none', () => {
    const rows = taxByCountryPeriod([
      r({ period: '2026-12', invoices: 0, taxable_minor: 0, tax_minor: 0, tax_paid_minor: 0, voids: 1, voided_taxable_minor: 129565, voided_tax_minor: 19435, net_tax_minor: -19435 }),
      r({ period: '2026-12', code: 'VAT5', rate_bps: 500, voids: 2, voided_tax_minor: 100, net_tax_minor: 65087 - 100 }),
      r({ period: '2026-11' }), // an older server: no void fields
    ])
    expect(rows.map((x) => [x.period, x.voids, x.voided_tax_minor, x.net_tax_minor])).toEqual([
      ['2026-12', 3, 19535, -19435 + 65087 - 100],
      ['2026-11', 0, 0, 65087],
    ])
    expect(taxTotals(rows)[0]).toMatchObject({ tax_minor: 65087 + 65087, net_tax_minor: -19435 + 65087 - 100 + 65087 })
  })
})
