import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ArrowLeftRight, ClipboardCheck, Search, TriangleAlert } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Product, type Quant } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, DataTable, DateTime, Drawer, EmptyState, Input, Skeleton, StatTile, cn, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Bn, Gate, ProductThumb, Segmented } from '../components/bits'
import { StockBar, StockLegend } from '../components/meters'
import { OperationDialog, type OpKind } from '../components/OperationDialog'
import { matchProducts } from '../components/ProductPicker'
import { ProblemNotice } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useCatalogIndex, useWarehouses } from '../lib/queries'
import { LOW_STOCK_DEFAULT } from '../lib/hooks'
import { formatQty, qtyNumber, qtyToScaled, scaledToNumber } from '../lib/qty'
import { OPERATION_KIND } from '../lib/labels'

interface Cell {
  onHand: number
  reserved: number
  available: number
  /** Reorder rule minimum for this product × warehouse, else the low-stock threshold. */
  threshold: number
  /** The product has (or had) stock rows here. Warehouses that never stocked it are not judged. */
  exists: boolean
}

type Status = 'ok' | 'low' | 'out'

interface Row {
  product: Product
  quants: Quant[]
  total: Cell
  byWarehouse: Map<string, Cell>
  updatedAt: string | null
}

interface View {
  cell: Cell
  status: Status
  /** Warehouse codes behind a low/out status (all-warehouses view). */
  where: string[]
  threshold: string
}

type StatusFilter = 'all' | 'low' | 'out'

/** Same rule as stock's reorder sweep: per product × warehouse, low when available < threshold. */
function statusOf(c: Cell): Status {
  if (c.available <= 0) return 'out'
  if (c.available < c.threshold) return 'low'
  return 'ok'
}

const RANK: Record<Status, number> = { ok: 0, low: 1, out: 2 }

function StatusBadge({ view }: { view: View }) {
  if (view.status === 'ok') return null
  const word = view.status === 'out' ? 'Out' : 'Low'
  return (
    <Badge tone={view.status === 'out' ? 'down' : 'degraded'} icon={<TriangleAlert aria-hidden="true" />} title={`Reorder at ${view.threshold}`}>
      {view.where.length ? `${word} at ${view.where.join(', ')}` : word}
    </Badge>
  )
}

