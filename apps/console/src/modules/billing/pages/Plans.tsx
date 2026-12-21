import { useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { ArrowLeft, Check, ExternalLink } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { billing, billingKeys, type BillingProvider, type CheckoutResult, type Plan, type Subscription } from '@owletly/sdk/modules/billing'
import { Badge, Button, Dialog, EmptyState, Money, Skeleton, buttonClass, cn, useToast } from '@owletly/ui'
import { BillingPage, IncludedProducts, PlanName } from '../components/bits'
import { OWNER_ONLY, OwnerGate } from '../components/PayButton'
import { intervalText, limitRows } from '../lib/labels'
import { planEffect, resultMessage, type PlanEffect } from '../lib/plan'
import { goTo, usePlans, useSubscription } from '../lib/queries'
import { payChoice } from '../lib/pay'
import { cardOffered, cardPriceText, planCardPrice } from '../lib/card'
import { CardCheckoutBody, useCardCheckout } from '../components/CardContingency'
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
  // Bangladesh card contingency: `?pay=card` (from Plan & billing) preselects the card in the dialog
  const [search] = useSearchParams()
  const card = cardOffered(sub.data)
  const preferCard = card && search.get('pay') === 'card'

  const crumbs = (
    <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Plan &amp; billing
    </Link>
  )
  // the per-module plan is chosen in the configurator (the API refuses it here: 422 choose_modules)
  const ladder = plans.data?.filter((p) => p.code !== 'modules')
  const anyPlaceholder = ladder?.some((p) => p.placeholder)
  const currency = plans.data?.[0]?.amount.currency ?? sub.data?.currency

  return (
    <BillingPage
      width="wide"
      crumbs={crumbs}
      title="Choose a plan"
      description={
        sub.data
          ? `Prices in ${currency}, ${sub.data.rail === 'bkash' ? 'paid by bKash or Nagad each month' : 'paid by card through Stripe'}.${
              card && sub.data.card_contingency ? ` You can also pay by card in ${sub.data.card_contingency.currency}, billed by ${sub.data.card_contingency.issuer}.` : ''
            } You can change or cancel at any time.`
          : 'Every plan includes books, stock, CRM, sales and online payments.'
      }
      meta={sub.data ? <ModeBadge mode={sub.data.provider_mode} withHint /> : null}
    >
      {!ws.loading && !allowed ? <EmptyState title="Billing is for the owner, admins and accountants" description="Ask the workspace owner to change the plan." /> : null}
      {plans.error ? <ProblemNotice error={plans.error} onRetry={() => void plans.refetch()} /> : null}
      {sub.data && (sub.data.status === 'past_due' || sub.data.status === 'grace' || sub.data.status === 'suspended') ? (
        <p className="rounded-lg border border-degraded/30 bg-degraded/6 px-4 py-3 text-sm text-fg">
          Pay the open invoice on <Link to="/billing" className="underline underline-offset-4">Plan &amp; billing</Link> first; then you can change the plan.
          {card ? ' Or pay a plan by card now: the card subscription replaces the open invoice.' : ''}
        </p>
      ) : null}
      {!owner && allowed && !ws.loading ? <p className="text-sm text-fg-muted">{OWNER_ONLY}</p> : null}
      {allowed ? (
        <p className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-info/25 bg-info/6 px-4 py-3 text-sm text-fg">
          <span className="min-w-0 flex-1 basis-64">Owletly now bills each module separately: pick only what you use. These plans stay for workspaces already on them.</span>
          <Link to="/billing/modules" className={buttonClass({ variant: 'primary', size: 'sm' })}>
            Choose modules
          </Link>
        </p>
      ) : null}

      {plans.isPending || sub.isPending ? (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {Array.from({ length: 6 }, (_, i) => (
            <Skeleton key={i} className="h-72 w-full rounded-xl" />
          ))}
        </div>
      ) : ladder && sub.data ? (
        <ul className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {ladder.map((p) => (
            <PlanTile key={p.code} plan={p} sub={sub.data!} owner={owner} fmt={fmt} card={card} onChoose={() => setPicked(p)} />
          ))}
        </ul>
      ) : null}

      {anyPlaceholder ? <p className="text-xs text-fg-subtle">Prices marked &ldquo;not final&rdquo; may change before launch in your country; you are told before any change applies.</p> : null}

      {picked && sub.data ? (
        <ChooseDialog
          plan={picked}
          sub={sub.data}
          effect={planEffect(sub.data, picked, fmt)}
          onClose={() => setPicked(null)}
          fmt={fmt}
          plans={plans.data ?? []}
          card={card && Boolean(planCardPrice(picked))}
          preferCard={preferCard}
        />
      ) : null}
    </BillingPage>
  )
}

