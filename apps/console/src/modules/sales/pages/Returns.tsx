import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import { sales, salesKeys, type ReturnListParams, type ReturnState, type SalesReturn } from '@sola/sdk/modules/sales'
import { DataTable, DateTime, EmptyState, Money, PRODUCTS, PageContainer, PageHeader, TabList, Tabs, type Column } from '@sola/ui'
import { formatQty } from '../../crm/shared/format'
import { useParamState } from '../../crm/shared/hooks'
import { useCursorList } from '../../crm/shared/paging'
import { ProblemNotice } from '../../crm/shared/problem'
import { Bn } from '../../crm/shared/ui'
import { ReturnDrawer, ReturnStatePill } from '../components/ReturnParts'
import { SalesNav } from '../components/SalesNav'
import { useSalesMeta } from '../lib/queries'

const TABS: { value: 'all' | ReturnState; label: string }[] = [
  { value: 'requested', label: 'Waiting for the parcel' },
  { value: 'received', label: 'To refund' },
  { value: 'refunded', label: 'Refunded' },
  { value: 'rejected', label: 'Rejected' },
  { value: 'all', label: 'All' },
]

const COLUMNS: Column<SalesReturn>[] = [
  { id: 'number', header: 'Return', cell: (r) => <span className="whitespace-nowrap font-medium text-fg">{r.number}</span> },
  {
    id: 'order',
    header: 'Order',
    cell: (r) => (
      <Link to={`/sales/orders/${r.order_id}`} onClick={(e) => e.stopPropagation()} className="whitespace-nowrap text-fg-muted underline-offset-4 hover:text-fg hover:underline">
        {r.order_number}
      </Link>
    ),
  },
  {
    id: 'items',
    header: 'Units',
    hideOnMobile: true,
    cell: (r) => (
      <Bn className="block max-w-[260px] truncate text-fg-muted">
        {r.lines.map((l) => `${l.name}${Number(l.qty) !== 1 ? ` ×${formatQty(l.qty)}` : ''}`).join(', ')}
      </Bn>
    ),
  },
  { id: 'reason', header: 'Reason', hideOnMobile: true, cell: (r) => <Bn className="block max-w-[220px] truncate text-fg-muted">{r.reason || '—'}</Bn> },
  { id: 'state', header: 'State', cell: (r) => <ReturnStatePill state={r.state} /> },
  { id: 'origin', header: 'From', hideOnMobile: true, cell: (r) => <span className="text-fg-muted">{r.origin === 'courier' ? 'Courier' : 'Customer'}</span> },
  { id: 'refund', header: 'Refund', align: 'right', cell: (r) => <Money fraction="auto" minor={r.refund_minor} currency={r.currency} /> },
  { id: 'at', header: 'Requested', align: 'right', hideOnMobile: true, cell: (r) => <DateTime value={r.requested_at} format="relative" className="whitespace-nowrap text-fg-muted" /> },
]

export function Component() {
  const meta = useSalesMeta()
  const [tab, setTab] = useParamState('state', 'requested')
  const [open, setOpen] = useParamState('return')
  const state = (TABS.some((t) => t.value === tab) ? tab : 'requested') as 'all' | ReturnState
  const params: ReturnListParams = { limit: 50, ...(state !== 'all' ? { state } : {}) }
  const list = useCursorList(salesKeys.returns(params), (c, cursor, signal) => sales.listReturns(c, { ...params, cursor }, { signal }))
  const disabled = meta.data?.features.returns === false

  return (
    <div style={{ '--product': PRODUCTS.closer.color } as CSSProperties}>
      <PageContainer width="wide">
        <PageHeader
          title="Returns"
          description="Customer returns and parcels the courier brought back. Start a customer return from a delivered order."
        />
        <SalesNav />
        {disabled ? (
          <p className="mb-4 rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            Customer returns are turned off for this workspace (flag sales.returns). Courier returns are still recorded.
          </p>
        ) : null}
        <Tabs value={state} onValueChange={setTab}>
          <TabList aria-label="Return state" items={TABS.map((t) => ({ value: t.value, label: t.label }))} className="mb-4" />
        </Tabs>
        {list.isError ? (
          <ProblemNotice error={list.error} title="Returns could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={COLUMNS}
            rows={list.rows}
            loading={list.isPending}
            getRowId={(r) => r.id}
            onRowClick={(r) => setOpen(r.id)}
            selectedId={open || undefined}
            hasMore={list.hasMore}
            onLoadMore={list.loadMore}
            loadingMore={list.loadingMore}
            density="compact"
            caption="Returns"
            empty={
              <EmptyState
                size="sm"
                title={state === 'requested' ? 'No parcels on their way back' : state === 'received' ? 'Nothing waiting for a refund' : 'No returns here'}
                description={state === 'requested' ? 'Start a return from a delivered order when a customer wants to send something back.' : undefined}
                action={
                  state === 'requested' ? (
                    <Link to="/sales/orders?status=delivered" className="text-sm font-medium text-fg underline underline-offset-4">
                      Delivered orders
                    </Link>
                  ) : undefined
                }
              />
            }
          />
        )}
      </PageContainer>
      <ReturnDrawer returnId={open || null} onClose={() => setOpen('')} />
    </div>
  )
}
