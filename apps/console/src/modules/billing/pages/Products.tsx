import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import { ArrowLeft, CalendarClock, Check, CircleDot, Coins, ExternalLink, Gift, Info, Lock, Minus, Plus, Sparkles, Star, TriangleAlert, Users, Wallet } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { identityKeys, newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { billing, billingKeys, type BillingInterval, type BillingProvider, type Catalog, type ModulesResult, type Product, type Subscription, type Tier, type TierBundle } from '@owletly/sdk/modules/billing'
import { Badge, Button, Card, CardBody, EmptyState, IconButton, Money, Skeleton, Tooltip, Wordmark, buttonClass, cn, formatMoney, isProductId, useToast } from '@owletly/ui'
import { BillingPage } from '../components/bits'
import { OWNER_ONLY, OwnerGate } from '../components/PayButton'
import { taxAside } from '../lib/modules'
import { payChoice } from '../lib/pay'
import { goTo, useModuleCatalog, useSubscription, useTierQuote } from '../lib/queries'
import { EXTRA_SEAT, SALE_BLOCK_TEXT, extraSeatPrice, heldExtraSeats, holdsBoughtTiers, intervalLocked, itemName, tierChange, tierSaleBlock, type TierChange } from '../lib/tiers'
import { KIND_LABEL, chatTokens, formatTokens, initialTiers, pickableProducts, publicText, rolloverText, sameTiers, tierHighlights, tierList, tierPriceText, tokensText } from '../lib/tokens'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'

const WORDMARK: Record<string, string> = { keeper: 'keeper', erp: 'erp', live: 'live', xr: 'xr', edu: 'edu' }
const MAX_EXTRA_SEATS = 999

/**
 * Plans (ADR-0027; founders D-1124, the owlKEEPER table, and D-1130 of 2026-12-11: the prices are approved and on sale):
 * for each product, Free start, Pay as you go (no monthly fee, prepaid tokens per action) or a monthly plan with tokens,
 * seats and features included, plus extra seats. Picking asks billing for a quote of exactly that selection
 * (tax-inclusive, bundles and pilot terms applied) and says what happens when before anything is paid: a purchase starts
 * once paid, a dearer change at once with the prorated difference, a cheaper one with the next period. The owner buys;
 * the alpha is managed by Owletly's team and charges nothing, and the pilot is free until charging starts.
 */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const catalog = useModuleCatalog(allowed)
  const sub = useSubscription(allowed)
  const products = catalog.data?.products ?? []

  return (
    <BillingPage
      crumbs={
        <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
          <ArrowLeft className="size-3.5" aria-hidden="true" />
          Plan &amp; billing
        </Link>
      }
      title="Plans"
      description="For each product: start free, pay as you go with no monthly fee, or take a monthly plan with tokens included. Prices include tax."
      meta={catalog.data?.pricing_status === 'proposal' ? <Badge tone="degraded">Prices under review</Badge> : null}
      width="wide"
    >
      {!ws.loading && !allowed ? (
        <EmptyState icon={<Lock />} title="Billing is for the owner, admins and accountants" description="Ask the workspace owner if you need to compare plans." />
      ) : catalog.error ? (
        <ProblemNotice error={catalog.error} onRetry={() => void catalog.refetch()} />
      ) : sub.error ? (
        <ProblemNotice error={sub.error} onRetry={() => void sub.refetch()} />
      ) : catalog.isPending || sub.isPending || ws.loading ? (
        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
          <Skeleton className="h-96 w-full" />
          <Skeleton className="h-72 w-full" />
        </div>
      ) : catalog.data && sub.data && products.length ? (
        <Picker catalog={catalog.data} sub={sub.data} />
      ) : (
        <EmptyState title="Plans are not available yet" description="Owletly has not published its product plans for your currency. Your current plan is unchanged." />
      )}
    </BillingPage>
  )
}

