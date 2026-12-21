import { describe, expect, it } from 'vitest'
import type { Contact } from '@owletly/sdk/modules/crm'
import { addressLine } from './AddressFields'
import { likelyDuplicates, nameKey } from './duplicates'

let n = 0
function contact(name: string, phone = '', extra: { orders?: number; ltv?: number; seen?: string; merged?: boolean } = {}): Contact {
  n += 1
  return {
    id: `c${n}`,
    name,
    phone,
    first_seen_at: extra.seen ?? `2026-11-${String(10 + n).padStart(2, '0')}T00:00:00Z`,
    merged_into_id: extra.merged ? 'x' : null,
    archived_at: null,
    anonymized_at: null,
    stats: { orders_count: extra.orders ?? 0, ltv_minor: extra.ltv ?? 0 },
  } as unknown as Contact
}

describe('likely duplicates', () => {
  it('normalises names: case, punctuation and notes in brackets; keeps Bengali whole', () => {
    expect(nameKey('  Farhana   YASMIN ')).toBe('farhana yasmin')
    expect(nameKey('Shuvo (prank orders)')).toBe('shuvo')
    expect(nameKey('মোঃ জসিম উদ্দিন')).toBe('মোঃ জসিম উদ্দিন')
  })

  it('groups same-name records with at most one phone and puts the record with the phone first', () => {
    const chatA = contact('Karim')
    const withPhone = contact('karim', '+8801712345678')
    const chatB = contact('Karim.')
    const groups = likelyDuplicates([chatA, withPhone, chatB, contact('Rafi')])
    expect(groups).toHaveLength(1)
    expect(groups[0]!.contacts.map((c) => c.id)).toEqual([withPhone.id, chatA.id, chatB.id])
  })

  it('leaves two people with the same common name but different phones alone, and skips merged records', () => {
    const groups = likelyDuplicates([
      contact('Sadia Islam', '+8801711000001'),
      contact('Sadia Islam', '+8801711000002'),
      contact('Rumana Akter'),
      contact('Rumana Akter', '', { merged: true }),
    ])
    expect(groups).toEqual([])
  })

  it('among chat-only records keeps the one with more orders, then the oldest', () => {
    const old = contact('Farhana Yasmin', '', { seen: '2026-01-01T00:00:00Z' })
    const buyer = contact('Farhana Yasmin', '', { orders: 2 })
    const newer = contact('Farhana Yasmin', '', { seen: '2026-11-27T00:00:00Z' })
    expect(likelyDuplicates([newer, old, buyer])[0]!.contacts.map((c) => c.id)).toEqual([buyer.id, old.id, newer.id])
  })
})

describe('address line', () => {
  it('does not repeat an area that is already part of line 1', () => {
    expect(addressLine({ line1: 'Sadar Road, Holding 77', area: 'Sadar Road', upazila: 'Kotwali', district: 'Barishal' })).toBe('Sadar Road, Holding 77, Kotwali, Barishal')
    expect(addressLine({ line1: 'House 12, Road 5', area: 'Mirpur 10', upazila: 'Mirpur 10', district: 'Dhaka', post_code: '1216' })).toBe('House 12, Road 5, Mirpur 10, Dhaka 1216')
    expect(addressLine(null)).toBe('')
  })
})
