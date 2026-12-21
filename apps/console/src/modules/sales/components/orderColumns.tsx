import { Link } from 'react-router'
import type { Order } from '@owletly/sdk/modules/sales'
import { DateTime, Money, OrderStatusPill, type Column } from '@owletly/ui'
import { formatPhone, formatQty } from '../../crm/shared/format'
import { Bn, ChannelName, RiskBadge } from '../../crm/shared/ui'

/** "Puffer Jacket (M) ×2, +1 more" — what is in the parcel, at a glance. */
export function linesSummary(o: Pick<Order, 'lines'>): string {
  const [first, ...rest] = o.lines
  if (!first) return 'No items'
  const qty = Number(first.qty)
  const head = `${first.name}${qty !== 1 ? ` ×${formatQty(first.qty)}` : ''}`
  return rest.length ? `${head}, +${rest.length} more` : head
}

export function OrderLink({ order }: { order: Pick<Order, 'id' | 'number'> }) {
  return (
    <Link
      to={`/sales/orders/${order.id}`}
      onClick={(e) => e.stopPropagation()}
      className="whitespace-nowrap font-medium text-fg underline-offset-4 outline-none hover:underline focus-visible:underline"
    >
      {order.number || 'Draft'}
    </Link>
  )
}

/**
 * The order column: the number, and on phones also the customer and the status underneath (those columns
 * are hidden below md), so a 375 px screen shows who, where it stands and the total without sideways scroll.
 */
export function OrderCell({ order: o }: { order: Order }) {
  return (
    <div className="flex min-w-0 flex-col items-start gap-1">
      <OrderLink order={o} />
      <Bn className="block max-w-[190px] truncate text-xs text-fg-muted md:hidden">{o.pii_erased_at ? 'Erased customer' : o.customer.name || formatPhone(o.customer.phone) || 'No name'}</Bn>
      <OrderStatusPill status={o.status} className="whitespace-nowrap md:hidden" />
    </div>
  )
}

const SETTLED = new Set(['delivered', 'cancelled', 'refused', 'returned', 'draft'])

/** Under the total: what the courier still has to collect (or that it is paid), while the order is open. */
function DueNote({ order: o }: { order: Order }) {
  if (SETTLED.has(o.status)) return null
  if (o.due_minor <= 0) return <span className="whitespace-nowrap text-xs text-ok">Paid</span>
  if (o.due_minor >= o.total_minor) return <span className="whitespace-nowrap text-xs text-fg-subtle">COD</span>
  return (
    <span className="whitespace-nowrap text-xs text-fg-subtle">
      <Money fraction="auto" minor={o.due_minor} currency={o.currency} /> to collect
    </span>
  )
}

/**
 * Columns for order tables (list, dashboard, contact page). Money right-aligned in tabular figures;
 * customer and items hold Bengali-safe text.
 */
export function orderColumns(opts: { customer?: boolean; items?: boolean; risk?: boolean; due?: boolean } = {}): Column<Order>[] {
  const { customer = true, items = true, risk = true, due = true } = opts
  const cols: Column<Order>[] = [{ id: 'number', header: 'Order', cell: (o) => <OrderCell order={o} /> }]
  if (customer)
    cols.push({
      id: 'customer',
      header: 'Customer',
      hideOnMobile: true,
      cell: (o) => (
        <div className="flex min-w-0 max-w-[220px] flex-col">
          <Bn className="truncate text-fg">{o.pii_erased_at ? 'Erased customer' : o.customer.name || 'No name'}</Bn>
          <span className="whitespace-nowrap text-xs tabular-nums text-fg-subtle">
            {[formatPhone(o.customer.phone), o.shipping_address.district].filter(Boolean).join(', ') || '—'}
          </span>
        </div>
      ),
    })
  if (items)
    cols.push({
      id: 'items',
      header: 'Items',
      hideOnMobile: true,
      cell: (o) => <Bn className="block max-w-[180px] truncate text-fg-muted">{linesSummary(o)}</Bn>,
    })
  cols.push({ id: 'status', header: 'Status', hideOnMobile: true, cell: (o) => <OrderStatusPill status={o.status} className="whitespace-nowrap" /> })
  cols.push({ id: 'channel', header: 'Channel', hideOnMobile: true, cell: (o) => <ChannelName channel={o.channel} compact /> })
  if (risk)
    cols.push({
      id: 'risk',
      header: 'Risk',
      hideOnMobile: true,
      cell: (o) => (o.risk_score === null ? <span className="text-xs text-fg-faint">Not assessed</span> : <RiskBadge score={o.risk_score} decision={o.risk_decision} compact className="whitespace-nowrap" />),
    })
  cols.push({
    id: 'total',
    header: 'Total',
    align: 'right',
    cell: (o) => (
      <div className="flex flex-col items-end">
        <Money fraction="auto" minor={o.total_minor} currency={o.currency} className="whitespace-nowrap text-fg" />
        {due ? <DueNote order={o} /> : null}
      </div>
    ),
  })
  cols.push({
    id: 'placed',
    header: 'Created',
    align: 'right',
    hideOnMobile: true,
    cell: (o) => <DateTime value={o.created_at} format="relative" className="whitespace-nowrap text-fg-muted" />,
  })
  return cols
}
