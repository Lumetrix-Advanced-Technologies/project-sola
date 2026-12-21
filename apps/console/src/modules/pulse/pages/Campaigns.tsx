import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { ArrowDown, ArrowUp, ChevronsUpDown, Receipt } from 'lucide-react'
import type { CampaignRow, Campaigns as CampaignsData } from '@owletly/sdk/modules/pulse'
import { Badge, Drawer, EmptyState, KeyValue, Money, Skeleton, cn } from '@owletly/ui'
import { PulsePage } from '../components/PulsePage'
import { DailyChart, InlineBar } from '../components/charts'
import { bpPct, count, money, moneyCompact, ratio } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { useCampaign, useCampaigns } from '../lib/queries'
import { rangeLabel, rangeSearch, useRange, type DayRange } from '../lib/range'

type SortKey = 'name' | 'spend' | 'conversations' | 'orders' | 'delivered' | 'roas' | 'true_roas' | 'cpa' | 'profit'
interface Sort {
  key: SortKey
  dir: 'asc' | 'desc'
}

const SORT_VALUE: Record<SortKey, (r: CampaignRow) => number | string> = {
  name: (r) => r.name.toLowerCase(),
  spend: (r) => r.spend_minor,
  conversations: (r) => r.conversations,
  orders: (r) => r.orders,
  delivered: (r) => r.delivered,
  roas: (r) => r.roas,
  true_roas: (r) => r.true_roas,
  cpa: (r) => r.true_cpa_minor,
  profit: (r) => r.net_profit_minor ?? 0,
}

export function Component() {
  const range = useRange()
  const q = useCampaigns(range.range)
  const { campaignId } = useParams()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const open = (id: string | null) => navigate(`/pulse/campaigns${id ? `/${id}` : ''}${rangeSearch(params)}`)

  return (
    <PulsePage
      title="Campaigns"
      description="What each Meta campaign spent, what it claims, and what was actually delivered and kept."
      range={range}
    >
      {q.isPending ? (
        <Skeleton className="h-80" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="Campaigns did not load" onRetry={() => q.refetch()} />
      ) : (
        <CampaignTable data={q.data} dim={q.isPlaceholderData} onOpen={(id) => open(id)} selectedId={campaignId} />
      )}
      {campaignId ? <CampaignDrawer id={campaignId} range={range.range} onClose={() => open(null)} /> : null}
    </PulsePage>
  )
}

