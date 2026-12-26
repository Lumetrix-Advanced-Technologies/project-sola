import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { ArrowRight, CircleCheck } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { type SalesStats } from '@owletly/sdk/modules/sales'
import { type Stats as ShieldStats } from '@owletly/sdk/modules/shield'
import { type Overview as CloserOverview } from '@owletly/sdk/modules/closer'
import { type Product, type Quant, type ReorderRule } from '@owletly/sdk/modules/stock'
import { type Overview as PulseOverview } from '@owletly/sdk/modules/pulse'
import {
  Money,
  ORDER_STATUS,
  ProductMark,
  markColor,
  Skeleton,
  Sparkline,
  cn,
  formatMoneyCompact,
  formatPercent,
  type OrderStatus,
  type ProductId,
} from '@owletly/ui'
import { InlineBar } from '../../modules/pulse/components/charts'
import { bpPct, change, channelLabel, count, ratio } from '../../modules/pulse/lib/labels'
import { shortDay } from '../../modules/pulse/lib/range'
import { OtherCurrencies } from '../../modules/sales/components/OtherCurrencies'
import { channelsInAnyCurrency, ordersInAnyCurrency, valueByCurrency, type CurrencyAmount } from '../../modules/sales/lib/stats'

export const NUMBER_WORDS = ['Nothing', 'One thing', 'Two things', 'Three things', 'Four things', 'Five things', 'Six things', 'Seven things', 'Eight things', 'Nine things']

/** Always in the currency the figure came with (no BDT default: an AUD workspace's money is never shown as ৳). */
const money = (minor: number, cur: string) => formatMoneyCompact(minor, { currency: cur })

const LOW_STOCK_DEFAULT = 5

interface LowStockItem {
  product: Pick<Product, 'id' | 'name' | 'sku'>
  available: number
  threshold: number
  out: boolean
}

export function summariseStock(quants: Quant[], rules: ReorderRule[], products: Product[]) {
  const qty = (s: string) => Number(s) || 0
  const ruleMin = new Map<string, number>()
  for (const r of rules) if (r.active) ruleMin.set(`${r.product_id}:${r.warehouse_id}`, qty(r.min_qty))
  const cells = new Map<string, Map<string, number>>()
  const names = new Map<string, { name: string; sku: string }>()
  for (const q of quants) {
    const by = cells.get(q.product_id) ?? new Map<string, number>()
    const wid = q.warehouse_id ?? 'none'
    by.set(wid, (by.get(wid) ?? 0) + qty(q.available_qty))
    cells.set(q.product_id, by)
    names.set(q.product_id, { name: q.product_name, sku: q.sku })
  }
  for (const r of rules) {
    if (!r.active) continue
    const by = cells.get(r.product_id) ?? new Map<string, number>()
    if (!by.has(r.warehouse_id)) by.set(r.warehouse_id, 0)
    cells.set(r.product_id, by)
  }
  const leaves = products.filter((p) => p.type === 'stockable' && p.variant_count === 0 && !p.archived_at)
  const byId = new Map(products.map((p) => [p.id, p]))
  for (const p of leaves) if (!cells.has(p.id)) cells.set(p.id, new Map())
  const items: LowStockItem[] = []
  for (const [pid, by] of cells) {
    const p = byId.get(pid)
    if (p && (p.archived_at || p.type !== 'stockable')) continue
    let total = 0
    let worst: { available: number; threshold: number } | null = null
    for (const [wid, available] of by) {
      total += available
      const threshold = ruleMin.get(`${pid}:${wid}`) ?? LOW_STOCK_DEFAULT
      if (available < threshold && (!worst || available - threshold < worst.available - worst.threshold)) worst = { available, threshold }
    }
    const out = total <= 0
    if (!out && !worst) continue
    const n = names.get(pid)
    items.push({
      product: { id: pid, name: p?.name ?? n?.name ?? 'Product', sku: p?.sku ?? n?.sku ?? '' },
      available: out ? 0 : worst!.available,
      threshold: worst?.threshold ?? LOW_STOCK_DEFAULT,
      out,
    })
  }
  items.sort((a, b) => Number(b.out) - Number(a.out) || a.available - a.threshold - (b.available - b.threshold))
  return { items, out: items.filter((i) => i.out).length, low: items.filter((i) => !i.out).length }
}

