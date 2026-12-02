import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { ArrowLeft, Check, ExternalLink } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { newIdempotencyKey } from '@sola/sdk'
import { useSolaMutation } from '@sola/sdk/react'
import { billing, billingKeys, type BillingProvider, type CheckoutResult, type Plan, type Subscription } from '@sola/sdk/modules/billing'
import { Badge, Button, Dialog, EmptyState, Money, Skeleton, cn, useToast } from '@sola/ui'
import { BillingPage, IncludedProducts, PlanName } from '../components/bits'
import { OWNER_ONLY, OwnerGate } from '../components/PayButton'
import { intervalText, limitRows } from '../lib/labels'
import { planEffect, resultMessage, type PlanEffect } from '../lib/plan'
import { goTo, usePlans, useSubscription } from '../lib/queries'
import { payChoice } from '../lib/pay'
import { ModeBadge } from '../../payments/components/bits'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'

/** Plan picker: the catalog in the workspace's billing currency; choosing a plan says what happens before it does. */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const sub = useSubscription(allowed)
  const plans = usePlans(allowed)
  const [picked, setPicked] = useState<Plan | null>(null)
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)

  const crumbs = (
    <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Plan &amp; billing
    </Link>
  )
  const anyPlaceholder = plans.data?.some((p) => p.placeholder)
  const currency = plans.data?.[0]?.amount.currency ?? sub.data?.currency

  return (
    <BillingPage
      width="wide"
      crumbs={crumbs}
      title="Choose a plan"
      description={
        sub.data
          ? `Prices in ${currency}, ${sub.data.rail === 'bkash' ? 'paid by bKash or Nagad each month' : 'paid by card through Stripe'}. You can change or cancel at any time.`
          : 'Every plan includes books, stock, CRM, sales and online payments.'
      }
      meta={sub.data ? <ModeBadge mode={sub.data.provider_mode} withHint /> : null}
    >
      {!ws.loading && !allowed ? <EmptyState title="Billing is for the owner, admins and accountants" description="Ask the workspace owner to change the plan." /> : null}
      {plans.error ? <ProblemNotice error={plans.error} onRetry={() => void plans.refetch()} /> : null}
      {sub.data && (sub.data.status === 'past_due' || sub.data.status === 'grace' || sub.data.status === 'suspended') ? (
        <p className="rounded-lg border border-degraded/30 bg-degraded/6 px-4 py-3 text-sm text-fg">
          Pay the open invoice on <Link to="/billing" className="underline underline-offset-4">Plan &amp; billing</Link> first; then you can change the plan.
        </p>
      ) : null}
      {!owner && allowed && !ws.loading ? <p className="text-sm text-fg-muted">{OWNER_ONLY}</p> : null}

      {plans.isPending || sub.isPending ? (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {Array.from({ length: 6 }, (_, i) => (
            <Skeleton key={i} className="h-72 w-full rounded-xl" />
          ))}
        </div>
      ) : plans.data && sub.data ? (
        <ul className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {plans.data.map((p) => (
            <PlanTile key={p.code} plan={p} sub={sub.data!} owner={owner} fmt={fmt} onChoose={() => setPicked(p)} />
          ))}
        </ul>
      ) : null}

      {anyPlaceholder ? <p className="text-xs text-fg-subtle">Prices marked &ldquo;not final&rdquo; may change before launch in your country; you are told before any change applies.</p> : null}

      {picked && sub.data ? <ChooseDialog plan={picked} sub={sub.data} effect={planEffect(sub.data, picked, fmt)} onClose={() => setPicked(null)} fmt={fmt} plans={plans.data ?? []} /> : null}
    </BillingPage>
  )
}

function PlanTile({ plan, sub, owner, fmt, onChoose }: { plan: Plan; sub: Subscription; owner: boolean; fmt: (iso: string) => string; onChoose: () => void }) {
  const effect = planEffect(sub, plan, fmt)
  const isCurrent = effect.kind === 'current'
  const featured = plan.code === 'growth'
  const bn = sub.rail === 'bkash' ? plan.name_bn : undefined
  return (
    <li
      className={cn(
        'flex flex-col rounded-xl border bg-surface p-5',
        isCurrent ? 'border-fg/50 ring-1 ring-fg/20' : 'border-line',
      )}
    >
      <div className="flex items-start justify-between gap-3">
        <h2 className="min-w-0">
          <PlanName name={plan.name} nameBn={bn} className="font-display text-lg font-semibold text-fg" />
        </h2>
        <div className="flex shrink-0 flex-col items-end gap-1">
          {isCurrent || (plan.current && sub.status === 'trialing') ? <Badge tone="ok">{sub.status === 'trialing' ? 'On trial' : 'Current'}</Badge> : null}
          {plan.pending ? <Badge tone="info">Starts next cycle</Badge> : null}
          {featured && !plan.current ? <Badge tone="accent">Every product</Badge> : null}
        </div>
      </div>
      <p className="mt-3">
        <Money minor={plan.amount.minor} currency={plan.amount.currency} fraction="auto" tabular={false} className="font-display text-3xl font-semibold text-fg" />{' '}
        <span className="text-sm text-fg-muted">{plan.amount.minor === 0 ? 'forever' : intervalText(plan.interval)}</span>
      </p>
      {plan.tax_label && plan.amount.minor > 0 ? <p className="mt-1 text-xs text-fg-subtle">Price {plan.tax_label}</p> : null}
      {plan.placeholder ? <p className="mt-1 text-xs text-degraded">Price not final</p> : null}
      {plan.description ? <p className="mt-3 text-sm text-fg-muted">{plan.description}</p> : null}
      <IncludedProducts modules={plan.entitlements.modules} className="mt-4 flex flex-wrap items-center gap-x-3 gap-y-1.5" />
      <ul className="mt-4 flex flex-col gap-1.5 text-sm">
        {limitRows(plan.entitlements.limits).map((l) => (
          <li key={l.key} className="flex items-center gap-2 text-fg-muted">
            <Check className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>
              <span className="font-medium text-fg tabular-nums">{l.value === null ? 'Unlimited' : l.value.toLocaleString('en-US')}</span> {l.unit}
            </span>
          </li>
        ))}
        {plan.trial_days > 0 && sub.status !== 'trialing' && !plan.current ? (
          <li className="flex items-center gap-2 text-fg-muted">
            <Check className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
            {plan.trial_days}-day free trial for new workspaces
          </li>
        ) : null}
      </ul>
      <div className="mt-auto pt-5">
        {isCurrent ? (
          <p className="text-sm text-fg-muted">Your current plan.</p>
        ) : plan.pending ? (
          <p className="text-sm text-fg-muted">Starts on {sub.current_period_end ? fmt(sub.current_period_end) : 'the next renewal'}.</p>
        ) : (
          <OwnerGate owner={owner} reason={effect.kind === 'blocked' ? effect.text : undefined}>
            <Button
              variant={featured ? 'primary' : 'secondary'}
              fullWidth
              disabled={!owner || effect.kind === 'blocked'}
              onClick={onChoose}
              aria-label={`${effect.kind === 'keep' ? 'Keep' : 'Choose'} ${plan.name}`}
            >
              {effect.kind === 'keep' ? `Keep ${plan.name}` : `Choose ${plan.name}`}
            </Button>
          </OwnerGate>
        )}
      </div>
    </li>
  )
}

