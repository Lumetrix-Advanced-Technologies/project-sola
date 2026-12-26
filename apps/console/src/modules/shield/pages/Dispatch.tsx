import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, PackagePlus, RefreshCw, TriangleAlert } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type CourierProvider, type Shipment, type ShipmentListParams, type ShipmentStatus } from '@owletly/sdk/modules/shield'
import {
  Button,
  ConfirmDialog,
  CopyButton,
  DataTable,
  DateTime,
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
  buttonClass,
  useToast,
  type Column,
} from '@owletly/ui'
import { pagingProps, usePagedRows } from '@owletly/ui/query'
import { ShieldPage } from '../components/ShieldPage'
import { FilterBar, Gate, LabelPill, OrderCell } from '../components/bits'
import { ShipmentSummary, TrackingTimeline } from '../components/Panels'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { COURIER, COURIERS, SHIPMENT_STATUS, SHIPMENT_STATUSES, courierLabel, courierStatusLabel } from '../lib/labels'
import { count } from '../lib/format'
import { actorLabel, useOrderLookup, useTeamNames } from '../lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { BookDialog, ReadyTab, needsRebooking } from './../components/DispatchReady'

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
  const list = usePagedRows<Shipment>(shieldKeys.shipments(filter), (c, cursor, signal) => shield.listShipments(c, { ...filter, cursor }, { signal }))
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
        {...pagingProps(list)}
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
