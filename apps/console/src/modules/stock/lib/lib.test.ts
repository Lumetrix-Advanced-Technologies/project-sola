import { describe, expect, it } from 'vitest'
import { formatOffSeason, formatSeason, monthRange, monthsUntilSeason, seasonRuns, toggleMonth, wrapsYear } from './season'
import { addDays, daysBetween, dhakaDate, dhakaMonth, formatCountdown, fromDhakaInput, monthStart, toDhakaInput } from './dates'
import { formatQty, formatUnits, parseQtyInput, sumQty } from './qty'
import { hasPermission } from './permissions'
import { fieldLabel, isNotFound } from './problem'
import { ProblemError } from '@owletly/sdk'
import { shortRef, taxField } from './labels'
import { draftFromProduct, draftToInput, draftToPatch, emptyDraft, normalizeCode, patchHasChanges, validateDraft, variantMatrix } from './productDraft'
import type { Product } from '@owletly/sdk/modules/stock'

describe('season', () => {
  it('reports a wrap-around season as one run', () => {
    expect(seasonRuns([1, 2, 11, 12])).toEqual([[11, 2]])
    expect(formatSeason([11, 12, 1, 2])).toBe('Nov–Feb')
    expect(wrapsYear([12, 1, 2])).toBe(true)
    expect(wrapsYear([6, 7, 8, 9])).toBe(false)
  })
  it('formats simple, split, single and full seasons', () => {
    expect(formatSeason([6, 7, 8, 9])).toBe('Jun–Sep')
    expect(formatSeason([1, 3, 4])).toBe('Jan, Mar–Apr')
    expect(formatSeason([5])).toBe('May')
    expect(formatSeason([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12])).toBe('All year')
    expect(formatSeason([])).toBe('')
    expect(formatSeason([2, 2, 13, 0])).toBe('Feb')
  })
  it('describes the off season', () => {
    expect(formatOffSeason([11, 12, 1, 2])).toBe('Mar–Oct')
    expect(formatOffSeason([6, 7, 8, 9])).toBe('Oct–May')
  })
  it('counts months until the season starts', () => {
    expect(monthsUntilSeason([11, 12, 1, 2], 11)).toBe(0)
    expect(monthsUntilSeason([11, 12, 1, 2], 3)).toBe(8)
    expect(monthsUntilSeason([], 3)).toBeNull()
  })
  it('toggles and ranges across December', () => {
    expect(toggleMonth([11, 12], 1)).toEqual([1, 11, 12])
    expect(toggleMonth([1, 11, 12], 11)).toEqual([1, 12])
    expect(monthRange(11, 2)).toEqual([11, 12, 1, 2])
    expect(monthRange(3, 3)).toEqual([3])
  })
})

describe('Dhaka dates', () => {
  it('converts instants to Dhaka wall clock and back', () => {
    expect(toDhakaInput('2026-11-30T18:00:00Z')).toBe('2026-12-01T00:00')
    expect(fromDhakaInput('2026-12-01T00:00')).toBe('2026-12-01T00:00:00+06:00')
    expect(new Date(fromDhakaInput('2026-12-01T00:00')!).toISOString()).toBe('2026-11-30T18:00:00.000Z')
    expect(fromDhakaInput('nope')).toBeNull()
    expect(toDhakaInput(null)).toBe('')
  })
  it('reads Dhaka dates and months near midnight UTC', () => {
    expect(dhakaDate('2026-12-31T19:00:00Z')).toBe('2027-01-01')
    expect(dhakaMonth('2026-12-31T19:00:00Z')).toBe(1)
    expect(monthStart('2026-11-28T06:00:00Z', 2)).toBe('2027-01-01')
  })
  it('does calendar arithmetic', () => {
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(daysBetween('2026-11-28', '2027-04-14')).toBe(137)
  })
  it('formats TTL countdowns', () => {
    expect(formatCountdown(0)).toBe('now')
    expect(formatCountdown(61_000)).toBe('01:01')
    expect(formatCountdown(3_600_000 * 5 + 60_000 * 7)).toBe('5 h 07 min')
    expect(formatCountdown(86_400_000 * 3)).toBe('3 days')
  })
})

