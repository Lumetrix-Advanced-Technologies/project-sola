import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { Lock, Plus, Trash2, Unlock } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyMutation } from '@owletly/sdk/react'
import { stock, stockKeys, type Reservation, type ReservationInput, type ReservationListParams, type ReservationState } from '@owletly/sdk/modules/stock'
import { Button, ConfirmDialog, DataTable, DateTime, Dialog, Drawer, EmptyState, Field, IconButton, Input, KeyValue, Select, useToast, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate, Segmented, StateBadge } from '../components/bits'
import { LiveCountdown } from '../components/meters'
import { ProductPicker } from '../components/ProductPicker'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useCatalogIndex, useWarehouses, attributeText } from '../lib/queries'
import { RESERVATION_STATE, holdSource } from '../lib/labels'
import { formatQty, formatUnits, parseQtyInput, sumQty } from '../lib/qty'
import { toDhakaInput } from '../lib/dates'

type StateFilter = ReservationState | 'all'
type SourceFilter = 'all' | 'order:' | 'live:'

const RELEASE_REASONS = ['Customer cancelled', 'Customer did not confirm', 'Wrong item or size', 'Stock count correction']

function NewHoldDialog({ onClose }: { onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const warehouses = useWarehouses()
  // phone:YYMMDDHHmm on the Dhaka wall clock (not UTC), so the reference matches the time on the call sheet
  const [ref, setRef] = useState(() => `phone:${toDhakaInput(new Date()).slice(2).replace(/[-:T]/g, '')}`)
  const [ttl, setTtl] = useState('60')
  const [lines, setLines] = useState<Array<{ key: number; product_id: string | null; qty: string; warehouse_id: string }>>([{ key: 1, product_id: null, qty: '1', warehouse_id: '' }])
  const [local, setLocal] = useState<Record<string, string>>({})
  const save = useOwletlyMutation((c, body: ReservationInput) => stock.createReservation(c, body), {
    onSuccess: (r) => {
      toast.toast({ title: 'Stock held', description: `${r.lines.length} ${r.lines.length === 1 ? 'line' : 'lines'} under ${r.ref}`, tone: 'ok' })
      void qc.invalidateQueries({ queryKey: stockKeys.all })
      onClose()
    },
  })
  function submit() {
    const errs: Record<string, string> = {}
    if (!ref.trim()) errs.ref = 'Give the hold a reference, like phone:rina-0112.'
    if (/^(order|live):/i.test(ref.trim())) errs.ref = 'order: and live: belong to Sales and owlLIVE. Use another prefix, like phone:.'
    const out: ReservationInput['lines'] = []
    lines.forEach((l, i) => {
      if (!l.product_id) errs[`lines.${i}.product_id`] = 'Pick a product.'
      const q = parseQtyInput(l.qty)
      if (q === null) errs[`lines.${i}.qty`] = 'Enter a quantity.'
      if (l.product_id && q) out.push({ product_id: l.product_id, qty: q, warehouse_id: l.warehouse_id || undefined })
    })
    setLocal(errs)
    if (Object.keys(errs).length) return
    save.mutate({ ref: ref.trim(), lines: out, ttl_minutes: Number(ttl) })
  }
  const err = (f: string) => local[f] ?? fieldError(save.error, f)
  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title="Hold stock"
      description="Set units aside for a phone or walk-in order so nobody else can buy them. All lines are held or none are."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" icon={<Lock />} loading={save.isPending} onClick={submit}>
            Hold stock
          </Button>
        </>
      }
    >
      <form
        noValidate
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['ref', 'lines']} /> : null}
        <div className="grid gap-4 sm:grid-cols-[1fr_12rem]">
          <Field label="Reference" required error={err('ref')} help="Unique. Holding again with the same reference updates nothing.">
            <Input value={ref} onChange={(e) => setRef(e.target.value)} className="font-mono" />
          </Field>
          <Field label="Hold for" error={err('ttl_minutes')}>
            <Select
              value={ttl}
              onChange={(e) => setTtl(e.target.value)}
              options={[
                { value: '30', label: '30 minutes' },
                { value: '60', label: '1 hour' },
                { value: '240', label: '4 hours' },
                { value: '1440', label: '1 day' },
                { value: '0', label: 'Until released' },
              ]}
            />
          </Field>
        </div>
        <ol className="flex flex-col gap-3">
          {lines.map((l, i) => (
            <li key={l.key} className="grid gap-3 rounded-lg border border-line bg-surface-2/40 p-3 sm:grid-cols-[1fr_6rem_9rem_auto] sm:items-start">
              <Field label="Product" error={err(`lines.${i}.product_id`)}>
                <ProductPicker value={l.product_id} onChange={(id) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, product_id: id } : x)))} />
              </Field>
              <Field label="Qty" error={err(`lines.${i}.qty`)}>
                <Input inputMode="decimal" value={l.qty} onChange={(e) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, qty: e.target.value } : x)))} />
              </Field>
              <Field label="From">
                <Select
                  value={l.warehouse_id}
                  onChange={(e) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, warehouse_id: e.target.value } : x)))}
                  options={[{ value: '', label: 'Best warehouse' }, ...warehouses.list.filter((w) => !w.archived_at).map((w) => ({ value: w.id, label: w.code }))]}
                />
              </Field>
              {lines.length > 1 ? (
                <IconButton aria-label={`Remove line ${i + 1}`} size="sm" className="sm:mt-6" onClick={() => setLines((ls) => ls.filter((x) => x.key !== l.key))}>
                  <Trash2 />
                </IconButton>
              ) : (
                <span />
              )}
            </li>
          ))}
        </ol>
        <div>
          <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => setLines((ls) => [...ls, { key: Date.now(), product_id: null, qty: '1', warehouse_id: '' }])}>
            Add another product
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

