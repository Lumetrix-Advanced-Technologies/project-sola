import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  currencySymbol,
  formatCompactNumber,
  formatDateTime,
  formatMoney,
  formatMoneyCompact,
  formatPercent,
  formatRelative,
  groupDigits,
  parseMoneyInput,
  toBengaliDigits,
  toMinorBigInt,
} from './format'

// the repository root (packages/ui/src/lib → four levels up), for the brand guidelines
const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../../..')

describe('groupDigits', () => {
  it('groups lakh/crore style (3 then 2s)', () => {
    expect(groupDigits('1', 'indian')).toBe('1')
    expect(groupDigits('999', 'indian')).toBe('999')
    expect(groupDigits('1000', 'indian')).toBe('1,000')
    expect(groupDigits('100000', 'indian')).toBe('1,00,000')
    expect(groupDigits('1234567', 'indian')).toBe('12,34,567')
    expect(groupDigits('123456789', 'indian')).toBe('12,34,56,789')
  })
  it('groups international style (3s)', () => {
    expect(groupDigits('1234567', 'international')).toBe('1,234,567')
  })
})

describe('formatMoney (minor units)', () => {
  it('formats BDT with ৳ and lakh/crore grouping', () => {
    expect(formatMoney(12345678)).toBe('৳1,23,456.78')
    expect(formatMoney(0)).toBe('৳0.00')
    expect(formatMoney(5)).toBe('৳0.05')
    expect(formatMoney(100)).toBe('৳1.00')
    expect(formatMoney(1_00_00_000_00)).toBe('৳1,00,00,000.00') // one crore taka
  })

  it('handles negatives and explicit signs', () => {
    expect(formatMoney(-50000)).toBe('-৳500.00')
    expect(formatMoney(-50000, { fraction: 'auto' })).toBe('-৳500')
    expect(formatMoney(500, { signDisplay: 'always' })).toBe('+৳5.00')
    expect(formatMoney(0, { signDisplay: 'always' })).toBe('৳0.00')
  })

  it('fraction modes', () => {
    expect(formatMoney(150000, { fraction: 'auto' })).toBe('৳1,500')
    expect(formatMoney(150050, { fraction: 'auto' })).toBe('৳1,500.50')
    expect(formatMoney(150099, { fraction: 'never' })).toBe('৳1,500')
  })

  it('is exact beyond Number.MAX_SAFE_INTEGER (bigint and string input)', () => {
    expect(formatMoney(1234567890123n)).toBe('৳12,34,56,78,901.23')
    expect(formatMoney('9007199254740993')).toBe('৳9,00,71,99,25,47,409.93')
    expect(formatMoney(' 42 ')).toBe('৳0.42')
  })

  it('other currencies use their exponent, symbol and international grouping', () => {
    expect(formatMoney(123456789, { currency: 'USD' })).toBe('$1,234,567.89')
    expect(formatMoney(1500, { currency: 'JPY' })).toBe('¥1,500')
    expect(formatMoney(1234567, { currency: 'KWD' })).toBe('KWD 1,234.567')
    expect(formatMoney(12345678, { currency: 'inr' })).toBe('₹1,23,456.78')
    expect(formatMoney(12345678, { grouping: 'international' })).toBe('৳123,456.78')
  })

  // BUG-0466: billing sells in AUD, which showed as "AUD 59" next to "$12"
  it('the other dollars carry their country symbol', () => {
    expect(formatMoney(5900, { currency: 'AUD', fraction: 'auto' })).toBe('A$59')
    expect(formatMoney(2950, { currency: 'AUD' })).toBe('A$29.50')
    expect(currencySymbol('aud')).toBe('A$')
    expect(currencySymbol('NZD')).toBe('NZ$')
    expect(currencySymbol('CAD')).toBe('CA$')
    expect(currencySymbol('SGD')).toBe('S$')
    expect(formatMoney(1200, { currency: 'USD', fraction: 'auto' })).toBe('$12')
    expect(currencySymbol('CHF')).toBe('CHF ') // unknown: the code
  })

  it('Bengali numerals', () => {
    expect(formatMoney(150000, { numerals: 'beng' })).toBe('৳১,৫০০.০০')
    expect(toBengaliDigits('2026')).toBe('২০২৬')
  })

  it('rejects non-integer garbage instead of guessing', () => {
    expect(() => formatMoney(Number.NaN)).toThrow(RangeError)
    expect(() => formatMoney(Number.POSITIVE_INFINITY)).toThrow(RangeError)
    expect(() => formatMoney('12.50')).toThrow(RangeError)
    expect(() => formatMoney('abc')).toThrow(RangeError)
    expect(toMinorBigInt(1.4)).toBe(1n) // fractional paisa rounds, never silently scales
  })
})

describe('formatMoneyCompact', () => {
  it('uses lakh/crore for BDT', () => {
    expect(formatMoneyCompact(95000)).toBe('৳950')
    expect(formatMoneyCompact(1250000)).toBe('৳12.5K')
    expect(formatMoneyCompact(42000000)).toBe('৳4.2 lakh')
    expect(formatMoneyCompact(1350000000)).toBe('৳1.35 crore')
    expect(formatMoneyCompact(-42000000)).toBe('-৳4.2 lakh')
  })
  it('uses K/M/B elsewhere', () => {
    expect(formatMoneyCompact(250000000, { currency: 'USD' })).toBe('$2.5M')
  })
})