function Picker({ catalog, sub }: { catalog: Catalog; sub: Subscription }) {
  const ws = useWorkspace()
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const products = useMemo(() => pickableProducts(catalog.products ?? []), [catalog])
  const start = useMemo(() => initialTiers(products, catalog.current_tiers), [products, catalog.current_tiers])
  const startSeats = heldExtraSeats(sub)
  const locked = intervalLocked(sub)
  const [sel, setSel] = useState<Record<string, string>>(start)
  const [seats, setSeats] = useState(startSeats)
  const [interval, setInterval] = useState<BillingInterval>(locked || holdsBoughtTiers(sub) ? sub.interval : 'month')
  const tiers = useMemo(() => tierList(sel), [sel])
  const asked = useMemo(() => ({ tiers, interval, ...(seats > 0 ? { extra_seats: seats } : {}) }), [tiers, interval, seats])
  const quote = useTierQuote(asked)
  const bought = holdsBoughtTiers(sub)
  // the plans held now, priced the same way: tells a dearer change (prorated now) from a cheaper one (next period)
  const current = useTierQuote({ tiers: tierList(start), interval: sub.interval, ...(startSeats > 0 ? { extra_seats: startSeats } : {}) }, bought)
  // the price of one extra seat, before any is picked
  const seatProbe = useTierQuote({ tiers: tierList(start), interval: 'month', extra_seats: 1 })
  const seatPrice = extraSeatPrice(seatProbe.data?.quote, 1)
  const soon = (catalog.products ?? []).filter((p) => p.availability === 'coming_soon')
  const bundles = catalog.tier_bundles ?? []
  const perChat = chatTokens(catalog.actions)
  const annualFree = Math.max(0, 12 - (catalog.annual_months || 12))
  const block = tierSaleBlock(sub, quote.data?.quote.tiers?.status ?? catalog.pricing_status)
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const differs = !sameTiers(sel, start) || seats !== startSeats || (!locked && bought && interval !== sub.interval)

  return (
    <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
      <div className="flex min-w-0 flex-col gap-8">
        <Notices sub={sub} catalog={catalog} block={block} owner={owner} fmt={fmt} />

        <fieldset className="flex flex-wrap items-center gap-3">
          <legend className="sr-only">Billing period</legend>
          {(['month', 'year'] as const).map((iv) => {
            const off = locked && iv !== sub.interval
            return (
              <label
                key={iv}
                className={cn(
                  'inline-flex items-center gap-2 rounded-full border px-3.5 py-1.5 text-sm has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                  interval === iv ? 'border-accent bg-accent-soft/60 text-fg' : 'border-line text-fg-muted',
                  off ? 'cursor-not-allowed opacity-60' : 'cursor-pointer hover:text-fg',
                )}
              >
                <input type="radio" name="interval" value={iv} checked={interval === iv} disabled={off} onChange={() => setInterval(iv)} className="sr-only" />
                {iv === 'month' ? 'Monthly' : 'Yearly'}
                {iv === 'year' && annualFree > 0 ? <span className="text-xs text-ok">{annualFree} months free</span> : null}
              </label>
            )
          })}
          {locked ? <span className="text-xs text-fg-subtle">Monthly or yearly changes when your period renews.</span> : null}
        </fieldset>

        {products.map((p) => (
          <ProductTiers
            key={p.code}
            product={p}
            catalog={catalog}
            value={sel[p.code] ?? ''}
            interval={interval}
            requires={p.requires_product ? products.find((x) => x.code === p.requires_product)?.name : undefined}
            onChange={(code) => setSel((s) => ({ ...s, [p.code]: code }))}
          />
        ))}

        <SeatsPicker seats={seats} onSeats={setSeats} base={quote.data?.quote.tiers ? quote.data.quote.tiers.seats - seats : undefined} price={seatPrice} currency={catalog.currency} interval={interval} />

        {bundles.length ? (
          <section aria-labelledby="bundles-h" className="flex flex-col gap-3">
            <h2 id="bundles-h" className="font-display text-lg font-semibold text-fg">
              Bundles
            </h2>
            <p className="-mt-2 text-sm text-fg-muted">When your plans include every plan of a bundle, its price applies by itself.</p>
            <ul className="grid gap-3 md:grid-cols-2">
              {bundles.map((b) => (
                <BundleCard key={b.code} bundle={b} catalog={catalog} onPick={() => setSel((s) => pickBundle(s, b, products))} />
              ))}
            </ul>
          </section>
        ) : null}

        {soon.length ? (
          <section aria-labelledby="soon-h" className="flex flex-col gap-2">
            <h2 id="soon-h" className="text-sm font-medium text-fg-muted">
              Coming soon
            </h2>
            <ul className="flex flex-col gap-2">
              {soon.map((p) => (
                <li key={p.code} className="rounded-lg border border-dashed border-line px-4 py-3 text-sm">
                  <span className="font-medium text-fg">{p.name}</span> <span className="text-fg-muted">{publicText(p.summary)}</span>
                  {p.tiers[0] ? <span className="block text-fg-subtle">{tierPriceText(p.tiers[0], catalog.currency, 'month')}</span> : null}
                </li>
              ))}
            </ul>
          </section>
        ) : null}
      </div>

      <Summary
        quote={quote}
        current={current.data?.quote}
        catalog={catalog}
        sub={sub}
        owner={owner}
        block={block}
        differs={differs}
        sel={sel}
        seats={seats}
        interval={interval}
        perChat={perChat}
        fmt={fmt}
        onReset={() => {
          setSel(start)
          setSeats(startSeats)
          if (bought) setInterval(sub.interval)
        }}
      />
    </div>
  )
}

