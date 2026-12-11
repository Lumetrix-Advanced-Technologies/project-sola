// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { formatPrice } from './quote'

describe('prices on the page', () => {
  it('formats each currency the way its buyers read it', () => {
    expect(formatPrice(129_000, 'BDT')).toBe('Tk 1,290')
    expect(formatPrice(14_900_000, 'BDT')).toBe('Tk 1,49,000')
    expect(formatPrice(150, 'BDT')).toBe('Tk 1.50')
    expect(formatPrice(11_800, 'USD')).toBe('US$118')
    expect(formatPrice(178_000, 'AUD')).toBe('A$1,780')
    expect(formatPrice(2_950, 'AUD')).toBe('A$29.50')
    expect(formatPrice(4, 'USD')).toBe('US$0.04')
    expect(formatPrice(0, 'BDT')).toBe('Tk 0')
  })
})
