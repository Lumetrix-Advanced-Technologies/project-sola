import { useState } from 'react'
import { Link } from 'react-router'
import { CreditCard, ExternalLink } from 'lucide-react'
import { newIdempotencyKey, ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { billing, type CardContingency, type CheckoutResult, type Plan, type Subscription } from '@owletly/sdk/modules/billing'
import { Badge, Button, Dialog, buttonClass, cn } from '@owletly/ui'
import { ModeBadge } from '../../payments/components/bits'
import { useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'
import { cardFacts, cardOffered, cardPriceText, cardProblemText, cardUnavailableText, firstCharge, planCardPrice } from '../lib/card'
import { goTo } from '../lib/queries'
import { OwnerGate } from './PayButton'

/** The server's notice next to the card option, English then Bengali (Hind Siliguri, ≥ 15 px, line height 1.6). */
export function CardNotice({ c, className }: { c: Pick<CardContingency, 'notice' | 'notice_bn'>; className?: string }) {
  return (
    <div className={cn('flex flex-col gap-1.5 text-sm text-fg-muted', className)}>
      <p>{c.notice}</p>
      {c.notice_bn ? (
        <p lang="bn" className="font-bengali text-[15px] leading-[1.6]">
          {c.notice_bn}
        </p>
      ) : null}
    </div>
  )
}

/**
 * Plan & billing → "Pay by card" ("Paid by card" once the subscription is on the card rail; Bangladesh card contingency).
 * Shown only when billing sends `card_contingency`: while Owletly's operators offer the card, or while the subscription is
 * already on the card rail. It says who bills (the card rail's issuer) and in which currency BEFORE the owner leaves for
 * Stripe.
 */
export function CardPaySection({ sub, plans, owner, walletIssuer }: { sub: Subscription; plans: Plan[] | undefined; owner: boolean; walletIssuer?: string }) {
  const c = sub.card_contingency
  const [open, setOpen] = useState(false)
  if (!c) return null
  const current = plans?.find((p) => p.code === sub.plan)
  const price = planCardPrice(current)
  const offered = cardOffered(sub)
  const why = cardUnavailableText(c)

  return (
    <section aria-labelledby="card-pay-title" className="overflow-hidden rounded-xl border border-line bg-surface">
      <div className="flex flex-wrap items-start justify-between gap-4 px-5 pb-4 pt-5 sm:px-6">
        <div className="min-w-0 max-w-2xl">
          <p className="text-sm text-fg-muted">{c.active ? 'How you pay Owletly' : 'Another way to pay Owletly'}</p>
          <h2 id="card-pay-title" className="mt-0.5 flex items-center gap-2 font-display text-xl font-semibold text-fg">
            <CreditCard className="size-5 text-fg-subtle" aria-hidden="true" />
            {c.active ? 'Paid by card' : 'Pay by card'}
          </h2>
          <p lang="bn" className="font-bengali text-[15px] leading-[1.6] text-fg-muted">
            {c.label_bn}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge tone={c.active ? 'ok' : 'info'}>{c.label}</Badge>
          <ModeBadge mode={c.mode} withHint />
        </div>
      </div>

      <dl className="grid gap-px border-y border-line bg-line sm:grid-cols-2 lg:grid-cols-4">
        {cardFacts(c, c.active ? undefined : walletIssuer).map((f) => (
          <div key={f.label} className="bg-surface px-5 py-3 sm:px-6">
            <dt className="text-xs text-fg-subtle">{f.label}</dt>
            <dd className="mt-0.5 text-sm font-medium text-fg">{f.value}</dd>
          </div>
        ))}
      </dl>

      <div className="flex flex-col gap-4 px-5 py-4 sm:px-6">
        <CardNotice c={c} />
        {!c.active ? (
          offered ? (
            <div className="flex flex-wrap items-center gap-2">
              {price && current ? (
                <OwnerGate owner={owner}>
                  <Button variant="primary" icon={<CreditCard />} disabled={!owner} onClick={() => setOpen(true)}>
                    {sub.open_invoice ? `Pay by card instead, ${cardPriceText(price)}` : `Pay ${current.name} by card, ${cardPriceText(price)}`}
                  </Button>
                </OwnerGate>
              ) : null}
              <Link to="/billing/plans?pay=card" className={buttonClass({ variant: price ? 'ghost' : 'primary', size: 'md' })}>
                {price ? 'Other plans by card' : 'Choose a plan to pay by card'}
              </Link>
            </div>
          ) : why ? (
            <p className="text-sm text-fg">{why}</p>
          ) : null
        ) : null}
      </div>
      {open && current ? <CardCheckoutDialog plan={current} sub={sub} onClose={() => setOpen(false)} walletIssuer={walletIssuer} /> : null}
    </section>
  )
}

/** Buy `plan` by card on the team's Stripe account: leaves for Stripe's hosted page (one idempotency key per dialog). */
export function useCardCheckout(plan: Plan, onDone: () => void) {
  const [key] = useState(() => newIdempotencyKey())
  return useOwletlyMutation((client) => billing.checkoutByCard(client, plan.code, { idempotencyKey: key }), {
    onSuccess: (r: CheckoutResult) => {
      if (r.next_action.type === 'redirect' && r.next_action.url) goTo(r.next_action.url)
      else onDone()
    },
  })
}

/**
 * What buying `plan` by card means, before the owner leaves for Stripe: who bills and in which currency, when the card is
 * first charged, what happens to an open invoice, and the business details card invoices need. Nothing changes until
 * Stripe confirms (billing verifies the subscription with Stripe, never from the redirect).
 */
export function CardCheckoutBody({ plan, sub, walletIssuer, error, onLeave }: { plan: Plan; sub: Subscription; walletIssuer?: string; error: unknown; onLeave?: () => void }) {
  const ws = useWorkspace()
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const c = sub.card_contingency
  const price = planCardPrice(plan)
  if (!c || !price) return null
  const charge = firstCharge(sub, fmt)
  const problem = error instanceof ProblemError ? cardProblemText(error.code) : null
  return (
    <div className="flex flex-col gap-4 text-sm">
      <p className="text-fg">
        <span className="font-display text-lg font-semibold">{cardPriceText(price)}</span>
        {price.tax_label ? <span className="text-fg-muted">, {price.tax_label}</span> : null}
        <span className="text-fg-muted"> by Visa or Mastercard on Stripe’s secure page.</span>
      </p>
      <dl className="grid grid-cols-2 gap-2">
        {cardFacts(c, walletIssuer).map((f) => (
          <div key={f.label} className="rounded-md bg-surface-2 px-3 py-2">
            <dt className="text-xs text-fg-subtle">{f.label}</dt>
            <dd className="font-medium text-fg">{f.value}</dd>
          </div>
        ))}
      </dl>
      <p className="text-fg">{charge.text}</p>
      <p className="text-fg-muted">To pay with bKash or Nagad again later, cancel the plan: it ends with the period paid by card, then you choose a plan with a wallet.</p>
      {price.tax_review_required ? (
        <p role="status" className="rounded-md border border-degraded/30 bg-degraded/6 px-3 py-2.5 text-fg">
          Add your business details first: business status and BIN, in{' '}
          <Link to="/billing#tax-details" className="font-medium underline underline-offset-4" onClick={onLeave}>
            Tax details
          </Link>
          . Card invoices from {c.issuer} need them.
        </p>
      ) : null}
      {c.mode !== 'live' ? <p className="text-fg-muted">Test mode: the card page is a simulation and no real money moves.</p> : null}
      {error && problem ? (
        <p role="alert" className="text-down">
          {problem}
        </p>
      ) : error ? (
        <ProblemNotice error={error} compact />
      ) : null}
    </div>
  )
}

/** Confirm buying `plan` by card (Plan & billing → "Pay by card"), then Stripe's hosted page. */
export function CardCheckoutDialog({ plan, sub, onClose, walletIssuer }: { plan: Plan; sub: Subscription; onClose: () => void; walletIssuer?: string }) {
  const buy = useCardCheckout(plan, onClose)
  const price = planCardPrice(plan)
  if (!sub.card_contingency || !price) return null
  return (
    <Dialog
      open
      size="md"
      onClose={() => !buy.isPending && onClose()}
      title={`Pay ${plan.name} by card?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={buy.isPending}>
            Cancel
          </Button>
          <Button variant="accent" iconEnd={<ExternalLink />} loading={buy.isPending} disabled={Boolean(price.tax_review_required)} onClick={() => buy.mutate()}>
            Continue to Stripe
          </Button>
        </>
      }
    >
      <CardCheckoutBody plan={plan} sub={sub} walletIssuer={walletIssuer} error={buy.error} onLeave={onClose} />
    </Dialog>
  )
}
