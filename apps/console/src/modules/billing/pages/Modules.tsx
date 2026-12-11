import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { ArrowLeft, CalendarClock, Check, CircleDot, ExternalLink, Gift, Layers, Lock, Plus, Sparkles, TriangleAlert, Wallet } from 'lucide-react'
import { keepPreviousData, useQueryClient, type UseQueryResult } from '@tanstack/react-query'
import { identityKeys, newIdempotencyKey, type ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  billing,
  billingKeys,
  isModular,
  type BillingInterval,
  type BillingProvider,
  type Catalog,
  type CatalogModule,
  type ModuleChange,
  type ModulesResult,
  type Quote,
  type Subscription,
} from '@owletly/sdk/modules/billing'
import { Badge, Button, EmptyState, Money, Skeleton, Switch, cn, formatMoney, useToast } from '@owletly/ui'
import { BillingPage } from '../components/bits'
import { OWNER_ONLY, OwnerGate } from '../components/PayButton'
import { catalogTaxLine, changeCopy, groupBySuite, initialSelection, isOn, ladderGives, listNames, modulePrice, requiresClosure, sameSelection, taxAside, toggle, type Selection } from '../lib/modules'
import { goTo, useModuleCatalog, useSubscription } from '../lib/queries'
import { payChoice } from '../lib/pay'
import { isUnpaid } from '../lib/plan'
import { ModeBadge } from '../../payments/components/bits'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'

/**
 * The module configurator (P2b, P2c; ADR-0026 §5): pick the modules the business uses, see the total in the
 * workspace's currency with its tax as the server's quote states it (never "tax included" when the quote carries no
 * tax: review 2), and read what changes when before anything is charged: added modules start once paid with the
 * prorated difference, removed ones end with the period, owlEDU is free and can be switched off.
 */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const sub = useSubscription(allowed)
  const catalog = useModuleCatalog(allowed)

  const crumbs = (
    <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Plan &amp; billing
    </Link>
  )
  const modular = sub.data ? isModular(sub.data) : false

  return (
    <BillingPage
      width="wide"
      crumbs={crumbs}
      title={modular ? 'Change your modules' : 'Choose your modules'}
      description={
        modular
          ? 'Pay only for what the business uses. A module you add starts as soon as you pay, charged for the rest of this period only; a module you remove keeps working until the period ends.'
          : 'Pay only for what the business uses. Pick your modules, then see your total and when they start before you pay.'
      }
      meta={
        sub.data ? (
          <span className="flex flex-wrap items-center gap-2">
            <ModeBadge mode={sub.data.provider_mode} withHint />
            {catalog.data?.status === 'proposal' && catalog.data.pricing_status !== 'approved' ? <Badge tone="degraded">Prices under review</Badge> : null}
          </span>
        ) : null
      }
    >
      {!ws.loading && !allowed ? (
        <EmptyState
          icon={<Lock />}
          title="Billing is for the owner, admins and accountants"
          description="Your role does not include the workspace's Owletly plan. Ask the workspace owner to add a module."
        />
      ) : catalog.error ? (
        <ProblemNotice error={catalog.error} onRetry={() => void catalog.refetch()} />
      ) : sub.error ? (
        <ProblemNotice error={sub.error} onRetry={() => void sub.refetch()} />
      ) : catalog.data && sub.data ? (
        <Configurator catalog={catalog.data} sub={sub.data} owner={owner} />
      ) : (
        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="flex flex-col gap-4">
            {Array.from({ length: 4 }, (_, i) => (
              <Skeleton key={i} className="h-36 w-full rounded-xl" />
            ))}
          </div>
          <Skeleton className="h-96 w-full rounded-xl" />
        </div>
      )}
    </BillingPage>
  )
}

/** A value that settles `ms` after its last change (the quote is asked for once the owner stops clicking). */
function useSettled<T>(value: T, ms = 200): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