function PlanTile({ plan, sub, owner, fmt, card, onChoose }: { plan: Plan; sub: Subscription; owner: boolean; fmt: (iso: string) => string; card: boolean; onChoose: () => void }) {
  const effect = planEffect(sub, plan, fmt)
  const cardPrice = card ? planCardPrice(plan) : undefined
  // the card subscription replaces an unpaid invoice, so an unpaid workspace may still buy a plan by card
  const cardOnly = effect.kind === 'blocked' && Boolean(cardPrice)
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
      {cardPrice ? (
        <p className="mt-1.5 text-sm text-fg-muted">
          or <span className="font-medium text-fg tabular-nums">{cardPriceText(cardPrice)}</span> by card, billed by {cardPrice.issuer}
        </p>
      ) : null}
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
        {isCurrent && !cardPrice ? (
          <p className="text-sm text-fg-muted">Your current plan.</p>
        ) : plan.pending ? (
          <p className="text-sm text-fg-muted">Starts on {sub.current_period_end ? fmt(sub.current_period_end) : 'the next renewal'}.</p>
        ) : (
          <OwnerGate owner={owner} reason={effect.kind === 'blocked' && !cardOnly ? effect.text : undefined}>
            <Button variant={featured ? 'primary' : 'secondary'} fullWidth disabled={!owner || (effect.kind === 'blocked' && !cardOnly)} onClick={onChoose}>
              {cardOnly || effect.kind === 'current' ? `Pay ${plan.name} by card` : effect.kind === 'keep' ? `Keep ${plan.name}` : `Choose ${plan.name}`}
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
  card,
  preferCard,
}: {
  plan: Plan
  sub: Subscription
  effect: PlanEffect
  onClose: () => void
  fmt: (iso: string) => string
  plans: Plan[]
  /** The Bangladesh card contingency offers this plan by card (Stripe, international issuer). */
  card: boolean
  preferCard: boolean
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const navigate = useNavigate()
  const [key] = useState(() => newIdempotencyKey())
  const settled = sub.status !== 'trialing' && sub.status !== 'cancelled' && sub.amount.minor > 0
  // Bangladesh: the new plan's invoice is paid with the wallet the owner picks here (bKash or Nagad)
  const wallets = effect.kind === 'pay_now' ? payChoice({ rail: sub.rail }, sub) : null
  // the wallet path does nothing for these (blocked: unpaid; current: already on it) — only the card can be chosen
  const walletPossible = effect.kind !== 'blocked' && effect.kind !== 'current'
  const cardChoosable = card && effect.kind !== 'keep' && effect.kind !== 'free_now' && effect.kind !== 'stripe_cancel'
  const [provider, setProvider] = useState<BillingProvider | undefined>(() => wallets?.options[0]?.provider)
  const [byCard, setByCard] = useState(() => cardChoosable && (preferCard || !walletPossible))
  const chosen = wallets?.options.find((o) => o.provider === provider)
  const action = chosen && effect.kind === 'pay_now' ? effect.action.replace(/with bKash$/, `with ${chosen.name}`) : effect.action
  const buyByCard = useCardCheckout(plan, onClose)
  const choose = useOwletlyMutation(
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
  const pending = choose.isPending || buyByCard.isPending
  const cardBlocked = Boolean(plan.card?.tax_review_required)
  // a wallet radio per wallet when an invoice is paid now; one "next invoice" choice when the change is scheduled
  const walletRadios: Array<{ value: string; label: string; provider?: BillingProvider }> = !walletPossible
    ? []
    : wallets && wallets.options.length
      ? wallets.options.map((o) => ({ value: o.provider ?? o.label, label: o.name || o.label, provider: o.provider }))
      : [{ value: 'wallet', label: sub.rail === 'bkash' ? 'bKash or Nagad' : 'Card on file' }]
  const showChoice = cardChoosable && walletPossible ? true : wallets ? wallets.options.length > 1 : false

  return (
    <Dialog
      open
      onClose={() => !pending && onClose()}
      title={
        byCard
          ? `Pay ${plan.name} by card?`
          : effect.kind === 'keep'
            ? `Keep ${plan.name}?`
            : plan.code === sub.plan
              ? `Subscribe to ${plan.name}?`
              : `Switch to ${plan.name}?`
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            Cancel
          </Button>
          {byCard ? (
            <Button variant="accent" iconEnd={<ExternalLink />} loading={buyByCard.isPending} disabled={cardBlocked} onClick={() => buyByCard.mutate()}>
              Continue to Stripe
            </Button>
          ) : (
            <Button
              variant={effect.redirects ? 'accent' : 'primary'}
              iconEnd={effect.redirects ? <ExternalLink /> : undefined}
              loading={choose.isPending}
              disabled={effect.kind === 'blocked' || effect.kind === 'current' || Boolean(wallets?.blocked)}
              onClick={() => choose.mutate()}
            >
              {action}
            </Button>
          )}
        </>
      }
    >
      <div className="flex flex-col gap-3 text-sm">
        {showChoice ? (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-xs text-fg-subtle">Pay with</legend>
            <div className="grid grid-cols-2 gap-2">
              {walletRadios.map((o) => (
                <PayRadio key={o.value} checked={!byCard && (o.provider ? provider === o.provider : true)} onChange={() => (setByCard(false), o.provider && setProvider(o.provider))}>
                  {o.label}
                </PayRadio>
              ))}
              {cardChoosable ? (
                <PayRadio checked={byCard} onChange={() => setByCard(true)}>
                  Card (Visa / Mastercard)
                  {sub.card_contingency?.label_bn ? (
                    <span lang="bn" className="block font-bengali text-[14px] font-normal leading-[1.6] text-fg-muted">
                      {sub.card_contingency.label_bn}
                    </span>
                  ) : null}
                </PayRadio>
              ) : null}
            </div>
          </fieldset>
        ) : null}
        {byCard ? (
          <CardCheckoutBody plan={plan} sub={sub} walletIssuer={sub.issuer?.name || sub.legal_issuer} error={buyByCard.error} onLeave={onClose} />
        ) : (
          <>
            <p className="text-fg">{effect.text}</p>
            {wallets?.unavailable.length ? <p className="text-xs text-fg-subtle">{wallets.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}
            {effect.redirects ? (
              <p className="text-fg-muted">
                {sub.provider_mode === 'live'
                  ? 'You come back here when the payment is done.'
                  : 'This workspace is in test mode: the payment page is a simulation and no real money moves.'}
              </p>
            ) : null}
            {choose.error ? <ProblemNotice error={choose.error} compact /> : null}
          </>
        )}
      </div>
    </Dialog>
  )
}

function PayRadio({ checked, onChange, children }: { checked: boolean; onChange: () => void; children: ReactNode }) {
  return (
    <label
      className={cn(
        'flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 text-fg transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
        checked ? 'border-fg bg-surface-2' : 'border-line hover:border-line-strong',
      )}
    >
      <input type="radio" name="pay-with" checked={checked} onChange={onChange} className="mt-1 accent-[var(--color-fg)]" />
      <span className="min-w-0 font-medium">{children}</span>
    </label>
  )
}
