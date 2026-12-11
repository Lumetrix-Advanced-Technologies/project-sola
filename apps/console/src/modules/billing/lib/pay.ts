import type { BillingProvider, Invoice, PayProvider, Subscription } from '@owletly/sdk/modules/billing'

/**
 * How a subscription invoice can be paid (founders, 2026-12-02): Bangladeshi workspaces pay by bKash OR Nagad — both
 * merchant accounts of the Bangladeshi rail, the payer chooses at every payment — and other workspaces by card through
 * Stripe (Lumetrix). Pure helpers so the billing page, the plan dialog and the invoice share one rule.
 */

export const WALLET_LABEL: Record<'bkash' | 'nagad', string> = { bkash: 'bKash', nagad: 'Nagad' }

export interface PayOption {
  /** Undefined on the card rail (Stripe decides nothing here: one "Pay now"). */
  provider?: BillingProvider
  /** "Pay with bKash", "Pay with Nagad", "Pay now". */
  label: string
  /** Short wallet name ("bKash"), "" on the card rail. */
  name: string
  /** The rail's default (shown first). */
  primary: boolean
  /** Public link for someone who is not the owner (`pay_urls[provider]`, else `pay_url`). */
  href?: string
}

export interface PayChoice {
  options: PayOption[]
  /** Wallets offered on this rail but not usable now, with why (shown as a note, never as a dead button). */
  unavailable: Array<{ provider: BillingProvider; name: string; reason: string }>
  /** No option can collect right now. */
  blocked: boolean
}

const REASON: Record<NonNullable<PayProvider['reason']>, string> = {
  killed: 'switched off for now',
  credentials_missing: 'not set up yet',
}

/**
 * The pay buttons for an open invoice. Bangladesh rail: one per usable wallet, default first; a server without
 * `pay_providers` (before 2026-12-02) gets bKash only. Card rail: a single "Pay now".
 */
export function payChoice(invoice: Pick<Invoice, 'rail' | 'pay_url' | 'pay_urls'>, sub?: Pick<Subscription, 'pay_providers'> | null): PayChoice {
  if (invoice.rail !== 'bkash') {
    return { options: [{ label: 'Pay now', name: '', primary: true, href: invoice.pay_url }], unavailable: [], blocked: false }
  }
  const listed = (sub?.pay_providers ?? []).filter((p) => p.name === 'bkash' || p.name === 'nagad')
  if (!listed.length) {
    return { options: [{ provider: 'bkash', label: 'Pay with bKash', name: 'bKash', primary: true, href: invoice.pay_urls?.bkash ?? invoice.pay_url }], unavailable: [], blocked: false }
  }
  const sorted = [...listed].sort((a, b) => Number(b.default) - Number(a.default) || a.name.localeCompare(b.name))
  const options: PayOption[] = sorted
    .filter((p) => p.usable)
    .map((p, i) => {
      const name = WALLET_LABEL[p.name as 'bkash' | 'nagad'] ?? p.label
      return { provider: p.name, label: `Pay with ${name}`, name, primary: i === 0, href: invoice.pay_urls?.[p.name as 'bkash' | 'nagad'] ?? (p.default ? invoice.pay_url : undefined) }
    })
  const unavailable = sorted
    .filter((p) => !p.usable)
    .map((p) => ({ provider: p.name, name: WALLET_LABEL[p.name as 'bkash' | 'nagad'] ?? p.label, reason: p.reason ? REASON[p.reason] : 'unavailable for now' }))
  return { options, unavailable, blocked: options.length === 0 }
}

/** "bKash and Nagad", "bKash", "card". */
export function railPayText(rail: string, sub?: Pick<Subscription, 'pay_providers'> | null): string {
  if (rail !== 'bkash') return 'card'
  const names = (sub?.pay_providers ?? []).filter((p) => p.name === 'bkash' || p.name === 'nagad').map((p) => WALLET_LABEL[p.name as 'bkash' | 'nagad'])
  if (!names.length) return 'bKash'
  return names.length === 1 ? names[0]! : `${names.slice(0, -1).join(', ')} or ${names.at(-1)}`
}

/** A 503 from the chosen provider: the message names the other wallet when one is usable. */
export function providerProblemText(code: string | undefined, provider: BillingProvider | undefined, choice: PayChoice): string | null {
  if (code !== 'provider_disabled' && code !== 'provider_not_ready' && code !== 'payment_provider_unavailable') return null
  const name = provider ? (WALLET_LABEL[provider as 'bkash' | 'nagad'] ?? provider) : 'This payment method'
  const other = choice.options.find((o) => o.provider && o.provider !== provider)
  if (code === 'payment_provider_unavailable') return 'No payment method can collect right now. Try again in a little while.'
  return `${name} cannot take payments right now.${other ? ` Pay with ${other.name} instead.` : ' Try again in a little while.'}`
}
