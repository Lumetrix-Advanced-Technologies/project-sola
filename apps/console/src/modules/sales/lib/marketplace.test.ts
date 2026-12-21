import { describe, expect, it } from 'vitest'
import { ProblemError } from '@owletly/sdk'
import type { Order } from '@owletly/sdk/modules/sales'
import { canMarkReady, channelCollection, channelFilterParams, courierHandOff, isChannelCod, marketplaceOf, moneyLine, readyToShipProblem, remittedTax, shippingLine } from './marketplace'

const mpOrder = (over: Record<string, unknown> = {}) =>
  ({
    channel: 'marketplace',
    source: {
      marketplace: {
        connection_id: 'c2',
        platform: 'daraz',
        external_order_id: 'daraz-O-1',
        external_number: '#DA-2369',
        platform_collected: true,
        fulfilled_by_channel: true,
        ...over,
      },
    },
  }) as unknown as Pick<Order, 'channel' | 'source'>

describe('marketplace orders', () => {
  it('reads the marketplace source and ignores other orders', () => {
    expect(marketplaceOf(mpOrder())).toEqual({
      connection_id: 'c2',
      platform: 'daraz',
      external_order_id: 'daraz-O-1',
      external_number: '#DA-2369',
      platform_collected: true,
      fulfilled_by_channel: true,
    })
    expect(marketplaceOf({ channel: 'messenger', source: { conversation_id: 'x' } } as never)).toBeNull()
    expect(marketplaceOf({ channel: 'marketplace', source: { marketplace: { platform: '' } } } as never)).toBeNull()
    expect(marketplaceOf({ channel: 'web', source: null } as never)).toBeNull()
  })

  it('turns the channel filter into the server’s own filters', () => {
    expect(channelFilterParams('')).toEqual({})
    expect(channelFilterParams('messenger')).toEqual({ channel: 'messenger' })
    expect(channelFilterParams('marketplace')).toEqual({ channel: 'marketplace' })
    expect(channelFilterParams('platform:shopify')).toEqual({ platform: 'shopify' })
    // links from before 2026-12-05
    expect(channelFilterParams('marketplace:daraz')).toEqual({ platform: 'daraz' })
    expect(channelFilterParams('connection:01a23fed-02fc')).toEqual({ connection_id: '01a23fed-02fc' })
    expect(channelFilterParams('connection:')).toEqual({})
    expect(channelFilterParams('bogus:x')).toEqual({})
  })

  it('offers ready to ship only on open channel-fulfilled orders the channel has not shipped', () => {
    const mp = marketplaceOf(mpOrder())
    expect(canMarkReady(mp, undefined, 'ready_for_dispatch')).toBe(true)
    expect(canMarkReady(mp, { state: 'imported' }, 'ready_for_dispatch')).toBe(true)
    expect(canMarkReady(mp, { state: 'imported', rts_at: '2026-12-04T10:00:00Z' }, 'ready_for_dispatch')).toBe(false)
    expect(canMarkReady(mp, { state: 'imported', channel_tracking: 'DZ1' }, 'ready_for_dispatch')).toBe(false)
    expect(canMarkReady(mp, { state: 'failed' }, 'ready_for_dispatch')).toBe(false)
    // the channel already shipped or closed it, even while this order's status sync catches up
    expect(canMarkReady(mp, { state: 'imported', external_status: 'paid' }, 'ready_for_dispatch')).toBe(true)
    expect(canMarkReady(mp, { state: 'imported', external_status: 'returned' }, 'ready_for_dispatch')).toBe(false)
    expect(canMarkReady(mp, { state: 'imported', external_status: 'shipped' }, 'ready_for_dispatch')).toBe(false)
    expect(canMarkReady(mp, undefined, 'cancelled')).toBe(false)
    expect(canMarkReady(marketplaceOf(mpOrder({ fulfilled_by_channel: false })), undefined, 'ready_for_dispatch')).toBe(false)
    expect(canMarkReady(null, undefined, 'ready_for_dispatch')).toBe(false)
  })

  it('reads the tax a channel remits itself (Amazon marketplace facilitator), 0 when absent', () => {
    const mp = marketplaceOf(mpOrder())!
    expect(remittedTax(mp)).toBe(0)
    expect(remittedTax({ ...mp, channel_remitted_tax_minor: 1500 })).toBe(1500)
    expect(remittedTax({ channel_remitted_tax_minor: -5 })).toBe(0)
  })

  it('says who ships and who holds the money; Owletly never does', () => {
    const mp = marketplaceOf(mpOrder())!
    expect(shippingLine(mp, 'Daraz').head).toBe('Daraz ships it.')
    expect(shippingLine({ ...mp, fulfilled_by_channel: false }, 'Shopify').rest).toMatch(/tracking number goes back to Shopify/)
    expect(moneyLine(mp, 'Daraz', { payment_method: 'daraz_cod', payment_status: 'cod' })).toMatch(/^Daraz collects the payment from the buyer in cash on delivery \(not your courier\)/)
    expect(moneyLine({ ...mp, payment_method: 'cod' }, 'Daraz')).toMatch(/in cash on delivery/)
    expect(moneyLine(mp, 'Daraz', { payment_method: 'card', payment_status: 'paid' })).toMatch(/^Daraz collected the payment \(card\).*never holds the money/)
    expect(moneyLine({ ...mp, platform_collected: false }, 'WooCommerce', { payment_status: 'cod' })).toMatch(/your courier collects/)
    expect(isChannelCod({ payment_method: 'cod' })).toBe(true)
    expect(isChannelCod({ payment_method: 'card' }, { payment_status: 'cod' })).toBe(false)
    expect(isChannelCod({}, { payment_method: 'cash_on_delivery', payment_status: 'pending' })).toBe(true)
    expect(isChannelCod({}, { payment_method: 'daraz_credit_card', payment_status: 'pending' })).toBe(false)
    expect(isChannelCod(null)).toBe(false)
  })

  it('names the channel as collector and debtor of platform-collected money (channel_due_minor, never due_minor)', () => {
    const o = (over: Record<string, unknown> = {}, mp: Record<string, unknown> = { payment_method: 'cod' }) =>
      ({ ...mpOrder(mp), status: 'ready_for_dispatch', total_minor: 331000, paid_minor: 0, due_minor: 0, channel_due_minor: 331000, ...over }) as unknown as Order
    // Daraz COD before delivery (run 4 API: payment_method cod): Daraz collects all of it and owes it; nothing due to the shop
    expect(channelCollection(o(), 'Daraz')).toEqual({
      channel: 'Daraz',
      cod: true,
      collectedMinor: 0,
      collecting: true,
      owedMinor: 331000,
      takenOffMinor: 0,
      paidOutAt: undefined,
      headline: 'Daraz collects cash on delivery',
    })
    // delivered: Daraz collected it on delivery (recorded or not); it still owes it until the payout
    expect(channelCollection(o({ status: 'delivered' }), 'Daraz')).toMatchObject({ collecting: false, owedMinor: 331000, headline: 'Collected by Daraz' })
    // a payout settled it (the channel's record): paid out
    expect(channelCollection(o({ status: 'delivered', paid_minor: 331000 }), 'Daraz', { payment_status: 'paid', settled_at: '2026-12-05T01:00:00Z' })).toMatchObject({
      paidOutAt: '2026-12-05T01:00:00Z',
      headline: 'Paid out by Daraz',
    })
    // orders imported before payment_method existed: the channel's record decides COD; without it, no guessing
    expect(channelCollection(o({}, {}), 'Daraz', { payment_method: 'daraz_cod', payment_status: 'cod' })?.headline).toBe('Daraz collects cash on delivery')
    expect(channelCollection(o({}, {}), 'Daraz')?.headline).toBe('Daraz collects the payment')
    expect(channelCollection(o({}, { platform: 'shopify' }), 'Shopify', { payment_method: 'shopify_payments', payment_status: 'paid' })?.cod).toBe(false)
    // paid on the channel and recorded: collected
    expect(channelCollection(o({ paid_minor: 331000 }, { payment_method: 'card' }), 'Daraz')).toMatchObject({ cod: false, collectedMinor: 331000, collecting: false, headline: 'Collected by Daraz' })
    // the channel took 500 off after dispatch (its record's reduced_minor; the order kept its total, the invoice was credited)
    expect(channelCollection(o({ status: 'dispatched' }), 'Daraz', { payment_status: 'cod', total_minor: 331000, reduced_minor: 50000 })).toMatchObject({ owedMinor: 281000, takenOffMinor: 50000 })
    // before dispatch the order itself was lowered: nothing more to take off
    expect(channelCollection(o({ total_minor: 281000, channel_due_minor: 281000 }), 'Daraz', { payment_status: 'cod', total_minor: 331000, reduced_minor: 50000 })).toMatchObject({ owedMinor: 281000, takenOffMinor: 0 })
    // never below zero, and a closed order stays at 0
    expect(channelCollection(o(), 'Daraz', { payment_status: 'cod', total_minor: 331000, reduced_minor: 400000 })).toMatchObject({ owedMinor: 0, takenOffMinor: 331000 })
    expect(channelCollection(o({ status: 'cancelled', channel_due_minor: 0 }), 'Daraz', { payment_status: 'refunded', total_minor: 331000, reduced_minor: 50000 })).toMatchObject({ owedMinor: 0, takenOffMinor: 0 })
    // closed orders: the channel owes nothing
    expect(channelCollection(o({ status: 'cancelled', channel_due_minor: 0 }), 'Daraz')).toMatchObject({ owedMinor: 0, collecting: false })
    // the shop's own COD (WooCommerce) and non-marketplace orders are not the channel's
    expect(channelCollection(o({}, { platform: 'woocommerce', platform_collected: false }), 'WooCommerce')).toBeNull()
    expect(channelCollection({ channel: 'messenger', source: {}, status: 'ready_for_dispatch', total_minor: 1, paid_minor: 0, channel_due_minor: 0 } as never, 'x')).toBeNull()
  })

  it('offers the courier hand-off only when the shop ships the order', () => {
    expect(courierHandOff(mpOrder())).toBe(false)
    expect(courierHandOff(mpOrder({ fulfilled_by_channel: false }))).toBe(true)
    expect(courierHandOff({ channel: 'messenger', source: {} } as never)).toBe(true)
  })

  it('explains a channel that no longer knows the order', () => {
    const gone = new ProblemError({ type: 'about:blank', title: 'Not Found', status: 404, code: 'not_found', detail: 'channel object not found' })
    expect(readyToShipProblem(gone, 'Daraz', true, () => 'x')).toMatch(/test Daraz account does not have this order any more/)
    expect(readyToShipProblem(gone, 'Daraz', false, () => 'x')).toMatch(/Seller Center/)
    expect(readyToShipProblem(new Error('boom'), 'Daraz', true, () => 'fallback')).toBe('fallback')
  })
})
