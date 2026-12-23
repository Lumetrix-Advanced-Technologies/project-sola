import { useMemo, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ChevronRight, CircleCheck, CircleDashed, ExternalLink, Megaphone, TriangleAlert, X } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { pulse, pulseKeys, type OrderEconomics, type OrderListParams, type OrderRow, type OrderTimeline, type WaterfallStep } from '@owletly/sdk/modules/pulse'
import { Badge, Button, DateTime, Drawer, EmptyState, Money, OrderStatusPill, Select, Skeleton, Tooltip, cn } from '@owletly/ui'
import { PulsePage } from '../components/PulsePage'
import { ProfitBridge } from '../components/ProfitBridge'
import { ATTRIBUTION_MODEL, COGS_SOURCE, SHIPPING_SOURCE, channelLabel, count, type BridgeStep } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { useCampaigns, useChannels, useOrderEconomics } from '../lib/queries'
import { rangeLabel, useRange, type DayRange } from '../lib/range'
import { BranchSelect, useBranchName } from '../../stock/components/BranchSelect'
import { useBranchFilter } from '../../../shell/branch'

const PAGE = 50

/** Statuses worth filtering by in a profit view (the server matches one status exactly). */
const STATUS_OPTIONS = [
  { value: 'delivered', label: 'Delivered' },
  { value: 'refused', label: 'Refused' },
  { value: 'returned', label: 'Returned' },
  { value: 'dispatched', label: 'Dispatched' },
  { value: 'ready_for_dispatch', label: 'Ready to ship' },
  { value: 'advance_required', label: 'Advance required' },
  { value: 'voice_confirming', label: 'Confirming by call' },
  { value: 'pending_verification', label: 'Verifying' },
  { value: 'cancelled', label: 'Cancelled' },
]

const FINISHED = new Set(['delivered', 'refused', 'returned', 'cancelled'])

const KNOWN_CHANNELS = ['messenger', 'instagram', 'whatsapp', 'web', 'live_stream', 'manual', 'pos']

export function Component() {
  const range = useRange()
  const [params, setParams] = useSearchParams()
  const { orderId } = useParams()
  const navigate = useNavigate()
  const status = params.get('status') ?? ''
  const channel = params.get('channel') ?? ''
  const campaignId = params.get('campaign_id') ?? ''
  const [branchId, setBranch] = useBranchFilter('branch') // the shell's active branch, or the URL's (B2)

  const setFilter = (key: 'status' | 'channel' | 'campaign_id' | 'branch', value: string) => {
    if (key === 'branch') {
      setBranch(value)
      return
    }
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (value) p.set(key, value)
        else p.delete(key)
        return p
      },
      { replace: true },
    )
  }

  const keep = params.toString()
  const open = (id: string | null) => navigate(`/pulse/orders${id ? `/${encodeURIComponent(id)}` : ''}${keep ? `?${keep}` : ''}`)

  return (
    <PulsePage
      title="Order economics"
      description="The profit of every order: what it sold for, what it cost to buy, ship, collect and advertise."
      range={range}
      filters={<Filters range={range.range} status={status} channel={channel} campaignId={campaignId} branchId={branchId} onChange={setFilter} />}
    >
      <OrderList range={range.range} status={status} channel={channel} campaignId={campaignId} branchId={branchId} selectedId={orderId} onOpen={open} />
      {orderId ? <EconomicsDrawer id={orderId} onClose={() => open(null)} /> : null}
    </PulsePage>
  )
}

