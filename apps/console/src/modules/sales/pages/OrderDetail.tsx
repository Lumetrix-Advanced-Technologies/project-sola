import { useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { ArrowLeft, Calculator, ChevronDown, CircleX, ExternalLink, MapPin, MoreHorizontal, PackageSearch, Pencil, Phone, Truck, Undo2, User } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { sales, salesKeys, type Order, type StatusChange } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys } from '@owletly/sdk/modules/shield'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Avatar,
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  CopyButton,
  DateTime,
  EmptyState,
  MODULE_PRODUCT,
  Menu,
  Money,
  OrderStatusPill,
  SuccessBurst,
  PRODUCTS,
  PageContainer,
  PageHeader,
  Skeleton,
  buttonClass,
  cn,
  productOf,
  useToast,
  type MenuEntry,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { addressLine } from '../../crm/shared/AddressFields'
import { bpPercent, formatPhone, formatQty, shortStamp } from '../../crm/shared/format'
import { NO_PERMISSION, PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice, problemMessage } from '../../crm/shared/problem'
import { Bn, HeaderActions, RiskBadge, SectionTitle } from '../../crm/shared/ui'
import { riskDecisionLabel } from '../../crm/shared/labels'
import { OrderTrack } from '../components/Lifecycle'
import { ChannelCollectsBadge, MarketplaceCard, OrderChannel, SourcingCard, useOrderLink } from '../components/Marketplace'
import { channelCollection, courierHandOff, marketplaceOf, remittedTax, type ChannelCollection } from '../lib/marketplace'
import { infoOf } from '../../connect/lib/platforms'
import { EditDeliveryDialog, TrackingDialog } from '../components/OrderDialogs'
import { CreateReturnDialog, ReturnDrawer, ReturnStatePill } from '../components/ReturnParts'
import { TransitionDialog } from '../components/TransitionDialog'
import { FINAL_STATUSES, TRANSITION_VERB, courierLabel, paymentLabel, priceRuleLabel, statusLabel } from '../lib/labels'
import { useOrder, useOrderWritten, useSalesMeta } from '../lib/queries'

/** Forward moves get the primary button, in this order of preference. */
const FORWARD: OrderStatus[] = ['pending_verification', 'ready_for_dispatch', 'dispatched', 'delivered']

export function Component() {
  const { orderId } = useParams()
  const q = useOrder(orderId)
  const style = productStyle('keeper')

  if (q.isError) {
    return (
      <div style={style}>
        <PageContainer>
          <BackLink />
          {/* A mistyped link (400 invalid id) is the same dead end as a missing order: no point retrying. */}
          {q.error.status === 404 || (q.error.status === 400 && q.error.code === 'validation_failed') ? (
            <EmptyState title="Order not found" description="It may belong to another workspace, or the link is mistyped." action={<Link to="/sales/orders" className={buttonClass({ variant: 'secondary' })}>All orders</Link>} />
          ) : (
            <ProblemNotice error={q.error} title="This order could not be loaded" onRetry={() => void q.refetch()} className="mt-6" />
          )}
        </PageContainer>
      </div>
    )
  }
  if (!q.data) {
    return (
      <div style={style}>
        <PageContainer width="wide">
          <BackLink />
          <Skeleton className="mt-4 h-8 w-64" />
          <Skeleton className="mt-3 h-5 w-96 max-w-full" />
          <Skeleton className="mt-8 h-24" />
          <div className="mt-6 grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
            <Skeleton className="h-80" />
            <Skeleton className="h-80" />
          </div>
        </PageContainer>
      </div>
    )
  }
  return (
    <div style={style}>
      <OrderView order={q.data} onReload={() => void q.refetch()} reloading={q.isFetching} />
    </div>
  )
}

function BackLink() {
  return (
    <Link to="/sales/orders" className="inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Orders
    </Link>
  )
}

