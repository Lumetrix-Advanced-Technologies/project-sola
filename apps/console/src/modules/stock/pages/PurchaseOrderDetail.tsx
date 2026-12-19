import { useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, ChevronRight, PackageCheck, Pencil, Plus, Save, Send, Trash2 } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type POInput, type POLineInput, type POPatch, type PurchaseOrder } from '@owletly/sdk/modules/stock'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DateTime,
  Dialog,
  Field,
  IconButton,
  Input,
  KeyValue,
  Money,
  Select,
  Skeleton,
  SkeletonText,
  Textarea,
  cn,
  formatDateTime,
  formatMoney,
  useToast,
} from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate, ProductThumb, StateBadge } from '../components/bits'
import { ProductPicker } from '../components/ProductPicker'
import { VendorPicker, type VendorValue } from '../components/VendorPicker'
import { ProblemNotice, fieldError, isNotFound } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useCatalogIndex, useWarehouses } from '../lib/queries'
import { PO_ORIGIN, PO_STATE } from '../lib/labels'
import { formatQty, formatUnits, parseQtyInput, qtyNumber, qtyToScaled, scaledToNumber } from '../lib/qty'
import { dhakaDayStart } from '../lib/dates'
import { MoneyInput } from '../../../lib/MoneyInput'
import { amountExample, parseAmount } from '../../../lib/money'
import { useMoneyCurrency } from '../../../lib/useCurrency'

interface LineDraft {
  key: number
  product_id: string | null
  qty: string
  cost: string
}

let seq = 1

function costText(minor: number | null | undefined, currency: string): string {
  if (!minor) return ''
  return formatMoney(minor, { currency, fraction: 'auto', symbol: false })
}

