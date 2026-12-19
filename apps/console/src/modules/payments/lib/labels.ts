import {
  Ban,
  CircleCheck,
  CircleDashed,
  CircleX,
  Clock,
  Hourglass,
  Scale,
  ShieldAlert,
  Undo2,
  type LucideIcon,
} from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type {
  DisputeStatus,
  PaymentMode,
  AnyProviderName,
  PaymentPurpose,
  PaymentStatus,
  ProviderAccountStatus,
  ProviderReason,
  RefundStatus,
} from '@owletly/sdk/modules/payments'

/** Every status carries a tone, an icon and a word (brand §4.6: never colour alone). */
export interface StatusLook {
  tone: Tone
  icon: LucideIcon
  label: string
}

export const PAYMENT_STATUS: Record<PaymentStatus, StatusLook> = {
  created: { tone: 'neutral', icon: CircleDashed, label: 'Created' },
  requires_action: { tone: 'info', icon: Hourglass, label: 'Waiting for payer' },
  authorised: { tone: 'info', icon: Clock, label: 'Authorised' },
  captured: { tone: 'ok', icon: CircleCheck, label: 'Paid' },
  partially_refunded: { tone: 'degraded', icon: Undo2, label: 'Partly refunded' },
  refunded: { tone: 'neutral', icon: Undo2, label: 'Refunded' },
  disputed: { tone: 'down', icon: ShieldAlert, label: 'Disputed' },
  failed: { tone: 'down', icon: CircleX, label: 'Failed' },
  expired: { tone: 'neutral', icon: Hourglass, label: 'Expired' },
  voided: { tone: 'neutral', icon: Ban, label: 'Voided' },
  cancelled: { tone: 'neutral', icon: Ban, label: 'Cancelled' },
}

export function paymentStatusLook(status: string): StatusLook {
  return PAYMENT_STATUS[status as PaymentStatus] ?? { tone: 'neutral', icon: CircleDashed, label: humanize(status) }
}

export const REFUND_STATUS: Record<RefundStatus, StatusLook> = {
  pending: { tone: 'info', icon: Hourglass, label: 'Pending' },
  succeeded: { tone: 'ok', icon: CircleCheck, label: 'Refunded' },
  failed: { tone: 'down', icon: CircleX, label: 'Failed' },
}

export const DISPUTE_STATUS: Record<DisputeStatus, StatusLook> = {
  open: { tone: 'down', icon: Scale, label: 'Open' },
  won: { tone: 'ok', icon: CircleCheck, label: 'Won' },
  lost: { tone: 'down', icon: CircleX, label: 'Lost' },
  closed: { tone: 'neutral', icon: CircleDashed, label: 'Closed' },
}

export const ACCOUNT_STATUS: Record<ProviderAccountStatus, StatusLook> = {
  pending: { tone: 'degraded', icon: Hourglass, label: 'Setup not finished' },
  active: { tone: 'ok', icon: CircleCheck, label: 'Active' },
  restricted: { tone: 'down', icon: ShieldAlert, label: 'Restricted by Stripe' },
  disabled: { tone: 'neutral', icon: Ban, label: 'Disconnected' },
}

/** Provider names as merchants know them. Never "owletly Pay" (brand §2.4). */
export const PROVIDER_LABEL: Record<AnyProviderName, string> = {
  bkash: 'bKash',
  nagad: 'Nagad',
  stripe: 'Stripe',
  sslcommerz: 'SSLCommerz',
}

export function providerLabel(p: string | undefined | null): string {
  if (!p) return 'Unknown'
  return PROVIDER_LABEL[p as AnyProviderName] ?? humanize(p)
}

export const PURPOSE_LABEL: Record<PaymentPurpose, string> = {
  order_prepayment: 'Order prepayment',
  advance_fee: 'Advance delivery charge',
}

export function purposeLabel(p: string): string {
  return PURPOSE_LABEL[p as PaymentPurpose] ?? humanize(p)
}

/** Why a provider cannot take a new payment, as a sentence the merchant can act on. */
export const REASON_TEXT: Record<ProviderReason, string> = {
  not_in_country_pack: 'Not offered in your country.',
  disabled_for_tenant: 'Switched off for this workspace.',
  provider_killed: 'Paused by the Owletly operations team. Payments already started still finish.',
  credentials_missing: 'Add your bKash merchant credentials to take payments.',
  onboarding_incomplete: 'Finish the Stripe onboarding to take payments.',
  live_mode_gated: 'Live payments are not switched on for Owletly yet. Test mode works.',
  platform_not_configured: 'Card payments are not set up on the Owletly side yet. Ask Owletly support.',
  disconnected: 'Disconnected. Connect again to take payments.',
}

/**
 * Reasons typed apart from `ProviderReason`: the dormant Bangladesh card contingency (from 2026-12-03), an operator
 * override of the workspace's providers (from 2026-12-18, BUG-0481; `PaymentSettings.override` says why) and a Stripe
 * account Owletly does not charge on (`ConnectReason`: not the merchant's own, D-587, or recorded in the other
 * environment, BUG-0493), which Connect Stripe replaces (BUG-1004: the line read "Reconnect required").
 */
const EXTRA_REASON_TEXT: Record<string, string> = {
  contingency_off: 'Not offered right now. Owletly opens card payments for Bangladeshi shops only when needed.',
  operator_override: 'Paused for your shop by the Owletly operations team. Payments already started still finish.',
  reconnect_required: 'This Stripe account cannot be used for card payments here. Connect Stripe again to replace it.',
}