function Configurator({ catalog, sub, owner }: { catalog: Catalog; sub: Subscription; owner: boolean }) {
  const ws = useWorkspace()
  const [params] = useSearchParams()
  const add = params.get('add')
  const start = useMemo(() => initialSelection(catalog, sub), [catalog, sub])
  const [sel, setSel] = useState<Selection>(() => initialSelection(catalog, sub, add))
  const [note, setNote] = useState<string | null>(null)
  const modular = isModular(sub)
  const settled = sub.status !== 'trialing' && sub.status !== 'cancelled' && sub.amount.minor > 0
  const intervalLocked = modular && settled
  const [interval, setInterval] = useState<BillingInterval>(intervalLocked || modular ? sub.interval : 'month')
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const nameOf = (code: string) => catalog.modules.find((m) => m.code === code)?.name ?? code
  const managed = sub.plan === 'alpha'
  const unpaid = isUnpaid(sub)

  const input = useMemo(
    () => ({ modules: [...sel.modules].sort(), switch_off: [...sel.switchOff].sort(), interval: intervalLocked ? undefined : interval }),
    [sel, interval, intervalLocked],
  )
  const asked = useSettled(input)
  const quote = useOwletlyQuery(billingKeys.quote(asked), (c, { signal }) => billing.quote(c, asked, { signal }), {
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  })
  const q = quote.data?.quote
  const preview = quote.data?.preview
  const copy = q && preview ? changeCopy(preview, q, nameOf, fmt, sub.current_period_end) : null
  // a purchase is always a change; a modular workspace changes when its selection or period does
  const changed = !modular || !sameSelection(sel, start) || (!intervalLocked && interval !== sub.interval)
  // the summary may still show the previous selection's quote for a moment: no commit until it caught up
  const stale = asked !== input

  const flip = (m: CatalogModule) => {
    const r = toggle(sel, m.code, catalog)
    setSel(r.selection)
    setNote(
      r.alsoAdded.length
        ? `${listNames(r.alsoAdded, nameOf)} ${r.alsoAdded.length === 1 ? 'was' : 'were'} added too: ${m.name} needs ${r.alsoAdded.length === 1 ? 'it' : 'them'}.`
        : r.alsoRemoved.length
          ? `${listNames(r.alsoRemoved, nameOf)} ${r.alsoRemoved.length === 1 ? 'was' : 'were'} removed too: ${r.alsoRemoved.length === 1 ? 'it needs' : 'they need'} ${m.name}.`
          : null,
    )
  }

  const groups = groupBySuite(catalog.modules)
  const yearlySaving = Math.max(0, 12 - catalog.annual_months)

  return (
    <>
      <Notices sub={sub} catalog={catalog} owner={owner} managed={managed} unpaid={unpaid} fmt={fmt} />
      <div className="grid gap-6 pb-20 lg:grid-cols-[minmax(0,1fr)_360px] lg:pb-0">
        <div className="flex min-w-0 flex-col gap-6">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <IntervalToggle value={interval} onChange={setInterval} locked={intervalLocked} saving={yearlySaving} />
            <p className="text-sm text-fg-muted">{catalogTaxLine(catalog)}</p>
          </div>

          {catalog.bundles.length ? (
            <section aria-labelledby="bundles-title" className="flex flex-col gap-3">
              <h2 id="bundles-title" className="text-sm font-medium text-fg">
                Start from a bundle
              </h2>
              <ul className="grid gap-3 sm:grid-cols-3">
                {catalog.bundles.map((b) => {
                  const picked = b.modules.every((c) => sel.modules.includes(c))
                  return (
                    <li key={b.code}>
                      <button
                        type="button"
                        onClick={() => {
                          setSel((s) => ({ ...s, modules: [...new Set([...s.modules, ...b.modules])] }))
                          setNote(`${b.name}: ${listNames(b.modules, nameOf)}.`)
                        }}
                        aria-pressed={picked}
                        className={cn(
                          'owl-press flex h-full w-full flex-col gap-1 rounded-xl border px-4 py-3 text-left outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
                          picked ? 'border-fg/40 bg-surface-2' : 'border-line bg-surface hover:border-line-strong',
                        )}
                      >
                        <span className="flex items-center justify-between gap-2">
                          <span className="font-medium text-fg">{b.name}</span>
                          {picked ? <Check className="size-4 text-ok" aria-label="Included in your selection" /> : <Plus className="size-4 text-fg-subtle" aria-hidden="true" />}
                        </span>
                        <span className="text-sm text-fg-muted">{b.description}</span>
                        <span className="mt-auto pt-1 text-sm">
                          <Money minor={b.monthly_minor} currency={catalog.currency} fraction="auto" className="font-medium text-fg" />{' '}
                          <span className="text-fg-subtle">a month, saves </span>
                          <Money minor={b.saving_minor} currency={catalog.currency} fraction="auto" className="text-ok" />
                        </span>
                      </button>
                    </li>
                  )
                })}
              </ul>
            </section>
          ) : null}

          {note ? (
            <p role="status" className="rounded-lg border border-info/25 bg-info/6 px-3 py-2 text-sm text-fg">
              {note}
            </p>
          ) : null}

          {groups.map((g) => (
            <section key={g.suite} aria-labelledby={`suite-${g.suite}`} className="flex flex-col gap-3">
              <h2 id={`suite-${g.suite}`} className="font-display text-md font-semibold text-fg">
                {g.suite}
              </h2>
              <ul className="grid gap-3 md:grid-cols-2">
                {g.modules.map((m) => (
                  <ModuleCard
                    key={m.code}
                    module={m}
                    on={isOn(m, sel)}
                    currency={catalog.currency}
                    interval={interval}
                    nameOf={nameOf}
                    sub={sub}
                    fmt={fmt}
                    disabled={!owner || managed}
                    onToggle={() => flip(m)}
                  />
                ))}
              </ul>
            </section>
          ))}
          {catalog.status === 'proposal' ? (
            <p className="text-xs text-fg-subtle">
              {catalog.pricing_status === 'approved'
                ? 'Per-module prices may change; Owletly’s prices are the plans per product. You are told before any change applies to you.'
                : 'These prices may change before Owletly starts charging for them. You are told before any change applies to you.'}
            </p>
          ) : null}
        </div>

        <aside id="summary" aria-label="Your selection" className="scroll-mt-6 lg:sticky lg:top-4 lg:self-start">
          <Summary
            sub={sub}
            catalog={catalog}
            quote={quote}
            copy={copy}
            changed={changed && !stale}
            owner={owner}
            blocked={managed || unpaid}
            sel={sel}
            interval={intervalLocked ? undefined : interval}
            nameOf={nameOf}
            fmt={fmt}
          />
        </aside>
      </div>

      {/* phones: the total stays in reach while scrolling the modules */}
      <div className="fixed inset-x-0 bottom-0 z-30 flex items-center justify-between gap-3 border-t border-line bg-surface/95 px-4 py-3 backdrop-blur lg:hidden">
        <div className="min-w-0">
          <p className="text-xs text-fg-subtle">
            {interval === 'year' ? 'A year' : 'A month'}
            {q ? `, ${taxAside(q.tax, { total: true })}` : ''}
          </p>
          {q ? <Money minor={q.total_minor} currency={q.currency} fraction="auto" className="font-display text-lg font-semibold text-fg" /> : <Skeleton className="h-6 w-24" />}
        </div>
        <a href="#summary" className="owl-press rounded-md bg-fg px-3 py-2 text-sm font-medium text-bg outline-none focus-visible:ring-2 focus-visible:ring-focus">
          Review
        </a>
      </div>
    </>
  )
}

