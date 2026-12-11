import { ProblemError } from '@owletly/sdk'
import type { OrderLink, SourcingOrder } from '@owletly/sdk/modules/connect'
import type { MarketplaceRef, Order, OrderListParams } from '@owletly/sdk/modules/sales'
import type { Tone } from '@owletly/ui'

/**
 * Orders imported from a connected store or marketplace (owletly connect): sales channel `marketplace` with
 * `source.marketplace` (SDK `MarketplaceRef`, server contracts.MarketplaceRef; kb/architecture/modules/connect.md §2).
 */
export type { MarketplaceRef }

export const MARKETPLACE = 'marketplace'

/** The marketplace source of an order, or null for orders from chat, checkout links, the counter… */
export function marketplaceOf(o: Pick<Order, 'channel' | 'source'>): MarketplaceRef | null {
  const mp = o.source?.marketplace
  if (!mp || typeof mp !== 'object' || !mp.platform || !mp.connection_id) return null
  return mp
}

/** Platforms that send orders (the sourcing and catalog-only ones never do). */
export const ORDER_PLATFORMS = ['shopify', 'woocommerce', 'daraz', 'amazon', 'whop'] as const

/**
 * The orders list's channel filter, as the URL keeps it: a sales channel ("messenger"), every connected shop
 * ("marketplace"), one platform ("platform:daraz"; "marketplace:daraz" from older links) or one connection
 * ("connection:<id>"). All of them are filtered by the server (`channel`, `platform`, `connection_id`).
 */
export function channelFilterParams(value: string): Pick<OrderListParams, 'channel' | 'platform' | 'connection_id'> {
  const v = value.trim()
  if (!v) return {}
  const i = v.indexOf(':')
  if (i > 0) {
    const kind = v.slice(0, i)
    const rest = v.slice(i + 1).trim()
    if (!rest) return {}
    if (kind === 'platform' || kind === MARKETPLACE) return { platform: rest }
    if (kind === 'connection') return { connection_id: rest }
    return {}
  }
  return { channel: v as OrderListParams['channel'] }
}

/** Who ships the parcel: a short head and the rest of the sentence. */
export function shippingLine(mp: MarketplaceRef, channelName: string): { head: string; rest: string } {
  return mp.fulfilled_by_channel
    ? { head: `${channelName} ships it.`, rest: `Do not book your own courier: mark it packed and ${channelName} collects it.` }
    : { head: 'You ship it.', rest: `Book your courier as usual; the tracking number goes back to ${channelName} by itself.` }
}

/** The buyer pays the channel cash on delivery (Daraz COD): the order's own record first, then the channel's. */
export function isChannelCod(mp: Pick<MarketplaceRef, 'payment_method'> | null, link?: Pick<OrderLink, 'payment_method' | 'payment_status'>): boolean {
  if (mp?.payment_method) return mp.payment_method === 'cod'
  if (!link) return false
  return link.payment_status === 'cod' || /(^|_)cod($|_)|cash_on_delivery/i.test(link.payment_method ?? '')
}

/** Who holds the buyer's money, in one line (owletly never does). */
export function moneyLine(mp: MarketplaceRef, channelName: string, link?: Pick<OrderLink, 'payment_method' | 'payment_status'>): string {
  if (mp.platform_collected) {
    if (link?.payment_status === 'paid') {
      const how = link.payment_method ? ` (${link.payment_method.replace(/_/g, ' ')})` : ''
      return `${channelName} collected the payment${how}. Owletly records it and the payout that settles it; it never holds the money.`
    }
    const cod = isChannelCod(mp, link)
    return `${channelName} collects the payment from the buyer${cod ? ' in cash on delivery (not your courier)' : ''} and pays you out. Owletly records it once ${channelName} confirms it, and never holds the money.`
  }
  if (link?.payment_method === 'cod' || link?.payment_status === 'cod') return 'Cash on delivery: your courier collects it.'
  return 'You collect the payment (your gateway or cash on delivery); Owletly records it.'
}

/** Tax the channel charged the buyer and remits itself (Amazon marketplace facilitator), 0 when there is none. */
export const remittedTax = (mp: Pick<MarketplaceRef, 'channel_remitted_tax_minor'>) => Math.max(0, mp.channel_remitted_tax_minor ?? 0)

/** Channel statuses after which there is nothing left to pack (shipped, delivered or closed on the channel). */
const PAST_PACKING = ['shipped', 'delivered', 'cancelled', 'returned', 'refunded']

/**
 * Ready-to-ship is offered on a channel-fulfilled order that is imported, not shipped yet and still open, here and on
 * the channel (the channel's own status can be ahead of the order's while its status sync catches up).
 */
export function canMarkReady(
  mp: MarketplaceRef | null,
  link: (Pick<OrderLink, 'state' | 'rts_at' | 'channel_tracking'> & { external_status?: string }) | undefined,
  status: string,
): boolean {
  if (!mp?.fulfilled_by_channel) return false
  if (['dispatched', 'delivered', 'refused', 'returned', 'cancelled', 'draft'].includes(status)) return false
  if (link && (link.state !== 'imported' || link.rts_at || link.channel_tracking)) return false
  if (link?.external_status && PAST_PACKING.includes(link.external_status)) return false
  return true
}