export function reasonText(r: string | undefined): string | undefined {
  if (!r) return undefined
  return REASON_TEXT[r as ProviderReason] ?? EXTRA_REASON_TEXT[r] ?? humanize(r)
}

/**
 * The connected Stripe account's `last_error` as a sentence with the next step (BUG-1003: the card showed the raw code).
 * The server writes account_other_environment for an account recorded in the other environment (simulator or Stripe,
 * BUG-0493, or Stripe's other mode, test or live, when Stripe does not know it in the current one, BUG-1005),
 * account_not_merchant_owned for one that is not the merchant's own full Stripe account (D-587), and the error code of
 * a failed status pull otherwise (not_found when Stripe no longer knows the account). Only the first two are replaced
 * by Connect Stripe: not_found sends the merchant to support (stripeAccountGone).
 */
export const ACCOUNT_ERROR_TEXT: Record<string, string> = {
  account_other_environment:
    'This Stripe account was connected in another Owletly environment (simulated payments, or Stripe’s other mode: test or live) and cannot be used here. Connect Stripe again to set up this environment’s account.',
  account_not_merchant_owned: 'This is not your own full Stripe account, so Owletly takes no card payments on it. Connect Stripe again to set up your own account.',
  not_found: 'Stripe no longer finds this account, so Owletly cannot take card payments on it. Contact Owletly support to set up a new one.',
}

/** Any other code: a neutral sentence, never the code itself. */
export const ACCOUNT_ERROR_FALLBACK = 'Owletly could not check this account with Stripe. Try Refresh status; if it persists, contact Owletly support.'

export function accountErrorText(code: string | null | undefined): string | undefined {
  if (!code) return undefined
  return ACCOUNT_ERROR_TEXT[code] ?? ACCOUNT_ERROR_FALLBACK
}

/**
 * The `last_error` codes of a Stripe account Connect Stripe replaces with a new one (provider reason
 * `reconnect_required`): it may be active with charges on, yet Owletly never charges on it (BUG-1004).
 */
export const REPLACED_ON_CONNECT: readonly string[] = ['account_other_environment', 'account_not_merchant_owned']

/** Whether the Stripe card must offer "Connect Stripe again": the server's reason, or the account's own last_error. */
export function stripeNeedsReconnect(p: { reason?: string; account?: { last_error?: string | null } | null }): boolean {
  return p.reason === 'reconnect_required' || REPLACED_ON_CONNECT.includes(p.account?.last_error ?? '')
}

/**
 * Whether Stripe no longer finds the connected account (its last status pull answered 404, last_error not_found). No
 * button on the card helps: Connect Stripe reuses the stored account (connect.go keeps a same-mode account), so its
 * onboarding link fails with not_found too. The card offers no setup button and sends the merchant to support
 * (BUG-1003). In simulator mode the next status pull restores the account from the workspace's row and clears it.
 */
export function stripeAccountGone(account: { last_error?: string | null } | null | undefined): boolean {
  return account?.last_error === 'not_found'
}

export interface ModeLook {
  tone: Tone
  label: string
  /** True when no real money moves: show it loudly. */
  test: boolean
  hint: string
}

export function modeLook(mode: PaymentMode | string | undefined): ModeLook {
  if (mode === 'live') return { tone: 'ok', label: 'Live', test: false, hint: 'Real money moves.' }
  if (mode === 'test') return { tone: 'degraded', label: 'Test mode', test: true, hint: 'Provider test mode: no real money moves.' }
  return { tone: 'degraded', label: 'Simulator', test: true, hint: 'Simulated payments: no real money moves and no provider is called.' }
}

/** Status groups for the transactions filter (server takes comma-separated statuses). */
export const STATUS_GROUPS: { value: string; label: string; statuses: PaymentStatus[] }[] = [
  { value: 'paid', label: 'Paid', statuses: ['captured', 'partially_refunded'] },
  { value: 'open', label: 'Waiting', statuses: ['created', 'requires_action', 'authorised'] },
  { value: 'refunded', label: 'Refunded', statuses: ['refunded', 'partially_refunded'] },
  { value: 'disputed', label: 'Disputed', statuses: ['disputed'] },
  { value: 'unpaid', label: 'Failed or expired', statuses: ['failed', 'expired', 'cancelled', 'voided'] },
]

export function statusesForGroup(group: string | null | undefined): string | undefined {
  const g = STATUS_GROUPS.find((x) => x.value === group)
  return g ? g.statuses.join(',') : undefined
}

/** "partially_refunded" → "Partially refunded". */
export function humanize(s: string): string {
  const t = s.replace(/[_.]+/g, ' ').trim()
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : s
}

/** "Visa ending 4242, expires 04/29" / "bKash 01•••0001". Only brand, last 4 and expiry are ever stored (SAQ A). */
export function paymentMethodText(m: { type: string; brand?: string; last4?: string; exp_month?: number; exp_year?: number } | undefined): string | undefined {
  if (!m) return undefined
  const brand = m.brand ? humanize(m.brand) : m.type === 'bkash' ? 'bKash' : m.type === 'card' ? 'Card' : humanize(m.type)
  const parts = [brand]
  if (m.last4) parts.push(`ending ${m.last4}`)
  let out = parts.join(' ')
  if (m.exp_month && m.exp_year) out += `, expires ${String(m.exp_month).padStart(2, '0')}/${String(m.exp_year).slice(-2)}`
  return out
}
