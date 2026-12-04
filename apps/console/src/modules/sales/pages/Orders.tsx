import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { Plus, Search, X } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { sales, salesKeys, type OrderListParams, type SalesChannel } from '@owletly/sdk/modules/sales'
import { Button, DataTable, EmptyState, Input, PageContainer, PageHeader, Select, buttonClass } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { addDays, dhakaToday } from '../../crm/shared/format'
import { useDebounced, useParamState } from '../../crm/shared/hooks'
import { CHANNELS, channelLabel } from '../../crm/shared/labels'
import { useCursorList } from '../../crm/shared/paging'
import { PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice } from '../../crm/shared/problem'
import { LifecycleFilter, NEEDS_ACTION_KEY } from '../components/Lifecycle'
import { SalesNav } from '../components/SalesNav'
import { orderColumns } from '../components/orderColumns'
import { ALL_STATUSES, NEEDS_ACTION, statusLabel } from '../lib/labels'
import { useSalesStats } from '../lib/queries'

const PERIODS = [
  { value: '', label: 'Any time' },
  { value: 'today', label: 'Created today' },
  { value: '7d', label: 'Last 7 days' },
  { value: '30d', label: 'Last 30 days' },
  { value: '90d', label: 'Last 90 days' },
]

function periodFrom(period: string): string | undefined {
  const today = dhakaToday()
  if (period === 'today') return today
  if (period === '7d') return addDays(today, -6)
  if (period === '30d') return addDays(today, -29)
  if (period === '90d') return addDays(today, -89)
  return undefined
}

const COLUMNS = orderColumns()

export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const stats = useSalesStats()
  const [status, setStatus] = useParamState('status')
  const [channel, setChannel] = useParamState('channel')
  const [period, setPeriod] = useParamState('period')
  const [qParam, setQParam] = useParamState('q')
  const [q, setQ] = useState(qParam)
  const dq = useDebounced(q.trim(), 300)
  useEffect(() => {
    if (dq !== qParam) setQParam(dq)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- sync the debounced box into the URL only
  }, [dq])

  const validStatus = status === NEEDS_ACTION_KEY || ALL_STATUSES.includes(status as OrderStatus) ? status : ''
  const params: OrderListParams = {
    limit: 50,
    ...(validStatus ? { status: validStatus === NEEDS_ACTION_KEY ? NEEDS_ACTION.join(',') : validStatus } : {}),
    ...(channel ? { channel: channel as SalesChannel } : {}),
    ...(periodFrom(period) ? { from: periodFrom(period) } : {}),
    ...(qParam ? { q: qParam } : {}),
  }
  const list = useCursorList(salesKeys.orders(params), (c, cursor, signal) => sales.listOrders(c, { ...params, cursor }, { signal }), { staleTime: 15_000 })
  const counts = stats.data ? Object.fromEntries(stats.data.open_by_status.map((s) => [s.status, s.count])) : undefined
  const filtered = Boolean(validStatus || channel || period || qParam)

  const clear = () => {
    setQ('')
    navigate('/sales/orders', { replace: true })
  }

  const filterLabel = validStatus === NEEDS_ACTION_KEY ? 'needing action' : validStatus ? statusLabel(validStatus).toLowerCase() : ''

  return (
    <div style={productStyle('keeper')}>
      <PageContainer width="wide">
        <PageHeader
          title="Orders"
          description="Every order from chat, checkout links, live sessions and the shop counter, newest first."
          actions={
            perms.can(PERM.orderManage) ? (
              <Link to="/sales/orders/new" className={buttonClass({ variant: 'primary' })}>
                <Plus aria-hidden="true" />
                New order
              </Link>
            ) : null
          }
        />
        <SalesNav />

        <LifecycleFilter counts={counts} value={validStatus} onChange={setStatus} />
        {stats.isError ? <p className="mt-1 text-xs text-fg-subtle">Status counts are unavailable right now; filtering still works.</p> : null}

        <div className="mt-5 flex flex-wrap items-end gap-2">
          <div className="min-w-0 flex-1 basis-64">
            <label htmlFor="orders-q" className="sr-only">
              Search orders
            </label>
            <Input
              id="orders-q"
              type="search"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Order number, customer name or phone"
              leading={<Search className="size-4" aria-hidden="true" />}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          <Select
            aria-label="Channel"
            value={channel}
            onChange={(e) => setChannel(e.target.value)}
            className="w-40"
            options={[{ value: '', label: 'All channels' }, ...CHANNELS.map((c) => ({ value: c, label: channelLabel(c) }))]}
          />
          <Select aria-label="Created" value={period} onChange={(e) => setPeriod(e.target.value)} className="w-40" options={PERIODS} />
          {filtered ? (
            <Button variant="ghost" icon={<X />} onClick={clear}>
              Clear filters
            </Button>
          ) : null}
        </div>

        <p className="mb-2 mt-4 text-sm text-fg-muted" aria-live="polite">
          {list.isPending
            ? 'Loading orders…'
            : list.rows
              ? `${list.rows.length.toLocaleString('en-IN')}${list.hasMore ? '+' : ''} ${list.rows.length === 1 ? 'order' : 'orders'}${filterLabel ? ` ${filterLabel}` : ''}${qParam ? ` matching “${qParam}”` : ''}`
              : ''}
        </p>

        {list.isError ? (
          <ProblemNotice error={list.error} title="Orders could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={COLUMNS}
            rows={list.rows}
            loading={list.isPending}
            getRowId={(o) => o.id}
            onRowClick={(o) => navigate(`/sales/orders/${o.id}`)}
            hasMore={list.hasMore}
            onLoadMore={list.loadMore}
            loadingMore={list.loadingMore}
            density="compact"
            caption="Orders"
            empty={
              filtered ? (
                <EmptyState
                  size="sm"
                  title="No orders match these filters"
                  description="Try another status or period, or search by the last digits of the phone."
                  action={
                    <Button variant="secondary" onClick={clear}>
                      Clear filters
                    </Button>
                  }
                />
              ) : (
                <EmptyState
                  title="No orders yet"
                  description="Connect a page or share your checkout link to get your first one, or type an order in by hand."
                  action={
                    perms.can(PERM.orderManage) ? (
                      <Link to="/sales/orders/new" className={buttonClass({ variant: 'primary' })}>
                        New order
                      </Link>
                    ) : null
                  }
                />
              )
            }
          />
        )}
      </PageContainer>
    </div>
  )
}
