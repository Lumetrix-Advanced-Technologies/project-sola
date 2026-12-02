import type { AdvanceDisclosure, AdvanceView, PayStart, WalletProvider } from '@sola/sdk/modules/shield'
import type { Lang } from '../lib/lang'

/**
 * The advance-fee payment (shield, collected through sola payments since 2026-12-02, ADR-0021 step 4): the shopper
 * chooses bKash or Nagad (both first-class in Bangladesh), shield opens a payments attempt and answers with its
 * `next_action` — the wallet's page, or the simulator's TEST page in development. Pure helpers for AdvancePay.
 */

export interface AdvanceChoice {
  provider: WalletProvider
  /** An open attempt on this wallet: send the shopper straight back to it (no new attempt). */
  resumeUrl?: string
  primary: boolean
}

/**
 * One button per wallet the store takes, the workspace default first. A wallet with an open attempt comes first and
 * resumes it; the others open a new payment on their wallet.
 */
export function advanceChoices(view: Pick<AdvanceView, 'providers' | 'provider' | 'next_action'> | undefined, fallback: WalletProvider[]): AdvanceChoice[] {
  const list = view?.providers?.length ? [...view.providers] : [...fallback]
  const resume = view?.next_action?.type === 'redirect' && view.next_action.url ? view.next_action.url : undefined
  const open = resume && view?.provider && list.includes(view.provider) ? view.provider : undefined
  const ordered = open ? [open, ...list.filter((p) => p !== open)] : list
  return ordered.map((provider, i) => ({ provider, primary: i === 0, ...(provider === open ? { resumeUrl: resume } : {}) }))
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