function IntervalToggle({ value, onChange, locked, saving }: { value: BillingInterval; onChange: (v: BillingInterval) => void; locked: boolean; saving: number }) {
  const opts: Array<{ v: BillingInterval; label: string; hint?: string }> = [
    { v: 'month', label: 'Monthly' },
    { v: 'year', label: 'Yearly', hint: saving > 0 ? `${saving} months free` : undefined },
  ]
  return (
    <div className="flex flex-col gap-1">
      <div role="radiogroup" aria-label="Billing period" className="inline-flex rounded-lg border border-line bg-surface-2 p-0.5">
        {opts.map((o) => (
          <button
            key={o.v}
            type="button"
            role="radio"
            aria-checked={value === o.v}
            disabled={locked && value !== o.v}
            onClick={() => onChange(o.v)}
            className={cn(
              'flex items-center gap-1.5 rounded-md px-3 py-1.5 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus disabled:cursor-not-allowed disabled:opacity-50',
              value === o.v ? 'bg-surface font-medium text-fg shadow-xs' : 'text-fg-muted hover:text-fg',
            )}
          >
            {o.label}
            {o.hint ? <span className="rounded-full bg-ok/12 px-1.5 text-xs text-ok">{o.hint}</span> : null}
          </button>
        ))}
      </div>
      {locked ? <p className="text-xs text-fg-subtle">Monthly or yearly changes when your current period renews.</p> : null}
    </div>
  )
}