describe('quantities', () => {
  it('sums decimal strings without drift', () => {
    expect(sumQty(['0.1', '0.2', '0.0001'])).toBe(0.3001)
    expect(sumQty(['12', '-3', null, undefined])).toBe(9)
  })
  it('formats with lakh grouping and trims decimals', () => {
    expect(formatQty('125000')).toBe('1,25,000')
    expect(formatQty('1.5000')).toBe('1.5')
    expect(formatQty('-3')).toBe('-3')
    expect(formatQty('0.0625')).toBe('0.0625')
  })
  it('parses typed quantities, Bengali digits included', () => {
    expect(parseQtyInput('১২')).toBe('12')
    expect(parseQtyInput('1,200')).toBe('1200')
    expect(parseQtyInput('1.23456')).toBeNull()
    expect(parseQtyInput('-2')).toBeNull()
    expect(parseQtyInput('-2', { allowNegative: true })).toBe('-2')
    expect(parseQtyInput('0')).toBeNull()
    expect(parseQtyInput('0', { allowZero: true })).toBe('0')
  })
})

describe('permissions and labels', () => {
  it('matches wildcards', () => {
    expect(hasPermission(['*'], 'stock.move.manage')).toBe(true)
    expect(hasPermission(['stock.*'], 'stock.move.manage')).toBe(true)
    expect(hasPermission(['stock.read'], 'stock.move.manage')).toBe(false)
    expect(hasPermission(['*.read'], 'stock.read')).toBe(true)
    expect(hasPermission(undefined, 'stock.read')).toBe(false)
  })
  it('labels fields and refs', () => {
    expect(fieldLabel('lines.0.qty')).toBe('Line 1 qty')
    expect(fieldLabel('address.post_code')).toBe('Address post code')
    expect(shortRef('order:01a21fb2-7857-70a0-9b3c-19ff0a3b5a61')).toBe('Order 01a21fb2')
    expect(shortRef('order:01a21fb2-7857-70a0-9b3c-19ff0a3b5a61:rma:01a21fb4-c7a2-770b-91c6-77dfc0e01a80')).toBe('Order 01a21fb2 return 01a21fb4')
    expect(shortRef('SEED-OPENING-MAIN')).toBe('SEED-OPENING-MAIN')
  })
})


const hoodie: Product = {
  id: 'p1',
  sku: 'DT-HOOD-001',
  name: 'Winter Hoodie',
  name_bn: 'শীতের হুডি',
  description: '',
  category_id: 'c1',
  parent_id: null,
  attributes: {},
  type: 'stockable',
  uom: 'pcs',
  list_price_minor: 185000,
  cost_minor: 105000,
  currency: 'BDT',
  tax_rate_bp: 0,
  barcode: null,
  tracking: 'none',
  images: [],
  codes: ['A2'],
  is_seasonal: true,
  active_months: [1, 2, 11, 12],
  off_season_price_minor: 129000,
  off_season_behavior: 'off_season_price',
  variant_count: 6,
  version: 3,
  created_at: '',
  updated_at: '',
  archived_at: null,
}

