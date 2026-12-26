import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { ArrowRight, CircleCheck, RotateCw, TriangleAlert } from 'lucide-react'
import { identity, identityKeys, type ProblemError, type Tenant } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys, type SalesStats } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type Stats as ShieldStats } from '@owletly/sdk/modules/shield'
import { closer, closerKeys, type Overview as CloserOverview } from '@owletly/sdk/modules/closer'
import { stock, stockKeys, type Product, type Quant, type ReorderRule } from '@owletly/sdk/modules/stock'
import { pulse, pulseKeys, type Alert, type Overview as PulseOverview } from '@owletly/sdk/modules/pulse'
import { tryOn, tryKeys } from '@owletly/sdk/modules/try'
import {
  Badge,
  DHAKA_TZ,
  Kbd,
  Money,
  ORDER_STATUS,
  PRODUCTS,
  PageContainer,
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
import { usePalette } from '../shell/palette'
import { useBranchScope } from '../shell/branch'
import { LearningCard } from '../modules/edu/components/LearningCard'
import { hasPermission } from '../modules/pulse/lib/permissions'
import { InlineBar } from '../modules/pulse/components/charts'
import { ALERT_KIND, bpPct, change, channelLabel, count, ratio } from '../modules/pulse/lib/labels'
import { addDays, shortDay } from '../modules/pulse/lib/range'
import { validZone, zonePlace, zoneToday } from '../lib/zone'
import { OtherCurrencies } from '../modules/sales/components/OtherCurrencies'
import { channelsInAnyCurrency, ordersInAnyCurrency, valueByCurrency, type CurrencyAmount } from '../modules/sales/lib/stats'

/**
 * The merchant's morning briefing: what needs a person today (ranked, each with a deep link), how the week went in
 * real money, and one card per product. Every source is optional: a module the role cannot read, or that is turned
 * off, simply leaves its lines out; a module that fails to answer says so without hiding the rest.
 */

// ── time and words ──────────────────────────────────────────────────────────────────────────────

/**
 * The workspace's own clock (BUG-0465: the page was fixed to Dhaka, BDT and a Bengali date line, so an Australian
 * workspace read "Dhaka"): the hour for the greeting, the date line and the place beside it come from tenant.timezone
 * (an IANA zone; empty or unknown falls back to Asia/Dhaka, as on the server). The Bengali date is shown only to a
 * Bangladesh-pack or Bengali-locale workspace (never decided on `country`, identity.ts). Until /me answers there is no
 * place and no Bengali line rather than a guess.
 */
interface WorkspaceClock {
  /** False until /me answered. */
  known: boolean
  timeZone: string
  /** The zone's city, as merchants say it: Asia/Dhaka → Dhaka, Australia/Sydney → Sydney. */
  place: string
  hour: number
  longDate: string
  /** The date in Bengali, for a Bangladesh workspace only. */
  bnDate?: string
}

function workspaceClock(tenant: Pick<Tenant, 'timezone' | 'locale' | 'pack'> | null | undefined, now: Date): WorkspaceClock {
  const timeZone = validZone(tenant?.timezone)
  const bengali = Boolean(tenant) && (tenant?.pack?.code === 'BD' || /^bn\b/i.test(tenant?.locale ?? ''))
  return {
    known: Boolean(tenant),
    timeZone,
    place: zonePlace(timeZone),
    hour: Number(new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone }).format(now)),
    longDate: new Intl.DateTimeFormat('en-GB', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric', timeZone }).format(now),
    bnDate: bengali ? new Intl.DateTimeFormat('bn-BD', { day: 'numeric', month: 'long', year: 'numeric', timeZone }).format(now) : undefined,
  }
}

