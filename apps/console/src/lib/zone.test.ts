import { describe, expect, it } from 'vitest'
import { isoToZonedLocal, validZone, zoneDay, zonePlace, zoneToday, zonedLocalToIso } from './zone'

// BUG-1043: the console's days were Dhaka days for every workspace (a fixed UTC+6), so an Australian workspace's
// "today" and ranges lagged its calendar from 00:00 to 05:00 (06:00 in winter) and its date-time inputs were read
// as Dhaka wall-clock times.
describe('workspace calendar', () => {
  it("today is the workspace's day", () => {
    // 13:30 UTC on 12 Dec: 00:30 on Sunday 13 Dec in Sydney (AEDT, UTC+11), 19:30 on Saturday in Dhaka
    const at = new Date('2026-12-12T13:30:00Z')
    expect(zoneToday('Australia/Sydney', at)).toBe('2026-12-13')
    expect(zoneToday('Asia/Dhaka', at)).toBe('2026-12-12')
    expect(zoneDay('2026-12-12T12:59:00Z', 'Australia/Sydney')).toBe('2026-12-12')
    expect(zoneDay('not a date', 'Asia/Dhaka')).toBe('')
    // Dhaka midnight is 18:00 UTC
    expect(zoneToday('Asia/Dhaka', new Date('2026-11-30T18:30:00Z'))).toBe('2026-12-01')
    expect(zoneToday('Asia/Dhaka', new Date('2026-11-30T17:59:00Z'))).toBe('2026-11-30')
  })

  it('falls back to Asia/Dhaka for a missing or unknown zone', () => {
    expect(validZone(undefined)).toBe('Asia/Dhaka')
    expect(validZone('')).toBe('Asia/Dhaka')
    expect(validZone('Mars/Olympus')).toBe('Asia/Dhaka')
    expect(validZone('Australia/Sydney')).toBe('Australia/Sydney')
    expect(zoneToday('Mars/Olympus', new Date('2026-12-12T13:30:00Z'))).toBe('2026-12-12')
  })

  it('reads a datetime-local value in the zone, daylight saving included', () => {
    expect(zonedLocalToIso('2026-12-13T10:00', 'Australia/Sydney')).toBe('2026-12-12T23:00:00.000Z') // AEDT +11
    expect(zonedLocalToIso('2026-07-13T10:00', 'Australia/Sydney')).toBe('2026-07-13T00:00:00.000Z') // AEST +10
    expect(zonedLocalToIso('2026-11-28T10:00', 'Asia/Dhaka')).toBe('2026-11-28T04:00:00.000Z')
    // 02:30 on 4 Oct 2026 does not exist in Sydney (02:00 → 03:00): it moves forward to 03:30 AEDT
    expect(zonedLocalToIso('2026-10-04T02:30', 'Australia/Sydney')).toBe('2026-10-03T16:30:00.000Z')
    // 02:30 on 5 Apr 2026 happens twice (03:00 AEDT → 02:00 AEST): the first
    expect(zonedLocalToIso('2026-04-05T02:30', 'Australia/Sydney')).toBe('2026-04-04T15:30:00.000Z')
    expect(zonedLocalToIso('2026-02-30T10:00', 'Asia/Dhaka')).toBeNull()
    expect(zonedLocalToIso('2026-11-28 10:00', 'Asia/Dhaka')).toBeNull()
    expect(zonedLocalToIso('', 'Asia/Dhaka')).toBeNull()
  })

  it('shows an instant as the wall clock of the zone', () => {
    expect(isoToZonedLocal('2026-12-12T23:00:00Z', 'Australia/Sydney')).toBe('2026-12-13T10:00')
    expect(isoToZonedLocal('2026-07-13T00:00:00Z', 'Australia/Sydney')).toBe('2026-07-13T10:00')
    expect(isoToZonedLocal('2026-11-28T04:00:00Z', 'Asia/Dhaka')).toBe('2026-11-28T10:00')
    expect(isoToZonedLocal('2026-04-04T15:30:00Z', 'Australia/Sydney')).toBe('2026-04-05T02:30')
    expect(isoToZonedLocal('2026-04-04T16:30:00Z', 'Australia/Sydney')).toBe('2026-04-05T02:30')
    expect(isoToZonedLocal(null, 'Asia/Dhaka')).toBe('')
    expect(isoToZonedLocal('nope', 'Asia/Dhaka')).toBe('')
    for (const local of ['2026-12-13T00:30', '2026-07-01T23:59', '2026-04-05T01:15']) {
      expect(isoToZonedLocal(zonedLocalToIso(local, 'Australia/Sydney'), 'Australia/Sydney')).toBe(local)
    }
  })

  it('names the place', () => {
    expect(zonePlace('Australia/Sydney')).toBe('Sydney')
    expect(zonePlace('America/Los_Angeles')).toBe('Los Angeles')
  })
})
