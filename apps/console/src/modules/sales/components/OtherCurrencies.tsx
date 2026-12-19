import type { CurrencyGMV } from '@owletly/sdk/modules/sales'
import { Money } from '@owletly/ui'

/**
 * A stats window's orders in currencies other than the workspace's (a USD marketplace order in an AUD shop). The
 * figures beside it leave them out instead of adding amounts of different currencies together (BUG-1025), so they are
 * named here, per currency. Starts with a space, to follow a sentence; the sales dashboard and the home page use it.
 */
export function OtherCurrencies({ rows, currency }: { rows: CurrencyGMV[]; currency: string }) {
  return (
    <>
      {' '}
      Not in these {currency} figures:{' '}
      {rows.map((r, i) => (
        <span key={r.currency}>
          {i === 0 ? '' : i === rows.length - 1 ? ' and ' : ', '}
          {r.orders.toLocaleString('en-IN')} {r.orders === 1 ? 'order' : 'orders'} in {r.currency} (
          <Money fraction="auto" minor={r.gmv_minor} currency={r.currency} /> confirmed)
        </span>
      ))}
      .
    </>
  )
}
