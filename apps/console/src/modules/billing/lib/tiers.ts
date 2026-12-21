import { currentTiers, isModular, tierOfItem, type Catalog, type Quote, type Subscription, type SubscriptionItem } from '@owletly/sdk/modules/billing'

/**
 * Buying product plans (founders' D-1130 of 2026-12-11: the v2 prices are approved and the plans are on sale; billing.md
 * §3.14.11). A workspace buys one tier per product plus extra seats through `setModules({modules: [], tiers, extra_seats})`;
 * the subscription's items then carry the tiers (`tier_keeper`, `tier_extra_seat` with its quantity). What a selection does
 * follows the server's rule, so the plan picker says it before the owner pays:
 *
 *  - nothing paid running (a trial, the free plan, a cancelled workspace): a purchase invoice, the plans start once paid;
 *    nothing to pay (Pay as you go only, the pilot before charging) starts them at once;
 *  - bought plans running: a dearer selection starts at once with the prorated difference, a cheaper one (or the same
 *    price) with the next period;
 *  - a paid module selection or a paid plan of the old ladder: the plans start when its paid period ends.
 *
 * The alpha is managed by Owletly's team and never buys (409 `plan_managed_by_owletly`; nothing is charged), and nothing is
 * sold while an unapproved price edit made the catalogue a proposal again (422 `tiers_not_on_sale`). Pure helpers.
 */

/** The add-on bought in a number: seats beyond the highest plan's (Tk 190 / US$4 / A$6 each, D-1134). */
export const EXTRA_SEAT = 'extra_seat'

const held = (i: Pick<SubscriptionItem, 'status'>) => i.status === 'active' || i.status === 'removing'

/** True when the workspace pays for product plans it bought (its items carry tiers). */
export function holdsBoughtTiers(sub: Pick<Subscription, 'plan' | 'items'> | null | undefined): boolean {
  return Boolean(sub && isModular(sub) && currentTiers(sub).length > 0)
}

/** The extra seats the workspace pays for now (0 without). */
export function heldExtraSeats(sub: Pick<Subscription, 'items'> | null | undefined): number {
  const it = (sub?.items ?? []).find((i) => i.code === `tier_${EXTRA_SEAT}` && held(i))
  return it ? Math.max(it.quantity ?? 1, 1) : 0
}

/** Why the plans cannot be bought here right now, or null when they can (the owner check is separate). */
export type TierSaleBlock = 'managed' | 'not_on_sale' | 'unpaid'

export function tierSaleBlock(sub: Pick<Subscription, 'plan' | 'status'> | null | undefined, pricingStatus: Catalog['pricing_status']): TierSaleBlock | null {
  if (sub?.plan === 'alpha') return 'managed'
  if (pricingStatus !== 'approved') return 'not_on_sale'
  if (sub && (sub.status === 'past_due' || sub.status === 'grace' || sub.status === 'suspended')) return 'unpaid'
  return null
}

export const SALE_BLOCK_TEXT: Record<TierSaleBlock, string> = {
  managed: 'Owletly’s team manages this workspace’s plan during the alpha, so nothing is charged. Compare the plans here; the team makes changes.',
  not_on_sale: 'Owletly is revising these prices. Compare the plans and see your total; they can be bought again once the new prices are approved.',
  unpaid: 'Pay the open invoice on Plan & billing first, then change your plans.',
}

/** The monthly or yearly switch is locked while bought plans run (422 `interval_change_at_renewal`). */
export function intervalLocked(sub: Pick<Subscription, 'plan' | 'items' | 'status' | 'cancel_at_period_end'> | null | undefined): boolean {
  return Boolean(sub && holdsBoughtTiers(sub) && sub.status === 'active' && !sub.cancel_at_period_end)
}

export type TierChangeKind = 'purchase' | 'upgrade' | 'scheduled' | 'immediate' | 'none'

export interface TierChangeLine {
  when: 'now' | 'later' | 'money' | 'none'
  text: string
}

export interface TierChange {
  kind: TierChangeKind
  /** The owner leaves for a payment page (bKash, Nagad or Stripe). */
  pays: boolean
  /** The button's words. */
  action: string
  lines: TierChangeLine[]
}

/**
 * What choosing a selection does now, in words, mirroring the server (`configureTiers`). `quote` is the selection's
 * quote; `current` the quote of the plans held now (to tell a dearer selection from a cheaper one while bought plans run).
 */
