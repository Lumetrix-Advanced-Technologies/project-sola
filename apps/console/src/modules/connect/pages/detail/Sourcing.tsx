import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Ban, PackagePlus, Search, Send, Truck } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type SourcingOffer, type SourcingOrder } from '@owletly/sdk/modules/connect'
import { sales } from '@owletly/sdk/modules/sales'
import { Badge, Button, ConfirmDialog, DataTable, Dialog, Field, Input, Money, SkeletonText, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION, useConnectAccess } from '../../lib/access'
import { fieldError, problemMessage, ProblemNotice } from '../../lib/problem'
import { Notice } from '../../components/bits'
import { parseMajor } from './Money'
import type { DetailProps } from './types'

const STATUS: Record<SourcingOrder['status'], { label: string; tone: 'neutral' | 'info' | 'ok' | 'down' | 'degraded' }> = {
  draft: { label: 'Draft: needs your OK', tone: 'degraded' },
  confirmed: { label: 'Placing…', tone: 'info' },
  placed: { label: 'Placed: pay in AliExpress', tone: 'info' },
  paid: { label: 'Paid', tone: 'info' },
  shipped: { label: 'Shipped', tone: 'ok' },
  delivered: { label: 'Delivered', tone: 'ok' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
  failed: { label: 'Failed', tone: 'down' },
}

/**
 * Who places supplier orders (NEW-32, P2m): the owner one by one, or by itself for the suppliers the owner trusts. Either
 * way the order is on the owner's own AliExpress account and the owner pays it there (D-587). Exported for tests.
 */
export function sourcingNote(trusted: readonly string[]): string {
  const base = 'Owletly drafts a supplier order for each AliExpress product in an Owletly order.'
  const pay = 'You pay the supplier in your own AliExpress account: Owletly never pays or holds money. Tracking comes back onto the Owletly order by itself.'
  if (!trusted.length) return `${base} Nothing is ordered until you place it. ${pay}`
  const names = trusted.length <= 3 ? trusted.join(', ') : `${trusted.slice(0, 3).join(', ')} and ${trusted.length - 3} more`
  return `${base} Orders for your trusted suppliers (${names}) are placed without asking you; the rest wait for you. ${pay}`
}

/** Cancel is allowed only before the supplier order is placed (409 sourcing_order_placed). */
export const canCancelSourcing = (s: SourcingOrder['status']) => s === 'draft' || s === 'confirmed'

/** AliExpress dropshipping: supplier orders the owner approves one by one, tracking back on the owletly order, and offers to import. */
export default function SourcingTab({ connection: c, canManage }: DetailProps) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const filter = { connection_id: c.id }
  const orders = useOwletlyQuery(connectKeys.sourcingOrders(filter), (cl, { signal }) => connect.listSourcingOrders(cl, filter, { signal }), { staleTime: 10_000 })
  const [confirming, setConfirming] = useState<SourcingOrder | null>(null)
  const [orderNo, setOrderNo] = useState('')
  const refresh = () => void qc.invalidateQueries({ queryKey: connectKeys.sourcingOrders() })

  const draft = useOwletlyMutation(
    async (cl, number: string) => {
      const o = await sales.getOrderByNumber(cl, number.trim().toUpperCase())
      return connect.draftSourcingOrders(cl, { connection_id: c.id, order_id: o.id })
    },
    {
      onSuccess: (r) => {
        toast({ tone: 'ok', title: `${r.data.length} supplier ${r.data.length === 1 ? 'order' : 'orders'} drafted`, description: 'Check each one, then place it.' })
        setOrderNo('')
        refresh()
      },
    },
  )
  const cancel = useOwletlyMutation((cl, o: SourcingOrder) => connect.cancelSourcingOrder(cl, o.id), {
    onSuccess: () => {
      toast({ tone: 'neutral', title: 'Supplier order cancelled' })
      refresh()
    },
    onError: (e) => toast({ tone: 'down', title: 'Not cancelled', description: problemMessage(e) }),
  })

  const columns: Column<SourcingOrder>[] = [
    {
      id: 'order',
      header: 'For order',
      cell: (o) => (
        <div className="min-w-0">
          <Link to={`/sales/orders/${o.order_id}`} className="font-medium text-accent-strong underline-offset-2 hover:underline">
            {o.order_number || 'Order'}
          </Link>
          <p className="truncate font-mono text-xs text-fg-subtle">
            Offer {o.offer_id} × {o.quantity}
          </p>
          {o.supplier ? <p className="truncate text-xs text-fg-muted">{o.supplier}</p> : null}
        </div>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      cell: (o) => (
        <div className="flex flex-col items-start gap-1">
          <Badge tone={STATUS[o.status]?.tone ?? 'neutral'}>{STATUS[o.status]?.label ?? o.status}</Badge>
          {o.auto ? <span className="text-2xs text-fg-subtle">Placed automatically (trusted supplier)</span> : null}
        </div>
      ),
    },
    {
      id: 'total',
      header: 'Supplier total',
      align: 'right',
      cell: (o) => (o.supplier_total_minor !== undefined ? <Money minor={o.supplier_total_minor} currency={o.supplier_currency ?? 'USD'} /> : <span className="text-fg-subtle">—</span>),
      hideOnMobile: true,
    },
    {
      id: 'track',
      header: 'Tracking',
      cell: (o) =>
        o.tracking_number ? (
          <div className="text-xs">
            <p className="flex items-center gap-1 text-fg">
              <Truck className="size-3.5" aria-hidden="true" />
              {o.carrier ?? 'Carrier'}
            </p>
            <p className="font-mono text-fg-subtle">{o.tracking_number}</p>
            {o.tracking_attached ? <p className="text-ok">On the Owletly order</p> : null}
          </div>
        ) : o.error ? (
          <span className="text-xs text-down">{o.error}</span>
        ) : (
          <span className="text-xs text-fg-subtle">{o.status === 'placed' ? 'Checked every 2 hours' : '—'}</span>
        ),
      hideOnMobile: true,
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (o) => (
        <div className="flex justify-end gap-1">
          {o.status === 'draft' ? (
            <Button size="sm" variant="primary" icon={<Send />} disabled={!canManage} title={!canManage ? NO_PERMISSION : undefined} onClick={() => setConfirming(o)}>
              Place
            </Button>
          ) : null}
          {canCancelSourcing(o.status) ? (
            <Button size="sm" variant="ghost" icon={<Ban />} disabled={!canManage || cancel.isPending} title={!canManage ? NO_PERMISSION : undefined} onClick={() => cancel.mutate(o)} aria-label={`Cancel the supplier order for ${o.order_number}`}>
              Cancel
            </Button>
          ) : null}
        </div>
      ),
    },
  ]

  function submitDraft(e: FormEvent) {
    e.preventDefault()
    if (orderNo.trim()) draft.mutate(orderNo)
  }

  return (
    <div className="flex flex-col gap-6">
      <Notice title="You stay in charge of supplier spending">
        {sourcingNote(c.settings?.auto_order_suppliers ?? [])}{' '}
        {canManage ? (
          <Link to="?tab=settings" className="font-medium underline underline-offset-4">
            {(c.settings?.auto_order_suppliers ?? []).length ? 'Change trusted suppliers' : 'Trust a supplier'}
          </Link>
        ) : null}
      </Notice>

      {canManage ? (
        <form onSubmit={submitDraft} noValidate className="flex flex-wrap items-start gap-2">
          <Field label="Draft supplier orders for Owletly order" help="The order number, for example SO-2026-000061." error={fieldError(draft.error, 'order_id')} className="min-w-60 flex-1 sm:max-w-sm">
            <Input value={orderNo} onChange={(e) => setOrderNo(e.target.value)} placeholder="SO-2026-…" spellCheck={false} />
          </Field>
          <Button type="submit" icon={<PackagePlus />} loading={draft.isPending} disabled={!orderNo.trim()} className="sm:mt-[26px]">
            Draft
          </Button>
          {draft.isError ? <ProblemNotice error={draft.error} compact className="w-full" /> : null}
        </form>
      ) : null}

      {orders.isError ? (
        <ProblemNotice error={orders.error} title="Supplier orders could not be loaded" onRetry={() => void orders.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={orders.data?.data}
          getRowId={(o) => o.id}
          loading={orders.isPending}
          caption="Supplier orders"
          empty={<p className="py-8 text-center text-sm text-fg-muted">No supplier orders yet. Draft them from an Owletly order that sells an imported AliExpress product.</p>}
        />
      )}

      {canManage ? <OfferSearch connectionId={c.id} /> : null}

      <ConfirmDialog
        open={Boolean(confirming)}
        onClose={() => setConfirming(null)}
        title={`Place the supplier order for ${confirming?.order_number ?? 'this order'}?`}
        description="Owletly asks AliExpress to place it for your buyer’s address. Then you pay it in your own AliExpress account; Owletly never pays or holds money."
        confirmLabel="Place with the supplier"
        onConfirm={async () => {
          if (!confirming) return
          try {
            await connect.confirmSourcingOrder(client, confirming.id)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          toast({ tone: 'ok', title: 'Sent to the supplier', description: 'It shows as placed within a minute. Pay it in AliExpress.' })
          refresh()
        }}
      >
        {confirming ? (
          <p className="text-sm text-fg-muted">
            Offer {confirming.offer_id}, quantity {confirming.quantity}
            {confirming.supplier_total_minor !== undefined ? (
              <>
                , about <Money minor={confirming.supplier_total_minor} currency={confirming.supplier_currency ?? 'USD'} />
              </>
            ) : null}
            .
          </p>
        ) : null}
      </ConfirmDialog>
    </div>
  )
}

/** Find supplier offers and add one to your products at your own selling price. */
function OfferSearch({ connectionId }: { connectionId: string }) {
  const [q, setQ] = useState('')
  const [term, setTerm] = useState('')
  const [importing, setImporting] = useState<SourcingOffer | null>(null)
  const offers = useOwletlyQuery(['connect', 'offers', connectionId, term], (cl, { signal }) => connect.searchOffers(cl, connectionId, term, { signal }), { enabled: Boolean(term), staleTime: 60_000 })
  return (
    <section aria-labelledby="offers-h" className="flex flex-col gap-3">
      <div>
        <h2 id="offers-h" className="text-md font-semibold text-fg">
          Find supplier products
        </h2>
        <p className="text-sm text-fg-muted">Add an AliExpress offer to your products at your own price; sell it anywhere, and draft the supplier order when it sells.</p>
      </div>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          setTerm(q.trim())
        }}
        className="flex gap-2"
      >
        <Input value={q} onChange={(e) => setQ(e.target.value)} leading={<Search />} placeholder="Search offers, for example “tote bag”" aria-label="Search supplier offers" className="max-w-md" />
        <Button type="submit" disabled={!q.trim()}>
          Search
        </Button>
      </form>
      {!term ? null : offers.isPending ? (
        <SkeletonText lines={3} label="Searching offers" />
      ) : offers.isError ? (
        <ProblemNotice error={offers.error} compact onRetry={() => void offers.refetch()} />
      ) : offers.data.data.length === 0 ? (
        <p className="text-sm text-fg-muted">No offers for “{term}”.</p>
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {offers.data.data.map((o) => (
            <li key={o.external_id} className="flex flex-col gap-2 rounded-xl border border-line bg-surface p-3">
              <p className="font-medium text-fg">{o.title}</p>
              <p className="text-xs text-fg-subtle">
                {o.supplier ?? 'Supplier'}
                {o.ships_from ? ` · ships from ${o.ships_from}` : ''}
                {o.delivery_days ? ` · about ${o.delivery_days} days` : ''}
              </p>
              <p className="text-sm text-fg">
                <Money minor={o.price.minor} currency={o.price.currency} /> <span className="text-fg-subtle">+ shipping</span> <Money minor={o.shipping_cost.minor} currency={o.shipping_cost.currency} />
              </p>
              <div className="mt-auto">
                <Button size="sm" icon={<PackagePlus />} onClick={() => setImporting(o)}>
                  Add to my products
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {importing ? <ImportOfferDialog connectionId={connectionId} offer={importing} onClose={() => setImporting(null)} /> : null}
    </section>
  )
}

/**
 * The import request (BUG-0490). It names no currency: the selling price is what the owner's buyers pay, so the server
 * prices it in the workspace's currency. The connection's currency is the one the supplier quotes offers in (USD on
 * AliExpress), and 'BDT' was assumed when it had none.
 */
function offerImport(offerId: string, sku: string, priceMinor: number): { offer_id: string; sku: string; price_minor: number } {
  return { offer_id: offerId, sku: sku.trim(), price_minor: priceMinor }
}

function ImportOfferDialog({ connectionId, offer, onClose }: { connectionId: string; offer: SourcingOffer; onClose: () => void }) {
  const { toast } = useToast()
  const { currency } = useConnectAccess() // the workspace's: the label only
  const [sku, setSku] = useState(`AE-${offer.external_id.slice(-6).toUpperCase()}`)
  const [price, setPrice] = useState('')
  const [touched, setTouched] = useState(false)
  const minor = parseMajor(price)
  const imp = useOwletlyMutation((cl, input: ReturnType<typeof offerImport>) => connect.importOffer(cl, connectionId, input), {
    onSuccess: (r) => {
      toast({ tone: 'ok', title: 'Added to your products', description: `${r.product.name} (${r.product.sku}).` })
      onClose()
    },
  })
  const priceErr = touched && (!minor || minor <= 0) ? 'Enter your selling price, for example 1450.' : null
  return (
    <Dialog
      open
      onClose={() => !imp.isPending && onClose()}
      size="sm"
      title="Add to my products"
      description={offer.title}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={imp.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="import-offer" variant="primary" loading={imp.isPending}>
            Add product
          </Button>
        </>
      }
    >
      <form
        id="import-offer"
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          setTouched(true)
          if (!minor || minor <= 0 || !sku.trim()) return
          imp.mutate(offerImport(offer.external_id, sku, minor))
        }}
        className="flex flex-col gap-3 pb-2"
      >
        <Field label="SKU" required error={touched && !sku.trim() ? 'Give it a SKU.' : fieldError(imp.error, 'sku')}>
          <Input value={sku} onChange={(e) => setSku(e.target.value)} spellCheck={false} />
        </Field>
        <Field label={`Your selling price (${currency})`} required help="What your buyers pay. The supplier’s price stays the supplier’s." error={priceErr ?? fieldError(imp.error, 'price_minor')}>
          <Input value={price} onChange={(e) => setPrice(e.target.value)} inputMode="decimal" />
        </Field>
        {imp.isError && !fieldError(imp.error, 'sku', 'price_minor') ? <ProblemNotice error={imp.error} compact /> : null}
      </form>
    </Dialog>
  )
}
