import type { Funnel as FunnelData } from '@owletly/sdk/modules/pulse'
import { EmptyState, Skeleton, cn } from '@owletly/ui'
import { PulsePage } from '../components/PulsePage'
import { Section } from '../components/AreaFrame'
import { biggestDrop, bpPct, count } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { useFunnel } from '../lib/queries'
import { rangeLabel, useRange } from '../lib/range'

/** What each step means to a merchant (the server's labels are the short names). */
const STEP_HINT: Record<string, string> = {
  conversations: 'Chats closer started on Messenger, Instagram and WhatsApp.',
  carts: 'Checkout links sent to a customer.',
  orders: 'Orders created from chats, links, live and manual entry.',
  confirmed: 'The customer confirmed the order.',
  verified: 'Cleared by shield for dispatch.',
  dispatched: 'Handed to the courier.',
  delivered: 'The customer accepted the parcel and paid.',
}

export function Component() {
  const range = useRange()
  const q = useFunnel(range.range)
  return (
    <PulsePage title="Funnel" description="From the first chat to the delivered parcel, for orders created in these days." range={range}>
      {q.isPending ? (
        <Skeleton className="h-96" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="The funnel did not load" onRetry={() => q.refetch()} />
      ) : (
        <FunnelBody data={q.data} dim={q.isPlaceholderData} />
      )}
    </PulsePage>
  )
}

function FunnelBody({ data, dim }: { data: FunnelData; dim: boolean }) {
  const steps = data.steps
  const first = steps[0]?.count ?? 0
  const max = Math.max(1, ...steps.map((s) => s.count))
  const drop = biggestDrop(steps)
  const empty = steps.every((s) => s.count === 0)
  const carts = steps.find((s) => s.key === 'carts')
  const orders = steps.find((s) => s.key === 'orders')

  if (empty) {
    return (
      <div className="rounded-lg border border-line bg-surface">
        <EmptyState title="Nothing entered the funnel in these days" description="Chats, checkout links and orders appear here as they happen. Pick a longer range to see history." />
      </div>
    )
  }

  return (
    <div className={cn('grid gap-6 transition-opacity xl:grid-cols-[minmax(0,1fr)_320px]', dim && 'opacity-55')}>
      <Section
        id="funnel-h"
        title="Conversations to delivered parcels"
        description={`${rangeLabel(data.range)}. Each bar is the share of the first step; the note beside it compares with the step before.`}
      >
        {drop ? (
          <p className="mb-4 rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            The biggest drop is from <span className="font-medium text-fg">{drop.from.label.toLowerCase()}</span> to{' '}
            <span className="font-medium text-fg">{drop.to.label.toLowerCase()}</span>: {count(drop.lost)} fewer ({bpPct(10000 - drop.to.rate_bp, 0)} of {count(drop.from.count)}).
          </p>
        ) : null}
        <ol className="flex flex-col">
          {steps.map((s, i) => {
            const isDrop = drop?.to.key === s.key
            return (
              <li key={s.key} className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1.5 border-b border-line py-3 last:border-0 sm:grid-cols-[11rem_minmax(0,1fr)_10rem] sm:items-center">
                <div className="min-w-0">
                  <p className="text-sm font-medium text-fg">{s.label}</p>
                  <p className="text-xs text-fg-subtle">{STEP_HINT[s.key] ?? ''}</p>
                </div>
                <div className="order-last col-span-2 flex items-center gap-3 sm:order-none sm:col-span-1">
                  <span className="relative h-6 flex-1 overflow-hidden rounded-r-[4px]" aria-hidden="true">
                    <span
                      className="absolute inset-y-0 left-0 rounded-r-[4px] transition-[width] duration-500 ease-enter motion-reduce:transition-none"
                      style={{ width: `${(s.count / max) * 100}%`, minWidth: s.count ? 3 : 0, background: 'var(--area-mark)', opacity: 1 - i * 0.07 }}
                    />
                  </span>
                  <span className="w-14 shrink-0 text-right text-md font-semibold tabular-nums text-fg">{count(s.count)}</span>
                </div>
                <div className="text-right text-xs leading-5 text-fg-muted sm:text-left">
                  {i === 0 ? (
                    <span>Where the funnel starts</span>
                  ) : (
                    <>
                      <span className={cn(isDrop && 'font-medium text-fg')}>{bpPct(s.rate_bp, 0)} of the step before</span>
                      <span className="block text-fg-subtle">
                        {first ? `${bpPct(s.cumulative_bp, 1)} of ${steps[0]!.label.toLowerCase()}` : ' '}
                      </span>
                    </>
                  )}
                </div>
              </li>
            )
          })}
        </ol>
        {carts && orders && carts.count < orders.count ? (
          <p className="mt-3 text-xs text-fg-subtle">More orders than checkout links: orders taken in chat, on a live stream or by hand skip the checkout link, so step 3 can be larger than step 2.</p>
        ) : null}
      </Section>
      <div className="flex flex-col gap-4">
        <Section id="outcomes-h" title="What happened to the orders">
          <dl className="flex flex-col divide-y divide-line text-sm">
            <Outcome label="Delivered" value={count(steps.find((s) => s.key === 'delivered')?.count ?? 0)} />
            <Outcome label="Refused or returned" value={count(data.refused)} />
            <Outcome label="Cancelled before dispatch" value={count(data.cancelled)} />
            <Outcome label="Still on the way or waiting" value={count(data.in_flight)} />
            <Outcome label="Delivery rate" value={bpPct(data.delivery_rate_bp)} note="of parcels that reached an outcome" strong />
          </dl>
        </Section>
        <Section id="carts-h" title="Checkout links">
          <dl className="flex flex-col divide-y divide-line text-sm">
            <Outcome label="Sent" value={count(carts?.count ?? 0)} />
            <Outcome label="Opened by the customer" value={count(data.carts_opened)} note={carts?.count ? `${bpPct(Math.round((data.carts_opened / carts.count) * 10000), 0)} of sent` : undefined} />
          </dl>
        </Section>
      </div>
    </div>
  )
}

function Outcome({ label, value, note, strong }: { label: string; value: string; note?: string; strong?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-2 first:pt-0 last:pb-0">
      <dt className="text-fg-muted">
        {label}
        {note ? <span className="block text-xs text-fg-subtle">{note}</span> : null}
      </dt>
      <dd className={cn('tabular-nums text-fg', strong ? 'text-lg font-semibold' : 'font-medium')}>{value}</dd>
    </div>
  )
}
