import type { OrderStatus } from '@owletly/sdk'
import type { DeliveryZone, PaymentMethod, ReturnState } from '@owletly/sdk/modules/sales'
import { ORDER_STATUS, type Tone } from '@owletly/ui'

/** The COD lifecycle as merchants think of it: stations grouped by where the parcel is. */
export const LIFECYCLE_GROUPS: { id: string; label: string; statuses: OrderStatus[] }[] = [
  { id: 'before', label: 'Before shipping', statuses: ['draft', 'pending_verification', 'voice_confirming', 'advance_required', 'ready_for_dispatch'] },
  { id: 'road', label: 'On the road', statuses: ['dispatched'] },
  { id: 'outcome', label: 'Outcome', statuses: ['delivered', 'refused', 'returned'] },
  { id: 'stopped', label: 'Stopped', statuses: ['cancelled'] },
]

export const ALL_STATUSES: OrderStatus[] = LIFECYCLE_GROUPS.flatMap((g) => g.statuses)

/** Statuses where the shop has to do something before the parcel leaves. */
export const NEEDS_ACTION: OrderStatus[] = ['pending_verification', 'voice_confirming', 'advance_required', 'ready_for_dispatch']

export const FINAL_STATUSES: OrderStatus[] = ['delivered', 'refused', 'returned', 'cancelled']

export function statusLabel(s: string): string {
  return ORDER_STATUS[s as OrderStatus]?.label ?? s.replace(/_/g, ' ')
}

/**
 * Verb for moving an order into a status (buttons name the action, never "OK").
 * Reason prompts use the same words.
 */
export const TRANSITION_VERB: Record<OrderStatus, string> = {
  draft: 'Back to draft',
  pending_verification: 'Confirm order',
  voice_confirming: 'Confirm by call',
  advance_required: 'Ask for advance',
  ready_for_dispatch: 'Mark ready to ship',
  dispatched: 'Hand to courier',
  delivered: 'Mark delivered',
  refused: 'Mark refused',
  returned: 'Mark returned',
  cancelled: 'Cancel order',
}

/** Which transitions need a reason before they run (the others accept an optional note). */
export const REASON_REQUIRED: OrderStatus[] = ['cancelled', 'refused', 'returned', 'advance_required']

/** Default reasons offered per target status (the person can type their own). */
export const REASON_PRESETS: Partial<Record<OrderStatus, string[]>> = {
  cancelled: ['Customer cancelled in chat', 'Duplicate order', 'Out of stock', 'Could not reach the customer', 'Advance fee not paid'],
  refused: ['Customer refused at the door', 'Customer unreachable', 'Wrong address'],
  returned: ['Courier returned the parcel', 'Damaged in transit'],
  advance_required: ['High-risk number, advance delivery charge asked', 'Outside Dhaka first order'],
  voice_confirming: ['Automated call placed', 'Calling the customer'],
  ready_for_dispatch: ['Customer confirmed in chat', 'Verified on call', 'Advance received'],
  delivered: ['Courier confirmed delivery', 'Delivered by own rider'],
  dispatched: ['Handed to courier'],
}

export const COURIERS = [
  { value: 'steadfast', label: 'Steadfast' },
  { value: 'pathao', label: 'Pathao' },
  { value: 'redx', label: 'RedX' },
  { value: 'paperfly', label: 'Paperfly' },
  { value: 'sundarban', label: 'Sundarban' },
  { value: 'own_rider', label: 'Own rider' },
]

export function courierLabel(c: string): string {
  return COURIERS.find((x) => x.value === c)?.label ?? (c ? c.charAt(0).toUpperCase() + c.slice(1) : '')
}

export const PAYMENT_LABEL: Record<PaymentMethod, string> = {
  cod: 'Cash on delivery',
  prepaid: 'Paid in advance',
  partial: 'Part paid, rest on delivery',
}

export function paymentLabel(m: string, provider?: string): string {
  const base = PAYMENT_LABEL[m as PaymentMethod] ?? m
  if (provider && m !== 'cod') return `${base} (${provider.charAt(0).toUpperCase()}${provider.slice(1)})`
  return base
}

/**
 * How an order's delivery was priced: Bangladesh's courier zones, or outside Bangladesh the shop's own shipping (its
 * flat rate, free over the threshold) or pickup (BUG-0490).
 */
export const DELIVERY_ZONE_LABEL: Record<DeliveryZone, string> = {
  inside_dhaka: 'Inside Dhaka',
  outside_dhaka: 'Outside Dhaka',
  shipping: 'Shipping',
  pickup: 'Pickup',
}

export function zoneLabel(z: string): string {
  return DELIVERY_ZONE_LABEL[z as DeliveryZone] ?? z
}

export const RETURN_STATE: Record<ReturnState, { label: string; tone: Tone }> = {
  requested: { label: 'Requested', tone: 'info' },
  received: { label: 'Received', tone: 'degraded' },
  refunded: { label: 'Refunded', tone: 'ok' },
  rejected: { label: 'Rejected', tone: 'neutral' },
}

export function priceRuleLabel(rule: string): string | null {
  if (!rule || rule === 'base') return null
  if (rule === 'season') return 'Season price'
  if (rule === 'off_season') return 'Off-season price'
  if (rule === 'pre_order') return 'Pre-order'
  if (rule === 'voucher_gift') return 'Voucher gift'
  if (rule.startsWith('event:')) return `Event: ${rule.slice(6)}`
  return rule
}

/** Field a voucher-related problem code belongs to (so the create form shows it under the voucher box). */
export const VOUCHER_CODES = new Set([
  'voucher_not_found',
  'voucher_expired',
  'voucher_already_redeemed',
  'voucher_min_order_not_met',
  'voucher_not_for_this_customer',
  'vouchers_unavailable',
])
