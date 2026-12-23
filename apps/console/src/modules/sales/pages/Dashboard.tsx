import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { Plus } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { sales, salesKeys, type StatsWindow } from '@owletly/sdk/modules/sales'
import { useOwletlyQuery } from '@owletly/sdk/react'
import {
  Card,
  CardBody,
  CardHeader,
  DataTable,
  DateTime,
  EmptyState,
  Money,
  OrderStatusPill,
  PageContainer,
  PageHeader,
  Skeleton,
  StatTile,
  buttonClass,
  cn,
  formatMoneyCompact,
  type Column,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import type { Order, SalesDeliveryCharge } from '@owletly/sdk/modules/sales'
import { PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice } from '../../crm/shared/problem'
import { Bn, ChannelName } from '../../crm/shared/ui'
import { formatPhone, fractionPercent, shortDay } from '../../crm/shared/format'
import { BarList } from '../components/Bars'
import { OrderCell } from '../components/orderColumns'
import { OtherCurrencies } from '../components/OtherCurrencies'
import { SalesNav } from '../components/SalesNav'
import { ALL_STATUSES, NEEDS_ACTION } from '../lib/labels'
import { useSalesStats } from '../lib/queries'
import { useBranchFilter } from '../../../shell/branch'
import { NEEDS_ACTION_KEY } from '../components/Lifecycle'

type WindowKey = 'today' | 'last_7_days' | 'last_30_days'
const WINDOWS: { key: WindowKey; label: string }[] = [
  { key: 'today', label: 'Today' },
  { key: 'last_7_days', label: '7 days' },
  { key: 'last_30_days', label: '30 days' },
]

/**
 * Delta of today against the daily average of the last 7 days (both from the same stats call). Hidden
 * while today is still empty: "-100%" at 8 am says nothing about the day.
 */
function vsAverage(today: number, week: number): number | undefined {
  const avg = week / 7
  if (avg <= 0 || today <= 0) return undefined
  return today / avg - 1
}

export function Component() {
  const perms = usePermissions()
  const navigate = useNavigate()
  const [branch] = useBranchFilter('branch') // the shell's active branch (B2): the dashboard is that branch's
  const stats = useSalesStats(branch || undefined)
  const [win, setWin] = useState<WindowKey>('today')
  const w: StatsWindow | undefined = stats.data?.[win]
  const cur = stats.data?.currency ?? 'BDT'
  const needParams = { status: NEEDS_ACTION.join(','), limit: 8 }
  const needs = useOwletlyQuery(salesKeys.orders(needParams), (c, { signal }) => sales.listOrders(c, needParams, { signal }))

  const statusRows = ALL_STATUSES.map((s) => ({ s, n: w?.by_status.find((x) => x.status === s)?.count ?? 0 })).filter((r) => r.n > 0)
  const channelRows = [...(w?.by_channel ?? [])].sort((a, b) => b.gmv_minor - a.gmv_minor)
  // Orders in a needs-action status now, whenever they were placed (the windows count by creation day).
  const waiting = (stats.data?.open_by_status ?? []).filter((x) => NEEDS_ACTION.includes(x.status)).reduce((n, x) => n + x.count, 0)
  const td = stats.data?.today
  const wk = stats.data?.last_7_days

  const columns: Column<Order>[] = [
    {
      id: 'number',
      header: 'Order',
      cell: (o) => <OrderCell order={o} />,
    },
    {
      id: 'customer',
      header: 'Customer',
      hideOnMobile: true,
      cell: (o) => (
        <div className="flex min-w-0 flex-col">
          <Bn className="truncate">{o.customer.name || 'No name'}</Bn>
          <span className="text-xs text-fg-subtle">{formatPhone(o.customer.phone)}</span>
        </div>
      ),
    },
    { id: 'status', header: 'Status', hideOnMobile: true, cell: (o) => <OrderStatusPill status={o.status} className="whitespace-nowrap" /> },
    { id: 'channel', header: 'Channel', hideOnMobile: true, cell: (o) => <ChannelName channel={o.channel} compact /> },
    { id: 'total', header: 'Total', align: 'right', cell: (o) => <Money fraction="auto" minor={o.total_minor} currency={o.currency} className="whitespace-nowrap" /> },
    { id: 'age', header: 'Placed', align: 'right', hideOnMobile: true, cell: (o) => <DateTime value={o.confirmed_at ?? o.created_at} format="relative" className="text-fg-muted" /> },
  ]

  return (
    <div style={productStyle('keeper')}>
      <PageContainer>
        <PageHeader
          title="Sales"
          description={stats.data ? `Business day ${shortDay(stats.data.business_date)}, ${zoneCity(stats.data.timezone)} time. Figures refresh every minute.` : 'Orders from every channel, from chat to doorstep.'}
          actions={
            perms.can(PERM.orderManage) ? (
              <Link to="/sales/orders/new" className={buttonClass({ variant: 'primary' })}>
                <Plus aria-hidden="true" />
                New order
              </Link>
            ) : null
          }
        />
        <SalesNav
          aside={
            <div role="radiogroup" aria-label="Period" className="flex rounded-md border border-line bg-surface p-0.5">
              {WINDOWS.map((x) => (
                <button
                  key={x.key}
                  type="button"
                  role="radio"
                  aria-checked={win === x.key}
                  onClick={() => setWin(x.key)}
                  className={cn(
                    'h-7 rounded-sm px-2.5 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
                    win === x.key ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
                  )}
                >
                  {x.label}
                </button>
              ))}
            </div>
          }
        />

        {stats.isError ? <ProblemNotice error={stats.error} title="Sales figures could not be loaded" onRetry={() => void stats.refetch()} className="mb-6" /> : null}

        <section aria-label="Key figures" className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
          <StatTile
            label="Orders placed"
            loading={stats.isPending}
            value={w ? w.orders.toLocaleString('en-IN') : '—'}
            delta={win === 'today' && td && wk && vsAverage(td.orders, wk.orders) !== undefined ? { value: vsAverage(td.orders, wk.orders)!, period: 'vs 7-day daily average' } : undefined}
          />
          <StatTile
            label="Order value"
            hint="Confirmed"
            loading={stats.isPending}
            value={w ? formatMoneyCompact(w.gmv_minor, { currency: cur }) : '—'}
            delta={win === 'today' && td && wk && vsAverage(td.gmv_minor, wk.gmv_minor) !== undefined ? { value: vsAverage(td.gmv_minor, wk.gmv_minor)!, period: 'vs 7-day daily average' } : undefined}
          />
          <StatTile label="Delivered value" hint="Cash collected" loading={stats.isPending} value={w ? formatMoneyCompact(w.delivered_gmv_minor, { currency: cur }) : '—'} />
          <StatTile
            label="Delivery rate"
            hint={w ? `${w.delivered} of ${w.delivered + w.refused + w.returned}` : undefined}
            loading={stats.isPending}
            value={w ? fractionPercent(w.delivery_rate) : '—'}
          />
          <StatTile
            label="Waiting on you"
            hint="Right now"
            loading={stats.isPending}
            value={stats.data ? waiting.toLocaleString('en-IN') : '—'}
            className="col-span-2 md:col-span-1"
          />
        </section>
        <p className="mt-2 text-xs text-fg-subtle">
          Order value counts confirmed orders placed in the period (drafts and cancellations excluded). Average order{' '}
          {w ? <Money fraction="auto" minor={w.aov_minor} currency={cur} className="text-fg-muted" /> : '—'}.
          {w?.other_currencies?.length ? <OtherCurrencies rows={w.other_currencies} currency={cur} /> : null}
        </p>

        <div className="mt-6 grid gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader title="Orders by status" description="Where the orders placed in this period are now." />
            <CardBody>
              {stats.isPending ? (
                <BarsSkeleton />
              ) : statusRows.length ? (
                <BarList
                  label="Orders by status"
                  labelWidth={150}
                  rows={statusRows.map((r) => ({
                    key: r.s,
                    label: (
                      <button
                        type="button"
                        onClick={() => navigate(`/sales/orders?status=${r.s}`)}
                        className="rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-focus"
                        aria-label={`Show ${r.s.replace(/_/g, ' ')} orders`}
                      >
                        <OrderStatusPill status={r.s as OrderStatus} />
                      </button>
                    ),
                    value: r.n,
                    display: r.n.toLocaleString('en-IN'),
                  }))}
                />
              ) : (
                <p className="py-6 text-center text-sm text-fg-subtle">No orders in this period yet.</p>
              )}
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Order value by channel" description="Confirmed orders, by where the customer reached you." />
            <CardBody>
              {stats.isPending ? (
                <BarsSkeleton />
              ) : channelRows.length ? (
                <BarList
                  label="Order value by channel"
                  rows={channelRows.map((r) => ({
                    key: r.channel,
                    label: <ChannelName channel={r.channel} />,
                    value: r.gmv_minor,
                    display: <Money fraction="auto" minor={r.gmv_minor} currency={cur} compact />,
                    note: `${r.orders} ${r.orders === 1 ? 'order' : 'orders'}`,
                  }))}
                />
              ) : (
                <p className="py-6 text-center text-sm text-fg-subtle">No confirmed orders in this period yet.</p>
              )}
            </CardBody>
          </Card>
        </div>

        <section className="mt-6" aria-labelledby="needs-action">
          <div className="mb-3 flex items-end justify-between gap-3">
            <div>
              <h2 id="needs-action" className="font-display text-md font-medium text-fg">
                Waiting on you
              </h2>
              <p className="text-sm text-fg-muted">Orders to verify, call, collect an advance for, or hand to the courier. Newest first.</p>
            </div>
            <Link to={`/sales/orders?status=${NEEDS_ACTION_KEY}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              See all
            </Link>
          </div>
          {needs.isError ? (
            <ProblemNotice error={needs.error} onRetry={() => void needs.refetch()} />
          ) : (
            <DataTable
              columns={columns}
              rows={needs.data?.data}
              loading={needs.isPending}
              getRowId={(o) => o.id}
              onRowClick={(o) => navigate(`/sales/orders/${o.id}`)}
              density="compact"
              caption="Orders waiting on you"
              empty={<EmptyState size="sm" title="Nothing is waiting" description="Every confirmed order is verified and with a courier." />}
            />
          )}
        </section>

        {stats.data ? <DeliveryNote charge={stats.data.delivery_charge} currency={cur} /> : null}
      </PageContainer>
    </div>
  )
}

/**
 * The city of the zone the server counts business days in (BUG-1025: the workspace's; a server before 2026-12-19
 * sends none and counts Dhaka days).
 */
function zoneCity(timeZone: string | undefined): string {
  const tz = timeZone || 'Asia/Dhaka'
  return (tz.split('/').pop() ?? tz).replace(/_/g, ' ')
}

/**
 * What the workspace charges for delivery, by its model (BUG-0490): Bangladesh's inside / outside Dhaka charges, or,
 * outside Bangladesh, the shop's own shipping, which the merchant sets on the Checkout links page. Nothing while the
 * workspace's model cannot be read.
 */
export function DeliveryNote({ charge, currency }: { charge: SalesDeliveryCharge; currency: string }) {
  const cur = charge.currency || currency
  if (charge.model === 'merchant_shipping') {
    const flat = charge.shipping_flat_rate_minor ?? 0
    const freeOver = charge.free_delivery_over_minor ?? 0
    return (
      <p className="mt-6 text-xs text-fg-subtle">
        Shipping:{' '}
        {flat === 0 ? (
          'free'
        ) : (
          <>
            <Money fraction="auto" minor={flat} currency={cur} /> per order
          </>
        )}
        {flat > 0 && freeOver > 0 ? (
          <>
            , free over <Money fraction="auto" minor={freeOver} currency={cur} />
          </>
        ) : null}
        {charge.pickup_enabled ? ', pickup offered' : ''}. Change it on the{' '}
        <Link to="/checkout" className="underline decoration-line-strong underline-offset-4 hover:text-fg">
          Checkout links
        </Link>{' '}
        page.
      </p>
    )
  }
  // Bangladesh's zones (a server before 2026-12-18 sends them without a model); nothing when the model is unknown
  if (charge.model === '' || charge.inside_dhaka_minor === undefined || charge.outside_dhaka_minor === undefined) return null
  return (
    <p className="mt-6 text-xs text-fg-subtle">
      Delivery charge: <Money fraction="auto" minor={charge.inside_dhaka_minor} currency={cur} /> inside Dhaka,{' '}
      <Money fraction="auto" minor={charge.outside_dhaka_minor} currency={cur} /> outside. Change it in workspace settings.
    </p>
  )
}

function BarsSkeleton() {
  return (
    <div className="flex flex-col gap-3">
      {[78, 52, 40, 24].map((w) => (
        <div key={w} className="grid grid-cols-[132px_1fr] items-center gap-3">
          <Skeleton className="h-3.5 w-20" />
          <Skeleton className="h-4" style={{ width: `${w}%` }} />
        </div>
      ))}
    </div>
  )
}