type Severity = 'now' | 'today' | 'soon'

export interface Item {
  key: string
  product: ProductId
  severity: Severity
  count: number | string
  text: string
  to: string
  action: string
  /** Any of these lets the person act on it; without one it is shown as the team's, not theirs. */
  perm?: string[]
}

export const SEVERITY_RANK: Record<Severity, number> = { now: 0, today: 1, soon: 2 }

export function openCount(s: SalesStats | undefined, status: OrderStatus): number {
  return s?.open_by_status.find((x) => x.status === status)?.count ?? 0
}

/**
 * A product colour as a mark, theme aware: the master on light, the measured on-dark variant on ink (brand §4.3), so
 * every dot and bar keeps 3:1 against the surface.
 */
function mark(product: ProductId): string {
  return markColor(product)
}

/** The product's owl dot (the owl face in the product colour) beside its name. */
export function ProductDot({ product }: { product: ProductId }) {
  return <ProductMark product={product} size={12} decorative className="self-center" />
}

// ── the week in money ──────────────────────────────────────────────────────────────────────────

type Q<T> = { data?: T; isPending: boolean; isError: boolean; error: ProblemError | null; refetch: () => unknown }

/** What the week card shows: nothing, a skeleton, pulse's profit (with sales' channel mix) or the sales view. */
type WeekView = 'none' | 'loading' | 'profit' | 'sales'

export function weekView(pulseQ: Q<PulseOverview>, canPulse: boolean, canSales: boolean): WeekView {
  if (!canPulse && !canSales) return 'none'
  if (canPulse && pulseQ.isPending) return 'loading'
  if (canPulse && pulseQ.data?.totals.profit) return 'profit'
  return 'sales'
}

/** The rows of the week's channel mix (sales, last 7 days, every currency). */
function channelMixRows(s: SalesStats) {
  return channelsInAnyCurrency(s.last_7_days, s.currency).slice(0, 5)
}

/**
 * The currencies of the sales money on the page, for the footer: the workspace's, and each other currency an order
 * the cards show was placed in (Orders today, the channel mix or the sales view of the week; BUG-1025).
 */
export function salesCurrenciesShown(s: SalesStats | undefined, week: WeekView): string[] {
  if (!s) return []
  const shown = [s.currency]
  if (ordersInAnyCurrency(s.today) > 0) shown.push(...valueByCurrency(s.today, s.currency).map((a) => a.currency))
  if (week === 'profit') shown.push(...channelMixRows(s).flatMap((r) => r.value.map((a) => a.currency)))
  if (week === 'sales') shown.push(...(s.last_7_days.other_currencies ?? []).map((o) => o.currency))
  return shown
}