export function Component() {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const toast = useToast()
  const perms = usePermissions()
  const canMove = perms.can(PERM.move)
  const [state, setState] = useState<StateFilter>('active')
  const [source, setSource] = useState<SourceFilter>('all')
  const [releasing, setReleasing] = useState<Reservation | null>(null)
  const [reason, setReason] = useState(RELEASE_REASONS[0]!)
  const [creating, setCreating] = useState(false)
  const [open, setOpen] = useState<Reservation | null>(null)
  const warehouses = useWarehouses()
  const { index } = useCatalogIndex()

  const params: ReservationListParams = { limit: 50, state: state === 'all' ? undefined : state, ref: source === 'all' ? undefined : source }
  const list = useInfiniteQuery<Awaited<ReturnType<typeof stock.listReservations>>, ProblemError>({
    queryKey: stockKeys.reservations(params),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => stock.listReservations(client, { ...params, cursor: pageParam as string | null }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 10_000,
    // holds expire on their own: keep the active list honest
    refetchInterval: state === 'active' ? 30_000 : false,
  })
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data])

  const release = useOwletlyMutation((c, v: { id: string; reason: string }) => stock.releaseReservation(c, v.id, v.reason), {
    onSuccess: (r) => {
      toast.toast({ title: 'Hold released', description: `Stock under ${holdSource(r.ref).label.toLowerCase()} ${holdSource(r.ref).detail} is free to sell again.`, tone: 'ok' })
      void qc.invalidateQueries({ queryKey: stockKeys.all })
    },
  })

  function items(r: Reservation) {
    return r.lines.map((l) => {
      const p = index.byId.get(l.product_id)
      return { name: p ? p.name : 'Product', variant: p ? attributeText(p.attributes) : '', sku: p?.sku ?? '', qty: l.qty, wh: warehouses.byId.get(l.warehouse_id)?.code ?? '', id: l.product_id }
    })
  }

  const columns: Column<Reservation>[] = [
    {
      id: 'source',
      header: 'For',
      accessor: (r) => r.ref,
      sortable: true,
      cell: (r) => {
        const s = holdSource(r.ref)
        return (
          <div className="min-w-[130px]">
            <span className="block text-sm font-medium text-fg">{s.label}</span>
            <span className="block max-w-[180px] truncate font-mono text-2xs text-fg-subtle" title={r.ref}>
              {s.detail}
            </span>
          </div>
        )
      },
    },
    {
      id: 'items',
      header: 'Items',
      cell: (r) => {
        const it = items(r)
        const first = it[0]
        return (
          <div className="min-w-[200px] max-w-[280px]">
            {first ? (
              <span className="block truncate text-sm text-fg">
                {first.name}
                <span className="text-fg-subtle"> ×{formatQty(first.qty)}</span>
              </span>
            ) : null}
            {it.length > 1 ? <span className="block text-xs text-fg-subtle">and {it.length - 1} more</span> : null}
          </div>
        )
      },
    },
    { id: 'qty', header: 'Units', align: 'right', accessor: (r) => sumQty(r.lines.map((l) => l.qty)), sortable: true, cell: (r) => <span className="tabular-nums">{formatQty(sumQty(r.lines.map((l) => l.qty)))}</span> },
    { id: 'wh', header: 'From', hideOnMobile: true, cell: (r) => <span className="font-mono text-xs text-fg-muted">{[...new Set(r.lines.map((l) => warehouses.byId.get(l.warehouse_id)?.code ?? '?'))].join(', ')}</span> },
    { id: 'created', header: 'Held', accessor: (r) => r.created_at, sortable: true, hideOnMobile: true, cell: (r) => <DateTime value={r.created_at} format="relative" className="whitespace-nowrap text-sm text-fg-muted" /> },
    {
      id: 'ttl',
      header: state === 'active' ? 'Time left' : 'Expiry',
      accessor: (r) => r.expires_at ?? '9999',
      sortable: true,
      cell: (r) => (r.state === 'active' ? <LiveCountdown until={r.expires_at} /> : r.expires_at ? <DateTime value={r.expires_at} format="date" className="text-sm text-fg-subtle" /> : <span className="text-fg-faint">—</span>),
    },
    // every row shares the state when a state filter is on: only the "All" view needs the column
    ...(state === 'all' ? [{ id: 'state', header: 'State', cell: (r: Reservation) => <StateBadge meta={RESERVATION_STATE[r.state]} /> }] : []),
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (r) =>
        r.state === 'active' ? (
          <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
            <Gate allowed={canMove} loading={perms.loading}>
              <Button
                size="sm"
                icon={<Unlock />}
                aria-label={`Release ${holdSource(r.ref).label.toLowerCase()} ${holdSource(r.ref).detail}`}
                onClick={() => {
                  setReason(RELEASE_REASONS[0]!)
                  setReleasing(r)
                }}
              >
                Release
              </Button>
            </Gate>
          </span>
        ) : null,
    },
  ]

  const releasingSource = releasing ? holdSource(releasing.ref) : null

  return (
    <StockPage
      title="Holds"
      description="Stock set aside for orders, live-session comments and phone orders. Holds expire on their own; release one to sell the units again."
      actions={
        <Gate allowed={canMove} loading={perms.loading}>
          <Button variant="primary" icon={<Lock />} onClick={() => setCreating(true)}>
            Hold stock
          </Button>
        </Gate>
      }
    >
      <div className="flex flex-wrap items-center gap-3">
        <Segmented<StateFilter>
          label="State"
          value={state}
          onChange={setState}
          options={[
            { value: 'active', label: 'Holding now' },
            { value: 'committed', label: 'Shipped' },
            { value: 'released', label: 'Released' },
            { value: 'expired', label: 'Expired' },
            { value: 'all', label: 'All' },
          ]}
        />
        <Segmented<SourceFilter>
          label="Source"
          value={source}
          onChange={setSource}
          options={[
            { value: 'all', label: 'Every source' },
            { value: 'order:', label: 'Orders' },
            { value: 'live:', label: 'Live sessions' },
          ]}
        />
        {state === 'active' && !list.isPending ? (
          <span className="text-xs text-fg-subtle sm:ml-auto">
            {rows.length} {rows.length === 1 ? 'hold' : 'holds'}
            {list.hasNextPage ? ' so far' : ''}, refreshed every 30 seconds
          </span>
        ) : null}
      </div>
      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
      {release.error ? <ProblemNotice error={release.error} /> : null}
      <DataTable
        columns={columns}
        rows={list.isPending ? undefined : rows}
        loading={list.isPending}
        getRowId={(r) => r.id}
        onRowClick={(r) => setOpen(r)}
        selectedId={open?.id}
        density="compact"
        caption="Stock holds"
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={state === 'active' ? 'Nothing is held right now' : 'No holds here'}
            description={state === 'active' ? 'Orders and live-session comments hold stock automatically. Hold stock by hand for phone orders.' : 'Try another state or source.'}
          />
        }
      />

      {open ? (
        <Drawer open onClose={() => setOpen(null)} title={holdSource(open.ref).label} description={open.ref}>
          <div className="flex flex-col gap-6 p-5">
            <KeyValue
              items={[
                { label: 'State', value: <StateBadge meta={RESERVATION_STATE[open.state]} /> },
                { label: 'Held', value: <DateTime value={open.created_at} /> },
                { label: open.state === 'active' ? 'Time left' : 'Expiry', value: open.state === 'active' ? <LiveCountdown until={open.expires_at} /> : <DateTime value={open.expires_at} /> },
                ...(open.committed_at ? [{ label: 'Shipped', value: <DateTime value={open.committed_at} /> }] : []),
                ...(open.released_at ? [{ label: 'Released', value: <DateTime value={open.released_at} /> }] : []),
                ...(open.release_reason ? [{ label: 'Reason', value: open.release_reason }] : []),
                { label: 'Reference', value: open.ref, mono: true, copy: open.ref },
              ]}
            />
            {open.ref.startsWith('order:') ? (
              <Link to={`/sales/orders/${open.ref.slice(6).split(':')[0]}`} className="text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                Open the order in Sales
              </Link>
            ) : null}
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-line text-left text-xs text-fg-subtle">
                  <th className="py-1.5 font-medium">Item</th>
                  <th className="py-1.5 font-medium">From</th>
                  <th className="py-1.5 text-right font-medium">Qty</th>
                </tr>
              </thead>
              <tbody>
                {items(open).map((it, i) => (
                  <tr key={i} className="border-b border-line last:border-0">
                    <td className="py-2">
                      <Link to={`/stock/products/${it.id}`} className="block text-fg hover:underline">
                        {it.name}
                      </Link>
                      <span className="font-mono text-2xs text-fg-subtle">{it.sku}</span>
                    </td>
                    <td className="py-2 font-mono text-xs">{it.wh}</td>
                    <td className="py-2 text-right tabular-nums">{formatQty(it.qty)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {open.state === 'active' ? (
              <Gate allowed={canMove} loading={perms.loading}>
                <Button
                  icon={<Unlock />}
                  onClick={() => {
                    setReason(RELEASE_REASONS[0]!)
                    setReleasing(open)
                  }}
                >
                  Release this hold
                </Button>
              </Gate>
            ) : null}
          </div>
        </Drawer>
      ) : null}

      <ConfirmDialog
        open={Boolean(releasing)}
        onClose={() => setReleasing(null)}
        title="Release this hold?"
        description={
          releasing
            ? `${formatUnits(sumQty(releasing.lines.map((l) => l.qty)))} held for ${releasingSource?.label.toLowerCase()} ${releasingSource?.detail} ${sumQty(releasing.lines.map((l) => l.qty)) === 1 ? 'goes' : 'go'} back on sale now.${releasing.ref.startsWith('order:') ? ' The order itself is not cancelled.' : ''}`
            : undefined
        }
        confirmLabel="Release hold"
        onConfirm={async () => {
          if (!releasing) return
          await release.mutateAsync({ id: releasing.id, reason })
          setOpen(null)
        }}
      >
        <Field label="Reason" help="Kept on the hold for the audit trail.">
          <Input list="release-reasons" value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
        <datalist id="release-reasons">
          {RELEASE_REASONS.map((r) => (
            <option key={r} value={r} />
          ))}
        </datalist>
      </ConfirmDialog>
      {creating ? <NewHoldDialog onClose={() => setCreating(false)} /> : null}
    </StockPage>
  )
}
