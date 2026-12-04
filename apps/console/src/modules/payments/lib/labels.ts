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
  provider_killed: 'Paused by the owletly operations team. Payments already started still finish.',
  credentials_missing: 'Add your bKash merchant credentials to take payments.',
  onboarding_incomplete: 'Finish the Stripe onboarding to take payments.',
  live_mode_gated: 'Live payments are not switched on for owletly yet. Test mode works.',
  platform_not_configured: 'Card payments are not set up on the owletly side yet. Ask owletly support.',
  disconnected: 'Disconnected. Connect again to take payments.',
}

/** Reasons typed apart from `ProviderReason` (the dormant Bangladesh card contingency, from 2026-12-03). */
const EXTRA_REASON_TEXT: Record<string, string> = {
  contingency_off: 'Not offered right now. owletly opens card payments for Bangladeshi shops only when needed.',
}

export function reasonText(r: string | undefined): string | undefined {
  if (!r) return undefined
  return REASON_TEXT[r as ProviderReason] ?? EXTRA_REASON_TEXT[r] ?? humanize(r)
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