export function WeekInMoney({ pulseQ, salesQ, canPulse, canSales }: { pulseQ: Q<PulseOverview>; salesQ: Q<SalesStats>; canPulse: boolean; canSales: boolean }) {
  const d = pulseQ.data
  const p = d?.totals.profit
  const view = weekView(pulseQ, canPulse, canSales)
  if (view === 'none') return null
  if (view === 'loading') {
    return (
      <section className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-5" aria-busy="true" aria-label="Loading the week's money">
        <Skeleton className="h-4 w-40" />
        <Skeleton className="h-12 w-56" />
        <Skeleton className="h-16" />
      </section>
    )
  }
  if (view === 'profit' && d && p) {
    const pp = d.previous_totals.profit
    const delta = pp ? change(p.net_profit_minor, pp.net_profit_minor) : undefined
    const series = d.series.map((x) => x.profit?.net_profit_minor ?? 0)
    const labels = d.series.map((x) => shortDay(x.date))
    return (
      <section aria-labelledby="week-h" className="flex min-w-0 flex-col gap-4 rounded-xl border border-line bg-surface p-5">
        <header className="flex items-baseline justify-between gap-4">
          <h2 id="week-h" className="font-display text-lg font-medium text-fg">
            The last 7 days
          </h2>
          <Link to={`/pulse?from=${d.range.from}&to=${d.range.to}`} className="inline-flex items-center gap-1 text-sm font-medium text-fg-muted underline-offset-4 hover:text-fg hover:underline">
            Open profit <ArrowRight className="size-3.5" aria-hidden="true" />
          </Link>
        </header>
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <p className="text-sm text-fg-muted">Net realised profit</p>
            <p className={cn('font-display text-[40px] font-semibold leading-[1.1] tracking-[-0.025em]', p.net_profit_minor < 0 ? 'text-down' : 'text-fg')}>
              <Money minor={p.net_profit_minor} currency={d.currency} fraction="auto" tabular={false} />
            </p>
            <p className="mt-1 text-sm text-fg-muted">
              {delta !== undefined ? (
                <span className={cn('font-medium', delta >= 0 ? 'text-ok' : 'text-down')}>
                  {delta >= 0 ? 'Up' : 'Down'} {formatPercent(Math.abs(delta), 0)}
                </span>
              ) : (
                'No earlier week to compare'
              )}
              {delta !== undefined ? ` on the week before (${money(pp!.net_profit_minor, d.currency)}).` : '.'}
            </p>
          </div>
          {series.some((v) => v !== 0) ? (
            <div>
              <Sparkline data={series} labels={labels} width={160} height={48} format={(v) => money(v, d.currency)} />
            </div>
          ) : null}
        </div>
        <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line">
          <MoneyFact label="Delivered revenue" value={money(p.net_revenue_minor, d.currency)} note="ex VAT, delivered parcels only" />
          <MoneyFact label="Ad spend" value={money(d.totals.ad_spend_minor, d.currency)} note={d.totals.ad_spend_minor ? `${ratio(p.roas)} return on ads` : 'no Meta spend'} />
          <MoneyFact label="Orders placed" value={count(d.totals.orders)} note={`${money(d.totals.gmv_minor, d.currency)} placed value`} />
          <MoneyFact label="Delivered" value={count(d.totals.delivered)} note={d.totals.refused ? `${d.totals.refused} refused (${bpPct(d.totals.rto_rate_bp, 0)})` : 'none refused'} />
        </dl>
        <ChannelMix stats={salesQ.data} />
        <p className="mt-auto text-xs text-fg-subtle">Revenue counts only when the parcel is delivered. Placed is not collected.</p>
      </section>
    )
  }
  // pulse off, its profit flag off, or it failed: the sales view of the week
  const w = salesQ.data?.last_7_days
  return (
    <section aria-labelledby="week-h" className="flex min-w-0 flex-col gap-4 rounded-xl border border-line bg-surface p-5">
      <h2 id="week-h" className="font-display text-lg font-medium text-fg">
        The last 7 days
      </h2>
      {canPulse && pulseQ.isError ? <p className="text-sm text-fg-muted">Profit figures did not load; showing sales instead.</p> : null}
      {salesQ.isPending ? (
        <Skeleton className="h-24" />
      ) : w ? (
        <>
          <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line">
            <MoneyFact label="Placed value" value={money(w.gmv_minor, salesQ.data!.currency)} note={`${count(w.orders)} orders`} />
            <MoneyFact label="Delivered value" value={money(w.delivered_gmv_minor, salesQ.data!.currency)} note={`${count(w.delivered)} parcels`} />
            <MoneyFact label="Average order" value={money(w.aov_minor, salesQ.data!.currency)} />
            <MoneyFact label="Delivery rate" value={w.delivery_rate === null ? '—' : formatPercent(w.delivery_rate, 0)} note="of finished parcels" />
          </dl>
          {/* the figures above are the workspace currency's; orders in another are named, never added in (BUG-1025) */}
          {w.other_currencies?.length ? (
            <p className="text-xs text-fg-subtle">
              <OtherCurrencies rows={w.other_currencies} currency={salesQ.data!.currency} />
            </p>
          ) : null}
        </>
      ) : (
        <p className="text-sm text-fg-muted">Sales figures did not load.</p>
      )}
    </section>
  )
}