/** Puts every tier of a bundle into the selection (one per product). */
function pickBundle(sel: Record<string, string>, b: TierBundle, products: readonly Product[]): Record<string, string> {
  const next = { ...sel }
  for (const code of b.tiers) {
    const p = products.find((x) => x.tiers.some((t) => t.code === code))
    if (p) next[p.code] = code
  }
  return next
}

function Notices({ sub, catalog, block, owner, fmt }: { sub: Subscription; catalog: Catalog; block: ReturnType<typeof tierSaleBlock>; owner: boolean; fmt: (iso: string) => string }) {
  const out: ReactNode[] = []
  if (block === 'managed') {
    out.push(
      <Callout key="managed" icon={<Sparkles />} tone="info" title="Every plan is included in the alpha">
        {SALE_BLOCK_TEXT.managed}
      </Callout>,
    )
  } else if (block === 'not_on_sale') {
    out.push(
      <Callout key="review" icon={<Info />} tone="info" title="Prices under review">
        {SALE_BLOCK_TEXT.not_on_sale} Token packs can still be bought on the{' '}
        <Link to="/billing/tokens#packs" className="underline underline-offset-4">
          tokens page
        </Link>
        .
      </Callout>,
    )
  } else if (block === 'unpaid') {
    out.push(
      <Callout key="unpaid" icon={<TriangleAlert />} tone="warn" title="Pay the open invoice first">
        Your plans can change once the open invoice on{' '}
        <Link to="/billing" className="underline underline-offset-4">
          Plan &amp; billing
        </Link>{' '}
        is paid.
      </Callout>,
    )
  }
  if (sub.pilot) {
    out.push(
      <Callout key="pilot" icon={<Gift />} tone="ok" title="You are in the pilot">
        {sub.pilot.charging
          ? `${Math.round(sub.pilot.discount_bps / 100)} % off the plan fee until ${fmt(sub.pilot.until)}; token packs are at list price. The summary shows the discount.`
          : `Your plans are free until ${fmt(sub.pilot.until)}: nothing is charged until Owletly starts charging the pilot, and you are told first.${sub.pilot.discount_bps > 0 ? ` Then ${Math.round(sub.pilot.discount_bps / 100)} % off the plan fee.` : ''} Token packs are at list price.`}
      </Callout>,
    )
  } else if (catalog.pilot) {
    out.push(
      <Callout key="pilot" icon={<Gift />} tone="ok" title="Pilot pricing">
        Pilot terms apply to this workspace: a discount on the plan fee, shown in the summary. Token packs are at list price.
      </Callout>,
    )
  }
  if (!owner) out.push(<p key="owner" className="text-sm text-fg-muted">{OWNER_ONLY}</p>)
  return out.length ? <div className="flex flex-col gap-3">{out}</div> : null
}