describe('parseMoneyInput', () => {
  it('parses major-unit text into minor units', () => {
    expect(parseMoneyInput('1,234.5')).toBe(123450n)
    expect(parseMoneyInput('৳ 1,23,456.78')).toBe(12345678n)
    expect(parseMoneyInput('১২৩')).toBe(12300n)
    expect(parseMoneyInput('-5')).toBe(-500n)
    expect(parseMoneyInput('1500', 'JPY')).toBe(1500n)
  })
  it('returns null for invalid input or too many decimals', () => {
    expect(parseMoneyInput('1.234')).toBeNull()
    expect(parseMoneyInput('abc')).toBeNull()
    expect(parseMoneyInput('')).toBeNull()
    expect(parseMoneyInput('1.2.3')).toBeNull()
  })
})

describe('dates in Asia/Dhaka', () => {
  it('formats in UTC+6 regardless of the machine zone', () => {
    expect(formatDateTime('2026-11-17T09:04:00Z', 'datetime')).toBe('17 Nov 2026, 3:04 pm')
    expect(formatDateTime('2026-11-17T09:04:00Z', 'time')).toBe('3:04 pm')
    // 20:30 UTC is already the next day in Dhaka
    expect(formatDateTime('2026-11-17T20:30:00Z', 'date')).toBe('18 Nov 2026')
    expect(formatDateTime('2026-11-17T20:30:05Z', 'iso')).toBe('2026-11-18T02:30:05+06:00')
  })
  it('handles invalid input', () => {
    expect(formatDateTime('not a date')).toBe('—')
  })
  // BUG-0458: bn-BD printed "৮:০৮ PM"; Bengali copy names the time of day (brand guidelines §8.3, §8.4)
  it('Bengali times say সকাল / দুপুর / বিকেল / সন্ধ্যা / রাত, never AM/PM', () => {
    const bn = { locale: 'bn-BD' }
    expect(formatDateTime('2026-12-02T14:08:00Z', 'time', bn)).toBe('৮:০৮ রাত') // 20:08 in Dhaka
    expect(formatDateTime('2026-12-02T00:08:00Z', 'time', bn)).toBe('৬:০৮ সকাল')
    expect(formatDateTime('2026-12-02T07:08:00Z', 'time', bn)).toBe('১:০৮ দুপুর')
    expect(formatDateTime('2026-12-02T10:08:00Z', 'time', bn)).toBe('৪:০৮ বিকেল')
    expect(formatDateTime('2026-12-02T12:30:00Z', 'time', bn)).toBe('৬:৩০ সন্ধ্যা')
    const dt = formatDateTime('2026-12-02T14:08:00Z', 'datetime', bn)
    expect(dt).toContain('২০২৬')
    expect(dt).toMatch(/৮:০৮ রাত$/)
    for (const s of [dt, formatDateTime('2026-12-02T03:00:00Z', 'time', { locale: 'bn' })]) expect(s).not.toMatch(/AM|PM|[0-9]/i)
    // English keeps its am/pm
    expect(formatDateTime('2026-12-02T14:08:00Z', 'time', { locale: 'en-GB' })).toBe('8:08 pm')
  })
  // BUG-0458 (review): the guidelines and JSDoc said "৩:০৪ বিকেল", which formatDateTime never prints (CLDR calls 12–16
  // দুপুর). Copywriters follow brand guidelines §8.4, so its examples and hours are checked against the code here.
  it('Bengali times match the examples and hours of brand guidelines §8.4', () => {
    const at = (h: number, m: number) => new Date(Date.UTC(2026, 11, 2, h - 6, m)) // h:m in Dhaka
    const bn = (h: number, m: number) => formatDateTime(at(h, m), 'time', { locale: 'bn-BD' })
    const doc = readFileSync(resolve(ROOT, 'kb/brand/brand-guidelines.md'), 'utf8')
    const start = doc.indexOf('### 8.4')
    const section = doc.slice(start, doc.indexOf('\n#', start + 1))
    const examples = [...section.matchAll(/`(\d{1,2}):(\d\d) (am|pm)` \/ `([^`]+)`/g)]
    expect(examples.length).toBeGreaterThanOrEqual(2)
    for (const [, hh, mm, ap, bangla] of examples) {
      const h = (Number(hh) % 12) + (ap === 'pm' ? 12 : 0)
      expect(formatDateTime(at(h, Number(mm)), 'time', { locale: 'en-GB' })).toBe(`${hh}:${mm} ${ap}`)
      expect(bn(h, Number(mm))).toBe(bangla)
    }
    const hours = [...section.matchAll(/([\p{L}\p{M}]+) (\d\d):00–(\d\d):00/gu)]
    expect(hours.map(([, word]) => word)).toEqual(['ভোর', 'সকাল', 'দুপুর', 'বিকেল', 'সন্ধ্যা', 'রাত'])
    for (const [, word, from, to] of hours) {
      for (let h = Number(from); h !== Number(to); h = (h + 1) % 24) {
        expect(bn(h, 0)).toMatch(new RegExp(` ${word}$`))
        expect(bn(h, 59)).toMatch(new RegExp(` ${word}$`))
      }
    }
  })
  it('relative times', () => {
    const now = new Date('2026-11-17T12:00:00Z')
    expect(formatRelative(new Date('2026-11-17T11:59:40Z'), now)).toBe('just now')
    expect(formatRelative(new Date('2026-11-17T11:55:00Z'), now)).toBe('5 min ago')
    expect(formatRelative(new Date('2026-11-17T14:00:00Z'), now)).toBe('in 2 h')
    expect(formatRelative(new Date('2026-11-14T12:00:00Z'), now)).toBe('3 days ago')
  })
})

describe('numbers', () => {
  it('percent and compact', () => {
    expect(formatPercent(0.124, 1, true)).toBe('+12.4%')
    expect(formatPercent(-0.05, 1, true)).toBe('-5%')
    expect(formatCompactNumber(1284)).toBe('1,284')
    expect(formatCompactNumber(12900)).toBe('12.9K')
    expect(formatCompactNumber(4_200_000)).toBe('4.2M')
  })
})
