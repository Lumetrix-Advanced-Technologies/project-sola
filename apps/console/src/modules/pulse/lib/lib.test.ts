import { describe, expect, it } from 'vitest'
import type { FunnelStep, ProfitTiles } from '@owletly/sdk/modules/pulse'
import { biggestDrop, bpPct, buildBridge, change, channelLabel, ratio } from './labels'
import { addDays, isDay, parseRange, presetRange, rangeDays, rangeLabel, rangeSearch } from './range'
import { zoneToday } from '../../../lib/zone'
import { hasPermission as hasPermissionForTest } from './permissions'
import { fieldLabel } from './problem'

describe('range', () => {
  // BUG-1043: presets end on the workspace's today, not a fixed UTC+6 one
  it("ends presets on the workspace's day", () => {
    const at = new Date('2026-12-12T13:30:00Z') // 00:30 Sunday in Sydney, 19:30 Saturday in Dhaka
    expect(presetRange(7, zoneToday('Australia/Sydney', at))).toEqual({ from: '2026-12-07', to: '2026-12-13' })
    expect(presetRange(7, zoneToday('Asia/Dhaka', at))).toEqual({ from: '2026-12-06', to: '2026-12-12' })
    // a Sydney link to "the last 7 days" ending Sunday is the 7-day preset there, a future range in Dhaka
    expect(parseRange(new URLSearchParams('from=2026-12-07&to=2026-12-13'), zoneToday('Australia/Sydney', at)).preset).toBe('7d')
    expect(parseRange(new URLSearchParams('from=2026-12-07&to=2026-12-13'), zoneToday('Asia/Dhaka', at)).preset).toBe('30d')
  })
  it('validates days', () => {
    expect(isDay('2026-02-29')).toBe(false)
    expect(isDay('2028-02-29')).toBe(true)
    expect(isDay('2026-1-01')).toBe(false)
  })
  it('counts inclusive days and builds presets ending today', () => {
    expect(rangeDays({ from: '2026-11-01', to: '2026-11-30' })).toBe(30)
    expect(presetRange(7, '2026-12-01')).toEqual({ from: '2026-11-25', to: '2026-12-01' })
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
  })
  it('reads the URL and falls back to 30 days', () => {
    const today = '2026-12-01'
    expect(parseRange(new URLSearchParams('from=2026-11-25&to=2026-12-01'), today)).toEqual({ range: { from: '2026-11-25', to: today }, preset: '7d' })
    expect(parseRange(new URLSearchParams('from=2026-11-01&to=2026-11-10'), today).preset).toBe('custom')
    // reversed, future or too long ranges fall back
    expect(parseRange(new URLSearchParams('from=2026-11-10&to=2026-11-01'), today).preset).toBe('30d')
    expect(parseRange(new URLSearchParams('from=2026-11-10&to=2026-12-05'), today).preset).toBe('30d')
    expect(parseRange(new URLSearchParams('from=2024-01-01&to=2026-12-01'), today).preset).toBe('30d')
  })
  it('keeps only the range when moving between tabs', () => {
    expect(rangeSearch(new URLSearchParams('from=2026-11-01&to=2026-11-30&status=x'))).toBe('?from=2026-11-01&to=2026-11-30')
    expect(rangeSearch(new URLSearchParams('status=x'))).toBe('')
  })
  it('labels ranges', () => {
    expect(rangeLabel({ from: '2026-11-02', to: '2026-12-01' })).toBe('2 Nov – 1 Dec 2026')
    expect(rangeLabel({ from: '2026-12-01', to: '2026-12-01' })).toBe('1 Dec 2026')
  })
})

describe('labels', () => {
  it('formats basis points and ratios', () => {
    expect(bpPct(3133)).toBe('31.3%')
    expect(bpPct(10000, 0)).toBe('100%')
    expect(bpPct(null)).toBe('—')
    expect(ratio(11.2477)).toBe('11.2×')
    expect(ratio(2)).toBe('2×')
  })
  it('computes change only against a non-zero base', () => {
    expect(change(150, 100)).toBeCloseTo(0.5)
    expect(change(-50, -100)).toBeCloseTo(0.5)
    expect(change(10, 0)).toBeUndefined()
  })
  it('names channels', () => {
    expect(channelLabel('live_stream')).toBe('Live stream')
    expect(channelLabel('tiktok_shop')).toBe('Tiktok shop')
    expect(channelLabel(null)).toBe('Unknown')
  })
  it('builds a profit bridge that always lands on the reported net profit', () => {
    const p: ProfitTiles = {
      net_revenue_minor: 8_048_000,
      cogs_minor: 4_506_000,
      shipping_minor: 169_000,
      rto_cost_minor: 19_500,
      fees_minor: 80_480,
      packaging_minor: 36_000,
      net_profit_minor: 2_521_494,
      margin_bp: 3133,
      roas: 11.2,
    }
    const steps = buildBridge({ ad_spend_minor: 715_526 }, p)
    expect(steps[0]!.key).toBe('revenue')
    expect(steps.at(-1)).toMatchObject({ key: 'net', amount: 2_521_494, total: true })
    const sum = steps.filter((s) => !s.total || s.key === 'revenue').reduce((n, s) => n + s.amount, 0)
    expect(sum).toBe(2_521_494)
    // a rounding gap becomes an explicit "Other" line
    const gap = buildBridge({ ad_spend_minor: 715_526 }, { ...p, net_profit_minor: 2_521_500 })
    expect(gap.find((s) => s.key === 'other')?.amount).toBe(6)
  })
  it('finds the funnel step that loses the most people', () => {
    const s = (key: FunnelStep['key'], count: number): FunnelStep => ({ key, label: key, count, rate_bp: 0, cumulative_bp: 0 })
    expect(biggestDrop([s('conversations', 226), s('carts', 116), s('orders', 31), s('delivered', 15)])).toMatchObject({ lost: 110 })
    expect(biggestDrop([s('conversations', 0), s('orders', 0)])).toBeNull()
  })
})

describe('permissions and problems', () => {
  it('matches wildcards', () => {
    expect(hasPermissionForTest(['*'], 'try.link.manage')).toBe(true)
    expect(hasPermissionForTest(['try.*'], 'try.link.manage')).toBe(true)
    expect(hasPermissionForTest(['*.read'], 'pulse.read')).toBe(true)
    expect(hasPermissionForTest(['*.read'], 'pulse.settings.manage')).toBe(false)
    expect(hasPermissionForTest(['pulse.read'], 'try.read')).toBe(false)
    expect(hasPermissionForTest(undefined, 'pulse.read')).toBe(false)
  })
  it('names fields in plain words', () => {
    expect(fieldLabel('metadata.offset.x')).toBe('Offset x')
    expect(fieldLabel('url')).toBe('Address')
    expect(fieldLabel('ttl_hours')).toBe('Valid for')
  })
})

describe('bpPct rounding', () => {
  it('never shows a negative zero', () => {
    expect(bpPct(-15, 0)).toBe('0%')
    expect(bpPct(-4, 1)).toBe('0%')
    expect(bpPct(-60, 0)).toBe('-1%')
  })
})