function Callout({ icon, tone, title, children }: { icon: ReactNode; tone: 'info' | 'warn' | 'ok'; title: string; children: ReactNode }) {
  return (
    <div
      className={cn(
        'flex items-start gap-3 rounded-xl border px-4 py-3 text-sm',
        tone === 'info' && 'border-info/25 bg-info/6',
        tone === 'warn' && 'border-degraded/30 bg-degraded/6',
        tone === 'ok' && 'border-ok/25 bg-ok/6',
      )}
    >
      <span className={cn('mt-0.5 shrink-0 [&_svg]:size-4', tone === 'warn' ? 'text-degraded' : tone === 'ok' ? 'text-ok' : 'text-info')} aria-hidden="true">
        {icon}
      </span>
      <div className="min-w-0">
        <p className="font-medium text-fg">{title}</p>
        <p className="text-fg-muted">{children}</p>
      </div>
    </div>
  )
}

function ProductTiers({
  product,
  catalog,
  value,
  interval,
  requires,
  onChange,
}: {
  product: Product
  catalog: Catalog
  value: string
  interval: BillingInterval
  requires?: string
  onChange: (code: string) => void
}) {
  const tiers = product.tiers.filter((t) => t.kind !== 'add_on')
  const mark = WORDMARK[product.code]
  const id = `product-${product.code}`
  return (
    <section aria-labelledby={`${id}-h`} className="flex flex-col gap-3">
      <div>
        <h2 id={`${id}-h`} className="flex items-center gap-2 text-fg">
          {mark && isProductId(mark) ? (
            <>
              <Wordmark product={mark} size="sm" aria-hidden="true" />
              <span className="sr-only">{product.name}</span>
            </>
          ) : (
            <span className="font-display text-lg font-semibold">{product.name}</span>
          )}
        </h2>
        {product.summary ? <p className="mt-1 text-sm text-fg-muted">{publicText(product.summary)}</p> : null}
        {requires ? <p className="text-xs text-fg-subtle">Works with {requires}.</p> : null}
      </div>
      <div role="radiogroup" aria-labelledby={`${id}-h`} className={cn('grid gap-3', tiers.length >= 4 ? 'sm:grid-cols-2 2xl:grid-cols-4' : tiers.length === 3 ? 'sm:grid-cols-3' : 'sm:grid-cols-2')}>
        {tiers.map((t, i) => (
          <TierCard
            key={t.code}
            tier={t}
            name={`${product.code}-tier`}
            checked={value === t.code}
            current={Boolean(t.current || catalog.current_tiers?.includes(t.code))}
            highlights={tierHighlights(t, { previous: i > 0 ? tiers[i - 1] : undefined, actions: catalog.actions, product: product.code, currency: catalog.currency, per1000: catalog.token?.list_price_per_1000_minor })}
            price={tierPriceText(t, catalog.currency, interval === 'year' ? 'year' : 'month')}
            onChange={() => onChange(t.code)}
          />
        ))}
      </div>
    </section>
  )
}

