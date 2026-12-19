import { describe, expect, it } from 'vitest'
import type { StatsWindow } from '@owletly/sdk/modules/sales'
import { channelsInAnyCurrency, ordersInAnyCurrency, valueByCurrency } from './stats'

function win(over: Partial<StatsWindow> = {}): StatsWindow {
  return {
    from: '2026-12-12T13:00:00Z',
    to: '2026-12-13T13:00:00Z',
    orders: 0,
    by_status: [],
    gmv_minor: 0,
    aov_minor: 0,
    delivered: 0,
    refused: 0,
    returned: 0,
    cancelled: 0,
    delivery_rate: null,
    by_channel: [],
    delivered_gmv_minor: 0,
    pending_action: 0,
    ...over,
  }
}

// BUG-1025 (review): a window's figures are the workspace currency's only; pages that show "every order" read the other
// currencies too, adding counts and never money
describe('sales stats across currencies', () => {
  const mixed = win({
    orders: 3,
    gmv_minor: 9_000,
    by_channel: [
      { channel: 'web', orders: 2, gmv_minor: 8_000 },
      { channel: 'marketplace', orders: 1, gmv_minor: 1_000 },
    ],
    other_currencies: [
      { currency: 'USD', orders: 3, gmv_minor: 6_000, by_channel: [{ channel: 'marketplace', orders: 2, gmv_minor: 6_000 }] },
      { currency: 'NZD', orders: 1, gmv_minor: 0, by_channel: [] },
    ],
  })

  it('counts every currency’s orders and keeps each currency’s value apart', () => {
    expect(ordersInAnyCurrency(mixed)).toBe(7)
    expect(valueByCurrency(mixed, 'AUD')).toEqual([
      { currency: 'AUD', minor: 9_000 },
      { currency: 'USD', minor: 6_000 },
    ])
    // only drafts so far: the workspace's zero, not an empty line
    expect(valueByCurrency(win({ orders: 1, other_currencies: [{ currency: 'USD', orders: 1, gmv_minor: 0 }] }), 'AUD')).toEqual([{ currency: 'AUD', minor: 0 }])
    // only another currency's orders
    expect(valueByCurrency(win({ other_currencies: [{ currency: 'USD', orders: 2, gmv_minor: 7_000 }] }), 'AUD')).toEqual([{ currency: 'USD', minor: 7_000 }])
  })

  it('ranks channels by orders of every currency', () => {
    expect(channelsInAnyCurrency(mixed, 'AUD')).toEqual([
      {
        channel: 'marketplace',
        orders: 3,
        value: [
          { currency: 'AUD', minor: 1_000 },
          { currency: 'USD', minor: 6_000 },
        ],
      },
      { channel: 'web', orders: 2, value: [{ currency: 'AUD', minor: 8_000 }] },
    ])
  })

  it('an older server (no other currencies, or none of their channels) reads as before', () => {
    const old = win({ orders: 2, gmv_minor: 5_000, by_channel: [{ channel: 'messenger', orders: 2, gmv_minor: 5_000 }] })
    expect(ordersInAnyCurrency(old)).toBe(2)
    expect(channelsInAnyCurrency(old, 'BDT')).toEqual([{ channel: 'messenger', orders: 2, value: [{ currency: 'BDT', minor: 5_000 }] }])
    const noChannels = win({ other_currencies: [{ currency: 'USD', orders: 1, gmv_minor: 3_000 }] })
    expect(ordersInAnyCurrency(noChannels)).toBe(1)
    expect(channelsInAnyCurrency(noChannels, 'AUD')).toEqual([])
  })
})
