import { describe, expect, it } from 'vitest'
import { niceCeil, stackSegments } from './MonthlyColumns'

describe('stacked monthly columns (bKash and Nagad in one column)', () => {
  it('stacks positives up and negatives down, each in series order, skipping zeros', () => {
    expect(stackSegments([300, 0, 200])).toEqual([
      { index: 0, from: 0, to: 300 },
      { index: 2, from: 300, to: 500 },
    ])
    expect(stackSegments([100, -40, -10])).toEqual([
      { index: 0, from: 0, to: 100 },
      { index: 1, from: 0, to: -40 },
      { index: 2, from: -40, to: -50 },
    ])
    expect(stackSegments([0, 0])).toEqual([])
  })

  it('rounds the axis top to a nice step', () => {
    expect(niceCeil(1_542_000)).toBe(2_000_000)
    expect(niceCeil(0)).toBe(1)
    expect(niceCeil(240)).toBe(250)
  })
})
