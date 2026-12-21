import type { AdvanceDisclosure, AdvanceProvider, AdvanceView, PayStart, WalletProvider } from '@owletly/sdk/modules/shield'
import type { Lang } from '../lib/lang'
import { appPathOf } from '../lib/route'

/**
 * The advance-fee payment (shield, collected through owletly payments since 2026-12-02, ADR-0021 step 4): the shopper
 * pays by bKash (founders, 2026-12-07: Nagad is Owletly's own subscription rail only, never a shopper's choice; payments
 * 0006, checkout 0005 and shield 0007 removed it from stored settings), shield opens a payments attempt and answers with its
 * `next_action` — the wallet's page, or the simulator's TEST page in development. While owletly's operators have the
 * Bangladesh card contingency on (D-585 / D-586) and the shop has connected its own SSLCommerz store, shield also offers
 * `sslcommerz`: a card (Visa / Mastercard) paid to the shop directly on SSLCommerz's page. Pure helpers for AdvancePay.
 */

/** Wallets a shopper is never offered (founders, 2026-12-07: Nagad pays Owletly's own subscriptions only). */
export const NOT_FOR_SHOPPERS: readonly string[] = ['nagad']

/** The card contingency's provider: the shop's own SSLCommerz store (cards). */
export const CARD_PROVIDER = 'sslcommerz'

export interface AdvanceChoice {
  provider: AdvanceProvider
  /** An open attempt on this provider: send the shopper straight back to it (no new attempt). */
  resumeUrl?: string
  primary: boolean
  /** The card contingency (SSLCommerz): labelled as the card, with a line saying the shop is paid directly. */
  card?: true
  /** Who the shopper pays (the server's note; SSLCommerz only). */
  note?: string
  note_bn?: string
}

/**
 * One button per provider the store takes, the workspace default first. A provider with an open attempt comes first and
 * resumes it; the others open a new payment. The card (SSLCommerz) carries the server's note on who is paid.
 */
export function advanceChoices(
  view: Pick<AdvanceView, 'providers' | 'provider' | 'next_action' | 'provider_options'> | undefined,
  fallback: readonly WalletProvider[],
): AdvanceChoice[] {
  // shield's `providers` carry `sslcommerz` while the card contingency is on
  const offered: AdvanceProvider[] = view?.providers?.length ? [...view.providers] : [...fallback]
  // a stale store setting or an old server never puts Nagad in front of a shopper
  const list = offered.filter((p) => !NOT_FOR_SHOPPERS.includes(p))
  const resume = view?.next_action?.type === 'redirect' && view.next_action.url ? view.next_action.url : undefined
  const current = view?.provider
  const open = resume && current && list.includes(current) ? current : undefined
  const ordered = open ? [open, ...list.filter((p) => p !== open)] : list
  return ordered.map((provider, i) => {
    const c: AdvanceChoice = { provider, primary: i === 0, ...(provider === open ? { resumeUrl: resume } : {}) }
    if (provider === CARD_PROVIDER) {
      const o = view?.provider_options?.find((x) => x.name === provider)
      c.card = true
      if (o?.note) c.note = o.note
      if (o?.note_bn) c.note_bn = o.note_bn
    }
    return c
  })
}

/**
 * The name a pay button gives a provider: the page's own words (bKash), else the server's button label (BUG-1053: a
 * workspace outside Bangladesh offers e.g. `stripe`, which the page has no words for: "Pay with card", not "Pay with
 * stripe"), else the provider's name.
 */
export function providerName(
  provider: string,
  words: Readonly<Record<string, string>>,
  options: AdvanceView['provider_options'],
  lang: Lang,
): string {
  if (Object.hasOwn(words, provider) && words[provider]) return words[provider]
  const o = options?.find((x) => x.name === provider)
  return (lang === 'bn' ? o?.label_bn || o?.label : o?.label || o?.label_bn) || provider
}

/** Where to send the shopper after `payAdvance`: the payments `next_action`, else the legacy redirect URL. */
export function payStartUrl(r: Pick<PayStart, 'next_action' | 'redirect_url'>): string | null {
  if (r.next_action?.type === 'redirect' && r.next_action.url) return r.next_action.url
  return r.redirect_url || null
}

/** The simulator's TEST page (`/pay/sim/<token>`): the shopper is told no real money moves. */
export function isSimulatorUrl(url: string | undefined | null): boolean {
  if (!url) return false
  try {
    return new URL(url, 'http://x').pathname.startsWith('/pay/sim/')
  } catch {
    return false
  }
}

export interface DisclosureLine {
  key: string
  /** Bangla governs (DCOG 2021): always shown, first. */
  bn: string
  /** The English reading, shown under it on the English page. */
  en?: string
}

/** Bangladesh's advance-fee statements, Bangla first; the English page adds the English reading under each. */
export function disclosureLines(disclosures: readonly AdvanceDisclosure[] | undefined, lang: Lang): DisclosureLine[] {
  return (disclosures ?? [])
    .filter((d) => d.bn || d.en)
    .map((d) => ({ key: d.key, bn: d.bn || d.en, ...(lang === 'en' && d.en && d.bn ? { en: d.en } : {}) }))
}

/** A payment-attempt failure code, folded to "the last try failed" (the shopper may try again). */
export function lastTryFailed(view: Pick<AdvanceView, 'failure_code' | 'attempt_status'> | undefined): boolean {
  return Boolean(view?.failure_code) || view?.attempt_status === 'failed' || view?.attempt_status === 'expired'
}

/**
 * What a refused pay click means (BUG-1011). The shop recorded a payment since the link was sent, so shield replaced
 * the advance with one for what is still due (409 `advance_amount_changed`):
 * - `moved`: shield answered the new advance's link (`payment_url`). With checkout it superseded the link being paid
 *   on, which no longer opens (a reload answers `link_revoked`): go to `path`, the new link marked `?payment=changed`,
 *   which shows the new amount and says why.
 * - `changed`: no link this page can open: say the new amount (`amount_minor`, when given) and reload shield's view.
 *
 * `closed` (409 `payment_closed`): nothing is left to pay in advance, or it was paid or closed meanwhile: reload the
 * view, which shows why. `failed`: anything else, the provider's page could not be opened. A dead link (404) is the
 * caller's to tell first (`isDeadLink`).
 */
export type PayRefusal =
  | { kind: 'moved'; path: string }
  | { kind: 'changed'; amountMinor: number | null; currency: string | null }
  | { kind: 'closed' }
  | { kind: 'failed' }

export function payRefusalOf(problem: { code?: string; [member: string]: unknown } | undefined): PayRefusal {
  if (problem?.code === 'payment_closed') return { kind: 'closed' }
  if (problem?.code !== 'advance_amount_changed') return { kind: 'failed' }
  const path = appPathOf(typeof problem.payment_url === 'string' ? problem.payment_url : null)
  if (path) return { kind: 'moved', path: `${path}?payment=changed` }
  return {
    kind: 'changed',
    amountMinor: typeof problem.amount_minor === 'number' ? problem.amount_minor : null,
    currency: typeof problem.currency === 'string' && problem.currency ? problem.currency : null,
  }
}