function Filters({
  range,
  status,
  channel,
  campaignId,
  branchId,
  onChange,
}: {
  range: DayRange
  status: string
  channel: string
  campaignId: string
  branchId: string
  onChange: (key: 'status' | 'channel' | 'campaign_id' | 'branch', value: string) => void
}) {
  const channels = useChannels(range)
  const campaigns = useCampaigns(range)
  const seen = channels.data?.data.map((c) => c.channel) ?? []
  const channelOptions = [...new Set([...seen, ...KNOWN_CHANNELS, ...(channel ? [channel] : [])])].map((c) => ({ value: c, label: channelLabel(c) }))
  const campaignName = campaignId ? (campaigns.data?.data.find((c) => c.id === campaignId)?.name ?? 'One campaign') : ''
  return (
    <>
      <label className="sr-only" htmlFor="eco-status">
        Status
      </label>
      <Select id="eco-status" size="sm" value={status} onChange={(e) => onChange('status', e.target.value)} options={[{ value: '', label: 'Every status' }, ...STATUS_OPTIONS]} className="w-44" />
      <label className="sr-only" htmlFor="eco-channel">
        Channel
      </label>
      <Select id="eco-channel" size="sm" value={channel} onChange={(e) => onChange('channel', e.target.value)} options={[{ value: '', label: 'Every channel' }, ...channelOptions]} className="w-44" />
      <BranchSelect size="sm" value={branchId} onChange={(id) => onChange('branch', id)} className="w-48" />
      {campaignId ? (
        <span className="inline-flex h-8 max-w-full items-center gap-1.5 rounded-md border border-line-strong bg-surface pl-2.5 pr-1 text-xs text-fg">
          <Megaphone className="size-3.5 shrink-0 text-[var(--area-ink)]" aria-hidden="true" />
          <span className="truncate">Campaign: {campaignName}</span>
          <button
            type="button"
            onClick={() => onChange('campaign_id', '')}
            aria-label="Show orders from every campaign"
            className="inline-flex size-6 items-center justify-center rounded-sm text-fg-subtle outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
          >
            <X className="size-3.5" aria-hidden="true" />
          </button>
        </span>
      ) : null}
    </>
  )
}

function useOrders(range: DayRange, status: string, channel: string, campaignId: string, branchId: string) {
  const client = useOwletlyClient()
  const params: OrderListParams = {
    from: range.from,
    to: range.to,
    limit: PAGE,
    ...(status ? { status } : {}),
    ...(channel ? { channel } : {}),
    ...(campaignId ? { campaign_id: campaignId } : {}),
    ...(branchId ? { branch_id: branchId } : {}),
  }
  return useInfiniteQuery<Awaited<ReturnType<typeof pulse.orders>>, ProblemError>({
    queryKey: pulseKeys.orders(params),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => pulse.orders(client, { ...params, cursor: (pageParam as string | null) ?? undefined }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  })
}

function OrderList({
  range,
  status,
  channel,
  campaignId,
  branchId,
  selectedId,
  onOpen,
}: {
  range: DayRange
  status: string
  channel: string
  campaignId: string
  branchId: string
  selectedId?: string
  onOpen: (id: string) => void
}) {
  const q = useOrders(range, status, channel, campaignId, branchId)
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.data) ?? [], [q.data])
  const filtered = Boolean(status || channel || campaignId || branchId)
  const branch = useBranchName()

  if (q.isPending) {
    return (
      <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-4" aria-busy="true" aria-label="Loading orders">
        {Array.from({ length: 8 }, (_, i) => (
          <Skeleton key={i} className="h-11" />
        ))}
      </div>
    )
  }
  // a failed "show more" keeps the loaded rows on screen; only a failed first page replaces the list
  if (q.isError && !q.isFetchNextPageError) return <ProblemNotice error={q.error} title="Order economics did not load" onRetry={() => q.refetch()} />
  if (rows.length === 0) {
    return (
      <div className="rounded-lg border border-line bg-surface">
        <EmptyState
          title={filtered ? 'No order matches these filters' : 'No orders in these days'}
          description={filtered ? 'Clear a filter or pick a longer range.' : 'Every order placed in the range appears here with its profit once Profit has costed it.'}
        />
      </div>
    )
  }

  // only finished parcels have a final profit; in-flight orders carry their ad cost before any revenue
  const finishedRows = rows.filter((r) => FINISHED.has(r.status))
  const loss = finishedRows.filter((r) => r.net_profit_minor < 0).length
  const cur = 'BDT'

  return (
    <div className="flex flex-col gap-3">
      <p className="px-1 text-sm text-fg-muted">
        {count(rows.length)}
        {q.hasNextPage ? '+' : ''} orders placed {rangeLabel(range)}, newest first.
        {loss ? ` ${loss} of the ${finishedRows.length} finished ${finishedRows.length === 1 ? 'one' : 'ones'} shown lost money.` : ''}
        {rows.length > finishedRows.length ? ' Orders still on their way show only the costs known so far.' : ''}
      </p>
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <div className="owletly-scroll relative overflow-x-auto">
          <table className="w-full min-w-[760px] border-collapse text-sm">
            <caption className="sr-only">Orders with their net realised profit. Select an order for its full cost breakdown.</caption>
            <thead>
              <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                <th scope="col" className="sticky left-0 z-[1] bg-surface-2 py-2 pl-4 pr-3 text-left font-medium">
                  Order
                </th>
                <th scope="col" className="px-3 py-2 text-left font-medium">
                  Channel
                </th>
                {branch.multi ? (
                  <th scope="col" className="px-3 py-2 text-left font-medium">
                    Branch
                  </th>
                ) : null}
                <th scope="col" className="px-3 py-2 text-left font-medium">
                  Status
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Order total
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Ad cost
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Net profit
                </th>
                <th scope="col" className="w-10 py-2 pr-3">
                  <span className="sr-only">Open</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <OrderRowView key={r.order_id} row={r} currency={cur} branch={branch.multi ? (branch.name(r.branch_id) ?? '—') : undefined} selected={selectedId === r.order_id} onOpen={onOpen} />
              ))}
            </tbody>
          </table>
        </div>
      </div>
      {q.hasNextPage ? (
        <div className="flex justify-center">
          <Button variant="secondary" loading={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>
            Show {PAGE} more orders
          </Button>
        </div>
      ) : null}
      {q.isFetchNextPageError ? <ProblemNotice error={q.error} compact onRetry={() => q.fetchNextPage()} /> : null}
    </div>
  )
}

