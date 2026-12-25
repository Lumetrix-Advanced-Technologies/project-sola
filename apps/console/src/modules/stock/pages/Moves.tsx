import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowDownToLine, ArrowLeftRight, ArrowRight, ChevronDown, ClipboardCheck, Trash2 } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { stock, stockKeys, type Move, type MoveListParams, type OperationKind } from '@owletly/sdk/modules/stock'
import { Button, DataTable, DateTime, EmptyState, Menu, Money, Select, cn, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { BranchSelect, useBranchName } from '../components/BranchSelect'
import { useBranchFilter } from '../../../shell/branch'
import { Gate, StateBadge } from '../components/bits'
import { ProductPicker } from '../components/ProductPicker'
import { OperationDialog, type OpKind } from '../components/OperationDialog'
import { ProblemNotice } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useCatalogIndex, useLocations } from '../lib/queries'
import { LOCATION_KIND, MOVE_STATE, OPERATION_KIND, shortRef } from '../lib/labels'
import { formatQty, qtyNumber } from '../lib/qty'

const STOCK_KINDS = new Set(['internal', 'transit'])

export function Component() {
  const client = useOwletlyClient()
  const perms = usePermissions()
  const canMove = perms.can(PERM.move)
  const [params, setParams] = useSearchParams()
  const kind = (params.get('kind') as OperationKind | null) ?? undefined
  const productId = params.get('product') ?? undefined
  const locationId = params.get('location') ?? undefined
  const [branchParam, setBranch] = useBranchFilter('branch') // the shell's active branch, or the URL's (B2)
  const branchId = branchParam || undefined
  const [op, setOp] = useState<OpKind | null>(null)
  const locations = useLocations()
  const { index } = useCatalogIndex()
  const branch = useBranchName()

  function setParam(k: string, v: string | undefined) {
    const next = new URLSearchParams(params)
    if (v) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }

  const listParams: MoveListParams = { limit: 50, kind, product_id: productId, location_id: locationId, branch_id: branchId }
  const moves = useInfiniteQuery<Awaited<ReturnType<typeof stock.listMoves>>, ProblemError>({
    queryKey: stockKeys.moves(listParams),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => stock.listMoves(client, { ...listParams, cursor: pageParam as string | null }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
  })
  const rows = useMemo(() => moves.data?.pages.flatMap((p) => p.data) ?? [], [moves.data])

  function direction(m: Move): 'in' | 'out' | 'internal' {
    const from = locations.byId.get(m.from_location_id)
    const to = locations.byId.get(m.to_location_id)
    const fromStock = from ? STOCK_KINDS.has(from.kind) : false
    const toStock = to ? STOCK_KINDS.has(to.kind) : false
    if (fromStock && toStock) return 'internal'
    return toStock ? 'in' : 'out'
  }

  function loc(id: string) {
    const l = locations.byId.get(id)
    if (!l) return <span className="text-fg-faint">—</span>
    const stockish = STOCK_KINDS.has(l.kind)
    return (
      <span className={cn('whitespace-nowrap', stockish ? 'font-mono text-xs text-fg' : 'text-xs text-fg-subtle')} title={l.name}>
        {stockish ? l.code : LOCATION_KIND[l.kind]}
      </span>
    )
  }

  const columns: Column<Move>[] = [
    {
      id: 'when',
      header: 'When',
      accessor: (m) => m.done_at ?? m.created_at,
      sortable: true,
      cell: (m) => (
        <span className="flex flex-col whitespace-nowrap">
          <DateTime value={m.done_at ?? m.created_at} format="date" className="text-sm" />
          <DateTime value={m.done_at ?? m.created_at} format="time" className="text-2xs text-fg-subtle" />
        </span>
      ),
    },
    {
      // moves posted from the console are done at once: the state only shows when it is something else
      id: 'kind',
      header: 'Kind',
      accessor: (m) => m.kind,
      sortable: true,
      cell: (m) => (
        <span className="flex flex-col items-start gap-1">
          <StateBadge meta={OPERATION_KIND[m.kind]} />
          {m.state !== 'done' ? <StateBadge meta={MOVE_STATE[m.state]} /> : null}
        </span>
      ),
    },
    {
      id: 'product',
      header: 'Product',
      accessor: (m) => index.byId.get(m.product_id)?.name ?? m.sku ?? '',
      sortable: true,
      cell: (m) => {
        const p = index.byId.get(m.product_id)
        return (
          <div className="min-w-[160px]">
            <Link to={`/stock/products/${p?.parent_id ?? m.product_id}`} className="block truncate text-fg hover:underline" onClick={(e) => e.stopPropagation()}>
              {p?.name ?? m.sku ?? 'Product'}
            </Link>
            <span className="block font-mono text-2xs text-fg-subtle">{m.sku ?? p?.sku}</span>
          </div>
        )
      },
    },
    {
      // the move's value (at average cost) rides under the quantity: one column, and the table fits a laptop
      id: 'qty',
      header: 'Qty and value',
      align: 'right',
      accessor: (m) => qtyNumber(m.qty),
      sortable: true,
      cell: (m) => {
        const d = direction(m)
        return (
          <span className="flex flex-col items-end">
            <span className={cn('font-medium tabular-nums', d === 'in' ? 'text-ok' : d === 'out' ? 'text-fg' : 'text-fg-muted')}>
              <span className="sr-only">{d === 'in' ? 'In' : d === 'out' ? 'Out' : 'Moved'} </span>
              {d === 'in' ? '+' : d === 'out' ? '−' : ''}
              {formatQty(m.qty)}
            </span>
            <Money minor={Math.round(qtyNumber(m.qty) * m.unit_cost_minor)} currency={m.currency} fraction="auto" className="whitespace-nowrap text-2xs text-fg-subtle" />
          </span>
        )
      },
    },
    {
      id: 'route',
      header: 'From and to',
      hideOnMobile: true,
      cell: (m) => (
        <span className="inline-flex items-center gap-1.5">
          {loc(m.from_location_id)}
          <ArrowRight className="size-3 text-fg-faint" aria-label="to" />
          {loc(m.to_location_id)}
        </span>
      ),
    },
    // the operation's branch: shown once the workspace has a second outlet (single-shop screens stay as they were)
    ...(branch.multi
      ? [
          {
            id: 'branch',
            header: 'Branch',
            hideOnMobile: true,
            cell: (m: Move) => <span className="whitespace-nowrap text-xs text-fg-muted">{branch.name(m.branch_id) ?? '—'}</span>,
          } satisfies Column<Move>,
        ]
      : []),
    {
      id: 'ref',
      header: 'Reference',
      hideOnMobile: true,
      cell: (m) =>
        m.ref ? (
          <span className="block max-w-[110px] truncate font-mono text-xs text-fg-muted" title={m.ref}>
            {shortRef(m.ref)}
          </span>
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
  ]

  const stockLocations = locations.list.filter((l) => STOCK_KINDS.has(l.kind) && !l.archived_at)
  const filtered = Boolean(kind || productId || locationId || branchId)

  return (
    <StockPage
      title="Moves"
      description="Every change to stock, as double-entry moves between locations: receipts, deliveries, returns, transfers, counts and write-offs."
      actions={
        canMove ? (
          <Menu
            align="end"
            width={220}
            items={[
              { id: 'adjustment', label: 'Adjust after a count', icon: <ClipboardCheck />, onSelect: () => setOp('adjustment') },
              { id: 'transfer', label: 'Transfer between locations', icon: <ArrowLeftRight />, onSelect: () => setOp('transfer') },
              { id: 'write_off', label: 'Write off damaged stock', icon: <Trash2 />, onSelect: () => setOp('write_off') },
              { id: 'receipt', label: 'Receive without a PO', icon: <ArrowDownToLine />, onSelect: () => setOp('receipt') },
            ]}
            trigger={(p) => (
              <Button {...p} variant="primary" iconEnd={<ChevronDown />}>
                New move
              </Button>
            )}
          />
        ) : (
          <Gate allowed={false} loading={perms.loading}>
            <Button variant="primary" iconEnd={<ChevronDown />}>
              New move
            </Button>
          </Gate>
        )
      }
    >
      <div className="flex flex-col gap-3 md:flex-row md:items-center">
        <Select
          aria-label="Kind"
          value={kind ?? ''}
          onChange={(e) => setParam('kind', e.target.value || undefined)}
          className="md:w-44"
          options={[{ value: '', label: 'Every kind' }, ...(Object.keys(OPERATION_KIND) as OperationKind[]).map((k) => ({ value: k, label: OPERATION_KIND[k].label }))]}
        />
        <div className="md:w-80">
          <ProductPicker value={productId ?? null} onChange={(id) => setParam('product', id ?? undefined)} placeholder="Filter by product" />
        </div>
        <Select
          aria-label="Location"
          value={locationId ?? ''}
          onChange={(e) => setParam('location', e.target.value || undefined)}
          className="md:w-48"
          options={[{ value: '', label: 'Every location' }, ...stockLocations.map((l) => ({ value: l.id, label: l.code }))]}
        />
        <BranchSelect value={branchId ?? ''} onChange={setBranch} className="md:w-52" />
        {filtered ? (
          <Button variant="ghost" size="sm" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
            Clear filters
          </Button>
        ) : null}
      </div>

      {moves.error ? <ProblemNotice error={moves.error} onRetry={() => void moves.refetch()} /> : null}
      <DataTable
        columns={columns}
        rows={moves.isPending ? undefined : rows}
        loading={moves.isPending}
        getRowId={(m) => m.id}
        density="compact"
        caption="Stock moves"
        hasMore={moves.hasNextPage}
        onLoadMore={() => void moves.fetchNextPage()}
        loadingMore={moves.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={filtered ? 'No moves match' : 'No moves yet'}
            description={filtered ? 'Try another kind, product, location or branch.' : 'Moves appear here as soon as stock is received, sold, transferred or counted.'}
          />
        }
      />
      {op ? <OperationDialog kind={op} productId={productId ?? null} onClose={() => setOp(null)} /> : null}
    </StockPage>
  )
}
