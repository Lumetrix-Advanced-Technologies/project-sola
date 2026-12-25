import {
  Ban,
  BadgeCheck,
  CircleCheck,
  CircleDashed,
  CircleX,
  Clock,
  Hourglass,
  MapPinOff,
  PackageCheck,
  PhoneCall,
  PhoneMissed,
  PhoneOff,
  RotateCw,
  ShieldAlert,
  ShieldCheck,
  Smartphone,
  Star,
  Truck,
  Undo2,
  UserPlus,
  UserRoundSearch,
  Wallet,
  WifiOff,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type {
  AdvanceMode,
  AdvanceRefundOutside,
  AdvanceStatus,
  BlacklistReasonCode,
  CallStatus,
  CourierProvider,
  Decision,
  DecisionBasis,
  OverrideDecision,
  ReasonCode,
  ReportStatus,
  ShipmentStatus,
  VerificationState,
  WalletProvider,
} from '@owletly/sdk/modules/shield'

/**
 * Words for every shield enum. Brand rule (§8.5, §10.3): risk decisions are words plus reason codes,
 * never colour alone, and never "fraud" or "fake" about a person. Statuses carry an icon and a word.
 */
export interface Label {
  label: string
  /** Bengali (merchant console microcopy, brand §10.4). */
  bn?: string
  icon: LucideIcon
  tone: Tone
  hint?: string
}

export const DECISION: Record<Decision, Label> = {
  auto_approve: { label: 'Auto-approve', bn: 'অটো-অনুমোদন', icon: ShieldCheck, tone: 'neutral', hint: 'Ships without a call.' },
  voice_confirm: { label: 'Voice confirm', bn: 'ভয়েস কনফার্ম', icon: PhoneCall, tone: 'neutral', hint: 'An automated call asks the customer to confirm.' },
  advance_fee: { label: 'Advance fee', bn: 'অগ্রিম ডেলিভারি চার্জ', icon: Wallet, tone: 'neutral', hint: 'The customer pays the delivery charge in advance.' },
}

export const DECISIONS: Decision[] = ['auto_approve', 'voice_confirm', 'advance_fee']

export const OVERRIDE: Record<OverrideDecision, { label: string; action: string; done: string; help: string }> = {
  auto_approve: {
    label: 'Approve',
    action: 'Approve and ship',
    done: 'Order approved',
    help: 'Moves the order to ready for dispatch. Open advance links are closed.',
  },
  voice_confirm: { label: 'Voice confirm', action: 'Call the customer', done: 'Calling the customer', help: 'Places an automated confirmation call now.' },
  advance_fee: { label: 'Advance fee', action: 'Ask for an advance', done: 'Advance requested', help: 'Sends a bKash / Nagad link for the delivery charge.' },
  cancel: { label: 'Cancel', action: 'Cancel the order', done: 'Order cancelled', help: 'Cancels the order. Stock is released by sales.' },
}

export const BASIS: Record<DecisionBasis, string> = {
  score: 'by score',
  prepaid: 'prepaid',
  new_customer_policy: 'new-customer policy',
  blacklist_rule: 'reports rule',
}

export const BASIS_LONG: Record<DecisionBasis, string> = {
  score: 'The score fell in this band.',
  prepaid: 'Fully prepaid orders are always approved.',
  new_customer_policy: 'Your new-customer policy sets the minimum treatment for customers with no history.',
  blacklist_rule: 'Two or more verified reports from other shops always ask for an advance.',
}

export const REASON: Record<ReasonCode, { label: string; bn: string; icon: LucideIcon; explain: string }> = {
  BLACKLISTED: {
    label: 'Reported by other shops',
    bn: 'অন্য দোকানের রিপোর্ট',
    icon: ShieldAlert,
    explain: 'Verified reports from other merchants on the Owletly network.',
  },
  VELOCITY: {
    label: 'Many orders in 24 h',
    bn: '২৪ ঘণ্টায় অনেক অর্ডার',
    icon: Zap,
    explain: 'Orders from this number at different shops in the velocity window.',
  },
  DEVICE_REUSE: {
    label: 'One device, many numbers',
    bn: 'এক ডিভাইসে অনেক নম্বর',
    icon: Smartphone,
    explain: 'The device this order came from placed orders with several other phone numbers on Owletly checkout pages in the window (srs-2.1).',
  },
  HIGH_VALUE_NEW: {
    label: 'High value, first order',
    bn: 'নতুন গ্রাহক, বড় অর্ডার',
    icon: UserPlus,
    explain: 'A customer with no history placing an order above the high-value threshold.',
  },
  POOR_ADDRESS: { label: 'Incomplete address', bn: 'অসম্পূর্ণ ঠিকানা', icon: MapPinOff, explain: 'The address parser could not resolve enough of the address.' },
  LOYAL_CUSTOMER: { label: 'Loyal customer', bn: 'নিয়মিত গ্রাহক', icon: Star, explain: 'Delivered with you before and never refused.' },
  NEW_CUSTOMER: { label: 'New customer', bn: 'নতুন গ্রাহক', icon: UserRoundSearch, explain: 'Little or no delivery history anywhere. Informational, 0 points.' },
  TELEMETRY_DEGRADED: {
    label: 'Courier history unavailable',
    bn: 'কুরিয়ার তথ্য পাওয়া যায়নি',
    icon: WifiOff,
    explain: 'A courier did not answer in time; the score continued without its history.',
  },
  PREPAID: { label: 'Prepaid', bn: 'অগ্রিম পরিশোধিত', icon: BadgeCheck, explain: 'Fully prepaid orders skip scoring.' },
}

export function reasonLabel(code: string): string {
  return (REASON as Record<string, { label: string }>)[code]?.label ?? code.replace(/_/g, ' ').toLowerCase()
}

export const VERIFICATION_STATE: Record<VerificationState, Label> = {
  assessing: { label: 'Scoring', icon: CircleDashed, tone: 'neutral' },
  voice_pending: { label: 'Call scheduled', icon: Clock, tone: 'info' },
  calling: { label: 'Calling', icon: PhoneCall, tone: 'info' },
  retry_wait: { label: 'Will call again', icon: RotateCw, tone: 'degraded' },
  exhausted: { label: 'No answer', icon: PhoneMissed, tone: 'degraded' },
  advance_pending: { label: 'Sending link', icon: Wallet, tone: 'info' },
  awaiting_payment: { label: 'Awaiting payment', icon: Hourglass, tone: 'degraded' },
  paid: { label: 'Advance paid', icon: CircleCheck, tone: 'ok' },
  expired: { label: 'Link expired', icon: Clock, tone: 'degraded' },
  manual_review: { label: 'Needs your review', icon: ShieldAlert, tone: 'degraded' },
  approved: { label: 'Approved', icon: CircleCheck, tone: 'ok' },
  rejected: { label: 'Cancelled', icon: CircleX, tone: 'neutral' },
}

export const VOICE_STATES: VerificationState[] = ['voice_pending', 'calling', 'retry_wait', 'exhausted']
export const ADVANCE_STATES: VerificationState[] = ['advance_pending', 'awaiting_payment', 'expired', 'paid']

export const CALL_STATUS: Record<CallStatus, Label> = {
  queued: { label: 'Queued', icon: Clock, tone: 'neutral' },
  ringing: { label: 'Ringing', icon: PhoneCall, tone: 'info' },
  answered: { label: 'Answered', icon: PhoneCall, tone: 'info' },
  confirmed: { label: 'Confirmed', icon: CircleCheck, tone: 'ok' },
  declined: { label: 'Declined', icon: PhoneOff, tone: 'down' },
  no_answer: { label: 'No answer', icon: PhoneMissed, tone: 'degraded' },
  failed: { label: 'Call failed', icon: CircleX, tone: 'down' },
}

export const VOICE_OUTCOME: Record<string, string> = {
  confirmed: 'Customer confirmed',
  declined: 'Customer cancelled',
  no_answer: 'No answer',
  unclear: 'Answer unclear',
  failed: 'Call failed',
  new_address: 'Asked to change the address',
}

export const ADVANCE_STATUS: Record<AdvanceStatus, Label> = {
  initiated: { label: 'Awaiting payment', icon: Hourglass, tone: 'degraded' },
  paid: { label: 'Paid', icon: CircleCheck, tone: 'ok' },
  failed: { label: 'Payment failed', icon: CircleX, tone: 'down' },
  expired: { label: 'Expired', icon: Clock, tone: 'neutral' },
  cancelled: { label: 'Closed', icon: Ban, tone: 'neutral' },
  refunded: { label: 'Refunded', icon: Undo2, tone: 'neutral' },
}

/** What an advance asks for, as the end of "Attempt 2, …" (BUG-0522: a prepayment read as a teammate's amount). */
export const ADVANCE_MODE: Record<AdvanceMode, string> = {
  delivery_charge: 'the delivery charge',
  percent: 'a share of the order',
  manual: 'an amount set by a teammate',
  prepayment: 'the whole amount due (prepaid order)',
}

export const WALLET: Record<WalletProvider, string> = { bkash: 'bKash', nagad: 'Nagad' }

/**
 * An advance fee's provider: a wallet, the Bangladesh card contingency's SSLCommerz store, or a card provider outside
 * Bangladesh (BUG-1052: the payments rail stores any payments provider). Another provider shows its own name.
 */
export const ADVANCE_PROVIDER: Record<string, string> = { ...WALLET, sslcommerz: 'Card (SSLCommerz)', stripe: 'Card (Stripe)' }

/**
 * Why an advance's money can only go back to the customer outside Owletly (shield's refund_outside, BUG-1021), and
 * what to do: refund it from the provider's merchant panel, then record that refund on the card. One reason says the
 * opposite first: `refund_outcome_unknown` (BUG-1092) is a refund Owletly already sent to the wallet and lost the
 * answer of, so the wallet may have made it; the merchant looks in the panel BEFORE refunding anything.
 */
export function refundOutsideText(reason: AdvanceRefundOutside, wallet: string): string {
  switch (reason) {
    case 'refund_outcome_unknown':
      return `Owletly asked ${wallet} to refund this advance but did not get its answer, so ${wallet} may already have refunded the customer. Look in your ${wallet} merchant panel first; record the refund you find or make there.`
    case 'refund_window_closed':
      return `${wallet} refunds a payment only within 60 days of it: refund the customer from your ${wallet} merchant panel, then record the refund here.`
    case 'no_refund_api':
      return `${wallet} has no refund call on this connection: refund the customer from your ${wallet} merchant panel, then record the refund here.`
    case 'wallet_rest':
      return `This connection refunds an advance once: refund the rest from your ${wallet} merchant panel, then record the refund here.`
    default:
      return `Owletly has no payment to refund: refund the customer from your ${wallet} merchant panel, then record the refund here.`
  }
}

export const COURIER: Record<CourierProvider, string> = { steadfast: 'Steadfast', pathao: 'Pathao', redx: 'RedX' }
export const COURIERS: CourierProvider[] = ['steadfast', 'pathao', 'redx']

export function courierLabel(c: string | null | undefined): string {
  if (!c) return '—'
  return (COURIER as Record<string, string>)[c] ?? c
}

export const SHIPMENT_STATUS: Record<ShipmentStatus, Label> = {
  booked: { label: 'Booked', icon: PackageCheck, tone: 'neutral' },
  in_transit: { label: 'In transit', icon: Truck, tone: 'info' },
  delivered: { label: 'Delivered', icon: CircleCheck, tone: 'ok' },
  returned: { label: 'Returned', icon: Undo2, tone: 'degraded' },
  cancelled: { label: 'Cancelled', icon: CircleX, tone: 'neutral' },
}

export const SHIPMENT_STATUSES: ShipmentStatus[] = ['booked', 'in_transit', 'delivered', 'returned', 'cancelled']

/** Courier status strings as couriers send them → words (unknown ones are shown as given). */
export function courierStatusLabel(s: string | null | undefined): string {
  if (!s) return ''
  const map: Record<string, string> = {
    pending: 'Waiting for pickup',
    picked_up: 'Picked up',
    in_transit: 'On the way',
    out_for_delivery: 'Out for delivery',
    delivered: 'Delivered',
    partial_delivered: 'Partly delivered',
    hold: 'On hold',
    returned: 'Returned to you',
    return: 'Returned to you',
    cancelled: 'Cancelled',
    refused: 'Refused at the door',
  }
  return map[s] ?? s.replace(/_/g, ' ')
}

export const REPORT_REASON: Record<BlacklistReasonCode, string> = {
  refused_delivery: 'Refused the delivery',
  repeated_returns: 'Returns parcels again and again',
  fake_order: 'Order nobody meant to receive',
  payment_fraud: 'Payment problem',
  abusive: 'Abusive to staff or riders',
  other: 'Something else',
}

export const REPORT_REASONS: BlacklistReasonCode[] = ['refused_delivery', 'repeated_returns', 'fake_order', 'payment_fraud', 'abusive', 'other']

export const REPORT_STATUS: Record<ReportStatus, Label> = {
  active: { label: 'Active', icon: ShieldAlert, tone: 'neutral' },
  withdrawn: { label: 'Withdrawn', icon: Undo2, tone: 'neutral' },
  rejected: { label: 'Not accepted', icon: CircleX, tone: 'neutral' },
  expired: { label: 'Expired', icon: Clock, tone: 'neutral' },
}

export const CHANNEL: Record<string, string> = {
  messenger: 'Messenger',
  whatsapp: 'WhatsApp',
  instagram: 'Instagram',
  web: 'Web checkout',
  live_stream: 'Live',
  pos: 'Shop counter',
  manual: 'Entered by staff',
  phone: 'Phone',
}

export function channelLabel(c: string | null | undefined): string {
  if (!c) return '—'
  return CHANNEL[c] ?? c.replace(/_/g, ' ')
}

/** Problem codes shield returns → plain sentences (kb/architecture/modules/shield.md §5). */
export const SHIELD_PROBLEM: Record<string, string> = {
  phone_required: 'The order has no valid customer phone.',
  order_not_assessable: 'This order has moved past verification, so it is not scored again.',
  not_in_verification: 'The order has left verification (it was approved, cancelled or shipped). Reload to see where it is.',
  not_voice_confirming: 'The order is no longer waiting for a voice confirmation.',
  attempt_already_marked: 'This call was already recorded, by you or a colleague. The order has been reloaded: mark again only for a new call.',
  call_in_progress: 'An automated confirmation call is ringing right now. Wait for its result.',
  not_callable: 'The order no longer waits for a call. Reload to see where it is.',
  not_retryable: 'A call cannot be placed in the current step. Reload to see the latest state.',
  call_already_scheduled: 'A call is already scheduled for this order.',
  voice_disabled: 'Voice confirmation is turned off for this workspace.',
  payment_closed: 'This payment link is closed.',
  wallet_unavailable: 'The wallet is not answering. Try again in a minute.',
  not_refundable: 'Only paid advances can be refunded.',
  refund_failed: 'The wallet did not accept the refund. Nothing was taken from the customer twice.',
  refund_window_closed:
    'bKash refunds only within 60 days of the payment. Refund the customer from your bKash merchant panel, then record it with “Record refund made outside Owletly”.',
  refund_through_owletly: 'Owletly refunds this advance itself: use “Refund to the customer” instead of recording a refund.',
  refund_outside_owletly:
    'Owletly cannot refund this advance. Refund the customer from the wallet’s merchant panel, then record it with “Record refund made outside Owletly”.',
  insufficient_provider_balance: 'Your bKash merchant account’s collection balance is too low for this refund. Add funds to it, then refund again.',
  refund_in_progress: 'A refund for this payment is already running.',
  not_ready_for_dispatch: 'Only orders that are ready for dispatch can be booked.',
  parcel_not_cancellable: 'Only parcels still waiting for pickup can be cancelled.',
  report_closed: 'This report is already closed.',
  network_participation_off: 'This workspace does not share with the Owletly network.',
  invalid_settings: 'One of the settings is not valid.',
  integration_not_configured: 'This courier is not connected yet. Add its keys in shield settings.',
  invalid_transition: 'The order has moved on since you opened it. Reload to see its current status.',
}