/**
 * The footer's account of the figures, which must stay true (BUG-0465). Sales and pulse count days in the zone their
 * answers name (the workspace's: BUG-1025 for sales, BUG-1043 for pulse); a server from before names none and counts
 * Dhaka days, and a workspace elsewhere is then told which figures follow Dhaka days rather than shown its own zone
 * for all (between 00:00 and 05:00 in Sydney, such a "today" is still the Dhaka day before). A zone not known yet
 * (the figures have not loaded) is taken to be the workspace's. `profit` says whether pulse's figures are on the
 * page. Money is named in the currencies the figures came in (each API says which), the workspace's until they load.
 */
function figuresNote(
  clock: Pick<WorkspaceClock, 'timeZone' | 'place'>,
  salesZone: string | undefined,
  pulseZone: string | undefined,
  profit: boolean,
  figureCurrencies: readonly (string | undefined)[],
  workspaceCurrency: string,
): string {
  const own = (z: string | undefined) => !z || z === clock.timeZone
  const salesOwn = own(salesZone)
  const profitOwn = !profit || own(pulseZone)
  const days =
    clock.timeZone === DHAKA_TZ
      ? 'Figures in Dhaka time'
      : salesOwn && profitOwn
        ? `Figures in ${clock.place} time`
        : salesOwn
          ? `Sales figures in ${clock.place} time, profit figures count days in Dhaka time (UTC+6)`
          : profitOwn && profit
            ? `Profit figures in ${clock.place} time, sales figures count days in Dhaka time (UTC+6)`
            : 'Figures count days in Dhaka time (UTC+6)'
  const shown = [...new Set(figureCurrencies.filter((c): c is string => Boolean(c)))]
  return `${days}; money in ${(shown.length ? shown : [workspaceCurrency]).join(' and ')}.`
}

function greeting(hour: number): string {
  if (hour < 5) return 'Working late'
  if (hour < 12) return 'Good morning'
  if (hour < 17) return 'Good afternoon'
  return 'Good evening'
}

function partOfDay(hour: number): string {
  if (hour < 5) return 'tonight'
  if (hour < 12) return 'this morning'
  if (hour < 17) return 'this afternoon'
  return 'this evening'
}

const NUMBER_WORDS = ['Nothing', 'One thing', 'Two things', 'Three things', 'Four things', 'Five things', 'Six things', 'Seven things', 'Eight things', 'Nine things']

/** Always in the currency the figure came with (no BDT default: an AUD workspace's money is never shown as ৳). */
const money = (minor: number, cur: string) => formatMoneyCompact(minor, { currency: cur })

// ── data ───────────────────────────────────────────────────────────────────────────────────────

interface MeWithModules {
  modules?: { id: string; enabled: boolean }[]
}

function useAccess() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const perms = me.data?.permissions
  const modules = (me.data as unknown as MeWithModules | undefined)?.modules
  const on = (id: string) => !modules || modules.find((m) => m.id === id)?.enabled !== false
  const can = (id: string) => Boolean(me.data) && hasPermission(perms, `${id}.read`) && on(id)
  const canAct = (item: { perm?: string[] }) => !item.perm || item.perm.some((p) => hasPermission(perms, p))
  return { me, can, canAct, session }
}

const LOW_STOCK_DEFAULT = 5

interface LowStockItem {
  product: Pick<Product, 'id' | 'name' | 'sku'>
  available: number
  threshold: number
  out: boolean
}

/**
 * Stock has no low-stock list endpoint, so the briefing applies the reorder sweep's rule itself: per product ×
 * warehouse, low when available < the reorder rule's minimum (else the default threshold of 5); out when nothing is
 * available at all. Stockable products that never had a quant count as out, as on the inventory page.
 */
function useLowStock(enabled: boolean) {
  return useOwletlyQuery(
    [...stockKeys.all, 'home-low-stock'],
    async (c, { signal }) => {
      const [quants, rules, products] = await Promise.all([
        stock.listQuants(c, { nonzero: false, limit: 1000 }, { signal }),
        stock.listReorderRules(c, undefined, { signal }),
        (async () => {
          const out: Product[] = []
          for await (const p of c.paginate<Product>('/v1/stock/products', { include_variants: true, limit: 200 }, { signal })) {
            out.push(p)
            if (out.length >= 1000) break
          }
          return out
        })(),
      ])
      return summariseStock(quants.data, rules.data, products)
    },
    { enabled, staleTime: 60_000 },
  )
}