/** Draft / new PO editor: supplier, warehouse, expected date, lines. */
function POEditor({ po, onDone, onCancel }: { po?: PurchaseOrder; onDone: (po: PurchaseOrder) => void; onCancel: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const warehouses = useWarehouses()
  const { index } = useCatalogIndex()
  // the order's currency; a new one is in the workspace's, as the server creates it (BUG-0490, BUG-1024)
  const currency = useMoneyCurrency(po?.currency)
  const [vendor, setVendor] = useState<VendorValue>({ contact_id: po?.vendor_contact_id ?? null, name: po?.vendor_name ?? '' })
  const [warehouseId, setWarehouseId] = useState(po?.warehouse_id ?? '')
  const [expected, setExpected] = useState(po?.expected_on ?? '')
  const [note, setNote] = useState(po?.note ?? '')
  const [lines, setLines] = useState<LineDraft[]>(() =>
    po?.lines?.length ? po.lines.map((l) => ({ key: seq++, product_id: l.product_id, qty: qtyNumber(l.qty).toString(), cost: costText(l.unit_cost_minor, po.currency) })) : [{ key: seq++, product_id: null, qty: '', cost: '' }],
  )
  const [local, setLocal] = useState<Record<string, string>>({})

  const total = lines.reduce((s, l) => {
    const q = qtyNumber(parseQtyInput(l.qty) ?? 0)
    const p = l.product_id ? index.byId.get(l.product_id) : undefined
    const c = l.cost.trim() ? (parseAmount(l.cost, currency) ?? 0) : (p?.cost_minor ?? 0)
    return s + Math.round(q * c)
  }, 0)

  const save = useOwletlyMutation<PurchaseOrder, POInput | POPatch>((c, body) => (po ? stock.updatePurchaseOrder(c, po.id, body as POPatch) : stock.createPurchaseOrder(c, body as POInput)), {
    onSuccess: (saved) => {
      toast.toast({ title: po ? 'Purchase order saved' : 'Draft purchase order created', description: saved.number, tone: 'ok' })
      qc.setQueryData(stockKeys.purchaseOrder(saved.id), saved)
      void qc.invalidateQueries({ queryKey: ['stock', 'purchase-orders'] })
      void qc.invalidateQueries({ queryKey: ['stock', 'stock-levels'] })
      onDone(saved)
    },
  })

  function submit() {
    const errs: Record<string, string> = {}
    const out: POLineInput[] = []
    lines.forEach((l, i) => {
      if (!l.product_id) errs[`lines.${i}.product_id`] = 'Pick a product.'
      const q = parseQtyInput(l.qty)
      if (q === null) errs[`lines.${i}.qty`] = 'Enter a quantity.'
      let cost: number | undefined
      if (l.cost.trim()) {
        const v = parseAmount(l.cost, currency)
        if (v === null) errs[`lines.${i}.unit_cost_minor`] = `Enter the unit cost, ${amountExample(currency, 450)}.`
        else cost = v
      }
      if (l.product_id && q) out.push({ product_id: l.product_id, qty: q, unit_cost_minor: cost })
    })
    // only when no line has its own error (a picked product with an empty qty already says "Enter a quantity")
    if (out.length === 0 && Object.keys(errs).length === 0) errs['lines.0.product_id'] = 'Add at least one product.'
    setLocal(errs)
    if (Object.keys(errs).length) return
    const common = { vendor_contact_id: vendor.contact_id ?? undefined, vendor_name: vendor.name.trim() || undefined, expected_on: expected || undefined, note: note.trim() || undefined, lines: out }
    save.mutate(po ? { ...common, version: po.version } : { ...common, warehouse_id: warehouseId || undefined }) // currency: the workspace's (BUG-0490)
  }
  const err = (f: string) => local[f] ?? fieldError(save.error, f)
  const conflict = save.error instanceof ProblemError && save.error.is('version_conflict')

  return (
    <form
      noValidate
      className="flex flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      {save.error ? <ProblemNotice error={save.error} handledFields={['vendor_name', 'vendor_contact_id', 'expected_on', 'note', 'lines']} onRetry={conflict ? () => void qc.invalidateQueries({ queryKey: stockKeys.purchaseOrder(po!.id) }) : undefined} /> : null}
      <Card>
        <CardHeader title="Supplier and delivery" />
        <CardBody className="grid gap-4 md:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]">
          <Field label="Supplier" error={err('vendor_name') ?? err('vendor_contact_id')}>
            <VendorPicker value={vendor} onChange={setVendor} />
          </Field>
          <Field label="Deliver to" error={err('warehouse_id')} help={po ? 'Fixed once created.' : undefined}>
            <Select
              value={warehouseId}
              disabled={Boolean(po)}
              onChange={(e) => setWarehouseId(e.target.value)}
              options={[{ value: '', label: `Default (${warehouses.defaultWarehouse?.code ?? 'MAIN'})` }, ...warehouses.list.filter((w) => !w.archived_at).map((w) => ({ value: w.id, label: `${w.code}, ${w.name}` }))]}
            />
          </Field>
          <Field label="Expected on" error={err('expected_on')} help="Dhaka date.">
            <Input type="date" value={expected} onChange={(e) => setExpected(e.target.value)} />
          </Field>
          <Field label="Note for the supplier" error={err('note')} className="md:col-span-3">
            <Textarea rows={2} value={note} onChange={(e) => setNote(e.target.value)} placeholder="Colours, packing, delivery window" />
          </Field>
        </CardBody>
      </Card>
      <Card>
        <CardHeader title="Lines" description="Leave the unit cost empty to use the product's average cost." />
        <CardBody className="flex flex-col gap-3">
          <ol className="flex flex-col gap-3">
            {lines.map((l, i) => {
              const p = l.product_id ? index.byId.get(l.product_id) : undefined
              const q = qtyNumber(parseQtyInput(l.qty) ?? 0)
              const c = l.cost.trim() ? (parseAmount(l.cost, currency) ?? 0) : (p?.cost_minor ?? 0)
              return (
                <li key={l.key} className="grid gap-3 rounded-lg border border-line bg-surface-2/40 p-3 md:grid-cols-[minmax(0,1fr)_6rem_9rem_8rem_auto] md:items-start">
                  <Field label="Product" error={err(`lines.${i}.product_id`)}>
                    <ProductPicker value={l.product_id} onChange={(id) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, product_id: id } : x)))} filter={(x) => x.type !== 'service' && x.variant_count === 0} />
                  </Field>
                  <Field label="Qty" error={err(`lines.${i}.qty`)}>
                    <Input inputMode="decimal" value={l.qty} onChange={(e) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, qty: e.target.value } : x)))} className="tabular-nums" />
                  </Field>
                  <Field label="Unit cost" error={err(`lines.${i}.unit_cost_minor`)}>
                    <MoneyInput
                      currency={currency}
                      value={l.cost}
                      placeholder={p ? costText(p.cost_minor, currency) : ''}
                      onChange={(e) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, cost: e.target.value } : x)))}
                    />
                  </Field>
                  <div className="flex flex-col gap-1.5">
                    <span className="text-sm font-medium text-fg">Line total</span>
                    <span className="flex h-8.5 items-center justify-end text-sm md:justify-start">
                      <Money minor={Math.round(q * c)} currency={currency} fraction="auto" />
                    </span>
                  </div>
                  {lines.length > 1 ? (
                    <IconButton aria-label={`Remove line ${i + 1}`} size="sm" className="md:mt-6" onClick={() => setLines((ls) => ls.filter((x) => x.key !== l.key))}>
                      <Trash2 />
                    </IconButton>
                  ) : (
                    <span />
                  )}
                </li>
              )
            })}
          </ol>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => setLines((ls) => [...ls, { key: seq++, product_id: null, qty: '', cost: '' }])}>
              Add a line
            </Button>
            <span className="text-sm text-fg-muted">
              Total <Money minor={total} currency={currency} fraction="auto" className="ml-1 text-md font-semibold text-fg" />
            </span>
          </div>
        </CardBody>
      </Card>
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onCancel} disabled={save.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" icon={<Save />} loading={save.isPending}>
          {po ? 'Save draft' : 'Create draft'}
        </Button>
      </div>
    </form>
  )
}