function CampaignTable({ data, dim, onOpen, selectedId }: { data: CampaignsData; dim: boolean; onOpen: (id: string) => void; selectedId?: string }) {
  const [sort, setSort] = useState<Sort>({ key: 'spend', dir: 'desc' })
  const cur = data.currency
  const profitOn = data.profit_enabled
  const rows = useMemo(() => {
    const f = SORT_VALUE[sort.key]
    const s = sort.dir === 'asc' ? 1 : -1
    return [...data.data].sort((a, b) => {
      const va = f(a)
      const vb = f(b)
      return (typeof va === 'string' ? va.localeCompare(vb as string) : (va as number) - (vb as number)) * s
    })
  }, [data.data, sort])
  const roasMax = Math.max(1, ...data.data.map((r) => Math.max(r.roas, r.true_roas)))

  if (data.data.length === 0) {
    return (
      <div className="rounded-lg border border-line bg-surface">
        <EmptyState
          title="No campaign spent money in these days"
          description="Campaigns appear once Meta ad spend syncs for a connected ad account. Organic orders are counted in the funnel and channel views."
        />
        <OrganicNote data={data} />
      </div>
    )
  }

  const head = (key: SortKey, label: ReactNode, align: 'left' | 'right' = 'right', className?: string) => {
    const active = sort.key === key
    return (
      <th scope="col" aria-sort={active ? (sort.dir === 'asc' ? 'ascending' : 'descending') : undefined} className={cn('h-10 whitespace-nowrap px-3 font-medium text-fg-subtle', align === 'right' ? 'text-right' : 'text-left', className)}>
        <button
          type="button"
          onClick={() => setSort((s) => (s.key === key ? { key, dir: s.dir === 'asc' ? 'desc' : 'asc' } : { key, dir: key === 'name' ? 'asc' : 'desc' }))}
          className={cn('group -mx-1 inline-flex items-center gap-1 rounded-sm px-1 text-xs outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]', align === 'right' && 'flex-row-reverse', active && 'text-fg')}
        >
          {label}
          {active ? sort.dir === 'asc' ? <ArrowUp className="size-3" aria-hidden="true" /> : <ArrowDown className="size-3" aria-hidden="true" /> : <ChevronsUpDown className="size-3 opacity-0 group-hover:opacity-60" aria-hidden="true" />}
        </button>
      </th>
    )
  }

  return (
    <div className={cn('flex flex-col gap-3 transition-opacity', dim && 'opacity-55')}>
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <div className="owletly-scroll relative overflow-x-auto">
          <table className="w-full min-w-[960px] border-collapse text-sm">
            <caption className="sr-only">Campaigns, {rangeLabel(data.range)}. Select a campaign for its ads and daily spend.</caption>
            <thead>
              <tr className="border-b border-line bg-surface-2/60">
                {head('name', 'Campaign', 'left', 'sticky left-0 z-[1] bg-surface-2 pl-4')}
                {head('spend', 'Spend')}
                {head('conversations', 'Conversations')}
                {head('orders', 'Orders')}
                {head('delivered', 'Delivered')}
                {head('true_roas', 'ROAS → true ROAS', 'left', 'min-w-[200px]')}
                {head('cpa', 'Cost per order')}
                {profitOn ? head('profit', 'Net profit', 'right', 'pr-4') : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr
                  key={r.id}
                  tabIndex={0}
                  data-selected={selectedId === r.id || undefined}
                  onClick={() => onOpen(r.id)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      onOpen(r.id)
                    }
                  }}
                  aria-label={`${r.name}: open details`}
                  className="group cursor-pointer border-b border-line outline-none transition-colors last:border-0 hover:bg-surface-2/70 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--area-ink)] data-[selected]:bg-product-soft"
                >
                  <td className="sticky left-0 z-[1] max-w-[280px] bg-surface py-2.5 pl-4 pr-3 group-hover:bg-surface-2 group-focus-visible:bg-surface-2 group-data-[selected]:bg-[color-mix(in_oklab,var(--color-surface)_88%,var(--color-product))]">
                    <span className="block truncate font-medium text-fg" title={r.name}>
                      {r.name}
                    </span>
                    <span className="mt-0.5 flex items-center gap-1.5 text-xs text-fg-subtle">
                      <CampaignStatus status={r.status} />
                      <span className="truncate">{objectiveLabel(r.objective)}</span>
                    </span>
                  </td>
                  <td className="px-3 py-2.5 text-right">
                    <Money minor={r.spend_minor} currency={cur} fraction="auto" />
                  </td>
                  <td className="px-3 py-2.5 text-right tabular-nums">
                    {count(r.conversations)}
                    <span className="block text-xs text-fg-subtle">{count(r.messages)} by Meta</span>
                  </td>
                  <td className="px-3 py-2.5 text-right tabular-nums">
                    {count(r.orders)}
                    {r.cancelled ? <span className="block text-xs text-fg-subtle">{r.cancelled} cancelled</span> : null}
                  </td>
                  <td className="px-3 py-2.5 text-right tabular-nums">
                    {count(r.delivered)}
                    <span className="block text-xs text-fg-subtle">{outcomeNote(r)}</span>
                  </td>
                  <td className="px-3 py-2.5">
                    <RoasPair row={r} max={roasMax} />
                  </td>
                  <td className="px-3 py-2.5 text-right tabular-nums">
                    {r.orders ? <Money minor={r.cpa_minor} currency={cur} fraction="auto" /> : '—'}
                    <span className="block text-xs text-fg-subtle">{r.delivered ? `${money(r.true_cpa_minor, cur)} per delivered` : 'none delivered yet'}</span>
                  </td>
                  {profitOn ? (
                    <td className="py-2.5 pl-3 pr-4 text-right">
                      <Money minor={r.net_profit_minor ?? 0} currency={cur} fraction="auto" className={cn('font-medium', (r.net_profit_minor ?? 0) < 0 && 'text-down')} />
                      {r.margin_bp !== undefined ? <span className="block text-xs text-fg-subtle">{bpPct(r.margin_bp)} margin</span> : null}
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
            <tfoot>
              <SummaryRow label="All campaigns" row={data.totals} cur={cur} profitOn={profitOn} max={roasMax} strong />
              <OrganicRow data={data} profitOn={profitOn} />
            </tfoot>
          </table>
        </div>
      </div>
      <OrganicNote data={data} />
    </div>
  )
}

function SummaryRow({ label, row, cur, profitOn, max, strong }: { label: string; row: CampaignRow; cur: string; profitOn: boolean; max: number; strong?: boolean }) {
  return (
    <tr className={cn('border-t border-line-strong bg-surface-2/50', strong && 'font-medium')}>
      <th scope="row" className="sticky left-0 z-[1] bg-surface-2 py-2.5 pl-4 pr-3 text-left font-medium text-fg">
        {label}
      </th>
      <td className="px-3 py-2.5 text-right">
        <Money minor={row.spend_minor} currency={cur} fraction="auto" />
      </td>
      <td className="px-3 py-2.5 text-right tabular-nums">{count(row.conversations)}</td>
      <td className="px-3 py-2.5 text-right tabular-nums">{count(row.orders)}</td>
      <td className="px-3 py-2.5 text-right tabular-nums">
        {count(row.delivered)}
        <span className="block text-xs font-normal text-fg-subtle">{outcomeNote(row)}</span>
      </td>
      <td className="px-3 py-2.5">
        <RoasPair row={row} max={max} />
      </td>
      <td className="px-3 py-2.5 text-right tabular-nums">{row.orders ? <Money minor={row.cpa_minor} currency={cur} fraction="auto" /> : '—'}</td>
      {profitOn ? (
        <td className="py-2.5 pl-3 pr-4 text-right">
          <Money minor={row.net_profit_minor ?? 0} currency={cur} fraction="auto" className={cn((row.net_profit_minor ?? 0) < 0 && 'text-down')} />
        </td>
      ) : null}
    </tr>
  )
}

function OrganicRow({ data, profitOn }: { data: CampaignsData; profitOn: boolean }) {
  const o = data.organic
  return (
    <tr className="border-t border-line text-fg-muted">
      <th scope="row" className="sticky left-0 z-[1] bg-surface py-2.5 pl-4 pr-3 text-left font-normal">
        Organic orders
        <span className="block text-xs text-fg-subtle">no ad claimed them</span>
      </th>
      <td className="px-3 py-2.5 text-right text-fg-faint">—</td>
      <td className="px-3 py-2.5 text-right text-fg-faint">—</td>
      <td className="px-3 py-2.5 text-right tabular-nums">{count(o.orders)}</td>
      <td className="px-3 py-2.5 text-right tabular-nums">
        {count(o.delivered)}
        <span className="block text-xs text-fg-subtle">{[o.refused ? `${o.refused} refused` : '', o.in_flight ? `${o.in_flight} on the way` : ''].filter(Boolean).join(', ') || ' '}</span>
      </td>
      <td className="px-3 py-2.5 text-xs text-fg-subtle">{bpPct(o.delivery_rate_bp, 0)} delivery rate</td>
      <td className="px-3 py-2.5 text-right text-fg-faint">—</td>
      {profitOn ? (
        <td className="py-2.5 pl-3 pr-4 text-right">
          <Money minor={o.net_profit_minor ?? 0} currency={data.currency} fraction="auto" />
        </td>
      ) : null}
    </tr>
  )
}

function OrganicNote({ data }: { data: CampaignsData }) {
  const notes: string[] = []
  if (data.unmatched_orders > 0)
    notes.push(`${data.unmatched_orders} ${data.unmatched_orders === 1 ? 'order cites an ad' : 'orders cite ads'} that has not synced from Meta yet; ${data.unmatched_orders === 1 ? 'it joins' : 'they join'} the campaign after the next sync.`)
  const unalloc = data.totals.unallocated_spend_minor
  if (unalloc > 0) notes.push(`${money(unalloc, data.currency)} of spend fell on days when the campaign brought no order. It still counts against profit.`)
  notes.push('Orders are counted by the day they were placed, so delivered and refused figures keep filling in as parcels arrive.')
  return (
    <ul className="flex flex-col gap-1 px-1 text-sm text-fg-muted">
      {notes.map((n) => (
        <li key={n}>{n}</li>
      ))}
    </ul>
  )
}

function outcomeNote(r: Pick<CampaignRow, 'refused' | 'in_flight'>): string {
  const parts = [r.refused ? `${r.refused} refused` : '', r.in_flight ? `${r.in_flight} on the way` : ''].filter(Boolean)
  return parts.join(', ') || ' '
}

/** Claimed ROAS (faint) above true ROAS (accent): the gap is the refusals and parcels still on the way. */
function RoasPair({ row, max }: { row: CampaignRow; max: number }) {
  if (!row.spend_minor) return <span className="text-xs text-fg-subtle">No spend</span>
  return (
    <span className="grid grid-cols-[minmax(0,1fr)_3rem] items-center gap-x-2 gap-y-1" role="img" aria-label={`ROAS ${ratio(row.roas)}, true ROAS ${ratio(row.true_roas)}`}>
      <InlineBar value={row.roas} max={max} color="var(--color-fg-faint)" />
      <span className="text-right text-xs tabular-nums text-fg-muted">{ratio(row.roas)}</span>
      <InlineBar value={row.true_roas} max={max} />
      <span className="text-right text-xs font-semibold tabular-nums text-fg">{ratio(row.true_roas)}</span>
    </span>
  )
}

function CampaignStatus({ status }: { status: string }) {
  if (status === 'active') return <Badge tone="ok">Active</Badge>
  if (status === 'paused') return <Badge tone="neutral">Paused</Badge>
  if (status === 'archived') return <Badge tone="neutral">Archived</Badge>
  return <Badge tone="neutral">{status || 'Unknown'}</Badge>
}

function objectiveLabel(o: string): string {
  const map: Record<string, string> = {
    MESSAGES: 'Messages',
    OUTCOME_ENGAGEMENT: 'Engagement',
    OUTCOME_SALES: 'Sales',
    OUTCOME_TRAFFIC: 'Traffic',
    OUTCOME_LEADS: 'Leads',
    OUTCOME_AWARENESS: 'Awareness',
  }
  return map[o] ?? o.replace(/^OUTCOME_/, '').replace(/_/g, ' ').toLowerCase().replace(/^./, (s) => s.toUpperCase())
}

function CampaignDrawer({ id, range, onClose }: { id: string; range: DayRange; onClose: () => void }) {
  const q = useCampaign(id, range)
  const [params] = useSearchParams()
  const c = q.data?.campaign
  const cur = q.data?.currency ?? 'BDT'
  return (
    <Drawer
      open
      onClose={onClose}
      width={640}
      title={c?.name ?? 'Campaign'}
      description={c ? `${objectiveLabel(c.objective)} campaign, Meta id ${c.external_id}. ${rangeLabel(range)}.` : rangeLabel(range)}
      footer={
        c ? (
          <Link
            to={`/pulse/orders?campaign_id=${encodeURIComponent(c.id)}${rangeSearch(params).replace('?', '&')}`}
            className="inline-flex items-center gap-1.5 text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline"
          >
            <Receipt className="size-4" aria-hidden="true" />
            Profit of each order from this campaign
          </Link>
        ) : null
      }
    >
      <div className="p-5">
        {q.isPending ? (
          <div className="flex flex-col gap-3">
            <Skeleton className="h-24" />
            <Skeleton className="h-48" />
          </div>
        ) : q.isError ? (
          <ProblemNotice error={q.error} onRetry={() => q.refetch()} />
        ) : c ? (
          <div className={cn('flex flex-col gap-6', q.isPlaceholderData && 'opacity-55')}>
            <KeyValue
              columns={2}
              items={[
                { label: 'Spend', value: <Money minor={c.spend_minor} currency={cur} fraction="auto" /> },
                { label: 'Impressions', value: count(c.impressions) },
                { label: 'Link clicks', value: count(c.clicks) },
                { label: 'Conversations', value: `${count(c.conversations)} (${count(c.messages)} by Meta)` },
                { label: 'Orders', value: `${count(c.orders)}, ${count(c.delivered)} delivered` },
                { label: 'Delivery rate', value: bpPct(c.delivery_rate_bp, 0) },
                { label: 'ROAS', value: `${ratio(c.roas)} claimed, ${ratio(c.true_roas)} true` },
                { label: 'Booked revenue', value: <Money minor={c.revenue_booked_minor} currency={cur} fraction="auto" /> },
                { label: 'Delivered revenue', value: <Money minor={c.revenue_delivered_minor} currency={cur} fraction="auto" /> },
                ...(c.net_profit_minor !== undefined
                  ? [{ label: 'Net profit', value: <Money minor={c.net_profit_minor} currency={cur} fraction="auto" className={cn('font-semibold', c.net_profit_minor < 0 && 'text-down')} /> }]
                  : []),
              ]}
            />
            {c.unallocated_spend_minor > 0 ? (
              <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
                {money(c.unallocated_spend_minor, cur)} of this campaign’s spend fell on days when it brought no live order. pulse still subtracts it from the campaign’s profit.
              </p>
            ) : null}
            <div>
              <h3 className="mb-2 text-sm font-medium text-fg">Spend by day</h3>
              <DailyChart
                days={q.data.daily.map((d) => d.date)}
                height={170}
                caption="Campaign spend and orders per day"
                summary={`Daily spend over ${q.data.daily.length} days, ${money(c.spend_minor, cur)} in total.`}
                format={(v) => money(v, cur)}
                formatAxis={(v) => moneyCompact(v, cur)}
                series={[{ key: 'spend', label: 'Spend', kind: 'column', color: 'var(--area-mark)', values: q.data.daily.map((d) => d.spend_minor) }]}
                tableExtra={[{ label: 'Orders', values: q.data.daily.map((d) => d.orders) }]}
              />
            </div>
            <div>
              <h3 className="mb-2 text-sm font-medium text-fg">Ads</h3>
              {q.data.ads.length === 0 ? (
                <p className="text-sm text-fg-muted">No ad of this campaign spent money in these days.</p>
              ) : (
                <div className="owletly-scroll relative overflow-x-auto rounded-md border border-line">
                  <table className="w-full min-w-[480px] text-sm">
                    <caption className="sr-only">Ads of {c.name}</caption>
                    <thead className="bg-surface-2/60 text-xs text-fg-subtle">
                      <tr>
                        <th scope="col" className="px-3 py-2 text-left font-medium">
                          Ad
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Spend
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Clicks
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Chats
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Orders
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Delivered
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {q.data.ads.map((a) => (
                        <tr key={a.id} className="border-t border-line">
                          <th scope="row" className="max-w-[200px] px-3 py-2 text-left font-normal">
                            <span className="block truncate text-fg" title={a.name}>
                              {a.name}
                            </span>
                            <span className="block truncate text-xs text-fg-subtle">{a.external_id}</span>
                          </th>
                          <td className="px-3 py-2 text-right">
                            <Money minor={a.spend_minor} currency={cur} fraction="auto" />
                          </td>
                          <td className="px-3 py-2 text-right tabular-nums">{count(a.clicks)}</td>
                          <td className="px-3 py-2 text-right tabular-nums">{count(a.messages)}</td>
                          <td className="px-3 py-2 text-right tabular-nums">{count(a.orders)}</td>
                          <td className="px-3 py-2 text-right tabular-nums">{count(a.delivered)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              <p className="mt-2 text-xs text-fg-subtle">Ad cost is shared between a campaign’s orders by day, so profit is shown per campaign, not per ad.</p>
            </div>
          </div>
        ) : null}
      </div>
    </Drawer>
  )
}
