import type { SalesChannel, StatsWindow } from '@owletly/sdk/modules/sales'

/**
 * Reading a GET /v1/sales/stats window across currencies (BUG-1025). A window's own figures count only the workspace's
 * currency; orders in other currencies (a USD marketplace order in an AUD shop) are listed apart in
 * `other_currencies`. Counts may be added across currencies, money never is: it stays one amount per currency.
 */

/** An amount of money in one currency, in its minor units. */
export interface CurrencyAmount {
  currency: string
  minor: number
}

/** Every order of the window, whatever its currency (drafts and cancelled ones included, as `StatsWindow.orders`). */
export function ordersInAnyCurrency(w: StatsWindow): number {
  return w.orders + (w.other_currencies ?? []).reduce((n, o) => n + o.orders, 0)
}

/**
 * The window's confirmed order value per currency: the workspace's first, then each other currency that has any. The
 * workspace's zero when no currency has any (only drafts so far).
 */
export function valueByCurrency(w: StatsWindow, currency: string): CurrencyAmount[] {
  const all = [{ currency, minor: w.gmv_minor }, ...(w.other_currencies ?? []).map((o) => ({ currency: o.currency, minor: o.gmv_minor }))]
  const some = all.filter((a) => a.minor > 0)
  return some.length ? some : [{ currency, minor: 0 }]
}

/** A channel's confirmed orders in every currency: `orders` added up, `value` one amount per currency. */
export interface ChannelVolume {
  channel: SalesChannel
  orders: number
  value: CurrencyAmount[]
}

/**
 * The window's confirmed orders per channel across currencies, most orders first (ties keep the server's order: the
 * workspace currency's highest value first). A server before the BUG-1025 review sends no channels for the other
 * currencies; their orders are then missing here, as they were before.
 */
export function channelsInAnyCurrency(w: StatsWindow, currency: string): ChannelVolume[] {
  const by = new Map<SalesChannel, ChannelVolume>()
  const add = (cur: string, rows: StatsWindow['by_channel']) => {
    for (const r of rows) {
      const v = by.get(r.channel) ?? { channel: r.channel, orders: 0, value: [] }
      v.orders += r.orders
      v.value.push({ currency: cur, minor: r.gmv_minor })
      by.set(r.channel, v)
    }
  }
  add(currency, w.by_channel)
  for (const o of w.other_currencies ?? []) add(o.currency, o.by_channel ?? [])
  return [...by.values()].sort((a, b) => b.orders - a.orders)
}
