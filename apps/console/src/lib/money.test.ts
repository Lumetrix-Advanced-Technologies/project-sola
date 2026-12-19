import { describe, expect, it } from 'vitest'
import { amountExample, amountText, currencyMark, parseAmount } from './money'

// BUG-1024: stock and sales typed every amount as taka (a fixed ৳, two decimals, "in taka" messages)
describe('money typed in the record’s or the workspace’s currency', () => {
  it('marks the input with the currency’s own sign', () => {
    expect(currencyMark('BDT')).toBe('৳')
    expect(currencyMark('AUD')).toBe('A$')
    expect(currencyMark('jpy')).toBe('¥')
    expect(currencyMark('MYR')).toBe('MYR')
  })

  it('parses major units into the currency’s minor units', () => {
    expect(parseAmount('1,450', 'BDT')).toBe(145_000)
    expect(parseAmount('৳ 70', 'BDT')).toBe(7_000)
    expect(parseAmount('১৪৫০', 'BDT')).toBe(145_000)
    expect(parseAmount('12.50', 'AUD')).toBe(1_250)
    expect(parseAmount('A$12.5', 'AUD')).toBe(1_250)
    expect(parseAmount('1450', 'JPY')).toBe(1_450)
    // yen has no decimals; taka has two
    expect(parseAmount('12.50', 'JPY')).toBeNull()
    expect(parseAmount('1.505', 'BDT')).toBeNull()
    expect(parseAmount('', 'AUD')).toBeNull()
    expect(parseAmount('-5', 'AUD')).toBeNull()
    expect(parseAmount('abc', 'AUD')).toBeNull()
  })

  it('writes minor units back as editable text', () => {
    expect(amountText(145_050, 'BDT')).toBe('1450.50')
    expect(amountText(145_000, 'BDT')).toBe('1450')
    expect(amountText(1_250, 'AUD')).toBe('12.50')
    expect(amountText(1_450, 'JPY')).toBe('1450')
    expect(amountText(-50, 'AUD')).toBe('-0.50')
    expect(amountText(null, 'AUD')).toBe('')
    expect(parseAmount(amountText(98_765, 'AUD'), 'AUD')).toBe(98_765)
  })

  it('gives an example in the currency’s format, never a currency name', () => {
    expect(amountExample('BDT')).toBe('like 1450 or 1,450.50')
    expect(amountExample('JPY')).toBe('like 1450 or 1,450')
    expect(amountExample('AUD', 70)).toBe('like 70 or 70.50')
    expect(amountExample('JPY', 70)).toBe('like 70')
  })
})
