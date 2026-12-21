import type { Broadcast } from '@owletly/sdk/modules/closer'

/** One line saying who a broadcast goes to. */
export function audienceSummary(b: Pick<Broadcast, 'audience'>): string {
  const a = b.audience
  switch (a.kind) {
    case 'past_buyers':
      return a.category ? `Past buyers of ${a.category}` : a.product_id ? 'Past buyers of a product' : 'Everyone who bought'
    case 'conversations':
      return `Chats from the last ${a.since_days ?? 90} days`
    case 'contacts':
      return `${a.contact_ids?.length ?? 0} chosen contact${a.contact_ids?.length === 1 ? '' : 's'}`
    case 'segment':
      return 'A CRM segment'
    default:
      return a.kind
  }
}
