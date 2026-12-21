import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, CircleCheck, CircleX, PackagePlus, RefreshCw, TriangleAlert } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type CourierProvider, type Shipment, type ShipmentListParams, type ShipmentStatus } from '@owletly/sdk/modules/shield'
import {
  Button,
  Checkbox,
  ConfirmDialog,
  CopyButton,
  DataTable,
  DateTime,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  KeyValue,
  Money,
  Select,
  Skeleton,
  Switch,
  TabList,
  Tabs,
  Textarea,
  buttonClass,
  cn,
  useToast,
  type Column,
} from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { Bn, FilterBar, Gate, LabelPill, OrderCell, ScoreChip } from '../components/bits'
import { ShipmentSummary, TrackingTimeline } from '../components/Panels'
import { ProblemNotice, fieldError, problemMessage } from '../lib/problem'
import { COURIER, COURIERS, DECISION, SHIPMENT_STATUS, SHIPMENT_STATUSES, courierLabel, courierStatusLabel } from '../lib/labels'
import { count } from '../lib/format'
import { actorLabel, useCursorList, useOrderLookup, useShieldSettings, useTeamNames, useThresholds } from '../lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'

type Tab = 'ready' | 'parcels'

export function Component() {
  const [params, setParams] = useSearchParams()
  const tab: Tab = params.get('tab') === 'parcels' || params.get('parcel') ? 'parcels' : 'ready'
  const ready = useOwletlyQuery(salesKeys.orders({ status: 'ready_for_dispatch', limit: 200 }), (c, { signal }) =>
    sales.listOrders(c, { status: 'ready_for_dispatch', limit: 200 }, { signal }),
  )
  return (
    <ShieldPage title="Dispatch" description="Book approved orders with a courier and follow every parcel until it is delivered or comes back.">
      <Tabs
        value={tab}
        onValueChange={(v) =>
          setParams(
            () => {
              const n = new URLSearchParams()
              if (v === 'parcels') n.set('tab', 'parcels')
              return n
            },
            { replace: true },
          )
        }
      >
        <TabList
          aria-label="Dispatch"
          items={[
            { value: 'ready', label: 'Ready to ship', count: ready.data?.data.length },
            { value: 'parcels', label: 'Parcels' },
          ]}
        />
      </Tabs>
      {tab === 'ready' ? (
        <ReadyTab orders={ready.data?.data} loading={ready.isPending} error={ready.error} refetch={() => void ready.refetch()} />
      ) : (
        <ParcelsTab />
      )}
    </ShieldPage>
  )
}

// ── ready to ship ────────────────────────────────────────────────────────────────────────────

