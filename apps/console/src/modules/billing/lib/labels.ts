import { Ban, CalendarClock, CircleCheck, CircleDashed, CircleX, FileText, Hourglass, Lock, Sparkles, TriangleAlert, type LucideIcon } from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type { BillingInterval, BillingRail, BillingReturnResult, InvoiceKind, InvoiceStatus, LimitKey, SubscriptionStatus } from '@owletly/sdk/modules/billing'

export interface Look {
  tone: Tone
  icon: LucideIcon
  label: string
}

export const SUBSCRIPTION_STATUS: Record<SubscriptionStatus, Look> = {
  trialing: { tone: 'info', icon: Sparkles, label: 'Free trial' },
  active: { tone: 'ok', icon: CircleCheck, label: 'Active' },
  past_due: { tone: 'degraded', icon: TriangleAlert, label: 'Payment overdue' },
  grace: { tone: 'down', icon: Hourglass, label: 'Final notice' },
  suspended: { tone: 'down', icon: Lock, label: 'Suspended' },
  cancelled: { tone: 'neutral', icon: Ban, label: 'Cancelled' },
}

export const INVOICE_STATUS: Record<InvoiceStatus, Look> = {
  draft: { tone: 'neutral', icon: FileText, label: 'Draft' },
  open: { tone: 'degraded', icon: CalendarClock, label: 'Unpaid' },
  paid: { tone: 'ok', icon: CircleCheck, label: 'Paid' },
  void: { tone: 'neutral', icon: CircleX, label: 'Void' },
  uncollectible: { tone: 'down', icon: CircleX, label: 'Uncollectible' },
}

export function lookOf<T extends string>(map: Record<T, Look>, v: string): Look {
  return map[v as T] ?? { tone: 'neutral', icon: CircleDashed, label: humanize(v) }
}

export const INVOICE_KIND: Record<InvoiceKind, string> = {
  subscribe: 'Plan purchase',
  renewal: 'Renewal',
  provider: 'Card subscription',
}

/** How the workspace pays owletly, in the merchant's words. */
export const RAIL_TEXT: Record<BillingRail, { short: string; long: string }> = {
  bkash: { short: 'bKash or Nagad', long: 'Owletly sends an invoice each billing period; you pay it with bKash or Nagad, whichever you choose.' },
  stripe: { short: 'Card (Stripe)', long: 'Stripe charges your card each billing period; card details stay with Stripe.' },
}

export function intervalText(interval: BillingInterval | string, count = 1): string {
  const unit = interval === 'year' ? 'year' : 'month'
  return count > 1 ? `every ${count} ${unit}s` : `a ${unit}`
}

export const LIMIT_LABEL: Record<LimitKey, string> = {
  seats: 'Team seats',
  orders_per_month: 'Orders a month',
  ai_conversations: 'AI conversations a month',
  shield_checks: 'Order risk checks a month',
}

/** Units after a number in running text, singular and plural ("1 team seat", "500 AI conversations a month"). */
const LIMIT_UNIT: Record<LimitKey, [string, string]> = {
  seats: ['team seat', 'team seats'],
  orders_per_month: ['order a month', 'orders a month'],
  ai_conversations: ['AI conversation a month', 'AI conversations a month'],
  shield_checks: ['order risk check a month', 'order risk checks a month'],
}

/** The plan's limits in a fixed order; a missing key means unlimited (billing.md §3.1). */
export function limitRows(limits: Partial<Record<string, number>>): { key: string; label: string; value: number | null; unit: string }[] {
  const keys: LimitKey[] = ['seats', 'orders_per_month', 'ai_conversations', 'shield_checks']
  return keys.map((k) => {
    const value = typeof limits[k] === 'number' ? limits[k]! : null
    return { key: k, label: LIMIT_LABEL[k], value, unit: LIMIT_UNIT[k][value === 1 ? 0 : 1] }
  })
}

/** The billing page's `?result=` after a payment or checkout came back (a hint: the subscription is refetched). */
export const RETURN_TEXT: Record<BillingReturnResult, { tone: 'ok' | 'info' | 'down' | 'neutral'; title: string; body: string }> = {
  paid: { tone: 'ok', title: 'Payment received', body: 'Thank you. The invoice is paid and your plan is up to date.' },
  active: { tone: 'ok', title: 'Subscription active', body: 'Your card subscription is set up. Stripe renews it automatically.' },
  pending: { tone: 'info', title: 'Payment is being confirmed', body: 'The provider has not confirmed it yet. This page updates in a minute.' },
  failed: { tone: 'down', title: 'Payment did not go through', body: 'Nothing was charged. Try again, pay with the other wallet, or use another card.' },
  mismatch: { tone: 'down', title: 'Payment amount did not match', body: 'The amount paid differs from the invoice, so it was not applied. Contact Owletly support with the invoice number.' },
  ignored: { tone: 'neutral', title: 'Nothing changed', body: 'This payment link was already used or is no longer needed.' },
  cancelled: { tone: 'neutral', title: 'Payment cancelled', body: 'You left the payment page before paying. Nothing was charged.' },
  closed: { tone: 'neutral', title: 'Invoice already settled', body: 'This invoice is no longer open, so there is nothing to pay.' },
  unapplied: {
    tone: 'info',
    title: 'This invoice was already paid',
    body: 'Your payment arrived after the invoice was settled another way, so it was not applied. Owletly support refunds or credits it; you will get a notice.',
  },
}

/** "growth" → plan display name from the catalog when known. */
export function humanize(s: string): string {
  const t = s.replace(/[_.]+/g, ' ').trim()
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : s
}

/**
 * The legal issuer line: the issuer setting's public name (founders B-01, 2026-12-07: "Lumetrix · Owletly team" on every
 * rail), so the line is "Billed by Lumetrix · Owletly team". No other entity name ever reaches a workspace.
 */
export function billedBy(issuer: string | undefined): string | undefined {
  const name = issuer?.trim()
  return name ? `Billed by ${name}` : undefined
}
