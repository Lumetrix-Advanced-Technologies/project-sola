import { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { Plus, Search, X } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys } from '@owletly/sdk/modules/connect'
import { sales, salesKeys, type OrderListParams } from '@owletly/sdk/modules/sales'
import { Button, DataTable, EmptyState, Input, PageContainer, PageHeader, Select, buttonClass } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { addDays } from '../../crm/shared/format'
import { useWorkspaceToday } from '../../pulse/lib/range'
import { useDebounced, useParamState } from '../../crm/shared/hooks'
import { CHANNELS, channelLabel } from '../../crm/shared/labels'
import { useCursorList } from '../../crm/shared/paging'
import { PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice } from '../../crm/shared/problem'
import { LifecycleFilter, NEEDS_ACTION_KEY } from '../components/Lifecycle'
import { SalesNav } from '../components/SalesNav'
import { orderColumns } from '../components/orderColumns'
import { ALL_STATUSES, NEEDS_ACTION, statusLabel } from '../lib/labels'
import { MARKETPLACE, ORDER_PLATFORMS, channelFilterParams } from '../lib/marketplace'
import { connectionName, infoOf } from '../../connect/lib/platforms'
import { BranchSelect, useBranchName } from '../../stock/components/BranchSelect'
import { useBranchFilter } from '../../../shell/branch'
import { useSalesStats } from '../lib/queries'

const PERIODS = [
  { value: '', label: 'Any time' },
  { value: 'today', label: 'Created today' },
  { value: '7d', label: 'Last 7 days' },
  { value: '30d', label: 'Last 30 days' },
  { value: '90d', label: 'Last 90 days' },
]

/** The first day of a period ending `today`: the workspace's today, the day the server reads `from` in (BUG-1043). */
function periodFrom(period: string, today: string): string | undefined {
  if (period === 'today') return today
  if (period === '7d') return addDays(today, -6)
  if (period === '30d') return addDays(today, -29)
  if (period === '90d') return addDays(today, -89)
  return undefined
}

export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const [branch, setBranch] = useBranchFilter('branch') // the shell's active branch, or the URL's (B2)
  const stats = useSalesStats(branch || undefined) // the counts above the list follow the same branch
  const today = useWorkspaceToday()
  const [status, setStatus] = useParamState('status')
  const [channel, setChannel] = useParamState('channel')
  const [period, setPeriod] = useParamState('period')
  const [qParam, setQParam] = useParamState('q')
  const branchName = useBranchName()
  const columns = useMemo(() => orderColumns(branchName.multi ? { branch: branchName.name } : {}), [branchName.multi, branchName.name])
  const [q, setQ] = useState(qParam)
  const dq = useDebounced(q.trim(), 300)
  useEffect(() => {
    if (dq !== qParam) setQParam(dq)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- sync the debounced box into the URL only
  }, [dq])

  // every channel filter is the server's: a sales channel, a connected platform or one connected account
  const chan = channelFilterParams(channel)
  // links from before 2026-12-05 used "marketplace:<platform>"
  const channelValue = channel.startsWith(`${MARKETPLACE}:`) ? `platform:${channel.slice(MARKETPLACE.length + 1)}` : channel
  // connected accounts that send orders (disconnected ones too: their orders stay); needs connect.read
  const conns = useOwletlyQuery(connectKeys.connections(true), (c, { signal }) => connect.listConnections(c, { include_disconnected: true }, { signal }), {
    staleTime: 60_000,
    retry: false,
    enabled: perms.can('connect.read'),
  })
  const orderConns = (conns.data?.data ?? []).filter((c) => c.capabilities.includes('orders.read'))
  const validStatus = status === NEEDS_ACTION_KEY || ALL_STATUSES.includes(status as OrderStatus) ? status : ''
  const params: OrderListParams = {
    limit: 50,
    ...(validStatus ? { status: validStatus === NEEDS_ACTION_KEY ? NEEDS_ACTION.join(',') : validStatus } : {}),
    ...chan,
    ...(periodFrom(period, today) ? { from: periodFrom(period, today) } : {}),
    ...(branch ? { branch_id: branch } : {}),
    ...(qParam ? { q: qParam } : {}),
  }
  const list = useCursorList(salesKeys.orders(params), (c, cursor, signal) => sales.listOrders(c, { ...params, cursor }, { signal }), { staleTime: 15_000 })
  const rows = list.rows
  const picked = chan.connection_id ? orderConns.find((c) => c.id === chan.connection_id) : undefined
  const fromLabel = chan.platform ? infoOf(chan.platform).short : chan.connection_id ? (picked ? connectionName(picked) : 'one connected account') : chan.channel === MARKETPLACE ? 'connected shops' : ''
  const counts = stats.data ? Object.fromEntries(stats.data.open_by_status.map((s) => [s.status, s.count])) : undefined
  const filtered = Boolean(validStatus || channel || period || branch || qParam)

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
          description="Every order from chat, checkout links, live sessions, the shop counter and your connected stores and marketplaces, newest first."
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
            value={channelValue}
            onChange={(e) => setChannel(e.target.value)}
            className="w-56"
          >
            <option value="">All channels</option>
            <optgroup label="Your own channels">
              {CHANNELS.map((c) => (
                <option key={c} value={c}>
                  {channelLabel(c)}
                </option>
              ))}
            </optgroup>
            <optgroup label="Connected shops and marketplaces">
              <option value={MARKETPLACE}>All connected shops</option>
              {ORDER_PLATFORMS.map((p) => (
                <option key={p} value={`platform:${p}`}>
                  {infoOf(p).short}
                </option>
              ))}
            </optgroup>
            {orderConns.length ? (
              <optgroup label="One connected account">
                {orderConns.map((c) => (
                  <option key={c.id} value={`connection:${c.id}`}>
                    {connectionName(c)}
                    {c.status === 'disconnected' ? ' (disconnected)' : ''}
                  </option>
                ))}
              </optgroup>
            ) : chan.connection_id ? (
              <option value={channelValue}>One connected account</option>
            ) : null}
          </Select>
          <Select aria-label="Created" value={period} onChange={(e) => setPeriod(e.target.value)} className="w-40" options={PERIODS} />
          <BranchSelect value={branch} onChange={setBranch} className="w-52" />
          {filtered ? (
            <Button variant="ghost" icon={<X />} onClick={clear}>
              Clear filters
            </Button>
          ) : null}
        </div>

        <p className="mb-2 mt-4 text-sm text-fg-muted" aria-live="polite">
          {list.isPending
            ? 'Loading orders…'
            : rows
              ? `${rows.length.toLocaleString('en-IN')}${list.hasMore ? '+' : ''} ${rows.length === 1 ? 'order' : 'orders'}${fromLabel ? ` from ${fromLabel}` : ''}${filterLabel ? ` ${filterLabel}` : ''}${qParam ? ` matching “${qParam}”` : ''}`
              : ''}
        </p>

        {list.isError ? (
          <ProblemNotice error={list.error} title="Orders could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={columns}
            rows={rows}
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