function OrderRowView({ row, currency, branch, selected, onOpen }: { row: OrderRow; currency: string; branch?: string; selected: boolean; onOpen: (id: string) => void }) {
  const open = () => onOpen(row.order_id)
  const finished = FINISHED.has(row.status)
  return (
    <tr
      tabIndex={0}
      data-selected={selected || undefined}
      onClick={open}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          open()
        }
      }}
      aria-label={`Order ${row.number}: open the cost breakdown`}
      className="group cursor-pointer border-b border-line outline-none transition-colors last:border-0 hover:bg-surface-2/70 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--area-ink)] data-[selected]:bg-product-soft"
    >
      <td className="sticky left-0 z-[1] bg-surface py-2.5 pl-4 pr-3 group-hover:bg-surface-2 group-focus-visible:bg-surface-2 group-data-[selected]:bg-[color-mix(in_oklab,var(--color-surface)_88%,var(--color-product))]">
        <span className="block font-medium text-fg">{row.number}</span>
        <span className="block text-xs text-fg-subtle">
          <DateTime value={row.created_at} />
        </span>
      </td>
      <td className="px-3 py-2.5 text-fg-muted">{channelLabel(row.channel)}</td>
      {branch !== undefined ? <td className="px-3 py-2.5 text-xs text-fg-muted">{branch}</td> : null}
      <td className="px-3 py-2.5">
        <OrderStatusPill status={row.status} />
      </td>
      <td className="px-3 py-2.5 text-right">
        <Money minor={row.total_minor} currency={currency} fraction="auto" />
      </td>
      <td className="px-3 py-2.5 text-right">
        {row.ad_cost_allocated_minor ? <Money minor={row.ad_cost_allocated_minor} currency={currency} fraction="auto" className="text-fg-muted" /> : <span className="text-fg-faint">—</span>}
      </td>
      <td className="px-3 py-2.5 text-right">
        <Money minor={row.net_profit_minor} currency={currency} fraction="auto" className={cn('font-medium', row.net_profit_minor < 0 ? 'text-down' : 'text-fg')} />
        {!finished && row.status !== 'draft' ? <span className="block text-xs text-fg-subtle">not final yet</span> : null}
      </td>
      <td className="py-2.5 pr-3 text-right">
        <ChevronRight className="ml-auto size-4 text-fg-faint group-hover:text-fg-muted" aria-hidden="true" />
      </td>
    </tr>
  )
}