/** Amounts in different currencies, side by side and never added: "A$120 and US$35". */
function amounts(value: readonly CurrencyAmount[]): string {
  return value.map((a) => money(a.minor, a.currency)).join(' and ')
}

/**
 * Where the week's orders were placed (sales, last 7 days): every currency's orders, counted together per channel,
 * their value per currency (BUG-1025: a USD marketplace channel in an AUD shop vanished from the mix).
 */
function ChannelMix({ stats }: { stats: SalesStats | undefined }) {
  const rows = stats ? channelMixRows(stats) : []
  if (!stats || rows.length === 0) return null
  const max = Math.max(1, ...rows.map((r) => r.orders))
  return (
    <div>
      <h3 className="mb-2 text-sm font-medium text-fg">Where the week’s orders came from</h3>
      <ul className="flex flex-col gap-1.5">
        {rows.map((r) => (
          <li key={r.channel} className="grid grid-cols-[6.5rem_minmax(0,1fr)_auto] items-center gap-3 text-xs">
            <span className="truncate text-fg-muted">{channelLabel(r.channel)}</span>
            <InlineBar value={r.orders} max={max} color={mark('pulse')} label={`${r.orders} orders`} />
            <span className="text-right tabular-nums text-fg-muted">
              <span className="font-medium text-fg">{r.orders}</span> orders, {amounts(r.value)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

function MoneyFact({ label, value, note }: { label: string; value: ReactNode; note?: string }) {
  return (
    <div className="bg-surface px-3.5 py-3">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="mt-0.5 text-lg font-semibold tabular-nums text-fg">{value}</dd>
      {note ? <dd className="text-xs text-fg-muted">{note}</dd> : null}
    </div>
  )
}

// ── product cards ──────────────────────────────────────────────────────────────────────────────

function ProductCard({ product, title, to, linkLabel, children, q }: { product: ProductId; title: string; to: string; linkLabel: string; children: ReactNode; q: Q<unknown> }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col rounded-xl border border-line bg-surface">
      <header className="flex items-center justify-between gap-3 px-4 pb-2 pt-3.5">
        <h3 className="inline-flex items-center gap-2 text-sm font-medium text-fg">
          <ProductDot product={product} />
          {title}
        </h3>
        <Link to={to} className="inline-flex items-center gap-1 rounded-sm text-xs font-medium text-fg-muted underline-offset-4 outline-none hover:text-fg hover:underline focus-visible:ring-2 focus-visible:ring-focus">
          {linkLabel}
          <ArrowRight className="size-3" aria-hidden="true" />
        </Link>
      </header>
      <div className="flex-1 px-4 pb-4">
        {q.isPending ? (
          <div className="flex flex-col gap-2 pt-1">
            <Skeleton className="h-8 w-24" />
            <Skeleton className="h-4" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        ) : q.isError ? (
          <p className="pt-1 text-sm text-fg-muted">
            Did not load{q.error?.status ? ` (HTTP ${q.error.status})` : ''}.{' '}
            <button type="button" onClick={() => q.refetch()} className="font-medium text-fg underline underline-offset-4">
              Try again
            </button>
          </p>
        ) : (
          children
        )}
      </div>
    </section>
  )
}

function BigNumber({ value, label }: { value: ReactNode; label: string }) {
  return (
    <p className="flex items-baseline gap-2">
      <span className="font-display text-[28px] font-semibold leading-8 tracking-[-0.02em] tabular-nums text-fg">{value}</span>
      <span className="text-sm text-fg-muted">{label}</span>
    </p>
  )
}

/**
 * Today's orders in every currency (BUG-1025: the stats count each window in the workspace's currency, so an AUD shop
 * whose only orders were USD marketplace ones read "0 orders so far"): the count adds them up, the value is named per
 * currency, and "most on" is the channel with the most orders of any currency.
 */
export function TodayCard({ q }: { q: Q<SalesStats> }) {
  const s = q.data
  const t = s?.today
  const orders = t ? ordersInAnyCurrency(t) : 0
  const top = s && t ? channelsInAnyCurrency(t, s.currency)[0] : undefined
  const inProgress: OrderStatus[] = ['pending_verification', 'voice_confirming', 'advance_required', 'ready_for_dispatch', 'dispatched']
  const rows = inProgress.map((st) => ({ st, n: openCount(s, st) })).filter((r) => r.n > 0)
  const max = Math.max(1, ...rows.map((r) => r.n))
  return (
    <ProductCard product="closer" title="Orders today" to="/sales" linkLabel="Sales" q={q}>
      {s && t ? (
        <div className="flex flex-col gap-3">
          <div>
            <BigNumber value={count(orders)} label={orders === 1 ? 'order so far' : 'orders so far'} />
            <p className="text-xs text-fg-muted">
              {orders ? (
                <>
                  {valueByCurrency(t, s.currency).map((a, i) => (
                    <span key={a.currency}>
                      {i ? ' and ' : ''}
                      <Money minor={a.minor} currency={a.currency} fraction="auto" />
                    </span>
                  ))}{' '}
                  placed
                  {top ? `, most on ${channelLabel(top.channel)}` : ''}.
                </>
              ) : (
                `${count(ordersInAnyCurrency(s.last_7_days))} in the last 7 days.`
              )}
            </p>
          </div>
          {rows.length ? (
            <ul className="flex flex-col gap-1.5" aria-label="Orders in progress">
              {rows.map((r) => (
                <li key={r.st}>
                  <Link to={`/sales/orders?status=${r.st}`} className="grid grid-cols-[8.5rem_minmax(0,1fr)_2rem] items-center gap-2 rounded-sm text-xs text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
                    <span className="truncate">{ORDER_STATUS[r.st].label}</span>
                    <InlineBar value={r.n} max={max} color={mark('closer')} />
                    <span className="text-right font-medium tabular-nums text-fg">{r.n}</span>
                  </Link>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-fg-subtle">No order is in progress.</p>
          )}
        </div>
      ) : null}
    </ProductCard>
  )
}

export function InboxCard({ q }: { q: Q<CloserOverview> }) {
  const o = q.data
  const n = (k: string) => o?.counts[k] ?? 0
  const connected = o?.channel_accounts.filter((a) => a.status === 'connected').length ?? 0
  return (
    <ProductCard product="closer" title="Inbox" to="/closer" linkLabel="Open inbox" q={q}>
      {o ? (
        <div className="flex flex-col gap-3">
          <BigNumber value={count(n('open'))} label={n('open') === 1 ? 'open chat' : 'open chats'} />
          <dl className="grid grid-cols-3 gap-2 text-xs">
            <CountLink to="/closer?view=handoff" label="Need a person" value={n('handoff')} warn={n('handoff') > 0} />
            <CountLink to="/closer?view=unread" label="Unread" value={n('unread')} />
            <CountLink to="/closer?view=pending" label="Pending" value={n('pending')} />
          </dl>
          <p className="text-xs text-fg-subtle">
            {o.agent.autopilot_paused ? 'The AI agent is paused.' : o.agent.brain_degraded ? 'The AI agent is in safe mode.' : 'The AI agent is answering.'} {connected}{' '}
            {connected === 1 ? 'channel' : 'channels'} connected{o.integrations_mode === 'simulator' ? ' (simulator)' : ''}.
          </p>
        </div>
      ) : null}
    </ProductCard>
  )
}

function CountLink({ to, label, value, warn }: { to: string; label: string; value: number; warn?: boolean }) {
  return (
    <Link to={to} className="flex flex-col rounded-md border border-line px-2 py-1.5 outline-none transition-colors hover:border-line-strong focus-visible:ring-2 focus-visible:ring-focus">
      <dd className={cn('order-2 text-md font-semibold tabular-nums', warn ? 'text-down' : 'text-fg')}>{value}</dd>
      <dt className="order-1 truncate text-fg-subtle">{label}</dt>
    </Link>
  )
}

/** Whether the Order risk card shows a money amount: the savings estimate, under the call counts. */
export function shieldShowsSavings(s: ShieldStats): boolean {
  return (s.voice_calls.confirmed ?? 0) + (s.voice_calls.no_answer ?? 0) > 0 && s.savings_estimate_minor > 0
}

export function ShieldCard({ q }: { q: Q<ShieldStats> }) {
  const s = q.data
  const finished = s ? s.delivered + s.refused + s.returned : 0
  const confirmed = s?.voice_calls.confirmed ?? 0
  const noAnswer = s?.voice_calls.no_answer ?? 0
  return (
    <ProductCard product="shield" title="Order risk, 30 days" to="/shield" linkLabel="Order risk" q={q}>
      {s ? (
        <div className="flex flex-col gap-3">
          <BigNumber value={finished ? formatPercent(s.refusal_rate, 0) : '—'} label="refused or returned" />
          <p className="text-xs text-fg-muted">
            {finished ? `${s.refused + s.returned} of ${finished} finished parcels came back. ` : 'No parcel has finished yet. '}
            {count(s.assessed)} orders checked: {count(s.decisions.auto_approve ?? 0)} approved straight away, {count(s.decisions.voice_confirm ?? 0)} confirmed by call,{' '}
            {count(s.decisions.advance_fee ?? 0)} asked for an advance delivery charge.
          </p>
          {confirmed + noAnswer > 0 ? (
            <p className="text-xs text-fg-subtle">
              Calls: {confirmed} confirmed, {noAnswer} not answered.
              {shieldShowsSavings(s) ? (
                <>
                  {' '}
                  About <Money minor={s.savings_estimate_minor} currency={s.currency} fraction="auto" /> of return fees avoided.
                </>
              ) : null}
            </p>
          ) : null}
        </div>
      ) : null}
    </ProductCard>
  )
}

export function StockCard({ q }: { q: Q<ReturnType<typeof summariseStock>> }) {
  const s = q.data
  return (
    <ProductCard product="stock" title="Stock to watch" to="/stock/inventory?status=low" linkLabel="Inventory" q={q}>
      {s ? (
        s.items.length === 0 ? (
          <div className="flex items-start gap-2 pt-1 text-sm text-fg-muted">
            <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
            Every product is above its reorder level.
          </div>
        ) : (
          <div className="flex flex-col gap-3">
            <BigNumber value={count(s.out + s.low)} label={`${s.out ? `${s.out} out, ` : ''}${s.low} low`} />
            <ul className="flex flex-col gap-1.5 text-xs">
              {s.items.slice(0, 4).map((i) => (
                <li key={i.product.id} className="flex items-baseline justify-between gap-3">
                  <Link to={`/stock/products/${encodeURIComponent(i.product.id)}`} className="min-w-0 truncate text-fg underline-offset-4 hover:underline" title={i.product.name}>
                    {i.product.name}
                  </Link>
                  <span className={cn('shrink-0 tabular-nums', i.out ? 'font-medium text-down' : 'text-fg-muted')}>{i.out ? 'out' : `${i.available} left, reorder at ${i.threshold}`}</span>
                </li>
              ))}
            </ul>
          </div>
        )
      ) : null}
    </ProductCard>
  )
}
