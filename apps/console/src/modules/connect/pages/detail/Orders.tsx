import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { ArrowRight, Ban, PackageCheck, RotateCw, Truck } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { channelRemittedTax, connect, connectKeys, isReadyToShipQueued, readyToShipLink, type OrderLink, type OrderLinkState } from '@owletly/sdk/modules/connect'
import { Badge, Button, DataTable, DateTime, Money, OwlSpinner, buttonClass, cn, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf, remittedTaxNote } from '../../lib/platforms'
import { problemMessage, ProblemNotice } from '../../lib/problem'
import { useCursorList, useRefreshConnect } from '../../lib/queries'
import { QUEUE_POLL_MS, clearRtsQueued, markRtsQueued, rtsDone, rtsState, useRtsQueue } from '../../lib/rtsQueue'
import { DismissImportDialog } from '../../components/DismissImportDialog'
import { actorName } from './Overview'
import type { DetailProps } from './types'

/** Rows per page of the channel's orders (the API takes 1..200). */
const PAGE = 50

/** Who dismissed an import, in words ("Nusrat Jahan", "the owletly team"); undefined when only an id is known. */
export function dismissedBy(raw: string | undefined): string | undefined {
  if (!raw) return undefined
  // an operator's ops action: the workspace sees the team, not the operator
  if (raw.startsWith('platform_admin:')) return 'the Owletly team'
  const named = actorName(raw)
  if (raw.startsWith('api_key:')) return named ? `the API key “${named}”` : 'an API key'
  return named && named !== raw ? named : undefined
}

/** Why an order was not imported, in words (the history policy is by design, not an error; dismissed = given up on). */
export function skipText(o: (Pick<OrderLink, 'skip_reason' | 'dismissed_by' | 'dismissed_reason'> & { external_status?: string }) | string | undefined): string {
  const l = typeof o === 'string' || o === undefined ? { skip_reason: o } : o
  switch (l.skip_reason) {
    case 'history_closed':
      return 'Already finished before you connected: its stock and money moved outside Owletly, so it is not imported.'
    case 'history_too_old':
      return 'Placed more than 30 days before you connected, so it is not imported.'
    case 'test_order':
      return 'A test order (the channel’s test mode or test payment gateway): not imported, so no stock or money moved.'
    case undefined:
    case '':
      // cancelled or refunded on the channel before owletly saw it: nothing to reserve or book
      if (typeof o === 'object' && (o.external_status === 'cancelled' || o.external_status === 'refunded'))
        return 'Cancelled on the channel before Owletly saw it: nothing to reserve or book.'
      return 'Not imported.'
    case 'dismissed': {
      const by = dismissedBy(l.dismissed_by)
      const why = l.dismissed_reason?.trim()
      return `Dismissed${by ? ` by ${by}` : ''}${why ? `: “${why}”` : ', so Owletly does not import it.'}`
    }
    default:
      return `Not imported (${l.skip_reason}).`
  }
}

/** How the buyer pays on this order, in words. */
export function paymentText(o: Pick<OrderLink, 'platform_collected' | 'payment_method' | 'payment_status'>, platform: string): string {
  if (o.platform_collected) {
    const name = infoOf(platform).short
    // Daraz COD: the channel collects the cash itself (never the shop's courier) until it records the payment
    if (o.payment_status === 'cod' || (o.payment_method === 'cod' && o.payment_status !== 'paid')) return `${name} collects cash on delivery`
    return `${name} collected it${o.payment_method ? ` (${o.payment_method.replace(/_/g, ' ')})` : ''}`
  }
  if (o.payment_method === 'cod' || o.payment_status === 'cod') return 'Cash on delivery: your courier collects'
  return o.payment_method ? o.payment_method.replace(/_/g, ' ') : o.payment_status
}

/**
 * What the channel took off an order after it was imported (`reduced_minor`: items it cancelled, partial refunds): the
 * order or its invoice was lowered and the channel's payment refunded by it, so the channel owes that much less.
 */
function ReducedNote({ o, currency, name, className }: { o: Pick<OrderLink, 'reduced_minor'>; currency: string; name: string; className?: string }) {
  return (
    <p
      className={cn('text-xs text-fg-muted', className)}
      title={`Items ${name} cancelled or refunded after the order came in. Owletly lowered the order (or credited its invoice) and refunded ${name}’s payment by it, so ${name} owes that much less.`}
    >
      −<Money minor={o.reduced_minor ?? 0} currency={currency} /> taken off by {name}
    </p>
  )
}