function summariseStock(quants: Quant[], rules: ReorderRule[], products: Product[]) {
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

// ── attention items ────────────────────────────────────────────────────────────────────────────

type Severity = 'now' | 'today' | 'soon'

interface Item {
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

const SEVERITY_RANK: Record<Severity, number> = { now: 0, today: 1, soon: 2 }

function openCount(s: SalesStats | undefined, status: OrderStatus): number {
  return s?.open_by_status.find((x) => x.status === status)?.count ?? 0
}

function buildItems(src: {
  closer?: CloserOverview
  sales?: SalesStats
  shield?: ShieldStats
  stock?: ReturnType<typeof summariseStock>
  alerts?: Alert[]
  pulse?: PulseOverview
  tryFailed?: number
  today: string
}): Item[] {
  const items: Item[] = []
  const add = (i: Item) => items.push(i)
  const c = src.closer
  if (c) {
    if (c.agent.autopilot_paused)
      add({ key: 'agent', product: 'closer', severity: 'now', count: '!', text: `The AI agent is paused${c.agent.paused_reason ? `: ${c.agent.paused_reason}` : ''}. New chats wait for a person.`, to: '/closer', action: 'Open inbox', perm: ['closer.settings.manage'] })
    else if (c.agent.brain_degraded)
      add({ key: 'brain', product: 'closer', severity: 'today', count: '!', text: 'The AI agent is answering in safe mode with simpler replies.', to: '/closer', action: 'Open inbox', perm: ['closer.conversation.manage'] })
    const h = c.counts.handoff ?? 0
    if (h) add({ key: 'handoff', product: 'closer', severity: 'now', count: h, text: `${h === 1 ? 'chat is' : 'chats are'} waiting for a person to reply.`, to: '/closer?view=handoff', action: 'Reply', perm: ['closer.conversation.manage'] })
    const u = c.counts.unread ?? 0
    if (u) add({ key: 'unread', product: 'closer', severity: 'today', count: u, text: `unread ${u === 1 ? 'conversation' : 'conversations'}.`, to: '/closer?view=unread', action: 'Read', perm: ['closer.conversation.manage'] })
  }
  const review = src.shield?.verification_states.manual_review ?? 0
  if (review) add({ key: 'review', product: 'shield', severity: 'now', count: review, text: `${review === 1 ? 'order waits' : 'orders wait'} for a person to decide before dispatch.`, to: '/shield/verification?tab=review', action: 'Review', perm: ['shield.verification.manage', 'shield.override'] })
  const s = src.sales
  if (s) {
    const ready = openCount(s, 'ready_for_dispatch')
    if (ready) add({ key: 'ready', product: 'shield', severity: 'today', count: ready, text: `${ready === 1 ? 'parcel is' : 'parcels are'} cleared and ready to hand to the courier.`, to: '/shield/dispatch', action: 'Book couriers', perm: ['shield.dispatch.manage'] })
    const adv = openCount(s, 'advance_required')
    if (adv) add({ key: 'advance', product: 'shield', severity: 'today', count: adv, text: `${adv === 1 ? 'order waits' : 'orders wait'} for the customer to pay the advance delivery charge.`, to: '/shield/verification?tab=advance', action: 'Follow up', perm: ['shield.verification.manage', 'sales.order.manage'] })
    const draft = openCount(s, 'draft')
    if (draft) add({ key: 'draft', product: 'closer', severity: 'soon', count: draft, text: `draft ${draft === 1 ? 'order was' : 'orders were'} never confirmed.`, to: '/sales/orders?status=draft', action: 'Confirm or cancel', perm: ['sales.order.manage'] })
  }
  const st = src.stock
  if (st && st.out) add({ key: 'out', product: 'stock', severity: 'now', count: st.out, text: `${st.out === 1 ? 'product is' : 'products are'} out of stock; chats cannot sell ${st.out === 1 ? 'it' : 'them'}.`, to: '/stock/inventory?status=out', action: 'Restock', perm: ['stock.purchase.manage', 'stock.move.manage'] })
  if (st && st.low) add({ key: 'low', product: 'stock', severity: 'today', count: st.low, text: `${st.low === 1 ? 'product is' : 'products are'} running low.`, to: '/stock/inventory?status=low', action: 'Reorder', perm: ['stock.purchase.manage', 'stock.move.manage'] })
  const recent = (src.alerts ?? []).filter((a) => a.date >= addDays(src.today, -2))
  for (const a of recent.slice(0, 2)) {
    const k = ALERT_KIND[a.kind]
    add({ key: `alert-${a.id}`, product: 'pulse', severity: 'today', count: shortDay(a.date), text: `${k?.title ?? a.kind}${a.campaign_name ? `: ${a.campaign_name}` : ''}. ${k?.action ?? ''}`, to: a.campaign_id ? `/pulse/campaigns/${a.campaign_id}` : '/pulse', action: 'See why' })
  }
  const f = src.pulse?.freshness
  if (f?.ad_account_errors) add({ key: 'ads', product: 'pulse', severity: 'today', count: f.ad_account_errors, text: `Meta ad ${f.ad_account_errors === 1 ? 'account is' : 'accounts are'} failing to sync, so ad spend is out of date.`, to: '/pulse', action: 'Check', perm: ['pulse.settings.manage'] })
  if (src.tryFailed) add({ key: 'try', product: 'try', severity: 'soon', count: src.tryFailed, text: `try-on ${src.tryFailed === 1 ? 'file failed its' : 'files failed their'} check; customers do not see ${src.tryFailed === 1 ? 'it' : 'them'}.`, to: '/try', action: 'Fix', perm: ['try.asset.manage'] })
  return items.sort((a, b) => SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity])
}

// ── page ───────────────────────────────────────────────────────────────────────────────────────

export function HomePage() {
  const palette = usePalette()
  const { me, can, canAct, session } = useAccess()
  const now = new Date()
  const tenant = me.data?.tenant
  const clock = workspaceClock(tenant, now)
  const hour = clock.hour
  // the workspace's today, the day pulse's week ends on: pulse counts the workspace's days (BUG-1043), as sales does
  // (BUG-1025); each names its zone and the footer says so when one does not
  const today = zoneToday(clock.timeZone, now)
  const week = { from: addDays(today, -6), to: today }
  const first = (me.data?.user.name ?? session?.claims.name ?? '').split(' ')[0]

  const salesQ = useOwletlyQuery(salesKeys.stats(), (c, { signal }) => sales.stats(c, undefined, { signal }), { enabled: can('sales'), refetchInterval: 120_000 })
  const closerQ = useOwletlyQuery(closerKeys.overview(), (c, { signal }) => closer.overview(c, { signal }), { enabled: can('closer'), refetchInterval: 60_000 })
  // shield's figures are the whole workspace's: a branch-scoped member is refused them (403 branch_forbidden, BUG-1502)
  const scope = useBranchScope()
  const shieldOn = can('shield') && !scope.loading && !scope.scoped
  const shieldQ = useOwletlyQuery(shieldKeys.stats(), (c, { signal }) => shield.stats(c, undefined, { signal }), { enabled: shieldOn })
  const pulseQ = useOwletlyQuery(pulseKeys.overview(week), (c, { signal }) => pulse.overview(c, week, { signal }), { enabled: can('pulse') })
  const alertsQ = useOwletlyQuery(pulseKeys.alerts(), (c, { signal }) => pulse.alerts(c, { limit: 20 }, { signal }), { enabled: can('pulse') })
  const stockQ = useLowStock(can('stock'))
  const tryQ = useOwletlyQuery(tryKeys.assets({ status: 'failed', limit: 50 }), (c, { signal }) => tryOn.listAssets(c, { status: 'failed', limit: 50 }, { signal }), { enabled: can('try') })

  const sources = [
    { id: 'closer' as const, name: 'owlKEEPER inbox', q: closerQ, on: can('closer') },
    { id: 'sales' as const, name: 'sales', q: salesQ, on: can('sales') },
    { id: 'shield' as const, name: 'Order risk', q: shieldQ, on: shieldOn },
    { id: 'stock' as const, name: 'Stock', q: stockQ, on: can('stock') },
    { id: 'pulse' as const, name: 'Profit', q: pulseQ, on: can('pulse') },
  ]
  const loading = me.isPending || sources.some((s) => s.on && s.q.isPending)
  const failed = sources.filter((s) => s.on && s.q.isError)
  const items = buildItems({
    closer: closerQ.data,
    sales: salesQ.data,
    shield: shieldQ.data,
    stock: stockQ.data,
    alerts: alertsQ.data?.data,
    pulse: pulseQ.data,
    tryFailed: tryQ.data?.data.length,
    today,
  })
  const mine = items.filter(canAct)
  const others = items.filter((i) => !canAct(i))
  const urgent = mine.filter((i) => i.severity === 'now').length

  const summary = loading
    ? 'Reading the morning numbers…'
    : mine.length === 0
      ? `Nothing needs you ${partOfDay(hour)}. Here is how the week is going.`
      : `${NUMBER_WORDS[mine.length] ?? `${mine.length} things`} ${mine.length === 1 ? 'needs' : 'need'} you ${partOfDay(hour)}${urgent ? `, ${urgent === mine.length ? (urgent === 1 ? 'and it is urgent' : 'all urgent') : `${urgent} of them urgent`}` : ''}.`

  return (
    <PageContainer width="wide">
      <header className="flex flex-col gap-1.5 pb-8 pt-2">
        <p className="flex flex-wrap items-baseline gap-x-3 text-sm text-fg-subtle">
          <span>
            {clock.longDate}
            {clock.known ? `, ${clock.place}` : ''}
          </span>
          {clock.bnDate ? (
            <span className="font-bengali" lang="bn">
              {clock.bnDate}
            </span>
          ) : null}
        </p>
        <h1 className="font-display text-3xl font-semibold tracking-[-0.02em] text-fg sm:text-[34px] sm:leading-[42px]">
          {greeting(hour)}
          {first ? `, ${first}` : ''}
        </h1>
        <p className="max-w-[60ch] text-md text-fg-muted" aria-live="polite">
          {summary}
        </p>
      </header>

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <AttentionList items={mine} others={others} loading={loading} failed={failed} />
        <WeekInMoney pulseQ={pulseQ} salesQ={salesQ} canPulse={can('pulse')} canSales={can('sales')} />
      </div>

      <div className="mt-6 grid gap-4 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-5">
        {can('sales') ? <TodayCard q={salesQ} /> : null}
        {can('closer') ? <InboxCard q={closerQ} /> : null}
        {shieldOn ? <ShieldCard q={shieldQ} /> : null}
        {can('stock') ? <StockCard q={stockQ} /> : null}
        {/* owlEDU: the learning streak and the next lesson (every role learns; hidden if the academy is unavailable) */}
        <LearningCard />
      </div>

      <div className="mt-8 flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4 text-sm text-fg-subtle">
        <span>
          {tenant?.name ?? 'Your workspace'}
          {me.data?.roles.length ? `, signed in as ${me.data.roles.join(', ')}` : ''}.
          {tenant
            ? ` ${figuresNote(
                clock,
                salesQ.data ? salesQ.data.timezone || DHAKA_TZ : undefined,
                pulseQ.data ? pulseQ.data.range.timezone || DHAKA_TZ : undefined,
                can('pulse'),
                // the Order risk card's savings are money too (BUG-1048): named when the card shows them; so are the
                // sales orders in other currencies the cards show (BUG-1025)
                [
                  ...salesCurrenciesShown(salesQ.data, weekView(pulseQ, can('pulse'), can('sales'))),
                  pulseQ.data?.currency,
                  shieldOn && shieldQ.data && shieldShowsSavings(shieldQ.data) ? shieldQ.data.currency : undefined,
                ],
                tenant.currency,
              )}`
            : ''}
        </span>
        <button
          type="button"
          onClick={palette.open}
          className="inline-flex items-center gap-2 rounded-md px-2 py-1 text-fg-muted outline-none transition-colors hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
        >
          Jump to any page
          <span className="flex gap-1">
            <Kbd>Ctrl</Kbd>
            <Kbd>K</Kbd>
          </span>
        </button>
      </div>
    </PageContainer>
  )
}

// ── the briefing ───────────────────────────────────────────────────────────────────────────────

/**
 * A product colour as a mark, theme aware: the master on light, the measured on-dark variant on ink (brand §4.3), so
 * every dot and bar keeps 3:1 against the surface.
 */
function mark(product: ProductId): string {
  return markColor(product)
}

/** The product's owl dot (the owl face in the product colour) beside its name. */
function ProductDot({ product }: { product: ProductId }) {
  return <ProductMark product={product} size={12} decorative className="self-center" />
}

function AttentionList({
  items,
  others,
  loading,
  failed,
}: {
  items: Item[]
  /** Items the person's role cannot act on: shown quietly, so they know the team has them. */
  others: Item[]
  loading: boolean
  failed: { name: string; q: { error: ProblemError | null; refetch: () => unknown } }[]
}) {
  return (
    <section aria-labelledby="attention-h" className="min-w-0 overflow-hidden rounded-xl border border-line bg-surface">
      <header className="flex items-baseline justify-between gap-4 px-5 pb-2 pt-4">
        <h2 id="attention-h" className="font-display text-lg font-medium text-fg">
          Needs you today
        </h2>
        {!loading && items.length ? <span className="text-sm text-fg-subtle">Most urgent first</span> : null}
      </header>
      {loading && items.length === 0 ? (
        <ul className="flex flex-col gap-1 px-5 pb-5" aria-busy="true" aria-label="Loading">
          {[0, 1, 2, 3].map((i) => (
            <li key={i} className="flex items-center gap-4 py-2.5">
              <Skeleton className="h-8 w-10" />
              <Skeleton className="h-4 flex-1" />
            </li>
          ))}
        </ul>
      ) : items.length === 0 ? (
        <div className="flex items-start gap-3 px-5 pb-5 pt-2">
          <CircleCheck className="mt-0.5 size-5 shrink-0 text-ok" aria-hidden="true" />
          <p className="max-w-[52ch] text-sm text-fg-muted">
            {others.length
              ? 'Nothing your role handles is waiting. The items below are for teammates who can act on them.'
              : 'No chat is waiting for a person, no order needs a decision, nothing is out of stock and no ad lost money in the last days. Owletly keeps watching and this list fills in when something needs you.'}
          </p>
        </div>
      ) : (
        <ol className="flex flex-col">
          {items.map((it) => (
            <li key={it.key} className="border-t border-line first:border-t-0">
              <Link
                to={it.to}
                className="group grid grid-cols-[3.25rem_minmax(0,1fr)_auto] items-center gap-x-4 px-5 py-3 outline-none transition-colors hover:bg-surface-2/60 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--color-fg)]"
              >
                <span className={cn('text-right font-display font-semibold tabular-nums leading-none text-fg', typeof it.count === 'number' ? 'text-[26px]' : 'text-sm text-fg-muted')}>
                  {typeof it.count === 'number' ? count(it.count) : it.count === '!' ? <TriangleAlert className="ml-auto size-5 text-degraded" aria-label="Attention" /> : it.count}
                </span>
                <span className="min-w-0">
                  <span className="block text-sm text-fg">{it.text}</span>
                  <span className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-subtle">
                    <span className="inline-flex items-center gap-1.5">
                      <ProductDot product={it.product} />
                      {PRODUCTS[it.product].name}
                    </span>
                    {it.severity === 'now' ? (
                      <Badge tone="down" icon={<TriangleAlert aria-hidden="true" />}>
                        Urgent
                      </Badge>
                    ) : null}
                  </span>
                </span>
                <span className="inline-flex items-center gap-1 text-sm font-medium text-fg-muted group-hover:text-fg">
                  <span className="hidden sm:inline">{it.action}</span>
                  <ArrowRight className="size-4 transition-transform duration-150 group-hover:translate-x-0.5 motion-reduce:transition-none" aria-hidden="true" />
                </span>
              </Link>
            </li>
          ))}
        </ol>
      )}
      {others.length ? (
        <div className="border-t border-line px-5 pb-3 pt-3">
          <h3 className="text-sm font-medium text-fg-muted">For others on your team</h3>
          <ul className="mt-1.5 flex flex-col gap-1.5">
            {others.map((it) => (
              <li key={it.key}>
                <Link to={it.to} className="flex items-baseline gap-2 rounded-sm text-sm text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
                  <ProductDot product={it.product} />
                  <span className="min-w-0">
                    {typeof it.count === 'number' ? <span className="font-medium tabular-nums text-fg">{count(it.count)} </span> : null}
                    {it.text}
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {failed.length ? (
        <div className="border-t border-line bg-surface-2/50 px-5 py-2.5 text-sm text-fg-muted" role="status">
          {failed.map((f) => (
            <p key={f.name} className="flex flex-wrap items-center gap-x-2">
              <span>
                Could not read {f.name}
                {f.q.error?.status ? ` (HTTP ${f.q.error.status})` : ''}, so its items may be missing.
              </span>
              <button
                type="button"
                onClick={() => f.q.refetch()}
                className="inline-flex items-center gap-1 rounded-sm font-medium text-fg underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-focus"
              >
                <RotateCw className="size-3.5" aria-hidden="true" />
                Try again
              </button>
            </p>
          ))}
        </div>
      ) : null}
    </section>
  )
}

// ── the week in money ──────────────────────────────────────────────────────────────────────────

type Q<T> = { data?: T; isPending: boolean; isError: boolean; error: ProblemError | null; refetch: () => unknown }

/** What the week card shows: nothing, a skeleton, pulse's profit (with sales' channel mix) or the sales view. */
type WeekView = 'none' | 'loading' | 'profit' | 'sales'

function weekView(pulseQ: Q<PulseOverview>, canPulse: boolean, canSales: boolean): WeekView {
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
function salesCurrenciesShown(s: SalesStats | undefined, week: WeekView): string[] {
  if (!s) return []
  const shown = [s.currency]
  if (ordersInAnyCurrency(s.today) > 0) shown.push(...valueByCurrency(s.today, s.currency).map((a) => a.currency))
  if (week === 'profit') shown.push(...channelMixRows(s).flatMap((r) => r.value.map((a) => a.currency)))
  if (week === 'sales') shown.push(...(s.last_7_days.other_currencies ?? []).map((o) => o.currency))
  return shown
}

function WeekInMoney({ pulseQ, salesQ, canPulse, canSales }: { pulseQ: Q<PulseOverview>; salesQ: Q<SalesStats>; canPulse: boolean; canSales: boolean }) {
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
function TodayCard({ q }: { q: Q<SalesStats> }) {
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

function InboxCard({ q }: { q: Q<CloserOverview> }) {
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
function shieldShowsSavings(s: ShieldStats): boolean {
  return (s.voice_calls.confirmed ?? 0) + (s.voice_calls.no_answer ?? 0) > 0 && s.savings_estimate_minor > 0
}

function ShieldCard({ q }: { q: Q<ShieldStats> }) {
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

function StockCard({ q }: { q: Q<ReturnType<typeof summariseStock>> }) {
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