function TierCard({
  tier,
  name,
  checked,
  current,
  highlights,
  price,
  onChange,
}: {
  tier: Tier
  name: string
  checked: boolean
  current: boolean
  highlights: string[]
  price: string
  onChange: () => void
}) {
  return (
    <label
      className={cn(
        'relative flex cursor-pointer flex-col gap-2 rounded-xl border bg-surface p-4 transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
        checked ? 'border-accent ring-1 ring-accent' : 'border-line hover:border-line-strong',
      )}
    >
      <input type="radio" name={name} value={tier.code} checked={checked} onChange={onChange} aria-label={`${tier.name}: ${price}`} className="sr-only" />
      <span className="flex flex-wrap items-center gap-1.5">
        <span className="text-xs text-fg-subtle">{KIND_LABEL[tier.kind]}</span>
        {tier.recommended ? (
          <Badge tone="accent" icon={<Star aria-hidden="true" />}>
            Popular
          </Badge>
        ) : null}
        {current ? <Badge tone="ok">Current</Badge> : null}
      </span>
      <span className="font-display text-md font-semibold text-fg">{tier.name}</span>
      <span className="font-display text-lg font-semibold tabular-nums text-fg">{price}</span>
      <ul className="flex flex-col gap-1 text-sm text-fg-muted">
        {highlights.map((h) => (
          <li key={h} className="flex items-start gap-1.5">
            <Check className="mt-0.5 size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>{h}</span>
          </li>
        ))}
      </ul>
      {checked ? <span className="absolute right-3 top-3 size-2.5 rounded-full bg-accent" aria-hidden="true" /> : null}
    </label>
  )
}

/** Extra seats beyond the highest plan's (D-1134: seats come from the highest tier held, never added across products). */
function SeatsPicker({
  seats,
  onSeats,
  base,
  price,
  currency,
  interval,
}: {
  seats: number
  onSeats: (n: number) => void
  base?: number
  price?: number
  currency: string
  interval: BillingInterval
}) {
  const set = (n: number) => onSeats(Math.max(0, Math.min(MAX_EXTRA_SEATS, Math.floor(Number.isFinite(n) ? n : 0))))
  return (
    <section aria-labelledby="seats-h" className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-4 sm:flex-row sm:items-center sm:justify-between">
      <div className="flex min-w-0 items-start gap-3">
        <span className="mt-0.5 grid size-9 shrink-0 place-items-center rounded-lg bg-surface-2 text-fg-muted" aria-hidden="true">
          <Users className="size-4.5" />
        </span>
        <div className="min-w-0">
          <h2 id="seats-h" className="font-display text-md font-semibold text-fg">
            Extra seats
          </h2>
          <p className="text-sm text-fg-muted">
            {base !== undefined ? `Your plans include ${base} ${base === 1 ? 'seat' : 'seats'}: the highest plan’s, not added up across products.` : 'Seats come from your highest plan, not added up across products.'}{' '}
            {price !== undefined ? `Each extra seat is ${formatMoney(price, { currency, fraction: 'auto' })} a month${interval === 'year' ? ', billed with the year' : ''}.` : null}
          </p>
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2" role="group" aria-label="Extra seats">
        <IconButton size="sm" variant="secondary" aria-label="One seat fewer" disabled={seats <= 0} onClick={() => set(seats - 1)}>
          <Minus />
        </IconButton>
        <input
          type="number"
          inputMode="numeric"
          min={0}
          max={MAX_EXTRA_SEATS}
          value={seats}
          aria-label="Number of extra seats"
          onChange={(e) => set(e.target.valueAsNumber)}
          className="h-8 w-16 rounded-md border border-line bg-surface text-center text-sm tabular-nums text-fg outline-none focus-visible:ring-2 focus-visible:ring-focus"
        />
        <IconButton size="sm" variant="secondary" aria-label="One seat more" disabled={seats >= MAX_EXTRA_SEATS} onClick={() => set(seats + 1)}>
          <Plus />
        </IconButton>
      </div>
    </section>
  )
}