function OrderView({ order: o, onReload, reloading }: { order: Order; onReload: () => void; reloading: boolean }) {
  const perms = usePermissions()
  const { toast } = useToast()
  const written = useOrderWritten()
  const meta = useSalesMeta()
  const [to, setTo] = useState<OrderStatus | null>(null)
  // a key win in this visit (the order confirmed, or delivered): feathers puff around the status, once
  const [win, setWin] = useState<{ label: string; key: number } | null>(null)
  const [dialog, setDialog] = useState<'tracking' | 'edit' | 'return' | null>(null)
  const [openReturn, setOpenReturn] = useState<string | null>(null)
  const canManage = perms.can(PERM.orderManage)
  const canMove = perms.can(PERM.orderTransition)
  const canReturn = perms.can(PERM.returnManage)
  const preDispatch = o.status !== 'dispatched' && !FINAL_STATUSES.includes(o.status)
  const returnsEnabled = meta.data?.features.returns !== false

  const returnParams = { order_id: o.id, limit: 20 }
  const returns = useOwletlyQuery(salesKeys.returns(returnParams), (c, { signal }) => sales.listReturns(c, returnParams, { signal }), { enabled: o.status === 'delivered' || o.status === 'returned' })

  const recalc = useOwletlyMutation((c) => sales.recalculate(c, o.id), {
    onSuccess: (n) => {
      written(n)
      const same = o.status === 'draft' ? 'Prices, delivery and VAT already match the catalog and settings.' : 'Delivery and VAT match the current settings.'
      toast({ title: n.version === o.version ? 'Nothing changed' : `${n.number} recalculated`, description: n.total_minor !== o.total_minor ? 'The total changed.' : same, tone: 'ok' })
    },
    onError: (e) => toast({ title: 'Recalculation failed', description: problemMessage(e), tone: 'down' }),
  })

  // Who may run each allowed move: confirm and cancel are order management, the rest is transition.
  const allowed = (s: OrderStatus) => {
    if (s === 'pending_verification' && o.status === 'draft') return canManage
    if (s === 'cancelled') return canManage || canMove
    return canMove
  }
  // a channel-fulfilled marketplace order (Daraz, Amazon FBA) is shipped by the channel: no courier hand-off here
  const channelShips = !courierHandOff(o)
  const shipper = channelShips ? infoOf(marketplaceOf(o)!.platform).short : ''
  // the channel also reports the delivery and the tracking: sales refuses → dispatched, → delivered and tracking with
  // 409 channel_fulfilled (2026-12-05), so neither is offered here
  const moves: OrderStatus[] = o.allowed_transitions.filter((s) => s !== 'cancelled' && !(channelShips && (s === 'dispatched' || s === 'delivered')))
  const primary = FORWARD.find((s) => moves.includes(s))
  const secondary = moves.filter((s) => s !== primary)
  const canCancel = o.allowed_transitions.includes('cancelled')

  const more: MenuEntry[] = [
    ...(!channelShips && (o.status === 'ready_for_dispatch' || o.status === 'dispatched')
      ? [{ id: 'tracking', label: o.tracking_id ? 'Change tracking' : 'Add tracking', icon: <PackageSearch />, disabled: !canMove, onSelect: () => setDialog('tracking') }]
      : []),
    ...(preDispatch && o.status !== 'cancelled'
      ? [{ id: 'edit', label: 'Edit customer and delivery', icon: <Pencil />, disabled: !canManage, onSelect: () => setDialog('edit') }]
      : []),
    ...(preDispatch && o.status !== 'cancelled'
      ? [{ id: 'recalc', label: 'Recalculate totals', description: o.status === 'draft' ? 'Re-quote prices from the catalog' : 'Re-apply delivery and VAT settings', icon: <Calculator />, disabled: !canManage || recalc.isPending, onSelect: () => recalc.mutate() }]
      : []),
    ...(o.status === 'delivered' && returnsEnabled ? [{ id: 'return', label: 'Start a return', icon: <Undo2 />, disabled: !canReturn, onSelect: () => setDialog('return') }] : []),
    ...(canCancel ? [{ type: 'separator' as const, id: 'sep' }, { id: 'cancel', label: 'Cancel order', icon: <CircleX />, danger: true, disabled: !allowed('cancelled'), onSelect: () => setTo('cancelled') }] : []),
  ]

  const reason = o.status === 'cancelled' ? o.cancel_reason || o.status_reason : o.status_reason
  return (
    <PageContainer width="wide">
      <PageHeader
        crumbs={<BackLink />}
        title={<span className="tabular-nums">{o.number || 'Draft order'}</span>}
        description={
          <>
            Created <DateTime value={o.created_at} />
            {o.confirmed_at ? (
              <>
                , confirmed <DateTime value={o.confirmed_at} format="relative" />
              </>
            ) : null}
            .
          </>
        }
        meta={
          <>
            {win ? (
              <SuccessBurst particlesOnly size={28} product="keeper" playKey={win.key} label={win.label}>
                <OrderStatusPill status={o.status} />
              </SuccessBurst>
            ) : (
              <OrderStatusPill status={o.status} />
            )}
            <OrderChannel order={o} className="text-sm" />
            <ChannelCollectsBadge order={o} />
            {o.risk_score !== null ? <RiskBadge score={o.risk_score} decision={o.risk_decision} /> : null}
            {o.has_pre_order ? <Badge tone="info">Has pre-order items</Badge> : null}
            {o.seeded ? <Badge title="Created by the demo seed">Demo data</Badge> : null}
            {reloading ? <span className="text-xs text-fg-subtle">Refreshing…</span> : null}
          </>
        }
        actions={
          <HeaderActions>
            {secondary.map((s) => (
              <Button key={s} variant="secondary" onClick={() => setTo(s)} disabled={!allowed(s)} title={allowed(s) ? undefined : NO_PERMISSION}>
                {TRANSITION_VERB[s]}
              </Button>
            ))}
            {primary ? (
              <Button variant="primary" onClick={() => setTo(primary)} disabled={!allowed(primary)} title={allowed(primary) ? undefined : NO_PERMISSION}>
                {TRANSITION_VERB[primary]}
              </Button>
            ) : null}
            {more.length ? (
              <Menu
                align="end"
                width={260}
                items={more}
                trigger={(p) => (
                  <Button {...p} variant="secondary" icon={<MoreHorizontal />} iconEnd={<ChevronDown />} aria-label="More actions">
                    <span className="sr-only sm:not-sr-only">More</span>
                  </Button>
                )}
              />
            ) : null}
          </HeaderActions>
        }
      />

      <Card>
        <CardBody className="flex flex-col gap-3">
          <OrderTrack status={o.status} history={o.history} createdAt={o.created_at} />
          {reason && reason !== 'created' ? (
            <p className="text-sm text-fg-muted">
              <span className="text-fg-subtle">{statusLabel(o.status)}: </span>
              <Bn>{reason}</Bn>
            </p>
          ) : null}
          {o.pii_erased_at ? <p className="text-sm text-fg-muted">The customer's personal data was erased on request. District, amounts and items remain.</p> : null}
          {channelShips && o.allowed_transitions.includes('dispatched') ? (
            <p className="flex gap-2 text-sm text-fg-muted">
              <Truck className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
              <span>
                <span className="font-medium text-fg">{shipper} ships this order, so there is no hand-off to your courier.</span> Mark it packed in the{' '}
                <a href="#marketplace-card" className="underline decoration-line-strong underline-offset-4 hover:text-fg">
                  From {shipper}
                </a>{' '}
                card; it moves to dispatched when {shipper} reports that it picked the parcel up.
              </span>
            </p>
          ) : null}
        </CardBody>
      </Card>

      <div className="mt-6 grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
        <div className="flex min-w-0 flex-col gap-6">
          <LinesCard order={o} />
          <HistoryCard history={o.history} />
        </div>
        <aside className="grid min-w-0 grid-cols-1 content-start gap-4 md:grid-cols-2 xl:grid-cols-1" aria-label="Order facts">
          <MarketplaceCard order={o} />
          <CustomerCard order={o} />
          <DeliveryCard order={o} canEditTracking={canMove} trackedBy={shipper} onTracking={() => setDialog('tracking')} />
          <PaymentCard order={o} />
          <SourcingCard order={o} />
          <RiskCard order={o} />
          {o.status === 'delivered' || o.status === 'returned' || (returns.data?.data.length ?? 0) > 0 ? (
            <Card>
              <CardHeader
                title="Returns"
                actions={
                  o.status === 'delivered' && returnsEnabled ? (
                    <Button size="sm" variant="secondary" icon={<Undo2 />} onClick={() => setDialog('return')} disabled={!canReturn} title={canReturn ? undefined : NO_PERMISSION}>
                      Start a return
                    </Button>
                  ) : undefined
                }
              />
              <CardBody className="pt-0">
                {returns.isPending ? (
                  <Skeleton className="h-10" />
                ) : returns.isError ? (
                  <ProblemNotice error={returns.error} compact />
                ) : returns.data.data.length === 0 ? (
                  <p className="text-sm text-fg-subtle">{returnsEnabled ? 'No returns for this order.' : 'Returns are turned off for this workspace.'}</p>
                ) : (
                  <ul className="flex flex-col divide-y divide-line">
                    {returns.data.data.map((r) => (
                      <li key={r.id}>
                        <button
                          type="button"
                          onClick={() => setOpenReturn(r.id)}
                          className="flex w-full items-center justify-between gap-2 rounded-sm py-2 text-left outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
                        >
                          <span className="flex flex-col">
                            <span className="text-sm font-medium text-fg">{r.number}</span>
                            <span className="text-xs text-fg-subtle">{r.reason || 'No reason given'}</span>
                          </span>
                          <span className="flex flex-col items-end gap-1">
                            <ReturnStatePill state={r.state} />
                            <Money fraction="auto" minor={r.refund_minor} currency={r.currency} className="text-xs text-fg-muted" />
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </CardBody>
            </Card>
          ) : null}
          {o.notes ? (
            <Card>
              <CardHeader title="Order note" />
              <CardBody className="pt-0">
                <Bn as="p" className="whitespace-pre-line text-sm text-fg-muted">
                  {o.notes}
                </Bn>
              </CardBody>
            </Card>
          ) : null}
        </aside>
      </div>

      <TransitionDialog
        order={o}
        to={to}
        onClose={() => setTo(null)}
        cancelViaManage={canManage}
        onConflict={() => { setTo(null); onReload() }}
        onDone={(n, from) => {
          if (from === 'draft' && n.status !== 'cancelled') setWin({ label: `Order ${n.number} confirmed`, key: Date.now() })
          else if (n.status === 'delivered') setWin({ label: `Order ${n.number} delivered`, key: Date.now() })
        }}
      />
      <TrackingDialog order={o} open={dialog === 'tracking'} onClose={() => setDialog(null)} />
      <EditDeliveryDialog order={o} open={dialog === 'edit'} onClose={() => setDialog(null)} onConflict={() => { setDialog(null); onReload() }} />
      <CreateReturnDialog order={o} returns={returns.data?.data} open={dialog === 'return'} onClose={() => setDialog(null)} onCreated={(r) => setOpenReturn(r.id)} />
      <ReturnDrawer returnId={openReturn} onClose={() => setOpenReturn(null)} />
    </PageContainer>
  )
}

// ───────────────────────── cards ─────────────────────────

function Row({ label, children, strong, note }: { label: ReactNode; children: ReactNode; strong?: boolean; note?: ReactNode }) {
  return (
    <div className={cn('flex items-baseline justify-between gap-4 py-1 text-sm', strong ? 'font-medium text-fg' : 'text-fg-muted')}>
      <span className="min-w-0">
        {label}
        {note ? <span className="ml-1.5 text-xs font-normal text-fg-subtle">{note}</span> : null}
      </span>
      <span className="shrink-0 tabular-nums">{children}</span>
    </div>
  )
}

function LinesCard({ order: o }: { order: Order }) {
  const cur = o.currency
  const mp = marketplaceOf(o)
  const { link } = useOrderLink(o, mp)
  const channelName = mp ? infoOf(mp.platform).short : ''
  // a marketplace that collects the buyer's money (Daraz COD): the channel collects, never the owner's courier
  const coll = channelCollection(o, channelName, link)
  return (
    <Card>
      <CardHeader title="Items" description={`${o.lines.length} ${o.lines.length === 1 ? 'line' : 'lines'}, prices from the catalog${o.vat_inclusive ? ', VAT included' : ''}.`} />
      <div className="owletly-scroll relative overflow-x-auto border-t border-line">
        <table className="w-full text-sm">
          <caption className="sr-only">Order lines</caption>
          <thead>
            <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
              <th scope="col" className="h-9 px-4 text-left font-medium">Product</th>
              <th scope="col" className="h-9 px-3 text-right font-medium">Qty</th>
              <th scope="col" className="hidden h-9 px-3 text-right font-medium sm:table-cell">Unit price</th>
              <th scope="col" className="h-9 px-4 text-right font-medium">Amount</th>
            </tr>
          </thead>
          <tbody>
            {o.lines.map((l) => {
              const rule = priceRuleLabel(l.price_rule)
              const attrs = Object.entries(l.attributes ?? {}).map(([k, v]) => `${k}: ${v}`).join(', ')
              return (
                <tr key={l.id} className="border-b border-line last:border-0">
                  <td className="px-4 py-2.5 align-top">
                    <Bn className="block text-fg">{l.name}</Bn>
                    <span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-subtle">
                      <span className="font-mono">{l.sku}</span>
                      {attrs ? <span>{attrs}</span> : null}
                      {rule ? <Badge tone={l.price_rule.startsWith('event:') || l.price_rule === 'voucher_gift' ? 'accent' : 'neutral'}>{rule}</Badge> : null}
                      {l.pre_order && l.price_rule !== 'pre_order' ? <Badge tone="info">Pre-order</Badge> : null}
                    </span>
                    {l.note ? <Bn as="p" className="mt-1 text-xs text-fg-muted">{l.note}</Bn> : null}
                  </td>
                  <td className="px-3 py-2.5 text-right align-top tabular-nums text-fg">{formatQty(l.qty)}</td>
                  <td className="hidden px-3 py-2.5 text-right align-top sm:table-cell">
                    <Money fraction="auto" minor={l.unit_price_minor} currency={cur} className="text-fg-muted" />
                  </td>
                  <td className="px-4 py-2.5 text-right align-top">
                    <Money fraction="auto" minor={l.amount_minor} currency={cur} className="text-fg" />
                    {l.discount_minor > 0 ? (
                      <span className="block text-xs text-fg-subtle">
                        −<Money fraction="auto" minor={l.discount_minor} currency={cur} /> off
                      </span>
                    ) : null}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <CardBody className="border-t border-line">
        <div className="ml-auto max-w-sm">
          <Row label="Items">
            <Money fraction="auto" minor={o.items_total_minor} currency={cur} />
          </Row>
          {o.manual_discount_minor > 0 ? (
            <Row label="Discount">
              −<Money fraction="auto" minor={o.manual_discount_minor} currency={cur} />
            </Row>
          ) : null}
          {o.voucher_applied ? (
            <Row label="Voucher" note={o.voucher_code ? <span className="font-mono">{o.voucher_code}</span> : o.voucher_redeemed ? 'redeemed' : undefined}>
              −<Money fraction="auto" minor={o.voucher_discount_minor} currency={cur} />
            </Row>
          ) : null}
          <Row
            label="Delivery"
            note={mp ? `as ${channelName} charged it` : o.delivery_charge_override_minor !== null ? 'set by hand' : o.delivery_zone === 'inside_dhaka' ? 'inside Dhaka' : 'outside Dhaka'}
          >
            {o.delivery_charge_minor === 0 ? 'Free' : <Money fraction="auto" minor={o.delivery_charge_minor} currency={cur} />}
          </Row>
          {o.tax_minor > 0 || o.taxes.some((t) => t.rate_bp > 0) ? (
            <Row
              label={mp ? 'Tax' : o.vat_inclusive ? 'VAT (included)' : 'VAT'}
              note={
                mp ? (
                  <>
                    as {channelName} charged it
                    {mp.shipping_tax_minor ? (
                      <>
                        , <Money fraction="auto" minor={mp.shipping_tax_minor} currency={cur} /> of it on delivery
                      </>
                    ) : null}
                  </>
                ) : (
                  o.taxes.filter((t) => t.rate_bp > 0).map((t) => bpPercent(t.rate_bp, 1)).join(', ')
                )
              }
            >
              <Money fraction="auto" minor={o.tax_minor} currency={cur} />
            </Row>
          ) : null}
          <div className="my-1.5 border-t border-line" />
          <Row label="Total" strong>
            <Money fraction="auto" minor={o.total_minor} currency={cur} className="text-md" />
          </Row>
          {mp && remittedTax(mp) > 0 ? (
            // marketplace-facilitator tax (Amazon): charged to the buyer and paid to the tax office by the channel itself
            <Row label={`Tax ${channelName} remits itself`} note="charged to the buyer, not in this total">
              <Money fraction="auto" minor={remittedTax(mp)} currency={cur} />
            </Row>
          ) : null}
          {coll ? (
            <ChannelCollectsRows coll={coll} dueMinor={o.due_minor} closed={['cancelled', 'refused', 'returned'].includes(o.status)} currency={cur} />
          ) : (
            <>
              {o.paid_minor > 0 ? (
                <Row label="Paid in advance">
                  −<Money fraction="auto" minor={o.paid_minor} currency={cur} />
                </Row>
              ) : null}
              {!['cancelled', 'refused', 'returned'].includes(o.status) ? (
                <Row label={o.status === 'delivered' ? 'Collected on delivery' : 'To collect on delivery'} strong>
                  <Money fraction="auto" minor={o.status === 'delivered' ? o.cod_collected_minor : o.due_minor} currency={cur} />
                </Row>
              ) : null}
            </>
          )}
        </div>
      </CardBody>
    </Card>
  )
}

/**
 * Totals for an order whose money the channel collects (Daraz COD, Shopify Payments…): what the channel owes the shop
 * for it (`channel_due_minor`) or that a payout paid it out, and that nothing is due from the buyer to the shop
 * (`due_minor`, 0). Never "to collect on delivery": the shop's courier collects nothing.
 */
function ChannelCollectsRows({ coll, dueMinor, closed, currency }: { coll: ChannelCollection; dueMinor: number; closed: boolean; currency: string }) {
  if (closed) {
    return coll.collectedMinor > 0 ? (
      <Row label={`Collected by ${coll.channel}`}>
        <Money fraction="auto" minor={coll.collectedMinor} currency={currency} />
      </Row>
    ) : null
  }
  return (
    <>
      {coll.takenOffMinor > 0 ? (
        // cancelled or refunded on the channel after dispatch: credited on the invoice, so the total above still shows it
        <Row label={`Taken off by ${coll.channel}`} note="cancelled or refunded there, credited on the invoice">
          −<Money fraction="auto" minor={coll.takenOffMinor} currency={currency} />
        </Row>
      ) : null}
      {coll.paidOutAt ? (
        <Row label={`Paid out by ${coll.channel}`} note={<DateTime value={coll.paidOutAt} format="date" />}>
          <Money fraction="auto" minor={coll.owedMinor} currency={currency} />
        </Row>
      ) : (
        <Row label={`${coll.channel} owes you`} note={coll.collecting ? 'once it collects on delivery' : 'in its next payout'}>
          <Money fraction="auto" minor={coll.owedMinor} currency={currency} />
        </Row>
      )}
      <Row label="Due from the buyer to you" strong>
        <Money fraction="auto" minor={dueMinor} currency={currency} />
      </Row>
      <p className="pt-1 text-xs text-fg-subtle">
        {coll.collecting
          ? `${coll.channel} collects the cash on delivery (not your courier) and pays you out in a settlement.`
          : coll.paidOutAt
            ? `${coll.channel} paid this order out to you.`
            : `${coll.channel} pays it out to you in a settlement.`}{' '}
        Owletly records it and never holds the money.
      </p>
    </>
  )
}

/**
 * Who made a status change. System actors arrive as "consumer:shield__assess_order", "job:sales__…" or
 * "sales.seed"; name the product that acted rather than the internal handler.
 */
function actorLabel(h: StatusChange): string {
  if (h.actor_type === 'system') {
    if (h.actor_id.startsWith('sales.seed')) return 'Demo seed'
    const mod = /^(?:[a-z]+:)?([a-z]+)(?:__|\.)/.exec(h.actor_id)?.[1]
    if (mod && MODULE_PRODUCT[mod] && mod !== 'sales') return productOf(mod).name
    return 'Owletly'
  }
  if (h.actor_type === 'api_key') return h.actor_name || 'API key'
  return h.actor_name || 'A teammate'
}

function HistoryCard({ history }: { history: StatusChange[] | undefined }) {
  const rows = [...(history ?? [])].sort((a, b) => b.at.localeCompare(a.at))
  return (
    <Card>
      <CardHeader title="History" description="Every status change, newest first." />
      <CardBody className="pt-0">
        {rows.length === 0 ? (
          <p className="text-sm text-fg-subtle">No history recorded.</p>
        ) : (
          <ol className="relative flex flex-col">
            {rows.map((h, i) => (
              <li key={h.id} className="relative flex gap-3 pb-4 last:pb-0">
                {i < rows.length - 1 ? <span aria-hidden="true" className="absolute left-[7px] top-5 bottom-0 w-px bg-line" /> : null}
                <span aria-hidden="true" className={cn('mt-1 size-[15px] shrink-0 rounded-full border-2', i === 0 ? 'border-fg bg-fg' : 'border-line-strong bg-surface')} />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <OrderStatusPill status={h.to_status} />
                    {h.forced ? <Badge tone="degraded" title="Moved by an operator, outside the normal steps">Forced</Badge> : null}
                    <span className="text-xs tabular-nums text-fg-subtle">
                      <DateTime value={h.at} format="datetime" />
                    </span>
                  </div>
                  <p className="mt-1 text-sm text-fg-muted">
                    {h.reason && h.reason !== 'created' ? <Bn>{h.reason}</Bn> : h.from_status ? `From ${statusLabel(h.from_status).toLowerCase()}` : 'Order created'}
                    <span className="text-fg-subtle"> by {actorLabel(h)}</span>
                  </p>
                </div>
              </li>
            ))}
          </ol>
        )}
      </CardBody>
    </Card>
  )
}

function CustomerCard({ order: o }: { order: Order }) {
  const contact = useOwletlyQuery(crmKeys.contact(o.contact_id ?? ''), (c, { signal }) => crm.getContact(c, o.contact_id!, { signal }), { enabled: Boolean(o.contact_id), retry: false })
  const st = contact.data?.stats
  const name = o.pii_erased_at ? 'Erased customer' : o.customer.name || 'No name'
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle
          aside={
            o.contact_id ? (
              <Link to={`/crm/contacts/${o.contact_id}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                <User aria-hidden="true" />
                Contact
              </Link>
            ) : null
          }
        >
          Customer
        </SectionTitle>
        <div className="flex items-center gap-3">
          <Avatar name={name} size={36} />
          <div className="min-w-0">
            <Bn className="block truncate font-medium text-fg">{name}</Bn>
            {o.customer.phone ? (
              <span className="flex items-center gap-1 text-sm tabular-nums text-fg-muted">
                <a href={`tel:${o.customer.phone}`} className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
                  <Phone className="size-3.5" aria-hidden="true" />
                  {formatPhone(o.customer.phone)}
                </a>
                <CopyButton size="xs" text={o.customer.phone} label="Copy phone" />
              </span>
            ) : null}
            {o.customer.email ? <span className="block truncate text-xs text-fg-subtle">{o.customer.email}</span> : null}
          </div>
        </div>
        {st ? (
          <dl className="grid grid-cols-3 gap-2 rounded-md bg-surface-2 px-3 py-2 text-center">
            <div>
              <dt className="text-xs text-fg-subtle">Orders</dt>
              <dd className="font-medium tabular-nums text-fg">{st.orders_count}</dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">Delivered</dt>
              <dd className="font-medium tabular-nums text-fg">{bpPercent(st.delivery_rate_bp)}</dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">Refused</dt>
              <dd className={cn('font-medium tabular-nums', st.refused_count > 0 ? 'text-down' : 'text-fg')}>{st.refused_count}</dd>
            </div>
          </dl>
        ) : contact.isPending && o.contact_id ? (
          <Skeleton className="h-12" />
        ) : !o.contact_id ? (
          <p className="text-xs text-fg-subtle">Not linked to a CRM contact.</p>
        ) : null}
      </CardBody>
    </Card>
  )
}

function DeliveryCard({ order: o, canEditTracking, trackedBy, onTracking }: { order: Order; canEditTracking: boolean; trackedBy: string; onTracking: () => void }) {
  const a = o.shipping_address
  const line = addressLine(a)
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle aside={<Badge>{o.delivery_zone === 'inside_dhaka' ? 'Inside Dhaka' : 'Outside Dhaka'}</Badge>}>Delivery</SectionTitle>
        <div className="flex gap-2 text-sm">
          <MapPin className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
          <div className="min-w-0">
            <Bn as="p" className="text-fg">{line || 'No address yet'}</Bn>
            {a.division ? <p className="text-xs text-fg-subtle">{a.division} division</p> : null}
          </div>
        </div>
        <div className="flex flex-col gap-1 border-t border-line pt-3 text-sm">
          <div className="flex items-center justify-between gap-2">
            <span className="text-fg-subtle">Courier</span>
            <span className="text-fg">{o.courier ? courierLabel(o.courier) : '—'}</span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-fg-subtle">Tracking</span>
            {o.tracking_id ? (
              <span className="flex items-center gap-1">
                <span className="font-mono text-fg">{o.tracking_id}</span>
                <CopyButton size="xs" text={o.tracking_id} label="Copy tracking ID" />
              </span>
            ) : trackedBy && (o.status === 'ready_for_dispatch' || o.status === 'dispatched') ? (
              <span className="text-fg-subtle">From {trackedBy}</span>
            ) : o.status === 'ready_for_dispatch' || o.status === 'dispatched' ? (
              <Button size="sm" variant="link" onClick={onTracking} disabled={!canEditTracking}>
                Add tracking
              </Button>
            ) : (
              <span className="text-fg-faint">—</span>
            )}
          </div>
          {o.dispatched_at ? (
            <div className="flex items-center justify-between gap-2">
              <span className="text-fg-subtle">Dispatched</span>
              <span className="text-fg-muted">{shortStamp(o.dispatched_at)}</span>
            </div>
          ) : null}
          {o.delivered_at ? (
            <div className="flex items-center justify-between gap-2">
              <span className="text-fg-subtle">Delivered</span>
              <span className="text-fg-muted">{shortStamp(o.delivered_at)}</span>
            </div>
          ) : null}
          {o.reservation_status !== 'none' ? (
            <div className="flex items-center justify-between gap-2">
              <span className="text-fg-subtle">Stock</span>
              <span className="text-fg-muted">{RESERVATION[o.reservation_status] ?? o.reservation_status}</span>
            </div>
          ) : null}
        </div>
      </CardBody>
    </Card>
  )
}

const RESERVATION: Record<string, string> = {
  active: 'Reserved',
  committed: 'Left the warehouse',
  released: 'Released',
  expired: 'Hold expired',
  adopted: 'Held from a live session',
}

/** The payment line; a marketplace that collects the money is named as the collector (owletly never holds it). */
function paymentText(o: Order, coll: ChannelCollection | null): string {
  if (coll) {
    if (coll.paidOutAt) return `${coll.channel} collected it and paid you out`
    if (coll.collecting) return `${coll.channel} collects cash on delivery from the buyer and pays you out`
    if (coll.collectedMinor > 0 || o.status === 'delivered') return `${coll.channel} collected it from the buyer and pays you out`
    return `${coll.channel} collects it from the buyer and pays you out`
  }
  return paymentLabel(o.payment_method, o.payment_provider)
}

function PaymentCard({ order: o }: { order: Order }) {
  const mp = marketplaceOf(o)
  const { link } = useOrderLink(o, mp)
  const coll = channelCollection(o, mp ? infoOf(mp.platform).short : '', link)
  return (
    <Card>
      <CardBody className="flex flex-col gap-2">
        <SectionTitle>Payment</SectionTitle>
        <p className="text-sm text-fg">{paymentText(o, coll)}</p>
        <div className="flex flex-col gap-1 text-sm">
          {/* a channel payment is stored as prepaid (advance = paid): it is not a delivery-charge advance */}
          {o.advance_paid_minor > 0 && !coll ? (
            <Row label="Advance delivery charge paid">
              <Money fraction="auto" minor={o.advance_paid_minor} currency={o.currency} />
            </Row>
          ) : null}
          {o.paid_minor > 0 ? (
            <Row label={coll ? `Recorded from ${coll.channel}` : 'Paid so far'}>
              <Money fraction="auto" minor={o.paid_minor} currency={o.currency} />
            </Row>
          ) : null}
          {o.cod_collected_minor > 0 ? (
            <Row label="Cash collected">
              <Money fraction="auto" minor={o.cod_collected_minor} currency={o.currency} />
            </Row>
          ) : null}
          {o.invoice_number ? (
            <Row label="Invoice">
              <span className="font-mono text-fg">{o.invoice_number}</span>
            </Row>
          ) : (
            <p className="text-xs text-fg-subtle">{o.status === 'dispatched' || FINAL_STATUSES.includes(o.status) ? 'No invoice from Books yet.' : 'Books issues the invoice when the order ships.'}</p>
          )}
        </div>
      </CardBody>
    </Card>
  )
}

function RiskCard({ order: o }: { order: Order }) {
  const perms = usePermissions()
  const canShield = perms.can('shield.read')
  const a = useOwletlyQuery(shieldKeys.assessment(o.risk_assessment_id ?? ''), (c, { signal }) => shield.getAssessment(c, o.risk_assessment_id!, { signal }), {
    enabled: Boolean(o.risk_assessment_id) && canShield,
    retry: false,
    staleTime: 5 * 60_000,
  })
  const reasons = a.data?.reasons ?? []
  // reasons list only the adjustments; the summary says what drove the score (BUG-0299)
  const summary = a.data?.summary?.trim()
  return (
    <Card>
      <CardBody className="flex flex-col gap-2">
        <SectionTitle
          aside={
            <span className="inline-flex items-center gap-1.5 text-xs text-fg-subtle">
              <span aria-hidden="true" className="size-2 rounded-full" style={{ background: PRODUCTS.shield.color }} />
              Order risk
            </span>
          }
        >
          Risk check
        </SectionTitle>
        {o.risk_score === null ? (
          <p className="text-sm text-fg-subtle">{o.status === 'draft' ? 'Checked when the order is confirmed.' : 'Not assessed yet.'}</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <RiskBadge score={o.risk_score} decision={o.risk_decision} />
              <span className="text-sm text-fg-muted">{riskDecisionLabel(o.risk_decision)}</span>
            </div>
            <RiskMeter score={o.risk_score} />
            {summary ? <p className="text-sm text-fg-muted">{summary}</p> : null}
            {reasons.length ? (
              <ul className="flex flex-col gap-1 text-sm">
                {reasons.map((r) => (
                  <li key={r.code} className="flex justify-between gap-3">
                    <span className="text-fg-muted">{r.detail || r.code.replace(/_/g, ' ')}</span>
                    <span className="shrink-0 tabular-nums text-fg">{r.points > 0 ? `+${r.points}` : r.points}</span>
                  </li>
                ))}
              </ul>
            ) : a.data && !summary ? (
              <p className="text-xs text-fg-subtle">No individual reasons were recorded for this score.</p>
            ) : null}
            {canShield ? (
              <Link to="/shield" className="inline-flex items-center gap-1 self-start text-xs text-fg-muted underline underline-offset-4 hover:text-fg">
                Verification details in Order risk
                <ExternalLink className="size-3" aria-hidden="true" />
              </Link>
            ) : null}
          </>
        )}
      </CardBody>
    </Card>
  )
}

/** 0–100 score on a track with the band thresholds (40, 70) marked; the number is printed beside it. */
function RiskMeter({ score }: { score: number }) {
  const band = score >= 70 ? 'bg-down' : score >= 40 ? 'bg-degraded' : 'bg-ok'
  return (
    <div className="flex items-center gap-2" role="img" aria-label={`Risk score ${score} of 100`}>
      <div className="relative h-1.5 flex-1 rounded-full bg-fg/8">
        <div className={cn('absolute inset-y-0 left-0 rounded-full', band)} style={{ width: `${Math.max(2, Math.min(100, score))}%` }} />
        <span aria-hidden="true" className="absolute inset-y-[-3px] left-[40%] w-px bg-line-strong" />
        <span aria-hidden="true" className="absolute inset-y-[-3px] left-[70%] w-px bg-line-strong" />
      </div>
      <span className="w-12 text-right text-xs tabular-nums text-fg-muted">{score}/100</span>
    </div>
  )
}
