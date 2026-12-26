import { Link } from 'react-router'
import { Ban, CalendarClock, CircleCheck, CircleX, FilePen, GitMerge, Handshake, MessagesSquare, Package, ShieldCheck, Trophy, Truck, Undo2, type LucideIcon } from 'lucide-react'
import { crm, crmKeys, type TimelineItem } from '@owletly/sdk/modules/crm'
import { Button, DateTime, Money, Skeleton, cn } from '@owletly/ui'
import { useCursorList } from '@owletly/ui/query'
import { useUserName } from '../shared/permissions'
import { ProblemNotice } from '../shared/problem'
import { Bn } from '../shared/ui'
import { channelLabel, riskDecisionLabel } from '../shared/labels'
import { ACTIVITY_TYPE } from './ActivityDialog'

const EVENT_ICON: Record<string, LucideIcon> = {
  'order.created': FilePen,
  'order.pending_verification': Package,
  'order.ready_for_dispatch': Package,
  'order.dispatched': Truck,
  'order.delivered': CircleCheck,
  'order.refused': Ban,
  'order.returned': Undo2,
  'order.cancelled': CircleX,
  'risk.assessed': ShieldCheck,
  'contact.merged': GitMerge,
  'deal.won': Trophy,
  'deal.lost': Handshake,
  'deal.created': Handshake,
  'deal.stage_changed': Handshake,
}

function iconFor(it: TimelineItem): LucideIcon {
  if (it.kind === 'activity') return ACTIVITY_TYPE[it.type as keyof typeof ACTIVITY_TYPE]?.icon ?? CalendarClock
  if (EVENT_ICON[it.type]) return EVENT_ICON[it.type]!
  if (it.type.startsWith('conversation.')) return MessagesSquare
  if (it.type.startsWith('order.')) return Package
  if (it.type.startsWith('deal.')) return Handshake
  return CalendarClock
}

/** Tone of the marker: outcomes read at a glance, but the icon and the words carry the meaning. */
function toneFor(it: TimelineItem): string {
  if (it.type === 'order.delivered' || it.type === 'deal.won') return 'text-ok'
  if (it.type === 'order.refused' || it.type === 'order.cancelled') return 'text-down'
  if (it.type === 'order.returned') return 'text-degraded'
  return 'text-fg-subtle'
}

const ORDER_VERB: Record<string, string> = {
  created: 'drafted',
  placed: 'placed',
  pending_verification: 'placed',
  ready_for_dispatch: 'ready to ship',
  dispatched: 'handed to the courier',
  delivered: 'delivered',
  refused: 'refused at the door',
  returned: 'came back',
  cancelled: 'cancelled',
}

const str = (v: unknown): string | null => (typeof v === 'string' && v ? v : null)
const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)

/**
 * The event's title, rebuilt from its data where we know the shape (money in lakh grouping, the order
 * number as a link, channel and decision words); the server's sentence otherwise.
 */
function EventTitle({ it, orderId }: { it: TimelineItem; orderId: string | null }) {
  const d = it.data ?? {}
  if (it.kind === 'event' && it.type.startsWith('order.')) {
    const number = str(d.number)
    const verb = ORDER_VERB[it.type.slice(6)]
    const total = num(d.total_minor)
    if (number && verb) {
      const showTotal = total !== null && (it.type === 'order.placed' || it.type === 'order.delivered' || it.type === 'order.created')
      return (
        <>
          Order{' '}
          {orderId ? (
            <Link to={`/sales/orders/${orderId}`} className="font-medium underline-offset-4 hover:underline focus-visible:underline">
              {number}
            </Link>
          ) : (
            <span className="font-medium">{number}</span>
          )}{' '}
          {verb}
          {showTotal ? (
            <>
              , <Money fraction="auto" minor={total} currency={str(d.currency) ?? 'BDT'} />
            </>
          ) : null}
        </>
      )
    }
  }
  if (it.type === 'risk.assessed' && num(d.score) !== null) {
    return (
      <>
        Order risk checked an order: risk {num(d.score)} of 100, {riskDecisionLabel(str(d.decision)).toLowerCase()}
      </>
    )
  }
  if (it.type === 'contact.created') {
    const ch = str(d.channel)
    if (d.source === 'import') return <>Imported into contacts</>
    return <>{ch ? `First message on ${channelLabel(ch)}` : 'Contact created'}</>
  }
  return orderId ? (
    <Link to={`/sales/orders/${orderId}`} className="underline-offset-4 hover:underline">
      <Bn>{it.title}</Bn>
    </Link>
  ) : (
    <Bn>{it.title}</Bn>
  )
}

