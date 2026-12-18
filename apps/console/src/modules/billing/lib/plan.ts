import { formatMoney } from '@owletly/ui'
import type { Plan, Subscription } from '@owletly/sdk/modules/billing'
import type { CheckoutResult } from '@owletly/sdk/modules/billing'

/**
 * What choosing `plan` does for this subscription, mirrored from the server's rules (billing.md §3.2, §6.2) so the
 * confirmation says it before anything is charged:
 *  - `blocked`   unpaid workspaces pay the open invoice first (409 subscription_unpaid)
 *  - `current`   nothing to do
 *  - `keep`      the current plan clears a scheduled change or cancellation
 *  - `pay_now`   bKash rail, trial/free/cancelled: an invoice now, paid on the bKash page
 *  - `scheduled` bKash rail, paying: the next cycle's invoice is for the new plan
 *  - `free_now`  a free plan starts at once
 *  - `stripe`    card rail: Stripe Checkout (the new plan bills from the end of the paid period)
 *  - `stripe_cancel` card rail, moving to free: the card subscription ends at the period end
 */
export type PlanEffectKind = 'blocked' | 'current' | 'keep' | 'pay_now' | 'scheduled' | 'free_now' | 'stripe' | 'stripe_cancel'

export interface PlanEffect {
  kind: PlanEffectKind
  /** One or two sentences for the confirmation dialog. */
  text: string
  /** The button label that commits it. */
  action: string
  /** The browser leaves the console for a payment page. */
  redirects: boolean
}

/**
 * A card-rail trial that already has a Stripe subscription (checkout done; the card is charged when the trial ends).
 * The server keeps the status `trialing` and says so in `has_provider_subscription` (BUG-0462); an older server
 * without it is read from the scheduled next charge.
 */
export function isCardSubscribed(s: Pick<Subscription, 'rail' | 'status' | 'next_invoice' | 'has_provider_subscription'>): boolean {
  return s.rail === 'stripe' && s.status === 'trialing' && (s.has_provider_subscription ?? Boolean(s.next_invoice))
}

export function isUnpaid(s: Pick<Subscription, 'status'>): boolean {
  return s.status === 'past_due' || s.status === 'grace' || s.status === 'suspended'
}

function money(p: Plan): string {
  return formatMoney(p.amount.minor, { currency: p.amount.currency, fraction: 'auto' })
}

function day(iso: string | undefined, fmt: (iso: string) => string): string {
  return iso ? fmt(iso) : 'the end of this billing period'
}

/** `fmtDate` formats an ISO timestamp as a date in the workspace's zone. */
export function planEffect(sub: Subscription, plan: Plan, fmtDate: (iso: string) => string): PlanEffect {
  const name = plan.name
  if (isUnpaid(sub)) {
    return { kind: 'blocked', text: 'Pay the open invoice first; then you can change the plan.', action: 'Pay the invoice first', redirects: false }
  }
  const settled = (sub.status !== 'trialing' && sub.status !== 'cancelled') || isCardSubscribed(sub)
  if (plan.code === sub.plan && settled) {
    if (sub.pending_plan || sub.cancel_at_period_end) {
      const what = sub.cancel_at_period_end ? 'the cancellation' : 'the scheduled plan change'
      return { kind: 'keep', text: `You stay on ${name} and ${what} is dropped.`, action: `Keep ${name}`, redirects: false }
    }
    return { kind: 'current', text: `You are on ${name}.`, action: 'Current plan', redirects: false }
  }
  const free = plan.amount.minor === 0
  if (sub.rail === 'stripe') {
    if (free) {
      return settled && sub.amount.minor > 0
        ? {
            kind: 'stripe_cancel',
            text: `Your card subscription ends on ${day(sub.current_period_end, fmtDate)} and the workspace moves to ${name}. Nothing more is charged.`,
            action: `Move to ${name}`,
            redirects: false,
          }
        : { kind: 'free_now', text: `The workspace moves to ${name} now. Nothing is charged.`, action: `Move to ${name}`, redirects: false }
    }
    const when =
      sub.status === 'trialing' && sub.trial_end
        ? ` Your card is charged when the trial ends on ${fmtDate(sub.trial_end)}.`
        : settled && sub.amount.minor > 0
          ? ` ${name} starts when your paid period ends on ${day(sub.current_period_end, fmtDate)}.`
          : ''
    return {
      kind: 'stripe',
      text: `You will go to Stripe to pay ${money(plan)} ${plan.interval === 'year' ? 'a year' : 'a month'} by card.${when} Card details stay with Stripe.`,
      action: 'Continue to Stripe',
      redirects: true,
    }
  }
  // bKash rail (owletly_managed)
  const immediate = !settled || sub.amount.minor === 0
  if (immediate) {
    if (free) return { kind: 'free_now', text: `The workspace moves to ${name} now. Nothing is charged.`, action: `Move to ${name}`, redirects: false }
    return {
      kind: 'pay_now',
      text: `Owletly issues an invoice for ${money(plan)} and opens the wallet you choose, bKash or Nagad, to pay it. ${name} starts as soon as the payment is confirmed.`,
      action: `Pay ${money(plan)} with bKash`,
      redirects: true,
    }
  }
  return {
    kind: 'scheduled',
    text: `Your plan changes to ${name} on ${day(sub.current_period_end, fmtDate)}. Nothing is charged now; the next invoice is ${money(plan)}.`,
    action: `Switch on ${day(sub.current_period_end, fmtDate)}`,
    redirects: false,
  }
}

/** The toast after a plan call that did not leave the console. */
export function resultMessage(r: CheckoutResult, planName: (code: string) => string, fmtDate: (iso: string) => string): string {
  const s = r.subscription
  if (s.cancel_at_period_end) return `Your plan ends on ${day(s.current_period_end ?? s.trial_end, fmtDate)}.`
  if (r.scheduled || s.pending_plan) {
    return s.pending_plan ? `${planName(s.pending_plan)} starts on ${day(s.current_period_end, fmtDate)}.` : 'The scheduled change is cleared.'
  }
  return `You are on ${s.plan_name}.`
}
