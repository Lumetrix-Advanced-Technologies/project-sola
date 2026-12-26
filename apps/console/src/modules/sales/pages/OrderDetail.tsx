import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { ArrowLeft, Calculator, ChevronDown, CircleX, MoreHorizontal, PackageSearch, Pencil, Truck, Undo2 } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import { sales, salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  DateTime,
  EmptyState,
  Menu,
  Money,
  OrderStatusPill,
  SuccessBurst,
  PageContainer,
  PageHeader,
  Skeleton,
  buttonClass,
  useToast,
  type MenuEntry,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { NO_PERMISSION, PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice, problemMessage } from '../../crm/shared/problem'
import { Bn, HeaderActions, RiskBadge } from '../../crm/shared/ui'
import { OrderTrack } from '../components/Lifecycle'
import { ChannelCollectsBadge, MarketplaceCard, OrderChannel, SourcingCard } from '../components/Marketplace'
import { courierHandOff, marketplaceOf } from '../lib/marketplace'
import { infoOf } from '../../connect/lib/platforms'
import { EditDeliveryDialog, TrackingDialog } from '../components/OrderDialogs'
import { CreateReturnDialog, ReturnDrawer, ReturnStatePill } from '../components/ReturnParts'
import { TransitionDialog } from '../components/TransitionDialog'
import { FINAL_STATUSES, TRANSITION_VERB, statusLabel } from '../lib/labels'
import { useOrder, useOrderWritten, useSalesMeta } from '../lib/queries'
import {
  CustomerCard,
  DeliveryCard,
  HistoryCard,
  LinesCard,
  PaymentCard,
  RiskCard,
} from './../components/OrderCards'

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
