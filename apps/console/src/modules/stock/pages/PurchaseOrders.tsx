import { useMemo } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { FilePlus } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { stock, stockKeys, type POListParams, type PurchaseOrder, type PurchaseOrderState } from '@owletly/sdk/modules/stock'
import { Button, DataTable, DateTime, EmptyState, Money, cn, formatDateTime, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate, Segmented, StateBadge } from '../components/bits'
import { ProblemNotice } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useWarehouses } from '../lib/queries'
import { PO_ORIGIN, PO_STATE } from '../lib/labels'
import { dhakaDate, dhakaDayStart } from '../lib/dates'

type StateFilter = PurchaseOrderState | 'open' | 'all'

export function Component() {
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const perms = usePermissions()
  const canBuy = perms.can(PERM.purchase)
  const [params, setParams] = useSearchParams()
  const state = (params.get('state') as StateFilter | null) ?? 'all'
  const warehouses = useWarehouses()

  const listParams: POListParams = { limit: 50, state: state === 'all' || state === 'open' ? undefined : state }
  const list = useInfiniteQuery<Awaited<ReturnType<typeof stock.listPurchaseOrders>>, ProblemError>({
    queryKey: stockKeys.purchaseOrders(listParams),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => stock.listPurchaseOrders(client, { ...listParams, cursor: pageParam as string | null }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
  })
  const rows = useMemo(() => {
    const all = list.data?.pages.flatMap((p) => p.data) ?? []
    return state === 'open' ? all.filter((p) => p.state === 'draft' || p.state === 'sent') : all
  }, [list.data, state])
  const today = dhakaDate(new Date())

  const columns: Column<PurchaseOrder>[] = [
    { id: 'number', header: 'Number', accessor: (p) => p.number, sortable: true, cell: (p) => <span className="whitespace-nowrap font-mono text-sm font-medium text-fg">{p.number}</span> },
    { id: 'vendor', header: 'Supplier', accessor: (p) => p.vendor_name, sortable: true, cell: (p) => <span className="block max-w-[240px] truncate">{p.vendor_name || <span className="text-fg-faint">No supplier yet</span>}</span> },
    { id: 'state', header: 'State', accessor: (p) => p.state, sortable: true, cell: (p) => <StateBadge meta={PO_STATE[p.state]} /> },
    { id: 'wh', header: 'Deliver to', hideOnMobile: true, cell: (p) => <span className="font-mono text-xs">{warehouses.byId.get(p.warehouse_id)?.code ?? '—'}</span> },
    {
      id: 'expected',
      header: 'Expected',
      accessor: (p) => p.expected_on ?? '',
      sortable: true,
      cell: (p) => {
        if (!p.expected_on) return <span className="text-fg-faint">—</span>
        const late = p.state === 'sent' && p.expected_on < today
        return (
          <span className={cn('whitespace-nowrap text-sm', late && 'font-medium text-degraded')}>
            {formatDateTime(dhakaDayStart(p.expected_on), 'date')}
            {late ? ' (late)' : ''}
          </span>
        )
      },
    },
    { id: 'origin', header: 'Source', hideOnMobile: true, cell: (p) => <span className="whitespace-nowrap text-sm text-fg-muted">{PO_ORIGIN[p.origin] ?? p.origin}</span> },
    { id: 'total', header: 'Total', align: 'right', accessor: (p) => p.total_minor, sortable: true, cell: (p) => <Money minor={p.total_minor} currency={p.currency} fraction="auto" className="whitespace-nowrap font-medium" /> },
    { id: 'updated', header: 'Updated', hideOnMobile: true, accessor: (p) => p.updated_at, sortable: true, cell: (p) => <DateTime value={p.updated_at} format="relative" className="whitespace-nowrap text-sm text-fg-muted" /> },
  ]

  return (
    <StockPage
      title="Purchase orders"
      description="What you ordered from suppliers, what is on the way and what arrived. Receiving books the stock and updates the average cost."
      actions={
        <Gate allowed={canBuy} loading={perms.loading}>
          <Button variant="primary" icon={<FilePlus />} onClick={() => navigate('/stock/purchase-orders/new')}>
            New purchase order
          </Button>
        </Gate>
      }
    >
      <Segmented<StateFilter>
        label="State"
        value={state}
        onChange={(v) => {
          const next = new URLSearchParams(params)
          if (v === 'all') next.delete('state')
          else next.set('state', v)
          setParams(next, { replace: true })
        }}
        options={[
          { value: 'all', label: 'All' },
          { value: 'open', label: 'Open' },
          { value: 'draft', label: 'Drafts' },
          { value: 'sent', label: 'Sent' },
          { value: 'received', label: 'Received' },
          { value: 'cancelled', label: 'Cancelled' },
        ]}
        className="self-start"
      />
      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
      <DataTable
        columns={columns}
        rows={list.isPending ? undefined : rows}
        loading={list.isPending}
        getRowId={(p) => p.id}
        onRowClick={(p) => navigate(`/stock/purchase-orders/${p.id}`)}
        density="compact"
        caption="Purchase orders"
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={state === 'all' ? 'No purchase orders yet' : 'Nothing in this state'}
            description={state === 'all' ? 'Order stock from a supplier, or let reorder rules draft orders when stock runs low.' : 'Try another state.'}
            action={
              state === 'all' ? (
                <Gate allowed={canBuy} loading={perms.loading}>
                  <Button icon={<FilePlus />} onClick={() => navigate('/stock/purchase-orders/new')}>
                    New purchase order
                  </Button>
                </Gate>
              ) : undefined
            }
          />
        }
      />
    </StockPage>
  )
}