function ChooseDialog({
  plan,
  sub,
  effect,
  onClose,
  fmt,
  plans,
}: {
  plan: Plan
  sub: Subscription
  effect: PlanEffect
  onClose: () => void
  fmt: (iso: string) => string
  plans: Plan[]
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const navigate = useNavigate()
  const [key] = useState(() => newIdempotencyKey())
  const settled = sub.status !== 'trialing' && sub.status !== 'cancelled' && sub.amount.minor > 0
  // Bangladesh: the new plan's invoice is paid with the wallet the owner picks here (bKash or Nagad)
  const wallets = effect.kind === 'pay_now' ? payChoice({ rail: sub.rail }, sub) : null
  const [provider, setProvider] = useState<BillingProvider | undefined>(() => wallets?.options[0]?.provider)
  const chosen = wallets?.options.find((o) => o.provider === provider)
  const action = chosen && effect.kind === 'pay_now' ? effect.action.replace(/with bKash$/, `with ${chosen.name}`) : effect.action
  const choose = useSolaMutation(
    (c) =>
      settled
        ? billing.changePlan(c, plan.code, { idempotencyKey: key, provider })
        : billing.checkout(c, plan.code, { idempotencyKey: key, provider }),
    {
      onSuccess: (r: CheckoutResult) => {
        if (r.next_action.type === 'redirect' && r.next_action.url) {
          goTo(r.next_action.url)
          return
        }
        qc.setQueryData(billingKeys.subscription(), r.subscription)
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        const nameOf = (code: string) => plans.find((p) => p.code === code)?.name ?? code
        toast({ tone: 'ok', title: r.scheduled ? 'Plan change scheduled' : 'Plan updated', description: resultMessage(r, nameOf, fmt) })
        onClose()
        navigate('/billing')
        window.scrollTo({ top: 0 })
      },
    },
  )
  return (
    <Dialog
      open
      onClose={() => !choose.isPending && onClose()}
      title={effect.kind === 'keep' ? `Keep ${plan.name}?` : plan.code === sub.plan ? `Subscribe to ${plan.name}?` : `Switch to ${plan.name}?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={choose.isPending}>
            Cancel
          </Button>
          <Button
            variant={effect.redirects ? 'accent' : 'primary'}
            iconEnd={effect.redirects ? <ExternalLink /> : undefined}
            loading={choose.isPending}
            disabled={effect.kind === 'blocked' || effect.kind === 'current' || Boolean(wallets?.blocked)}
            onClick={() => choose.mutate()}
          >
            {action}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 text-sm">
        <p className="text-fg">{effect.text}</p>
        {wallets && wallets.options.length > 1 ? (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-xs text-fg-subtle">Pay with</legend>
            <div className="grid grid-cols-2 gap-2">
              {wallets.options.map((o) => (
                <label
                  key={o.label}
                  className={cn(
                    'flex cursor-pointer items-center gap-2.5 rounded-lg border px-3 py-2.5 text-fg transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                    provider === o.provider ? 'border-fg bg-surface-2' : 'border-line hover:border-line-strong',
                  )}
                >
                  <input type="radio" name="wallet" value={o.provider} checked={provider === o.provider} onChange={() => setProvider(o.provider)} className="accent-[var(--color-fg)]" />
                  <span className="font-medium">{o.name}</span>
                </label>
              ))}
            </div>
          </fieldset>
        ) : null}
        {wallets?.unavailable.length ? <p className="text-xs text-fg-subtle">{wallets.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}
        {effect.redirects ? (
          <p className="text-fg-muted">
            {sub.provider_mode === 'live'
              ? 'You come back here when the payment is done.'
              : 'This workspace is in test mode: the payment page is a simulation and no real money moves.'}
          </p>
        ) : null}
        {choose.error ? <ProblemNotice error={choose.error} compact /> : null}
      </div>
    </Dialog>
  )
}
