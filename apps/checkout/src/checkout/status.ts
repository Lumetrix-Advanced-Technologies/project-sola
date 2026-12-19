import type { CustomerStage, NextAction, PublicStatus } from '@owletly/sdk/modules/checkout'

/**
 * The customer's progress as four steps: placed → confirmed → shipped → delivered. Verifying and awaiting the
 * advance are both "confirming" (step 2 in progress). Returned and cancelled leave the track entirely.
 */
export interface Progress {
  /** Steps fully done (0..4). */
  done: number
  /** The step in progress (index), or null when nothing is. */
  current: number | null
  /** The order left the normal track (returned / cancelled). */
  off: boolean
}

export function progressOf(stage: CustomerStage): Progress {
  switch (stage) {
    case 'received':
    case 'verifying':
    case 'awaiting_payment':
      return { done: 1, current: 1, off: false }
    case 'confirmed':
      return { done: 2, current: 2, off: false }
    case 'shipped':
      return { done: 3, current: 3, off: false }
    case 'delivered':
      return { done: 4, current: null, off: false }
    case 'returned':
    case 'cancelled':
      return { done: 1, current: null, off: true }
  }
}

/** Milliseconds until the next status poll, or false to stop (final stage or the server said 0). */
export function pollDelay(s: Pick<PublicStatus, 'poll_after_seconds'> | undefined): number | false {
  if (!s) return 5_000
  return s.poll_after_seconds > 0 ? Math.max(3, s.poll_after_seconds) * 1000 : false
}

/**
 * The return marker shield appends to `return_url` after the wallet: `?payment=paid|failed|pending|unallocated`; and
 * `changed`, which the advance page puts on the new link it moves the shopper to after shield replaced the advance
 * (BUG-1011).
 */
export function paymentReturn(search: string): 'paid' | 'failed' | 'pending' | 'unallocated' | 'changed' | null {
  const v = new URLSearchParams(search).get('payment')
  return v === 'paid' || v === 'failed' || v === 'pending' || v === 'unallocated' || v === 'changed' ? v : null
}

/**
 * What the status page shows for shield's advance fee (BUG-0563): `pay` once the payment link exists; `preparing` for
 * `pay_advance` without a link, which is shield still issuing it (the page keeps polling); `expired` when every link
 * lapsed unpaid (`advance_expired`: nothing can be paid, the shop reviews the order); null for anything else.
 */
export function advanceNotice(action: Pick<NextAction, 'type' | 'payment_url'> | undefined): 'pay' | 'preparing' | 'expired' | null {
  if (action?.type === 'pay_advance') return action.payment_url ? 'pay' : 'preparing'
  if (action?.type === 'advance_expired') return 'expired'
  return null
}