describe('product draft', () => {
  it('round-trips a product with no changes', () => {
    const patch = draftToPatch(draftFromProduct(hoodie), hoodie)
    expect(patchHasChanges(patch)).toBe(false)
    expect(patch.version).toBe(3)
  })
  it('sends only what changed, in paisa', () => {
    const d = { ...draftFromProduct(hoodie), list_price: '1,750', active_months: [12, 1, 2], off_season_price: '' }
    const patch = draftToPatch(d, hoodie, false)
    expect(patch).toEqual({ version: 3, list_price_minor: 175000, active_months: [1, 2, 12], clear_off_season_price: true, apply_to_variants: false })
  })
  it('normalises live codes', () => {
    expect(normalizeCode(' #a১২ ')).toBe('A12')
  })
  it('builds a create input with a size × colour matrix', () => {
    const d = { ...emptyDraft(), sku: 'X-1', name: 'Tee', list_price: '450', sizes: ['M', 'L'], colours: ['Black'] }
    const input = draftToInput(d, 'BDT')
    expect(input.list_price_minor).toBe(45000)
    expect(input.variants).toEqual([{ attributes: { size: 'M', color: 'Black' } }, { attributes: { size: 'L', color: 'Black' } }])
    expect(variantMatrix([], [])).toEqual([])
  })
  it('leaves the currency to the server (BUG-0490: an AU workspace got BDT products)', () => {
    const input = draftToInput({ ...emptyDraft(), sku: 'AU-1', name: 'Tee', list_price: '45' }, 'AUD')
    expect('currency' in input).toBe(false)
  })
  it('validates before the server does', () => {
    const e = validateDraft({ ...emptyDraft(), list_price: 'abc', is_seasonal: true, active_months: [] }, 'BDT')
    expect(Object.keys(e).sort()).toEqual(['active_months', 'list_price_minor', 'name', 'sku'])
  })
  // BUG-1024: product money was always parsed as taka (two decimals) and the messages said "in taka"
  it('reads and writes money in the product’s currency, the workspace’s for a new product', () => {
    const base = { ...emptyDraft(), sku: 'X-1', name: 'Tee' }
    expect(draftToInput({ ...base, list_price: '1450' }, 'JPY').list_price_minor).toBe(1450)
    expect(draftToInput({ ...base, list_price: '12.50', cost: 'A$7.25' }, 'AUD')).toMatchObject({ list_price_minor: 1250, cost_minor: 725 })
    // yen has no decimals: 12.50 is not an amount there
    expect(validateDraft({ ...base, list_price: '12.50' }, 'JPY').list_price_minor).toBe('Enter an amount, like 1450 or 1,450.')
    const aud = validateDraft({ ...base, list_price: 'abc', cost: '-3' }, 'AUD')
    expect(aud).toMatchObject({ list_price_minor: 'Enter an amount, like 1450 or 1,450.50.', cost_minor: 'Enter an amount, like 900 or 900.50.' })
    expect(JSON.stringify(aud)).not.toMatch(/taka/)
    // an existing product round-trips in its own currency
    const yen = { ...hoodie, currency: 'JPY', list_price_minor: 4500, cost_minor: 2000, off_season_price_minor: 3900 }
    expect(draftFromProduct(yen)).toMatchObject({ list_price: '4500', cost: '2000', off_season_price: '3900' })
    expect(patchHasChanges(draftToPatch(draftFromProduct(yen), yen))).toBe(false)
    expect(draftToPatch({ ...draftFromProduct(yen), list_price: '4,800' }, yen, false)).toEqual({ version: 3, list_price_minor: 4800, apply_to_variants: false })
    const au = { ...hoodie, currency: 'AUD', list_price_minor: 4550, cost_minor: 2000, off_season_price_minor: null }
    expect(draftFromProduct(au)).toMatchObject({ list_price: '45.50', cost: '20', off_season_price: '' })
  })
})

describe('walkthrough fixes', () => {
  it('says "unit" only for exactly one', () => {
    expect(formatUnits(1)).toBe('1 unit')
    expect(formatUnits('1')).toBe('1 unit')
    expect(formatUnits(3)).toBe('3 units')
    expect(formatUnits('1.5')).toBe('1.5 units')
    expect(formatUnits(0)).toBe('0 units')
  })
  it('treats only a 404 as not found', () => {
    expect(isNotFound(new ProblemError({ type: 'about:blank', title: 'Not Found', status: 404, code: 'not_found' }))).toBe(true)
    expect(isNotFound(new ProblemError({ type: 'about:blank', title: 'Conflict', status: 409, code: 'version_conflict' }))).toBe(false)
    expect(isNotFound(new Error('boom'))).toBe(false)
  })
  it('stamps Dhaka wall-clock time for references, not UTC', () => {
    // 11:12 UTC is 17:12 in Dhaka
    expect(toDhakaInput('2026-11-28T11:12:00Z').slice(2).replace(/[-:T]/g, '')).toBe('2611281712')
  })
})

// BUG-1067: the product form's tax field follows the workspace's regime instead of saying VAT and Mushak 6.3 everywhere
describe('taxField', () => {
  it('names the tax by the country-locked regime', () => {
    expect(taxField('BD')).toEqual({ label: 'VAT', help: 'Percent, for invoices and Mushak 6.3.' })
    expect(taxField('au').label).toBe('GST')
    expect(taxField('au').help).not.toMatch(/Mushak/)
    expect(taxField('US')).toEqual({ label: 'Tax', help: 'Percent, for invoices.' })
    expect(taxField(undefined).label).toBe('Tax')
  })
})
