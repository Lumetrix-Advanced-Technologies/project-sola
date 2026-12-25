import { Ban, CalendarClock, CircleCheck, CircleDashed, CircleX, FileText, Hourglass, Lock, Sparkles, TriangleAlert, type LucideIcon } from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type { AnyInvoiceKind, BillingInterval, BillingRail, BillingRefund, CheckoutReturnResult, InvoiceStatus, ItemStatus, LimitKey, SubscriptionStatus } from '@owletly/sdk/modules/billing'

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

export const INVOICE_KIND: Record<AnyInvoiceKind, string> = {
  subscribe: 'Plan purchase',
  renewal: 'Renewal',
  provider: 'Card subscription',
  upgrade: 'Upgrade (rest of the period)',
  tokens: 'Action tokens',
}

/** A module's place in the subscription (per-module billing). */
export const ITEM_STATUS: Record<ItemStatus, { tone: Tone; label: string }> = {
  active: { tone: 'ok', label: 'Active' },
  removing: { tone: 'degraded', label: 'Ends with the period' },
  scheduled: { tone: 'info', label: 'Starts next period' },
}

/** A refund Owletly owes or made (P2-09: back to the paying wallet or card unless the merchant asked in writing for a credit). */
export const REFUND_STATUS: Record<BillingRefund['status'], { tone: Tone; label: string; text: string }> = {
  pending: { tone: 'info', label: 'Being refunded', text: 'Owletly is refunding it to the account that paid.' },
  refunded: { tone: 'ok', label: 'Refunded', text: 'Refunded to the account that paid.' },
  manual_required: { tone: 'degraded', label: 'Refund by hand', text: 'Owletly’s team refunds this one by hand and records the reference.' },
  credit_requested: { tone: 'neutral', label: 'Credit', text: 'Credited to your next invoice, as you asked in writing.' },
  failed: { tone: 'down', label: 'Refund failed', text: 'The provider refused the refund. Owletly’s team is on it and will contact you.' },
}

export const REFUND_REASON: Record<BillingRefund['reason'], string> = {
  duplicate_subscription: 'Second subscription paid by mistake',
  closed_invoice: 'Invoice paid twice',
  // D-1133 (2026-12-11): an untouched token pack, refunded on the owner's request within the catalogue's window
  // (TokensView.pack_refund_business_days; packRefundText says it)
  pack_unused: 'Unused token pack, refunded on your request',
}

/** A refund's reason in words (a reason added later reads generically). */
export function refundReasonText(reason: string): string {
  return REFUND_REASON[reason] ?? 'Refund'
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
  locations: 'Branches and warehouses',
  pos_outlets: 'POS outlets',
}

/** Units after a number in running text, singular and plural ("1 team seat", "500 AI conversations a month"). */
const LIMIT_UNIT: Record<LimitKey, [string, string]> = {
  seats: ['team seat', 'team seats'],
  orders_per_month: ['order a month', 'orders a month'],
  ai_conversations: ['AI conversation a month', 'AI conversations a month'],
  shield_checks: ['order risk check a month', 'order risk checks a month'],
  locations: ['branch or warehouse', 'branches and warehouses'],
  pos_outlets: ['POS outlet', 'POS outlets'],
}

/**
 * The plan's limits in a fixed order; a missing key means unlimited (billing.md §3.1). POS outlets show only when the
 * plan sets them (an ERP tier with POS, track B9): a plan without POS has no outlets, not unlimited ones.
 */
export function limitRows(limits: Partial<Record<string, number>>): { key: string; label: string; value: number | null; unit: string }[] {
  const keys: LimitKey[] = ['seats', 'orders_per_month', 'ai_conversations', 'shield_checks', 'locations']
  if (typeof limits.pos_outlets === 'number') keys.push('pos_outlets')
  return keys.map((k) => {
    const value = typeof limits[k] === 'number' ? limits[k]! : null
    return { key: k, label: LIMIT_LABEL[k], value, unit: LIMIT_UNIT[k][value === 1 ? 0 : 1] }
  })
}

/** The billing page's `?result=` after a payment or checkout came back (a hint: the subscription is refetched). */
export const RETURN_TEXT: Record<CheckoutReturnResult, { tone: 'ok' | 'info' | 'down' | 'neutral'; title: string; body: string }> = {
  paid: { tone: 'ok', title: 'Payment received', body: 'Thank you. The invoice is paid and your plan is up to date.' },
  active: { tone: 'ok', title: 'Subscription active', body: 'Your card subscription is set up. Stripe renews it automatically.' },
  pending: { tone: 'info', title: 'Payment is being confirmed', body: 'The provider has not confirmed it yet. This page updates in a minute.' },
  failed: { tone: 'down', title: 'Payment did not go through', body: 'Nothing was charged. Try again, pay with the other wallet, or use another card.' },
  mismatch: { tone: 'down', title: 'Payment amount did not match', body: 'The amount paid differs from the invoice, so it was not applied. Contact Owletly support with the invoice number.' },
  ignored: { tone: 'neutral', title: 'Nothing changed', body: 'This payment link was already used or is no longer needed.' },
  cancelled: { tone: 'neutral', title: 'Payment cancelled', body: 'You left the payment page before paying. Nothing was charged.' },
  closed: { tone: 'neutral', title: 'Invoice already settled', body: 'This invoice is no longer open, so there is nothing to pay.' },
  duplicate: {
    tone: 'info',
    title: 'You already had a subscription',
    body: 'That checkout started a second subscription. Owletly cancelled it and is refunding its payment to your card; your plan did not change.',
  },
  unapplied: {
    tone: 'info',
    title: 'This invoice was already paid',
    body: 'Your payment arrived after the invoice was settled another way, so it was not applied. Owletly refunds it to the wallet that paid (or credits it, if you ask in writing); see Refunds below.',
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