function ReadyTab({ orders, loading, error, refetch }: { orders: Order[] | undefined; loading: boolean; error: unknown; refetch: () => void }) {
  const perms = usePermissions()
  const canBook = perms.can(PERM.dispatch)
  const settings = useShieldSettings()
  const { low, high } = useThresholds(settings.data)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [booking, setBooking] = useState<Order[] | null>(null)
  const rows = orders ?? []
  const all = rows.length > 0 && rows.every((o) => picked.has(o.id))
  const some = rows.some((o) => picked.has(o.id))
  const toggle = (id: string) =>
    setPicked((p) => {
      const n = new Set(p)
      if (n.has(id)) n.delete(id)
      else n.add(id)
      return n
    })

  const columns: Column<Order>[] = [
    ...(canBook
      ? [
          {
            id: 'pick',
            header: (
              <Checkbox
                aria-label={all ? 'Unselect all orders' : 'Select all orders'}
                checked={all}
                indeterminate={some && !all}
                onChange={() => setPicked(all ? new Set() : new Set(rows.map((o) => o.id)))}
              />
            ),
            width: 44,
            cell: (o: Order) => (
              <span onClick={(e) => e.stopPropagation()} className="flex">
                <Checkbox aria-label={`Select ${o.number}`} checked={picked.has(o.id)} onChange={() => toggle(o.id)} />
              </span>
            ),
          } satisfies Column<Order>,
        ]
      : []),
    { id: 'order', header: 'Order', cell: (o) => <OrderCell orderId={o.id} order={o} /> },
    {
      id: 'to',
      header: 'Deliver to',
      cell: (o) => (
        <span className="flex flex-col">
          <Bn className="text-sm text-fg">{o.shipping_address.district || '—'}</Bn>
          <Bn className="max-w-[16rem] truncate text-xs text-fg-subtle">{[o.shipping_address.area, o.shipping_address.line1].filter(Boolean).join(', ')}</Bn>
        </span>
      ),
    },
    {
      id: 'due',
      header: 'Collect at the door',
      align: 'right',
      accessor: (o) => o.due_minor,
      sortable: true,
      cell: (o) => (
        <span className="flex flex-col items-end">
          <Money minor={o.due_minor} currency={o.currency} fraction="auto" />
          {o.advance_paid_minor > 0 ? (
            <span className="text-2xs text-fg-subtle">
              <Money minor={o.advance_paid_minor} currency={o.currency} fraction="auto" /> paid ahead
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'risk',
      header: 'Shield',
      hideOnMobile: true,
      cell: (o) =>
        o.risk_score !== null ? (
          <span className="flex flex-col gap-0.5">
            <ScoreChip score={o.risk_score} low={low} high={high} />
            {o.risk_decision && o.risk_decision in DECISION ? (
              <span className="text-2xs text-fg-subtle">{DECISION[o.risk_decision as keyof typeof DECISION].label}</span>
            ) : null}
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">Not scored</span>
        ),
    },
    {
      id: 'ready',
      header: 'Ready since',
      hideOnMobile: true,
      accessor: (o) => (o.ready_at ? new Date(o.ready_at) : null),
      sortable: true,
      cell: (o) => <DateTime value={o.ready_at} format="relative" />,
    },
    {
      id: 'book',
      header: <span className="sr-only">Book</span>,
      align: 'right',
      cell: (o) => (
        <Gate allowed={canBook} reason={NO_PERMISSION}>
          <Button
            size="sm"
            variant="secondary"
            icon={<PackagePlus />}
            disabled={!canBook}
            onClick={(e) => {
              e.stopPropagation()
              setBooking([o])
            }}
          >
            Book
          </Button>
        </Gate>
      ),
    },
  ]

  const chosen = rows.filter((o) => picked.has(o.id))
  return (
    <div className="flex flex-col gap-3">
      {error ? <ProblemNotice error={error} title="Orders did not load" onRetry={refetch} /> : null}
      <div
        className={cn(
          'flex min-h-11 flex-wrap items-center justify-between gap-3 rounded-lg py-1.5 transition-colors',
          chosen.length ? 'bg-product-soft pl-3 pr-1.5' : 'bg-transparent',
        )}
      >
        <p className="text-sm text-fg-muted">
          {chosen.length ? (
            <span className="font-medium text-fg">{chosen.length} selected</span>
          ) : (
            'Approved orders appear here. Select several to book them in one go.'
          )}
        </p>
        {chosen.length ? (
          <div className="flex gap-2">
            <Button size="sm" variant="ghost" onClick={() => setPicked(new Set())}>
              Clear
            </Button>
            <Button size="sm" variant="primary" icon={<PackagePlus />} onClick={() => setBooking(chosen)}>
              Book {chosen.length} {chosen.length === 1 ? 'parcel' : 'parcels'}
            </Button>
          </div>
        ) : null}
      </div>
      <RebookList canBook={canBook} onBook={(o) => setBooking([o])} />
      <DataTable
        caption="Orders ready to ship"
        columns={columns}
        rows={error ? [] : rows}
        loading={loading}
        getRowId={(o) => o.id}
        onRowClick={canBook ? (o) => toggle(o.id) : undefined}
        empty={
          <EmptyState
            size="sm"
            title="Nothing waiting to ship"
            description="Orders appear here once shield approves them: automatically, after the customer confirms on the call, or after the advance is paid."
            action={
              <Link to="/shield/dispatch?tab=parcels" className={buttonClass({ size: 'sm', variant: 'secondary' })}>
                See parcels on the way
              </Link>
            }
          />
        }
      />
      {booking ? (
        <BookDialog
          orders={booking}
          onClose={(booked) => {
            setBooking(null)
            if (booked.length) setPicked((p) => new Set([...p].filter((id) => !booked.includes(id))))
          }}
        />
      ) : null}
    </div>
  )
}

/**
 * A cancelled parcel leaves its order "dispatched" (owletly-core does not move it back to ready for dispatch), so
 * it would never reappear in the list above. The order still needs a parcel while its tracking id is the
 * cancelled one; booking again is allowed for such orders.
 */
function needsRebooking(s: Shipment, o: Order | undefined): boolean {
  return s.status === 'cancelled' && o?.status === 'dispatched' && (!o.tracking_id || o.tracking_id === s.tracking_code)
}

function RebookList({ canBook, onBook }: { canBook: boolean; onBook: (o: Order) => void }) {
  const cancelled = useOwletlyQuery(shieldKeys.shipments({ status: 'cancelled', limit: 50 }), (c, { signal }) =>
    shield.listShipments(c, { status: 'cancelled', limit: 50 }, { signal }),
  )
  const lookup = useOrderLookup(cancelled.data?.data.map((s) => s.order_id) ?? [])
  const seen = new Set<string>()
  const rows: { shipment: Shipment; order: Order }[] = []
  for (const s of cancelled.data?.data ?? []) {
    const o = lookup.get(s.order_id)
    if (!o || seen.has(o.id) || !needsRebooking(s, o)) continue
    seen.add(o.id)
    rows.push({ shipment: s, order: o })
  }
  if (!rows.length) return null
  return (
    <section aria-labelledby="rebook-title" className="flex flex-col gap-2 rounded-lg border border-line bg-surface px-4 py-3">
      <div>
        <h2 id="rebook-title" className="font-display text-sm font-medium text-fg">
          Parcel cancelled, order still to ship
        </h2>
        <p className="text-xs text-fg-muted">These orders lost their parcel. Book them again with any courier.</p>
      </div>
      <ul className="flex flex-col divide-y divide-line">
        {rows.map(({ shipment, order }) => (
          <li key={order.id} className="flex flex-wrap items-center justify-between gap-3 py-2">
            <OrderCell orderId={order.id} order={order} />
            <span className="text-xs text-fg-subtle">
              {courierLabel(shipment.courier)} parcel cancelled <DateTime value={shipment.cancelled_at ?? shipment.updated_at} format="relative" />
            </span>
            <Gate allowed={canBook} reason={NO_PERMISSION}>
              <Button size="sm" variant="secondary" icon={<PackagePlus />} disabled={!canBook} onClick={() => onBook(order)}>
                Book again
              </Button>
            </Gate>
          </li>
        ))}
      </ul>
    </section>
  )
}

interface BookResult {
  order: Order
  shipment?: Shipment
  error?: unknown
}

/** Courier choice, weight and note; books one or many orders (one request each, idempotent per order). */
function BookDialog({ orders, onClose }: { orders: Order[]; onClose: (bookedIds: string[]) => void }) {
  const settings = useShieldSettings()
  const enabled = settings.data?.settings.enabled_couriers?.length ? settings.data.settings.enabled_couriers : COURIERS
  const [courier, setCourier] = useState<CourierProvider | ''>('')
  const chosen = (courier || settings.data?.settings.default_courier || enabled[0] || 'steadfast') as CourierProvider
  const [weight, setWeight] = useState('')
  const [note, setNote] = useState('')
  const [running, setRunning] = useState(false)
  const [results, setResults] = useState<BookResult[] | null>(null)
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const defaultWeight = settings.data?.settings.default_parcel_weight_grams ?? 500
  const weightNum = weight.trim() ? Number(weight) : undefined
  const weightBad = weightNum !== undefined && (!Number.isInteger(weightNum) || weightNum <= 0 || weightNum > 50_000)
  const total = orders.reduce((n, o) => n + o.due_minor, 0)
  const single = orders.length === 1 ? orders[0] : undefined
  const singleError = results?.length === 1 ? results[0]?.error : undefined

  async function book() {
    if (weightBad) return
    setRunning(true)
    const out: BookResult[] = []
    for (const o of orders) {
      try {
        const s = await shield.bookShipment(client, {
          order_id: o.id,
          courier: chosen,
          ...(weightNum ? { weight_grams: weightNum } : {}),
          ...(note.trim() ? { note: note.trim() } : {}),
        })
        out.push({ order: o, shipment: s })
      } catch (error) {
        out.push({ order: o, error })
      }
      setResults([...out])
    }
    setRunning(false)
    void qc.invalidateQueries({ queryKey: shieldKeys.all })
    void qc.invalidateQueries({ queryKey: salesKeys.all })
    const ok = out.filter((r) => r.shipment)
    const failed = out.length - ok.length
    if (failed === 0) {
      toast({
        tone: 'ok',
        title: ok.length === 1 ? `Booked with ${COURIER[chosen]}` : `${ok.length} parcels booked with ${COURIER[chosen]}`,
        description: ok.length === 1 && ok[0]?.shipment?.tracking_code ? `Tracking ${ok[0].shipment.tracking_code}` : 'Tracking codes are on the Parcels tab.',
      })
      onClose(ok.map((r) => r.order.id))
    }
  }

  const done = results !== null && !running
  const failures = results?.filter((r) => r.error) ?? []
  return (
    <Dialog
      open
      onClose={() => !running && onClose(results?.filter((r) => r.shipment).map((r) => r.order.id) ?? [])}
      title={single ? `Book ${single.number}` : `Book ${orders.length} parcels`}
      description={
        <>
          The courier collects <Money minor={total} currency={orders[0]?.currency ?? 'BDT'} fraction="auto" className="font-medium text-fg" /> at the door
          {orders.length > 1 ? ' in total' : ''}.
        </>
      }
      size="md"
      footer={
        done && failures.length ? (
          <Button variant="primary" onClick={() => onClose(results.filter((r) => r.shipment).map((r) => r.order.id))}>
            Close
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={() => onClose([])} disabled={running}>
              Cancel
            </Button>
            <Button variant="primary" icon={<PackagePlus />} onClick={() => void book()} loading={running} disabled={!settings.data && settings.isPending}>
              Book with {COURIER[chosen]}
            </Button>
          </>
        )
      }
    >
      <form
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          void book()
        }}
      >
        {single ? (
          <div className="rounded-md bg-surface-2/60 px-3 py-2 text-sm">
            <Bn className="font-medium text-fg">{single.customer.name}</Bn>
            <Bn as="p" className="text-fg-muted">
              {[single.shipping_address.line1, single.shipping_address.area, single.shipping_address.district].filter(Boolean).join(', ')}
            </Bn>
          </div>
        ) : null}
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1.5 text-sm font-medium text-fg">Courier</legend>
          <div className="grid gap-2 sm:grid-cols-3">
            {COURIERS.map((c) => {
              const on = enabled.includes(c)
              const id = `courier-${c}`
              return (
                <label
                  key={c}
                  htmlFor={id}
                  className={cn(
                    'flex cursor-pointer items-center gap-2.5 rounded-md border px-3 py-2.5 text-sm transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-[var(--shield-ink)]',
                    chosen === c ? 'border-fg bg-surface-2/60' : 'border-line hover:border-line-strong',
                    !on && 'cursor-not-allowed opacity-50',
                  )}
                >
                  <input
                    id={id}
                    type="radio"
                    name="courier"
                    value={c}
                    checked={chosen === c}
                    disabled={!on || running}
                    onChange={() => setCourier(c)}
                    className="size-4 accent-[var(--shield-ink)]"
                  />
                  <span className="flex flex-col">
                    <span className="font-medium text-fg">{COURIER[c]}</span>
                    <span className="text-xs text-fg-subtle">
                      {!on ? 'Not enabled' : settings.data?.settings.default_courier === c ? 'Your default' : 'Available'}
                    </span>
                  </span>
                </label>
              )
            })}
          </div>
        </fieldset>
        <div className="grid gap-4 sm:grid-cols-[160px_1fr]">
          <Field
            label="Weight"
            help={`Grams. Default ${count(defaultWeight)} g.`}
            error={fieldError(singleError, 'weight_grams') ?? (weightBad ? 'Whole grams, up to 50,000.' : undefined)}
          >
            <Input
              inputMode="numeric"
              value={weight}
              onChange={(e) => setWeight(e.target.value)}
              placeholder={String(defaultWeight)}
              trailing={<span className="text-xs text-fg-subtle">g</span>}
              disabled={running}
            />
          </Field>
          <Field label="Note for the rider" help="Optional. Uses the order note when empty." error={fieldError(singleError, 'note')}>
            <Textarea rows={2} value={note} onChange={(e) => setNote(e.target.value)} disabled={running} placeholder="For example: call before delivery" />
          </Field>
        </div>
        {results && orders.length > 1 ? (
          <ul className="flex max-h-56 flex-col gap-1 overflow-y-auto rounded-md border border-line p-2 text-sm" aria-live="polite">
            {results.map((r) => (
              <li key={r.order.id} className="flex items-start gap-2">
                {r.shipment ? (
                  <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-label="Booked" />
                ) : (
                  <CircleX className="mt-0.5 size-4 shrink-0 text-down" aria-label="Failed" />
                )}
                <span className="font-mono text-xs leading-5">{r.order.number}</span>
                <span className="min-w-0 text-fg-muted">{r.shipment ? (r.shipment.tracking_code ?? 'Booked') : problemMessage(r.error)}</span>
              </li>
            ))}
            {running ? (
              <li className="text-xs text-fg-subtle">
                Booking {results.length + 1} of {orders.length}…
              </li>
            ) : null}
          </ul>
        ) : null}
        {singleError ? <ProblemNotice error={singleError} compact handledFields={['weight_grams', 'note']} /> : null}
        {done && failures.length > 1 ? (
          <p className="text-sm text-fg-muted">{failures.length} could not be booked. They stay in Ready to ship; try again from the list.</p>
        ) : null}
      </form>
    </Dialog>
  )
}

// ── parcels ──────────────────────────────────────────────────────────────────────────────────

function ParcelsTab() {
  const [params, setParams] = useSearchParams()
  const status = (params.get('status') ?? '') as ShipmentStatus | ''
  const courier = (params.get('courier') ?? '') as CourierProvider | ''
  const attention = params.get('attention') === '1'
  const parcelId = params.get('parcel')
  const filter: ShipmentListParams = useMemo(
    () => ({ limit: 50, ...(status ? { status } : {}), ...(courier ? { courier } : {}), ...(attention ? { needs_attention: true } : {}) }),
    [status, courier, attention],
  )
  const list = useCursorList<Shipment>(shieldKeys.shipments(filter), (c, cursor, signal) => shield.listShipments(c, { ...filter, cursor }, { signal }))
  const orders = useOrderLookup(list.rows?.map((s) => s.order_id) ?? [])
  const set = (key: string, value: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.set('tab', 'parcels')
        if (value) n.set(key, value)
        else n.delete(key)
        return n
      },
      { replace: true },
    )

  const columns: Column<Shipment>[] = [
    { id: 'order', header: 'Order', cell: (s) => <OrderCell orderId={s.order_id} order={orders.get(s.order_id)} loading={orders.loading} link={false} /> },
    {
      id: 'courier',
      header: 'Courier',
      cell: (s) => (
        <span className="flex flex-col">
          <span className="text-sm text-fg">{courierLabel(s.courier)}</span>
          {s.tracking_code ? (
            <span className="flex items-center gap-1">
              <span className="max-w-[11rem] truncate font-mono text-2xs text-fg-subtle">{s.tracking_code}</span>
              <span onClick={(e) => e.stopPropagation()}>
                <CopyButton text={s.tracking_code} size="xs" label="Copy tracking code" />
              </span>
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      cell: (s) => (
        <span className="flex flex-col items-start gap-0.5">
          <span className="flex items-center gap-1.5">
            <LabelPill label={SHIPMENT_STATUS[s.status]} />
            {s.needs_attention ? (
              <span className="inline-flex items-center gap-1 text-2xs font-medium text-fg">
                <TriangleAlert className="size-3" aria-hidden="true" />
                Attention
              </span>
            ) : null}
          </span>
          {s.courier_status ? <span className="text-2xs text-fg-subtle">{courierStatusLabel(s.courier_status)}</span> : null}
        </span>
      ),
    },
    {
      id: 'cod',
      header: 'COD',
      align: 'right',
      accessor: (s) => s.cod_amount_minor,
      sortable: true,
      cell: (s) => (
        <span className="flex flex-col items-end">
          <Money minor={s.cod_amount_minor} currency={s.currency} fraction="auto" />
          {s.cod_collected_minor !== null ? (
            <span className="text-2xs text-fg-subtle">
              <Money minor={s.cod_collected_minor} currency={s.currency} fraction="auto" /> collected
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'booked',
      header: 'Booked',
      accessor: (s) => new Date(s.booked_at),
      sortable: true,
      hideOnMobile: true,
      cell: (s) => <DateTime value={s.booked_at} />,
    },
    {
      id: 'updated',
      header: 'Last update',
      hideOnMobile: true,
      cell: (s) => {
        const last = [...(s.events ?? [])].sort((a, b) => new Date(b.at).getTime() - new Date(a.at).getTime())[0]
        return <DateTime value={last?.at ?? s.updated_at} format="relative" />
      },
    },
  ]

  return (
    <div className="flex flex-col gap-3">
      <FilterBar
        aside={
          list.rows ? (
            <span>
              {count(list.rows.length)}
              {list.hasNextPage ? '+' : ''} parcels
            </span>
          ) : null
        }
      >
        <Field label="Status" className="w-40">
          <Select
            size="sm"
            value={status}
            onChange={(e) => set('status', e.target.value)}
            placeholder="Every status"
            options={SHIPMENT_STATUSES.map((s) => ({ value: s, label: SHIPMENT_STATUS[s].label }))}
          />
        </Field>
        <Field label="Courier" className="w-36">
          <Select
            size="sm"
            value={courier}
            onChange={(e) => set('courier', e.target.value)}
            placeholder="Every courier"
            options={COURIERS.map((c) => ({ value: c, label: COURIER[c] }))}
          />
        </Field>
        <label className="flex h-7 items-center gap-2 self-end text-sm text-fg-muted">
          <Switch
            size="sm"
            tone="product"
            checked={attention}
            onCheckedChange={(v) => set('attention', v ? '1' : '')}
            aria-label="Only parcels needing attention"
          />
          Needs attention only
        </label>
      </FilterBar>
      {list.error ? <ProblemNotice error={list.error} title="Parcels did not load" onRetry={() => void list.refetch()} /> : null}
      <DataTable
        caption="Parcels"
        columns={columns}
        rows={list.error ? [] : list.rows}
        loading={list.isPending}
        getRowId={(s) => s.id}
        onRowClick={(s) => set('parcel', s.id)}
        selectedId={parcelId ?? undefined}
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={status || courier || attention ? 'No parcel matches' : 'No parcel booked yet'}
            description={status || courier || attention ? 'Change the filters to see more.' : 'Book an approved order on the Ready to ship tab.'}
          />
        }
      />
      <ParcelDrawer id={parcelId} fromList={list.rows?.find((s) => s.id === parcelId)} onClose={() => set('parcel', '')} />
    </div>
  )
}

function ParcelDrawer({ id, fromList, onClose }: { id: string | null; fromList?: Shipment; onClose: () => void }) {
  const one = useOwletlyQuery(['shield', 'shipment', id ?? ''] as const, (c, { signal }) => shield.getShipment(c, id!, { signal }), {
    enabled: Boolean(id),
    initialData: fromList,
  })
  const s = one.data ?? fromList
  const lookup = useOrderLookup(s ? [s.order_id] : [])
  const order = s ? lookup.get(s.order_id) : undefined
  const perms = usePermissions()
  const canManage = perms.can(PERM.dispatch)
  const names = useTeamNames()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [cancelling, setCancelling] = useState(false)
  const [rebook, setRebook] = useState(false)
  const [reason, setReason] = useState('')
  const refresh = useOwletlyMutation((c) => shield.refreshShipment(c, id!), {
    onSuccess: (sh) => {
      qc.setQueryData(['shield', 'shipment', id ?? ''] as const, sh)
      void qc.invalidateQueries({ queryKey: ['shield', 'shipments'] })
      toast({
        tone: 'ok',
        title: 'Tracking checked',
        description: `${courierLabel(sh.courier)} says: ${courierStatusLabel(sh.courier_status) || SHIPMENT_STATUS[sh.status].label}.`,
      })
    },
    onError: (e) => toast({ tone: 'down', title: 'Tracking check failed', description: problemMessage(e) }),
  })
  const cancel = useOwletlyMutation((c, why: string) => shield.cancelShipment(c, id!, why || undefined), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.all })
      toast({ tone: 'ok', title: 'Parcel cancelled', description: 'Book the order again from here or from Ready to ship.' })
    },
  })
  const notFound = one.error instanceof ProblemError && one.error.status === 404

  return (
    <Drawer
      open={Boolean(id)}
      onClose={onClose}
      title={s ? `${courierLabel(s.courier)} parcel` : 'Parcel'}
      description={order ? `${order.number}, ${order.customer?.name ?? ''}` : s?.merchant_ref}
      width={520}
      footer={
        s ? (
          <>
            <Link to={`/shield/orders/${s.order_id}`} className={buttonClass({ variant: 'ghost' })}>
              Open order
            </Link>
            {s.status === 'booked' ? (
              <Gate allowed={canManage} reason={NO_PERMISSION}>
                <Button variant="secondary" icon={<Ban />} disabled={!canManage} onClick={() => setCancelling(true)}>
                  Cancel parcel
                </Button>
              </Gate>
            ) : null}
            {needsRebooking(s, order) ? (
              <Gate allowed={canManage} reason={NO_PERMISSION}>
                <Button variant="primary" icon={<PackagePlus />} disabled={!canManage} onClick={() => setRebook(true)}>
                  Book again
                </Button>
              </Gate>
            ) : null}
            {s.status === 'booked' || s.status === 'in_transit' ? (
              <Gate allowed={canManage} reason={NO_PERMISSION}>
                <Button variant="primary" icon={<RefreshCw />} disabled={!canManage} loading={refresh.isPending} onClick={() => refresh.mutate()}>
                  Check tracking now
                </Button>
              </Gate>
            ) : null}
          </>
        ) : null
      }
    >
      <div className="flex flex-col gap-6 p-5">
        {notFound ? (
          <p className="text-sm text-fg-muted">This parcel does not exist in this workspace.</p>
        ) : one.error ? (
          <ProblemNotice error={one.error} compact />
        ) : null}
        {!s && !one.error ? <Skeleton className="h-40 w-full" /> : null}
        {s ? (
          <>
            <ShipmentSummary shipment={s} />
            {s.needs_attention ? (
              <p className="flex items-start gap-2 rounded-md border border-line bg-surface-2/60 px-3 py-2 text-sm text-fg">
                <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                {s.track_failures > 0
                  ? `Tracking failed ${s.track_failures} times in a row. Check the courier's panel, then refresh or re-book.`
                  : 'The courier cancelled or lost track of this parcel. Re-book it or contact the courier.'}
              </p>
            ) : null}
            <section aria-labelledby="parcel-track">
              <h3 id="parcel-track" className="mb-3 font-display text-sm font-medium text-fg">
                Tracking
              </h3>
              <TrackingTimeline shipment={s} />
              {s.last_tracked_at ? (
                <p className="mt-3 text-xs text-fg-subtle">
                  Last checked <DateTime value={s.last_tracked_at} format="relative" />
                </p>
              ) : null}
            </section>
            <section aria-labelledby="parcel-money">
              <h3 id="parcel-money" className="mb-3 font-display text-sm font-medium text-fg">
                Money
              </h3>
              <KeyValue
                items={[
                  { label: 'Cash to collect', value: <Money minor={s.cod_amount_minor} currency={s.currency} fraction="auto" /> },
                  {
                    label: 'Collected',
                    value: s.cod_collected_minor !== null ? <Money minor={s.cod_collected_minor} currency={s.currency} fraction="auto" /> : 'Not yet',
                  },
                  { label: 'Delivery fee', value: <Money minor={s.delivery_fee_minor} currency={s.currency} fraction="auto" /> },
                  { label: 'Return fee if refused', value: <Money minor={s.return_fee_minor} currency={s.currency} fraction="auto" /> },
                  ...(s.cod_fee_minor !== null ? [{ label: 'COD fee', value: <Money minor={s.cod_fee_minor} currency={s.currency} fraction="auto" /> }] : []),
                  {
                    label: 'Courier payout',
                    value: s.settlement_id ? (
                      <span>
                        {s.settlement_id}, <DateTime value={s.settled_at} format="date" />
                      </span>
                    ) : (
                      'Not paid out yet'
                    ),
                  },
                ]}
              />
            </section>
            <section aria-labelledby="parcel-ref">
              <h3 id="parcel-ref" className="mb-3 font-display text-sm font-medium text-fg">
                References
              </h3>
              <KeyValue
                items={[
                  { label: 'Your reference', value: s.merchant_ref, mono: true, copy: s.merchant_ref },
                  ...(s.consignment_id ? [{ label: 'Consignment', value: s.consignment_id, mono: true, copy: s.consignment_id }] : []),
                  ...(s.tracking_code ? [{ label: 'Tracking code', value: s.tracking_code, mono: true, copy: s.tracking_code }] : []),
                  {
                    label: 'Booked',
                    value: (
                      <span>
                        <DateTime value={s.booked_at} />
                        {s.source === 'auto' ? ', automatically' : s.source === 'manual' ? `, by ${actorLabel(s.booked_by, names)}` : ''}
                      </span>
                    ),
                  },
                  ...(s.return_reason
                    ? [{ label: 'Came back because', value: s.return_reason === 'refused' ? 'Refused at the door' : 'Could not be delivered' }]
                    : []),
                ]}
              />
            </section>
          </>
        ) : null}
      </div>
      <ConfirmDialog
        open={cancelling}
        onClose={() => {
          setCancelling(false)
          setReason('')
        }}
        title="Cancel this parcel?"
        description="Only parcels still waiting for pickup can be cancelled. The order keeps its place: book it again with any courier."
        confirmLabel="Cancel parcel"
        cancelLabel="Keep parcel"
        tone="danger"
        onConfirm={async () => {
          try {
            await cancel.mutateAsync(reason.trim())
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      >
        <Field label="Reason" help="Optional. Saved with the parcel.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="For example: customer asked to wait" />
        </Field>
      </ConfirmDialog>
      {rebook && order ? <BookDialog orders={[order]} onClose={() => setRebook(false)} /> : null}
    </Drawer>
  )
}
