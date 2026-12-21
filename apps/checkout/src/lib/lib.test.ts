import { describe, expect, it } from 'vitest'
import checkoutBn from '../checkout/copy.bn'
import checkoutEn from '../checkout/copy.en'
import { STATUS_COPY } from '../checkout/statusCopy'
import { FALLBACK_COPY } from '../components/Fallbacks'
import { PLAY_COPY } from '../play/copy'
import { SIM_COPY } from '../sim/copy'
import { centreAngle, segmentAt, slicePath, targetRotation, wrapLabel } from '../play/wheel'
import { TRY_COPY } from '../try/copy'
import { accessibleFill, contrastRatio, labelOn, luminance, parseHex } from './contrast'
import { SHARED } from './copy'
import { fmtFor } from './lang'
import { appPathOf, matchOrderToken, parseRoute } from './route'

describe('routes', () => {
  it('matches the three link shapes the backend issues', () => {
    expect(parseRoute('/o/abc123XYZ_-')).toEqual({ name: 'order', token: 'abc123XYZ_-' })
    expect(parseRoute('/try/AVjOmiXO/')).toEqual({ name: 'try', token: 'AVjOmiXO' })
    expect(parseRoute('/play/AQGiMIj2')).toEqual({ name: 'play', token: 'AQGiMIj2' })
    expect(parseRoute('/o/')).toEqual({ name: 'none' })
    expect(parseRoute('/x/abc123')).toEqual({ name: 'none' })
    expect(parseRoute('/o/abc/../x')).toEqual({ name: 'none' })
    expect(matchOrderToken('/o/abcd')).toBe('abcd')
  })
  it('serves every simulator TEST page link, the billing portal included (BUG-0492)', () => {
    // the shape owletly-core's simulator issues: sim_<base64url claims>.<base64url mac>, one path segment
    const portal = 'http://localhost:5175/pay/sim/sim_eyJ2IjoxLCJwIjoic3RyaXBlIiwiayI6InBvcnRhbCIsImwiOiJodHRwOi8vbG9jYWxob3N0OjUxNzMvYmlsbGluZyJ9.dytoSy-AoNs0uRhMx62zQA'
    const token = portal.slice(portal.indexOf('/pay/sim/') + '/pay/sim/'.length)
    expect(parseRoute(new URL(portal).pathname)).toEqual({ name: 'sim', token })
    expect(appPathOf(portal)).toBe(`/pay/sim/${token}`)
    // the old two-segment portal link was never served
    expect(parseRoute('/pay/sim/portal/simcus_1')).toEqual({ name: 'none' })
    // the page knows the kind (SimRoute falls back to a payment's title and question otherwise)
    for (const c of [SIM_COPY.en, SIM_COPY.bn]) {
      expect(c.title.portal).toBeTruthy()
      expect(c.question.portal).toBeTruthy()
    }
  })
  it('keeps issued links in the app whatever host they were built for', () => {
    expect(appPathOf('http://localhost:5175/o/AS1srHZ5Klvzkm')).toBe('/o/AS1srHZ5Klvzkm')
    expect(appPathOf('https://pay.example.com/try/T0ken')).toBe('/try/T0ken')
    expect(appPathOf('https://bkash.example/checkout?id=1')).toBeNull()
    expect(appPathOf(undefined)).toBeNull()
  })
})

describe('contrast (brand §4.2 reference values)', () => {
  const cream = luminance('#FBF8F2')!
  it('reproduces the measured ratios', () => {
    expect(contrastRatio(luminance('#F26B0F')!, cream).toFixed(2)).toBe('2.88')
    expect(contrastRatio(luminance('#BE185D')!, luminance('#1C1917')!).toFixed(2)).toBe('2.90')
  })
  it('picks the label colour per fill', () => {
    expect(labelOn('#CA8A04')?.on).toBe('ink') // gold: ink 5.95
    expect(labelOn('#6E56CF')?.on).toBe('white') // violet: white 5.39
    expect(accessibleFill('#0E8C7E')).toBeNull() // teal master passes with neither
    expect(accessibleFill('#57534E')?.on).toBe('white')
    expect(parseHex('#abc')).toEqual([170, 187, 204])
    expect(labelOn('nope')).toBeNull()
  })
})

describe('wheel geometry', () => {
  it('lands the server segment under the pointer, always spinning forward', () => {
    for (const n of [2, 4, 5, 8, 12]) {
      for (let i = 0; i < n; i++) {
        for (const current of [0, 37, -14, 1890]) {
          const r = targetRotation(current, i, n, 5, 0.3)
          expect(r - current).toBeGreaterThanOrEqual(5 * 360)
          expect(segmentAt(r, n)).toBe(i)
        }
      }
    }
  })
  it('draws slices and centres', () => {
    expect(centreAngle(0, 4)).toBe(45)
    expect(slicePath(0, 4, 160, 160, 100)).toMatch(/^M 160 160 L 160\.000 60\.000 A 100 100 0 0 1 260\.000 160\.000 Z$/)
  })
  it('wraps long labels in two', () => {
    expect(wrapLabel('Free delivery')).toEqual(['Free', 'delivery'])
    expect(wrapLabel('৳100 off')).toEqual(['৳100 off'])
    expect(wrapLabel('Better luck next time')).toEqual(['Better luck', 'next time'])
  })
})

describe('formatting', () => {
  it('uses Bengali numerals for money in Bengali, lakh grouping in both', () => {
    expect(fmtFor('en').money(12500000)).toBe('৳1,25,000')
    expect(fmtFor('bn').money(145000)).toBe('৳১,৪৫০')
    expect(fmtFor('bn').num(12)).toBe('১২')
    expect(fmtFor('bn').pick('Dhaka', 'ঢাকা')).toBe('ঢাকা')
    expect(fmtFor('bn').pick('Dhaka', '')).toBe('Dhaka')
    expect(fmtFor('en').pick('Dhaka', 'ঢাকা')).toBe('Dhaka')
  })
  it('renders dates in Asia/Dhaka', () => {
    expect(fmtFor('en').date('2026-12-27T18:30:00Z', 'date')).toBe('28 Dec 2026')
  })
})

/** Every English key has a Bengali counterpart (the type system checks shape; this checks nested maps). */
describe('copy parity', () => {
  const keys = (o: object): string[] =>
    Object.entries(o).flatMap(([k, v]) => (v && typeof v === 'object' && !Array.isArray(v) ? keys(v).map((x) => `${k}.${x}`) : [k])).sort()
  it.each([
    ['shared', SHARED],
    ['checkout', { en: checkoutEn, bn: checkoutBn }],
    ['status', STATUS_COPY],
    ['fallbacks', FALLBACK_COPY],
    ['try', TRY_COPY],
    ['play', PLAY_COPY],
    ['simulator', SIM_COPY],
  ] as const)('%s', (_n, copy) => {
    expect(keys(copy.bn)).toEqual(keys(copy.en))
  })
})
