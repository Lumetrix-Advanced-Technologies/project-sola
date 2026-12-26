import { describe, expect, it } from 'vitest'
import type { PosDay, PosDayFigures } from '@owletly/sdk/modules/pos'
import { branchRows, posDayVerdict, posMethodLabel, varianceText } from './posDay'

const fig = (o: Partial<PosDayFigures> = {}): PosDayFigures => ({
  branch_id: null,
  branch_name: '',
  sessions: 1,
  open_sessions: 0,
  sales_count: 3,
  sales_minor: 430_000,
  returns_count: 0,
  refunds_minor: 0,
  net_minor: 430_000,
  till_cash_minor: 150_000,
  recorded_receipts_minor: 280_000,
  difference_minor: 0,
  reconciled: true,
  confirmed_minor: 0,
  confirmed_count: 0,
  awaiting_minor: 280_000,
  awaiting_count: 2,
  expected_cash_minor: 350_000,
  counted_cash_minor: 350_000,
  variance_minor: 0,
  oversold_sales: 0,
  late_sales: 0,
  methods: [],
  ...o,
})

describe('POS day wording (B5)', () => {
  it('tells an empty day, a day off by an amount, a reconciled day awaiting statements and a confirmed one apart', () => {
    expect(posDayVerdict(fig({ sessions: 0 }), 'BDT')).toMatchObject({ tone: 'neutral', label: 'No sessions' })
    const off = posDayVerdict(fig({ reconciled: false, difference_minor: -50_000, recorded_receipts_minor: 330_000 }), 'BDT')
    expect(off.tone).toBe('down')
    expect(off.label).toMatch(/^Off by .*500/)
    expect(off.detail).toMatch(/report it/)
    const pending = posDayVerdict(fig(), 'BDT')
    expect(pending).toMatchObject({ tone: 'degraded', label: 'Reconciled, statements pending' })
    expect(pending.detail).toMatch(/^2 wallet or card receipts .*2,800/)
    expect(posDayVerdict(fig({ awaiting_count: 1, awaiting_minor: 1 }), 'BDT').detail).toMatch(/^1 wallet or card receipt \(/)
    expect(posDayVerdict(fig({ awaiting_count: 0, awaiting_minor: 0, confirmed_count: 2 }), 'BDT')).toMatchObject({ tone: 'ok', label: 'Reconciled' })
  })

  it('labels methods, words the variance and lists branches only when there are several', () => {
    expect(posMethodLabel('merchant_bkash_qr')).toBe('bKash (merchant’s own QR)')
    expect(posMethodLabel('something_new')).toBe('something_new')
    expect(varianceText(0, 'BDT')).toBe('none')
    expect(varianceText(-500, 'BDT')).toMatch(/5 short$/)
    expect(varianceText(1200, 'BDT')).toMatch(/12 over$/)
    const day = (n: number): PosDay => ({ date: '2026-12-25', timezone: 'Asia/Dhaka', currency: 'BDT', statements_available: true, total: fig(),
      branches: Array.from({ length: n }, (_, i) => fig({ branch_id: `b${i}`, branch_name: `B${i}` })) })
    expect(branchRows(day(1))).toEqual([])
    expect(branchRows(day(2)).map((b) => b.branch_name)).toEqual(['B0', 'B1'])
  })
})
