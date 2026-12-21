import { formatMoney } from '@owletly/ui'
import type { CardContingency, Plan, PlanCardPrice, Subscription } from '@owletly/sdk/modules/billing'

/**
 * Paying owletly by card under the Bangladesh card contingency (D-585 / D-586, dormant until owletly's operators switch it on).
 * A Bangladeshi workspace normally pays its BDT invoices (issued as Lumetrix · Owletly team, B-01) by bKash or Nagad; while the card is offered it may MOVE
 * its subscription to the card rail instead: Stripe's hosted page, invoices issued by the international issuer (Lumetrix
 * · Owletly team) in USD, renewed automatically on the card. It never pays a BDT invoice by card. Pure helpers mirroring
 * billing's rules (billing.md §3.10) so the page says what happens before anything is charged.
 */

/** The card option can be used for a new purchase now (offered, the team's Stripe account ready, not already on it). */
export function cardOffered(sub: Pick<Subscription, 'card_contingency'> | null | undefined): boolean {
  const c = sub?.card_contingency
  return Boolean(c?.offered && c.ready && !c.active)
}

/** The card price of a plan, when the card is offered for it (absent for free plans and while the card is closed). */
export function planCardPrice(plan: Pick<Plan, 'card'> | undefined): PlanCardPrice | undefined {
  return plan?.card && plan.card.amount.minor > 0 ? plan.card : undefined
}

/** "US$29": a bare "$" would leave a Bangladeshi owner guessing which dollar. */
export function cardMoney(price: Pick<PlanCardPrice, 'amount'>): string {
  const s = formatMoney(price.amount.minor, { currency: price.amount.currency, fraction: 'auto' })
  return price.amount.currency.toUpperCase() === 'USD' && s.startsWith('$') ? `US${s}` : s
}

/** "US$29 a month" */
export function cardPriceText(price: Pick<PlanCardPrice, 'amount' | 'interval'>): string {
  return `${cardMoney(price)} ${price.interval === 'year' ? 'a year' : 'a month'}`
}

/** Why the card cannot be used for a new purchase, in the owner's words (null when it can). */
export function cardUnavailableText(c: CardContingency | undefined): string | null {
  if (!c || c.active) return null
  if (!c.ready || c.reason === 'credentials_missing') return 'Paying Owletly by card is not set up yet. Pay with bKash or Nagad for now.'
  if (c.reason === 'counsel_not_cleared' || c.reason === 'contingency_off' || !c.offered) return 'Paying Owletly by card is closed right now. Pay with bKash or Nagad.'
  return null
}

/**
 * When the card is first charged, mirrored from billing's card checkout: a trial keeps its remaining days; a paid-up
 * bKash / Nagad period runs out first; otherwise (free plan, cancelled, an open or overdue invoice) the card is charged
 * at once and the open invoice is replaced by the card subscription.
 */
export function firstCharge(
  sub: Pick<Subscription, 'status' | 'trial_end' | 'current_period_end' | 'amount' | 'open_invoice'>,
  fmtDate: (iso: string) => string,
): { when: 'now' | 'trial_end' | 'period_end'; text: string } {
  if (sub.status === 'trialing' && sub.trial_end) {
    return { when: 'trial_end', text: `Your trial keeps its remaining days: the card is first charged on ${fmtDate(sub.trial_end)}.` }
  }
  const renewalOpen = sub.open_invoice?.kind === 'renewal'
  if (sub.status === 'active' && sub.amount.minor > 0 && !renewalOpen && sub.current_period_end) {
    return { when: 'period_end', text: `The period you paid by wallet runs out first: the card is first charged on ${fmtDate(sub.current_period_end)}.` }
  }
  const replaced = sub.open_invoice ? ` Invoice ${sub.open_invoice.number} is replaced by the card subscription, so you do not pay it.` : ''
  return { when: 'now', text: `The card is charged when you finish on Stripe’s page.${replaced}` }
}

/** What moving to the card changes, as short facts for the confirmation (issuer, currency, renewal, card data). */
export function cardFacts(c: Pick<CardContingency, 'issuer' | 'currency'>, walletIssuer?: string): Array<{ label: string; value: string }> {
  return [
    { label: 'Billed by', value: walletIssuer && walletIssuer !== c.issuer ? `${c.issuer}, instead of ${walletIssuer}` : c.issuer },
    { label: 'Currency', value: c.currency },
    { label: 'Renewal', value: 'Automatic, on your card' },
    { label: 'Card details', value: 'Stay with Stripe, never reach Owletly' },
  ]
}

/** Problem codes of a card purchase, as the next step the owner can take. */
export function cardProblemText(code: string | undefined): string | null {
  switch (code) {
    case 'tax_review_required':
    case 'tax_profile_required':
      return 'Add your business details first (Billing → Tax details: business status and BIN), then pay by card.'
    case 'card_contingency_off':
    case 'provider_disabled':
      return 'Paying Owletly by card is closed right now. Pay with bKash or Nagad.'
    case 'provider_not_ready':
      return 'Paying Owletly by card is not set up yet. Pay with bKash or Nagad for now.'
    default:
      return null
  }
}
