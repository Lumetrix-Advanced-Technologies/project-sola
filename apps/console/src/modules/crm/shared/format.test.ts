import { describe, expect, it } from 'vitest'
import { addDays, bpPercent, formatPhone, isInsideDhaka, minorToTaka, normTag, takaToMinor } from './format'
import { isoToZonedLocal, zoneToday, zonedLocalToIso } from '../../../lib/zone'
import { hasPermission } from './permissions'
import { cleanRules, describeRules } from '../components/RuleBuilder'
import { trackStops } from '../../sales/components/Lifecycle'

describe('format helpers', () => {
  it('formats BD mobiles the way merchants read them and leaves others alone', () => {
    expect(formatPhone('+8801711500001')).toBe('01711-500001')
    expect(formatPhone('+880 1711-500001')).toBe('01711-500001')
    expect(formatPhone('+442071234567')).toBe('+442071234567')
    expect(formatPhone('')).toBe('')
  })

  it('parses taka typed by people into paisa, including Bengali digits', () => {
    expect(takaToMinor('1,450')).toBe(145000)
    expect(takaToMinor('৳ 70')).toBe(7000)
    expect(takaToMinor('12.5')).toBe(1250)
    expect(takaToMinor('১২০')).toBe(12000)
    expect(takaToMinor('12.345')).toBeNull()
    expect(takaToMinor('abc')).toBeNull()
    expect(minorToTaka(145050)).toBe('1450.5')
    expect(minorToTaka(7000)).toBe('70')
  })

  it('matches delivery zones like sales does (case and suffix insensitive)', () => {
    const inside = ['Dhaka', 'ঢাকা']
    expect(isInsideDhaka('dhaka city', inside)).toBe(true)
    expect(isInsideDhaka('Dhaka District', inside)).toBe(true)
    expect(isInsideDhaka('ঢাকা', inside)).toBe(true)
    expect(isInsideDhaka('Gazipur', inside)).toBe(false)
    expect(isInsideDhaka('', inside)).toBe(false)
  })

  it('normalises tags like the server and prints basis points', () => {
    expect(normTag('  Eid 2026, "VIP" ')).toBe('eid-2026-vip')
    expect(bpPercent(7800)).toBe('78%')
    expect(bpPercent(null)).toBe('—')
  })

  // BUG-1043: the calendar and the datetime-local wall clock are the workspace's (Dhaka unchanged for a Bangladeshi one)
  it('does workspace calendar and datetime-local conversions without drift', () => {
    expect(zoneToday('Asia/Dhaka', new Date('2026-11-27T19:30:00Z'))).toBe('2026-11-28')
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(zonedLocalToIso('2026-11-28T17:00', 'Asia/Dhaka')).toBe('2026-11-28T11:00:00.000Z')
    expect(isoToZonedLocal('2026-11-28T11:00:00Z', 'Asia/Dhaka')).toBe('2026-11-28T17:00')
    expect(zonedLocalToIso('2026-11-28T17:00', 'Australia/Sydney')).toBe('2026-11-28T06:00:00.000Z')
    expect(isoToZonedLocal('2026-11-28T06:00:00Z', 'Australia/Sydney')).toBe('2026-11-28T17:00')
  })
})

describe('permissions', () => {
  it('honours *, module wildcards and exact keys', () => {
    expect(hasPermission(['*'], 'sales.order.manage')).toBe(true)
    expect(hasPermission(['crm.*'], 'crm.deal.manage')).toBe(true)
    expect(hasPermission(['crm.read'], 'crm.deal.manage')).toBe(false)
    expect(hasPermission(undefined, 'crm.read')).toBe(false)
  })
})

describe('segment rules', () => {
  it('drops empty conditions so an untouched row never narrows the list', () => {
    expect(cleanRules({ tags_any: [], districts: ['Dhaka'], opt_in_only: false, min_orders: 2 })).toEqual({ districts: ['Dhaka'], min_orders: 2 })
  })
  it('reads the rules back in plain language', () => {
    expect(describeRules({ lifecycle: ['customer'], districts: ['dhaka'], min_ltv_minor: 2000000 })).toEqual(['Customer', 'in Dhaka', '৳20,000+ lifetime value'])
  })
})

describe('order track', () => {
  const at = (h: number) => new Date(Date.UTC(2026, 10, 25, h)).toISOString()
  const hist = (to: string, h: number) => ({ id: to, from_status: null, to_status: to as never, reason: '', actor_type: 'system', actor_id: 's', actor_name: 's', forced: false, at: at(h) })

  it('shows the visited verification step and the stations still ahead', () => {
    const stops = trackStops('voice_confirming', [hist('draft', 1), hist('pending_verification', 2), hist('voice_confirming', 3)], at(1))
    expect(stops.map((s) => s.status)).toEqual(['draft', 'pending_verification', 'voice_confirming', 'ready_for_dispatch', 'dispatched', 'outcome'])
    expect(stops.map((s) => s.state)).toEqual(['done', 'done', 'current', 'next', 'next', 'next'])
  })

  it('ends a cancelled order where it stopped', () => {
    const stops = trackStops('cancelled', [hist('draft', 1), hist('pending_verification', 2), hist('cancelled', 3)], at(1))
    expect(stops.map((s) => [s.status, s.state])).toEqual([
      ['draft', 'done'],
      ['pending_verification', 'done'],
      ['cancelled', 'stopped'],
    ])
  })

  it('puts the real outcome in place of the generic delivery station', () => {
    const stops = trackStops('refused', [hist('draft', 1), hist('pending_verification', 2), hist('ready_for_dispatch', 3), hist('dispatched', 4), hist('refused', 5)], at(1))
    expect(stops.at(-1)).toMatchObject({ status: 'refused', state: 'current' })
  })
})