export function tierChange(input: {
  sub: Subscription
  quote: Pick<Quote, 'price_minor' | 'total_minor' | 'interval'>
  current?: Pick<Quote, 'price_minor'> | null
  changed: boolean
  fmt: (iso: string) => string
  money: (minor: number) => string
}): TierChange {
  const { sub, quote, current, changed, fmt, money } = input
  if (!changed) return { kind: 'none', pays: false, action: 'No changes yet', lines: [] }
  const card = sub.rail !== 'bkash' || sub.collection === 'provider_managed' || Boolean(sub.card_contingency?.active)
  const per = quote.interval === 'year' ? 'a year' : 'a month'
  const renewal = `${money(quote.total_minor)} ${per}`
  const end = sub.current_period_end ? fmt(sub.current_period_end) : 'your next renewal'
  const paidModular = isModular(sub) && sub.status === 'active' && !sub.cancel_at_period_end

  if (paidModular && holdsBoughtTiers(sub)) {
    if (current && quote.price_minor > current.price_minor) {
      return {
        kind: 'upgrade',
        pays: true,
        action: 'Upgrade and pay the difference',
        lines: [
          {
            when: 'money',
            text: card
              ? 'Your card is charged the difference for the rest of this period, worked out by the day.'
              : 'You pay the difference for the rest of this period now, worked out by the day.',
          },
          { when: 'now', text: 'The new plans start as soon as it is paid, with their tokens added for the rest of the period.' },
          { when: 'later', text: `From ${end}: ${renewal}.` },
        ],
      }
    }
    return {
      kind: 'scheduled',
      pays: false,
      action: 'Switch at the next renewal',
      lines: [
        { when: 'later', text: `Your current plans keep running until ${end}, as paid; the new ones start then at ${renewal}.` },
        { when: 'none', text: 'Nothing to pay now.' },
      ],
    }
  }
  if (paidModular) {
    return {
      kind: 'scheduled',
      pays: false,
      action: 'Switch at the next renewal',
      lines: [
        { when: 'later', text: `Your modules keep running until ${end}, as paid; these plans start then at ${renewal}.` },
        { when: 'none', text: 'Nothing to pay now.' },
      ],
    }
  }
  if (!isModular(sub) && sub.status === 'active' && sub.amount.minor > 0) {
    return {
      kind: 'scheduled',
      pays: false,
      action: 'Switch at the next renewal',
      lines: [
        { when: 'later', text: `Your ${sub.plan_name || 'current'} plan keeps running until ${end}, as paid; these plans start then at ${renewal}.` },
        { when: 'none', text: 'Nothing to pay now.' },
      ],
    }
  }
  if (quote.price_minor <= 0) {
    return {
      kind: 'immediate',
      pays: false,
      action: 'Start these plans',
      lines: [{ when: 'now', text: 'They start at once. There is nothing to pay; tokens you use come from your balance.' }],
    }
  }
  return {
    kind: 'purchase',
    pays: true,
    action: `Pay ${money(quote.total_minor)} and start`,
    lines: [
      {
        when: 'money',
        text: card ? `You pay ${money(quote.total_minor)} by card on Stripe’s secure page.` : `You pay ${money(quote.total_minor)} now with bKash or Nagad.`,
      },
      { when: 'now', text: 'Your plans and their tokens start as soon as the payment is confirmed.' },
      { when: 'later', text: card ? `Then ${renewal}, charged to the card when the period renews.` : `Then ${renewal}: an invoice each period, paid by bKash or Nagad.` },
    ],
  }
}

/** A subscription item or invoice line in words: a tier's product and name ("owlKEEPER · Keeper", "Extra seats × 2"). */
export function itemName(code: string, catalog: Pick<Catalog, 'products' | 'modules'> | undefined, quantity = 1, fallback: (code: string) => string = (c) => c): string {
  const tier = tierOfItem(code)
  if (tier === undefined) return catalog?.modules.find((m) => m.code === code)?.name ?? fallback(code)
  if (tier === EXTRA_SEAT) return quantity > 1 ? `Extra seats × ${quantity}` : 'Extra seat'
  for (const p of catalog?.products ?? []) {
    const t = p.tiers.find((x) => x.code === tier)
    if (t) return `${p.name} · ${t.name}${quantity > 1 ? ` × ${quantity}` : ''}`
  }
  return fallback(tier)
}

/** True when an invoice's lines buy product plans (their codes carry tiers). */
export function linesBuyTiers(lines: readonly { code?: string }[] | undefined): boolean {
  return (lines ?? []).some((l) => Boolean(l.code && tierOfItem(l.code) !== undefined))
}

/** The price of one extra seat from a quote that holds `seats` of them (its list price, before any pilot discount). */
export function extraSeatPrice(q: Pick<Quote, 'lines'> | undefined, seats: number): number | undefined {
  const l = q?.lines.find((x) => x.code === EXTRA_SEAT || x.code === `tier_${EXTRA_SEAT}`)
  if (!l || seats < 1) return undefined
  return Math.round(l.list_minor / Math.max(l.quantity ?? seats, 1))
}