/**
 * The contact's story, newest first: orders as they move, Order risk checks, conversations, deals, and
 * the team's calls, notes and tasks. Cursor-paged ("Show older").
 */
export function ContactTimeline({ contactId }: { contactId: string }) {
  const userName = useUserName()
  const list = useCursorList(crmKeys.timeline(contactId), (c, cursor, signal) => crm.timeline(c, contactId, { limit: 30, cursor }, { signal }))

  if (list.isError) return <ProblemNotice error={list.error} title="The timeline could not be loaded" onRetry={list.refetch} />
  if (list.isPending)
    return (
      <div className="flex flex-col gap-4">
        {[1, 2, 3, 4].map((i) => (
          <div key={i} className="flex gap-3">
            <Skeleton className="size-7 rounded-full" />
            <div className="flex-1">
              <Skeleton className="h-4 w-2/3" />
              <Skeleton className="mt-1.5 h-3 w-1/3" />
            </div>
          </div>
        ))}
      </div>
    )
  const rows = list.rows ?? []
  if (!rows.length) return <p className="py-6 text-center text-sm text-fg-subtle">Nothing has happened with this contact yet.</p>

  return (
    <div>
      <ol className="flex flex-col">
        {rows.map((it, i) => {
          const Icon = iconFor(it)
          const orderId = typeof it.data?.order_id === 'string' && it.data.source !== 'import' ? it.data.order_id : null
          const isTask = it.kind === 'activity' && it.type === 'task'
          return (
            <li key={`${it.kind}:${it.id}`} className="relative flex gap-3 pb-5 last:pb-0">
              {i < rows.length - 1 ? <span aria-hidden="true" className="absolute bottom-0 left-[13px] top-8 w-px bg-line" /> : null}
              <span className={cn('relative z-[1] flex size-7 shrink-0 items-center justify-center rounded-full border border-line bg-surface', toneFor(it))}>
                <Icon className="size-3.5" aria-hidden="true" />
              </span>
              <div className="min-w-0 flex-1 pt-0.5">
                <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                  <p className={cn('text-sm', isTask && it.done_at ? 'text-fg-subtle line-through' : 'text-fg')}>
                    <EventTitle it={it} orderId={orderId} />
                  </p>
                  <span className="text-xs tabular-nums text-fg-subtle">
                    <DateTime value={it.at} format="relative" />
                  </span>
                </div>
                {it.body ? (
                  <Bn as="p" className="mt-0.5 whitespace-pre-line text-sm text-fg-muted">
                    {it.body}
                  </Bn>
                ) : null}
                <p className="mt-0.5 text-xs text-fg-subtle">
                  {it.kind === 'activity'
                    ? [ACTIVITY_TYPE[it.type as keyof typeof ACTIVITY_TYPE]?.label ?? it.type, it.user_id ? userName(it.user_id) : null, isTask && it.due_at ? (it.done_at ? 'done' : 'open') : null].filter(Boolean).join(', ')
                    : it.data?.source === 'import'
                      ? 'Imported order history'
                      : null}
                </p>
              </div>
            </li>
          )
        })}
      </ol>
      {list.hasMore ? (
        <Button variant="secondary" size="sm" className="mt-4" onClick={list.loadMore} loading={list.loadingMore}>
          Show older
        </Button>
      ) : null}
    </div>
  )
}