function BundleCard({ bundle, catalog, onPick }: { bundle: TierBundle; catalog: Catalog; onPick: () => void }) {
  const names = bundle.tiers.map((code) => catalog.products?.flatMap((p) => p.tiers).find((t) => t.code === code)?.name ?? code)
  return (
    <li className="flex flex-col gap-2 rounded-xl border border-line bg-surface p-4">
      <p className="font-display text-md font-semibold text-fg">{bundle.name}</p>
      <p className="text-sm text-fg-muted">{names.join(' + ')}</p>
      <p className="flex flex-wrap items-baseline gap-2">
        <Money minor={bundle.monthly_minor} currency={catalog.currency} fraction="auto" tabular={false} className="font-display text-xl font-semibold text-fg" />
        <span className="text-sm text-fg-muted">a month</span>
        <s className="text-sm text-fg-subtle">
          <Money minor={bundle.list_minor} currency={catalog.currency} fraction="auto" />
        </s>
      </p>
      <Button size="sm" variant="secondary" className="self-start" onClick={onPick}>
        Pick these plans
      </Button>
    </li>
  )
}

function Summary({
  quote,
  current,
  catalog,
  sub,
  owner,
  block,
  differs,
  sel,
  seats,
  interval,
  perChat,
  fmt,
  onReset,
}: {
  quote: ReturnType<typeof useTierQuote>
  current?: { price_minor: number }
  catalog: Catalog
  sub: Subscription
  owner: boolean
  block: ReturnType<typeof tierSaleBlock>
  differs: boolean
  sel: Record<string, string>
  seats: number
  interval: BillingInterval
  perChat: number
  fmt: (iso: string) => string
  onReset: () => void
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const navigate = useNavigate()
  const q = quote.data?.quote
  const det = q?.tiers
  const paid = q?.lines.filter((l) => l.amount_minor > 0 || l.list_minor > 0) ?? []
  const bought = holdsBoughtTiers(sub)
  const money = (minor: number) => formatMoney(minor, { currency: q?.currency ?? catalog.currency, fraction: 'auto' })
  // a purchase is always a change (unless it would start nothing but free plans the workspace already has)
  const changed = differs || (!bought && (q?.price_minor ?? 0) > 0)
  const change: TierChange | null = q ? tierChange({ sub, quote: q, current: bought ? current : null, changed, fmt, money }) : null
  // Bangladesh: an invoice paid now is paid with the wallet the owner picks (bKash or Nagad)
  const wallets = change?.pays && sub.rail === 'bkash' && !sub.card_contingency?.active ? payChoice({ rail: 'bkash' }, sub) : null
  const [provider, setProvider] = useState<BillingProvider | undefined>(undefined)
  const chosen = provider ?? wallets?.options[0]?.provider
  // a new selection is a new request (the server voids the open invoice of the old one): the key follows the selection
  const sig = JSON.stringify([tierList(sel), seats, interval])
  const [keyed, setKeyed] = useState(() => ({ sig, key: newIdempotencyKey() }))
  if (keyed.sig !== sig) setKeyed({ sig, key: newIdempotencyKey() })
  const save = useOwletlyMutation(
    (c) =>
      billing.setModules(
        c,
        { modules: [], tiers: tierList(sel), ...(seats > 0 || bought ? { extra_seats: seats } : {}), ...(intervalLocked(sub) ? {} : { interval }), ...(wallets ? { provider: chosen } : {}) },
        { idempotencyKey: keyed.key },
      ),
    {
      onSuccess: (r: ModulesResult) => {
        if (r.next_action.type === 'redirect' && r.next_action.url) {
          goTo(r.next_action.url)
          return
        }
        qc.setQueryData(billingKeys.subscription(), r.subscription)
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        void qc.invalidateQueries({ queryKey: identityKeys.me() })
        const c = r.change
        toast(
          c.kind === 'scheduled'
            ? { tone: 'ok', title: 'Change scheduled', description: `Your new plans start ${c.starts_at ? `on ${fmt(c.starts_at)}` : 'at your next renewal'}.` }
            : { tone: 'ok', title: c.kind === 'purchase' ? 'Plans started' : 'Plans updated', description: 'They are ready to use.' },
        )
        navigate('/billing')
        window.scrollTo?.({ top: 0 })
      },
    },
  )
  const stale = quote.isFetching || quote.isPlaceholderData
  const disabled = !owner || block !== null || !change || change.kind === 'none' || Boolean(wallets?.blocked) || stale || save.isPending
  const reason = block ? SALE_BLOCK_TEXT[block] : undefined

  return (
    <aside aria-labelledby="sum-h" className="lg:sticky lg:top-6">
      <Card>
        <CardBody className={cn('flex flex-col gap-4 transition-opacity', quote.isFetching && 'opacity-70')} aria-busy={quote.isFetching}>
          <h2 id="sum-h" className="font-display text-md font-semibold text-fg">
            Your selection
          </h2>
          {quote.error && !q ? (
            <ProblemNotice error={quote.error} compact onRetry={() => void quote.refetch()} />
          ) : !q ? (
            <Skeleton className="h-40 w-full" />
          ) : (
            <>
              {paid.length ? (
                <ul className="flex flex-col gap-1.5 text-sm" aria-label="Plans in your selection">
                  {paid.map((l) => (
                    <li key={l.code} className="flex items-baseline justify-between gap-3">
                      <span className="min-w-0 text-fg">
                        {l.code === EXTRA_SEAT ? itemName(`tier_${EXTRA_SEAT}`, catalog, l.quantity ?? seats) : l.name}
                        {l.bundle ? <span className="block text-xs text-ok">in the {q.bundle?.name ?? 'bundle'}</span> : null}
                      </span>
                      <span className="shrink-0 text-right">
                        {l.list_minor !== l.amount_minor ? <Money minor={l.list_minor} currency={q.currency} fraction="auto" className="mr-1.5 text-xs text-fg-subtle line-through" /> : null}
                        <Money minor={l.amount_minor} currency={q.currency} fraction="auto" className="text-fg-muted" />
                      </span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-sm text-fg-muted">Free start and Pay as you go: no monthly fee. You pay only for the tokens you use.</p>
              )}
              {q.bundle ? (
                <p className="rounded-md bg-ok/8 px-3 py-2 text-sm text-fg">
                  {q.bundle.name}: you save <Money minor={q.bundle.saving_minor} currency={q.currency} fraction="auto" /> {interval === 'year' ? 'a year' : 'a month'}.
                </p>
              ) : null}
              {q.pilot_discount_minor > 0 ? (
                <p className="flex justify-between gap-3 text-sm">
                  <span className="text-fg-muted">Pilot discount</span>
                  <Money minor={-q.pilot_discount_minor} currency={q.currency} fraction="auto" className="text-ok" />
                </p>
              ) : null}
              <div className="border-t border-line pt-3">
                <p className="text-sm text-fg-muted">{interval === 'year' ? 'Total a year' : 'Total a month'}</p>
                <Money minor={q.total_minor} currency={q.currency} fraction="auto" tabular={false} className="font-display text-3xl font-semibold text-fg" />
                <p className="text-xs text-fg-subtle">{taxAside(q.tax, { total: true })}</p>
              </div>
              {det ? (
                <dl className="grid grid-cols-2 gap-2">
                  <div className="rounded-md bg-surface-2 px-3 py-2">
                    <dt className="text-xs text-fg-subtle">Tokens a month</dt>
                    <dd className="font-display text-md font-semibold tabular-nums text-fg">{formatTokens(det.tokens_per_period)}</dd>
                  </div>
                  <div className="rounded-md bg-surface-2 px-3 py-2">
                    <dt className="text-xs text-fg-subtle">Seats</dt>
                    <dd className="font-display text-md font-semibold tabular-nums text-fg">{det.seats}</dd>
                  </div>
                  {det.tokens_per_period > 0 ? (
                    <p className="col-span-2 text-xs text-fg-subtle">
                      {tokensText(det.tokens_per_period)} a month buy about {formatTokens(Math.floor(det.tokens_per_period / perChat))} AI chats. {rolloverText()}
                    </p>
                  ) : null}
                </dl>
              ) : null}
              {change && change.lines.length && !block ? (
                <div className="rounded-lg bg-surface-2 px-3.5 py-3">
                  <h3 className="mb-2 text-xs font-medium uppercase tracking-wide text-fg-subtle">What happens when</h3>
                  <ul className="flex flex-col gap-2 text-sm">
                    {change.lines.map((l, i) => (
                      <li key={i} className="flex items-start gap-2">
                        <WhenIcon when={l.when} />
                        <span className="text-fg">{l.text}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}
            </>
          )}

          {wallets && wallets.options.length > 1 ? (
            <fieldset className="flex flex-col gap-1.5">
              <legend className="mb-1 text-xs text-fg-subtle">Pay with</legend>
              <div className="grid grid-cols-2 gap-2">
                {wallets.options.map((o) => (
                  <label
                    key={o.provider}
                    className={cn(
                      'flex cursor-pointer items-center gap-2 rounded-lg border px-3 py-2 text-sm text-fg has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                      chosen === o.provider ? 'border-fg bg-surface-2' : 'border-line hover:border-line-strong',
                    )}
                  >
                    <input type="radio" name="plans-pay-with" checked={chosen === o.provider} onChange={() => setProvider(o.provider)} className="accent-[var(--color-fg)]" />
                    {o.name}
                  </label>
                ))}
              </div>
            </fieldset>
          ) : null}
          {wallets?.unavailable.length ? <p className="text-xs text-fg-subtle">{wallets.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}

          {save.error ? <ProblemNotice error={save.error} compact /> : null}
          {block ? (
            <Tooltip content={reason}>
              <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-focus">
                <Button variant="primary" className="w-full" disabled>
                  {block === 'managed' ? 'Managed by Owletly in the alpha' : block === 'not_on_sale' ? 'Not on sale right now' : 'Pay the open invoice first'}
                </Button>
              </span>
            </Tooltip>
          ) : (
            <OwnerGate owner={owner}>
              <Button
                variant={change?.pays ? 'accent' : 'primary'}
                fullWidth
                icon={change?.pays ? <Wallet /> : undefined}
                iconEnd={change?.pays ? <ExternalLink /> : undefined}
                loading={save.isPending}
                disabled={disabled}
                onClick={() => save.mutate()}
              >
                {change?.action ?? 'No changes yet'}
              </Button>
            </OwnerGate>
          )}
          {change?.pays && !block ? (
            <p className="text-xs text-fg-subtle">
              {sub.provider_mode === 'live' ? 'You come back here when the payment is done.' : 'Test mode: the payment page is a simulation and no real money moves.'}
            </p>
          ) : null}
          {differs ? (
            <Button variant="ghost" size="sm" onClick={onReset}>
              Back to my current plans
            </Button>
          ) : null}
          <Link to="/billing/tokens#packs" className={cn(buttonClass({ variant: 'link', size: 'sm' }), 'self-start')}>
            <Coins aria-hidden="true" />
            Prefer Pay as you go? Buy tokens
          </Link>
          <p className="text-xs text-fg-subtle">
            {catalog.issuer ? `Billed by ${catalog.issuer}. ` : ''}Tokens are a prepayment for Owletly's own services: not money, not transferable, no cash value.
          </p>
        </CardBody>
      </Card>
    </aside>
  )
}

function WhenIcon({ when }: { when: 'now' | 'later' | 'money' | 'none' }) {
  const cls = 'mt-0.5 size-4 shrink-0'
  if (when === 'later') return <CalendarClock className={cn(cls, 'text-fg-subtle')} aria-label="Later" />
  if (when === 'money') return <Wallet className={cn(cls, 'text-accent-strong')} aria-label="Charge" />
  if (when === 'now') return <Check className={cn(cls, 'text-ok')} aria-label="Now" />
  return <CircleDot className={cn(cls, 'text-fg-subtle')} aria-hidden="true" />
}