// ── drawer ────────────────────────────────────────────────────────────────────────────────────

const STEP_HINT: Record<WaterfallStep['key'], string> = {
  revenue: 'What the customer pays, VAT taken out. It only counts as earned once the parcel is delivered.',
  cogs: 'What the goods in this order cost you.',
  forward_shipping: 'The courier fee to send the parcel out.',
  return_shipping: 'The courier fee to bring a refused or returned parcel back.',
  cod_fee: 'The courier’s cash-collection fee on the amount collected at the door.',
  gateway_fee: 'bKash, Nagad or card fee on money paid in advance.',
  packaging: 'Your packaging cost per parcel.',
  ad_cost: 'This order’s share of the ad spend of the campaign that brought it.',
  net_profit: 'What this order left you after everything above.',
}

function toBridge(steps: WaterfallStep[]): BridgeStep[] {
  return steps.map((s) => ({
    key: s.key === 'net_profit' ? 'net' : s.key,
    label: s.label,
    hint: STEP_HINT[s.key] ?? '',
    amount: s.amount_minor,
    total: s.key === 'revenue' || s.key === 'net_profit',
  }))
}

const PAYMENT: Record<string, string> = { cod: 'Cash on delivery', prepaid: 'Paid in advance', partial: 'Part paid in advance' }
const ZONE: Record<string, string> = { inside_dhaka: 'inside Dhaka', outside_dhaka: 'outside Dhaka' }

function EconomicsDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const q = useOrderEconomics(id)
  const e = q.data
  return (
    <Drawer
      open
      onClose={onClose}
      width={600}
      title={e ? `Order ${e.number}` : 'Order economics'}
      description={e ? `${channelLabel(e.channel)}, ${(PAYMENT[e.payment_method] ?? e.payment_method).toLowerCase()}, ${ZONE[e.delivery_zone] ?? e.delivery_zone.replace(/_/g, ' ')}` : undefined}
      footer={
        <Link
          to={`/sales/orders/${encodeURIComponent(id)}`}
          className="inline-flex items-center gap-1.5 text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline"
        >
          <ExternalLink className="size-4" aria-hidden="true" />
          Open the order in sales
        </Link>
      }
    >
      <div className="p-5">
        {q.isPending ? (
          <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading the cost breakdown">
            <Skeleton className="h-16" />
            <Skeleton className="h-56" />
            <Skeleton className="h-32" />
          </div>
        ) : q.isError ? (
          <ProblemNotice error={q.error} onRetry={() => q.refetch()} />
        ) : e ? (
          <EconomicsBody e={e} />
        ) : null}
      </div>
    </Drawer>
  )
}