function ModuleCard({
  module: m,
  on,
  currency,
  interval,
  nameOf,
  sub,
  fmt,
  disabled,
  onToggle,
}: {
  module: CatalogModule
  on: boolean
  currency: string
  interval: BillingInterval
  nameOf: (code: string) => string
  sub: Subscription
  fmt: (iso: string) => string
  disabled: boolean
  onToggle: () => void
}) {
  const soon = m.availability !== 'available'
  const item = sub.items?.find((i) => i.code === m.code)
  const status: ReactNode =
    m.kind === 'core' ? (
      <Badge tone="neutral">Always included</Badge>
    ) : soon ? (
      <Badge tone="info">Coming soon</Badge>
    ) : item?.status === 'removing' ? (
      <Badge tone="degraded" icon={<CalendarClock aria-hidden="true" />}>
        Ends {item.remove_at ? fmt(item.remove_at) : 'with the period'}
      </Badge>
    ) : item?.status === 'scheduled' ? (
      <Badge tone="info">Starts next period</Badge>
    ) : (m.current || ladderGives(m, sub)) && m.kind === 'paid' ? (
      <Badge tone="ok">In your plan</Badge>
    ) : m.kind === 'free' ? (
      <Badge tone="ok" icon={<Gift aria-hidden="true" />}>
        Free
      </Badge>
    ) : null
  const label = m.kind === 'free' ? `${m.name}: ${on ? 'on' : 'off'}` : `${m.name}: ${on ? 'in your selection' : 'not selected'}`
  return (
    <li
      className={cn(
        'flex flex-col gap-2 rounded-xl border bg-surface p-4 transition-colors',
        on && m.kind !== 'core' ? 'border-fg/35 ring-1 ring-fg/10' : 'border-line',
        soon && 'opacity-75',
      )}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="font-medium text-fg">{m.name}</h3>
          {m.name_bn && currency === 'BDT' ? (
            <p lang="bn" className="font-bengali text-[14px] leading-[1.6] text-fg-muted">
              {m.name_bn}
            </p>
          ) : null}
        </div>
        {m.kind === 'core' ? (
          <CircleDot className="mt-0.5 size-5 shrink-0 text-fg-subtle" aria-hidden="true" />
        ) : (
          <Switch checked={on} onCheckedChange={onToggle} disabled={disabled || soon} aria-label={label} tone="ok" />
        )}
      </div>
      {m.description ? <p className="text-sm text-fg-muted">{m.description}</p> : null}
      {m.requires.length ? <p className="text-xs text-fg-subtle">Needs {listNames(m.requires, nameOf)}; it is added with it.</p> : null}
      <div className="mt-auto flex flex-wrap items-center justify-between gap-2 pt-1">
        <p className="text-sm">
          <span className={cn('font-medium tabular-nums', m.kind === 'free' ? 'text-ok' : 'text-fg')}>{modulePrice(m, currency, interval)}</span>
          {m.kind !== 'free' ? <span className="text-fg-subtle"> {interval === 'year' ? 'a year' : 'a month'}</span> : <span className="text-fg-subtle">{/switch it off/i.test(m.description ?? '') ? ' on every plan' : ' on every plan; switch it off if you do not need it'}</span>}
        </p>
        {status}
      </div>
    </li>
  )
}

