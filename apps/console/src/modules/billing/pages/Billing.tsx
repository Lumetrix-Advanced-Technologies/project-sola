import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { ArrowRight, Bell, Blocks, CalendarClock, CreditCard, ExternalLink, Gift, Layers, Lock, RotateCcw, TriangleAlert, Undo2, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, isModular, returnResult, type BillingProvider, type CheckoutReturnResult, type Invoice, type Subscription } from '@owletly/sdk/modules/billing'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, EmptyState, IconButton, Money, Skeleton, SuccessBurst, buttonClass, cn, formatMoney, useToast } from '@owletly/ui'
import { BillingPage, IncludedProducts, PlanName, SubscriptionStatusPill } from '../components/bits'
import { InvoiceTable } from '../components/InvoiceTable'
import { TaxDetails } from '../components/TaxDetails'
import { DunningTrack, PeriodRuler } from '../components/Tracks'
import { TokenSummary } from '../components/TokenSummary'
import { OwnerGate, PayButton } from '../components/PayButton'
import { CardPaySection } from '../components/CardContingency'
import { ITEM_STATUS, RAIL_TEXT, REFUND_STATUS, RETURN_TEXT, billedBy, intervalText, limitRows, refundReasonText } from '../lib/labels'
import { goTo, useBillingRefunds, useModuleCatalog, usePayInvoice, usePlans, useRefreshBilling, useSubscription } from '../lib/queries'
import { holdsBoughtTiers, itemName, linesBuyTiers } from '../lib/tiers'
import { railPayText } from '../lib/pay'
import { bannerText, bannerTone } from '../lib/state'
import { isCardSubscribed } from '../lib/plan'
import { cardOffered } from '../lib/card'
import { ModeBadge } from '../../payments/components/bits'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice, problemMessage } from '../../payments/lib/problem'
import { formatWhen, When } from '../../payments/lib/time'

/** Plan & billing: the workspace's owletly plan, what is due, how it is paid, invoices and reminders. */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const sub = useSubscription(allowed)
  const returned = useReturnResult()

  if (!ws.loading && !allowed) {
    return (
      <BillingPage title="Plan & billing">
        <EmptyState
          icon={<Lock />}
          title="Billing is for the owner, admins and accountants"
          description="Your role does not include the workspace's Owletly plan and invoices. Ask the workspace owner if you need them."
        />
      </BillingPage>
    )
  }

  return (
    <BillingPage
      title="Plan & billing"
      description="Your Owletly plan, what is due and how you pay for it."
      meta={sub.data ? <ModeBadge mode={sub.data.provider_mode} withHint /> : null}
    >
      {returned}
      {sub.error ? <ProblemNotice error={sub.error} onRetry={() => void sub.refetch()} /> : null}
      {sub.isPending || ws.loading ? <LoadingState /> : sub.data ? <Loaded sub={sub.data} /> : null}
    </BillingPage>
  )
}

function LoadingState() {
  return (
    <>
      <Skeleton className="h-56 w-full rounded-xl" />
      <div className="grid gap-6 lg:grid-cols-2">
        <Skeleton className="h-40 w-full" />
        <Skeleton className="h-40 w-full" />
      </div>
    </>
  )
}

