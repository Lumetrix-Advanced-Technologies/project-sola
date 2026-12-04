import type { Contact } from '@owletly/sdk/modules/crm'

/**
 * Name as a comparison key: case-folded, parenthetical notes dropped ("Shuvo (prank orders)"), punctuation
 * and repeated spaces collapsed. Bengali letters and vowel signs are kept (\p{M}), so "রহিম" stays whole.
 */
export function nameKey(name: string | null | undefined): string {
  return (name ?? '')
    .normalize('NFC')
    .toLowerCase()
    .replace(/\([^)]*\)/g, ' ')
    .replace(/[^\p{L}\p{M}\p{N}]+/gu, ' ')
    .trim()
}

type Rankable = Pick<Contact, 'phone' | 'stats' | 'first_seen_at'>

/** The record to keep comes first: has a phone, then more orders, more value, then the oldest. */
export function keepOrder(a: Rankable, b: Rankable): number {
  return (
    Number(Boolean(b.phone)) - Number(Boolean(a.phone)) ||
    b.stats.orders_count - a.stats.orders_count ||
    b.stats.ltv_minor - a.stats.ltv_minor ||
    a.first_seen_at.localeCompare(b.first_seen_at)
  )
}

export interface DuplicateGroup {
  key: string
  /** Sorted with the suggested keeper first. */
  contacts: Contact[]
}

/**
 * Likely duplicates among the given contacts: the same name where at most one record has a phone (a chat
 * identity that never left a number next to the customer who did). Two different phones under a common
 * name are usually two people, so those are left alone. Largest groups first.
 */
export function likelyDuplicates(contacts: Contact[]): DuplicateGroup[] {
  const byName = new Map<string, Contact[]>()
  for (const c of contacts) {
    if (c.merged_into_id || c.archived_at || c.anonymized_at) continue
    const k = nameKey(c.name)
    if (k.length < 3) continue
    const list = byName.get(k)
    if (list) list.push(c)
    else byName.set(k, [c])
  }
  const groups: DuplicateGroup[] = []
  for (const [key, cs] of byName) {
    if (cs.length < 2) continue
    const phones = new Set(cs.map((c) => c.phone).filter(Boolean))
    if (phones.size > 1) continue
    groups.push({ key, contacts: [...cs].sort(keepOrder) })
  }
  return groups.sort((a, b) => b.contacts.length - a.contacts.length || a.key.localeCompare(b.key))
}