function ReceiveDialog({ po, onClose }: { po: PurchaseOrder; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const { index } = useCatalogIndex()
  const lines = (po.lines ?? []).filter((l) => qtyNumber(l.qty) > qtyNumber(l.qty_received))
  const [qty, setQty] = useState<Record<string, string>>(() => Object.fromEntries(lines.map((l) => [l.id, String(scaledToNumber(qtyToScaled(l.qty) - qtyToScaled(l.qty_received)))])))
  const [lot, setLot] = useState<Record<string, string>>({})
  const [local, setLocal] = useState<string | null>(null)
  const receive = useOwletlyMutation((c, body: Parameters<typeof stock.receivePurchaseOrder>[2]) => stock.receivePurchaseOrder(c, po.id, body), {
    onSuccess: (r) => {
      toast.toast({ title: r.state === 'received' ? 'Purchase order received' : 'Partial receipt booked', description: `${r.number}: stock is on the shelf.`, tone: 'ok' })
      qc.setQueryData(stockKeys.purchaseOrder(r.id), r)
      void qc.invalidateQueries({ queryKey: stockKeys.all })
      onClose()
    },
  })
  function submit() {
    const out: { line_id: string; qty: string; lot_code?: string }[] = []
    for (const l of lines) {
      const raw = qty[l.id] ?? ''
      if (!raw.trim() || Number(raw) === 0) continue
      const q = parseQtyInput(raw)
      const outstanding = scaledToNumber(qtyToScaled(l.qty) - qtyToScaled(l.qty_received))
      if (q === null || Number(q) > outstanding) {
        setLocal(`${l.sku ?? 'A line'}: receive between 0 and ${formatQty(outstanding)}.`)
        return
      }
      out.push({ line_id: l.id, qty: q, lot_code: lot[l.id]?.trim() || undefined })
    }
    if (out.length === 0) {
      setLocal('Enter at least one quantity to receive.')
      return
    }
    setLocal(null)
    const everything = out.length === lines.length && out.every((o) => Number(o.qty) === scaledToNumber(qtyToScaled(lines.find((l) => l.id === o.line_id)!.qty) - qtyToScaled(lines.find((l) => l.id === o.line_id)!.qty_received)))
    receive.mutate(everything && !out.some((o) => o.lot_code) ? {} : { lines: out })
  }
  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={`Receive ${po.number}`}
      description="Count what arrived. A partial receipt keeps the order open for the rest."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" icon={<PackageCheck />} loading={receive.isPending} onClick={submit}>
            Book receipt
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 pb-2">
        {local ? (
          <p role="alert" className="rounded-md bg-down/10 px-3 py-2 text-sm text-down">
            {local}
          </p>
        ) : null}
        {receive.error ? <ProblemNotice error={receive.error} compact /> : null}
        <table className="w-full text-sm">
          <thead>
            <tr className="border-b border-line text-left text-xs text-fg-subtle">
              <th className="py-2 font-medium">Product</th>
              <th className="py-2 text-right font-medium">Waiting</th>
              <th className="w-28 py-2 pl-3 text-right font-medium">Arrived</th>
            </tr>
          </thead>
          <tbody>
            {lines.map((l) => {
              const p = index.byId.get(l.product_id)
              const outstanding = scaledToNumber(qtyToScaled(l.qty) - qtyToScaled(l.qty_received))
              const tracked = p && p.tracking !== 'none'
              return (
                <tr key={l.id} className="border-b border-line align-top last:border-0">
                  <td className="py-2.5">
                    <span className="block text-fg">{p?.name ?? l.sku}</span>
                    <span className="font-mono text-2xs text-fg-subtle">{l.sku}</span>
                    {tracked ? (
                      <Input size="sm" aria-label={`Lot or serial for ${l.sku}`} placeholder={p.tracking === 'serial' ? 'Serial number' : 'Lot code'} value={lot[l.id] ?? ''} onChange={(e) => setLot((x) => ({ ...x, [l.id]: e.target.value }))} className="mt-1.5 max-w-48" />
                    ) : null}
                  </td>
                  <td className="py-2.5 text-right tabular-nums">{formatQty(outstanding)}</td>
                  <td className="py-2.5 pl-3">
                    <Input size="sm" inputMode="decimal" aria-label={`Arrived quantity for ${l.sku}`} value={qty[l.id] ?? ''} onChange={(e) => setQty((x) => ({ ...x, [l.id]: e.target.value }))} className="text-right tabular-nums" />
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </Dialog>
  )
}

function PODetail({ po }: { po: PurchaseOrder }) {
  const navigate = useNavigate()
  const toast = useToast()
  const qc = useQueryClient()
  const perms = usePermissions()
  const canBuy = perms.can(PERM.purchase)
  const warehouses = useWarehouses()
  const { index } = useCatalogIndex()
  const [editing, setEditing] = useState(false)
  const [receiving, setReceiving] = useState(false)
  const [confirm, setConfirm] = useState<'send' | 'cancel' | null>(null)

  const onSaved = (r: PurchaseOrder, title: string) => {
    toast.toast({ title, description: r.number, tone: 'ok' })
    qc.setQueryData(stockKeys.purchaseOrder(r.id), r)
    void qc.invalidateQueries({ queryKey: ['stock', 'purchase-orders'] })
    void qc.invalidateQueries({ queryKey: ['stock', 'stock-levels'] })
  }
  const send = useOwletlyMutation((c) => stock.sendPurchaseOrder(c, po.id), { onSuccess: (r) => onSaved(r, 'Purchase order sent') })
  const cancel = useOwletlyMutation((c) => stock.cancelPurchaseOrder(c, po.id), { onSuccess: (r) => onSaved(r, 'Purchase order cancelled') })

  const lines = po.lines ?? []
  const ordered = lines.reduce((s, l) => s + qtyToScaled(l.qty), 0)
  const received = lines.reduce((s, l) => s + qtyToScaled(l.qty_received), 0)
  const pct = ordered ? Math.round((received / ordered) * 100) : 0
  const wh = warehouses.byId.get(po.warehouse_id)
  const actionError = send.error ?? cancel.error

  if (editing && po.state === 'draft')
    return (
      <StockPage title={`Edit ${po.number}`} crumbs={<Crumbs po={po} />}>
        <POEditor po={po} onDone={() => setEditing(false)} onCancel={() => setEditing(false)} />
      </StockPage>
    )

  return (
    <StockPage
      title={
        <span className="flex flex-wrap items-center gap-3">
          <span className="font-mono">{po.number}</span>
          <StateBadge meta={PO_STATE[po.state]} className="h-6 text-xs" />
        </span>
      }
      description={po.vendor_name ? `${po.vendor_name}, delivering to ${wh?.name ?? 'the warehouse'}` : `No supplier yet, delivering to ${wh?.name ?? 'the warehouse'}`}
      crumbs={<Crumbs po={po} />}
      actions={
        po.state === 'draft' ? (
          <>
            <Gate allowed={canBuy} loading={perms.loading}>
              <Button variant="ghost" icon={<Ban />} onClick={() => setConfirm('cancel')}>
                Cancel order
              </Button>
            </Gate>
            <Gate allowed={canBuy} loading={perms.loading}>
              <Button icon={<Pencil />} onClick={() => setEditing(true)}>
                Edit
              </Button>
            </Gate>
            <Gate allowed={canBuy && Boolean(po.vendor_contact_id)} loading={perms.loading} reason={canBuy && !po.vendor_contact_id ? 'Link the supplier to a contact first (Edit, then pick the supplier).' : undefined}>
              <Button variant="primary" icon={<Send />} onClick={() => setConfirm('send')} disabled={lines.length === 0}>
                Send to supplier
              </Button>
            </Gate>
          </>
        ) : po.state === 'sent' ? (
          <>
            <Gate allowed={canBuy} loading={perms.loading}>
              <Button variant="ghost" icon={<Ban />} onClick={() => setConfirm('cancel')}>
                Cancel order
              </Button>
            </Gate>
            <Gate allowed={canBuy} loading={perms.loading}>
              <Button variant="primary" icon={<PackageCheck />} onClick={() => setReceiving(true)}>
                Receive
              </Button>
            </Gate>
          </>
        ) : null
      }
    >
      {actionError ? <ProblemNotice error={actionError} /> : null}
      <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_340px] xl:items-start">
        {/* min-w-0: a grid item otherwise grows to the table's min-content and the page scrolls sideways on phones */}
        <Card className="min-w-0">
          <CardHeader
            title="Lines"
            description={po.state === 'sent' || po.state === 'received' ? `${formatQty(scaledToNumber(received))} of ${formatUnits(scaledToNumber(ordered))} received (${pct}%)` : undefined}
            actions={<Money minor={po.total_minor} currency={po.currency} fraction="auto" className="text-md font-semibold" />}
          />
          {po.state === 'sent' || po.state === 'received' ? (
            <div className="px-5 pb-3">
              <div className="h-1.5 overflow-hidden rounded-full bg-surface-2" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="Received">
                <div className="h-full rounded-full bg-[var(--stock-season)]" style={{ width: `${pct}%` }} />
              </div>
            </div>
          ) : null}
          <div className="owletly-scroll relative overflow-x-auto">
            <table className="w-full min-w-[560px] text-sm">
              <thead>
                <tr className="border-y border-line bg-surface-2/60 text-left text-xs text-fg-subtle">
                  <th className="px-5 py-2 font-medium">Product</th>
                  <th className="px-3 py-2 text-right font-medium">Ordered</th>
                  <th className="px-3 py-2 text-right font-medium">Received</th>
                  <th className="px-3 py-2 text-right font-medium">Unit cost</th>
                  <th className="px-5 py-2 text-right font-medium">Line total</th>
                </tr>
              </thead>
              <tbody>
                {lines.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-5 py-6 text-center text-fg-subtle">
                      No lines yet. Edit the draft to add products.
                    </td>
                  </tr>
                ) : (
                  lines.map((l) => {
                    const p = index.byId.get(l.product_id)
                    const done = qtyNumber(l.qty_received) >= qtyNumber(l.qty)
                    return (
                      <tr key={l.id} className="border-b border-line last:border-0">
                        <td className="px-5 py-2.5">
                          <div className="flex items-center gap-2.5">
                            {p ? <ProductThumb product={p} size={32} /> : null}
                            <div className="min-w-0">
                              <Link to={`/stock/products/${p?.parent_id ?? l.product_id}`} className="block truncate text-fg hover:underline">
                                {p?.name ?? l.sku}
                              </Link>
                              <span className="font-mono text-2xs text-fg-subtle">{l.sku ?? p?.sku}</span>
                            </div>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 text-right tabular-nums">{formatQty(l.qty)}</td>
                        <td className={cn('px-3 py-2.5 text-right tabular-nums', done ? 'text-ok' : qtyNumber(l.qty_received) > 0 ? 'text-fg' : 'text-fg-subtle')}>{formatQty(l.qty_received)}</td>
                        <td className="px-3 py-2.5 text-right">
                          <Money minor={l.unit_cost_minor} currency={po.currency} fraction="auto" />
                        </td>
                        <td className="px-5 py-2.5 text-right">
                          <Money minor={Math.round(qtyNumber(l.qty) * l.unit_cost_minor)} currency={po.currency} fraction="auto" className="font-medium" />
                        </td>
                      </tr>
                    )
                  })
                )}
              </tbody>
            </table>
          </div>
        </Card>
        <aside className="flex flex-col gap-5">
          <Card>
            <CardHeader title="Details" />
            <CardBody>
              <KeyValue
                items={[
                  { label: 'Supplier', value: po.vendor_contact_id ? <Link to={`/crm/contacts/${po.vendor_contact_id}`} className="underline decoration-line-strong underline-offset-4 hover:decoration-fg">{po.vendor_name}</Link> : po.vendor_name || 'Not set' },
                  { label: 'Deliver to', value: wh ? `${wh.code}, ${wh.name}` : '—' },
                  { label: 'Expected', value: po.expected_on ? formatDateTime(dhakaDayStart(po.expected_on), 'date') : '—' },
                  { label: 'From', value: PO_ORIGIN[po.origin] ?? po.origin },
                  { label: 'Created', value: <DateTime value={po.created_at} /> },
                  ...(po.sent_at ? [{ label: 'Sent', value: <DateTime value={po.sent_at} /> }] : []),
                  ...(po.received_at ? [{ label: 'Received', value: <DateTime value={po.received_at} /> }] : []),
                  ...(po.cancelled_at ? [{ label: 'Cancelled', value: <DateTime value={po.cancelled_at} /> }] : []),
                ]}
              />
              {po.note ? <p className="mt-4 whitespace-pre-line rounded-md bg-surface-2/70 px-3 py-2 text-sm text-fg-muted">{po.note}</p> : null}
            </CardBody>
          </Card>
          {po.state === 'draft' && !po.vendor_contact_id ? (
            <p className="rounded-lg border border-line bg-surface-2/60 px-4 py-3 text-sm text-fg-muted">Sending needs a supplier linked to a contact in owlKEEPER. Edit the draft and pick the supplier from the list.</p>
          ) : null}
        </aside>
      </div>

      {receiving ? <ReceiveDialog po={po} onClose={() => setReceiving(false)} /> : null}
      <ConfirmDialog
        open={confirm === 'send'}
        onClose={() => setConfirm(null)}
        title={`Send ${po.number} to ${po.vendor_name}?`}
        description={`The order is locked for editing and its ${formatUnits(scaledToNumber(ordered))} ${scaledToNumber(ordered) === 1 ? 'counts' : 'count'} as incoming stock. Total ${formatMoney(po.total_minor, { currency: po.currency, fraction: 'auto' })}.`}
        confirmLabel="Send to supplier"
        onConfirm={async () => {
          await send.mutateAsync()
        }}
      />
      <ConfirmDialog
        open={confirm === 'cancel'}
        onClose={() => setConfirm(null)}
        title={`Cancel ${po.number}?`}
        description={received > 0 ? 'Units already received stay in stock; nothing more is expected.' : 'Nothing more is expected from this order. This cannot be undone.'}
        confirmLabel="Cancel order"
        cancelLabel="Keep order"
        tone="danger"
        onConfirm={async () => {
          await cancel.mutateAsync()
          if (po.state === 'draft') navigate('/stock/purchase-orders')
        }}
      />
    </StockPage>
  )
}

function Crumbs({ po }: { po?: PurchaseOrder }) {
  return (
    <>
      <Link to="/stock/purchase-orders" className="hover:text-fg">
        Purchase orders
      </Link>
      <ChevronRight className="size-3.5" aria-hidden="true" />
      <span className="font-mono text-fg-muted">{po?.number ?? 'New'}</span>
    </>
  )
}

export function Component() {
  const { poId } = useParams()
  const navigate = useNavigate()
  const perms = usePermissions()
  const po = useOwletlyQuery(stockKeys.purchaseOrder(poId ?? ''), (c, { signal }) => stock.getPurchaseOrder(c, poId!, { signal }), { enabled: Boolean(poId) })
  const crumbs = useMemo(() => <Crumbs po={po.data} />, [po.data])

  if (!poId)
    return (
      <StockPage title="New purchase order" description="Starts as a draft. Send it when the supplier and quantities are right." crumbs={<Crumbs />}>
        {!perms.can(PERM.purchase) && !perms.loading ? (
          <ProblemNotice error={new Error('Your role cannot create purchase orders. Ask the workspace owner for access.')} />
        ) : (
          <POEditor onDone={(r) => navigate(`/stock/purchase-orders/${r.id}`, { replace: true })} onCancel={() => navigate('/stock/purchase-orders')} />
        )}
      </StockPage>
    )
  if (po.error)
    return (
      <StockPage title="Purchase order" crumbs={crumbs}>
        <ProblemNotice error={po.error} onRetry={isNotFound(po.error) ? undefined : () => void po.refetch()} />
        <Link to="/stock/purchase-orders" className="self-start text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
          Back to purchase orders
        </Link>
      </StockPage>
    )
  if (po.isPending)
    return (
      <StockPage title={<Skeleton className="h-8 w-48" />} crumbs={crumbs}>
        <Card className="p-5">
          <SkeletonText lines={6} />
        </Card>
      </StockPage>
    )
  return <PODetail key={`${po.data.id}:${po.data.version}:${po.data.state}`} po={po.data} />
}