function EconomicsBody({ e }: { e: OrderEconomics }) {
  const cogs = COGS_SOURCE[e.cogs_source] ?? COGS_SOURCE.none
  const ship = SHIPPING_SOURCE[e.shipping_source] ?? SHIPPING_SOURCE.none
  const finished = e.stage === 4 || Boolean(e.timeline.failed_at) || Boolean(e.timeline.cancelled_at)
  // delivered goods that cost nothing: the cost never reached pulse, so the profit is overstated
  const expectedCogs = e.lines.reduce((n, l) => n + (l.unit_cost_minor ?? 0) * (Number(l.qty) || 0), 0)
  const suspectCogs = e.stage === 4 && e.cogs_minor === 0 && expectedCogs > 0 ? Math.round(expectedCogs) : 0
  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <p className="text-sm text-fg-muted">Net realised profit</p>
          <p className={cn('mt-0.5 text-3xl font-semibold tracking-[-0.02em]', e.net_profit_minor < 0 ? 'text-down' : 'text-fg')}>
            <Money minor={e.net_profit_minor} currency={e.currency} fraction="auto" tabular={false} />
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <OrderStatusPill status={e.status} />
          {e.settled ? (
            <Badge tone="ok" icon={<CircleCheck aria-hidden="true" />}>
              Final figures
            </Badge>
          ) : (
            <Tooltip content="Some costs are still estimates. They update when stock reports the shipment or the courier reports its fee.">
              <Badge tone="degraded" icon={<CircleDashed aria-hidden="true" />} tabIndex={0}>
                Includes estimates
              </Badge>
            </Tooltip>
          )}
        </div>
      </div>
      {suspectCogs > 0 ? (
        <p className="flex gap-2 rounded-md border border-degraded/30 bg-degraded/6 px-3 py-2 text-sm text-fg">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
          <span>
            Cost of goods is ৳0, yet these goods cost <Money minor={suspectCogs} currency={e.currency} fraction="auto" /> by their unit cost. The profit here is
            likely too high: check the stock move for this order in Stock.
          </span>
        </p>
      ) : null}
      {!finished && e.status !== 'cancelled' ? (
        <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
          This parcel has no outcome yet. Revenue counts once it is delivered; a refusal adds the return courier fee instead.
        </p>
      ) : null}

      <section aria-labelledby="eco-bridge-h">
        <h3 id="eco-bridge-h" className="mb-2 text-sm font-medium text-fg">
          From the price to the profit
        </h3>
        <ProfitBridge steps={toBridge(e.waterfall)} currency={e.currency} compact />
      </section>

      <section aria-labelledby="eco-src-h">
        <h3 id="eco-src-h" className="mb-2 text-sm font-medium text-fg">
          Where the costs came from
        </h3>
        <dl className="flex flex-col divide-y divide-line rounded-md border border-line text-sm">
          <SourceRow label="Cost of goods" source={cogs} />
          <SourceRow label="Courier fees" source={ship} />
          {e.prepaid_minor > 0 ? (
            <div className="flex items-baseline justify-between gap-4 px-3 py-2">
              <dt className="text-fg-muted">Paid in advance</dt>
              <dd>
                <Money minor={e.prepaid_minor} currency={e.currency} fraction="auto" />
              </dd>
            </div>
          ) : null}
          {e.tax_minor > 0 ? (
            <div className="flex items-baseline justify-between gap-4 px-3 py-2">
              <dt className="text-fg-muted">VAT taken out of revenue</dt>
              <dd>
                <Money minor={e.tax_minor} currency={e.currency} fraction="auto" />
              </dd>
            </div>
          ) : null}
        </dl>
      </section>

      <section aria-labelledby="eco-attr-h">
        <h3 id="eco-attr-h" className="mb-2 text-sm font-medium text-fg">
          Which ad brought it
        </h3>
        {e.attribution ? (
          <dl className="grid grid-cols-[8rem_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">
            <dt className="text-fg-muted">Campaign</dt>
            <dd className="min-w-0">
              {e.attribution.campaign_id ? (
                <Link to={`/pulse/campaigns/${encodeURIComponent(e.attribution.campaign_id)}`} className="font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">
                  {e.attribution.campaign_name || e.attribution.campaign_ref || 'Open campaign'}
                </Link>
              ) : (
                <span className="text-fg">{e.attribution.campaign_ref || 'Not synced from Meta yet'}</span>
              )}
            </dd>
            <dt className="text-fg-muted">Ad</dt>
            <dd className="min-w-0 truncate text-fg">{e.attribution.ad_name || e.attribution.ad_ref || '—'}</dd>
            <dt className="text-fg-muted">Matched by</dt>
            <dd className="text-fg">{ATTRIBUTION_MODEL[e.attribution.model] ?? e.attribution.model}</dd>
            <dt className="text-fg-muted">Ad tapped</dt>
            <dd className="text-fg">
              <DateTime value={e.attribution.touched_at} />
            </dd>
            <dt className="text-fg-muted">Ad cost charged</dt>
            <dd>
              <Money minor={e.ad_cost_allocated_minor} currency={e.currency} fraction="auto" />
            </dd>
          </dl>
        ) : (
          <p className="text-sm text-fg-muted">No ad claimed this order, so no ad spend is charged to it. It counts as organic.</p>
        )}
      </section>

      <section aria-labelledby="eco-time-h">
        <h3 id="eco-time-h" className="mb-2 text-sm font-medium text-fg">
          Timeline (Dhaka time)
        </h3>
        <Timeline t={e.timeline} />
      </section>

      {e.lines.length ? (
        <section aria-labelledby="eco-lines-h">
          <h3 id="eco-lines-h" className="mb-2 text-sm font-medium text-fg">
            Goods
          </h3>
          <div className="owletly-scroll relative overflow-x-auto rounded-md border border-line">
            <table className="w-full min-w-[420px] text-sm">
              <caption className="sr-only">Order lines with unit cost</caption>
              <thead className="bg-surface-2/60 text-xs text-fg-subtle">
                <tr>
                  <th scope="col" className="px-3 py-2 text-left font-medium">
                    SKU
                  </th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">
                    Qty
                  </th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">
                    Unit cost
                  </th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">
                    Line total
                  </th>
                </tr>
              </thead>
              <tbody>
                {e.lines.map((l, i) => (
                  <tr key={`${l.product_id}${i}`} className="border-t border-line">
                    <th scope="row" className="px-3 py-2 text-left font-normal">
                      <Link to={`/stock/products/${encodeURIComponent(l.product_id)}`} className="text-fg underline-offset-4 hover:underline">
                        {l.sku || 'Product'}
                      </Link>
                    </th>
                    <td className="px-3 py-2 text-right tabular-nums">{l.qty}</td>
                    <td className="px-3 py-2 text-right">
                      {l.unit_cost_minor !== undefined ? <Money minor={l.unit_cost_minor} currency={e.currency} fraction="auto" /> : <span className="text-fg-faint">not known</span>}
                    </td>
                    <td className="px-3 py-2 text-right">
                      <Money minor={l.line_total_minor} currency={e.currency} fraction="auto" />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}
      <p className="text-xs text-fg-subtle">
        Costed <DateTime value={e.updated_at} format="relative" />.
      </p>
    </div>
  )
}

function SourceRow({ label, source }: { label: string; source: { label: string; detail: string; estimate: boolean } }) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-1 px-3 py-2">
      <dt className="text-fg-muted">{label}</dt>
      <dd className="max-w-[70%] text-right">
        <span className="inline-flex items-center gap-1.5 font-medium text-fg">
          {source.label}
          {source.estimate ? <Badge tone="degraded">estimate</Badge> : null}
        </span>
        <span className="block text-xs text-fg-subtle">{source.detail}</span>
      </dd>
    </div>
  )
}

/** The order's milestones; the end is delivered, refused / returned or cancelled. */
function Timeline({ t }: { t: OrderTimeline }) {
  const steps: { label: string; at: string | null; tone?: 'down' }[] = [
    { label: 'Created', at: t.created_at },
    { label: 'Placed', at: t.placed_at },
    { label: 'Cleared for dispatch', at: t.verified_at },
    { label: 'Handed to the courier', at: t.dispatched_at },
  ]
  if (t.cancelled_at) steps.push({ label: 'Cancelled', at: t.cancelled_at, tone: 'down' })
  else if (t.failed_at) steps.push({ label: 'Refused or returned', at: t.failed_at, tone: 'down' })
  else steps.push({ label: 'Delivered', at: t.delivered_at })
  return (
    <ol className="flex flex-col">
      {steps.map((s, i) => {
        const done = Boolean(s.at)
        return (
          <li key={s.label} className="relative grid grid-cols-[1.25rem_minmax(0,1fr)_auto] items-start gap-x-3 pb-3 last:pb-0">
            {i < steps.length - 1 ? <span className="absolute left-[9px] top-4 h-[calc(100%-0.75rem)] w-px bg-line" aria-hidden="true" /> : null}
            <span
              className={cn(
                'relative mt-1 size-[11px] rounded-full border-2',
                done ? (s.tone === 'down' ? 'border-down bg-down' : 'border-[var(--area-mark)] bg-[var(--area-mark)]') : 'border-line-strong bg-surface',
              )}
              aria-hidden="true"
            />
            <span className={cn('text-sm', done ? 'text-fg' : 'text-fg-subtle')}>{s.label}</span>
            <span className="text-right text-sm text-fg-muted">{s.at ? <DateTime value={s.at} /> : <TimelinePending />}</span>
          </li>
        )
      })}
    </ol>
  )
}

function TimelinePending(): ReactNode {
  return <span className="text-fg-faint">not yet</span>
}
