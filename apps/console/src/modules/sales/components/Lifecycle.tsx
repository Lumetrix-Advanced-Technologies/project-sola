import { Fragment } from 'react'
import { ChevronRight, CircleX } from 'lucide-react'
import type { OrderStatus } from '@owletly/sdk'
import type { StatusChange } from '@owletly/sdk/modules/sales'
import { ORDER_STATUS, Skeleton, cn } from '@owletly/ui'
import { shortStamp } from '../../crm/shared/format'
import { NEEDS_ACTION } from '../lib/labels'

/**
 * The COD lifecycle drawn the way it runs: a sequence of stations (chevrons) where some steps are
 * alternatives (joined segments: call or advance, delivered or refused or returned). Used as the orders
 * filter (with live counts) and, in `OrderTrack`, as the path one order took.
 */
type Step = { kind: 'one'; status: OrderStatus } | { kind: 'either'; statuses: OrderStatus[] }

const FLOW: { label: string; steps: Step[] }[] = [
  {
    label: 'Before shipping',
    steps: [
      { kind: 'one', status: 'draft' },
      { kind: 'one', status: 'pending_verification' },
      { kind: 'either', statuses: ['voice_confirming', 'advance_required'] },
      { kind: 'one', status: 'ready_for_dispatch' },
    ],
  },
  { label: 'On the road', steps: [{ kind: 'one', status: 'dispatched' }] },
  { label: 'Outcome', steps: [{ kind: 'either', statuses: ['delivered', 'refused', 'returned'] }] },
  { label: 'Stopped', steps: [{ kind: 'one', status: 'cancelled' }] },
]

/** Short station names (the pill labels are longer). */
const SHORT: Record<OrderStatus, string> = {
  draft: 'Draft',
  pending_verification: 'Verifying',
  voice_confirming: 'On call',
  advance_required: 'Advance due',
  ready_for_dispatch: 'Ready',
  dispatched: 'Dispatched',
  delivered: 'Delivered',
  refused: 'Refused',
  returned: 'Returned',
  cancelled: 'Cancelled',
}

export const NEEDS_ACTION_KEY = 'needs_action'

export interface LifecycleFilterProps {
  /** Orders currently in each status (stats.open_by_status). Undefined while loading. */
  counts: Partial<Record<OrderStatus, number>> | undefined
  /** "" = all, a status, or `needs_action`. */
  value: string
  onChange: (value: string) => void
  className?: string
}

