import type { PaymentChoice, PaymentOption, PublicLink } from '@owletly/sdk/modules/checkout'
import type { FormState } from './form'

/**
 * Pre-order carts and paying first (BUG-1012). Where the country allows only a small advance for goods not ready to
 * ship (Bangladesh, DCOG 2021 ৩.২.১০; the server says so with `payment.online_blocked_for_pre_order`), a cart holding a
 * pre-order line is never paid in full online: the page hides the pay-now choices and moves the shopper to cash on
 * delivery (the shop may still ask its small advance afterwards). The server refuses such a submit anyway (422
 * `prepayment_not_for_pre_order`); this only spares the shopper the round trip. Kept in its own module so the checkout
 * page's chunk takes nothing from the status screens.
 */

/** True when a line the shopper is ordering is a pre-order: the line itself, or the size / colour picked for it. */
export function cartHasPreOrder(s: Pick<FormState, 'lines'>, link: Pick<PublicLink, 'lines'>): boolean {
  return s.lines.some((ls) => {
    if (ls.removed || ls.qty <= 0) return false
    const line = link.lines?.find((l) => l.product_id === ls.key)
    if (!line) return false
    if (line.variant_required || line.variants?.length) {
      const v = line.variants?.find((x) => x.product_id === ls.variantId)
      if (v) return Boolean(v.pre_order)
      if (line.variant_required) return false // nothing picked yet: the server asks for a variant first
    }
    return Boolean(line.pre_order)
  })
}

/** True when the pay-now choices are not for this cart. */
export function payFirstBlocked(s: Pick<FormState, 'lines'>, link: Pick<PublicLink, 'lines' | 'payment'>): boolean {
  return Boolean(link.payment?.online_blocked_for_pre_order) && cartHasPreOrder(s, link)
}

/** The choices to show: without the pay-now ones while they are blocked. */
export function payOptionsFor<T extends Pick<PaymentOption, 'kind'>>(options: readonly T[], blocked: boolean): T[] {
  return blocked ? options.filter((o) => o.kind !== 'online') : [...options]
}

/**
 * The choice the form should hold: a pay-now choice that is no longer shown becomes cash on delivery (or the first
 * choice left); any other choice stays. `''` when nothing is left to choose.
 */
export function choiceAfterBlock(current: PaymentChoice, shown: readonly Pick<PaymentOption, 'method' | 'kind'>[]): PaymentChoice | '' {
  if (shown.some((o) => o.method === current)) return current
  if (!current.startsWith('online:')) return current
  return shown.find((o) => o.kind === 'cod')?.method ?? shown[0]?.method ?? ''
}
