import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { Ban, ExternalLink, HandCoins, PackageCheck, RefreshCw, Send, ShoppingBasket, Truck } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, isReadyToShipQueued, readyToShipLink, type Connection, type OrderLink, type OrderLinkPage, type SourcingOrder } from '@owletly/sdk/modules/connect'
import { salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { Badge, Button, Card, CardBody, ConfirmDialog, CopyButton, DateTime, Money, OwlSpinner, Skeleton, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION, useConnectAccess } from '../../connect/lib/access'
import { connectionName, infoOf } from '../../connect/lib/platforms'
import { problemMessage } from '../../connect/lib/problem'
import { QUEUE_POLL_MS, clearRtsQueued, markRtsQueued, rtsState, useRtsQueue } from '../../connect/lib/rtsQueue'
import { ModeBadge, PlatformTile } from '../../connect/components/bits'
import { ChannelName, SectionTitle } from '../../crm/shared/ui'
import { SOURCING_STATUS, canCancelSourcing, canMarkReady, channelCollection, isChannelCod, marketplaceOf, moneyLine, readyToShipProblem, remittedTax, shippingLine, type MarketplaceRef } from '../lib/marketplace'

/** The platform's tile and name ("Daraz"); the name is always written, the tile is decoration. */
export function PlatformBadge({ platform, className }: { platform: string; className?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-1.5 whitespace-nowrap text-fg-muted', className)}>
      <PlatformTile platform={platform} size={18} className="rounded-sm" />
      <span>{infoOf(platform).short}</span>
    </span>
  )
}

/** The order's channel: the marketplace it came from, or the sales channel (chat, checkout link, counter…). */
export function OrderChannel({ order, compact, className }: { order: Pick<Order, 'channel' | 'source'>; compact?: boolean; className?: string }) {
  const mp = marketplaceOf(order)
  if (mp) return <PlatformBadge platform={mp.platform} className={cn(compact && 'text-xs', className)} />
  return <ChannelName channel={order.channel} compact={compact} className={className} />
}

/** Query key of one sales order's channel record (under connect's keys, so connect's refreshes reach it). */
export const orderLinkKey = (orderId: string) => [...connectKeys.all, 'order-link', orderId] as const

/**
 * The order's channel record (connect order link: the channel's own status, fees, payment, shipment, payout), found
 * by the sales order id (`GET /v1/connect/orders?order_id=`). Shared by the header, the totals and the marketplace
 * card (one request); off for other orders. It is re-read while a ready-to-ship request waits for the channel: when
 * the link says so (the server's own state) or `poll` (this tab queued it, for servers that keep no such state).
 */
export function useOrderLink(order: Pick<Order, 'id'>, mp: MarketplaceRef | null, poll = false) {
  const q = useOwletlyQuery(orderLinkKey(order.id), (c, { signal }) => connect.listOrders(c, { order_id: order.id, limit: 1 }, { signal }), {
    staleTime: 15_000,
    retry: false,
    enabled: Boolean(mp),
    refetchInterval: (query) => (poll || rtsState(query.state.data?.data[0], null).kind === 'waiting' ? QUEUE_POLL_MS : false),
  })
  return { ...q, link: mp ? q.data?.data[0] : undefined }
}

/** Header badge for an order whose money the channel collects: "Daraz collects cash on delivery" (never the shop's courier). */
export function ChannelCollectsBadge({ order }: { order: Order }) {
  const mp = marketplaceOf(order)
  const { link } = useOrderLink(order, mp)
  const coll = channelCollection(order, mp ? infoOf(mp.platform).short : '', link)
  if (!coll || (coll.owedMinor === 0 && coll.collectedMinor === 0)) return null
  return (
    <Badge
      tone={coll.paidOutAt ? 'ok' : coll.collecting ? 'info' : 'neutral'}
      icon={<HandCoins />}
      title={`Nothing is due from the buyer to you: ${coll.channel} ${coll.collecting ? 'collects it' : 'has it'} and pays you out. Owletly records it and never holds the money.`}
    >
      {coll.headline}
    </Badge>
  )
}

/**
 * Order detail: where a marketplace order came from (platform order id, the channel's status, who ships it, who holds
 * the money) and what the channel lets the owner do (ready to ship for channel-fulfilled orders).
 */
export function MarketplaceCard({ order }: { order: Order }) {
  const mp = marketplaceOf(order)
  if (!mp) return null
  return <MarketplaceBody order={order} mp={mp} />
}

function MarketplaceBody({ order, mp }: { order: Order; mp: MarketplaceRef }) {
  const access = useConnectAccess()
  const qc = useQueryClient()
  const { toast } = useToast()
  const name = infoOf(mp.platform).short
  const conn = useOwletlyQuery(connectKeys.connection(mp.connection_id), (c, { signal }) => connect.getConnection(c, mp.connection_id, { signal }), { staleTime: 60_000, retry: false })
  const queue = useRtsQueue()
  const queuedAt = queue[order.id]
  const { link, isPending, isError, refetch, isFetching } = useOrderLink(order, mp, Boolean(queuedAt))
  const rtsNow = rtsState(link, queuedAt)
  const done = rtsNow.kind === 'done'
  const waiting = rtsNow.kind === 'waiting'
  useEffect(() => {
    if (queuedAt && (done || rtsNow.kind === 'failed')) {
      clearRtsQueued(order.id)
      if (done) void qc.invalidateQueries({ queryKey: salesKeys.order(order.id) })
    }
  }, [queuedAt, done, rtsNow.kind, order.id, qc])
  const [result, setResult] = useState<string | null>(null)
  const rts = useOwletlyMutation((c) => connect.readyToShip(c, order.id), {
    onSuccess: (r) => {
      const queued = isReadyToShipQueued(r)
      const l = readyToShipLink(r)
      if (queued) markRtsQueued(order.id)
      const msg = queued
        ? `${name} did not answer just now. Owletly asks again in about a minute and shows the tracking here once ${name} confirms; nothing else to do.`
        : l.channel_tracking
          ? `${name} will collect it. Tracking ${l.channel_tracking}${l.channel_carrier ? ` with ${l.channel_carrier}` : ''}.`
          : `${name} will collect it from you.`
      setResult(msg)
      toast({ tone: queued ? 'neutral' : 'ok', title: queued ? `Queued for ${name}` : 'Ready to ship', description: msg })
      // the answer carries the channel record as it is now (a queued request included): show it at once, then re-read
      if (l.id) qc.setQueryData<OrderLinkPage>(orderLinkKey(order.id), { data: [l], next_cursor: null })
      void qc.invalidateQueries({ queryKey: orderLinkKey(order.id) })
      void qc.invalidateQueries({ queryKey: salesKeys.order(order.id) })
    },
  })
  const c: Connection | undefined = conn.data
  const showReady = canMarkReady(mp, link, order.status) && !waiting
  const tracking = link?.channel_tracking

  return (
    <Card id="marketplace-card" className="scroll-mt-20">
      <CardBody className="flex flex-col gap-3">
        <SectionTitle aside={c?.mode === 'simulator' ? <ModeBadge mode="simulator" /> : undefined}>
          <span className="flex items-center gap-2">
            <PlatformTile platform={mp.platform} size={22} />
            From {name}
          </span>
        </SectionTitle>
        <dl className="flex flex-col gap-1.5 text-sm">
          <div className="flex items-baseline justify-between gap-3">
            <dt className="text-fg-subtle">{name} order</dt>
            <dd className="flex min-w-0 items-center gap-1">
              <span className="truncate font-mono text-fg" title={mp.external_order_id}>
                {mp.external_number || mp.external_order_id}
              </span>
              <CopyButton size="xs" text={mp.external_number || mp.external_order_id} label={`Copy the ${name} order number`} />
            </dd>
          </div>
          <div className="flex items-baseline justify-between gap-3">
            <dt className="text-fg-subtle">Shop</dt>
            <dd className="min-w-0 truncate text-right">
              {c ? (
                <Link to={`/apps/connections/${encodeURIComponent(c.id)}?tab=orders`} className="inline-flex items-center gap-1 text-fg underline-offset-4 hover:underline">
                  {connectionName(c)}
                  <ExternalLink className="size-3 text-fg-subtle" aria-hidden="true" />
                </Link>
              ) : conn.isPending ? (
                <Skeleton className="h-4 w-28" />
              ) : (
                <span className="text-fg-muted">{name}</span>
              )}
            </dd>
          </div>
          <div className="flex items-baseline justify-between gap-3">
            <dt className="text-fg-subtle">Status on {name}</dt>
            <dd className="capitalize text-fg">
              {isPending ? (
                <Skeleton className="h-4 w-20" />
              ) : link ? (
                link.external_status.replace(/_/g, ' ')
              ) : (
                <span className="normal-case text-fg-subtle">{isError ? 'Could not be read' : 'Unknown'}</span>
              )}
            </dd>
          </div>
          <div className="flex items-baseline justify-between gap-3">
            <dt className="text-fg-subtle">{mp.platform_collected ? `Buyer pays ${name}` : 'Buyer pays you'}</dt>
            <dd className="text-right text-fg">{payWords(mp, link)}</dd>
          </div>
          {link?.fee_minor ? (
            <div className="flex items-baseline justify-between gap-3">
              <dt className="text-fg-subtle">{name} kept as fee</dt>
              <dd className="tabular-nums text-fg">
                <Money fraction="auto" minor={link.fee_minor} currency={link.currency ?? order.currency} />
              </dd>
            </div>
          ) : null}
          {link?.reduced_minor ? (
            // items the channel cancelled or refunded after import: the order (or its invoice) and the channel's payment went down with it
            <div className="grid grid-cols-[1fr_auto] items-baseline gap-x-3 gap-y-0.5">
              <dt className="text-fg-subtle">Taken off by {name}</dt>
              <dd className="tabular-nums text-fg">
                −<Money fraction="auto" minor={link.reduced_minor} currency={link.currency ?? order.currency} />
              </dd>
              <dd className="col-span-2 text-xs text-fg-subtle">
                Items {name} cancelled or refunded after the order came in. Owletly {orderLowered(order, link) ? 'lowered this order' : 'credited its invoice'}
                {link.payment_recorded ? ` and refunded ${name}’s payment by it` : ''}.
              </dd>
            </div>
          ) : null}
          {remittedTax(mp) > 0 ? (
            // marketplace-facilitator tax (Amazon): charged to the buyer and paid to the tax office by the channel itself
            <div className="grid grid-cols-[1fr_auto] items-baseline gap-x-3 gap-y-0.5">
              <dt className="text-fg-subtle">Tax {name} remits itself</dt>
              <dd className="tabular-nums text-fg">
                <Money fraction="auto" minor={remittedTax(mp)} currency={order.currency} />
              </dd>
              <dd className="col-span-2 text-xs text-fg-subtle">Charged to the buyer and paid to the tax office by {name}: not in this order’s total or your tax.</dd>
            </div>
          ) : null}
          {link?.settled_at ? (
            <div className="flex items-baseline justify-between gap-3">
              <dt className="text-fg-subtle">Paid out to you</dt>
              <dd className="text-fg">
                <DateTime value={link.settled_at} format="date" />
              </dd>
            </div>
          ) : null}
        </dl>

        <div className="flex flex-col gap-2 border-t border-line pt-3 text-sm">
          <p className="flex gap-2 text-fg-muted">
            <Truck className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>
              <span className="font-medium text-fg">{shippingLine(mp, name).head}</span> {shippingLine(mp, name).rest}
            </span>
          </p>
          <p className="flex gap-2 text-fg-muted">
            <ShoppingBasket className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>{moneyLine(mp, name, link)}</span>
          </p>
        </div>

        {mp.fulfilled_by_channel && (tracking || link?.rts_at) ? (
          <div className="rounded-md bg-surface-2 px-3 py-2 text-sm">
            <p className="font-medium text-fg">
              Ready to ship{link?.rts_at ? (
                <>
                  {' '}
                  <span className="font-normal text-fg-subtle">
                    since <DateTime value={link.rts_at} format="relative" />
                  </span>
                </>
              ) : null}
            </p>
            {tracking ? (
              <p className="mt-0.5 flex flex-wrap items-center gap-1 text-fg-muted">
                {link?.channel_carrier ?? name} tracking <span className="font-mono text-fg">{tracking}</span>
                <CopyButton size="xs" text={tracking} label="Copy the tracking number" />
              </p>
            ) : null}
            {link?.channel_label_ref ? (
              <p className="mt-0.5 text-xs text-fg-subtle">
                Package <span className="font-mono">{link.channel_label_ref}</span>: print its label in {name} Seller Center.
              </p>
            ) : null}
          </div>
        ) : null}

        {waiting ? (
          <div role="status" className="flex flex-col gap-2 rounded-md border border-line bg-surface-2 px-3 py-2 text-sm">
            <p className="flex items-center gap-2 font-medium text-fg">
              <OwlSpinner size={16} label="" />
              Waiting for {name} to confirm
            </p>
            <p className="text-fg-muted">
              You marked it packed <DateTime value={new Date(rtsNow.since).toISOString()} format="relative" />. {name} did not answer then, so Owletly asks again by
              itself; the carrier and tracking show here once {name} confirms.
            </p>
            {rtsNow.reason ? <p className="break-words text-xs text-fg-subtle">Last answer from {name}: {rtsNow.reason}</p> : null}
            <Button size="sm" variant="ghost" icon={<RefreshCw />} loading={isFetching} className="self-start" onClick={() => void refetch()}>
              Check now
            </Button>
          </div>
        ) : null}

        {rtsNow.kind === 'failed' && !rts.isPending && !rts.error ? (
          <div role="alert" className="flex flex-col gap-1 rounded-md bg-down/6 px-3 py-2 text-sm">
            <p className="font-medium text-down">{rtsNow.gaveUp ? `${name} did not answer, so Owletly stopped asking` : `${name} did not take “Packed, ready to ship”`}</p>
            <p className="break-words text-fg-muted">
              {rtsNow.gaveUp ? 'Last answer' : 'Reason'}: <span className="text-fg">{rtsNow.error}</span>. Check the order on {name}, then ask again.
            </p>
          </div>
        ) : null}

        {showReady ? (
          <div className="flex flex-col gap-1.5">
            <Button
              variant="primary"
              icon={<PackageCheck />}
              loading={rts.isPending}
              disabled={!access.canManage}
              title={access.canManage ? `Tells ${name} the parcel is packed; ${name} allocates the carrier and tracking.` : NO_PERMISSION}
              onClick={() => rts.mutate()}
            >
              Packed, ready to ship
            </Button>
            <p className="text-xs text-fg-subtle">Tells {name} the parcel is packed. {name} allocates the carrier and the tracking number, which show here.</p>
          </div>
        ) : null}
        <p className="sr-only" aria-live="polite">
          {result ?? ''}
        </p>
        {rts.error ? (
          <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-sm text-down">
            {readyToShipProblem(rts.error, name, c?.mode === 'simulator', problemMessage)}
          </p>
        ) : null}
      </CardBody>
    </Card>
  )
}

/**
 * Supplier (dropship) orders for this order through an AliExpress sourcing connection: drafted per offer, placed only
 * after the owner's OK, paid by the owner in their own AliExpress account (owletly never pays or holds money).
 */
export function SourcingCard({ order }: { order: Order }) {
  const access = useConnectAccess()
  const conns = useOwletlyQuery(connectKeys.connections(false), (c, { signal }) => connect.listConnections(c, undefined, { signal }), { staleTime: 30_000, retry: false })
  const ae = conns.data?.data.find((c) => c.capabilities.includes('sourcing') && c.status === 'active')
  const filter = { order_id: order.id }
  const list = useOwletlyQuery(connectKeys.sourcingOrders(filter), (c, { signal }) => connect.listSourcingOrders(c, filter, { signal }), {
    staleTime: 15_000,
    enabled: Boolean(ae) || access.canRead,
    retry: false,
  })
  const rows = list.data?.data ?? []
  const qc = useQueryClient()
  const { toast } = useToast()
  const [confirming, setConfirming] = useState<SourcingOrder | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: connectKeys.sourcingOrders() })
  const place = useOwletlyMutation((c, s: SourcingOrder) => connect.confirmSourcingOrder(c, s.id))
  const draft = useOwletlyMutation((c) => connect.draftSourcingOrders(c, { connection_id: ae!.id, order_id: order.id }), {
    onSuccess: (r) => {
      toast({ tone: 'ok', title: `${r.data.length} supplier ${r.data.length === 1 ? 'order' : 'orders'} drafted`, description: 'Check each one, then place it.' })
      refresh()
    },
  })
  const cancel = useOwletlyMutation((c, s: SourcingOrder) => connect.cancelSourcingOrder(c, s.id), {
    onSuccess: () => {
      toast({ tone: 'neutral', title: 'Supplier order cancelled' })
      refresh()
    },
    onError: (e) => toast({ tone: 'down', title: 'Not cancelled', description: problemMessage(e) }),
  })
  const final = ['cancelled', 'refused', 'returned', 'delivered'].includes(order.status)
  if (!ae && rows.length === 0) return null
  if (final && rows.length === 0) return null
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle
          aside={
            ae && !final ? (
              <Button
                size="sm"
                variant="secondary"
                icon={<ShoppingBasket />}
                loading={draft.isPending}
                disabled={!access.canManage}
                title={access.canManage ? undefined : NO_PERMISSION}
                onClick={() => draft.mutate()}
              >
                {rows.some((r) => r.status !== 'cancelled') ? 'Draft again' : 'Order from supplier'}
              </Button>
            ) : undefined
          }
        >
          Supplier orders
        </SectionTitle>
        <p className="text-xs text-fg-subtle">
          For items you import from AliExpress. Nothing is ordered until you place it, and you pay the supplier in your own AliExpress account: Owletly never pays or holds money.
        </p>
        {draft.error ? (
          <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-sm text-down">
            {problemMessage(draft.error)}
          </p>
        ) : null}
        {list.isPending && access.canRead ? (
          <Skeleton className="h-10" />
        ) : rows.length ? (
          <ul className="flex flex-col divide-y divide-line text-sm">
            {rows.map((s) => {
              const st = SOURCING_STATUS[s.status] ?? { label: s.status, tone: 'neutral' as const }
              return (
                <li key={s.id} className="flex flex-col gap-1.5 py-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="min-w-0 truncate font-mono text-xs text-fg-muted">
                      Offer {s.offer_id} × {s.quantity}
                    </span>
                    <Badge tone={st.tone}>{st.label}</Badge>
                  </div>
                  {s.supplier_total_minor !== undefined ? (
                    <p className="text-xs text-fg-subtle">
                      Supplier total <Money minor={s.supplier_total_minor} currency={s.supplier_currency ?? 'USD'} />
                    </p>
                  ) : null}
                  {s.tracking_number ? (
                    <p className="text-xs text-fg-muted">
                      {s.carrier ?? 'Carrier'} <span className="font-mono">{s.tracking_number}</span>
                      {s.tracking_attached ? ' · on this order' : ''}
                    </p>
                  ) : null}
                  {s.error ? <p className="text-xs text-down">{s.error}</p> : null}
                  {s.status === 'draft' || canCancelSourcing(s.status) ? (
                    <div className="flex flex-wrap gap-1.5">
                      {s.status === 'draft' ? (
                        <Button size="sm" variant="primary" icon={<Send />} disabled={!access.canManage} title={access.canManage ? undefined : NO_PERMISSION} onClick={() => setConfirming(s)}>
                          Place
                        </Button>
                      ) : null}
                      {canCancelSourcing(s.status) ? (
                        <Button size="sm" variant="ghost" icon={<Ban />} disabled={!access.canManage || cancel.isPending} onClick={() => cancel.mutate(s)}>
                          Cancel
                        </Button>
                      ) : null}
                    </div>
                  ) : null}
                </li>
              )
            })}
          </ul>
        ) : (
          <p className="text-sm text-fg-subtle">No supplier orders for this order.</p>
        )}
      </CardBody>
      <ConfirmDialog
        open={Boolean(confirming)}
        onClose={() => setConfirming(null)}
        title="Place this supplier order?"
        description={`Owletly places offer ${confirming?.offer_id ?? ''} × ${confirming?.quantity ?? ''} with the supplier, shipped to this order’s customer. You then pay for it in your own AliExpress account; Owletly never pays the supplier.`}
        confirmLabel="Place supplier order"
        onConfirm={async () => {
          if (!confirming) return
          try {
            await place.mutateAsync(confirming)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          toast({ tone: 'ok', title: 'Supplier order placing', description: 'It shows as placed within a minute; then pay for it in AliExpress.' })
          refresh()
        }}
      />
    </Card>
  )
}

/**
 * The channel's reduction already shows in the order itself (lowered before dispatch: its total is below what was
 * imported), rather than as a credit note on its invoice (after dispatch).
 */
export function orderLowered(order: Pick<Order, 'total_minor'>, link: Pick<OrderLink, 'total_minor' | 'reduced_minor'>): boolean {
  return (link.reduced_minor ?? 0) > 0 && order.total_minor < link.total_minor
}

/** How the buyer pays the channel, for the marketplace card ("Cash on delivery", "Online (bkash)"). */
export function payWords(mp: MarketplaceRef, link?: { payment_method?: string; payment_status: string }): string {
  if (isChannelCod(mp, link)) return link?.payment_status === 'paid' ? 'Cash on delivery (paid)' : 'Cash on delivery'
  const method = (link?.payment_method ?? mp.payment_method ?? '').replace(/_/g, ' ').trim()
  if (link?.payment_status === 'paid') return method ? `Paid online (${method})` : 'Paid online'
  if (!mp.platform_collected) return method ? `To you (${method})` : 'To you'
  return method ? `Online (${method})` : 'Online'
}
