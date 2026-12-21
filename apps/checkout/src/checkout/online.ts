import type { NextAction, PublicOnlinePayment, PublicStatus } from '@owletly/sdk/modules/checkout'

/**
 * Pay-first orders (ADR-0021 Flow B): the order is saved unpaid, the shopper pays on the provider's page (bKash, a
 * Stripe-hosted card page, or the simulator's TEST page in development) and comes back to the tracking page through
 * owletly payments, which appends `?status=<attempt status>&payment_attempt=<id>`. That marker is a hint, never proof:
 * what the page shows comes from the polled order status (`next_action`, `payment`), which only moves on verified
 * provider events.
 */

// isOnlineChoice lives in ./form (the checkout page's own chunk); re-exported for the status screens.
export { isOnlineChoice } from './form'

/** Attempt statuses a provider return can carry, folded to what the shopper should be told meanwhile. */
export type ReturnHint = 'paid' | 'failed' | 'pending'

export interface PaymentReturn {
  hint: ReturnHint
  attempt: string
}

const PAID = new Set(['captured', 'authorised', 'partially_refunded', 'refunded', 'disputed'])
const FAILED = new Set(['failed', 'expired', 'voided', 'cancelled'])

/** Read owletly payments' return marker (`?status=&payment_attempt=`); null when the page was not reached that way. */
export function paymentReturnOf(search: string): PaymentReturn | null {
  const q = new URLSearchParams(search)
  const status = q.get('status')
  const attempt = q.get('payment_attempt')
  if (!status || !attempt) return null
  const hint: ReturnHint = PAID.has(status) ? 'paid' : FAILED.has(status) ? 'failed' : 'pending'
  return { hint, attempt }
}

/** The URL without the return marker (so a reload or a shared link does not replay it). */
export function withoutPaymentReturn(href: string): string {
  const u = new URL(href)
  u.searchParams.delete('status')
  u.searchParams.delete('payment_attempt')
  return u.pathname + u.search + u.hash
}

/**
 * What the online-payment part of the status page shows:
 *  - `pay`: an attempt is open; send the shopper to the payment page;
 *  - `checking`: the shopper is back from the provider but the order has not moved yet (webhook / pull lag);
 *    no pay button, so nobody pays twice;
 *  - `paid`: the payment is in, the order is being confirmed;
 *  - `failed`: the attempt failed / expired / was abandoned: try again, or cash on delivery when offered;
 *  - `review`: money arrived but the order could not be confirmed (sold out meanwhile): the shop follows up;
 *  - null: nothing to pay online (cash on delivery, a confirmed order, or not a pay-first order).
 */
export type OnlineView = 'pay' | 'checking' | 'paid' | 'failed' | 'review' | null

export function onlineViewOf(
  s: Pick<PublicStatus, 'next_action' | 'payment'> | undefined,
  action: NextAction | undefined,
  back: PaymentReturn | null,
  /** The marker is trusted to hold the pay button back only for a while (the server may never move). */
  backIsFresh: boolean,
): OnlineView {
  const p = s?.payment
  if (p?.state === 'needs_review') return 'review'
  switch (action?.type) {
    case 'paid':
      return 'paid'
    case 'payment_failed':
      return 'failed'
    case 'pay_online':
      if (back && backIsFresh && back.hint !== 'pending') return 'checking'
      return action.payment_url ? 'pay' : 'checking'
    default:
      return null
  }
}

/** Copy key for a failure code (provider codes and checkout's own), so the shopper hears what happened. */
export type FailureKey = 'declined' | 'balance' | 'expired' | 'cancelled' | 'unavailable' | 'amount' | 'generic'

export function failureKeyOf(code: string | undefined): FailureKey {
  switch (code) {
    case 'card_declined':
    case 'do_not_honor':
    case 'payment_declined':
      return 'declined'
    case 'insufficient_balance':
    case 'insufficient_funds':
      return 'balance'
    case 'payment_expired':
    case 'expired':
      return 'expired'
    case 'customer_cancelled':
    case 'payment_cancelled':
    case 'cancelled':
      return 'cancelled'
    case 'payment_unavailable':
    case 'payments_unavailable':
    case 'provider_disabled':
    case 'provider_unavailable':
      return 'unavailable'
    // SSLCommerz takes 10.00 – 500,000.00 BDT per payment (D-608): the attempt fails before any page opens
    case 'amount_out_of_range':
      return 'amount'
    default:
      return 'generic'
  }
}

/**
 * The payment method an online provider stands for on the page: `stripe` takes cards, and so does `sslcommerz` (the
 * Bangladesh card contingency, D-585 / D-586: the shop's own SSLCommerz store).
 */
export function methodOfProvider(provider: string | undefined, method?: string): 'bkash' | 'card' | string {
  if (method) return method
  if (provider === 'stripe' || provider === 'sslcommerz') return 'card'
  return provider ?? ''
}

/**
 * Which "you will pay on…" line the pay button carries: the method's (`bkash`, `card`), except for a gateway
 * whose page carries its own brand rather than the shop's. SSLCommerz gets its own line, which says the shop is paid
 * directly: owletly never receives the shopper's money (founders 2026-12-03, D-587).
 */
export function payPageKey(provider: string | undefined, method: string | undefined): 'bkash' | 'card' | 'sslcommerz' | 'other' {
  if (provider === 'sslcommerz') return 'sslcommerz'
  const m = methodOfProvider(provider, method)
  return m === 'bkash' || m === 'card' ? m : 'other'
}

/** `simulator` and `test` move no real money: the page says so. */
export function isTestMode(mode: string | undefined): boolean {
  return Boolean(mode) && mode !== 'live'
}

/** Which buttons the pay-first part of the status page renders. */
export interface OnlineChoices {
  /** `pay`: the card with the button to the provider's page; `failed`: the failure's ways forward; null: no buttons. */
  panel: 'pay' | 'failed' | null
  /** Try again: a new attempt. */
  retry: boolean
  /** Switch the order to cash on delivery. */
  cod: boolean
}

/**
 * The buttons a view renders, as the server offers them (`can_retry`, `cod_available`; both are omitted from
 * next_action when false, so the payment's own copy answers then):
 *  - `pay`: the pay button, and cash on delivery beside it when the shop takes it. Switching cancels the open
 *    attempt, so the shopper need not wait for it to fail or expire first (BUG-0456);
 *  - `failed`: try again and/or cash on delivery;
 *  - `checking`, `paid`, `review`: no buttons, whatever the flags say (nobody pays twice or switches a paid order).
 * A `pay` view without a link (onlineViewOf shows `checking` then) gets the failure's ways forward.
 */
export function onlineChoicesOf(view: OnlineView, action: NextAction | undefined, payment: PublicOnlinePayment | undefined): OnlineChoices {
  const cod = action?.cod_available ?? payment?.cod_available ?? false
  if (view === 'pay' && action?.payment_url) return { panel: 'pay', retry: false, cod }
  if (view === 'pay' || view === 'failed') return { panel: 'failed', retry: action?.can_retry ?? payment?.can_retry ?? false, cod }
  return { panel: null, retry: false, cod: false }
}