/** `?result=paid|active|…&invoice=` after a provider page: say what happened, refetch, then clean the URL. */
function useReturnResult() {
  const location = useLocation()
  const navigate = useNavigate()
  const refresh = useRefreshBilling()
  // read once on arrival; the effect below only refetches and cleans the URL
  const [shown, setShown] = useState(() => {
    const r = returnResult(location.search) as { result?: CheckoutReturnResult; invoiceId?: string }
    return r.result && RETURN_TEXT[r.result] ? r : null
  })
  const done = useRef(false)
  useEffect(() => {
    if (done.current || !shown) return
    done.current = true
    void refresh()
    navigate({ pathname: location.pathname, search: '' }, { replace: true })
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  if (!shown?.result) return null
  const t = RETURN_TEXT[shown.result]
  return (
    <div
      role="status"
      className={cn(
        'flex items-start gap-3 rounded-lg border px-4 py-3 text-sm',
        t.tone === 'ok' && 'border-ok/30 bg-ok/8',
        t.tone === 'down' && 'border-down/25 bg-down/6',
        t.tone === 'info' && 'border-info/25 bg-info/6',
        t.tone === 'neutral' && 'border-line bg-surface-2',
      )}
    >
      {t.tone === 'ok' ? (
        // payment received: the owl hops once with a puff of feathers (rare and earned; still under reduced motion).
        // No label: this notice is already a status that reads the title.
        <SuccessBurst size={36} className="mt-0.5 shrink-0" />
      ) : null}
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{t.title}</p>
        <p className="text-fg-muted">{t.body}</p>
        {shown.invoiceId ? (
          <Link to={`/billing/invoices/${shown.invoiceId}`} className="mt-1 inline-block text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            View the invoice
          </Link>
        ) : null}
      </div>
      <IconButton size="sm" aria-label="Hide" onClick={() => setShown(null)}>
        <X />
      </IconButton>
    </div>
  )
}

/** Owner actions that may leave the console for a provider page. */
function useBillingActions() {
  const qc = useQueryClient()
  const { toast } = useToast()
  const ws = useWorkspace()
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const onError = (title: string) => (e: unknown) => toast({ tone: 'down', title, description: problemMessage(e) })
  const after = (r: { subscription: Subscription }) => qc.setQueryData(billingKeys.subscription(), r.subscription)

  const portal = useOwletlyMutation((c) => billing.portal(c), {
    onSuccess: (next) => (next.url ? goTo(next.url) : undefined),
    onError: onError('Could not open the Stripe portal'),
  })
  const cancel = useOwletlyMutation((c) => billing.cancel(c), {
    onSuccess: (r) => {
      after(r)
      void qc.invalidateQueries({ queryKey: billingKeys.plans() })
      const end = r.subscription.current_period_end ?? r.subscription.trial_end
      toast({ tone: 'ok', title: 'Cancellation scheduled', description: end ? `Your plan runs until ${fmt(end)}, then the workspace moves to the free plan.` : undefined })
    },
  })
  const resume = useOwletlyMutation((c) => billing.resume(c), {
    onSuccess: (r) => {
      if (r.next_action.type === 'redirect' && r.next_action.url) return goTo(r.next_action.url)
      after(r)
      toast({ tone: 'ok', title: 'Plan kept', description: `You stay on ${r.subscription.plan_name}.` })
    },
    onError: onError('Could not keep the plan'),
  })
  return { portal, cancel, resume }
}

function Loaded({ sub }: { sub: Subscription }) {
  const ws = useWorkspace()
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const [now] = useState(() => Date.now())
  const actions = useBillingActions()
  const [confirmCancel, setConfirmCancel] = useState(false)
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const invoices = useOwletlyQuery(billingKeys.invoices({ limit: 6 }), (c, { signal }) => billing.listInvoices(c, { limit: 6 }, { signal }))
  const dunning = useOwletlyQuery(billingKeys.dunning(), (c, { signal }) => billing.listDunning(c, { signal }), { staleTime: 60_000 })
  const plans = usePlans()
  const nameOf = (code: string) => plans.data?.find((p) => p.code === code)?.name ?? planLabel(code)

  const open = sub.open_invoice
  const bn = sub.rail === 'bkash' ? sub.plan_name_bn : undefined
  const paidPlan = sub.amount.minor > 0
  const canCancel = !sub.cancel_at_period_end && sub.status !== 'cancelled' && (paidPlan || sub.status === 'trialing')
  const unpaid = sub.status === 'past_due' || sub.status === 'grace' || sub.status === 'suspended'

  const payer = usePayInvoice(sub)
  const card = cardOffered(sub)
  const modular = isModular(sub)
  // product plans bought since the founders' approval (D-1130): the items carry tiers, the plan picker changes them
  const tiered = holdsBoughtTiers(sub)
  const catalog = useModuleCatalog()
  const moduleName = (code: string, quantity = 1) => itemName(code, catalog.data, quantity, planLabel)
  useScrollToHash(Boolean(sub))

  return (
    <>
      <StatusNotice sub={sub} owner={owner} onPay={payer.pay} pending={payer.pending} />

      <section aria-labelledby="plan-title" className="overflow-hidden rounded-xl border border-line bg-surface">
        <div className="grid lg:grid-cols-[minmax(0,1fr)_300px]">
          <div className="flex min-w-0 flex-col gap-5 px-5 py-5 sm:px-6">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="text-sm text-fg-muted">Your plan</p>
                <h2 id="plan-title" className="mt-0.5">
                  <PlanName name={sub.plan_name} nameBn={bn} className="font-display text-2xl font-semibold text-fg" />
                </h2>
              </div>
              <SubscriptionStatusPill status={sub.status} />
            </div>
            <p className="text-fg">
              {paidPlan ? (
                <>
                  <Money minor={sub.amount.minor} currency={sub.amount.currency} fraction="auto" className="font-display text-xl font-semibold" />{' '}
                  <span className="text-fg-muted">{intervalText(sub.interval)}</span>
                </>
              ) : (
                <span className="text-fg-muted">No charge</span>
              )}
            </p>
            {paidPlan || sub.status === 'trialing' ? <PeriodRuler sub={sub} now={now} timeZone={ws.timeZone} /> : null}
            {sub.pending_plan ? (
              <p className="flex items-start gap-2 text-sm text-fg">
                <CalendarClock className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                <span>
                  Changes to <span className="font-medium">{nameOf(sub.pending_plan)}</span> on{' '}
                  {sub.current_period_end ? fmt(sub.current_period_end) : 'the next renewal'}.
                </span>
              </p>
            ) : null}
            {sub.cancel_at_period_end ? (
              <p className="flex items-start gap-2 text-sm text-fg">
                <CalendarClock className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                <span>
                  Ends on {fmt(sub.current_period_end ?? sub.trial_end ?? sub.current_period_start)}. The workspace then moves to the free plan.
                </span>
              </p>
            ) : null}
            <div className="flex flex-wrap items-center gap-2">
              {modular && !tiered ? (
                <>
                  <Link to="/billing/modules" className={buttonClass({ variant: unpaid ? 'secondary' : 'primary', size: 'md' })}>
                    <Blocks aria-hidden="true" />
                    Change modules
                  </Link>
                  <Link to="/billing/products" className={buttonClass({ variant: 'ghost', size: 'md' })}>
                    Compare plans
                  </Link>
                </>
              ) : (
                <Link to="/billing/products" className={buttonClass({ variant: unpaid ? 'secondary' : 'primary', size: 'md' })}>
                  <Layers aria-hidden="true" />
                  {tiered ? 'Change plans' : 'Choose plans'}
                </Link>
              )}
              {sub.cancel_at_period_end ? (
                <OwnerGate owner={owner}>
                  <Button variant="secondary" icon={<RotateCcw />} loading={actions.resume.isPending} disabled={!owner} onClick={() => actions.resume.mutate()}>
                    Keep my plan
                  </Button>
                </OwnerGate>
              ) : canCancel ? (
                <OwnerGate owner={owner}>
                  <Button variant="ghost" disabled={!owner} onClick={() => setConfirmCancel(true)}>
                    {sub.status === 'trialing' ? 'End trial at its end date' : 'Cancel at period end'}
                  </Button>
                </OwnerGate>
              ) : null}
              {sub.rail === 'stripe' ? (
                <OwnerGate owner={owner} reason={!sub.portal_available ? 'Available once you have a card subscription.' : undefined}>
                  <Button
                    variant="ghost"
                    icon={<CreditCard />}
                    iconEnd={<ExternalLink />}
                    loading={actions.portal.isPending}
                    disabled={!owner || !sub.portal_available}
                    onClick={() => actions.portal.mutate()}
                  >
                    Card and receipts
                  </Button>
                </OwnerGate>
              ) : null}
            </div>
            {sub.issuer?.name || sub.legal_issuer ? <p className="text-xs text-fg-subtle">{billedBy(sub.issuer?.name || sub.legal_issuer)}</p> : null}
          </div>

          <aside aria-label="Next payment" className="flex flex-col gap-3 border-t border-line bg-surface-2/60 px-5 py-5 sm:px-6 lg:border-l lg:border-t-0">
            {open ? (
              <>
                <p className="text-sm text-fg-muted">
                  {unpaid
                    ? 'Overdue'
                    : (open.kind as string) === 'upgrade'
                      ? linesBuyTiers(open.lines)
                        ? 'For your plan upgrade'
                        : 'For the modules you added'
                      : open.kind === 'subscribe'
                        ? open.plan_code === 'modules'
                          ? linesBuyTiers(open.lines)
                            ? 'To start your plans'
                            : 'To start your modules'
                          : `To start ${nameOf(open.plan_code)}`
                        : 'Due now'}
                </p>
                <Money minor={open.amount_minor} currency={open.currency} fraction="auto" tabular={false} className="font-display text-3xl font-semibold text-fg" />
                <p className="text-sm text-fg-muted">
                  Invoice <Link to={`/billing/invoices/${open.id}`} className="font-mono text-xs text-fg underline decoration-line-strong underline-offset-4">{open.number}</Link>, due{' '}
                  <When value={open.due_at} timeZone={ws.timeZone} format="date" />
                </p>
                <PayButton invoice={open} owner={owner} sub={sub} pending={payer.pending} onPay={(p) => payer.pay(open, p)} />
                {card ? (
                  <a href="#card-pay" className="text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                    Or pay by card (Visa / Mastercard)
                  </a>
                ) : null}
              </>
            ) : sub.next_invoice && !sub.cancel_at_period_end ? (
              <>
                <p className="text-sm text-fg-muted">{sub.collection === 'provider_managed' ? 'Next charge' : 'Next invoice'}</p>
                <Money minor={sub.next_invoice.amount.minor} currency={sub.next_invoice.amount.currency} fraction="auto" tabular={false} className="font-display text-3xl font-semibold text-fg" />
                <p className="text-sm text-fg-muted">
                  on <When value={sub.next_invoice.date} timeZone={ws.timeZone} format="date" />
                  {sub.next_invoice.plan !== sub.plan ? `, for ${nameOf(sub.next_invoice.plan)}` : ''}
                </p>
              </>
            ) : (
              <>
                <p className="text-sm text-fg-muted">Next payment</p>
                <p className="font-display text-xl font-semibold text-fg">Nothing due</p>
              </>
            )}
            <div className="mt-auto border-t border-line pt-3 text-sm text-fg-muted">
              <p className="font-medium text-fg">Paid by {railPayText(sub.rail, sub)}</p>
              <p>{sub.collection_notice?.text || RAIL_TEXT[sub.rail]?.long}</p>
              {sub.collection_notice?.vds ? <p className="mt-1">{sub.collection_notice.vds}</p> : null}
            </div>
          </aside>
        </div>
      </section>

      <TokenSummary />

      {sub.card_contingency ? (
        <div id="card-pay" className="scroll-mt-6">
          <CardPaySection sub={sub} plans={plans.data} owner={owner} walletIssuer={sub.card_contingency.active ? undefined : sub.issuer?.name || sub.legal_issuer} />
        </div>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader
            title={tiered ? 'Your plans' : modular ? 'Your modules' : 'What your plan includes'}
            actions={
              <Link to={tiered ? '/billing/products' : '/billing/modules'} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                {modular ? 'Change' : 'See modules'} <ArrowRight aria-hidden="true" />
              </Link>
            }
          />
          <CardBody className="flex flex-col gap-4">
            {sub.pilot ? (
              <p className="flex items-start gap-2 rounded-md bg-ok/8 px-3 py-2 text-sm text-fg">
                <Gift className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
                {sub.pilot.charging
                  ? `Pilot: ${Math.round(sub.pilot.discount_bps / 100)}% off until ${fmt(sub.pilot.until)}.`
                  : `Pilot: free until ${fmt(sub.pilot.until)}.`}
              </p>
            ) : null}
            {modular && sub.items?.length ? (
              <ul className="flex flex-col divide-y divide-line" aria-label={tiered ? 'Plans you pay for' : 'Modules in your plan'}>
                {sub.items.map((i) => {
                  const st = ITEM_STATUS[i.status]
                  return (
                    <li key={i.code} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
                      <span className="min-w-0 text-fg">{moduleName(i.code, i.quantity ?? 1)}</span>
                      <span className="flex items-center gap-2">
                        <Money minor={i.unit_amount_minor} currency={i.currency} fraction="auto" className="text-fg-muted" />
                        <Badge tone={st.tone}>{i.status === 'removing' && i.remove_at ? `Ends ${fmt(i.remove_at)}` : st.label}</Badge>
                      </span>
                    </li>
                  )
                })}
                {(sub.switched_off ?? []).map((code) => (
                  <li key={code} className="flex items-center justify-between gap-2 py-2 text-sm">
                    <span className="text-fg-muted">{moduleName(code)}</span>
                    <Badge tone="neutral">Switched off (free)</Badge>
                  </li>
                ))}
              </ul>
            ) : (
              <IncludedProducts modules={sub.entitlements.modules} />
            )}
            <dl className="grid grid-cols-2 gap-3">
              {limitRows(sub.entitlements.limits).map((l) => (
                <div key={l.key} className="rounded-md bg-surface-2 px-3 py-2">
                  <dt className="text-xs text-fg-subtle">{l.label}</dt>
                  <dd className="font-display text-md font-semibold text-fg tabular-nums">{l.value === null ? 'Unlimited' : l.value.toLocaleString('en-US')}</dd>
                </div>
              ))}
            </dl>
          </CardBody>
        </Card>
        <Notices sub={sub} />
      </div>

      <Card>
        <CardHeader
          title="Invoices"
          actions={
            <Link to="/billing/invoices" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              All invoices <ArrowRight aria-hidden="true" />
            </Link>
          }
        />
        {invoices.error ? (
          <CardBody>
            <ProblemNotice error={invoices.error} compact onRetry={() => void invoices.refetch()} />
          </CardBody>
        ) : (
          <InvoiceTable className="rounded-none border-x-0 border-b-0" rows={invoices.data?.data} loading={invoices.isPending} timeZone={ws.timeZone} />
        )}
      </Card>

      <Refunds timeZone={ws.timeZone} />

      <TaxDetails owner={owner} />

      {dunning.data && dunning.data.length ? (
        <Card>
          <CardHeader title="Reminders and account changes" description="What Owletly did about unpaid invoices, newest first." />
          <CardBody>
            <ul className="divide-y divide-line">
              {dunning.data.slice(0, 10).map((d) => (
                <li key={d.id} className="flex items-baseline justify-between gap-3 py-2 text-sm">
                  <span className="text-fg">{DUNNING_TEXT[d.kind] ?? d.kind}</span>
                  <When value={d.occurred_at} timeZone={ws.timeZone} className="whitespace-nowrap text-xs text-fg-subtle" />
                </li>
              ))}
            </ul>
          </CardBody>
        </Card>
      ) : null}

      <ConfirmDialog
        open={confirmCancel}
        onClose={() => setConfirmCancel(false)}
        title={sub.status === 'trialing' ? 'End the trial at its end date?' : 'Cancel at the end of this period?'}
        description={
          sub.status === 'trialing'
            ? `Your trial runs until ${sub.trial_end ? fmt(sub.trial_end) : 'its end date'}, then the workspace moves to the free plan.`
            : `Your plan stays active until ${sub.current_period_end ? fmt(sub.current_period_end) : 'the end of this period'}. Then the workspace moves to the free plan and nothing more is charged. You can keep the plan any time before then.`
        }
        confirmLabel={sub.status === 'trialing' ? 'End trial on time' : 'Cancel at period end'}
        cancelLabel="Keep plan"
        tone="danger"
        onConfirm={async () => {
          try {
            await actions.cancel.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </>
  )
}

/** `/billing#tax-details` (from the card dialog) or `#card-pay`: scroll there once the page has rendered. */
function useScrollToHash(ready: boolean) {
  const { hash } = useLocation()
  useEffect(() => {
    if (!ready || !hash) return
    const el = document.getElementById(hash.slice(1))
    el?.scrollIntoView?.({ block: 'start' })
  }, [ready, hash])
}

/** Money Owletly owes back (a duplicate payment): refunded to the paying wallet or card unless the owner asked in writing for a credit (P2-09). */
function Refunds({ timeZone }: { timeZone: string }) {
  const refunds = useBillingRefunds()
  const rows = refunds.data ?? []
  if (!rows.length) return null
  return (
    <Card>
      <CardHeader
        title="Refunds"
        description="Money you paid twice goes back to the wallet or card that paid it. Prefer a credit on your next invoice? Ask Owletly support in writing."
      />
      <CardBody>
        <ul className="divide-y divide-line">
          {rows.map((r) => {
            const st = REFUND_STATUS[r.status] ?? { tone: 'neutral' as const, label: r.status, text: '' }
            return (
              <li key={r.id} className="flex flex-wrap items-start justify-between gap-3 py-3 text-sm">
                <div className="flex min-w-0 items-start gap-2.5">
                  <Undo2 className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                  <div className="min-w-0">
                    <p className="font-medium text-fg">{refundReasonText(r.reason)}</p>
                    <p className="text-fg-muted">{st.text}</p>
                    <p className="text-xs text-fg-subtle">
                      {r.provider === 'simulator' ? 'Test payment' : r.provider === 'stripe' ? 'Card' : r.provider === 'nagad' ? 'Nagad' : 'bKash'} ·{' '}
                      <When value={r.created_at} timeZone={timeZone} format="date" />
                      {r.invoice_id ? (
                        <>
                          {' · '}
                          <Link to={`/billing/invoices/${r.invoice_id}`} className="underline underline-offset-4">
                            invoice
                          </Link>
                        </>
                      ) : null}
                    </p>
                  </div>
                </div>
                <span className="flex items-center gap-2">
                  <Money minor={r.amount_minor} currency={r.currency} fraction="auto" className="font-medium text-fg" />
                  <Badge tone={st.tone}>{st.label}</Badge>
                </span>
              </li>
            )
          })}
        </ul>
      </CardBody>
    </Card>
  )
}

const DUNNING_TEXT: Record<string, string> = {
  reminder: 'Payment reminder sent',
  past_due: 'Invoice became overdue',
  grace: 'Final notice sent',
  suspended: 'Workspace suspended for non-payment',
  suspension_skipped: 'Suspension skipped by Owletly',
  reactivated: 'Workspace reactivated',
  payment_failed: 'A payment attempt failed',
  trial_ending: 'Trial ending reminder sent',
  trial_ended: 'Trial ended',
}

function planLabel(code: string): string {
  return code.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase())
}

/** The billing state in words, with the dunning track when something is unpaid. */
function StatusNotice({
  sub,
  owner,
  onPay,
  pending,
}: {
  sub: Subscription
  owner: boolean
  onPay: (inv: Invoice, provider?: BillingProvider) => void
  pending: BillingProvider | '' | null
}) {
  const ws = useWorkspace()
  const b = sub.banner
  if (!b || b.state === 'none' || b.state === 'cancel_scheduled') return null
  const tone = bannerTone(b)
  const cardSubscribed = isCardSubscribed(sub)
  const text =
    cardSubscribed && b.state === 'trial' && b.trial_end && sub.next_invoice
      ? `Your free trial runs until ${formatWhen(b.trial_end, 'date', ws.timeZone)}. Then Stripe charges your card ${formatMoney(sub.next_invoice.amount.minor, { currency: sub.next_invoice.amount.currency, fraction: 'auto' })} ${intervalText(sub.interval)}.`
      : bannerText(b, (iso) => formatWhen(iso, 'date', ws.timeZone))
  if (!text) return null
  const unpaid = ['invoice_due', 'past_due', 'grace', 'suspended'].includes(b.state)
  const Icon = b.state === 'suspended' ? Lock : tone === 'info' ? CalendarClock : TriangleAlert
  return (
    <section
      aria-label="Billing status"
      className={cn(
        'rounded-xl border px-5 py-4',
        tone === 'down' && 'border-down/25 bg-down/6',
        tone === 'degraded' && 'border-degraded/30 bg-degraded/6',
        tone === 'info' && 'border-line bg-accent-soft/50',
      )}
    >
      <div className="flex flex-wrap items-start gap-3">
        <Icon className={cn('mt-0.5 size-5 shrink-0', tone === 'down' ? 'text-down' : tone === 'degraded' ? 'text-degraded' : 'text-accent-strong')} aria-hidden="true" />
        <p className="min-w-0 flex-1 basis-64 text-sm text-fg">{text}</p>
        {unpaid && sub.open_invoice ? (
          <PayButton invoice={sub.open_invoice} owner={owner} sub={sub} pending={pending} onPay={(p) => onPay(sub.open_invoice!, p)} size="sm" />
        ) : (b.state === 'trial_ending' || b.state === 'trial') && !cardSubscribed ? (
          <Link to="/billing/products" className={buttonClass({ size: 'sm', variant: 'primary' })}>
            Choose plans
          </Link>
        ) : null}
      </div>
      {unpaid ? (
        <div className="mt-4 sm:pl-8">
          <DunningTrack sub={sub} timeZone={ws.timeZone} />
        </div>
      ) : null}
    </section>
  )
}

function Notices({ sub }: { sub: Subscription }) {
  const ws = useWorkspace()
  const qc = useQueryClient()
  const dismiss = useOwletlyMutation((c, id: string) => billing.dismissNotification(c, id), {
    onSuccess: () => void qc.invalidateQueries({ queryKey: billingKeys.subscription() }),
  })
  const list = sub.notifications ?? []
  return (
    <Card>
      <CardHeader title="Notices" description={list.length ? undefined : 'No billing notices. Reminders about invoices and your trial appear here.'} />
      {list.length ? (
        <CardBody>
          <ul className="divide-y divide-line">
            {list.map((n) => (
              <li key={n.id} className="flex items-start gap-3 py-2.5">
                <Bell
                  className={cn('mt-0.5 size-4 shrink-0', n.severity === 'critical' ? 'text-down' : n.severity === 'warning' ? 'text-degraded' : 'text-fg-subtle')}
                  aria-hidden="true"
                />
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium text-fg">{n.title}</p>
                  <p className="break-words text-sm text-fg-muted">{n.body}</p>
                  <When value={n.created_at} timeZone={ws.timeZone} format="relative" className="text-xs text-fg-subtle" />
                </div>
                <IconButton size="sm" aria-label={`Dismiss: ${n.title}`} loading={dismiss.isPending && dismiss.variables === n.id} onClick={() => dismiss.mutate(n.id)}>
                  <X />
                </IconButton>
              </li>
            ))}
          </ul>
        </CardBody>
      ) : null}
    </Card>
  )
}