export const SOURCING_STATUS: Record<SourcingOrder['status'], { label: string; tone: Tone }> = {
  draft: { label: 'Draft: needs your OK', tone: 'degraded' },
  confirmed: { label: 'Placing…', tone: 'info' },
  placed: { label: 'Placed: pay in AliExpress', tone: 'info' },
  paid: { label: 'Paid', tone: 'info' },
  shipped: { label: 'Shipped', tone: 'ok' },
  delivered: { label: 'Delivered', tone: 'ok' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
  failed: { label: 'Failed', tone: 'down' },
}

/** A supplier order can be cancelled only before it is placed (409 sourcing_order_placed). */
export const canCancelSourcing = (s: SourcingOrder['status']) => s === 'draft' || s === 'confirmed'

/**
 * Ready-to-ship refusals in words. A 404 from the channel means it does not know the order. Test channels keep their
 * orders across owletly restarts since 2026-12-05 (OWLETLY_SIM_STATE_DIR); orders made before that were lost.
 */
export function readyToShipProblem(e: unknown, channelName: string, simulator: boolean, fallback: (e: unknown) => string): string {
  if (e instanceof ProblemError && e.status === 404 && /channel object/i.test(e.detail ?? ''))
    return simulator
      ? `The test ${channelName} account does not have this order any more (it was probably made before test channels kept their orders across restarts). Create a new test order to try ready to ship.`
      : `${channelName} does not know this order any more, so it cannot be set ready to ship. Check it in ${channelName} Seller Center.`
  return fallback(e)
}

/** Where the money of a platform-collected marketplace order stands (D-742, D-778): owletly never holds it. */
export interface ChannelCollection {
  channel: string
  /** The buyer pays the channel cash on delivery (Daraz COD: `source.marketplace.payment_method = cod`). */
  cod: boolean
  /** Money the channel collected that owletly has recorded (it sits on the connection's clearing account, D-751). */
  collectedMinor: number
  /** The channel still collects it from the buyer (COD not delivered yet). Never the shop's courier. */
  collecting: boolean
  /**
   * What the channel owes the shop for this order: `channel_due_minor` (the total while the order stands), less what
   * the channel took off it after dispatch (`takenOffMinor`).
   */
  owedMinor: number
  /**
   * What the channel took off the order after import (its record's `reduced_minor`) that the order's own total does
   * not show: items cancelled or refunded after dispatch, credited on the invoice (a reduction before dispatch lowers
   * the order itself, so it is already out of the total). 0 without the channel's record.
   */
  takenOffMinor: number
  /** A payout (or a settlement booked by hand) paid this order out, per the channel's own record. */
  paidOutAt?: string
  /** "Daraz collects cash on delivery", "Collected by Daraz", "Paid out by Daraz"… */
  headline: string
}

/**
 * The money of a platform-collected marketplace order from the order's own fields: `channel_due_minor` (what the
 * channel owes; 0 once cancelled, refused or returned), `paid_minor` (the channel's payment, once recorded) and
 * `source.marketplace.payment_method`; the channel's record (connect order link), when loaded, adds the payout that
 * settled it and what the channel took off after import (`reduced_minor`: the channel owes at most the imported total
 * less it). Nothing is ever due from the buyer to the shop (`due_minor` 0). null: the shop collects itself.
 */
export function channelCollection(
  o: Pick<Order, 'channel' | 'source' | 'status' | 'total_minor' | 'paid_minor' | 'channel_due_minor'>,
  channelName: string,
  link?: Pick<OrderLink, 'payment_method' | 'payment_status' | 'settled_at'> & Partial<Pick<OrderLink, 'total_minor' | 'reduced_minor'>>,
): ChannelCollection | null {
  const mp = marketplaceOf(o)
  if (!mp?.platform_collected) return null
  const collectedMinor = Math.max(0, o.paid_minor)
  const dueMinor = Math.max(0, o.channel_due_minor ?? 0)
  // the channel's record: it owes at most what was imported less what it took off since (cancelled items, refunds)
  const reduced = Math.max(0, link?.reduced_minor ?? 0)
  const owedMinor = reduced > 0 && link?.total_minor !== undefined ? Math.min(dueMinor, Math.max(0, link.total_minor - reduced)) : dueMinor
  const takenOffMinor = dueMinor - owedMinor
  const cod = isChannelCod(mp, link)
  const collecting = owedMinor > 0 && collectedMinor < o.total_minor && cod && o.status !== 'delivered'
  const paidOutAt = link?.settled_at
  const headline = paidOutAt
    ? `Paid out by ${channelName}`
    : collecting
      ? `${channelName} collects cash on delivery`
      : collectedMinor > 0 || o.status === 'delivered'
        ? `Collected by ${channelName}`
        : `${channelName} collects the payment`
  return { channel: channelName, cod, collectedMinor, collecting, owedMinor, takenOffMinor, paidOutAt, headline }
}

/**
 * "Hand to courier" (→ dispatched) is the shop's courier hand-off. A channel-fulfilled order is shipped by the channel:
 * the owner marks it packed (ready to ship) and connect moves it to dispatched when the channel reports the hand-over;
 * shield refuses a courier booking for it (D-807).
 */
export const courierHandOff = (o: Pick<Order, 'channel' | 'source'>): boolean => !marketplaceOf(o)?.fulfilled_by_channel