export function LifecycleFilter({ counts, value, onChange, className }: LifecycleFilterProps) {
  const total = counts ? Object.values(counts).reduce((n, c) => n + (c ?? 0), 0) : undefined
  const needs = counts ? NEEDS_ACTION.reduce((n, s) => n + (counts[s] ?? 0), 0) : undefined

  const station = (s: OrderStatus, joined?: 'first' | 'mid' | 'last') => {
    const meta = ORDER_STATUS[s]
    const Icon = meta.icon
    const active = value === s
    const n = counts?.[s] ?? 0
    return (
      <button
        key={s}
        type="button"
        aria-pressed={active}
        onClick={() => onChange(active ? '' : s)}
        title={meta.label}
        className={cn(
          'group relative flex h-16 min-w-[88px] flex-col justify-between border border-line bg-surface px-3 py-2 text-left outline-none transition-colors duration-150',
          'hover:bg-surface-2 focus-visible:z-10 focus-visible:ring-2 focus-visible:ring-focus',
          joined === 'first' && 'rounded-l-md',
          joined === 'mid' && '-ml-px',
          joined === 'last' && '-ml-px rounded-r-md',
          !joined && 'rounded-md',
          active && 'z-[1] border-fg-faint bg-surface-2',
        )}
      >
        <span className={cn('font-display text-xl font-semibold leading-6 tabular-nums', n === 0 ? 'text-fg-faint' : 'text-fg')}>
          {counts ? n.toLocaleString('en-IN') : <Skeleton className="h-5 w-6" />}
        </span>
        <span className={cn('flex items-center gap-1 whitespace-nowrap text-xs', active ? 'font-medium text-fg' : 'text-fg-muted')}>
          <Icon className="size-3.5 shrink-0" aria-hidden="true" />
          {SHORT[s]}
        </span>
        {active ? <span aria-hidden="true" className="absolute inset-x-2 -bottom-px h-0.5 rounded-full bg-product" /> : null}
      </button>
    )
  }

  return (
    <div className={cn('owletly-scroll -mx-4 overflow-x-auto px-4 pb-1 sm:mx-0 sm:px-0', className)} role="group" aria-label="Filter orders by status">
      <div className="flex min-w-max items-end gap-4">
        <div className="flex flex-col gap-1.5">
          <span className="text-xs text-fg-subtle">Every order</span>
          <div className="flex gap-1.5">
            <button
              type="button"
              aria-pressed={value === ''}
              onClick={() => onChange('')}
              className={cn(
                'relative flex h-16 min-w-[72px] flex-col justify-between rounded-md border border-line bg-surface px-3 py-2 text-left outline-none hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus',
                value === '' && 'border-fg-faint bg-surface-2',
              )}
            >
              <span className="font-display text-xl font-semibold leading-6 tabular-nums text-fg">{total !== undefined ? total.toLocaleString('en-IN') : <Skeleton className="h-5 w-8" />}</span>
              <span className={cn('text-xs', value === '' ? 'font-medium text-fg' : 'text-fg-muted')}>All</span>
              {value === '' ? <span aria-hidden="true" className="absolute inset-x-2 -bottom-px h-0.5 rounded-full bg-product" /> : null}
            </button>
            <button
              type="button"
              aria-pressed={value === NEEDS_ACTION_KEY}
              onClick={() => onChange(value === NEEDS_ACTION_KEY ? '' : NEEDS_ACTION_KEY)}
              title="Verifying, on call, advance due and ready to ship"
              className={cn(
                'relative flex h-16 min-w-[96px] flex-col justify-between rounded-md border border-dashed border-line-strong bg-surface px-3 py-2 text-left outline-none hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus',
                value === NEEDS_ACTION_KEY && 'border-solid border-fg-faint bg-surface-2',
              )}
            >
              <span className="font-display text-xl font-semibold leading-6 tabular-nums text-fg">{needs !== undefined ? needs.toLocaleString('en-IN') : <Skeleton className="h-5 w-6" />}</span>
              <span className={cn('text-xs', value === NEEDS_ACTION_KEY ? 'font-medium text-fg' : 'text-fg-muted')}>Needs action</span>
              {value === NEEDS_ACTION_KEY ? <span aria-hidden="true" className="absolute inset-x-2 -bottom-px h-0.5 rounded-full bg-product" /> : null}
            </button>
          </div>
        </div>
        {FLOW.map((group) => (
          <div key={group.label} className="flex flex-col gap-1.5">
            <span className="text-xs text-fg-subtle">{group.label}</span>
            <div className="flex items-center">
              {group.steps.map((step, i) => (
                <Fragment key={i}>
                  {i > 0 ? <ChevronRight className="mx-0.5 size-3.5 shrink-0 text-fg-faint" aria-hidden="true" /> : null}
                  {step.kind === 'one' ? (
                    station(step.status)
                  ) : (
                    <div className="flex" role="group" aria-label={step.statuses.map((s) => SHORT[s]).join(' or ')}>
                      {step.statuses.map((s, j) => station(s, j === 0 ? 'first' : j === step.statuses.length - 1 ? 'last' : 'mid'))}
                    </div>
                  )}
                </Fragment>
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

// ───────────────────────── one order's path ─────────────────────────

interface TrackStop {
  status: OrderStatus | 'outcome'
  label: string
  at: string | null
  state: 'done' | 'current' | 'next' | 'stopped'
}

/** First time the order entered each status, from its history. */
function enteredAt(history: StatusChange[] | undefined): Map<OrderStatus, string> {
  const m = new Map<OrderStatus, string>()
  for (const h of [...(history ?? [])].sort((a, b) => a.at.localeCompare(b.at))) {
    if (!m.has(h.to_status)) m.set(h.to_status, h.at)
  }
  return m
}

/** Stations for one order: the main line, optional verification steps it visited, and its outcome. */
export function trackStops(status: OrderStatus, history: StatusChange[] | undefined, createdAt: string): TrackStop[] {
  const at = enteredAt(history)
  if (!at.has('draft')) at.set('draft', createdAt)
  const line: OrderStatus[] = ['draft', 'pending_verification']
  for (const s of ['voice_confirming', 'advance_required'] as OrderStatus[]) if (at.has(s) || status === s) line.push(s)
  line.push('ready_for_dispatch', 'dispatched')
  const outcome = (['delivered', 'refused', 'returned'] as OrderStatus[]).find((s) => s === status || at.has(s))

  if (status === 'cancelled') {
    // The path up to the last station reached, then the stop.
    const reached = line.filter((s) => at.has(s) && s !== 'cancelled')
    const stops: TrackStop[] = reached.map((s) => ({ status: s, label: SHORT[s], at: at.get(s) ?? null, state: 'done' }))
    stops.push({ status: 'cancelled', label: 'Cancelled', at: at.get('cancelled') ?? null, state: 'stopped' })
    return stops
  }

  const all: (OrderStatus | 'outcome')[] = [...line, outcome ?? 'outcome']
  const currentIdx = all.indexOf(status)
  return all.map((s, i) => {
    const label = s === 'outcome' ? 'Delivery' : SHORT[s]
    const state: TrackStop['state'] = i < currentIdx ? 'done' : i === currentIdx ? 'current' : 'next'
    return { status: s, label, at: s === 'outcome' ? null : (at.get(s) ?? null), state }
  })
}

/** The order's journey: solid stations passed, a ringed current one, hollow stations still ahead. */
export function OrderTrack({ status, history, createdAt, className }: { status: OrderStatus; history: StatusChange[] | undefined; createdAt: string; className?: string }) {
  const stops = trackStops(status, history, createdAt)
  const finalOk = status === 'delivered'
  return (
    <ol className={cn('owletly-scroll flex overflow-x-auto pb-1', className)} aria-label="Order progress">
      {stops.map((s, i) => {
        const last = i === stops.length - 1
        const meta = s.status === 'outcome' ? null : ORDER_STATUS[s.status]
        const current = s.state === 'current'
        return (
          <li key={`${s.status}${i}`} className="relative flex min-w-[104px] flex-1 flex-col gap-2 pr-2" aria-current={current ? 'step' : undefined}>
            <div className="flex items-center">
              <span
                aria-hidden="true"
                className={cn(
                  'relative z-[1] flex size-4 shrink-0 items-center justify-center rounded-full',
                  s.state === 'done' && 'bg-fg',
                  current && (FINAL_DONE.has(s.status) ? (finalOk ? 'bg-ok' : 'bg-down') : 'bg-product ring-4 ring-product/20'),
                  s.state === 'next' && 'border-2 border-line-strong bg-surface',
                  s.state === 'stopped' && 'bg-surface text-down',
                )}
              >
                {s.state === 'stopped' ? <CircleX className="size-4" /> : null}
              </span>
              {!last ? (
                <span
                  aria-hidden="true"
                  className={cn('mx-1 h-0 flex-1 border-t-2', s.state === 'done' ? 'border-fg' : 'border-dashed border-line-strong')}
                />
              ) : null}
            </div>
            <div className="flex min-w-0 flex-col">
              <span className={cn('flex items-center gap-1 text-sm', current || s.state === 'stopped' ? 'font-medium text-fg' : s.state === 'done' ? 'text-fg' : 'text-fg-subtle')}>
                {meta ? <meta.icon className="size-3.5 shrink-0" aria-hidden="true" /> : null}
                {s.label}
              </span>
              <span className="text-xs tabular-nums text-fg-subtle">
                {s.at ? shortStamp(s.at) : s.state === 'next' ? 'Not yet' : ''}
                <span className="sr-only">{s.state === 'done' ? ', done' : current ? ', current' : s.state === 'stopped' ? ', stopped here' : ', upcoming'}</span>
              </span>
            </div>
          </li>
        )
      })}
    </ol>
  )
}

const FINAL_DONE = new Set<string>(['delivered', 'refused', 'returned'])