/**
 * Tax the channel charged the buyer and pays to the tax office itself (`channel_remitted_tax_minor`: Amazon marketplace
 * facilitator), in the link's currency: outside the order's total and the shop's tax, so it sits under the total, never
 * added to it. Nothing when there is none.
 */
function RemittedTaxNote({ o, currency, name, className }: { o: Pick<OrderLink, 'channel_remitted_tax_minor'>; currency: string; name: string; className?: string }) {
  const tax = channelRemittedTax(o)
  if (!tax) return null
  return (
    <p
      className={cn('text-xs text-fg-subtle', className)}
      title={`Sales tax ${name} charged the buyer as marketplace facilitator and pays to the tax office itself: not in this total or your tax.`}
    >
      <Money minor={tax} currency={currency} /> tax {name} remits itself
    </p>
  )
}

/** A ready-to-ship the channel refused, or that owletly stopped asking for, in one sentence. */
export function rtsFailedText(s: { error: string; gaveUp: boolean }, name: string): string {
  return s.gaveUp ? `${name} did not answer, so Owletly stopped asking: ${s.error}. Ask again.` : `${name} did not take “ready to ship”: ${s.error}`
}

/**
 * Tracking owletly still owes the channel for a merchant-shipped order: null when sent or not due. `retrying`: the tick
 * sends it again by itself (`fulfillment_retry_at`; a paused connection, a channel outage); otherwise the channel
 * refused it and it waits for the owner (a new tracking number, or "Sync now" for shipments).
 */
export function trackingOwed(
  o: Pick<OrderLink, 'fulfilled_by_channel' | 'fulfillment_pushed_at' | 'fulfillment_due_at' | 'fulfillment_error' | 'fulfillment_retry_at'>,
): { error: string; retrying: boolean } | null {
  if (o.fulfilled_by_channel || o.fulfillment_pushed_at || !o.fulfillment_due_at) return null
  return { error: o.fulfillment_error?.trim() ?? '', retrying: Boolean(o.fulfillment_retry_at) }
}

/** Channel statuses after which there is nothing left to pack: shipped, delivered or closed on the channel. */
const PAST_PACKING = new Set(['shipped', 'delivered', 'cancelled', 'returned', 'refunded'])

/**
 * Ready to ship can be asked for: an imported, channel-fulfilled order that is still open on the channel (not shipped,
 * delivered, cancelled, returned or refunded there) and that the channel has not set ready yet.
 */
export const canAskReady = (o: Pick<OrderLink, 'fulfilled_by_channel' | 'state' | 'order_id' | 'rts_at' | 'channel_tracking' | 'external_status'>) =>
  o.fulfilled_by_channel && o.state === 'imported' && Boolean(o.order_id) && !rtsDone(o) && !PAST_PACKING.has(o.external_status)

/** A merchant-shipped order's tracking on its way back to the channel: sent, still owed (retried), or not shipped yet. */
function MerchantShipping({ o, name }: { o: OrderLink; name: string }) {
  if (o.fulfillment_pushed_at) return <span className="text-xs text-fg">Tracking sent</span>
  const owed = trackingOwed(o)
  if (!owed) return <span className="text-xs text-fg-subtle">Your courier</span>
  if (!owed.retrying)
    return (
      <div className="min-w-0 text-xs">
        <p className="text-down">{name} refused the tracking</p>
        <p className="line-clamp-3 text-fg-subtle" title={owed.error || undefined}>
          {owed.error ? `${owed.error}. ` : ''}Fix the tracking number on the order, or use Sync now to send it again.
        </p>
      </div>
    )
  return (
    <div className="min-w-0 text-xs">
      <p className="text-degraded">Tracking not sent to {name} yet</p>
      <p className="line-clamp-3 text-fg-subtle" title={owed.error || undefined}>
        Owletly retries by itself{owed.error ? `: ${owed.error}` : '.'}
      </p>
    </div>
  )
}

