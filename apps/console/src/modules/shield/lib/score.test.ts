import { describe, expect, it } from 'vitest'
import type { AssessmentInputs } from '@owletly/sdk/modules/shield'
import { bands, basisNote, breakdown, confidenceWord, decisionForScore, evidenceOf } from './score'
import { addDays, pct, readablePhone, signedPoints, weeklyWindows } from './format'
import { hasPermission } from './permissions'
import { allowedOverrides } from '../components/OverrideDialog'

const inputs = (over: Partial<AssessmentInputs> = {}): AssessmentInputs =>
  ({
    as_of: '2026-11-27T06:03:29Z',
    phone_hmac: 'x',
    network: { dnet_w: 1.79, rnet_w: 0, k_other_merchants: 2, suppressed: false, participation: true },
    courier: { dc: 36, rc: 0, providers: { steadfast: { delivered: 12, returned: 0 } } },
    local: { dl: 2, rl: 0 },
    blacklist_reports: 0,
    velocity_24h: 0,
    order: { amount_minor: 304000, currency: 'BDT', prepaid: false, first_order: false, address_quality: 0.9, address_parser: 'bd-v1', channel: 'web' },
    derived: { D: 40.79, R: 0, alpha: 1.08, beta: 4.92, base: 2.308, new_customer: false },
    ...over,
  }) as AssessmentInputs

describe('score bands', () => {
  it('splits 0–100 at the thresholds', () => {
    expect(bands(30, 70).map((b) => [b.decision, b.from, b.to])).toEqual([
      ['auto_approve', 0, 30],
      ['voice_confirm', 30, 70],
      ['advance_fee', 70, 100],
    ])
  })
  it('maps a score to its band like SRS-2 §5 step 6', () => {
    expect(decisionForScore(29)).toBe('auto_approve')
    expect(decisionForScore(30)).toBe('voice_confirm')
    expect(decisionForScore(69)).toBe('voice_confirm')
    expect(decisionForScore(70)).toBe('advance_fee')
    expect(decisionForScore(50, 20, 50)).toBe('advance_fee')
  })
})

describe('breakdown', () => {
  it('walks base → reasons → score in the given order and keeps 0-point reasons apart', () => {
    const b = breakdown(
      0.6966,
      [
        { code: 'POOR_ADDRESS', points: 8, detail: 'address quality 0.40 < 0.50' },
        { code: 'NEW_CUSTOMER', points: 0, detail: 'D+R = 0 < 1' },
        { code: 'LOYAL_CUSTOMER', points: -10, detail: '3 delivered' },
      ],
      68,
    )
    expect(b.base).toBeCloseTo(69.66, 2)
    expect(b.steps.map((s) => [s.reason.code, Math.round(s.start * 100) / 100, Math.round(s.end * 100) / 100])).toEqual([
      ['POOR_ADDRESS', 69.66, 77.66],
      ['LOYAL_CUSTOMER', 77.66, 67.66],
    ])
    expect(b.informational.map((r) => r.code)).toEqual(['NEW_CUSTOMER'])
    expect(b.raw).toBeCloseTo(67.66, 2)
    expect(b.adjusted).toBe(false)
  })
  it('flags clamping when the raw score leaves 0–100', () => {
    expect(breakdown(0.95, [{ code: 'BLACKLISTED', points: 30, detail: '' }], 100).adjusted).toBe(true)
    expect(breakdown(0.95, [{ code: 'BLACKLISTED', points: 30, detail: '' }], 100).clamped).toBe(true)
    expect(breakdown(0.085, [{ code: 'BLACKLISTED', points: 40, detail: '' }], 49).clamped).toBe(false)
    expect(breakdown(0.02, [{ code: 'LOYAL_CUSTOMER', points: -10, detail: '' }], 0).adjusted).toBe(true)
  })
})

describe('evidenceOf', () => {
  it('reads the snapshot and recovers the local weight', () => {
    const ev = evidenceOf(inputs({ derived: { D: 40.79, R: 0, alpha: 1.08, beta: 4.92, base: 2.3, new_customer: false } }))
    expect(ev.rows.map((r) => r.id)).toEqual(['network', 'courier', 'local'])
    expect(ev.rows[2]!.weight).toBe(1.5)
    expect(ev.k).toBeCloseTo(6)
    expect(ev.prior).toBeCloseTo(0.18)
    expect(ev.p).toBeCloseTo(1.08 / (40.79 + 6), 6)
  })
  it('survives an empty snapshot', () => {
    const ev = evidenceOf(undefined)
    expect(ev.D).toBe(0)
    expect(ev.R).toBe(0)
    expect(ev.p).toBeCloseTo(0.18)
    expect(ev.confidence).toBe(0)
  })
  it('explains a non-participating workspace', () => {
    const ev = evidenceOf(inputs({ network: { dnet_w: 0, rnet_w: 0, k_other_merchants: 0, suppressed: false, participation: false } }))
    expect(ev.rows[0]!.note).toMatch(/does not share/)
  })
})

describe('words', () => {
  it('describes confidence', () => {
    expect(confidenceWord(0)).toBe('No history')
    expect(confidenceWord(0.2)).toBe('Little history')
    expect(confidenceWord(0.5)).toBe('Some history')
    expect(confidenceWord(0.9)).toBe('Strong history')
  })
  it('explains a policy or rule decision only when it differs from the band', () => {
    expect(basisNote('score', 'voice_confirm', 40, 30, 70)).toBeNull()
    expect(basisNote('new_customer_policy', 'voice_confirm', 12, 30, 70)).toMatch(/new-customer policy/)
    expect(basisNote('blacklist_rule', 'advance_fee', 40, 30, 70)).toMatch(/two or more/)
  })
  it('formats points, percent and phones', () => {
    expect(signedPoints(8)).toBe('+8')
    expect(signedPoints(-10)).toBe('−10')
    expect(signedPoints(0)).toBe('0')
    expect(pct(0.2857)).toBe('28.6%')
    expect(pct(null)).toBe('—')
    expect(readablePhone('+8801811500008')).toBe('01811-500008')
  })
})

describe('day windows', () => {
  it('builds inclusive seven-day windows ending today, oldest first', () => {
    const w = weeklyWindows(3, '2026-11-28')
    expect(w.map((x) => [x.from, x.to])).toEqual([
      ['2026-11-08', '2026-11-14'],
      ['2026-11-15', '2026-11-21'],
      ['2026-11-22', '2026-11-28'],
    ])
    expect(addDays('2026-03-01', -1)).toBe('2026-02-28')
  })
})

describe('permissions and overrides', () => {
  it('matches exact, wildcard and module grants', () => {
    expect(hasPermission(['*'], 'shield.override')).toBe(true)
    expect(hasPermission(['shield.*'], 'shield.dispatch.manage')).toBe(true)
    expect(hasPermission(['shield.dispatch.*'], 'shield.dispatch.manage')).toBe(true)
    expect(hasPermission(['shield.dispatch.*'], 'shield.override')).toBe(false)
    expect(hasPermission(['*.read'], 'shield.read')).toBe(true)
    expect(hasPermission([], 'shield.read')).toBe(false)
  })
  it('offers only the overrides the server accepts from the order status', () => {
    expect(allowedOverrides('voice_confirming')).toEqual(['auto_approve', 'voice_confirm', 'advance_fee', 'cancel'])
    expect(allowedOverrides('advance_required')).toEqual(['auto_approve', 'advance_fee', 'cancel'])
    expect(allowedOverrides('ready_for_dispatch')).toEqual([])
  })
})