function LocationsDrawer({ row, onClose, onAct, canMove, permsLoading }: { row: Row; onClose: () => void; onAct: (k: OpKind) => void; canMove: boolean; permsLoading: boolean }) {
  const moves = useOwletlyQuery(stockKeys.moves({ product_id: row.product.id, limit: 8 }), (c, { signal }) => stock.listMoves(c, { product_id: row.product.id, limit: 8 }, { signal }))
  const p = row.product
  return (
    <Drawer
      open
      onClose={onClose}
      width={520}
      title={p.name}
      description={`${p.sku}${p.codes[0] ? `, live code ${p.codes[0]}` : ''}`}
      footer={
        <>
          <Gate allowed={canMove} loading={permsLoading}>
            <Button icon={<ArrowLeftRight />} onClick={() => onAct('transfer')}>
              Transfer
            </Button>
          </Gate>
          <Gate allowed={canMove} loading={permsLoading}>
            <Button variant="primary" icon={<ClipboardCheck />} onClick={() => onAct('adjustment')}>
              Adjust count
            </Button>
          </Gate>
        </>
      }
    >
      <div className="flex flex-col gap-6 p-5">
        <div className="flex items-center gap-3">
          <ProductThumb product={p} size={56} />
          <div className="min-w-0">
            {p.name_bn ? <Bn className="block text-fg-muted">{p.name_bn}</Bn> : null}
            <Link to={`/stock/products/${p.parent_id ?? p.id}`} className="text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
              Open product
            </Link>
          </div>
        </div>
        <section>
          <h3 className="mb-2 font-display text-sm font-medium text-fg">By location</h3>
          {row.quants.length === 0 ? (
            <p className="text-sm text-fg-muted">No stock anywhere yet.</p>
          ) : (
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-line text-left text-xs text-fg-subtle">
                  <th className="py-1.5 font-medium">Location</th>
                  <th className="py-1.5 text-right font-medium">On hand</th>
                  <th className="py-1.5 text-right font-medium">Held</th>
                  <th className="py-1.5 text-right font-medium">Free</th>
                </tr>
              </thead>
              <tbody>
                {row.quants.map((q) => (
                  <tr key={q.id} className="border-b border-line last:border-0">
                    <td className="py-2">
                      <span className="font-mono text-xs">{q.location_code}</span>
                      {q.lot_code ? <span className="ml-1.5 text-xs text-fg-subtle">lot {q.lot_code}</span> : null}
                    </td>
                    <td className="py-2 text-right tabular-nums">{formatQty(q.qty)}</td>
                    <td className="py-2 text-right tabular-nums text-fg-muted">{formatQty(q.reserved_qty)}</td>
                    <td className={cn('py-2 text-right font-medium tabular-nums', qtyNumber(q.available_qty) <= 0 && 'text-down')}>{formatQty(q.available_qty)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </section>
        <section>
          <div className="mb-2 flex items-baseline justify-between">
            <h3 className="font-display text-sm font-medium text-fg">Recent moves</h3>
            <Link to={`/stock/moves?product=${p.id}`} className="text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
              All moves
            </Link>
          </div>
          {moves.error ? (
            <ProblemNotice error={moves.error} compact />
          ) : moves.isPending ? (
            <div className="flex flex-col gap-2">
              <Skeleton className="h-4 w-full" />
              <Skeleton className="h-4 w-2/3" />
            </div>
          ) : moves.data.data.length === 0 ? (
            <p className="text-sm text-fg-muted">No moves yet.</p>
          ) : (
            <ul className="flex flex-col divide-y divide-line text-sm">
              {moves.data.data.map((m) => (
                <li key={m.id} className="flex items-center justify-between gap-3 py-2">
                  <span className="min-w-0">
                    <span className="block text-fg">{OPERATION_KIND[m.kind].label}</span>
                    <span className="block truncate font-mono text-2xs text-fg-subtle">{m.ref || '—'}</span>
                  </span>
                  <span className="shrink-0 text-right">
                    <span className="block tabular-nums">{formatQty(m.qty)}</span>
                    <DateTime value={m.done_at ?? m.created_at} format="relative" className="text-2xs text-fg-subtle" />
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>
    </Drawer>
  )
}

export function Component() {
  const perms = usePermissions()
  const canMove = perms.can(PERM.move)
  const [params, setParams] = useSearchParams()
  const [text, setText] = useState(params.get('q') ?? '')
  const [status, setStatus] = useState<StatusFilter>((params.get('status') as StatusFilter) || 'all')
  const [warehouse, setWarehouse] = useState<string>(params.get('warehouse') ?? 'all')
  const [open, setOpen] = useState<Row | null>(null)
  const [op, setOp] = useState<{ kind: OpKind; productId: string | null; warehouseId: string | null } | null>(null)

  const warehouses = useWarehouses()
  const { index, isPending: indexPending, error: indexError } = useCatalogIndex()
  const quants = useOwletlyQuery(stockKeys.quants({ nonzero: false, limit: 1000 }), (c, { signal }) => stock.listQuants(c, { nonzero: false, limit: 1000 }, { signal }), { staleTime: 15_000 })
  const rules = useOwletlyQuery(stockKeys.reorderRules(), (c, { signal }) => stock.listReorderRules(c, undefined, { signal }), { staleTime: 60_000 })

  const activeWarehouses = useMemo(() => warehouses.list.filter((w) => !w.archived_at), [warehouses.list])

  const rows = useMemo<Row[]>(() => {
    if (!quants.data) return []
    const ruleMin = new Map<string, number>()
    for (const r of rules.data?.data ?? []) if (r.active) ruleMin.set(`${r.product_id}:${r.warehouse_id}`, qtyNumber(r.min_qty))
    const byProduct = new Map<string, Quant[]>()
    for (const q of quants.data.data) byProduct.set(q.product_id, [...(byProduct.get(q.product_id) ?? []), q])
    // stock-holding products that never had a quant are shown at zero: they are the most urgent
    for (const p of index.leaves) if (p.type === 'stockable' && !byProduct.has(p.id)) byProduct.set(p.id, [])
    const out: Row[] = []
    for (const [pid, qs] of byProduct) {
      const product = index.byId.get(pid) ?? ({ id: pid, name: qs[0]?.product_name ?? 'Unknown product', sku: qs[0]?.sku ?? '', name_bn: '', codes: [], images: [], type: 'stockable', parent_id: null, uom: 'pcs' } as unknown as Product)
      if (product.archived_at && qs.every((q) => qtyNumber(q.qty) === 0)) continue
      const by = new Map<string, Cell>()
      for (const w of activeWarehouses) by.set(w.id, { onHand: 0, reserved: 0, available: 0, threshold: ruleMin.get(`${pid}:${w.id}`) ?? LOW_STOCK_DEFAULT, exists: ruleMin.has(`${pid}:${w.id}`) })
      let oh = 0
      let rs = 0
      let av = 0
      let updated: string | null = null
      for (const q of qs) {
        const wid = q.warehouse_id ?? ''
        const c = by.get(wid) ?? { onHand: 0, reserved: 0, available: 0, threshold: ruleMin.get(`${pid}:${wid}`) ?? LOW_STOCK_DEFAULT, exists: true }
        c.exists = true
        c.onHand = scaledToNumber(qtyToScaled(c.onHand) + qtyToScaled(q.qty))
        c.reserved = scaledToNumber(qtyToScaled(c.reserved) + qtyToScaled(q.reserved_qty))
        c.available = scaledToNumber(qtyToScaled(c.available) + qtyToScaled(q.available_qty))
        by.set(wid, c)
        oh += qtyToScaled(q.qty)
        rs += qtyToScaled(q.reserved_qty)
        av += qtyToScaled(q.available_qty)
        if (!updated || q.updated_at > updated) updated = q.updated_at
      }
      const total = { onHand: scaledToNumber(oh), reserved: scaledToNumber(rs), available: scaledToNumber(av), threshold: LOW_STOCK_DEFAULT, exists: true }
      out.push({ product, quants: qs, total, byWarehouse: by, updatedAt: updated })
    }
    return out.sort((a, b) => a.product.name.localeCompare(b.product.name))
  }, [quants.data, rules.data, index, activeWarehouses])

  const scoped = useMemo(() => {
    const code = (wid: string) => warehouses.byId.get(wid)?.code ?? '?'
    const viewOf = (r: Row): View => {
      if (warehouse !== 'all') {
        const c = r.byWarehouse.get(warehouse) ?? { onHand: 0, reserved: 0, available: 0, threshold: LOW_STOCK_DEFAULT, exists: false }
        return { cell: c, status: statusOf(c), where: [], threshold: formatQty(c.threshold) }
      }
      const judged = [...r.byWarehouse].filter(([, c]) => c.exists)
      // a stockable product that was never stocked anywhere is out everywhere
      if (judged.length === 0) return { cell: r.total, status: 'out', where: [], threshold: formatQty(LOW_STOCK_DEFAULT) }
      const worst = judged.reduce<Status>((w, [, c]) => (RANK[statusOf(c)] > RANK[w] ? statusOf(c) : w), 'ok')
      const where = worst === 'ok' || r.total.available <= 0 ? [] : judged.filter(([, c]) => statusOf(c) === worst).map(([wid]) => code(wid))
      // one number when every warehouse reorders at the same level, else "MAIN 8, CTG 5"
      const same = new Set(judged.map(([, c]) => c.threshold)).size === 1
      const threshold = same ? formatQty(judged[0]![1].threshold) : judged.map(([wid, c]) => `${code(wid)} ${formatQty(c.threshold)}`).join(', ')
      return { cell: r.total, status: r.total.available <= 0 ? 'out' : worst, where, threshold }
    }
    let list = rows
      .filter((r) => warehouse === 'all' || r.byWarehouse.get(warehouse)?.exists)
      .map((r) => {
        const v = viewOf(r)
        return { ...r, view: v.cell, viewStatus: v.status, viewInfo: v }
      })
    if (text.trim()) {
      const hits = new Set(matchProducts(list.map((r) => r.product), text, 10_000).map((p) => p.id))
      list = list.filter((r) => hits.has(r.product.id))
    }
    return list
  }, [rows, warehouse, text, warehouses.byId])
  const visible = scoped.filter((r) => status === 'all' || (status === 'low' ? r.viewStatus === 'low' : r.viewStatus === 'out'))
  const counts = { low: scoped.filter((r) => r.viewStatus === 'low').length, out: scoped.filter((r) => r.viewStatus === 'out').length }
  const totals = scoped.reduce(
    (acc, r) => ({ onHand: acc.onHand + qtyToScaled(r.view.onHand), reserved: acc.reserved + qtyToScaled(r.view.reserved), skus: acc.skus + (r.view.onHand > 0 ? 1 : 0) }),
    { onHand: 0, reserved: 0, skus: 0 },
  )
  const max = Math.max(1, ...scoped.map((r) => r.view.onHand))
  const loading = quants.isPending || indexPending

  function setParam(k: string, v: string, def: string) {
    const next = new URLSearchParams(params)
    if (v && v !== def) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }

  const whCols: Column<(typeof visible)[number]>[] =
    warehouse === 'all' && activeWarehouses.length > 1
      ? activeWarehouses.map((w) => ({
          id: `wh:${w.id}`,
          header: w.code,
          align: 'right' as const,
          hideOnMobile: true,
          accessor: (r) => r.byWarehouse.get(w.id)?.available ?? 0,
          sortable: true,
          cell: (r) => {
            const c = r.byWarehouse.get(w.id)
            if (!c || !c.exists) return <span className="text-fg-faint" title={`Never stocked at ${w.name}`}>—</span>
            const s = statusOf(c)
            return (
              <span
                className={cn('whitespace-nowrap tabular-nums', s === 'out' ? 'font-medium text-down' : s === 'low' ? 'font-medium text-degraded' : '')}
                title={`${formatQty(c.available)} available of ${formatQty(c.onHand)} on hand at ${w.name}; reorder at ${formatQty(c.threshold)}`}
              >
                {formatQty(c.available)}
                <span className="text-xs font-normal text-fg-subtle"> / {formatQty(c.onHand)}</span>
              </span>
            )
          },
        }))
      : []

  const columns: Column<(typeof visible)[number]>[] = [
    {
      id: 'product',
      header: 'Product',
      accessor: (r) => r.product.name,
      sortable: true,
      cell: (r) => (
        <div className="flex min-w-[210px] items-center gap-2.5">
          <ProductThumb product={r.product} size={32} />
          <div className="min-w-0">
            <span className="block truncate font-medium text-fg">{r.product.name}</span>
            <span className="block truncate font-mono text-2xs text-fg-subtle">
              {r.product.sku}
              {r.product.codes[0] ? `  ${r.product.codes[0]}` : ''}
            </span>
          </div>
        </div>
      ),
    },
    ...whCols,
    { id: 'onhand', header: 'On hand', align: 'right', accessor: (r) => r.view.onHand, sortable: true, cell: (r) => <span className="tabular-nums">{formatQty(r.view.onHand)}</span> },
    {
      id: 'reserved',
      header: 'Held',
      align: 'right',
      accessor: (r) => r.view.reserved,
      sortable: true,
      cell: (r) => <span className={cn('tabular-nums', r.view.reserved > 0 ? 'text-fg' : 'text-fg-faint')}>{formatQty(r.view.reserved)}</span>,
    },
    {
      id: 'available',
      header: 'Available',
      align: 'right',
      accessor: (r) => r.view.available,
      sortable: true,
      cell: (r) => (
        <span className="inline-flex items-center justify-end gap-2">
          <StatusBadge view={r.viewInfo} />
          <span className={cn('font-semibold tabular-nums', r.viewStatus === 'out' ? 'text-down' : r.viewStatus === 'low' ? 'text-degraded' : 'text-fg')}>{formatQty(r.view.available)}</span>
        </span>
      ),
    },
    { id: 'bar', header: <span className="sr-only">Available and held</span>, width: 112, hideOnMobile: true, cell: (r) => <StockBar available={r.view.available} reserved={r.view.reserved} max={max} /> },
    {
      id: 'reorder',
      header: 'Reorder at',
      align: 'right',
      hideOnMobile: true,
      // "MAIN 8, CTG 5" stacks one warehouse per line
      cell: (r) => (
        <span className="flex flex-col items-end whitespace-nowrap tabular-nums text-fg-subtle">
          {r.viewInfo.threshold.split(', ').map((t) => (
            <span key={t}>{t}</span>
          ))}
        </span>
      ),
    },
  ]

  const error = quants.error ?? indexError

  return (
    <StockPage
      title="Inventory"
      description="What is on the shelf in each warehouse, what is held for orders and live sessions, and what is running low."
      actions={
        <>
          <Gate allowed={canMove} loading={perms.loading}>
            <Button icon={<ArrowLeftRight />} onClick={() => setOp({ kind: 'transfer', productId: null, warehouseId: null })}>
              Transfer
            </Button>
          </Gate>
          <Gate allowed={canMove} loading={perms.loading}>
            <Button variant="primary" icon={<ClipboardCheck />} onClick={() => setOp({ kind: 'adjustment', productId: null, warehouseId: warehouse === 'all' ? null : warehouse })}>
              Adjust stock
            </Button>
          </Gate>
        </>
      }
    >
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile label="Products in stock" value={loading ? '' : formatQty(totals.skus)} loading={loading} hint={warehouse === 'all' ? undefined : warehouses.byId.get(warehouse)?.code} />
        <StatTile label="Units on hand" value={loading ? '' : formatQty(scaledToNumber(totals.onHand))} loading={loading} />
        <StatTile label="Held for orders" value={loading ? '' : formatQty(scaledToNumber(totals.reserved))} loading={loading} hint={<Link to="/stock/reservations" className="underline underline-offset-2 hover:text-fg">See holds</Link>} />
        <StatTile label="Low or out" value={loading ? '' : `${counts.low + counts.out}`} loading={loading} hint={loading ? undefined : `${counts.out} out`} />
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="w-full sm:w-64 xl:w-80">
          <label htmlFor="inv-q" className="sr-only">
            Search inventory
          </label>
          <Input
            id="inv-q"
            type="search"
            leading={<Search />}
            placeholder="Name, SKU or live code"
            value={text}
            onChange={(e) => {
              setText(e.target.value)
              setParam('q', e.target.value.trim(), '')
            }}
          />
        </div>
        <Segmented
          label="Warehouse"
          value={warehouse}
          onChange={(v) => {
            setWarehouse(v)
            setParam('warehouse', v, 'all')
          }}
          options={[{ value: 'all', label: 'All warehouses' }, ...activeWarehouses.map((w) => ({ value: w.id, label: w.code }))]}
        />
        <Segmented<StatusFilter>
          label="Stock status"
          value={status}
          onChange={(v) => {
            setStatus(v)
            setParam('status', v, 'all')
          }}
          options={[
            { value: 'all', label: 'Everything' },
            { value: 'low', label: 'Low', count: loading ? undefined : counts.low },
            { value: 'out', label: 'Out', count: loading ? undefined : counts.out },
          ]}
        />
        <StockLegend className="w-full xl:ml-auto xl:w-auto" />
      </div>

      {error ? <ProblemNotice error={error} onRetry={() => void quants.refetch()} /> : null}
      {quants.data && quants.data.data.length >= 1000 ? (
        <p className="text-xs text-degraded">Showing the first 1,000 stock rows. Filter by warehouse to see the rest.</p>
      ) : null}

      <DataTable
        columns={columns}
        rows={loading ? undefined : visible}
        loading={loading}
        getRowId={(r) => r.product.id}
        onRowClick={(r) => setOpen(r)}
        selectedId={open?.product.id}
        density="compact"
        caption="Inventory by product"
        defaultSort={{ id: 'product', dir: 'asc' }}
        empty={
          rows.length === 0 ? (
            <EmptyState
              size="sm"
              title="No stock yet"
              description="Receive a purchase order or book a receipt to put stock on the shelf."
              action={
                <Link to="/stock/purchase-orders" className="text-sm text-fg underline underline-offset-4">
                  Purchase orders
                </Link>
              }
            />
          ) : (
            <EmptyState size="sm" title={status === 'all' ? 'Nothing matches' : status === 'low' ? 'Nothing is running low' : 'Nothing is out of stock'} description="Change the search or the filters to see more." />
          )
        }
      />
      <p className="text-xs text-fg-subtle">
        Warehouse columns read available / on hand. Available = on hand minus held. Low = under the reorder rule's minimum in that warehouse, or under {LOW_STOCK_DEFAULT} without a rule.{' '}
        <Link to="/stock/reorder-rules" className="underline underline-offset-2 hover:text-fg">
          Reorder rules
        </Link>
      </p>

      {open ? (
        <LocationsDrawer
          row={open}
          onClose={() => setOpen(null)}
          canMove={canMove}
          permsLoading={perms.loading}
          onAct={(k) => {
            setOp({ kind: k, productId: open.product.id, warehouseId: warehouse === 'all' ? null : warehouse })
            setOpen(null)
          }}
        />
      ) : null}
      {op ? <OperationDialog kind={op.kind} productId={op.productId} warehouseId={op.warehouseId} onClose={() => setOp(null)} /> : null}
      {!loading && index.truncated ? <Card className="p-3 text-xs text-fg-muted">Large catalog: product names for some rows may be missing.</Card> : null}
    </StockPage>
  )
}
