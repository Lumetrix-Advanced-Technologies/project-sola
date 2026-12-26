import { Link } from 'react-router'
import { ArrowRight, CircleCheck, RotateCw, TriangleAlert } from 'lucide-react'
import type { ProblemError, Tenant } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys, type SalesStats } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type Stats as ShieldStats } from '@owletly/sdk/modules/shield'
import { closer, closerKeys, type Overview as CloserOverview } from '@owletly/sdk/modules/closer'
import { stock, stockKeys, type Product } from '@owletly/sdk/modules/stock'
import { pulse, pulseKeys, type Alert, type Overview as PulseOverview } from '@owletly/sdk/modules/pulse'
import { tryOn, tryKeys } from '@owletly/sdk/modules/try'
import {
  Badge,
  DHAKA_TZ,
  Kbd,
  PRODUCTS,
  PageContainer,
  Skeleton,
  cn,
} from '@owletly/ui'
import { usePalette } from '../shell/palette'
import { useBranchScope } from '../shell/branch'
import { LearningCard } from '../modules/edu/components/LearningCard'
import { hasPermission, useMe } from '../lib/me'
import { ALERT_KIND, count } from '../modules/pulse/lib/labels'
import { addDays, shortDay } from '../modules/pulse/lib/range'
import { validZone, zonePlace, zoneToday } from '../lib/zone'
import {
  InboxCard,
  type Item,
  NUMBER_WORDS,
  ProductDot,
  SEVERITY_RANK,
  ShieldCard,
  StockCard,
  TodayCard,
  WeekInMoney,
  openCount,
  salesCurrenciesShown,
  shieldShowsSavings,
  summariseStock,
  weekView,
} from './home/HomeCards'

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

// ── data ───────────────────────────────────────────────────────────────────────────────────────

interface MeWithModules {
  modules?: { id: string; enabled: boolean }[]
}

function useAccess() {
  const session = useSession()
  const me = useMe()
  const perms = me.data?.permissions
  const modules = (me.data as unknown as MeWithModules | undefined)?.modules
  const on = (id: string) => !modules || modules.find((m) => m.id === id)?.enabled !== false
  const can = (id: string) => Boolean(me.data) && hasPermission(perms, `${id}.read`) && on(id)
  const canAct = (item: { perm?: string[] }) => !item.perm || item.perm.some((p) => hasPermission(perms, p))
  return { me, can, canAct, session }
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

// ── attention items ────────────────────────────────────────────────────────────────────────────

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