function Notices({
  sub,
  catalog,
  owner,
  managed,
  unpaid,
  fmt,
}: {
  sub: Subscription
  catalog: Catalog
  owner: boolean
  managed: boolean
  unpaid: boolean
  fmt: (iso: string) => string
}) {
  const out: ReactNode[] = []
  if (managed) {
    out.push(
      <Callout key="managed" icon={<Sparkles />} tone="info" title="Every module is included in the alpha">
        Owletly&rsquo;s team manages this workspace&rsquo;s plan while the alpha runs, so nothing is charged. You can see what each module will cost; changes are made by the team.
      </Callout>,
    )
  } else if (unpaid) {
    out.push(
      <Callout key="unpaid" icon={<TriangleAlert />} tone="warn" title="Pay the open invoice first">
        Your modules can change once the open invoice on{' '}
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
          ? `${Math.round(sub.pilot.discount_bps / 100)}% off every module until ${fmt(sub.pilot.until)}. The summary shows the discount.`
          : `Your modules are free until ${fmt(sub.pilot.until)}. Pick what you use now; you are told before anything is charged.`}
      </Callout>,
    )
  } else if (catalog.pilot) {
    out.push(
      <Callout key="pilot" icon={<Gift />} tone="ok" title="Pilot pricing">
        Pilot terms apply to this workspace; the summary shows them.
      </Callout>,
    )
  }
  // the founders approved the plans per product (D-1130): they are Owletly's prices; modules stay for who pays per module
  if (catalog.pricing_status === 'approved' && catalog.products?.length) {
    out.push(
      <Callout key="plans" icon={<Layers />} tone="info" title="Owletly now sells a plan per product">
        Each product has a Free start, Pay as you go and monthly plans with action tokens included.{' '}
        <Link to="/billing/products" className="underline underline-offset-4">
          Compare plans
        </Link>
        . Your modules keep working as they are.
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

function Summary({
  sub,
  catalog,
  quote,
  copy,
  changed,
  owner,
  blocked,
  sel,
  interval,
  nameOf,
  fmt,
}: {
  sub: Subscription
  catalog: Catalog
  quote: UseQueryResult<{ quote: Quote; preview: ModuleChange }, ProblemError>
  copy: ReturnType<typeof changeCopy> | null
  changed: boolean
  owner: boolean
  blocked: boolean
  sel: Selection
  interval?: BillingInterval
  nameOf: (code: string) => string
  fmt: (iso: string) => string
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const navigate = useNavigate()
  const q = quote.data?.quote
  const preview = quote.data?.preview
  // Bangladesh: an invoice paid now is paid with the wallet the owner picks (bKash or Nagad)
  const wallets = copy?.pays && sub.rail === 'bkash' ? payChoice({ rail: 'bkash' }, sub) : null
  const [provider, setProvider] = useState<BillingProvider | undefined>(undefined)
  const chosen = provider ?? wallets?.options[0]?.provider
  // a new selection is a new request (the server voids the open invoice of the old one): the key follows the selection
  const sig = JSON.stringify([[...sel.modules].sort(), [...sel.switchOff].sort(), interval ?? ''])
  const [keyed, setKeyed] = useState(() => ({ sig, key: newIdempotencyKey() }))
  if (keyed.sig !== sig) setKeyed({ sig, key: newIdempotencyKey() })
  const key = keyed.key
  const save = useOwletlyMutation(
    (c) => billing.setModules(c, { modules: sel.modules, switch_off: sel.switchOff, interval, provider: chosen }, { idempotencyKey: key }),
    {
      onSuccess: (r: ModulesResult) => {
        if (r.next_action.type === 'redirect' && r.next_action.url) {
          goTo(r.next_action.url)
          return
        }
        qc.setQueryData(billingKeys.subscription(), r.subscription)
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        // the nav reflects the new modules (locked ones show what they unlock)
        void qc.invalidateQueries({ queryKey: identityKeys.me() })
        const c = r.change
        const title = c.kind === 'scheduled' ? 'Change scheduled' : c.removed.length && !c.added.length ? 'Modules will end with the period' : 'Modules updated'
        const desc =
          c.kind === 'scheduled'
            ? `Your modules start ${c.starts_at ? `on ${fmt(c.starts_at)}` : 'at your next renewal'}.`
            : c.removed.length
              ? `${listNames(c.removed, nameOf)} ${c.removed.length === 1 ? 'ends' : 'end'} on ${c.remove_at ? fmt(c.remove_at) : 'the period end'}.`
              : c.added.length
                ? `${listNames(c.added, nameOf)} ${c.added.length === 1 ? 'is' : 'are'} ready to use.`
                : undefined
        toast({ tone: 'ok', title, description: desc })
        navigate('/billing')
        window.scrollTo?.({ top: 0 })
      },
    },
  )
  // the server marks lines it added (`required`); the configurator adds them itself, so it names the picked module that needs one
  const neededBy = (l: { code: string; reason: string; required_by?: string }) =>
    l.reason === 'required' && l.required_by ? l.required_by : sel.modules.find((m) => m !== l.code && requiresClosure(m, catalog).includes(l.code))
  const disabled = !owner || blocked || !copy || copy.nothing || !changed || Boolean(wallets?.blocked) || quote.isFetching
  const per = q?.interval === 'year' ? 'a year' : 'a month'

  return (
    <section className="flex flex-col overflow-hidden rounded-xl border border-line bg-surface">
      <header className="border-b border-line px-5 py-4">
        <h2 className="font-display text-md font-semibold text-fg">Your selection</h2>
        <p className="text-sm text-fg-muted">{catalog.issuer ? `Billed by ${catalog.issuer}` : null}</p>
      </header>
      {quote.error && !q ? (
        <div className="p-5">
          <ProblemNotice error={quote.error} compact onRetry={() => void quote.refetch()} />
        </div>
      ) : !q ? (
        <div className="flex flex-col gap-3 p-5">
          <Skeleton className="h-5 w-full" />
          <Skeleton className="h-5 w-4/5" />
          <Skeleton className="h-10 w-1/2" />
        </div>
      ) : (
        <div className={cn('flex flex-col gap-4 p-5 transition-opacity', quote.isFetching && 'opacity-70')} aria-busy={quote.isFetching}>
          <ul className="flex flex-col gap-2 text-sm">
            {q.lines.map((l) => (
              <li key={l.code} className="flex items-baseline justify-between gap-3">
                <span className="min-w-0">
                  <span className="text-fg">{l.name}</span>
                  {neededBy(l) ? <span className="block text-xs text-fg-subtle">needed by {nameOf(neededBy(l)!)}</span> : null}
                  {l.bundle ? <span className="block text-xs text-ok">in the {q.bundle?.name ?? 'bundle'}</span> : null}
                </span>
                {l.kind === 'free' ? (
                  <span className="text-ok">Free</span>
                ) : (
                  <span className="text-right">
                    {l.list_minor !== l.amount_minor ? (
                      <Money minor={l.list_minor} currency={q.currency} fraction="auto" className="mr-1.5 text-xs text-fg-subtle line-through" />
                    ) : null}
                    <Money minor={l.amount_minor} currency={q.currency} fraction="auto" className="text-fg" />
                  </span>
                )}
              </li>
            ))}
            {q.switched_off.map((code) => (
              <li key={code} className="flex items-baseline justify-between gap-3 text-fg-subtle">
                <span>{nameOf(code)}</span>
                <span>Switched off</span>
              </li>
            ))}
          </ul>
          {q.bundle_saving_minor > 0 || q.pilot_discount_minor > 0 ? (
            <dl className="flex flex-col gap-1 border-t border-line pt-3 text-sm">
              {q.bundle_saving_minor > 0 ? (
                <div className="flex justify-between gap-3">
                  <dt className="text-fg-muted">{q.bundle ? `${q.bundle.name} saves` : 'Bundle saves'}</dt>
                  <dd>
                    <Money minor={-q.bundle_saving_minor} currency={q.currency} fraction="auto" className="text-ok" />
                  </dd>
                </div>
              ) : null}
              {q.pilot_discount_minor > 0 ? (
                <div className="flex justify-between gap-3">
                  <dt className="text-fg-muted">Pilot discount</dt>
                  <dd>
                    <Money minor={-q.pilot_discount_minor} currency={q.currency} fraction="auto" className="text-ok" />
                  </dd>
                </div>
              ) : null}
            </dl>
          ) : null}
          <div className="border-t border-line pt-3">
            <p className="flex items-baseline justify-between gap-3">
              <span className="text-sm text-fg-muted">Total {per}</span>
              <Money minor={q.total_minor} currency={q.currency} fraction="auto" tabular={false} className="font-display text-3xl font-semibold text-fg" />
            </p>
            <p className="mt-0.5 text-right text-xs text-fg-subtle">
              {q.tax.label ? `${q.tax.label[0]!.toUpperCase()}${q.tax.label.slice(1)}` : q.tax.inclusive ? 'Tax included' : 'No tax'}
              {q.tax_minor > 0 ? ` (${formatMoney(q.tax_minor, { currency: q.currency, fraction: 'auto' })})` : ''}
              {q.interval === 'year' ? ` · ${formatMoney(q.monthly_minor, { currency: q.currency, fraction: 'auto' })} a month` : ''}
            </p>
            {!q.tax.verified_by_adviser ? <p className="mt-1 text-right text-xs text-fg-subtle">Tax rate not yet confirmed by a tax adviser.</p> : null}
          </div>

          {copy && preview ? (
            <div className="rounded-lg bg-surface-2 px-3.5 py-3">
              <h3 className="mb-2 text-xs font-medium uppercase tracking-wide text-fg-subtle">What changes when</h3>
              <ul className="flex flex-col gap-2 text-sm">
                {copy.lines.map((l, i) => (
                  <li key={i} className="flex items-start gap-2">
                    <WhenIcon when={l.when} />
                    <span className="text-fg">{l.text}</span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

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
                    <input type="radio" name="modules-pay-with" checked={chosen === o.provider} onChange={() => setProvider(o.provider)} className="accent-[var(--color-fg)]" />
                    {o.name}
                  </label>
                ))}
              </div>
            </fieldset>
          ) : null}
          {wallets?.unavailable.length ? <p className="text-xs text-fg-subtle">{wallets.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}

          {save.error ? <ProblemNotice error={save.error} compact /> : null}
          <OwnerGate owner={owner} reason={blocked ? 'Not available for this workspace right now.' : undefined}>
            <Button
              variant={copy?.pays ? 'accent' : 'primary'}
              fullWidth
              icon={copy?.pays ? <Wallet /> : undefined}
              iconEnd={copy?.pays ? <ExternalLink /> : undefined}
              loading={save.isPending}
              disabled={disabled}
              onClick={() => save.mutate()}
            >
              {copy && !copy.nothing ? copy.action : 'No changes yet'}
            </Button>
          </OwnerGate>
          {copy?.pays ? (
            <p className="text-xs text-fg-subtle">
              {sub.provider_mode === 'live'
                ? 'You come back here when the payment is done.'
                : 'Test mode: the payment page is a simulation and no real money moves.'}
            </p>
          ) : null}
        </div>
      )}
    </section>
  )
}

function WhenIcon({ when }: { when: 'now' | 'later' | 'money' | 'none' }) {
  const cls = 'mt-0.5 size-4 shrink-0'
  if (when === 'later') return <CalendarClock className={cn(cls, 'text-fg-subtle')} aria-label="Later" />
  if (when === 'money') return <Wallet className={cn(cls, 'text-accent-strong')} aria-label="Charge" />
  if (when === 'now') return <Check className={cn(cls, 'text-ok')} aria-label="Now" />
  return <CircleDot className={cn(cls, 'text-fg-subtle')} aria-hidden="true" />
}
