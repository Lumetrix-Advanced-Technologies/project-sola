import { describe, expect, it } from 'vitest'
import { PricingError, allocate, formatQty, lineTax, parseQty, parseSignedQty, priceCart } from './pricing'
import { quickTenders, settle } from './tender'

const INCL = { vat_inclusive: true, rounding: 'half_up' }
const EXCL = { vat_inclusive: false, rounding: 'half_up' }
const line = (unit: number, qty: string | number, bp: number, discount = 0, id = 'p') => ({ productId: id, qty, unitPriceMinor: unit, discountMinor: discount, taxRateBp: bp })

// The same cases as sales' pricing_test.go: the till must show what sales will record (B4, offline sales).
describe('priceCart mirrors sales’ computePricing', () => {
  it('VAT 15 % inclusive: 1,150 contains 150 exactly, the customer pays the shelf price', () => {
    const p = priceCart([line(115_000, 1, 1500)], 0, INCL)
    expect(p).toMatchObject({ subtotalMinor: 100_000, taxMinor: 15_000, totalMinor: 115_000, itemsTotalMinor: 115_000 })
    expect(p.taxes).toEqual([{ rateBp: 1500, baseMinor: 100_000, taxMinor: 15_000 }])
  })

  it('inclusive 7.5 % rounds half up per line (1,000 contains 69.767 → 70)', () => {
    expect(priceCart([line(1075, 1, 750)], 0, INCL).taxMinor).toBe(75)
    expect(priceCart([line(1000, 1, 750)], 0, INCL).taxMinor).toBe(70)
    expect(lineTax(1000n, 750, true, '')).toBe(70n) // banker's rounding of an unknown regime gives the same here
  })

  it('exclusive VAT is added on top', () => {
    const p = priceCart([line(100_000, 2, 1500)], 0, EXCL)
    expect(p).toMatchObject({ subtotalMinor: 200_000, taxMinor: 30_000, totalMinor: 230_000 })
  })

  it('allocates the order discount by line amount (largest remainder, ties to the first line) before VAT', () => {
    expect(allocate(100n, [1n, 1n, 1n])).toEqual([34n, 33n, 33n])
    expect(allocate(10n, [300n, 100n])).toEqual([8n, 2n])
    const p = priceCart([line(115_000, 1, 1500, 0, 'a'), line(23_000, 1, 1500, 0, 'b'), line(5000, 1, 0, 0, 'c')], 14_300, INCL)
    expect(p.lines.map((l) => l.orderDiscountMinor)).toEqual([11_500, 2300, 500])
    expect(p.totalMinor).toBe(143_000 - 14_300)
    expect(p.taxes.map((t) => t.rateBp)).toEqual([1500, 0]) // highest rate first, as the receipt lists them
    // VAT on what is left after the discount: 1,035 contains 135, 207 contains 27
    expect(p.lines.map((l) => l.taxMinor)).toEqual([13_500, 2700, 0])
    expect(p.taxes[0]).toEqual({ rateBp: 1500, baseMinor: 90_000 + 18_000, taxMinor: 16_200 })
  })

  it('a line discount, decimal quantities and what sales refuses', () => {
    const p = priceCart([line(12_000, '1.5', 0, 1000)], 0, INCL)
    expect(p.lines[0]).toMatchObject({ grossMinor: 18_000, amountMinor: 17_000, qty: '1.5' })
    expect(() => priceCart([line(100, 0, 0)], 0, INCL)).toThrow(PricingError)
    expect(() => priceCart([line(100, 1, 0, 200)], 0, INCL)).toThrow(/line discount/)
    expect(() => priceCart([line(100, 1, 0)], 101, INCL)).toThrow(/at most the items total/)
  })

  it('reads and writes quantities with four decimals', () => {
    expect(parseQty('2')).toBe(20_000n)
    expect(parseQty('0.0001')).toBe(1n)
    expect(parseQty('1.23456')).toBeNull()
    expect(parseQty('-1')).toBeNull()
    expect(parseSignedQty('-2.5')).toBe(-25_000n)
    expect(formatQty(15_000n)).toBe('1.5')
    expect(formatQty(-20_000n)).toBe('-2')
  })
})

// The server's change rule (pos domain.go settle).
describe('settle', () => {
  it('cash gives change from the last cash payment; card and bKash never do', () => {
    expect(settle(85_000, [{ method: 'cash', amount_minor: 100_000 }])).toMatchObject({ change: 15_000, applied: [85_000], problem: '' })
    expect(settle(250_000, [{ method: 'merchant_card_terminal', amount_minor: 200_000, reference: 'A1' }, { method: 'cash', amount_minor: 100_000 }])).toMatchObject({
      change: 50_000,
      applied: [200_000, 50_000],
    })
    expect(settle(100_000, [{ method: 'cash', amount_minor: 100_000 }, { method: 'cash', amount_minor: 20_000 }]).applied).toEqual([100_000, 0])
    expect(settle(99_000, [{ method: 'merchant_bkash_qr', amount_minor: 100_000, reference: 'TRX' }]).problem).toBe('change_without_cash')
    expect(settle(99_000, [{ method: 'cash', amount_minor: 50_000 }])).toMatchObject({ problem: 'underpaid', dueMinor: 49_000 })
    expect(settle(99_000, [{ method: 'merchant_bkash_qr', amount_minor: 99_000 }]).problem).toBe('reference_required')
  })

  it('offers the exact amount and the notes above it', () => {
    expect(quickTenders(84_000)).toEqual([84_000, 90_000, 100_000])
    expect(quickTenders(100_000)).toEqual([100_000])
  })
})
