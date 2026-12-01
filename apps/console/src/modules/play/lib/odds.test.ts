import { describe, expect, it } from 'vitest'
import { cryptoIntn, fit, gammaQ, oddsOf, simulate, type OddsPrize } from './odds'

const prize = (id: string, weight: number, extra: Partial<OddsPrize> = {}): OddsPrize => ({
  id,
  label: id,
  type: 'percent_off',
  weight,
  active: true,
  max_awards: null,
  awarded_count: 0,
  expected_cost_minor: 10000,
  ...extra,
})

/** A deterministic generator: cycles through 0..max-1 so every roll is hit equally often. */
function cycling() {
  let i = 0
  return (max: number) => i++ % max
}

describe('oddsOf', () => {
  it('turns weights into chances over the prizes that can come up', () => {
    const o = oddsOf([prize('a', 30), prize('b', 70, { type: 'nothing', expected_cost_minor: 0 })])
    expect(o.chance.get('a')).toBeCloseTo(0.3)
    expect(o.chance.get('b')).toBeCloseTo(0.7)
    expect(o.winChance).toBeCloseTo(0.3)
    expect(o.costPerPlay).toBeCloseTo(3000)
  })

  it('drops inactive, zero-weight, sold-out and over-budget prizes and renormalises the rest', () => {
    const o = oddsOf(
      [
        prize('off', 10, { active: false }),
        prize('zero', 0),
        prize('gone', 10, { max_awards: 2, awarded_count: 2 }),
        prize('dear', 10, { expected_cost_minor: 50000 }),
        prize('cheap', 10, { expected_cost_minor: 100 }),
        prize('free', 10, { type: 'nothing', expected_cost_minor: 0 }),
      ],
      1000,
    )
    expect(o.excluded.get('off')).toBe('inactive')
    expect(o.excluded.get('zero')).toBe('zero_weight')
    expect(o.excluded.get('gone')).toBe('stock')
    expect(o.excluded.get('dear')).toBe('budget')
    expect(o.chance.get('cheap')).toBeCloseTo(0.5)
    expect(o.chance.get('free')).toBeCloseTo(0.5)
    expect(o.totalWeight).toBe(20)
  })

  it('a zero budget still lets free prizes come up', () => {
    const o = oddsOf([prize('a', 10), prize('free', 10, { type: 'nothing', expected_cost_minor: 0 })], 0)
    expect(o.chance.get('a')).toBe(0)
    expect(o.chance.get('free')).toBe(1)
  })
})

describe('statistics', () => {
  it('gammaQ matches known χ² tail probabilities', () => {
    // χ²(df=1) = 3.841 → p 0.05; χ²(df=3) = 7.815 → p 0.05; χ²(df=10) = 23.209 → p 0.01
    expect(gammaQ(0.5, 3.841 / 2)).toBeCloseTo(0.05, 3)
    expect(gammaQ(1.5, 7.815 / 2)).toBeCloseTo(0.05, 3)
    expect(gammaQ(5, 23.209 / 2)).toBeCloseTo(0.01, 3)
  })

  it('fit accepts counts that match the chances and flags ones that do not', () => {
    const ok = fit([300, 250, 200, 250], [0.3, 0.25, 0.2, 0.25])
    expect(ok.chi2).toBe(0)
    expect(ok.p).toBeCloseTo(1)
    expect(ok.tooFew).toBe(false)
    const bad = fit([600, 150, 100, 150], [0.3, 0.25, 0.2, 0.25])
    expect(bad.p).toBeLessThan(0.001)
    expect(bad.outliers).toContain(0)
  })

  it('fit says "too few" when any expected count is below five', () => {
    expect(fit([3, 2, 1, 2], [0.3, 0.25, 0.2, 0.25]).tooFew).toBe(true)
    expect(fit([0, 0], [0.5, 0.5]).tooFew).toBe(true)
  })
})

describe('simulate', () => {
  it('maps rolls to prizes by cumulative weight in display order (like the server)', () => {
    const r = simulate([prize('a', 1), prize('b', 3)], 400, { respectLimits: false, budgetLeft: null, intn: cycling() })
    expect(r.draws.get('a')).toBe(100)
    expect(r.draws.get('b')).toBe(300)
    expect(r.spent).toBe(400 * 10000)
  })

  it('with limits, stock runs out and the plays that follow are refused once nothing is left', () => {
    const r = simulate([prize('a', 1, { max_awards: 3 }), prize('b', 1, { max_awards: 2 })], 10, { respectLimits: true, budgetLeft: null, intn: cycling() })
    expect(r.draws.get('a')).toBe(3)
    expect(r.draws.get('b')).toBe(2)
    expect(r.refused).toBe(5)
    expect(r.firstDepletionAt).not.toBeNull()
  })

  it('never spends past the budget', () => {
    const r = simulate([prize('a', 1, { expected_cost_minor: 300 }), prize('free', 1, { type: 'nothing', expected_cost_minor: 0 })], 1000, {
      respectLimits: true,
      budgetLeft: 1000,
      intn: cycling(),
    })
    expect(r.spent).toBeLessThanOrEqual(1000)
    expect(r.draws.get('a')).toBe(3)
    expect(r.refused).toBe(0)
  })

  it('cryptoIntn stays in range', () => {
    const intn = cryptoIntn()
    for (let i = 0; i < 2000; i++) {
      const v = intn(7)
      expect(v).toBeGreaterThanOrEqual(0)
      expect(v).toBeLessThan(7)
    }
  })
})