/** Orders the channel sent: imported into Sales, failed (with the fix or a dismissal), or skipped. */
export default function OrdersTab({ connection: c, canManage }: DetailProps) {
  const [state, setState] = useState<OrderLinkState | ''>('')
  const [dismissing, setDismissing] = useState<OrderLink | null>(null)
  const { toast } = useToast()
  const refresh = useRefreshConnect()
  const queue = useRtsQueue()
  const name = infoOf(c.platform).short
  const gone = c.status === 'disconnected'
  const filter = { connection_id: c.id, ...(state ? { state } : {}) }
  const list = useCursorList<OrderLink>([...connectKeys.orders(filter), 'pages'], (cl, cursor, signal) =>
    connect.listOrders(cl, { ...filter, limit: PAGE, ...(cursor ? { cursor } : {}) }, { signal }),
  )
  // the count on the "Not imported yet" filter: one page of up to 200 is plenty to count (more shows "200+")
  const failedFilter = { connection_id: c.id, state: 'failed' as const }
  const failed = useOwletlyQuery([...connectKeys.orders(failedFilter), 'count'], (cl, { signal }) => connect.listOrders(cl, { ...failedFilter, limit: 200 }, { signal }), {
    staleTime: 10_000,
  })

  // where each order's ready-to-ship stands: the server's own state (run 5), else this tab's marker
  const rtsOf = (o: OrderLink) => rtsState(o, o.order_id ? queue[o.order_id] : undefined)
  // orders whose ready-to-ship the channel queued: re-read the list until the channel answers
  const queuedHere = (list.rows ?? []).filter((o) => o.fulfilled_by_channel && rtsOf(o).kind === 'waiting')
  useEffect(() => {
    for (const o of list.rows ?? []) {
      if (!o.order_id || !queue[o.order_id]) continue
      const kind = rtsState(o, queue[o.order_id]).kind
      if (kind === 'done' || kind === 'failed') clearRtsQueued(o.order_id)
    }
  }, [list.rows, queue])
  const polling = queuedHere.length > 0
  const refetchList = list.refetch
  useEffect(() => {
    if (!polling) return
    const t = window.setInterval(() => void refetchList(), QUEUE_POLL_MS)
    return () => window.clearInterval(t)
  }, [polling, refetchList])

  const retry = useOwletlyMutation((cl) => connect.syncNow(cl, c.id, { streams: ['orders'], retry_failed: true }), {
    onSuccess: () => {
      toast({ tone: 'ok', title: 'Retrying failed orders', description: 'They import as soon as their listings are linked.' })
      void refresh()
    },
    onError: (e) => toast({ tone: 'down', title: 'Could not retry', description: problemMessage(e) }),
  })
  const rts = useOwletlyMutation((cl, o: OrderLink) => connect.readyToShip(cl, o.order_id!), {
    onSuccess: (r, o) => {
      if (isReadyToShipQueued(r)) {
        markRtsQueued(o.order_id!)
        toast({ tone: 'neutral', title: `Queued for ${name}`, description: `${name} did not answer just now. Owletly asks again in about a minute and shows the tracking here once ${name} confirms.` })
      } else {
        const l = readyToShipLink(r)
        toast({ tone: 'ok', title: 'Ready to ship', description: l.channel_tracking ? `${l.channel_carrier ?? name} tracking ${l.channel_tracking}.` : `${name} picks it up from here.` })
      }
      void refresh()
    },
    onError: (e) => toast({ tone: 'down', title: `${name} did not accept it`, description: problemMessage(e) }),
  })

  const nFailed = failed.data?.data.length ?? 0
  const failedLabel = nFailed ? ` (${nFailed}${failed.data?.next_cursor ? '+' : ''})` : ''

  const readyButton = (o: OrderLink, className?: string) => (
    <Button
      size="sm"
      variant="secondary"
      icon={<PackageCheck />}
      // phones: the label wraps inside the narrow column instead of running past the table's edge
      className={cn('h-auto min-h-7 max-w-full whitespace-normal py-1 text-left', className)}
      disabled={!canManage || gone || rts.isPending}
      title={!canManage ? NO_PERMISSION : `${name} ships it: tell ${name} it is packed`}
      onClick={(e) => {
        e.stopPropagation()
        rts.mutate(o)
      }}
    >
      Packed, ready to ship
    </Button>
  )
  const queuedNote = (since: number, reason: string | undefined, className?: string) => (
    <span
      className={cn('inline-flex items-center gap-1.5 text-xs text-fg-muted', className)}
      title={`Marked packed ${new Date(since).toLocaleString()}; Owletly asks ${name} again by itself.${reason ? ` ${name}’s last answer: ${reason}` : ''}`}
    >
      <OwlSpinner size={14} label="" />
      Queued: waiting for {name}
    </span>
  )
  /** The ready-to-ship part of a channel-fulfilled order: waiting, refused or given up (ask again), the button, or nothing. */
  const shipAction = (o: OrderLink, className?: string) => {
    if (!o.fulfilled_by_channel) return null
    const s = rtsOf(o)
    if (s.kind === 'waiting') return queuedNote(s.since, s.reason, className)
    if (!canAskReady(o)) return null
    if (s.kind !== 'failed') return readyButton(o, className)
    return (
      <div className={cn('flex min-w-0 flex-col items-start gap-1', className)}>
        <p className="line-clamp-3 text-xs text-down">{rtsFailedText(s, name)}</p>
        {readyButton(o)}
      </div>
    )
  }

  const columns: Column<OrderLink>[] = [
    {
      id: 'order',
      header: 'Order',
      cell: (o) => (
        <div className="min-w-0">
          <p className="font-medium text-fg">
            {o.order_id ? (
              <Link to={`/sales/orders/${o.order_id}`} className="text-accent-strong underline-offset-2 hover:underline" onClick={(e) => e.stopPropagation()}>
                {o.external_number || o.external_order_id}
              </Link>
            ) : (
              o.external_number || o.external_order_id
            )}
          </p>
          <p className="text-xs text-fg-subtle">
            <DateTime value={o.placed_at ?? o.created_at} />
          </p>
          {/* phones: the Total column is hidden */}
          <p className="mt-0.5 text-xs text-fg md:hidden">
            <Money minor={o.total_minor} currency={o.currency ?? c.currency ?? 'BDT'} />
          </p>
          {o.reduced_minor ? <ReducedNote o={o} currency={o.currency ?? c.currency ?? 'BDT'} name={name} className="md:hidden" /> : null}
          <RemittedTaxNote o={o} currency={o.currency ?? c.currency ?? 'BDT'} name={name} className="md:hidden" />
        </div>
      ),
    },
    {
      id: 'state',
      header: 'In Owletly',
      cell: (o) => (
        <div className="flex min-w-0 flex-col items-start gap-1">
          {o.state === 'imported' ? <Badge tone="ok">Imported</Badge> : o.state === 'failed' ? <Badge tone="down">Not imported yet</Badge> : <Badge>{o.skip_reason === 'dismissed' ? 'Dismissed' : 'Skipped'}</Badge>}
          {o.state === 'failed' && o.import_error ? <p className="line-clamp-3 text-xs text-down">{importErrorText(o.import_error)}</p> : null}
          {o.state === 'skipped' ? <p className="line-clamp-3 text-xs text-fg-subtle">{skipText(o)}</p> : null}
          {o.state === 'skipped' && o.dismissed_at ? <DateTime value={o.dismissed_at} className="text-2xs text-fg-faint" /> : null}
          {o.state === 'failed' && o.dismiss_requested_at ? (
            <p className="text-xs text-fg-subtle">
              Dismissal asked{dismissedBy(o.dismiss_requested_by) ? ` by ${dismissedBy(o.dismiss_requested_by)}` : ''}
              {o.dismiss_request_reason?.trim() ? `: “${o.dismiss_request_reason.trim()}”` : ''}. Owletly’s team checks the payout first.
            </p>
          ) : null}
          {o.state === 'failed' && canManage && !gone && !o.dismiss_requested_at ? (
            <Button
              size="sm"
              variant="ghost"
              icon={<Ban />}
              className="-ml-2"
              aria-label={`Dismiss ${o.external_number || o.external_order_id}`}
              onClick={(e) => {
                e.stopPropagation()
                setDismissing(o)
              }}
            >
              Dismiss…
            </Button>
          ) : null}
          {/* phones: the Shipping column is hidden, so the ready-to-ship action and tracking still owed sit here */}
          {shipAction(o, 'md:hidden')}
          {!o.fulfilled_by_channel && trackingOwed(o) ? (
            <div className="md:hidden">
              <MerchantShipping o={o} name={name} />
            </div>
          ) : null}
        </div>
      ),
    },
    {
      id: 'status',
      header: `On ${name}`,
      cell: (o) => {
        const err = o.status_sync_error?.trim()
        return (
          <div className="min-w-0">
            <span className="capitalize text-fg-muted">{o.external_status.replace(/_/g, ' ')}</span>
            {err ? (
              <p className="line-clamp-3 text-xs text-degraded" title={err}>
                Not applied here yet: Owletly retries ({err})
              </p>
            ) : null}
          </div>
        )
      },
      hideOnMobile: true,
    },
    { id: 'pay', header: 'Payment', cell: (o) => <span className="text-sm text-fg-muted">{paymentText(o, c.platform)}</span>, hideOnMobile: true },
    {
      id: 'total',
      header: 'Total',
      align: 'right',
      hideOnMobile: true,
      cell: (o) => (
        <div>
          <Money minor={o.total_minor} currency={o.currency ?? c.currency ?? 'BDT'} />
          {o.fee_minor ? (
            <p className="text-xs text-fg-subtle">
              fee <Money minor={o.fee_minor} currency={o.currency ?? c.currency ?? 'BDT'} />
            </p>
          ) : null}
          {o.reduced_minor ? <ReducedNote o={o} currency={o.currency ?? c.currency ?? 'BDT'} name={name} /> : null}
          <RemittedTaxNote o={o} currency={o.currency ?? c.currency ?? 'BDT'} name={name} />
        </div>
      ),
    },
    {
      id: 'ship',
      header: 'Shipping',
      cell: (o) =>
        o.fulfilled_by_channel ? (
          rtsDone(o) ? (
            <div className="text-xs">
              <p className="flex items-center gap-1 text-fg">
                <Truck className="size-3.5" aria-hidden="true" />
                {o.channel_carrier ?? name}
              </p>
              {o.channel_tracking ? <p className="font-mono text-fg-subtle">{o.channel_tracking}</p> : null}
            </div>
          ) : (
            (shipAction(o) ?? <span className="text-xs text-fg-subtle">{name} ships it</span>)
          )
        ) : (
          <MerchantShipping o={o} name={name} />
        ),
      hideOnMobile: true,
    },
  ]

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div role="group" aria-label="Show orders" className="flex flex-wrap gap-1">
          {(
            [
              ['', 'All'],
              ['imported', 'Imported'],
              ['failed', `Not imported yet${failedLabel}`],
              ['skipped', 'Skipped'],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={state === id}
              onClick={() => setState(id)}
              className={cn(
                'owl-press inline-flex h-8 items-center rounded-full border px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
                state === id ? 'border-accent bg-accent-soft font-medium text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
              )}
            >
              {label}
            </button>
          ))}
        </div>
        {nFailed && !gone ? (
          <Button size="sm" icon={<RotateCw />} loading={retry.isPending} disabled={!canManage} title={!canManage ? NO_PERMISSION : undefined} onClick={() => retry.mutate()}>
            Retry failed orders
          </Button>
        ) : null}
      </div>
      {state === 'failed' && nFailed ? (
        <p className="text-sm text-fg-muted">
          Each order says why it did not import. Fix the cause (most often: link its listing under Listings) and it is retried by itself. An order that will never be
          imported, such as a test order, can be dismissed with a reason.
        </p>
      ) : null}
      {polling ? (
        <p role="status" aria-live="polite" className="text-xs text-fg-subtle">
          Waiting for {name} to confirm {queuedHere.length === 1 ? 'one parcel' : `${queuedHere.length} parcels`}; this list refreshes by itself.
        </p>
      ) : null}
      {list.isError ? (
        <ProblemNotice error={list.error} title="Orders could not be loaded" onRetry={() => void list.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={list.rows}
          getRowId={(o) => o.id}
          loading={list.isPending}
          hasMore={list.hasNextPage}
          onLoadMore={() => void list.fetchNextPage()}
          loadingMore={list.isFetchingNextPage}
          caption={`Orders from ${name}`}
          empty={<p className="py-8 text-center text-sm text-fg-muted">{state ? 'No orders in this state.' : `No orders from ${name} yet. New ones arrive within minutes.`}</p>}
        />
      )}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-prose text-xs text-fg-subtle">
          Orders keep {name}’s prices and tax as charged. Money {name} collects is recorded on its clearing account and settled by its payouts; Owletly never holds it.
          {remittedTaxNote(c.platform, 'orders') ? ` ${remittedTaxNote(c.platform, 'orders')}` : ''}
        </p>
        <Link to={`/sales/orders?channel=${encodeURIComponent(`connection:${c.id}`)}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
          See them in Sales
          <ArrowRight className="size-4" aria-hidden="true" />
        </Link>
      </div>
      <DismissImportDialog order={dismissing} platform={c.platform} onClose={() => setDismissing(null)} />
    </div>
  )
}

/** "unlinked_listing: listings not linked to owletly products: …" → a sentence with the fix. */
export function importErrorText(raw: string): string {
  if (raw.startsWith('unlinked_listing')) return 'Some listings in it are not linked to your products. Link them under Listings; the order is retried.'
  if (raw.startsWith('currency_mismatch')) return 'The order is in another currency than your workspace.'
  if (raw.startsWith('invalid_tax')) return `The channel’s tax on it does not add up, so it cannot be imported as charged (${raw.slice(raw.indexOf(':') + 1).trim()}).`
  return raw
}
