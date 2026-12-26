import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleX, PackagePlus } from 'lucide-react'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type CourierProvider, type Shipment } from '@owletly/sdk/modules/shield'
import {
  Button,
  Checkbox,
  DataTable,
  DateTime,
  Dialog,
  EmptyState,
  Field,
  Input,
  Money,
  Textarea,
  buttonClass,
  cn,
  useToast,
  type Column,
} from '@owletly/ui'
import { Bn, Gate, OrderCell, ScoreChip } from './bits'
import { ProblemNotice, fieldError, problemMessage } from '../lib/problem'
import { COURIER, COURIERS, DECISION, courierLabel } from '../lib/labels'
import { count } from '../lib/format'
import { useOrderLookup, useShieldSettings, useThresholds } from '../lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'

// ── ready to ship ────────────────────────────────────────────────────────────────────────────

export function ReadyTab({ orders, loading, error, refetch }: { orders: Order[] | undefined; loading: boolean; error: unknown; refetch: () => void }) {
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
export function needsRebooking(s: Shipment, o: Order | undefined): boolean {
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
export function BookDialog({ orders, onClose }: { orders: Order[]; onClose: (bookedIds: string[]) => void }) {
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
